package evm

import (
	"encoding/json"
	"math/big"
	"os"
	"strings"

	etypes "github.com/ethereum/go-ethereum/core/types"

	. "gopkg.in/check.v1"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
)

type BSCSuite struct{}

var _ = Suite(&BSCSuite{})

// vaultValidator reports one address as a vault.
type vaultValidator struct {
	pubkeymanager.PubKeyValidator
	vault string
}

func (v vaultValidator) IsValidPoolAddress(addr string, _ common.Chain) (bool, common.ChainPoolInfo) {
	return strings.EqualFold(addr, v.vault), common.EmptyChainPoolInfo
}

const (
	bscTestVault = "0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da"
	bscTestUser  = "0x3fd2d4ce97b082d4bce3f9fee2a3d60668d2f473"
)

func (s *BSCSuite) TestNativeDust(c *C) {
	scanner := func(chain common.Chain) *EVMScanner {
		return &EVMScanner{
			cfg:       config.BifrostBlockScannerConfiguration{ChainID: chain},
			pubkeyMgr: vaultValidator{vault: bscTestVault},
		}
	}
	item := func(from string, asset common.Asset, amount uint64) *stypes.TxInItem {
		return &stypes.TxInItem{
			Sender: from,
			To:     bscTestVault,
			Coins:  common.Coins{common.NewCoin(asset, cosmos.NewUint(amount))},
		}
	}
	bsc := scanner(common.BSCChain)
	dust := common.BSCChain.DustThreshold().Uint64()
	c.Assert(dust, Equals, uint64(10_000))

	// below 0.0001 BNB from a user: dropped
	c.Check(bsc.isNativeDust(item(bscTestUser, common.BNBBEP20Asset, dust-1)), Equals, true)
	c.Check(bsc.isNativeDust(item(bscTestUser, common.BNBBEP20Asset, 0)), Equals, true)
	// at or above the threshold: observed
	c.Check(bsc.isNativeDust(item(bscTestUser, common.BNBBEP20Asset, dust)), Equals, false)
	c.Check(bsc.isNativeDust(item(bscTestUser, common.BNBBEP20Asset, dust+1)), Equals, false)
	// sent by a vault (outbound, cancel): always observed
	c.Check(bsc.isNativeDust(item(bscTestVault, common.BNBBEP20Asset, 1)), Equals, false)
	// tokens are not native dust
	token, err := common.NewAsset("BSC.USDT-0X55D398326F99059FF775485246999027B3197955")
	c.Assert(err, IsNil)
	c.Check(bsc.isNativeDust(item(bscTestUser, token, 1)), Equals, false)

	// ARB and AVAX have no threshold: nothing changes for them
	for _, chain := range []common.Chain{common.ARBChain, common.AVAXChain} {
		c.Check(scanner(chain).isNativeDust(item(bscTestUser, chain.GetGasAsset(), 1)), Equals, false, Commentf("%s", chain))
		c.Check(scanner(chain).isNativeDust(item(bscTestUser, chain.GetGasAsset(), 0)), Equals, false, Commentf("%s", chain))
	}
}

// TestBlockReceiptsMethod: BSC fetches a block's receipts with one
// eth_getBlockReceipts call, like ARB.
func (s *BSCSuite) TestBlockReceiptsMethod(c *C) {
	block := completenessBlock()
	called := ""
	e := receiptScanner(c, common.BSCChain, func(method string, _ []byte) string {
		called = method
		return `{"jsonrpc":"2.0","id":1,"result":[]}`
	})
	_, _, err := e.getTxIn(block)
	c.Assert(err, NotNil) // no receipt for the block's tx: retried
	c.Check(called, Equals, "eth_getBlockReceipts")
}

// TestFinalityConfig: BSC has a built-in rule, the finalized tag with 3
// confirmations as the voted value (THORNode hardcodes 3), so an operator cannot
// change the finalise height its observations carry; the shipped settings resolve
// to the same rule.
func (s *BSCSuite) TestFinalityConfig(c *C) {
	want := confirmationPolicy{mode: finalityFinalized, confirmations: 3}
	c.Check(defaultConfirmationPolicies[common.BSCChain], Equals, want)

	for _, cfg := range []config.BifrostChainConfiguration{
		{ChainID: common.BSCChain},
		{ChainID: common.BSCChain, Finality: "finalized", Confirmations: 3},
	} {
		policy, err := resolveConfirmationPolicy(cfg)
		c.Assert(err, IsNil, Commentf("%+v", cfg))
		c.Check(policy, Equals, want)
	}

	// the mocknet override (every node runs the same compose file)
	if common.CurrentChainNetwork == common.MockNet {
		policy, err := resolveConfirmationPolicy(config.BifrostChainConfiguration{
			ChainID: common.BSCChain, Finality: "confirmations", Confirmations: 2,
		})
		c.Assert(err, IsNil)
		c.Check(policy, Equals, confirmationPolicy{mode: finalityConfirmations, confirmations: 2})
	}
}

// TestSignerChainID: a BSC scanner recovers senders only for its own chain id.
func (s *BSCSuite) TestSignerChainID(c *C) {
	signer := newScannerSigner(common.BSCChain, big.NewInt(56))
	c.Check(signer.ChainID().Int64(), Equals, int64(56))
}

// TestBSCHeaderHash: reorg detection compares the hash the client computes for a
// header with the next block's parent hash, so the client's go-ethereum fork must hash
// current BSC headers (with the blob, beacon-root and requests fields) exactly as BSC
// does. Fixture: a finalized BSC mainnet block from eth_getBlockByNumber, block
// 0x7973389 (transaction list emptied; transactionsRoot is kept).
func (s *BSCSuite) TestBSCHeaderHash(c *C) {
	raw, err := os.ReadFile("test/bsc_mainnet_header.json")
	c.Assert(err, IsNil)
	var header etypes.Header
	c.Assert(json.Unmarshal(raw, &header), IsNil)
	var want struct {
		Hash string `json:"hash"`
	}
	c.Assert(json.Unmarshal(raw, &want), IsNil)
	c.Check(header.Hash().Hex(), Equals, want.Hash)
}
