package evm

import (
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/rs/zerolog"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/tokenlist"
)

type TokenDecimalsSuite struct{}

var _ = Suite(&TokenDecimalsSuite{})

func (s *TokenDecimalsSuite) TestResolveTokenDecimals(c *C) {
	log := zerolog.Nop()
	fail := func() (uint64, error) { return 0, errors.New("execution reverted") }
	six := func() (uint64, error) { return 6, nil }

	// a listed value wins, whatever the chain says or whether it answers
	d, err := ResolveTokenDecimals(6, fail, log)
	c.Assert(err, IsNil)
	c.Check(d, Equals, uint64(6))
	d, err = ResolveTokenDecimals(8, six, log)
	c.Assert(err, IsNil)
	c.Check(d, Equals, uint64(8))

	// unlisted: the on-chain value, and a failure is an error (was: 18)
	d, err = ResolveTokenDecimals(0, six, log)
	c.Assert(err, IsNil)
	c.Check(d, Equals, uint64(6))
	_, err = ResolveTokenDecimals(0, fail, log)
	c.Assert(err, NotNil)
}

// decimalsServer answers symbol() with "TKN" and decimals() with 6, or with a JSON-RPC
// error while failing is set.
func decimalsServer(c *C, failing *atomic.Bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		c.Assert(err, IsNil)
		var r struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		c.Assert(json.Unmarshal(body, &r), IsNil)
		c.Assert(r.Method, Equals, "eth_call")
		switch {
		case strings.Contains(string(r.Params), "0x95d89b41"): // symbol()
			_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x00000000000000000000000000000000000000000000000000000000000000200000000000000000000000000000000000000000000000000000000000000003544b4e0000000000000000000000000000000000000000000000000000000000"}`))
		case failing.Load():
			_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"execution reverted"}}`))
		default: // decimals() = 6
			_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x0000000000000000000000000000000000000000000000000000000000000006"}`))
		}
		c.Assert(err, IsNil)
	}))
}

func (s *TokenDecimalsSuite) TestTokenManagerDecimals(c *C) {
	var failing atomic.Bool
	failing.Store(true)
	server := decimalsServer(c, &failing)
	defer server.Close()
	client, err := ethclient.Dial(server.URL)
	c.Assert(err, IsNil)
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)

	listed := "0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48"   // listed with 6 decimals
	unlisted := "0xB0b86991c6218b36c1d19D4a2e9Eb0cE3606eB49" // listed without decimals
	list := []tokenlist.ERC20Token{
		{Address: listed, Symbol: "USDC", Decimals: 6},
		{Address: unlisted, Symbol: "TKN"},
	}
	tm, err := NewTokenManager(db, "test-decimals-", common.ETHAsset, 18, 10*time.Second, list, client, routerContractABI, erc20ContractABI)
	c.Assert(err, IsNil)

	// decimals() reverts: the listed token still gets its listed decimals
	meta, err := tm.GetTokenMeta(listed)
	c.Assert(err, IsNil)
	c.Check(meta.Decimal, Equals, uint64(6))

	// an unlisted value cannot be resolved: error, and nothing is cached as 18
	_, err = tm.GetTokenMeta(unlisted)
	c.Assert(err, NotNil)
	cached, err := tm.tokenDb.GetTokenMeta(unlisted)
	c.Assert(err, IsNil)
	c.Check(cached.IsEmpty(), Equals, true)

	// once the chain answers, the real value is resolved and cached
	failing.Store(false)
	meta, err = tm.GetTokenMeta(unlisted)
	c.Assert(err, IsNil)
	c.Check(meta.Decimal, Equals, uint64(6))
	c.Check(tm.ConvertAmount(unlisted, bigInt(1_000_000)).Uint64(), Equals, uint64(common.One))

	// a wrong cached value (an older bifrost cached a failure as 18) is corrected
	c.Assert(tm.SaveTokenMeta("USDC", listed, 18), IsNil)
	meta, err = tm.GetTokenMeta(listed)
	c.Assert(err, IsNil)
	c.Check(meta.Decimal, Equals, uint64(6))
	cached, err = tm.tokenDb.GetTokenMeta(listed)
	c.Assert(err, IsNil)
	c.Check(cached.Decimal, Equals, uint64(6))
}

func bigInt(v int64) *big.Int { return big.NewInt(v) }
