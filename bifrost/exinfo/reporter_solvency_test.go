package exinfo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/blang/semver"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/rs/zerolog"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	ctypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type SolvencySuite struct{}

var _ = Suite(&SolvencySuite{})

func expectedReportHeightForTest(client *mockChainClient, height int64) int64 {
	blocks := client.cfg.SolvencyBlocks
	if blocks <= 0 {
		reporter := newSolvencyReporter(client, &mayaMockBridge{})
		blocks = reporter.solvencyBlocks()
	}
	return (height / blocks) * blocks
}

// ------- Tests
func (s *SolvencySuite) SetUpSuite(c *C) {
	ctypes.SetupConfigForTest()
}

func (s *SolvencySuite) TestReportSolvencyExInfo(c *C) {
	// speed up Mayachain for quick tests
	origBlockTime := constants.MayachainBlockTime
	defer func() { constants.MayachainBlockTime = origBlockTime }()
	constants.MayachainBlockTime = 100 * time.Millisecond

	defaultCoinsInVault := common.NewCoins(common.NewCoin(common.XRDAsset, cosmos.NewUint(1024_000_000)))
	insolventCoinsInVault := common.NewCoins(common.NewCoin(common.XRDAsset, cosmos.NewUint(24_000_000)))
	avaxCoinsInVault := common.NewCoins(common.NewCoin(common.AVAXAsset, cosmos.NewUint(1024_000_000)))
	avaxInsolventCoinsInVault := common.NewCoins(common.NewCoin(common.AVAXAsset, cosmos.NewUint(24_000_000)))

	asgards := ctypes.Vaults{
		ctypes.Vault{
			PubKey: ctypes.GetRandomPubKey(),
			Coins:  defaultCoinsInVault,
		},
	}
	avaxAsgards := ctypes.Vaults{
		ctypes.Vault{
			PubKey: asgards[0].PubKey,
			Coins:  avaxCoinsInVault,
		},
	}
	stdAccount := common.Account{
		Sequence:      0,
		AccountNumber: 0,
		Coins:         defaultCoinsInVault,
	}
	insolventAccount := common.Account{
		Sequence:      0,
		AccountNumber: 0,
		Coins:         insolventCoinsInVault,
	}
	avaxAccount := common.Account{
		Sequence:      0,
		AccountNumber: 0,
		Coins:         avaxCoinsInVault,
	}
	avaxInsolventAccount := common.Account{
		Sequence:      0,
		AccountNumber: 0,
		Coins:         avaxInsolventCoinsInVault,
	}
	stdMockClient := &mockChainClient{
		chain:                 common.XRDChain,
		blockScannerIsHealthy: true,
		gas:                   cosmos.NewUint(10),
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 0,
			BlockScanner: config.BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: 40,
			},
		},
		account: stdAccount,
	}
	insolventStdMockClient := &mockChainClient{
		chain:                 common.XRDChain,
		blockScannerIsHealthy: true,
		gas:                   cosmos.NewUint(10),
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 0,
			BlockScanner: config.BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: 40,
			},
		},
		account: insolventAccount,
	}

	stdMockBridgeSetup := func(bridge *mayaMockBridge) {
		bridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
			return asgards, nil
		}
	}
	avaxMockBridgeSetup := func(bridge *mayaMockBridge) {
		bridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
			return avaxAsgards, nil
		}
	}
	testCases := []struct {
		name                    string
		height                  int64
		chainHeight             int64
		shouldReport            bool
		client                  *mockChainClient
		mockSetup               func(*mayaMockBridge)
		expectedError           string
		expectReportFromCollect bool
		expectReportFromRunner  bool
	}{
		{
			name:                    "1. should report when height-lastSolvencyCheckHeight is greater than the default SolvencyBlocks value (1000)",
			height:                  1001,
			shouldReport:            true,
			client:                  stdMockClient,
			mockSetup:               stdMockBridgeSetup,
			expectedError:           "",
			expectReportFromCollect: false, // vault is solvent, block scanner won't report
			expectReportFromRunner:  false, // runner reports only insolvent vaults when scanner is healthy
		},
		{
			name:                    "1a. - Insolvent Vault - should report when height-lastSolvencyCheckHeight is greater than the default SolvencyBlocks value (1000)",
			height:                  1001,
			shouldReport:            true,
			client:                  insolventStdMockClient, // <<-- vault is insolvent
			mockSetup:               stdMockBridgeSetup,
			expectedError:           "",
			expectReportFromCollect: true, // scanner should report insolvency
			expectReportFromRunner:  true, // runner reports insolvent vaults
		},
		{
			name:                    "2. skip report when height is less than the default SolvencyBlocks value (1000)",
			height:                  959,
			shouldReport:            false,
			client:                  stdMockClient,
			mockSetup:               stdMockBridgeSetup,
			expectedError:           "",
			expectReportFromCollect: false,
			expectReportFromRunner:  false,
		},
		{
			name:                    "2a. - Insolvent Vault - skip report when height is less than the default SolvencyBlocks value (1000)",
			height:                  959,
			shouldReport:            false,
			client:                  insolventStdMockClient, // <<-- vault is insolvent
			mockSetup:               stdMockBridgeSetup,
			expectedError:           "",
			expectReportFromCollect: false, // scanner won't report at this height
			expectReportFromRunner:  false, // runner shouldn't report at this height regardless of the vault state
		},
		{
			name:         "3. should report when height is a multiple of the configured SolvencyBlocks value (123) for EVM chains",
			height:       246,
			chainHeight:  246,
			shouldReport: true,
			client: &mockChainClient{
				chain:                 common.AVAXChain,
				blockScannerIsHealthy: true,
				gas:                   cosmos.NewUint(10),
				cfg: config.BifrostChainConfiguration{
					SolvencyBlocks: 123,
				},
				account: avaxAccount,
			},
			mockSetup:               avaxMockBridgeSetup,
			expectedError:           "",
			expectReportFromCollect: false,
			expectReportFromRunner:  false,
		},
		{
			name:         "3a. - Insolvent Vault - should report when height is a multiple of the configured SolvencyBlocks value (123) for EVM chains",
			height:       246,
			chainHeight:  246,
			shouldReport: true,
			client: &mockChainClient{
				chain:                 common.AVAXChain,
				blockScannerIsHealthy: true,
				gas:                   cosmos.NewUint(10),
				cfg: config.BifrostChainConfiguration{
					SolvencyBlocks: 123,
				},
				account: avaxInsolventAccount, // <<-- vault is insolvent
			},
			mockSetup:               avaxMockBridgeSetup,
			expectedError:           "",
			expectReportFromCollect: true, // scanner should report insolvency
			expectReportFromRunner:  true, // runner reports insolvent vaults
		},
		{
			name:         "4. skip report when height is not a multiple of the configured SolvencyBlocks value (1500) for EVM chains",
			height:       1001,
			shouldReport: false,
			client: &mockChainClient{
				chain:                 common.AVAXChain,
				blockScannerIsHealthy: true,
				gas:                   cosmos.NewUint(10),
				cfg: config.BifrostChainConfiguration{
					SolvencyBlocks: 1500,
				},
				account: avaxAccount,
			},
			mockSetup:               avaxMockBridgeSetup,
			expectedError:           "",
			expectReportFromCollect: false,
			expectReportFromRunner:  false,
		},
		{
			name:         "5. skip report - should handle error from GetAsgards",
			height:       2000,
			shouldReport: true,
			client:       stdMockClient,
			mockSetup: func(bridge *mayaMockBridge) {
				bridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
					return nil, fmt.Errorf("failed to get asgards")
				}
			},
			expectedError:           "fail to get asgards: failed to get asgards",
			expectReportFromCollect: false,
			expectReportFromRunner:  false,
		},
		{
			name:         "6. skip report when block scanner is unhealthy",
			height:       2000,
			shouldReport: false,
			client: &mockChainClient{
				chain:                 common.XRDChain,
				blockScannerIsHealthy: false,
				gas:                   cosmos.NewUint(10),
				cfg: config.BifrostChainConfiguration{
					SolvencyBlocks: 1000,
				},
				account: stdAccount,
			},
			mockSetup:               stdMockBridgeSetup,
			expectedError:           "",
			expectReportFromCollect: false,
			expectReportFromRunner:  true,
		},
		{
			name:         "7. skip report when current gas is not known yet (is zero) for cosmos-based chains",
			height:       2000,
			shouldReport: false,
			client: &mockChainClient{
				chain:                 common.THORChain,
				blockScannerIsHealthy: true,
				gas:                   cosmos.NewUint(0),
				cfg: config.BifrostChainConfiguration{
					SolvencyBlocks: 1000,
				},
				account: stdAccount,
			},
			mockSetup:               stdMockBridgeSetup,
			expectedError:           "",
			expectReportFromCollect: false,
			expectReportFromRunner:  false,
		},
		{
			name:         "8. skip report when current gas is not known yet (is zero) for cosmos-based chains",
			height:       2000,
			shouldReport: false,
			client: &mockChainClient{
				chain:                 common.KUJIChain,
				blockScannerIsHealthy: true,
				gas:                   cosmos.NewUint(0),
				cfg: config.BifrostChainConfiguration{
					SolvencyBlocks: 1000,
				},
				account: stdAccount,
			},
			mockSetup:               stdMockBridgeSetup,
			expectedError:           "",
			expectReportFromCollect: false,
			expectReportFromRunner:  false,
		},
		{
			name:         "9. skip report as chainHeight (2020) - fetchHeight (2000) > ObservationFlexibilityBlocks (5)",
			height:       2000,
			shouldReport: false,
			client: &mockChainClient{
				chain:                 common.XRDChain,
				blockScannerIsHealthy: true,
				gas:                   cosmos.NewUint(1),
				cfg: config.BifrostChainConfiguration{
					SolvencyBlocks: 1000,
					BlockScanner: config.BifrostBlockScannerConfiguration{
						ObservationFlexibilityBlocks: 5,
					},
				},
				account: stdAccount,
			},
			mockSetup:               stdMockBridgeSetup,
			expectedError:           "",
			expectReportFromCollect: false,
			expectReportFromRunner:  false, // runner reports only insolvent vaults when scanner is healthy
		},
	}

	for _, tc := range testCases {
		c.Log(fmt.Sprintf("Test: %s", tc.name))
		fmt.Printf("Test: %s\n", tc.name)
		// setup environment
		mockBridge := &mayaMockBridge{}
		tc.mockSetup(mockBridge)

		// helper functions
		verifyReport := func(from triggeredFrom, height int64, chain common.Chain, ReasonID int64, data string) {
			var expectedHeight int64
			if from == fromBlockScanner {
				expectedHeight = expectedReportHeightForTest(tc.client, tc.client.blockScannerHeight)
			} else {
				expectedHeight = expectedReportHeightForTest(tc.client, tc.client.chainHeight)
			}
			exInfoSolvency := ctypes.ExInfoSolvency{}
			c.Assert(json.Unmarshal([]byte(data), &exInfoSolvency), IsNil)
			c.Assert(height, Equals, expectedHeight)
			c.Assert(chain, Equals, tc.client.GetChain())
			c.Assert(ReasonID, Equals, int64(ctypes.SolvencyExInfoReasonID))
			c.Assert(exInfoSolvency.PubKey.Equals(asgards[0].PubKey), Equals, true)
			c.Assert(exInfoSolvency.Coins, HasLen, 1)
			c.Assert(exInfoSolvency.Coins[0].Asset.Equals(tc.client.account.Coins[0].Asset), Equals, true)
			c.Assert(exInfoSolvency.Coins[0].Amount.Equal(tc.client.account.Coins[0].Amount), Equals, true)
		}
		verifyCollectedFromScanner := func(allExInfo []ctypes.ExInfo) {
			if tc.expectReportFromCollect {
				c.Assert(allExInfo, HasLen, 1)
				ex := allExInfo[0]
				verifyReport(fromBlockScanner, ex.Height, ex.Chain, ex.ReasonID, ex.Data)
			} else {
				c.Assert(allExInfo, HasLen, 0)
			}
		}
		verifyResults := func(from triggeredFrom, expectReport bool) {
			// wait for message to arrive
			for range 20 {
				time.Sleep(constants.MayachainBlockTime / 15)
				if mockBridge.hasMsgs() {
					break
				}
			}
			msgs := mockBridge.getMsgs()
			if expectReport {
				c.Assert(msgs, HasLen, 1)
				msg := msgs[0]
				verifyReport(from, msg.Height, msg.Chain, msg.ReasonID, msg.Data)
			} else {
				c.Assert(msgs, HasLen, 0)
			}
		}

		// prepare reporter
		if tc.chainHeight > 0 {
			tc.client.chainHeight = tc.chainHeight
		} else {
			tc.client.chainHeight = tc.height + 20 // within default ObservationFlexibilityBlocks (40)
		}
		// set default ObservationFlexibilityBlocks if not set
		if tc.client.cfg.BlockScanner.ObservationFlexibilityBlocks == 0 {
			tc.client.cfg.BlockScanner.ObservationFlexibilityBlocks = 40
		}
		tc.client.blockScannerHeight = tc.height
		mockBridge.blockHeight = tc.client.chainHeight
		reporter := newSolvencyReporter(tc.client, mockBridge)
		reporter.setLastSolvencyCheckHeight(0)

		// test ShouldReport
		shouldReport := reporter.ShouldReport(fromBlockScanner, tc.client.blockScannerHeight)
		c.Assert(shouldReport, Equals, tc.shouldReport, Commentf(tc.name))

		// test Collect
		if shouldReport {
			allExInfo, err := reporter.Collect(fromBlockScanner, tc.client.blockScannerHeight)
			if tc.expectedError != "" {
				c.Assert(err, NotNil)
				c.Assert(err.Error(), Equals, tc.expectedError)
			} else {
				c.Assert(err, IsNil)
			}
			// verify Collect results
			verifyCollectedFromScanner(allExInfo)
		}

		// test full ExInfo Dispatcher (with running solvency runner)
		func() {
			// setup environment
			mockBridge.clearMsgs()
			stopper := make(chan struct{})
			wg := sync.WaitGroup{}
			chain := tc.client.GetChain()
			chains := map[common.Chain]ChainClient{chain: tc.client}
			defer func() {
				// stop goroutines
				close(stopper)
				wg.Wait()
			}()

			// prepare dispatcher
			disp := NewDispatcher(chains, mockBridge, nil, stopper, &wg)

			// now trigger exinfo checks
			disp.Process(chain, 0)

			// verify the ExInfo message was broadcast
			verifyResults(fromBlockScanner, tc.expectReportFromCollect)

			// test solvency runner (it's already running, started by NewDispatcher())
			// runner should not report anything as chain is not halted yet
			verifyResults(fromRunner, false)
			// now halt the chain
			mockBridge.mimir.set(fmt.Sprintf("Halt%sChain", tc.client.chain), 100)

			resetLastSolvencyCheck := func() {
				// reset last check height to force the check
				dImpl, ok := disp.(*dispatcher)
				c.Assert(ok, Equals, true)
				reporters := dImpl.reporters[tc.client.chain]
				var solvencyRep *solvencyReporter
				for _, rep := range reporters {
					if r, ok := rep.(*solvencyReporter); ok {
						solvencyRep = r
						break
					}
				}
				c.Assert(solvencyRep, NotNil)
				solvencyRep.setLastSolvencyCheckHeight(0) // reset to 0
			}

			resetLastSolvencyCheck()
			// block scanner reports only when vault is insolvent
			// runner reports insolvent vaults, and reports all solvent vaults only when the scanner is unhealthy
			// so runner should report here if expected
			verifyResults(fromRunner, tc.expectReportFromRunner)

			// test runner with unhalt/halt mimirs
			// unhalt the chain
			resetLastSolvencyCheck()
			mockBridge.mimir.set(fmt.Sprintf("Halt%sChain", tc.client.chain), 0)
			// runner should not report anything as chain is not halted
			verifyResults(fromRunner, false)
			// 1 - admin halt, skip report solvency
			resetLastSolvencyCheck()
			mockBridge.mimir.set(fmt.Sprintf("Halt%sChain", tc.client.chain), 1)
			verifyResults(fromRunner, false)
			// should report solvency if expected
			resetLastSolvencyCheck()
			mockBridge.mimir.set(fmt.Sprintf("SolvencyHalt%sChain", tc.client.chain), 1)
			verifyResults(fromRunner, tc.expectReportFromRunner)
		}()
	}
}

// TestCollectSkipsSolventVaultsWhenInsolventPresent ensures a runner collect only reports
// insolvent vaults when both solvent and insolvent vaults exist.
func (s *SolvencySuite) TestCollectSkipsSolventVaultsWhenInsolventPresent(c *C) {
	solventVault := ctypes.Vault{
		PubKey: ctypes.GetRandomPubKey(),
		Coins:  common.NewCoins(common.NewCoin(common.XRDAsset, cosmos.NewUint(1_000_000_000))),
	}
	insolventVault := ctypes.Vault{
		PubKey: ctypes.GetRandomPubKey(),
		Coins:  common.NewCoins(common.NewCoin(common.XRDAsset, cosmos.NewUint(1_000_000_000))),
	}
	asgards := ctypes.Vaults{solventVault, insolventVault}

	solventAccount := common.Account{Coins: solventVault.Coins}
	insolventAccount := common.Account{Coins: common.NewCoins(common.NewCoin(common.XRDAsset, cosmos.NewUint(1)))}

	bridge := &mayaMockBridge{}
	bridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
		return asgards, nil
	}

	client := &mockChainClient{
		chain:                 common.XRDChain,
		blockScannerIsHealthy: false,
		gas:                   cosmos.NewUint(10),
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 1,
			BlockScanner: config.BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: 40,
			},
		},
		account: solventAccount,
		accounts: map[string]common.Account{
			solventVault.PubKey.String():   solventAccount,
			insolventVault.PubKey.String(): insolventAccount,
		},
		chainHeight: 100,
	}

	reporter := newSolvencyReporter(client, bridge)
	reporter.setLastSolvencyCheckHeight(0)

	batch, err := reporter.Collect(fromRunner, client.chainHeight)
	c.Assert(err, IsNil)
	c.Assert(batch, HasLen, 1)

	var exInfo ctypes.ExInfoSolvency
	c.Assert(json.Unmarshal([]byte(batch[0].Data), &exInfo), IsNil)
	c.Assert(exInfo.PubKey.Equals(insolventVault.PubKey), Equals, true)
}

// A vault with a solvency allowance is reported with the allowance added to its
// wallet, so the known gap does not count as a shortfall while anything beyond
// it still does. The allowance ends at solvencyAllowanceEndVersion.
//
// TODO: Remove with solvencyAllowances (first release after 1.136.0 is active).
func (s *SolvencySuite) TestCollectAppliesSolvencyAllowance(c *C) {
	const (
		vault3tcm     = "mayapub1addwnpepqtlu5fw4kfy263rvhlxe8gjfqtgymjd0avtscrekcdfyarh8qrgju0n3tcm"
		vault8zt8     = "mayapub1addwnpepqg23aru50fek4rkyxzh6dnxesw2fl4jjl3vuz3r6ytqffrv79shjsm28zt8"
		allowance3tcm = uint64(39440_68245687)
		// MAYAChain's record and the wallet of ...3tcm on 2026-11-16
		record3tcm = uint64(303559_77428504)
		wallet3tcm = uint64(264119_63982817)
	)
	// exactly the two vaults, with the amounts of the payouts MAYAChain missed
	c.Assert(solvencyAllowances, HasLen, 1)
	c.Assert(solvencyAllowances[common.THORChain], HasLen, 2)
	c.Assert(solvencyAllowances[common.THORChain][vault3tcm].Equals(common.NewCoin(common.RUNEAsset, cosmos.NewUint(allowance3tcm))), Equals, true)
	c.Assert(solvencyAllowances[common.THORChain][vault8zt8].Equals(common.NewCoin(common.RUNEAsset, cosmos.NewUint(4706_87262533))), Equals, true)

	runeCoins := func(amount uint64) common.Coins {
		return common.NewCoins(common.NewCoin(common.RUNEAsset, cosmos.NewUint(amount)))
	}
	allowanceVault := ctypes.Vault{PubKey: common.PubKey(vault3tcm), Coins: runeCoins(record3tcm)}
	// a vault with the same gap and no allowance
	otherVault := ctypes.Vault{PubKey: ctypes.GetRandomPubKey(), Coins: runeCoins(record3tcm)}

	collect := func(version string, versionErr error, wallet uint64) map[string]cosmos.Uint {
		bridge := &mayaMockBridge{versionErr: versionErr}
		if version != "" {
			v := semver.MustParse(version)
			bridge.version = &v
		}
		bridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
			return ctypes.Vaults{allowanceVault, otherVault}, nil
		}
		client := &mockChainClient{
			chain: common.THORChain,
			gas:   cosmos.NewUint(2000000),
			cfg: config.BifrostChainConfiguration{
				SolvencyBlocks: 1,
				BlockScanner:   config.BifrostBlockScannerConfiguration{ObservationFlexibilityBlocks: 40},
			},
			accounts: map[string]common.Account{
				allowanceVault.PubKey.String(): {Coins: runeCoins(wallet)},
				otherVault.PubKey.String():     {Coins: runeCoins(wallet3tcm)},
			},
			chainHeight: 100,
		}
		reporter := newSolvencyReporter(client, bridge)
		batch, err := reporter.Collect(fromRunner, client.chainHeight)
		c.Assert(err, IsNil)
		// only insolvent vaults are reported; the result maps each to its reported RUNE
		reported := make(map[string]cosmos.Uint)
		for _, exInfo := range batch {
			// the vault key is read as a string: a mocknet build does not parse a mainnet key
			var solvency struct {
				PubKey string       `json:"pub_key"`
				Coins  common.Coins `json:"coins"`
			}
			c.Assert(json.Unmarshal([]byte(exInfo.Data), &solvency), IsNil)
			reported[solvency.PubKey] = solvency.Coins.GetCoin(common.RUNEAsset).Amount
		}
		return reported
	}

	// the known gap is covered: only the vault without an allowance is insolvent
	reported := collect("1.135.5", nil, wallet3tcm)
	c.Assert(reported, HasLen, 1)
	c.Assert(reported[otherVault.PubKey.String()].Equal(cosmos.NewUint(wallet3tcm)), Equals, true)

	// one more RUNE missing is a shortfall again, reported with the allowance added
	reported = collect("1.135.5", nil, wallet3tcm-1_00000000)
	c.Assert(reported, HasLen, 2)
	c.Assert(reported[vault3tcm].Equal(cosmos.NewUint(wallet3tcm-1_00000000+allowance3tcm)), Equals, true)

	// from the end version on the wallet is reported as it is
	reported = collect(solvencyAllowanceEndVersion.String(), nil, wallet3tcm)
	c.Assert(reported, HasLen, 2)
	c.Assert(reported[vault3tcm].Equal(cosmos.NewUint(wallet3tcm)), Equals, true)

	// without the network version the vault is not reported at all: the bare
	// wallet would be a vote for a halt
	reported = collect("", fmt.Errorf("mayachain cannot be reached"), wallet3tcm)
	c.Assert(reported, HasLen, 1)
	_, found := reported[vault3tcm]
	c.Assert(found, Equals, false)

	// the allowance belongs to the vault on THOR only
	btc := newSolvencyReporter(&mockChainClient{chain: common.BTCChain}, &mayaMockBridge{})
	coins := runeCoins(wallet3tcm)
	same, err := btc.withSolvencyAllowance(common.PubKey(vault3tcm), coins)
	c.Assert(err, IsNil)
	c.Assert(same, DeepEquals, coins)
	// a wallet without the asset still gets it
	thor := newSolvencyReporter(&mockChainClient{chain: common.THORChain}, &mayaMockBridge{})
	added, err := thor.withSolvencyAllowance(common.PubKey(vault3tcm), common.Coins{})
	c.Assert(err, IsNil)
	c.Assert(added, HasLen, 1)
	c.Assert(added[0].Amount.Equal(cosmos.NewUint(allowance3tcm)), Equals, true)
	// and the coins handed in are left as they were
	withAllowance, err := thor.withSolvencyAllowance(common.PubKey(vault3tcm), coins)
	c.Assert(err, IsNil)
	c.Assert(withAllowance[0].Amount.Equal(cosmos.NewUint(wallet3tcm+allowance3tcm)), Equals, true)
	c.Assert(coins[0].Amount.Equal(cosmos.NewUint(wallet3tcm)), Equals, true)
}

// TestCollectReportsAllSolventWhenScannerDown ensures runner reporting emits all solvent
// vaults when the block scanner is unhealthy and no vaults are insolvent.
func (s *SolvencySuite) TestCollectReportsAllSolventWhenScannerDown(c *C) {
	solventVault := ctypes.Vault{
		PubKey: ctypes.GetRandomPubKey(),
		Coins:  common.NewCoins(common.NewCoin(common.XRDAsset, cosmos.NewUint(1_000_000_000))),
	}
	otherSolventVault := ctypes.Vault{
		PubKey: ctypes.GetRandomPubKey(),
		Coins:  common.NewCoins(common.NewCoin(common.XRDAsset, cosmos.NewUint(2_000_000_000))),
	}
	asgards := ctypes.Vaults{solventVault, otherSolventVault}

	bridge := &mayaMockBridge{}
	bridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
		return asgards, nil
	}

	client := &mockChainClient{
		chain:                 common.XRDChain,
		blockScannerIsHealthy: false,
		gas:                   cosmos.NewUint(10),
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 1,
			BlockScanner: config.BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: 40,
			},
		},
		account: common.Account{Coins: solventVault.Coins},
		accounts: map[string]common.Account{
			solventVault.PubKey.String():      {Coins: solventVault.Coins},
			otherSolventVault.PubKey.String(): {Coins: otherSolventVault.Coins},
		},
		chainHeight: 200,
	}

	reporter := newSolvencyReporter(client, bridge)
	reporter.setLastSolvencyCheckHeight(0)

	batch, err := reporter.Collect(fromRunner, client.chainHeight)
	c.Assert(err, IsNil)
	c.Assert(batch, HasLen, len(asgards))

	reported := map[string]bool{}
	for _, ex := range batch {
		var payload ctypes.ExInfoSolvency
		c.Assert(json.Unmarshal([]byte(ex.Data), &payload), IsNil)
		reported[payload.PubKey.String()] = true
	}
	c.Assert(reported[solventVault.PubKey.String()], Equals, true)
	c.Assert(reported[otherSolventVault.PubKey.String()], Equals, true)
}

// TestCollectAllSolventPathRequiresRunner verifies the auto-unhalt "all solvent"
// branch cannot be reached by block-scanner-triggered collects.
func (s *SolvencySuite) TestCollectAllSolventPathRequiresRunner(c *C) {
	solventVault := ctypes.Vault{
		PubKey: ctypes.GetRandomPubKey(),
		Coins:  common.NewCoins(common.NewCoin(common.XRDAsset, cosmos.NewUint(1_000_000_000))),
	}
	otherSolventVault := ctypes.Vault{
		PubKey: ctypes.GetRandomPubKey(),
		Coins:  common.NewCoins(common.NewCoin(common.XRDAsset, cosmos.NewUint(2_000_000_000))),
	}
	asgards := ctypes.Vaults{solventVault, otherSolventVault}

	bridge := &mayaMockBridge{}
	bridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
		return asgards, nil
	}

	client := &mockChainClient{
		chain:                 common.XRDChain,
		blockScannerIsHealthy: false,
		gas:                   cosmos.NewUint(10),
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 1,
			BlockScanner: config.BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: 40,
			},
		},
		accounts: map[string]common.Account{
			solventVault.PubKey.String():      {Coins: solventVault.Coins},
			otherSolventVault.PubKey.String(): {Coins: otherSolventVault.Coins},
		},
		blockScannerHeight: 200,
	}

	reporter := newSolvencyReporter(client, bridge)
	batch, err := reporter.Collect(fromBlockScanner, client.blockScannerHeight)
	c.Assert(err, IsNil)
	c.Assert(batch, HasLen, 0)
}

func (s *SolvencySuite) TestCollectSkipsVaultsWithoutChainFunds(c *C) {
	insolventBTCVault := ctypes.Vault{
		PubKey: ctypes.GetRandomPubKey(),
		Coins:  common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(1_000_000))),
	}
	unrelatedVault := ctypes.Vault{
		PubKey: ctypes.GetRandomPubKey(),
		Coins:  common.NewCoins(common.NewCoin(common.XRDAsset, cosmos.NewUint(1_000_000))),
	}

	bridge := &mayaMockBridge{}
	bridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
		return ctypes.Vaults{insolventBTCVault, unrelatedVault}, nil
	}
	client := &mockChainClient{
		chain:                 common.BTCChain,
		blockScannerIsHealthy: true,
		gas:                   cosmos.NewUint(10),
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 1,
		},
		accounts: map[string]common.Account{
			insolventBTCVault.PubKey.String(): {
				Coins: common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(1))),
			},
		},
		accountErrors: map[string]error{
			unrelatedVault.PubKey.String(): fmt.Errorf("unrelated vault must not be queried"),
		},
	}

	reporter := newSolvencyReporter(client, bridge)
	batch, err := reporter.Collect(fromBlockScanner, 100)
	c.Assert(err, IsNil)
	c.Assert(batch, HasLen, 1)
	c.Assert(reporter.getLastSolvencyCheckHeight(), Equals, int64(100))
	c.Assert(client.lastAccountPubKey.Equals(insolventBTCVault.PubKey), Equals, true)
}

// TestCollectAdvancesCadenceOnPartialFailure verifies progress prevents a
// persistent bad vault from hammering all healthy vaults in the same bucket.
func (s *SolvencySuite) TestCollectAdvancesCadenceOnPartialFailure(c *C) {
	solventVault := ctypes.Vault{
		PubKey: ctypes.GetRandomPubKey(),
		Coins:  common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(1_000_000))),
	}
	failingVault := ctypes.Vault{
		PubKey: ctypes.GetRandomPubKey(),
		Coins:  common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(2_000_000))),
	}

	bridge := &mayaMockBridge{}
	bridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
		return ctypes.Vaults{solventVault, failingVault}, nil
	}

	client := &mockChainClient{
		chain:                 common.BTCChain,
		blockScannerIsHealthy: true,
		gas:                   cosmos.NewUint(10),
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 10,
			BlockScanner: config.BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: 10,
			},
		},
		accounts: map[string]common.Account{
			solventVault.PubKey.String(): {Coins: solventVault.Coins},
		},
		accountErrors: map[string]error{
			failingVault.PubKey.String(): fmt.Errorf("boom"),
		},
		chainHeight: 30,
	}

	reporter := newSolvencyReporter(client, bridge)
	batch, err := reporter.Collect(fromBlockScanner, 21)
	c.Assert(err, IsNil)
	c.Assert(batch, HasLen, 0)
	c.Assert(reporter.getLastSolvencyCheckHeight(), Equals, int64(20))
	c.Assert(reporter.ShouldReport(fromBlockScanner, 29), Equals, false)
	c.Assert(reporter.ShouldReport(fromBlockScanner, 30), Equals, true)
}

func (s *SolvencySuite) TestCollectRetriesWhenAllVaultLookupsFail(c *C) {
	firstVault := ctypes.Vault{
		PubKey: ctypes.GetRandomPubKey(),
		Coins:  common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(1_000_000))),
	}
	secondVault := ctypes.Vault{
		PubKey: ctypes.GetRandomPubKey(),
		Coins:  common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(2_000_000))),
	}
	bridge := &mayaMockBridge{}
	bridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
		return ctypes.Vaults{firstVault, secondVault}, nil
	}
	client := &mockChainClient{
		chain:                 common.BTCChain,
		blockScannerIsHealthy: true,
		chainHeight:           21,
		gas:                   cosmos.NewUint(10),
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 10,
		},
		accountErrors: map[string]error{
			firstVault.PubKey.String():  fmt.Errorf("first failed"),
			secondVault.PubKey.String(): fmt.Errorf("second failed"),
		},
	}

	reporter := newSolvencyReporter(client, bridge)
	batch, err := reporter.Collect(fromBlockScanner, 21)
	c.Assert(err, IsNil)
	c.Assert(batch, HasLen, 0)
	c.Assert(reporter.getLastSolvencyCheckHeight(), Equals, int64(0))
	c.Assert(reporter.ShouldReport(fromBlockScanner, 21), Equals, true)
}

func (s *SolvencySuite) TestCollectRetriesWhenNoChainVaultsExist(c *C) {
	bridge := &mayaMockBridge{}
	bridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
		return nil, nil
	}
	client := &mockChainClient{
		chain:                 common.BTCChain,
		blockScannerIsHealthy: true,
		chainHeight:           21,
		gas:                   cosmos.NewUint(10),
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 10,
		},
	}

	reporter := newSolvencyReporter(client, bridge)
	batch, err := reporter.Collect(fromBlockScanner, 21)
	c.Assert(err, IsNil)
	c.Assert(batch, HasLen, 0)
	c.Assert(reporter.getLastSolvencyCheckHeight(), Equals, int64(0))
	c.Assert(reporter.ShouldReport(fromBlockScanner, 21), Equals, true)
}

func (s *SolvencySuite) TestShouldReportFromRunnerRequiresActiveHalt(c *C) {
	client := &mockChainClient{chain: common.ETHChain}
	bridge := &mayaMockBridge{blockHeight: 100}
	reporter := newSolvencyReporter(client, bridge)

	c.Assert(reporter.shouldReportFromRunner(), Equals, false)

	bridge.mimir.set("HaltETHChain", 1)
	c.Assert(reporter.shouldReportFromRunner(), Equals, false)

	bridge.mimir.set("HaltETHChain", 120)
	c.Assert(reporter.shouldReportFromRunner(), Equals, false)

	bridge.mimir.set("HaltETHChain", 100)
	c.Assert(reporter.shouldReportFromRunner(), Equals, true)

	bridge.mimir.set("HaltETHChain", 0)
	bridge.mimir.set("SolvencyHaltETHChain", 120)
	c.Assert(reporter.shouldReportFromRunner(), Equals, false)

	bridge.mimir.set("SolvencyHaltETHChain", 100)
	c.Assert(reporter.shouldReportFromRunner(), Equals, true)
}

func (s *SolvencySuite) TestDispatcherGatesRunnerBeforeResolvingChainHeight(c *C) {
	client := &mockChainClient{
		chain:       common.ETHChain,
		chainHeight: 100,
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 20,
		},
	}
	bridge := &mayaMockBridge{blockHeight: 100}
	reporter := newSolvencyReporter(client, bridge)
	// Keep the active-halt pass from collecting; this test only measures height RPCs.
	reporter.setLastSolvencyCheckHeight(client.chainHeight)

	d := &dispatcher{
		logger:      zerolog.Nop(),
		exInfoQueue: make(chan ExInfoBatch, 1),
		stopper:     make(chan struct{}),
		chains:      map[common.Chain]ChainClient{common.ETHChain: client},
		reporters: map[common.Chain]Reporters{
			common.ETHChain: {reporter},
		},
	}

	d.processInternal(common.ETHChain, fromRunner, 0)
	c.Assert(client.getHeightCalls.Load(), Equals, int64(0))

	bridge.mimir.set("HaltETHChain", bridge.blockHeight)
	d.processInternal(common.ETHChain, fromRunner, 0)
	c.Assert(client.getHeightCalls.Load(), Equals, int64(1))
}

func (s *SolvencySuite) TestShouldReportChecksCadenceBeforeChainTip(c *C) {
	client := &mockChainClient{
		chain:                 common.ETHChain,
		chainHeight:           120,
		blockScannerIsHealthy: true,
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 20,
			BlockScanner: config.BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: 40,
			},
		},
	}
	reporter := newSolvencyReporter(client, &mayaMockBridge{})
	reporter.setLastSolvencyCheckHeight(100)

	c.Assert(reporter.ShouldReport(fromBlockScanner, 119), Equals, false)
	c.Assert(client.getHeightCalls.Load(), Equals, int64(0))

	c.Assert(reporter.ShouldReport(fromBlockScanner, 120), Equals, true)
	c.Assert(client.getHeightCalls.Load(), Equals, int64(1))
}

func (s *SolvencySuite) TestShouldReportAtHeightEVMUsesCrossedConfiguredBoundary(c *C) {
	client := &mockChainClient{
		chain: common.AVAXChain,
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 100,
		},
		account: common.Account{
			Coins: common.NewCoins(common.NewCoin(common.AVAXAsset, cosmos.NewUint(1))),
		},
	}
	reporter := newSolvencyReporter(client, &mayaMockBridge{})
	reporter.setLastSolvencyCheckHeight(101)

	c.Assert(reporter.shouldReportAtHeight(199), Equals, false)
	c.Assert(reporter.shouldReportAtHeight(204), Equals, true)
}

func (s *SolvencySuite) TestShouldReportAtHeightETHUsesCrossedDefaultBoundary(c *C) {
	client := &mockChainClient{
		chain: common.ETHChain,
		account: common.Account{
			Coins: common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(1))),
		},
	}
	reporter := newSolvencyReporter(client, &mayaMockBridge{})
	reporter.setLastSolvencyCheckHeight(21)

	c.Assert(reporter.shouldReportAtHeight(39), Equals, false)
	c.Assert(reporter.shouldReportAtHeight(43), Equals, true)
}

func (s *SolvencySuite) TestShouldReportAtHeightUsesConfiguredBoundaryForXRD(c *C) {
	client := &mockChainClient{
		chain: common.XRDChain,
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 100,
		},
		account: common.Account{
			Coins: common.NewCoins(common.NewCoin(common.XRDAsset, cosmos.NewUint(1))),
		},
	}
	reporter := newSolvencyReporter(client, &mayaMockBridge{})
	reporter.setLastSolvencyCheckHeight(101)

	c.Assert(reporter.shouldReportAtHeight(199), Equals, false)
	c.Assert(reporter.shouldReportAtHeight(204), Equals, true)
}

func (s *SolvencySuite) TestShouldReportAtHeightBTCUsesFallbackBoundary(c *C) {
	client := &mockChainClient{
		chain: common.BTCChain,
		account: common.Account{
			Coins: common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(1))),
		},
	}
	reporter := newSolvencyReporter(client, &mayaMockBridge{})
	reporter.setLastSolvencyCheckHeight(0)

	c.Assert(reporter.shouldReportAtHeight(1), Equals, false)
	c.Assert(reporter.shouldReportAtHeight(2), Equals, true)
}

func (s *SolvencySuite) TestShouldReportRejectsNonPositiveHeight(c *C) {
	client := &mockChainClient{
		chain:                 common.XRDChain,
		blockScannerIsHealthy: true,
		gas:                   cosmos.NewUint(10),
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 20,
		},
		account: common.Account{Coins: common.NewCoins(common.NewCoin(common.XRDAsset, cosmos.NewUint(1)))},
	}
	reporter := newSolvencyReporter(client, &mayaMockBridge{})
	reporter.setLastSolvencyCheckHeight(0)

	c.Assert(reporter.ShouldReport(fromBlockScanner, 0), Equals, false)
	c.Assert(reporter.ShouldReport(fromRunner, -1), Equals, false)
}

func (s *SolvencySuite) TestCollectRejectsMissingRequiredGasEstimate(c *C) {
	client := &mockChainClient{
		chain:                 common.THORChain,
		blockScannerIsHealthy: true,
		gas:                   cosmos.NewUint(10),
		chainHeight:           20,
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 10,
			BlockScanner: config.BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: 10,
			},
		},
	}
	reporter := newSolvencyReporter(client, &mayaMockBridge{})

	c.Assert(reporter.ShouldReport(fromBlockScanner, 20), Equals, true)
	client.gas = cosmos.ZeroUint()

	batch, err := reporter.Collect(fromBlockScanner, 20)
	c.Assert(err, ErrorMatches, "solvency gas estimate is unavailable for THOR")
	c.Assert(batch, IsNil)
	c.Assert(reporter.getLastSolvencyCheckHeight(), Equals, int64(0))
}

func (s *SolvencySuite) TestCollectCanonicalizesHeightWithinCadenceBucket(c *C) {
	vault := ctypes.Vault{
		PubKey: ctypes.GetRandomPubKey(),
		Coins:  common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(1_000))),
	}
	bridge := &mayaMockBridge{}
	bridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
		return ctypes.Vaults{vault}, nil
	}

	collect := func(rawHeight int64) (ctypes.ExInfo, *big.Int) {
		client := &mockChainClient{
			chain:                 common.ETHChain,
			blockScannerIsHealthy: true,
			gas:                   cosmos.NewUint(1),
			cfg: config.BifrostChainConfiguration{
				SolvencyBlocks: 20,
			},
			account: common.Account{
				Coins: common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(1))),
			},
		}
		reporter := newSolvencyReporter(client, bridge)
		batch, err := reporter.Collect(fromBlockScanner, rawHeight)
		c.Assert(err, IsNil)
		c.Assert(batch, HasLen, 1)
		c.Assert(reporter.getLastSolvencyCheckHeight(), Equals, int64(120))
		return batch[0], client.lastAccountHeight
	}

	reportA, queryHeightA := collect(121)
	reportB, queryHeightB := collect(139)
	c.Assert(reportA.Height, Equals, int64(120))
	c.Assert(reportB.Height, Equals, int64(120))
	c.Assert(reportA.Data, Equals, reportB.Data)
	c.Assert(queryHeightA.Int64(), Equals, int64(120))
	c.Assert(queryHeightB.Int64(), Equals, int64(120))
}

func (s *SolvencySuite) TestSendCollectedToMayachainContinuesWhenNodeStatusUnavailable(c *C) {
	bridge := &mayaMockBridge{
		fetchNodeStatusFunc: func() (ctypes.NodeStatus, error) {
			return ctypes.NodeStatus_Unknown, fmt.Errorf("status unavailable")
		},
	}
	d := &dispatcher{
		logger:          zerolog.Nop(),
		mayachainBridge: bridge,
	}
	exInfo := ctypes.NewExInfo(ctypes.SolvencyExInfoReasonID, 123, common.BTCChain, `{}`)

	d.sendCollectedToMayachain(ExInfoBatch{exInfo})
	c.Assert(bridge.getMsgs(), HasLen, 1)
}

func (s *SolvencySuite) TestSendCollectedToMayachainDoesNotLogSuccessAfterBroadcastError(c *C) {
	origBlockTime := constants.MayachainBlockTime
	defer func() { constants.MayachainBlockTime = origBlockTime }()
	constants.MayachainBlockTime = 20 * time.Millisecond

	var logBuf bytes.Buffer
	bridge := &mayaMockBridge{
		broadcastFunc: func(...sdk.Msg) (common.TxID, error) {
			return common.BlankTxID, fmt.Errorf("broadcast unavailable")
		},
	}
	d := &dispatcher{
		logger:          zerolog.New(&logBuf),
		mayachainBridge: bridge,
	}
	exInfo := ctypes.NewExInfo(ctypes.SolvencyExInfoReasonID, 123, common.BTCChain, `{}`)

	d.sendCollectedToMayachain(ExInfoBatch{exInfo})
	c.Assert(logBuf.String(), Matches, `(?s).*fail to broadcast exinfo tx.*`)
	c.Assert(strings.Contains(logBuf.String(), "exinfo (MsgExInfo) sent to mayachain"), Equals, false)
}

func (s *SolvencySuite) TestSendExInfoToMayachainTimesOutBlockedBroadcast(c *C) {
	origBlockTime := constants.MayachainBlockTime
	defer func() { constants.MayachainBlockTime = origBlockTime }()
	constants.MayachainBlockTime = 25 * time.Millisecond

	started := make(chan struct{})
	var startedOnce sync.Once
	bridge := &mayaMockBridge{
		broadcastContextFunc: func(ctx context.Context, _ ...sdk.Msg) (common.TxID, error) {
			startedOnce.Do(func() { close(started) })
			<-ctx.Done()
			return common.BlankTxID, ctx.Err()
		},
	}
	d := &dispatcher{
		ctx:             context.Background(),
		logger:          zerolog.Nop(),
		mayachainBridge: bridge,
	}
	exInfo := ctypes.NewExInfo(ctypes.SolvencyExInfoReasonID, 123, common.BTCChain, `{}`)

	err := d.sendExInfoToMayachain(exInfo)
	c.Assert(err, ErrorMatches, `fail to send the MsgExInfo to mayachain: context deadline exceeded`)
	select {
	case <-started:
	default:
		c.Fatal("broadcast did not start")
	}
}

func (s *SolvencySuite) TestDispatcherShutdownCancelsBlockedBroadcast(c *C) {
	origBlockTime := constants.MayachainBlockTime
	defer func() { constants.MayachainBlockTime = origBlockTime }()
	constants.MayachainBlockTime = 2 * time.Second

	stopper := make(chan struct{})
	wg := &sync.WaitGroup{}
	started := make(chan struct{})
	broadcastDone := make(chan error, 1)
	var startedOnce sync.Once
	bridge := &mayaMockBridge{
		broadcastContextFunc: func(ctx context.Context, _ ...sdk.Msg) (common.TxID, error) {
			startedOnce.Do(func() { close(started) })
			<-ctx.Done()
			broadcastDone <- ctx.Err()
			return common.BlankTxID, ctx.Err()
		},
	}
	disp, ok := NewDispatcher(nil, bridge, nil, stopper, wg).(*dispatcher)
	c.Assert(ok, Equals, true)

	stopped := false
	defer func() {
		if !stopped {
			close(stopper)
		}
		wg.Wait()
	}()

	exInfo := ctypes.NewExInfo(ctypes.SolvencyExInfoReasonID, 123, common.BTCChain, `{}`)
	disp.exInfoQueue <- ExInfoBatch{exInfo}
	select {
	case <-started:
	case <-time.After(time.Second):
		c.Fatal("exinfo dispatcher did not start the broadcast")
	}

	close(stopper)
	stopped = true

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		c.Fatal("exinfo dispatcher did not stop after its context was cancelled")
	}
	c.Assert(<-broadcastDone, Equals, context.Canceled)
}

func (s *SolvencySuite) TestADACollectUsesPubKeyEddsaForLookup(c *C) {
	vaultPubKey := ctypes.GetRandomPubKey()
	vaultPubKeyEddsa, err := common.NewRandomPubKeyForChain(common.ADAChain)
	c.Assert(err, IsNil)

	vault := ctypes.Vault{
		PubKey:      vaultPubKey,
		PubKeyEddsa: vaultPubKeyEddsa,
		Coins:       common.NewCoins(common.NewCoin(common.ADAAsset, cosmos.NewUint(10_000_000))),
	}
	account := common.Account{
		Coins: common.NewCoins(common.NewCoin(common.ADAAsset, cosmos.NewUint(1_000_000))),
	}

	bridge := &mayaMockBridge{}
	bridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
		return ctypes.Vaults{vault}, nil
	}

	client := &mockChainClient{
		chain:                 common.ADAChain,
		blockScannerIsHealthy: true,
		gas:                   cosmos.ZeroUint(),
		cfg: config.BifrostChainConfiguration{
			BlockScanner: config.BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: 40,
			},
		},
		account: common.Account{},
		accounts: map[string]common.Account{
			vaultPubKeyEddsa.String(): account,
		},
		accountErrors: map[string]error{
			vaultPubKey.String(): fmt.Errorf("wrong pubkey used for ADA account lookup"),
		},
		chainHeight:        100,
		blockScannerHeight: 100,
	}

	reporter := newSolvencyReporter(client, bridge)
	reporter.setLastSolvencyCheckHeight(0)

	c.Assert(reporter.ShouldReport(fromBlockScanner, client.blockScannerHeight), Equals, true)

	batch, err := reporter.Collect(fromBlockScanner, client.blockScannerHeight)
	c.Assert(err, IsNil)
	c.Assert(batch, HasLen, 1)

	var exInfo ctypes.ExInfoSolvency
	c.Assert(json.Unmarshal([]byte(batch[0].Data), &exInfo), IsNil)
	c.Assert(exInfo.PubKey.Equals(vaultPubKey), Equals, true)
	c.Assert(exInfo.Coins, DeepEquals, account.Coins)
	c.Assert(client.lastAccountPubKey.Equals(vaultPubKeyEddsa), Equals, true)
	c.Assert(client.lastAccountHeight, IsNil)
}

func (s *SolvencySuite) TestADACollectUsesGasEstimateInMayachainUnits(c *C) {
	vaultPubKey := ctypes.GetRandomPubKey()
	vaultPubKeyEddsa, err := common.NewRandomPubKeyForChain(common.ADAChain)
	c.Assert(err, IsNil)

	walletAmount := cosmos.NewUint(1_900_000_000)
	vaultAmount := walletAmount.Add(cosmos.NewUint(100_000_000))
	vault := ctypes.Vault{
		PubKey:      vaultPubKey,
		PubKeyEddsa: vaultPubKeyEddsa,
		Coins:       common.NewCoins(common.NewCoin(common.ADAAsset, vaultAmount)),
	}
	account := common.Account{
		Coins: common.NewCoins(common.NewCoin(common.ADAAsset, walletAmount)),
	}

	bridge := &mayaMockBridge{}
	bridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
		return ctypes.Vaults{vault}, nil
	}

	client := &mockChainClient{
		chain:                 common.ADAChain,
		blockScannerIsHealthy: true,
		gas:                   common.ADAChain.NativeGasToMayachain(cosmos.NewUint(500_000)),
		cfg: config.BifrostChainConfiguration{
			SolvencyBlocks: 1,
			BlockScanner: config.BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: 40,
			},
		},
		accounts: map[string]common.Account{
			vaultPubKeyEddsa.String(): account,
		},
		chainHeight:        1,
		blockScannerHeight: 1,
	}

	reporter := newSolvencyReporter(client, bridge)
	reporter.setLastSolvencyCheckHeight(0)

	c.Assert(reporter.ShouldReport(fromBlockScanner, client.blockScannerHeight), Equals, true)

	batch, err := reporter.Collect(fromBlockScanner, client.blockScannerHeight)
	c.Assert(err, IsNil)
	c.Assert(batch, HasLen, 0)
}

// Before the network runs 1.135.0 it rejects solvency sent as MsgExInfo, so the
// dispatcher must send the same report as MsgSolvency; from 1.135.0 it sends
// MsgExInfo. Halt-chain reports are always MsgExInfo.
func (s *SolvencySuite) TestSendSolvencyMsgTypeFollowsNetworkVersion(c *C) {
	pubKey := ctypes.GetRandomPubKey()
	coins := common.Coins{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(12345)),
		common.NewCoin(common.BTCAsset.GetSyntheticAsset(), cosmos.ZeroUint()),
	}
	data, err := json.Marshal(ctypes.ExInfoSolvency{PubKey: pubKey, Coins: coins})
	c.Assert(err, IsNil)
	solvencyReport := ctypes.NewExInfo(ctypes.SolvencyExInfoReasonID, 120, common.BTCChain, string(data))
	haltReport := ctypes.NewExInfo(ctypes.HaltChainExInfoReasonID, 120, common.THORChain, `{}`)

	send := func(bridge *mayaMockBridge, exInfo ctypes.ExInfo) {
		d := &dispatcher{ctx: context.Background(), logger: zerolog.Nop(), mayachainBridge: bridge}
		c.Assert(d.sendExInfoToMayachain(exInfo), IsNil)
	}
	v134 := semver.MustParse("1.134.0")
	v135 := semver.MustParse("1.135.0")

	// network on 1.134.0: MsgSolvency with the report's height, chain, vault and
	// non-empty coins, matching what a 1.134 bifrost sends
	bridge := &mayaMockBridge{version: &v134}
	send(bridge, solvencyReport)
	c.Assert(bridge.getMsgs(), HasLen, 0)
	c.Assert(bridge.solvencyMsgs, HasLen, 1)
	got := bridge.solvencyMsgs[0]
	c.Assert(got.Height, Equals, int64(120))
	c.Assert(got.Chain.Equals(common.BTCChain), Equals, true)
	c.Assert(got.PubKey.Equals(pubKey), Equals, true)
	c.Assert(got.Coins.EqualsEx(coins.NoneEmpty()), Equals, true)

	// version lookup failure: MsgSolvency, which every network version accepts
	bridge = &mayaMockBridge{versionErr: fmt.Errorf("version unavailable")}
	send(bridge, solvencyReport)
	c.Assert(bridge.getMsgs(), HasLen, 0)
	c.Assert(bridge.solvencyMsgs, HasLen, 1)

	// network on 1.135.0: MsgExInfo
	bridge = &mayaMockBridge{version: &v135}
	send(bridge, solvencyReport)
	c.Assert(bridge.solvencyMsgs, HasLen, 0)
	msgs := bridge.getMsgs()
	c.Assert(msgs, HasLen, 1)
	c.Assert(msgs[0].ReasonID, Equals, int64(ctypes.SolvencyExInfoReasonID))

	// halt-chain reports are MsgExInfo on every version
	bridge = &mayaMockBridge{version: &v134}
	send(bridge, haltReport)
	c.Assert(bridge.solvencyMsgs, HasLen, 0)
	c.Assert(bridge.getMsgs(), HasLen, 1)
}
