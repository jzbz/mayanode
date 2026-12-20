package evm

import (
	"net/http"
	"net/http/httptest"
	"time"

	ethclient "github.com/ethereum/go-ethereum/ethclient"
	"github.com/rs/zerolog"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	. "gopkg.in/check.v1"

	evmtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/config"
)

type UnstuckDroppedSuite struct{}

var _ = Suite(&UnstuckDroppedSuite{})

// TestDroppedOutboundIsReSignable: an outbound that is no longer known to the node
// (dropped from the mempool or reorged out) used to stay in the signer cache, so
// this node refused to sign it again (THORNode cc8097283b). A transport error keeps
// the entry.
func (s *UnstuckDroppedSuite) TestDroppedOutboundIsReSignable(c *C) {
	const (
		cacheHash = "outbound-cache-hash"
		txHash    = "0x88df016429689c079f3b2f6ad39fa052532c56795b733da78a91ebe6a713944b"
	)
	for _, tc := range []struct {
		answer  string
		cleared bool
	}{
		{`{"jsonrpc":"2.0","id":1,"result":null}`, true},
		{`{"jsonrpc":"2.0","id":1,"error":{"code":-32005,"message":"limit exceeded"}}`, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			_, err := rw.Write([]byte(tc.answer))
			c.Assert(err, IsNil)
		}))
		ethClient, err := ethclient.Dial(server.URL)
		c.Assert(err, IsNil)
		db, err := leveldb.Open(storage.NewMemStorage(), nil)
		c.Assert(err, IsNil)
		cache, err := signercache.NewSignerCacheManager(db)
		c.Assert(err, IsNil)
		c.Assert(cache.SetSigned(cacheHash, "vault", txHash), IsNil)

		client := &EVMClient{
			cfg:                config.BifrostChainConfiguration{BlockScanner: config.BifrostBlockScannerConfiguration{HTTPRequestTimeout: time.Second}},
			ethClient:          ethClient,
			signerCacheManager: cache,
		}
		err = client.unstuckTx(zerolog.Nop(), evmtypes.SignedTxItem{Hash: txHash})
		c.Check(err == nil, Equals, tc.cleared, Commentf("%s: %v", tc.answer, err))
		c.Check(cache.HasSigned(cacheHash), Equals, !tc.cleared, Commentf("%s", tc.answer))
		server.Close()
		c.Assert(db.Close(), IsNil)
	}
}
