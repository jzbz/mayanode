package evm

import (
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/blang/semver"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	ethclient "github.com/ethereum/go-ethereum/ethclient"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
)

type ReceiptCompletenessSuite struct{}

var _ = Suite(&ReceiptCompletenessSuite{})

// receiptScanner returns a scanner whose rpc answers receipt requests with respond.
func receiptScanner(c *C, chain common.Chain, respond func(method string, raw []byte) string) *EVMScanner {
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		c.Assert(err, IsNil)
		method := ""
		if body[0] == '[' {
			var reqs []struct {
				Method string `json:"method"`
			}
			c.Assert(json.Unmarshal(body, &reqs), IsNil)
			method = reqs[0].Method
		} else {
			var r struct {
				Method string `json:"method"`
			}
			c.Assert(json.Unmarshal(body, &r), IsNil)
			method = r.Method
		}
		_, err = rw.Write([]byte(respond(method, body)))
		c.Assert(err, IsNil)
	}))
	c.Assert(server, NotNil)
	ethClient, err := ethclient.Dial(server.URL)
	c.Assert(err, IsNil)
	storage, err := blockscanner.NewBlockScannerStorage("", config.LevelDBOptions{})
	c.Assert(err, IsNil)
	bma, err := evm.NewLevelDBBlockMetaAccessor("bm-", "st-", storage.GetInternalDb())
	c.Assert(err, IsNil)
	return &EVMScanner{
		cfg: config.BifrostBlockScannerConfiguration{
			ChainID:              chain,
			TransactionBatchSize: 10,
			HTTPRequestTimeout:   time.Second,
		},
		m:                 GetMetricForTest(c),
		ethClient:         ethClient,
		blockMetaAccessor: bma,
		bridge:            versionBridge{version: semver.MustParse("1.136.0"), mimir: map[string]int64{}},
		eipSigner:         newScannerSigner(chain, big.NewInt(1)),
	}
}

func completenessBlock() *etypes.Block {
	to := ecommon.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da")
	tx := etypes.NewTransaction(0, to, big.NewInt(1), 21000, big.NewInt(1), nil)
	return etypes.NewBlockWithHeader(&etypes.Header{Number: big.NewInt(10)}).WithBody(etypes.Body{Transactions: []*etypes.Transaction{tx}})
}

// TestBatchReceiptMissingRetriesBlock: a per-tx receipt error or null result used to
// skip the tx (its deposit was lost); it now fails the block so it is retried.
func (s *ReceiptCompletenessSuite) TestBatchReceiptMissingRetriesBlock(c *C) {
	block := completenessBlock()
	for _, answer := range []string{
		`[{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"header not found"}}]`,
		`[{"jsonrpc":"2.0","id":1,"result":null}]`,
	} {
		e := receiptScanner(c, common.AVAXChain, func(method string, _ []byte) string {
			c.Assert(method, Equals, "eth_getTransactionReceipt")
			return answer
		})
		_, _, err := e.getTxIn(block)
		c.Assert(err, NotNil, Commentf("%s", answer))
		c.Check(errors.Is(err, evm.ErrRetryBlock), Equals, true, Commentf("%s", err))
		c.Check(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%s", err))
	}
}

// TestBlockReceiptsTruncatedRetriesBlock: eth_getBlockReceipts (ARB) returning fewer
// receipts than transactions used to process what came back; it now fails the block.
func (s *ReceiptCompletenessSuite) TestBlockReceiptsTruncatedRetriesBlock(c *C) {
	block := completenessBlock()
	e := receiptScanner(c, common.ARBChain, func(method string, _ []byte) string {
		c.Assert(method, Equals, "eth_getBlockReceipts")
		return `{"jsonrpc":"2.0","id":1,"result":[]}`
	})
	_, _, err := e.getTxIn(block)
	c.Assert(err, NotNil)
	c.Check(errors.Is(err, evm.ErrRetryBlock), Equals, true)
	c.Check(btypes.IsRetryableBlockScanError(err), Equals, true)
}

// TestBlockReceiptsFromAnotherForkRetriesBlock: an eth_getBlockReceipts answer whose
// receipt has the right tx hash and height but another block's hash comes from
// another fork (its status and logs may differ); it fails the block.
func (s *ReceiptCompletenessSuite) TestBlockReceiptsFromAnotherForkRetriesBlock(c *C) {
	block := completenessBlock()
	tx := block.Transactions()[0]
	raw, err := json.Marshal([]*etypes.Receipt{{
		Type: etypes.LegacyTxType, Status: etypes.ReceiptStatusSuccessful, Logs: []*etypes.Log{},
		TxHash: tx.Hash(), BlockHash: ecommon.HexToHash("0xdead"), BlockNumber: block.Number(),
	}})
	c.Assert(err, IsNil)
	e := receiptScanner(c, common.ARBChain, func(method string, _ []byte) string {
		c.Assert(method, Equals, "eth_getBlockReceipts")
		return `{"jsonrpc":"2.0","id":1,"result":` + string(raw) + `}`
	})
	_, _, err = e.getTxIn(block)
	c.Assert(err, NotNil)
	c.Check(errors.Is(err, evm.ErrRetryBlock), Equals, true, Commentf("%s", err))
}
