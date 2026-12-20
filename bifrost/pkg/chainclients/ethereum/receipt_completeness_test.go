package ethereum

import (
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"time"

	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	. "gopkg.in/check.v1"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/config"
)

type ETHReceiptCompletenessSuite struct{}

var _ = Suite(&ETHReceiptCompletenessSuite{})

// TestMissingReceiptRetriesBlock: a receipt the rpc does not have yet (not found)
// used to make fromTxToTxIn return nil, silently dropping the tx; it now fails the
// block so the scanner retries it.
func (s *ETHReceiptCompletenessSuite) TestMissingReceiptRetriesBlock(c *C) {
	for _, answer := range []string{
		`{"jsonrpc":"2.0","id":1,"result":null}`,
		`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"timeout"}}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			_, err := rw.Write([]byte(answer))
			c.Assert(err, IsNil)
		}))
		client, err := ethclient.Dial(server.URL)
		c.Assert(err, IsNil)
		e := &ETHScanner{
			cfg:    config.BifrostBlockScannerConfiguration{HTTPRequestTimeout: time.Second},
			client: client,
		}
		to := ecommon.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da")
		tx := etypes.NewTransaction(0, to, big.NewInt(1), 21000, big.NewInt(1), nil)
		block := etypes.NewBlockWithHeader(&etypes.Header{Number: big.NewInt(10)}).WithBody(etypes.Body{Transactions: []*etypes.Transaction{tx}})

		item, err := e.fromTxToTxIn(block, tx)
		c.Check(item, IsNil)
		c.Assert(err, NotNil, Commentf("%s", answer))
		c.Check(errors.Is(err, evm.ErrRetryBlock), Equals, true)
		c.Check(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%s", err))
		server.Close()
	}
}
