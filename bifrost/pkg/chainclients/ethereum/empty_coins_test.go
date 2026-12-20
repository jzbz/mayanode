package ethereum

import (
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	. "gopkg.in/check.v1"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type ETHEmptyCoinsSuite struct{}

var _ = Suite(&ETHEmptyCoinsSuite{})

// TestSignTxRejectsEmptyCoins: an item without coins (a yggdrasil return from an
// empty vault) used to panic on Coins[0] while building the outbound; it is now
// refused (THORNode 5294ac17fc).
func (s *ETHEmptyCoinsSuite) TestSignTxRejectsEmptyCoins(c *C) {
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)
	defer func() { c.Assert(db.Close(), IsNil) }()
	cache, err := signercache.NewSignerCacheManager(db)
	c.Assert(err, IsNil)
	client := &Client{
		cfg:                config.BifrostChainConfiguration{ChainID: common.ETHChain},
		signerCacheManager: cache,
	}
	client.signingReady.Store(true)

	tx := stypes.TxOutItem{
		Chain:       common.ETHChain,
		ToAddress:   types2.GetRandomETHAddress(),
		VaultPubKey: types2.GetRandomPubKey(),
		Memo:        "YGGDRASIL-:1024",
		MaxGas:      common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(1))},
	}
	var signErr error
	c.Assert(func() { _, _, _, signErr = client.SignTx(tx, 1) }, Not(PanicMatches), ".*")
	c.Assert(signErr, ErrorMatches, "coins is empty")
}
