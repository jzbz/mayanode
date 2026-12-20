package ethereum

import (
	"context"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	ethclient "github.com/ethereum/go-ethereum/ethclient"
	"github.com/rs/zerolog"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	evmtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signing"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
)

type UnstuckHaltSuite struct{}

var _ = Suite(&UnstuckHaltSuite{})

// haltBridge answers the lookups of an unstuck pass at a settable MAYAChain height.
type haltBridge struct {
	mayaclient.MayachainBridge
	height *int64
	mimir  map[string]int64
	toi    *stypes.TxOutItem
}

// GetKeysign reports the outbound as scheduled, as the TSS signing gate needs. From
// 400 LackSigning has rescheduled it, which leaves a blank out hash on the original.
func (b haltBridge) GetKeysignWithContext(_ context.Context, height int64, _ string) (stypes.TxOut, error) {
	outHash := common.TxID("")
	if *b.height >= 400 {
		outHash = common.BlankTxID
	}
	return stypes.TxOut{Height: height, TxArray: []stypes.TxArrayItem{{
		Chain:       b.toi.Chain,
		ToAddress:   b.toi.ToAddress,
		VaultPubKey: b.toi.VaultPubKey,
		Coin:        b.toi.Coins[0],
		Memo:        b.toi.Memo,
		OutHash:     outHash,
	}}}, nil
}

func (b haltBridge) GetBlockHeight() (int64, error) { return *b.height, nil }

func (b haltBridge) GetConstants() (map[string]int64, error) {
	return map[string]int64{constants.SigningTransactionPeriod.String(): 300}, nil
}

func (b haltBridge) GetMimir(key string) (int64, error) { return b.mimir[key], nil }

// TestCancelOnFirstPassAfterHalt: vault A signs an outbound scheduled at 100 that
// stays pending. MAYAChain reschedules it at 400 (SigningTransactionPeriod 300),
// possibly to vault B, while HALTSIGNING holds every signer, B's included. Once the
// halt is lifted B signs the replacement right away, so A's pending tx must be
// cancelled on the first unstuck pass after the halt: waiting for the next
// reschedule buffer window (the last 150 blocks of a period) left it able to
// confirm next to B's payment. A halt that ends within the first period, and no
// halt at all, still cancel at the start of the buffer window (250).
func (s *UnstuckHaltSuite) TestCancelOnFirstPassAfterHalt(c *C) {
	config.Init()
	for _, tc := range []struct {
		haltUntil  int64 // HALTSIGNING is set at heights [100, haltUntil)
		cancelAtHt int64
	}{
		{haltUntil: 0, cancelAtHt: 250},
		{haltUntil: 200, cancelAtHt: 250},
		{haltUntil: 450, cancelAtHt: 450},
		{haltUntil: 710, cancelAtHt: 710},
	} {
		height := int64(0)
		mimir := map[string]int64{}
		client, cancels := unstuckHaltClient(c, &height, mimir)
		for height = 100; height <= 900; height++ {
			if height < tc.haltUntil {
				mimir[signing.GlobalHaltKey] = 1
			} else {
				delete(mimir, signing.GlobalHaltKey)
			}
			client.unstuckAction()
		}
		c.Check(*cancels, DeepEquals, []int64{tc.cancelAtHt}, Commentf("halt until %d", tc.haltUntil))
		items, err := client.ethScanner.blockMetaAccessor.GetSignedTxItems()
		c.Assert(err, IsNil)
		c.Check(items, HasLen, 0)
	}
}

// unstuckHaltClient returns a client whose vault (a local key) has one pending
// outbound signed at 100; the rpc records the height of every cancel broadcast.
func unstuckHaltClient(c *C, height *int64, mimir map[string]int64) (*Client, *[]int64) {
	chainID := big.NewInt(1)
	priv := secp256k1.GenPrivKey()
	tmPub, err := codec.ToTmPubKeyInterface(priv.PubKey())
	c.Assert(err, IsNil)
	vault, err := common.NewPubKeyFromCrypto(tmPub)
	c.Assert(err, IsNil)
	ecdsaKey, err := evm.GetPrivateKey(priv)
	c.Assert(err, IsNil)
	kw, err := evm.NewKeySignWrapper(ecdsaKey, vault, nil, chainID, common.ETHChain.String())
	c.Assert(err, IsNil)

	// the outbound of vault A, still pending (no block number)
	to := ecommon.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da")
	raw, err := kw.Sign(etypes.NewTransaction(7, to, big.NewInt(1), 21000, big.NewInt(25e9), nil), vault, tss.SigningIntent{})
	c.Assert(err, IsNil)
	outbound := &etypes.Transaction{}
	c.Assert(outbound.UnmarshalJSON(raw), IsNil)

	cancels := &[]int64{}
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		body, rerr := io.ReadAll(req.Body)
		c.Assert(rerr, IsNil)
		var r struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		c.Assert(json.Unmarshal(body, &r), IsNil)
		result := "null"
		switch r.Method {
		case "eth_getTransactionByHash":
			result = string(raw)
		case "eth_sendRawTransaction":
			*cancels = append(*cancels, *height)
		default:
			c.Fatalf("unexpected rpc %s", r.Method)
		}
		_, werr := rw.Write([]byte(`{"jsonrpc":"2.0","id":` + string(r.ID) + `,"result":` + result + `}`))
		c.Assert(werr, IsNil)
	}))
	ethClient, err := ethclient.Dial(server.URL)
	c.Assert(err, IsNil)

	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)
	bma, err := evm.NewLevelDBBlockMetaAccessor("bm-", "st-", db)
	c.Assert(err, IsNil)
	cache, err := signercache.NewSignerCacheManager(db)
	c.Assert(err, IsNil)
	toi := &stypes.TxOutItem{
		Chain:       common.ETHChain,
		VaultPubKey: vault,
		Coins:       common.Coins{common.NewCoin(common.ETHChain.GetGasAsset(), cosmos.NewUint(1))},
		Height:      100,
		Memo:        "OUT:ABCD",
	}
	c.Assert(bma.AddSignedTxItem(evmtypes.SignedTxItem{
		Hash: outbound.Hash().Hex(), Height: 100, VaultPubKey: vault.String(), TxOutItem: toi,
	}), IsNil)

	scanner := &ETHScanner{blockMetaAccessor: bma, client: ethClient}
	scanner.storeGasPrice(big.NewInt(0))
	return &Client{
		logger: zerolog.Nop(),
		cfg: config.BifrostChainConfiguration{
			ChainID:             common.ETHChain,
			MaxGasTipPercentage: 10,
			BlockScanner:        config.BifrostBlockScannerConfiguration{HTTPRequestTimeout: time.Second, MaxGasLimit: 80000},
		},
		chainID:            chainID,
		kw:                 kw,
		client:             ethClient,
		ethScanner:         scanner,
		bridge:             haltBridge{height: height, mimir: mimir, toi: toi},
		signerCacheManager: cache,
	}, cancels
}
