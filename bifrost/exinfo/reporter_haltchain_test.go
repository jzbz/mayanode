package exinfo

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/blang/semver"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain"
	ctypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
	. "gopkg.in/check.v1"
)

type HaltChainSuite struct{}

var _ = Suite(&HaltChainSuite{})

// mockChainClient is a mock that satisfies the chainclients.ChainClient interface
type mockChainClient struct {
	chain                 common.Chain
	cfg                   config.BifrostChainConfiguration
	gas                   cosmos.Uint
	account               common.Account
	accounts              map[string]common.Account
	accountErrors         map[string]error
	lastAccountHeight     *big.Int
	lastAccountPubKey     common.PubKey
	err                   error
	blockScannerHeight    int64
	blockScannerIsHealthy bool
	chainHeight           int64
	getHeightCalls        atomic.Int64
}

func (m *mockChainClient) GetChain() common.Chain                      { return m.chain }
func (m *mockChainClient) GetConfig() config.BifrostChainConfiguration { return m.cfg }
func (m *mockChainClient) GetCurrentGas() cosmos.Uint                  { return m.gas }
func (m *mockChainClient) GetAccount(pk common.PubKey, height *big.Int) (common.Account, error) {
	m.lastAccountPubKey = pk
	if height != nil {
		m.lastAccountHeight = new(big.Int).Set(height)
	} else {
		m.lastAccountHeight = nil
	}
	if m.accounts != nil {
		if acct, ok := m.accounts[pk.String()]; ok {
			if m.accountErrors != nil {
				if err, ok := m.accountErrors[pk.String()]; ok {
					return acct, err
				}
			}
			return acct, m.err
		}
	}
	if m.accountErrors != nil {
		if err, ok := m.accountErrors[pk.String()]; ok {
			return m.account, err
		}
	}
	return m.account, m.err
}

func (m *mockChainClient) GetVaultAccount(vault ctypes.Vault, height *big.Int) (common.Account, error) {
	accountPubKey, err := vault.AlgoPubKey(m.chain)
	if err != nil {
		return common.Account{}, err
	}
	if m.chain.Equals(common.ADAChain) {
		height = nil
	}
	return m.GetAccount(accountPubKey, height)
}
func (m *mockChainClient) GetBlockScannerHeight() (int64, error) { return m.blockScannerHeight, nil }
func (m *mockChainClient) IsBlockScannerHealthy() bool           { return m.blockScannerIsHealthy }
func (m *mockChainClient) Start(globalTxsQueue chan types.TxIn, globalErrataQueue chan types.ErrataBlock, exInfoDispatcher ExInfoDispatcher) {
}
func (m *mockChainClient) Stop() {}
func (m *mockChainClient) GetHeight() (int64, error) {
	m.getHeightCalls.Add(1)
	return m.chainHeight, nil
}
func (m *mockChainClient) OnObservedTxIn(txIn types.TxInItem, blockHeight int64) {}
func (m *mockChainClient) GetAccountByAddress(address string, _ *big.Int) (common.Account, error) {
	return m.account, nil
}
func (b *mockChainClient) ConfirmationCountReady(txIn types.TxIn) bool { return true }
func (b *mockChainClient) GetConfirmationCount(txIn types.TxIn) int64  { return 0 }
func (b *mockChainClient) GetLatestTxForVault(vault string) (string, string, error) {
	return "", "", nil
}

func (b *mockChainClient) SignTx(tx types.TxOutItem, height int64) ([]byte, []byte, *types.TxInItem, error) {
	return nil, nil, nil, nil
}

func (b *mockChainClient) BroadcastTx(_ types.TxOutItem, _ []byte) (string, error) { return "", nil }

func (m *mockChainClient) GetAddress(poolPubKey common.PubKey) string {
	addr, _ := mayachain.GetRandomPubKey().GetAddress(m.chain)
	return addr.String()
}

func (m *mockChainClient) GetGasEstimateForSolvency() cosmos.Uint {
	return m.gas
}

type mimirMap struct {
	mimir map[string]int64
	mu    sync.Mutex
}

func (mm *mimirMap) set(key string, value int64) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	if mm.mimir == nil {
		mm.mimir = map[string]int64{}
	}
	lowerKey := strings.ToUpper(key)
	mm.mimir[lowerKey] = value
}

func (mm *mimirMap) lookup(key string) (int64, bool) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	lowerKey := strings.ToUpper(key)
	value, ok := mm.mimir[lowerKey]
	return value, ok
}

func (mm *mimirMap) get(key string) int64 {
	value, ok := mm.lookup(key)
	if !ok {
		return -1
	}
	return value
}

func (mm *mimirMap) items() map[string]int64 {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	copyMimir := make(map[string]int64, len(mm.mimir))
	maps.Copy(copyMimir, mm.mimir)
	return copyMimir
}

func (mm *mimirMap) clear() {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	mm.mimir = map[string]int64{}
}

func (mm *mimirMap) setZeros() {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	zeros := make(map[string]int64, len(mm.mimir))
	for key := range mm.mimir {
		zeros[key] = 0
	}
	mm.mimir = zeros
}

func (mm *mimirMap) setFull(full map[string]int64) {
	mm.mu.Lock()
	defer mm.mu.Unlock()
	mm.mimir = map[string]int64{}
	for k, v := range full {
		mm.mimir[strings.ToUpper(k)] = v
	}
}

// mockMayachainBridge is a mock for the bridge
type mayaMockBridge struct {
	mayaclient.MayachainBridge
	getAsgardsFunc       func() (ctypes.Vaults, error)
	fetchNodeStatusFunc  func() (ctypes.NodeStatus, error)
	broadcastFunc        func(...sdk.Msg) (common.TxID, error)
	broadcastContextFunc func(context.Context, ...sdk.Msg) (common.TxID, error)
	blockHeight          int64
	msgs                 []ctypes.MsgExInfo
	solvencyMsgs         []ctypes.MsgSolvency
	version              *semver.Version
	versionErr           error
	mimir                mimirMap
	mu                   sync.Mutex
}

func (m *mayaMockBridge) GetAsgards() (ctypes.Vaults, error) {
	return m.getAsgardsFunc()
}

func (m *mayaMockBridge) FetchNodeStatus() (ctypes.NodeStatus, error) {
	if m.fetchNodeStatusFunc != nil {
		return m.fetchNodeStatusFunc()
	}
	return ctypes.NodeStatus_Active, nil
}

func (b *mayaMockBridge) GetExInfoMsg(exInfo ctypes.ExInfo) sdk.Msg {
	addr := ctypes.GetRandomBaseAddress()
	signer, _ := addr.AccAddress()
	msg, _ := ctypes.NewMsgExInfo(exInfo, signer)
	return msg
}

// GetMayachainVersion defaults to 1.135.0, where solvency is sent as MsgExInfo.
func (b *mayaMockBridge) GetMayachainVersion() (semver.Version, error) {
	if b.versionErr != nil {
		return semver.Version{}, b.versionErr
	}
	if b.version != nil {
		return *b.version, nil
	}
	return semver.MustParse("1.135.0"), nil
}

func (b *mayaMockBridge) GetSolvencyMsg(height int64, chain common.Chain, pubKey common.PubKey, coins common.Coins) sdk.Msg {
	addr := ctypes.GetRandomBaseAddress()
	signer, _ := addr.AccAddress()
	msg, err := ctypes.NewMsgSolvency(chain, pubKey, coins.NoneEmpty(), height, signer)
	if err != nil {
		return nil
	}
	return msg
}

func (b *mayaMockBridge) Broadcast(msgs ...sdk.Msg) (common.TxID, error) {
	if b.broadcastFunc != nil {
		return b.broadcastFunc(msgs...)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if solvency, ok := msgs[0].(*ctypes.MsgSolvency); ok {
		b.solvencyMsgs = append(b.solvencyMsgs, *solvency)
		return "0x123", nil
	}
	msg, _ := msgs[0].(*ctypes.MsgExInfo)
	if b.msgs == nil {
		b.msgs = []ctypes.MsgExInfo{*msg}
	} else {
		for _, m := range b.msgs {
			if msg.ReasonID == m.ReasonID && msg.Height == m.Height && msg.Chain == m.Chain && msg.Data == m.Data {
				// tx already signed - ignore
				return "", nil
			}
		}
		b.msgs = append(b.msgs, *msg)
	}
	return "0x123", nil
}

func (b *mayaMockBridge) BroadcastWithContext(ctx context.Context, msgs ...sdk.Msg) (common.TxID, error) {
	if b.broadcastContextFunc != nil {
		return b.broadcastContextFunc(ctx, msgs...)
	}
	return b.Broadcast(msgs...)
}

func (b *mayaMockBridge) GetMimir(key string) (int64, error) {
	return b.mimir.get(key), nil
}

func (b *mayaMockBridge) GetMimirWithRef(template, ref string) (int64, error) {
	key := fmt.Sprintf(template, ref)
	return b.GetMimir(key)
}

func (b *mayaMockBridge) GetBlockHeight() (int64, error) {
	return b.blockHeight, nil
}

func (b *mayaMockBridge) clearMsgs() {
	b.getMsgs()
}

func (b *mayaMockBridge) hasMsgs() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.msgs) > 0
}

func (b *mayaMockBridge) getMsgs() []ctypes.MsgExInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	copyMsgs := b.msgs
	b.msgs = nil
	return copyMsgs
}

type mockTCChainClient struct {
	mockChainClient
	mimir mimirMap
}

type mayaMockBridgeWithHandler struct {
	mayaMockBridge
}

func (b *mayaMockBridgeWithHandler) GetBlockHeight() (int64, error) {
	return 69, nil
}

func (tc *mockTCChainClient) GetTHORChainMimir() (map[string]int64, error) {
	return tc.mimir.items(), nil
}

// mimic the ExInfo handler in Mayanode
func (b *mayaMockBridgeWithHandler) handleMsgs(c *C) []ctypes.MsgExInfo {
	allMsgs := b.getMsgs()
	msgs := []ctypes.MsgExInfo{}
	for _, msg := range allMsgs {
		// ignore other ReasonIDs (eg solvency)
		if msg.ReasonID != ctypes.HaltChainExInfoReasonID {
			continue
		}
		msgs = append(msgs, msg)
		haltExInfo := ctypes.ExInfoHaltChain{}
		c.Assert(json.Unmarshal([]byte(msg.Data), &haltExInfo), IsNil)
		var mimirHaltKey string
		if msg.Chain.Equals(common.THORChain) {
			mimirHaltKey = "HaltTHORTrading"
		} else {
			mimirHaltKey = fmt.Sprintf("Halt%sChainAgg", msg.Chain)
		}
		mimirHalt := b.mimir.get(mimirHaltKey)
		if mimirHalt == 1 || (mimirHalt > 1) == haltExInfo.Halt {
			// THORChain halted manually or halt already set to desired state
			return msgs
		}
		var err error
		newMimirValue := int64(0)
		if haltExInfo.Halt {
			newMimirValue, err = b.GetBlockHeight()
			c.Assert(err, IsNil)
		}
		b.mimir.set(mimirHaltKey, newMimirValue)
	}
	return msgs
}

func resetMimir(maya *mayaMockBridgeWithHandler, tc *mockTCChainClient) {
	maya.mimir.clear()
	maya.mimir.set("HaltTHORTrading", 0)
	tc.mimir.clear()
}

func (s *HaltChainSuite) SetUpSuite(c *C) {
	config.Init()
	ctypes.SetupConfigForTest()
}

func (s *HaltChainSuite) TestHaltChain(c *C) {
	// speed up Mayachain for quick tests
	constants.MayachainBlockTime = 100 * time.Millisecond

	halt := true
	unhalt := false
	client := &mockTCChainClient{}
	client.chain = common.THORChain
	client.chainHeight = 99
	client.blockScannerHeight = 98
	client.gas = cosmos.NewUint(10)
	chains := map[common.Chain]ChainClient{client.chain: client}
	testCases := []struct {
		name               string
		tcMimir, mayaMimir map[string]int64
		expectReport       bool
		expectedHeight     int64
		expectedChain      common.Chain
		expectedHaltValue  bool
		expectedError      string
		expectedMayaMimir  map[string]int64
	}{
		{
			name:              "1. TC HaltChainGlobal = 50 -> should halt -> MC HaltTHORTrading = 69",
			tcMimir:           map[string]int64{"HaltChainGlobal": 50}, // halted in the past
			expectReport:      true,
			expectedHaltValue: halt,
			expectedChain:     common.THORChain,
			expectedMayaMimir: map[string]int64{"HaltTHORTrading": 69},
		},
		{
			name:              "2. TC HaltChainGlobal = 0, MC HaltTHORTrading = 50 -> should un-halt -> MC HaltTHORTrading = 0",
			mayaMimir:         map[string]int64{"HaltTHORTrading": 50},
			expectReport:      true,
			expectedHaltValue: unhalt,
			expectedChain:     common.THORChain,
			expectedMayaMimir: map[string]int64{"HaltTHORTrading": 0},
		},
		{
			name: "3. TC NodePauseChainGlobal = 50 - in the past -> should not send exinfo",
			// if NodePauseChainGlobal is X, and the THORChain block height is X-1, then the NodePauseChainGlobal halts
			tcMimir:      map[string]int64{"NodePauseChainGlobal": 50}, // halted in the past
			expectReport: false,
		},
		{
			name:              "4. TC NodePauseChainGlobal = 100 - in the future -> should halt -> MC HaltTHORTrading = 69",
			tcMimir:           map[string]int64{"NodePauseChainGlobal": 100}, // halt in the future
			expectReport:      true,
			expectedHaltValue: halt,
			expectedChain:     common.THORChain,
			expectedMayaMimir: map[string]int64{"HaltTHORTrading": 69},
		},
		{
			name:         "4b. TC NodePauseChainGlobal = 99 (== tcHeight) -> pause window expired, should not halt",
			tcMimir:      map[string]int64{"NodePauseChainGlobal": 99}, // equal to tcHeight means expired
			expectReport: false,
		},
		{
			name:              "5. TC HaltChainGlobal -> should halt -> MC HaltTHORTrading = 69",
			tcMimir:           map[string]int64{"HaltChainGlobal": 1},
			expectReport:      true,
			expectedHaltValue: halt,
			expectedChain:     common.THORChain,
			expectedMayaMimir: map[string]int64{"HaltTHORTrading": 69},
		},
		{
			name:         "6. TC HaltTrading -> should not send exinfo",
			tcMimir:      map[string]int64{"HaltTrading": 1},
			expectReport: false,
		},
		{
			name:              "7. TC HaltTHORChain -> should halt -> MC HaltTHORTrading = 69",
			tcMimir:           map[string]int64{"HaltTHORChain": 1},
			expectReport:      true,
			expectedHaltValue: halt,
			expectedChain:     common.THORChain,
			expectedMayaMimir: map[string]int64{"HaltTHORTrading": 69},
		},
		{
			name:              "8. TC HaltAvaxChain -> should halt -> HaltAvaxChainAgg = 69", // Halt<chain>Chain, Halt<chain>Trading, SolvencyHalt<chain>Chain
			tcMimir:           map[string]int64{"HaltAvaxChain": 1},
			expectReport:      true,
			expectedHaltValue: halt,
			expectedChain:     common.AVAXChain,
			expectedMayaMimir: map[string]int64{"HaltAvaxChainAgg": 69},
		},
		{
			name:         "9. TC HaltBCHTrading -> should not report anything", // BCH is a MAYAChain chain now: THORChain's BCH halts do not drive it
			tcMimir:      map[string]int64{"HaltBCHTrading": 1},
			expectReport: false,
		},
		{
			name:              "10. TC SolvencyHaltAVAXChain -> should set -> HaltAVAXChainAgg = 69", // Halt<chain>Chain, Halt<chain>Trading, SolvencyHalt<chain>Chain
			tcMimir:           map[string]int64{"SolvencyHaltAVAXChain": 1},
			expectReport:      true,
			expectedHaltValue: halt,
			expectedChain:     common.AVAXChain,
			expectedMayaMimir: map[string]int64{"HaltAVAXChainAgg": 69},
		},
		{
			name:         "10b. TC SolvencyHaltBSCChain -> should not report anything", // BSC is a MAYAChain chain since 1.136.0, with its own BSC node
			tcMimir:      map[string]int64{"SolvencyHaltBSCChain": 1, "HaltBSCTrading": 1},
			expectReport: false,
		},
		{
			name:         "11. TC HaltETHTrading -> should not report anything", // we have our own ETH node, we don't care about TC ETH state
			tcMimir:      map[string]int64{"HaltETHTrading": 1},
			expectReport: false,
		},
		{
			name:         "12. TC SolvencyHaltETHChain -> should not report anything", // we have our own ETH node, we don't care about TC ETH state
			tcMimir:      map[string]int64{"SolvencyHaltETHChain": 1},
			expectReport: false,
		},
		{
			name:              "13. TC multiple halts -> should halt -> HaltTHORTrading = 69",
			tcMimir:           map[string]int64{"HaltChainGlobal": 50, "HaltTrading": 51, "HaltTHORChain": 52, "NodePauseChainGlobal": 53},
			expectReport:      true,
			expectedHaltValue: halt,
			expectedChain:     common.THORChain,
			expectedMayaMimir: map[string]int64{"HaltTHORTrading": 69},
		},
		{
			name:         "14. TC multiple halts, TC on Maya halted -> should not report anything",
			tcMimir:      map[string]int64{"HaltChainGlobal": 50, "HaltTrading": 0, "HaltTHORChain": 0, "NodePauseChainGlobal": 53},
			mayaMimir:    map[string]int64{"HaltTHORTrading": 69},
			expectReport: false,
		},
		{
			name:              "15. TC multiple halts cleared, TC on Maya halted -> should un-halt -> HaltTHORTrading = 0",
			tcMimir:           map[string]int64{"HaltChainGlobal": 0, "HaltTrading": 0, "HaltTHORChain": 0, "NodePauseChainGlobal": 53},
			mayaMimir:         map[string]int64{"HaltTHORTrading": 69},
			expectReport:      true,
			expectedHaltValue: unhalt,
			expectedChain:     common.THORChain,
			expectedMayaMimir: map[string]int64{"HaltTHORTrading": 0},
		},
		{
			name:              "16. TC multiple AVAX halts -> should halt AVAX -> HaltAvaxChainAgg = 69",
			tcMimir:           map[string]int64{"HaltAvaxChain": 50, "HaltAvaxTrading": 51, "SolvencyHaltAvaxChain": 52},
			expectReport:      true,
			expectedHaltValue: halt,
			expectedChain:     common.AVAXChain,
			expectedMayaMimir: map[string]int64{"HaltAvaxChainAgg": 69},
		},
		{
			name:         "17. TC multiple AVAX halts, AVAX on Maya halted -> should not report anything",
			tcMimir:      map[string]int64{"HaltAvaxChain": 0, "HaltAvaxTrading": 0, "SolvencyHaltAvaxChain": 52},
			mayaMimir:    map[string]int64{"HaltAvaxChainAgg": 69},
			expectReport: false,
		},
		{
			name:              "18. TC multiple AVAX halts cleared, AVAX on Maya halted -> should unhalt AVAX -> HaltAvaxChainAgg = 0",
			tcMimir:           map[string]int64{"HaltAvaxChain": 0, "HaltAvaxTrading": 0, "SolvencyHaltAvaxChain": 0},
			mayaMimir:         map[string]int64{"HaltAvaxChainAgg": 69},
			expectReport:      true,
			expectedHaltValue: unhalt,
			expectedChain:     common.AVAXChain,
			expectedMayaMimir: map[string]int64{"HaltAvaxChainAgg": 0},
		},
	}

	asgards := ctypes.Vaults{ctypes.Vault{PubKey: ctypes.GetRandomPubKey()}}
	finishedCnt := 0
	for haltTHORChain := range 2 {
		for _, tc := range testCases {
			c.Log(fmt.Sprintf("Test (HaltTHORChain=%d): %s", haltTHORChain, tc.name))
			fmt.Printf("Test (HaltTHORChain=%d): %s\n", haltTHORChain, tc.name)
			expectReport := tc.expectReport
			if haltTHORChain > 0 && tc.expectedChain.Equals(common.THORChain) {
				expectReport = false
			}
			mockBridge := &mayaMockBridgeWithHandler{}
			mockBridge.getAsgardsFunc = func() (ctypes.Vaults, error) {
				return asgards, nil
			}
			// set up the initial environment
			resetMimir(mockBridge, client)
			mockBridge.mimir.setFull(tc.mayaMimir)
			client.mimir.setFull(tc.tcMimir)

			// set haltTHORChain mimir on maya
			mockBridge.mimir.set("HaltTHORChain", int64(haltTHORChain))

			// helper functions
			verifyReport := func(height int64, chain common.Chain, ReasonID int64, data string) {
				exHaltChain := ctypes.ExInfoHaltChain{}
				c.Assert(json.Unmarshal([]byte(data), &exHaltChain), IsNil)
				c.Assert(int(ReasonID), Equals, int(ctypes.HaltChainExInfoReasonID))
				c.Assert(height, Equals, tc.expectedHeight)
				c.Assert(chain, Equals, tc.expectedChain)
				c.Assert(exHaltChain.Halt, Equals, tc.expectedHaltValue)
			}
			verifyCollected := func(allExInfo []ctypes.ExInfo, expectReport bool) {
				if expectReport {
					c.Assert(allExInfo, HasLen, 1)
					ex := allExInfo[0]
					verifyReport(ex.Height, ex.Chain, ex.ReasonID, ex.Data)
				} else {
					c.Assert(allExInfo, HasLen, 0)
				}
			}
			verifyMimir := func() {
				for key, expVal := range tc.expectedMayaMimir {
					resVal := mockBridge.mimir.get(key)
					c.Assert(resVal, Equals, expVal)
				}
			}
			verifyResults := func(expectReport bool) {
				// wait for message to arrive; widened because the async dispatcher
				// can take longer under CI load. The loop still exits immediately
				// once messages arrive.
				for range 60 {
					time.Sleep(constants.MayachainBlockTime / 15)
					if mockBridge.hasMsgs() {
						break
					}
				}
				// simulate message handling in mayanode
				msgs := mockBridge.handleMsgs(c)
				if expectReport {
					c.Assert(msgs, HasLen, 1)
					msg := msgs[0]
					verifyReport(msg.Height, msg.Chain, msg.ReasonID, msg.Data)
					verifyMimir()
				} else {
					c.Assert(msgs, HasLen, 0)
				}
			}

			// create reporter
			reporter := newHaltChainReporter(client, mockBridge)

			// test Collect
			allExInfo, err := reporter.Collect(fromBlockScanner, client.blockScannerHeight)
			if tc.expectedError != "" {
				c.Assert(err, NotNil)
				c.Assert(err.Error(), Equals, tc.expectedError)
			} else {
				c.Assert(err, IsNil)
			}

			// verify Collect results
			tc.expectedHeight = client.blockScannerHeight
			verifyCollected(allExInfo, expectReport)

			// test full ExInfo Dispatcher (with running halt_chain runner)
			func() {
				stopper := make(chan struct{})
				wg := sync.WaitGroup{}
				defer func() {
					close(stopper)
					wg.Wait()
				}()

				// set up the initial environment
				resetMimir(mockBridge, client)
				mockBridge.mimir.setFull(tc.mayaMimir)
				mockBridge.mimir.set("HaltTHORChain", int64(haltTHORChain))
				client.mimir.setFull(tc.tcMimir)

				// prepare dispatcher
				dispatcher := NewDispatcher(chains, mockBridge, nil, stopper, &wg)

				// now trigger exinfo checks
				// if TC is halted on Maya, runner will trigger exinfo, otherwise we simulate triggering from block scanner
				if mockBridge.mimir.get("HaltTHORTrading") <= 1 {
					dispatcher.Process(client.chain, 0) // 0 - let the dispatcher fetch the blockscanner height
					// bockscanner sends fetch height
					tc.expectedHeight = client.blockScannerHeight
				} else {
					// runner sends the real chain height
					tc.expectedHeight = client.chainHeight
				}

				// verify processed message results (maya mimir values)
				verifyResults(expectReport)

				// if we halted any chain, try to unhalt now
				if expectReport && tc.expectedHaltValue == halt {
					client.mimir.setZeros() // set all TC mimirs to 0

					// if TC is halted on Maya, runner will trigger exinfo, otherwise we simulate triggering from block scanner
					if mockBridge.mimir.get("HaltTHORTrading") <= 1 {
						dispatcher.Process(client.chain, 0) // 0 - let the dispatcher fetch the blockscanner height
						// bockscanner sends fetch height
						tc.expectedHeight = client.blockScannerHeight
					} else {
						// runner sends the real chain height
						tc.expectedHeight = client.chainHeight
					}

					tc.expectedHaltValue = unhalt
					// set all expected mimirs to zero values as we expect unhalt
					zeroMayaMimir := make(map[string]int64, len(tc.expectedMayaMimir))
					for key := range tc.expectedMayaMimir {
						zeroMayaMimir[key] = 0
					}
					tc.expectedMayaMimir = zeroMayaMimir

					verifyResults(tc.expectReport)
				}
			}()
			finishedCnt++
		}
	}
	totalExpected := len(testCases) * 2
	fmt.Printf("Halt Chain ExInfo Tests Finished: %d / %d\n", finishedCnt, totalExpected)
}
