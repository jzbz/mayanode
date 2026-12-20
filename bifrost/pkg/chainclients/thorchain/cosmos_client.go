package thorchain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"strings"
	"time"

	cmtcoretypes "github.com/cometbft/cometbft/rpc/core/types"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	ctypes "github.com/cosmos/cosmos-sdk/types"
	errortypes "github.com/cosmos/cosmos-sdk/types/errors"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	"github.com/cosmos/cosmos-sdk/x/auth/signing"
	"github.com/cosmos/cosmos-sdk/x/auth/tx"
	atypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	btypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/hashicorp/go-retryablehttp"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/tendermint/tendermint/crypto"
	tssp "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/tss"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	bbtypes "gitlab.com/mayachain/mayanode/bifrost/exinfo"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	memo "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	tcTypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// CosmosSuccessCodes a transaction is considered successful if it returns 0
// or if tx is unauthorized or already in the mempool (another Bifrost already sent it)
var CosmosSuccessCodes = map[uint32]bool{
	errortypes.SuccessABCICode:                true,
	errortypes.ErrTxInMempoolCache.ABCICode(): true,
	errortypes.ErrWrongSequence.ABCICode():    true,
}

// CosmosClient is a structure to sign and broadcast tx to Cosmos chain used by signer mostly
type CosmosClient struct {
	logger             zerolog.Logger
	cfg                config.BifrostChainConfiguration
	chainID            string
	txConfig           client.TxConfig
	txClient           txtypes.ServiceClient
	bankClient         btypes.QueryClient
	accountClient      atypes.QueryClient
	accts              *CosmosMetaDataStore
	tssKeyManager      *tss.KeySign
	localKeyManager    *keyManager
	mayachainBridge    mayaclient.MayachainBridge
	storage            *blockscanner.BlockScannerStorage
	blockScanner       *blockscanner.BlockScanner
	signerCacheManager *signercache.CacheManager
	cometRPC           cometMempoolClient
	cosmosScanner      *CosmosBlockScanner
	stopchan           chan struct{}
}

// NewCosmosClient creates a new instance of a Cosmos-based chain client
func NewCosmosClient(
	thorKeys *mayaclient.Keys,
	cfg config.BifrostChainConfiguration,
	server *tssp.TssServer,
	mayachainBridge mayaclient.MayachainBridge,
	m *metrics.Metrics,
) (*CosmosClient, error) {
	logger := log.With().Str("module", cfg.ChainID.String()).Logger()

	tssKm, err := tss.NewKeySign(server, mayachainBridge)
	if err != nil {
		return nil, fmt.Errorf("fail to create tss signer: %w", err)
	}

	priv, err := thorKeys.GetPrivateKey()
	if err != nil {
		return nil, fmt.Errorf("fail to get private key: %w", err)
	}

	temp, err := cryptocodec.ToTmPubKeyInterface(priv.PubKey())
	if err != nil {
		return nil, fmt.Errorf("fail to get tm pub key: %w", err)
	}
	pk, err := common.NewPubKeyFromCrypto(temp)
	if err != nil {
		return nil, fmt.Errorf("fail to get pub key: %w", err)
	}
	if mayachainBridge == nil {
		return nil, errors.New("thorchain bridge is nil")
	}

	localKm := &keyManager{
		privKey: priv,
		addr:    ctypes.AccAddress(priv.PubKey().Address()),
		pubkey:  pk,
	}

	grpcConn, err := getGRPCConn(cfg.CosmosGRPCHost, cfg.CosmosGRPCTLS)
	if err != nil {
		return nil, fmt.Errorf("fail to create grpc connection,err: %w", err)
	}

	statusUrl := os.Getenv("THOR_STATUS_URL")
	if statusUrl == "" {
		statusUrl = fmt.Sprintf("%s/status", cfg.RPCHost)
	}
	chainID, err := getThorchainsChainID(statusUrl)
	if err != nil {
		return nil, fmt.Errorf("fail to fetch thorchain chain ID: %w", err)
	}

	interfaceRegistry := codectypes.NewInterfaceRegistry()
	interfaceRegistry.RegisterImplementations((*ctypes.Msg)(nil), &tcTypes.MsgSend{})
	marshaler := codec.NewProtoCodec(interfaceRegistry)
	txConfig := tx.NewTxConfig(marshaler, []signingtypes.SignMode{signingtypes.SignMode_SIGN_MODE_DIRECT})

	c := &CosmosClient{
		chainID:         chainID,
		logger:          logger,
		cfg:             cfg,
		txConfig:        txConfig,
		txClient:        txtypes.NewServiceClient(grpcConn),
		bankClient:      btypes.NewQueryClient(grpcConn),
		accountClient:   atypes.NewQueryClient(grpcConn),
		accts:           NewCosmosMetaDataStore(),
		tssKeyManager:   tssKm,
		localKeyManager: localKm,
		mayachainBridge: mayachainBridge,
		stopchan:        make(chan struct{}),
	}

	var path string // if not set later, will in memory storage
	if len(c.cfg.BlockScanner.DBPath) > 0 {
		path = fmt.Sprintf("%s/%s", c.cfg.BlockScanner.DBPath, c.cfg.BlockScanner.ChainID)
	}
	c.storage, err = blockscanner.NewBlockScannerStorage(path, c.cfg.ScannerLevelDB)
	if err != nil {
		return nil, fmt.Errorf("fail to create scan storage: %w", err)
	}

	c.cosmosScanner, err = NewCosmosBlockScanner(
		c.cfg.BlockScanner,
		c.storage,
		c.mayachainBridge,
		m,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create cosmos scanner: %w", err)
	}

	c.blockScanner, err = blockscanner.NewBlockScanner(c.cfg.BlockScanner, c.storage, m, c.mayachainBridge, c.cosmosScanner)
	if err != nil {
		return nil, fmt.Errorf("failed to create block scanner: %w", err)
	}

	signerCacheManager, err := signercache.NewSignerCacheManager(c.storage.GetInternalDb())
	if err != nil {
		return nil, fmt.Errorf("fail to create signer cache manager")
	}
	c.signerCacheManager = signerCacheManager
	if mempoolRPC, ok := c.cosmosScanner.rpc.(cometMempoolClient); ok {
		c.cometRPC = mempoolRPC
	}

	return c, nil
}

// Start Cosmos chain client
func (c *CosmosClient) Start(globalTxsQueue chan stypes.TxIn, globalErrataQueue chan stypes.ErrataBlock, exInfoDispatcher bbtypes.ExInfoDispatcher) {
	c.tssKeyManager.Start()
	c.blockScanner.Start(globalTxsQueue, exInfoDispatcher)
}

// Stop Cosmos chain client
func (c *CosmosClient) Stop() {
	c.tssKeyManager.Stop()
	c.blockScanner.Stop()
	close(c.stopchan)
}

// GetConfig return the configuration used by Cosmos chain client
func (c *CosmosClient) GetConfig() config.BifrostChainConfiguration {
	return c.cfg
}

func (c *CosmosClient) IsBlockScannerHealthy() bool {
	return c.blockScanner.IsHealthy()
}

func (c *CosmosClient) GetChain() common.Chain {
	return c.cfg.ChainID
}

func (c *CosmosClient) GetHeight() (int64, error) {
	return c.cosmosScanner.GetHeight()
}

// GetBlockScannerHeight returns blockscanner height
func (c *CosmosClient) GetBlockScannerHeight() (int64, error) {
	return c.blockScanner.PreviousHeight(), nil
}

func (c *CosmosClient) GetLatestTxForVault(vault string) (string, string, error) {
	lastObserved, err := c.signerCacheManager.GetLatestRecordedTx(stypes.InboundCacheKey(vault, c.GetChain().String()))
	if err != nil {
		return "", "", err
	}
	lastBroadCasted, err := c.signerCacheManager.GetLatestRecordedTx(stypes.BroadcastCacheKey(vault, c.GetChain().String()))
	return lastObserved, lastBroadCasted, err
}

func (c *CosmosClient) GetGasEstimateForSolvency() cosmos.Uint {
	return c.cosmosScanner.getLastFee()
}

// GetAddress return current signer address, it will be bech32 encoded address
func (c *CosmosClient) GetAddress(poolPubKey common.PubKey) string {
	addr, err := poolPubKey.GetAddress(c.GetChain())
	if err != nil {
		c.logger.Err(err).Str("pool_pub_key", poolPubKey.String()).Msg("fail to get pool address")
		return ""
	}
	return addr.String()
}

func (c *CosmosClient) GetAccount(pkey common.PubKey, _ *big.Int) (common.Account, error) {
	addr, err := pkey.GetAddress(c.GetChain())
	if err != nil {
		return common.Account{}, fmt.Errorf("failed to convert address (%s) from bech32: %w", pkey, err)
	}
	return c.GetAccountByAddress(addr.String(), big.NewInt(0))
}

// GetVaultAccount resolves the key selected for this chain before querying the vault.
func (c *CosmosClient) GetVaultAccount(vault tcTypes.Vault, height *big.Int) (common.Account, error) {
	pubKey, err := vault.AlgoPubKey(c.GetChain())
	if err != nil {
		return common.Account{}, err
	}
	return c.GetAccount(pubKey, height)
}

func (c *CosmosClient) GetAccountByAddress(address string, _ *big.Int) (common.Account, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*10)
	defer cancel()

	bankReq := &btypes.QueryAllBalancesRequest{
		Address: address,
	}
	balances, err := c.bankClient.AllBalances(ctx, bankReq)
	if err != nil {
		return common.Account{}, err
	}

	nativeCoins := make([]common.Coin, 0)
	for _, balance := range balances.Balances {
		var coin common.Coin
		coin, err = fromThorchainToMayachain(balance)
		if err != nil {
			c.logger.Err(err).Interface("balances", balances.Balances).Msg("wasn't able to convert coins that passed whitelist")
			continue
		}
		nativeCoins = append(nativeCoins, coin)
	}

	authReq := &atypes.QueryAccountRequest{
		Address: address,
	}

	acc, err := c.accountClient.Account(ctx, authReq)
	if err != nil {
		return common.Account{}, err
	}

	ba := new(atypes.BaseAccount)
	err = ba.Unmarshal(acc.GetAccount().Value)
	if err != nil {
		return common.Account{}, err
	}

	return common.Account{
		Sequence:      int64(ba.Sequence),
		AccountNumber: int64(ba.AccountNumber),
		Coins:         nativeCoins,
	}, nil
}

func (c *CosmosClient) processOutboundTx(tx stypes.TxOutItem, thorchainHeight int64) (*tcTypes.MsgSend, error) {
	fromAddr, err := tx.VaultPubKey.GetAddress(c.GetChain())
	if err != nil {
		return nil, fmt.Errorf("failed to convert address (%s) to bech32: %w", tx.VaultPubKey.String(), err)
	}

	var coins ctypes.Coins
	for _, coin := range tx.Coins {
		// Handle yggdrasil return. Leave enough coin to pay for gas
		if strings.HasPrefix(tx.Memo, "YGGDRASIL-:") {
			if coin.Asset == c.cfg.ChainID.GetGasAsset() {
				subtractFee := c.cosmosScanner.getLastFee()
				if coin.Amount.LT(subtractFee) {
					// not enough gas to pay for transaction
					return &tcTypes.MsgSend{}, fmt.Errorf("not enough gas to pay for transaction, have %d want %d", coin.Amount.Uint64(), subtractFee.Uint64())
				}
				coin.Amount = coin.Amount.Sub(subtractFee)
			}
		}
		// convert to cosmos coin
		var cosmosCoin ctypes.Coin
		cosmosCoin, err = fromMayachainToThorchain(coin)
		if err != nil {
			c.logger.Warn().Err(err).Interface("tx", tx).Msg("unable to convert coin fromThorchainToCosmos")
			continue
		}

		coins = append(coins, cosmosCoin)
	}

	fromAcc, err := accAddressFromBech32(fromAddr)
	if err != nil {
		return nil, fmt.Errorf("failed to convert address (%s) from bech32: %w", fromAddr, err)
	}

	toAcc, err := accAddressFromBech32(tx.ToAddress)
	if err != nil {
		return nil, fmt.Errorf("failed to convert address (%s) from bech32: %w", tx.ToAddress, err)
	}

	c.logger.Info().Str("from", fromAddr.String()).Str("to", tx.ToAddress.String()).Interface("coins", coins).Msg("sending coins")
	return tcTypes.NewMsgSend(
		fromAcc,
		toAcc,
		coins.Sort()), nil
}

// cometMempoolClient is the part of the CometBFT RPC client used to check the
// mempool and the tx indexer when verifying a signer cache entry.
// *rpcclient.HTTP satisfies it.
type cometMempoolClient interface {
	UnconfirmedTxs(ctx context.Context, limit *int) (*cmtcoretypes.ResultUnconfirmedTxs, error)
	Status(ctx context.Context) (*cmtcoretypes.ResultStatus, error)
	BlockSearch(ctx context.Context, query string, page, perPage *int, orderBy string) (*cmtcoretypes.ResultBlockSearch, error)
}

// verifyIndexerWait bounds how long verifyBroadcast waits for the CometBFT
// indexer to pass the latest block (about two blocks), and verifyIndexerPoll is
// how often it asks.
var (
	verifyIndexerWait = 15 * time.Second
	verifyIndexerPoll = time.Second
)

// mempoolLookup reports whether txID is in the CometBFT mempool. It returns
// LookupNotFound only when the whole mempool was read and txID is not in it;
// an RPC error or a mempool larger than one page (CometBFT caps a page at 100)
// is ambiguous.
func (c *CosmosClient) mempoolLookup(ctx context.Context, txID string) signercache.LookupResult {
	if c.cometRPC == nil {
		return signercache.LookupAmbiguous
	}
	limit := 100
	res, err := c.cometRPC.UnconfirmedTxs(ctx, &limit)
	if err != nil || res == nil {
		return signercache.LookupAmbiguous
	}
	for _, mempoolTx := range res.Txs {
		if strings.EqualFold(fmt.Sprintf("%X", mempoolTx.Hash()), txID) {
			return signercache.LookupFound
		}
	}
	if res.Total > len(res.Txs) {
		return signercache.LookupAmbiguous
	}
	return signercache.LookupNotFound
}

// verifyBroadcast is the signer cache VerifyOnChainFunc. The mempool is read
// before the committed txs, so a tx that commits in between is seen by the
// second read. CometBFT drops a committed tx from the mempool before its async
// indexer indexes the block, and GetTx reads that index, so a GetTx NotFound
// counts as absence only once the indexer has passed the latest block stored
// after the mempool read. Any error, a mempool larger than one page, or an
// indexer that does not catch up within verifyIndexerWait is ambiguous.
func (c *CosmosClient) verifyBroadcast(txID string) signercache.LookupResult {
	ctx, cancel := context.WithTimeout(context.Background(), verifyIndexerWait+10*time.Second)
	defer cancel()
	switch c.mempoolLookup(ctx, txID) {
	case signercache.LookupFound:
		return signercache.LookupFound
	case signercache.LookupAmbiguous:
		if c.getTxLookup(ctx, txID) == signercache.LookupFound {
			return signercache.LookupFound
		}
		return signercache.LookupAmbiguous
	}
	// mempoolLookup only returns LookupNotFound with a CometBFT client set
	res, err := c.cometRPC.Status(ctx)
	if err != nil || res == nil {
		return signercache.LookupAmbiguous
	}
	height := res.SyncInfo.LatestBlockHeight
	if result := c.getTxLookup(ctx, txID); result != signercache.LookupNotFound {
		return result
	}
	if !c.txsIndexedThrough(ctx, height) {
		return signercache.LookupAmbiguous
	}
	return c.getTxLookup(ctx, txID)
}

// getTxLookup maps a gRPC GetTx of txID to a LookupResult: NotFound is only
// absence from the tx index, any other error is ambiguous.
func (c *CosmosClient) getTxLookup(ctx context.Context, txID string) signercache.LookupResult {
	_, err := c.txClient.GetTx(ctx, &txtypes.GetTxRequest{Hash: txID})
	switch {
	case err == nil:
		return signercache.LookupFound
	case status.Code(err) == codes.NotFound:
		return signercache.LookupNotFound
	default:
		return signercache.LookupAmbiguous
	}
}

// txsIndexedThrough waits until the CometBFT indexer has indexed the txs of
// every block up to height. The indexer handles one block at a time and
// indexes a block's events before its txs, so a searchable block height+1
// means the txs of block height are indexed. A search error (e.g. "block
// indexing is disabled") or no progress within verifyIndexerWait returns false.
func (c *CosmosClient) txsIndexedThrough(ctx context.Context, height int64) bool {
	query := fmt.Sprintf("block.height = %d", height+1)
	page, perPage := 1, 1
	deadline := time.Now().Add(verifyIndexerWait)
	for {
		res, err := c.cometRPC.BlockSearch(ctx, query, &page, &perPage, "")
		if err != nil || res == nil {
			return false
		}
		if res.TotalCount > 0 {
			return true
		}
		if time.Now().Add(verifyIndexerPoll).After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(verifyIndexerPoll):
		}
	}
}

// SignTx sign the the given TxArrayItem
func (c *CosmosClient) SignTx(tx stypes.TxOutItem, thorchainHeight int64) (signedTx, checkpoint []byte, _ *stypes.TxInItem, err error) {
	defer func() {
		if err != nil {
			var keysignError tss.KeysignError
			if errors.As(err, &keysignError) {
				if len(keysignError.Blame.BlameNodes) == 0 {
					c.logger.Err(err).Msg("TSS doesn't know which node to blame")
					return
				}

				// key sign error forward the keysign blame to thorchain
				var txID common.TxID
				txID, err = c.mayachainBridge.PostKeysignFailure(keysignError.Blame, thorchainHeight, tx.Memo, tx.Coins, tx.VaultPubKey)
				if err != nil {
					c.logger.Err(err).Msg("fail to post keysign failure to THORChain")
					return
				}
				c.logger.Info().Str("tx_id", txID.String()).Msgf("post keysign failure to thorchain")
			}
			c.logger.Err(err).Msg("failed to sign tx")
			return
		}
	}()

	check := c.signerCacheManager.SignTxCacheCheck(tx.CacheHash(),
		signercache.SkipSignerCacheGate(c.mayachainBridge, c.GetChain()), c.verifyBroadcast)
	check.Log(c.logger, tx)
	if check.SkipSign {
		return nil, nil, nil, nil
	}

	msg, err := c.processOutboundTx(tx, thorchainHeight)
	if err != nil {
		c.logger.Err(err).Msg("failed to process outbound tx")
		return nil, nil, nil, err
	}

	currentHeight, err := c.cosmosScanner.GetHeight()
	if err != nil {
		c.logger.Err(err).Msg("fail to get current block height")
		return nil, nil, nil, err
	}

	// the metadata is stored as the transaction checkpoint, if it is set deserialize it
	// so we only retry with the same account number and sequence to avoid double spend
	meta := CosmosMetadata{}
	if tx.Checkpoint != nil {
		if err = json.Unmarshal(tx.Checkpoint, &meta); err != nil {
			c.logger.Err(err).Msg("fail to unmarshal checkpoint")
			return nil, nil, nil, err
		}
	} else {
		// Check if we have CosmosMetadata for the current block height before
		// fetching it from the GRPC server
		meta = c.accts.Get(tx.VaultPubKey)
		if currentHeight > meta.BlockHeight {
			var acc common.Account
			acc, err = c.GetAccount(tx.VaultPubKey, big.NewInt(0))
			if err != nil {
				return nil, nil, nil, fmt.Errorf("fail to get account info: %w", err)
			}
			// Only update local sequence # if it is less than what is on chain
			// When local sequence # is larger than on chain , that could be there are transactions in mempool not commit yet
			if meta.SeqNumber <= acc.Sequence {
				meta = CosmosMetadata{
					AccountNumber: acc.AccountNumber,
					SeqNumber:     acc.Sequence,
					BlockHeight:   currentHeight,
				}
				c.accts.Set(tx.VaultPubKey, meta)
			}
		}
	}

	// serialize the checkpoint for later
	checkpointBytes, err := json.Marshal(meta)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("fail to marshal checkpoint: %w", err)
	}
	gasCoins := tx.MaxGas.ToCoins()
	if len(gasCoins) != 1 {
		if strings.HasPrefix(tx.Memo, "YGGDRASIL-:") {
			gasCoins = append(gasCoins, common.NewCoin(
				c.GetChain().GetGasAsset(),
				c.cosmosScanner.getLastFee(),
			))
		} else {
			err = errors.New("exactly one gas coin must be provided")
			c.logger.Err(err).Interface("fee", gasCoins).Msg(err.Error())
			return nil, nil, nil, err
		}
	}

	if !gasCoins[0].Asset.Equals(c.GetChain().GetGasAsset()) {
		err = errors.New("gas coin asset must match chain gas asset")
		c.logger.Err(err).Interface("coin", gasCoins[0]).Msg(err.Error())
		return nil, nil, nil, err
	}

	// Set THORChains fee to zero
	if !gasCoins[0].Amount.IsZero() {
		gasCoins[0].Amount = cosmos.ZeroUint()
	}

	cCoin, err := fromMayachainToThorchain(gasCoins[0])
	if err != nil {
		err = errors.New("gas coin is not defined in cosmos_assets.go, unable to pay fee")
		c.logger.Err(err).Msg(err.Error())
		return nil, nil, nil, err
	}
	fee := ctypes.Coins{cCoin}

	txBuilder, err := buildUnsigned(
		c.txConfig,
		msg,
		tx.VaultPubKey,
		tx.Memo,
		fee,
		uint64(meta.AccountNumber),
		uint64(meta.SeqNumber),
	)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("unable to build unsigned tx: %w", err)
	}

	txBytes, err := c.signMsg(
		txBuilder,
		tx.VaultPubKey,
		uint64(meta.AccountNumber),
		uint64(meta.SeqNumber),
		tss.NewTxOutSigningIntent(tx, thorchainHeight),
	)
	if err != nil {
		return nil, checkpointBytes, nil, fmt.Errorf("failed to sign message: %w", err)
	}

	return txBytes, nil, nil, nil
}

// signMsg takes an unsigned msg in a txBuilder and signs it using either private key or TSS.
func (c *CosmosClient) signMsg(
	txBuilder client.TxBuilder,
	pubkey common.PubKey,
	account uint64,
	sequence uint64,
	intent tss.SigningIntent,
) ([]byte, error) {
	cpk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, pubkey.String())
	if err != nil {
		return nil, fmt.Errorf("unable to GetPubKeyFromBech32 from cosmos: %w", err)
	}

	modeHandler := c.txConfig.SignModeHandler()
	signingData := signing.SignerData{
		ChainID:       c.chainID,
		AccountNumber: account,
		Sequence:      sequence,
	}

	signBytes, err := modeHandler.GetSignBytes(signingtypes.SignMode_SIGN_MODE_DIRECT, signingData, txBuilder.GetTx())
	if err != nil {
		return nil, fmt.Errorf("unable to GetSignBytes on modeHandler: %w", err)
	}

	sigData := &signingtypes.SingleSignatureData{
		SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT,
	}
	sig := signingtypes.SignatureV2{
		PubKey:   cpk,
		Data:     sigData,
		Sequence: sequence,
	}

	if c.localKeyManager.Pubkey().Equals(pubkey) {
		sigData.Signature, err = c.localKeyManager.Sign(signBytes)
		if err != nil {
			return nil, fmt.Errorf("unable to sign using localKeyManager: %w", err)
		}
	} else {
		hashedMsg := crypto.Sha256(signBytes)
		sigData.Signature, _, err = c.tssKeyManager.RemoteSign(hashedMsg, common.SigningAlgoSecp256k1, pubkey.String(), intent)
		if err != nil {
			return nil, err
		}
	}

	// Ensure the signature is valid
	if !cpk.VerifySignature(signBytes, sigData.Signature) {
		return nil, fmt.Errorf("unable to verify signature with secpPubKey")
	}

	err = txBuilder.SetSignatures(sig)
	if err != nil {
		return nil, fmt.Errorf("unable to final SetSignatures on txBuilder: %w", err)
	}

	txBytes, err := c.txConfig.TxEncoder()(txBuilder.GetTx())
	if err != nil {
		return nil, fmt.Errorf("unable to encode tx: %w", err)
	}

	return txBytes, nil
}

// BroadcastTx is to broadcast the tx to cosmos chain
func (c *CosmosClient) BroadcastTx(tx stypes.TxOutItem, txBytes []byte) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*10)
	defer cancel()

	req := &txtypes.BroadcastTxRequest{
		TxBytes: txBytes,
		Mode:    txtypes.BroadcastMode_BROADCAST_MODE_SYNC,
	}

	broadcastRes, err := c.txClient.BroadcastTx(ctx, req)
	if err != nil {
		c.logger.Err(err).Msg("unable to broadcast tx")
		return "", err
	}

	c.logger.Info().Interface("broadcastRes", broadcastRes).Msg("BroadcastTx success")
	if success := CosmosSuccessCodes[broadcastRes.TxResponse.Code]; !success {
		c.logger.Error().Interface("response", broadcastRes).Msg("unsuccessful error code in transaction broadcast")
		return "", errors.New("broadcast msg failed")
	}

	c.accts.SeqInc(tx.VaultPubKey)
	// Only add the transaction to signer cache when it is sure the transaction has been broadcast successfully.
	// So for other scenario , like transaction already in mempool , invalid account sequence # , the transaction can be rescheduled , and retried
	if broadcastRes.TxResponse.Code == errortypes.SuccessABCICode {
		if err = c.signerCacheManager.SetSignedWithTTL(tx.CacheHash(), tx.CacheVault(c.GetChain()), broadcastRes.TxResponse.TxHash, c.cfg.SignerCacheExpiry); err != nil {
			c.logger.Err(err).Msg("fail to set signer cache")
		}
	}
	return broadcastRes.TxResponse.TxHash, nil
}

// ConfirmationCountReady cosmos chain has almost instant finality, so doesn't need to wait for confirmation
func (c *CosmosClient) ConfirmationCountReady(txIn stypes.TxIn) bool {
	return true
}

// GetConfirmationCount determine how many confirmations are required
// NOTE: Cosmos chains are instant finality, so confirmations are not needed.
// If the transaction was successful, we know it is included in a block and thus immutable.
func (c *CosmosClient) GetConfirmationCount(txIn stypes.TxIn) int64 {
	return 0
}

// OnObservedTxIn update the signer cache (in case we haven't already)
func (c *CosmosClient) OnObservedTxIn(txIn stypes.TxInItem, blockHeight int64) {
	m, err := memo.ParseMemo(common.LatestVersion, txIn.Memo)
	if err != nil {
		c.logger.Err(err).Msgf("fail to parse memo: %s", txIn.Memo)
		return
	}
	if !m.IsOutbound() {
		return
	}
	if m.GetTxID().IsEmpty() {
		return
	}
	if err = c.signerCacheManager.SetSigned(txIn.CacheHash(c.GetChain(), m.GetTxID().String()), txIn.CacheVault(c.GetChain()), txIn.Tx); err != nil {
		c.logger.Err(err).Msg("fail to update signer cache")
	}
}

func (c *CosmosClient) GetTHORChainMimir() (map[string]int64, error) {
	return c.cosmosScanner.GetTHORChainMimir()
}

// getThorchainsChainID queries THORChains chain id for stagenet/mainnet, for mocknet returns THORChainMocknetChainID
func getThorchainsChainID(url string) (string, error) {
	httpClient := retryablehttp.NewClient()
	resp, err := httpClient.Get(url)
	if err != nil {
		return "", fmt.Errorf("failed to GET Chain ID: %w", err)
	}

	defer resp.Body.Close()

	buf, err := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("Status code: " + resp.Status + " returned")
	}
	if err != nil {
		return "", fmt.Errorf("failed to read response body: %w", err)
	}

	var response ThorchainStatusResponse
	err = json.Unmarshal(buf, &response)
	if err != nil {
		return "", fmt.Errorf("error unmarshalling JSON: %v", err)
	}

	return response.Result.NodeInfo.Network, nil
}
