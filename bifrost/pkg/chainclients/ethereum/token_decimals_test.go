package ethereum

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/common/tokenlist"
	"gitlab.com/mayachain/mayanode/config"
)

type ETHTokenDecimalsSuite struct{}

var _ = Suite(&ETHTokenDecimalsSuite{})

// TestGetTokenMetaDecimals: decimals come from the token list, and a failed
// decimals() lookup is never cached as 18.
func (s *ETHTokenDecimalsSuite) TestGetTokenMetaDecimals(c *C) {
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		c.Assert(err, IsNil)
		var r struct {
			Params json.RawMessage `json:"params"`
		}
		c.Assert(json.Unmarshal(body, &r), IsNil)
		if strings.Contains(string(r.Params), "0x95d89b41") { // symbol()
			_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x00000000000000000000000000000000000000000000000000000000000000200000000000000000000000000000000000000000000000000000000000000004555344430000000000000000000000000000000000000000000000000000000000"}`))
		} else { // decimals() always reverts
			_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"execution reverted"}}`))
		}
		c.Assert(err, IsNil)
	}))
	defer server.Close()
	client, err := ethclient.Dial(server.URL)
	c.Assert(err, IsNil)
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)
	tokens, err := evm.NewLevelDBTokenMeta(db, prefixTokenMeta)
	c.Assert(err, IsNil)
	_, erc20ABI, err := evm.GetContractABI(routerContractABI, erc20ContractABI)
	c.Assert(err, IsNil)

	listed := "0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48"
	unlisted := "0xB0b86991c6218b36c1d19D4a2e9Eb0cE3606eB49"
	e := &ETHScanner{
		cfg:      config.BifrostBlockScannerConfiguration{HTTPRequestTimeout: 10 * time.Second},
		client:   client,
		tokens:   tokens,
		erc20ABI: erc20ABI,
		whitelistTokens: []tokenlist.ERC20Token{
			{Address: listed, Symbol: "USDC", Decimals: 6},
			{Address: unlisted, Symbol: "TKN"},
		},
	}

	meta, err := e.getTokenMeta(listed)
	c.Assert(err, IsNil)
	c.Check(meta.Decimal, Equals, uint64(6))

	_, err = e.getTokenMeta(unlisted)
	c.Assert(err, NotNil)
	cached, err := tokens.GetTokenMeta(unlisted)
	c.Assert(err, IsNil)
	c.Check(cached.IsEmpty(), Equals, true)

	// a cached 18 for a token listed with 6 decimals is corrected
	c.Assert(tokens.SaveTokenMeta("USDC", listed, 18), IsNil)
	meta, err = e.getTokenMeta(listed)
	c.Assert(err, IsNil)
	c.Check(meta.Decimal, Equals, uint64(6))
}

// TestSymbolSanitiser: "." and "-" used to become "*" and "#", which NewSymbol
// rejects, so such a token could never be credited (THORNode 89c6fc0f64). A symbol
// cached that way by an older bifrost is sanitised again when the asset is built.
func (s *ETHTokenDecimalsSuite) TestSymbolSanitiser(c *C) {
	for in, want := range map[string]string{"A.B": "AB", "A-B": "AB", "USD+": "USD", "A*B": "AB", "A#B": "AB"} {
		c.Check(sanitiseSymbol(in), Equals, want, Commentf("%s", in))
	}

	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)
	tokens, err := evm.NewLevelDBTokenMeta(db, prefixTokenMeta)
	c.Assert(err, IsNil)
	erc20 := "0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48"
	c.Assert(tokens.SaveTokenMeta("CEX#AI", erc20, 18), IsNil)
	e := &ETHScanner{
		tokens:          tokens,
		whitelistTokens: []tokenlist.ERC20Token{{Address: erc20, Symbol: "CEX-AI", Decimals: 18}},
	}
	asset, err := e.getAssetFromTokenAddress(erc20)
	c.Assert(err, IsNil)
	c.Check(asset.String(), Equals, "ETH.CEXAI-"+strings.ToUpper(erc20))
}
