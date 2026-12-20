package mayaclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/std"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/hashicorp/go-retryablehttp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	rpchttp "github.com/tendermint/tendermint/rpc/client/http"

	"gitlab.com/mayachain/mayanode/app"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	openapi "gitlab.com/mayachain/mayanode/openapi/gen"
	stypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// Endpoint urls
const (
	AuthAccountEndpoint      = "/auth/accounts"
	BroadcastTxsEndpoint     = "/"
	KeygenEndpoint           = "/mayachain/keygen"
	KeysignEndpoint          = "/mayachain/keysign"
	LastBlockEndpoint        = "/mayachain/lastblock"
	NodeAccountEndpoint      = "/mayachain/node"
	SignerMembershipEndpoint = "/mayachain/vaults/%s/signers"
	StatusEndpoint           = "/status"
	VaultEndpoint            = "/mayachain/vault/%s"
	AsgardVault              = "/mayachain/vaults/asgard"
	PubKeysEndpoint          = "/mayachain/vaults/pubkeys"
	MayachainConstants       = "/mayachain/constants"
	RagnarokEndpoint         = "/mayachain/ragnarok"
	MimirEndpoint            = "/mayachain/mimir"
	ChainVersionEndpoint     = "/mayachain/version"
	InboundAddressesEndpoint = "/mayachain/inbound_addresses"
	PoolsEndpoint            = "/mayachain/pools"
	MAYANameEndpoint         = "/mayachain/mayaname/%s"
	TxDetailsEndpoint        = "/mayachain/tx/details/%s"
)

// AddressLookupFunc is a callback for looking up the correct pool address for a pubkey and chain.
// Used for ed25519 chains like ADA where the secp256k1 pubkey can't directly derive the address.
type AddressLookupFunc func(pk common.PubKey, chain common.Chain) (common.Address, error)

// mayachainBridge will be used to send tx to MAYAChain
type mayachainBridge struct {
	logger        zerolog.Logger
	cfg           config.BifrostClientConfiguration
	keys          *Keys
	errCounter    *prometheus.CounterVec
	m             *metrics.Metrics
	blockHeight   int64
	accountNumber uint64
	seqNumber     uint64
	httpClient    *retryablehttp.Client
	broadcastLock *sync.RWMutex
	addressLookup AddressLookupFunc
}

type MayachainBridge interface {
	EnsureNodeWhitelisted() error
	EnsureNodeWhitelistedWithTimeout() error
	FetchNodeStatus() (stypes.NodeStatus, error)
	GetAsgards() (stypes.Vaults, error)
	GetVault(pubkey string) (stypes.Vault, error)
	GetVaultWithContext(ctx context.Context, pubkey string) (stypes.Vault, error)
	GetConfig() config.BifrostClientConfiguration
	GetConstants() (map[string]int64, error)
	GetContext() client.Context
	GetContractAddress() ([]PubKeyContractAddressPair, error)
	GetErrataMsg(txID common.TxID, chain common.Chain) sdk.Msg
	GetKeygenStdTx(poolPubKey common.PubKey, keyshares []byte, blame []stypes.Blame, inputPks common.PubKeys, keygenType stypes.KeygenType, chains common.Chains, height, keygenTime int64, poolPubKeyEddsa common.PubKey, keysharesBackupEddsa []byte) (sdk.Msg, error)
	GetKeysignParty(vaultPubKey common.PubKey) (common.PubKeys, error)
	GetMimir(key string) (int64, error)
	GetMimirAtHeight(key string, height int64) (int64, error)
	GetAdminMimirLock(key string) (bool, error)
	GetAdminMimirLockAtHeight(key string, height int64) (bool, error)
	GetConfigInt64(key constants.ConstantName) (int64, error)
	GetMimirWithRef(template, ref string) (int64, error)
	GetObservationsStdTx(txIns stypes.ObservedTxs) (msgs []cosmos.Msg, accepted, unresolved []int, err error)
	GetPools() (stypes.Pools, error)
	GetPubKeys() ([]PubKeyContractAddressPair, error)
	GetAsgardPubKeys() ([]PubKeyContractAddressPair, error)
	GetSolvencyMsg(height int64, chain common.Chain, pubKey common.PubKey, coins common.Coins) sdk.Msg
	GetExInfoMsg(exInfo stypes.ExInfo) sdk.Msg
	GetMAYAName(name string) (stypes.MAYAName, error)
	GetTxDetails(txID common.TxID) (openapi.TxDetailsResponse, error)
	GetMayachainVersion() (semver.Version, error)
	GetMayachainVersionAtHeight(height int64) (semver.Version, error)
	GetBlockTimestamp(height int64) (time.Time, error)
	IsCatchingUp() (bool, error)
	HasNetworkFee(chain common.Chain) (bool, error)
	GetNetworkFee(chain common.Chain) (transactionSize, transactionFeeRate uint64, err error)
	GetInboundAddressForChain(chain common.Chain) (*openapi.InboundAddress, error)
	PostKeysignFailure(blame stypes.Blame, height int64, memo string, coins common.Coins, pubkey common.PubKey) (common.TxID, error)
	PostNetworkFee(height int64, chain common.Chain, transactionSize, transactionRate uint64) (common.TxID, error)
	RagnarokInProgress() (bool, error)
	WaitToCatchUp() error
	GetBlockHeight() (int64, error)
	GetLastObservedInHeight(chain common.Chain) (int64, error)
	GetLastObservedInHeightAtHeight(chain common.Chain, mayachainHeight int64) (int64, error)
	GetLastSignedOutHeight(chain common.Chain) (int64, error)
	Broadcast(msgs ...sdk.Msg) (common.TxID, error)
	BroadcastObservations(msgs ...sdk.Msg) (common.TxID, error)
	BroadcastWithContext(ctx context.Context, msgs ...sdk.Msg) (common.TxID, error)
	GetCommittedTx(txHash common.TxID) (CommittedTx, error)
	GetKeysign(blockHeight int64, pk string) (types.TxOut, error)
	GetKeysignWithContext(ctx context.Context, blockHeight int64, pk string) (types.TxOut, error)
	GetNodeAccount(string) (*stypes.NodeAccount, error)
	GetKeygenBlock(int64, string) (stypes.KeygenBlock, error)
	SetAddressLookup(lookup AddressLookupFunc)
}

// httpResponseCache used for caching HTTP responses for less frequent querying
type httpResponseCache struct {
	httpResponse        []byte
	httpResponseChecked time.Time
	// Allocated only while this URL is being fetched.
	fetched chan struct{}
}

var (
	httpResponseCaches   = make(map[string]*httpResponseCache) // String-to-pointer map for quicker lookup
	httpResponseCachesMu = &sync.Mutex{}
)

// FlushHTTPResponseCache clears the per-endpoint response cache. It is intended
// for tests that change a mocked endpoint's response and need the next query to
// refetch instead of being served the previous response for a block time.
func FlushHTTPResponseCache() {
	httpResponseCachesMu.Lock()
	defer httpResponseCachesMu.Unlock()
	httpResponseCaches = make(map[string]*httpResponseCache)
}

// NewMayachainBridge create a new instance of MayachainBridge
func NewMayachainBridge(cfg config.BifrostClientConfiguration, m *metrics.Metrics, k *Keys) (MayachainBridge, error) {
	// main module logger
	logger := log.With().Str("module", "mayachain_client").Logger()

	if len(cfg.ChainID) == 0 {
		return nil, errors.New("chain id is empty")
	}
	if len(cfg.ChainHost) == 0 {
		return nil, errors.New("chain host is empty")
	}

	httpClient := retryablehttp.NewClient()
	httpClient.Logger = nil

	// Reduce timeouts
	httpClient.RetryWaitMin = 250 * time.Millisecond
	httpClient.RetryWaitMax = 1 * time.Second
	// Reduce max retries - default is 4
	httpClient.RetryMax = 2

	return &mayachainBridge{
		logger:        logger,
		cfg:           cfg,
		keys:          k,
		errCounter:    m.GetCounterVec(metrics.MayachainClientError),
		httpClient:    httpClient,
		m:             m,
		broadcastLock: &sync.RWMutex{},
	}, nil
}

// SetAddressLookup sets the callback for looking up pool addresses.
// Used by ed25519 chains where address derivation requires the vault's ed25519 pubkey.
func (b *mayachainBridge) SetAddressLookup(lookup AddressLookupFunc) {
	b.addressLookup = lookup
}

func MakeCodec() codec.ProtoCodecMarshaler {
	interfaceRegistry := codectypes.NewInterfaceRegistry()
	std.RegisterInterfaces(interfaceRegistry)
	stypes.RegisterInterfaces(interfaceRegistry)
	return codec.NewProtoCodec(interfaceRegistry)
}

// MakeLegacyCodec creates codec
func MakeLegacyCodec() *codec.LegacyAmino {
	cdc := codec.NewLegacyAmino()
	banktypes.RegisterLegacyAminoCodec(cdc)
	authtypes.RegisterLegacyAminoCodec(cdc)
	cosmos.RegisterCodec(cdc)
	stypes.RegisterCodec(cdc)
	return cdc
}

// GetContext return a valid context with all relevant values set
func (b *mayachainBridge) GetContext() client.Context {
	ctx := client.Context{}
	ctx = ctx.WithKeyring(b.keys.GetKeybase())
	ctx = ctx.WithChainID(string(b.cfg.ChainID))
	ctx = ctx.WithHomeDir(b.cfg.ChainHomeFolder)
	ctx = ctx.WithFromName(b.cfg.SignerName)
	ctx = ctx.WithFromAddress(b.keys.GetSignerInfo().GetAddress())
	ctx = ctx.WithBroadcastMode("sync")

	encodingConfig := app.MakeEncodingConfig()
	ctx = ctx.WithCodec(encodingConfig.Marshaler)
	ctx = ctx.WithInterfaceRegistry(encodingConfig.InterfaceRegistry)
	ctx = ctx.WithTxConfig(encodingConfig.TxConfig)
	ctx = ctx.WithLegacyAmino(encodingConfig.Amino)
	ctx = ctx.WithAccountRetriever(authtypes.AccountRetriever{})

	remote := b.cfg.ChainRPC
	if !strings.HasPrefix(b.cfg.ChainHost, "http") {
		remote = fmt.Sprintf("tcp://%s", remote)
	}
	ctx = ctx.WithNodeURI(remote)
	client, err := rpchttp.New(remote, "/websocket")
	if err != nil {
		panic(err)
	}
	ctx = ctx.WithClient(client)
	return ctx
}

func (b *mayachainBridge) getWithPath(path string) ([]byte, int, error) {
	return b.get(b.getMayaChainURL(path))
}

// get handle all the low level http GET calls using retryablehttp.MayachainBridge
func (b *mayachainBridge) get(url string) ([]byte, int, error) {
	return b.getWithContext(context.Background(), url)
}

func (b *mayachainBridge) getWithContext(ctx context.Context, url string) ([]byte, int, error) {
	// To reduce querying time and chance of "429 Too Many Requests",
	// do not query the same endpoint more than once per block time.
	for {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		httpResponseCachesMu.Lock()
		cached := httpResponseCaches[url]
		if cached == nil {
			cached = &httpResponseCache{}
			httpResponseCaches[url] = cached
		}
		if cached.httpResponse != nil && time.Since(cached.httpResponseChecked) < constants.MayachainBlockTime {
			buf := cached.httpResponse
			httpResponseCachesMu.Unlock()
			return buf, http.StatusOK, nil
		}
		if fetched := cached.fetched; fetched != nil {
			httpResponseCachesMu.Unlock()
			select {
			case <-fetched:
				continue
			case <-ctx.Done():
				return nil, 0, ctx.Err()
			}
		}
		cached.fetched = make(chan struct{})
		httpResponseCachesMu.Unlock()

		buf, status, _, err := b.getUncachedWithHeadersContext(ctx, url)
		httpResponseCachesMu.Lock()
		if err == nil {
			cached.httpResponse = buf
			cached.httpResponseChecked = time.Now()
		}
		close(cached.fetched)
		cached.fetched = nil
		httpResponseCachesMu.Unlock()
		return buf, status, err
	}
}

// getUncached avoids retaining one response-cache entry for every historical height.
func (b *mayachainBridge) getUncached(url string) ([]byte, int, error) {
	buf, status, _, err := b.getUncachedWithHeaders(url)
	return buf, status, err
}

func (b *mayachainBridge) getUncachedWithHeaders(url string) ([]byte, int, http.Header, error) {
	return b.getUncachedWithHeadersContext(context.Background(), url)
}

func (b *mayachainBridge) getUncachedWithHeadersContext(ctx context.Context, url string) ([]byte, int, http.Header, error) {
	req, err := retryablehttp.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, http.StatusNotFound, nil, fmt.Errorf("fail to construct MAYAChain request: %w", err)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		b.errCounter.WithLabelValues("fail_get_from_mayachain", "").Inc()
		return nil, http.StatusNotFound, nil, fmt.Errorf("failed to GET from mayachain: %w", err)
	}
	defer func() {
		if err = resp.Body.Close(); err != nil {
			b.logger.Error().Err(err).Msg("failed to close response body")
		}
	}()

	buf, err := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return buf, resp.StatusCode, resp.Header, errors.New("Status code: " + resp.Status + " returned")
	}
	if err != nil {
		b.errCounter.WithLabelValues("fail_read_mayachain_resp", "").Inc()
		return nil, resp.StatusCode, resp.Header, fmt.Errorf("failed to read response body: %w", err)
	}
	return buf, resp.StatusCode, resp.Header, nil
}

// getMayaChainURL with the given path
func (b *mayachainBridge) getMayaChainURL(path string) string {
	if strings.HasPrefix(b.cfg.ChainHost, "http") {
		return fmt.Sprintf("%s/%s", b.cfg.ChainHost, path)
	}

	uri := url.URL{
		Scheme: "http",
		Host:   b.cfg.ChainHost,
		Path:   path,
	}
	return uri.String()
}

// getAccountNumberAndSequenceNumber returns account and Sequence number required to post into mayachain
func (b *mayachainBridge) getAccountNumberAndSequenceNumber() (uint64, uint64, error) {
	path := fmt.Sprintf("%s/%s", AuthAccountEndpoint, b.keys.GetSignerInfo().GetAddress())

	body, _, err := b.getWithPath(path)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to get auth accounts: %w", err)
	}

	var resp types.AccountResp
	if err := json.Unmarshal(body, &resp); err != nil {
		return 0, 0, fmt.Errorf("failed to unmarshal account resp: %w", err)
	}
	acc := resp.Result.Value

	return acc.AccountNumber, acc.Sequence, nil
}

// GetConfig return the configuration
func (b *mayachainBridge) GetConfig() config.BifrostClientConfiguration {
	return b.cfg
}

// PostKeysignFailure generate and  post a keysign fail tx to mayachan
func (b *mayachainBridge) PostKeysignFailure(blame stypes.Blame, height int64, memo string, coins common.Coins, pubkey common.PubKey) (common.TxID, error) {
	start := time.Now()
	defer func() {
		b.m.GetHistograms(metrics.SignToMayachainDuration).Observe(time.Since(start).Seconds())
	}()

	if blame.IsEmpty() {
		// MsgTssKeysignFail will fail validation if having no FailReason.
		blame.FailReason = "no fail reason available"
	}
	msg, err := stypes.NewMsgTssKeysignFail(height, blame, memo, coins, b.keys.GetSignerInfo().GetAddress(), pubkey)
	if err != nil {
		return common.BlankTxID, fmt.Errorf("fail to create keysign fail message: %w", err)
	}
	return b.Broadcast(msg)
}

// GetErrataMsg get errata tx from params
func (b *mayachainBridge) GetErrataMsg(txID common.TxID, chain common.Chain) sdk.Msg {
	return stypes.NewMsgErrataTx(txID, chain, b.keys.GetSignerInfo().GetAddress())
}

// GetSolvencyMsg create MsgSolvency from the given parameters
func (b *mayachainBridge) GetSolvencyMsg(height int64, chain common.Chain, pubKey common.PubKey, coins common.Coins) sdk.Msg {
	// To prevent different MsgSolvency ID incompatibility between nodes with different coin-observation histories,
	// only report coins for which the amounts are not currently 0.
	coins = coins.NoneEmpty()
	msg, err := stypes.NewMsgSolvency(chain, pubKey, coins, height, b.keys.GetSignerInfo().GetAddress())
	if err != nil {
		b.logger.Err(err).Msg("fail to create MsgSolvency")
		return nil
	}
	return msg
}

// GetExInfoMsg create MsgExInfo from the given parameters
func (b *mayachainBridge) GetExInfoMsg(exInfo stypes.ExInfo) sdk.Msg {
	msg, err := stypes.NewMsgExInfo(exInfo, b.keys.GetSignerInfo().GetAddress())
	if err != nil {
		b.logger.Err(err).Msg("fail to create MsgExInfo")
		return nil
	}
	return msg
}

// GetKeygenStdTx get keygen tx from params
func (b *mayachainBridge) GetKeygenStdTx(poolPubKey common.PubKey, keysharesBackup []byte, blame []stypes.Blame, inputPks common.PubKeys, keygenType stypes.KeygenType, chains common.Chains, height, keygenTime int64, poolPubKeyEddsa common.PubKey, keysharesBackupEddsa []byte) (sdk.Msg, error) {
	// Get the current version to determine which message constructor to use
	version, err := b.GetMayachainVersion()
	if err != nil {
		// If we can't get version, default to V2 (current behavior)
		b.logger.Warn().Err(err).Msg("failed to get mayachain version, defaulting to NewMsgTssPoolV2")
		return newMsgTssPoolV2WithLegacyBlame(inputPks.Strings(), poolPubKey, keysharesBackup, keygenType, height, blame, chains.Strings(), b.keys.GetSignerInfo().GetAddress(), keygenTime, poolPubKeyEddsa, keysharesBackupEddsa)
	}

	// Pre-v124: Use NewMsgTssPool which populates BlameLegacy field
	if version.LT(semver.MustParse("1.124.0")) {
		// Convert []Blame to single Blame for pre-v124
		var singleBlame stypes.Blame
		if len(blame) > 0 {
			singleBlame = blame[0]
		}
		return stypes.NewMsgTssPool(inputPks.Strings(), poolPubKey, keysharesBackup, keygenType, height, singleBlame, chains.Strings(), b.keys.GetSignerInfo().GetAddress(), keygenTime)
	}

	// v124+: Use NewMsgTssPoolV2 which populates Blame field
	return newMsgTssPoolV2WithLegacyBlame(inputPks.Strings(), poolPubKey, keysharesBackup, keygenType, height, blame, chains.Strings(), b.keys.GetSignerInfo().GetAddress(), keygenTime, poolPubKeyEddsa, keysharesBackupEddsa)
}

// newMsgTssPoolV2WithLegacyBlame builds a v2 MsgTssPool and mirrors the first
// blame entry into the deprecated BlameLegacy field.
//
// MsgTssPool.ValidateBasic still classifies success/failure via IsSuccess(),
// which reads BlameLegacy, while NewMsgTssPoolV2 populates only the newer
// repeated Blame field. Left empty, a *failed* keygen therefore looks like a
// successful one carrying no pool pubkey, and ValidateBasic rejects it with
// ErrUnknownRequest — ABCI code 6. mayaclient's Broadcast treats code 6 as
// "ignore and move on", so the report is discarded without an error and the
// signer logs a successful send. The net effect on v1.124.0+ is that no keygen
// failure can ever be reported: no blame reaches consensus, nobody is jailed,
// and the Ready set is never reset, so a failed churn retries forever in
// silence.
//
// Fixing it here rather than in ValidateBasic keeps this out of consensus
// code. The transaction ID is derived from the Blame slice by getTssIDV2 and
// not from BlameLegacy, so msg.ID is unchanged and validateV124's
// recreate-and-compare check still passes; handleV124 reads msg.Blame and
// IsSuccessV2(), both untouched. Every node validates identical bytes
// identically, so mixed versions during a rollout are safe.
func newMsgTssPoolV2WithLegacyBlame(
	pks []string,
	poolPk common.PubKey,
	keysharesBackup []byte,
	keygenType stypes.KeygenType,
	height int64,
	blame []stypes.Blame,
	chains []string,
	signer cosmos.AccAddress,
	keygenTime int64,
	poolPubKeyEddsa common.PubKey,
	keysharesBackupEddsa []byte,
) (sdk.Msg, error) {
	msg, err := stypes.NewMsgTssPoolV2(pks, poolPk, keysharesBackup, keygenType, height, blame, chains, signer, keygenTime, poolPubKeyEddsa, keysharesBackupEddsa)
	if err != nil {
		return nil, err
	}
	if len(blame) > 0 {
		msg.BlameLegacy = blame[0]
	}
	return msg, nil
}

// GetObservationsStdTx get observations tx from txIns
//
// A single tx must never fail the batch. The observer sends the batch as one
// MAYAChain tx and retries a failed batch as a whole, so one tx that cannot be
// sent would keep every other observation in the batch, outbounds included,
// from ever reaching MAYAChain. An outbound that is never observed is
// rescheduled and paid a second time. A tx that cannot be sent is therefore
// left out and logged, and the rest of the batch goes out.
//
// accepted holds the indices in txIns of the txs the messages carry, in
// ascending order. unresolved holds, in ascending order, the indices of the
// txs that cannot be placed against their vault yet: on a chain whose vault
// address comes from the address lookup (ed25519, such as ADA), the lookup
// failed or the tx is neither from nor to the address it gave. The lookup can
// give the right address once the pubkey manager loads the vault's ed25519
// key, so the caller must keep these txs, as one of them can be an outbound.
// On other chains the vault address is derived from the key itself and the
// same answer comes back every time, so such a tx is dropped. Every other tx
// that is left out can never be sent either: a duplicate of a tx in the batch,
// or a tx MAYAChain rejects as invalid.
func (b *mayachainBridge) GetObservationsStdTx(txIns stypes.ObservedTxs) (msgs []cosmos.Msg, accepted, unresolved []int, err error) {
	if len(txIns) == 0 {
		return nil, nil, nil, nil
	}
	inbound := stypes.ObservedTxs{}
	outbound := stypes.ObservedTxs{}
	// the index in txIns of each tx in inbound and in outbound
	var inboundAt, outboundAt []int

	// Each vault address is resolved once per batch. Both sides of a vault to
	// same vault tx are then placed or kept together: they are only told apart
	// by their order in the batch.
	type vaultAddress struct {
		addr common.Address
		err  error
		// fromLookup tells that the address came from the address lookup, so a
		// later lookup can give another answer
		fromLookup bool
	}
	vaultAddresses := make(map[string]vaultAddress)

	// spilt our txs into inbound vs outbound txs
	for i, tx := range txIns {
		chain := tx.Tx.Chain // a coinless tx (e.g. an EVM cancel) belongs to the chain it was observed on
		if len(tx.Tx.Coins) > 0 {
			chain = tx.Tx.Coins[0].Asset.Chain
		}

		key := chain.String() + "|" + tx.ObservedPubKey.String()
		resolved, ok := vaultAddresses[key]
		if !ok {
			// For ed25519 chains like ADA, use the address lookup callback if available
			// to get the correct pool address from the vault's ed25519 pubkey
			if b.addressLookup != nil && chain.GetSigningAlgo() == common.SigningAlgoEd25519 {
				resolved.addr, resolved.err = b.addressLookup(tx.ObservedPubKey, chain)
				resolved.fromLookup = true
			} else {
				resolved.addr, resolved.err = tx.ObservedPubKey.GetAddress(chain)
			}
			vaultAddresses[key] = resolved
		}
		if resolved.err != nil {
			b.errCounter.WithLabelValues("observed_vault_address_unresolved", chain.String()).Inc()
			if resolved.fromLookup {
				b.logger.Err(resolved.err).
					Stringer("chain", chain).
					Stringer("tx", tx.Tx.ID).
					Stringer("vault", tx.ObservedPubKey).
					Msg("fail to resolve the observed vault address, keeping the tx for a retry")
				unresolved = append(unresolved, i)
			} else {
				b.logger.Err(resolved.err).
					Stringer("chain", chain).
					Stringer("tx", tx.Tx.ID).
					Stringer("vault", tx.ObservedPubKey).
					Msg("fail to derive the observed vault address, dropping the tx")
			}
			continue
		}
		obAddr := resolved.addr
		toVault := tx.Tx.ToAddress.Equals(obAddr)
		fromVault := tx.Tx.FromAddress.Equals(obAddr)
		// for outbound transaction , there is no need to do confirmation counting
		outboundTx := tx
		outboundTx.FinaliseHeight = tx.BlockHeight

		// for consolidate UTXO tx, both From & To address will be the asgard address
		// thus here we need to make sure that one add to inbound , the other add to outbound
		switch {
		case toVault && !inbound.Contains(tx):
			inbound = append(inbound, tx)
			inboundAt = append(inboundAt, i)
		case fromVault && !outbound.Contains(outboundTx):
			outbound = append(outbound, outboundTx)
			outboundAt = append(outboundAt, i)
		case toVault || fromVault:
			// The same tx is in the batch more than once, for example a Cosmos tx
			// that carries several identical messages. The first copy is enough.
			b.errCounter.WithLabelValues("duplicate_observed_tx", chain.String()).Inc()
			b.logger.Error().
				Stringer("chain", chain).
				Stringer("tx", tx.Tx.ID).
				Msg("observed tx is already in the batch, dropping the duplicate")
		case resolved.fromLookup:
			// The observer only observes a tx for a vault whose address it sent
			// or received, so the lookup answered differently here: the pubkey
			// manager has not loaded the vault's ed25519 key and derived the
			// address from the main key instead.
			b.errCounter.WithLabelValues("observed_tx_not_from_or_to_vault", chain.String()).Inc()
			b.logger.Error().
				Stringer("chain", chain).
				Stringer("tx", tx.Tx.ID).
				Stringer("observed_address", obAddr).
				Stringer("from", tx.Tx.FromAddress).
				Stringer("to", tx.Tx.ToAddress).
				Msg("observed tx is neither from nor to its observed vault, keeping it for a retry")
			unresolved = append(unresolved, i)
		default:
			b.errCounter.WithLabelValues("observed_tx_not_from_or_to_vault", chain.String()).Inc()
			b.logger.Error().
				Stringer("chain", chain).
				Stringer("tx", tx.Tx.ID).
				Stringer("observed_address", obAddr).
				Stringer("from", tx.Tx.FromAddress).
				Stringer("to", tx.Tx.ToAddress).
				Msg("observed tx is neither from nor to its observed vault, dropping it")
		}
	}

	// An empty signer fails every message whatever txs it carries. It is not a
	// problem of any tx, so keep the batch for a retry instead of dropping txs.
	signer := b.keys.GetSignerInfo().GetAddress()
	if signer.Empty() {
		return nil, nil, nil, errors.New("signer address is empty")
	}

	// Inbound and outbound messages go out in one MAYAChain tx, so every
	// message has to be valid: one invalid message gets the other one rejected
	// with it.
	inboundGroups := b.validObservedTxGroups(inbound, func(txs stypes.ObservedTxs) error {
		return stypes.NewMsgObservedTxIn(txs, signer).ValidateBasic()
	})
	for _, group := range inboundGroups {
		txs := make(stypes.ObservedTxs, 0, len(group))
		for _, at := range group {
			txs = append(txs, inbound[at])
			accepted = append(accepted, inboundAt[at])
		}
		msgs = append(msgs, stypes.NewMsgObservedTxIn(txs, signer))
	}
	outboundGroups := b.validObservedTxGroups(outbound, func(txs stypes.ObservedTxs) error {
		return stypes.NewMsgObservedTxOut(txs, signer).ValidateBasic()
	})
	for _, group := range outboundGroups {
		txs := make(stypes.ObservedTxs, 0, len(group))
		for _, at := range group {
			txs = append(txs, outbound[at])
			accepted = append(accepted, outboundAt[at])
		}
		msgs = append(msgs, stypes.NewMsgObservedTxOut(txs, signer))
	}
	sort.Ints(accepted)

	return msgs, accepted, unresolved, nil
}

// validObservedTxGroups returns the positions in txs of the txs to send, grouped
// one message per group, such that every group passes validate. MAYAChain
// validates a message as a whole, so one invalid tx would get every observation
// sent with it rejected.
//
// The common case is one validation of the whole set and one group. Only when
// that fails is each tx validated on its own and the failing ones dropped; a
// set with no valid tx yields no group. Txs that pass on their own are expected
// to pass together, because MAYAChain has no rule across the txs of a message.
// Should that ever change, each tx goes out in a message of its own rather
// than being dropped.
func (b *mayachainBridge) validObservedTxGroups(txs stypes.ObservedTxs, validate func(stypes.ObservedTxs) error) [][]int {
	if len(txs) == 0 {
		return nil
	}
	if validate(txs) == nil {
		all := make([]int, len(txs))
		for i := range txs {
			all[i] = i
		}
		return [][]int{all}
	}
	valid := make(stypes.ObservedTxs, 0, len(txs))
	validAt := make([]int, 0, len(txs))
	for i, tx := range txs {
		if err := validate(stypes.ObservedTxs{tx}); err != nil {
			b.errCounter.WithLabelValues("invalid_observed_tx", tx.Tx.Chain.String()).Inc()
			b.logger.Error().Err(err).
				Stringer("chain", tx.Tx.Chain).
				Stringer("tx", tx.Tx.ID).
				Msg("observed tx fails validation, dropping it from the batch")
			continue
		}
		valid = append(valid, tx)
		validAt = append(validAt, i)
	}
	if len(valid) == 0 {
		return nil
	}
	err := validate(valid)
	if err == nil {
		return [][]int{validAt}
	}
	b.logger.Error().Err(err).Int("txs", len(valid)).Msg("observed txs are valid one by one but not together, sending one message per tx")
	groups := make([][]int, 0, len(validAt))
	for _, at := range validAt {
		groups = append(groups, []int{at})
	}
	return groups
}

// EnsureNodeWhitelistedWithTimeout check node is whitelisted with timeout retry
func (b *mayachainBridge) EnsureNodeWhitelistedWithTimeout() error {
	for {
		select {
		case <-time.After(time.Hour):
			return errors.New("Observer is not whitelisted yet")
		default:
			err := b.EnsureNodeWhitelisted()
			if err == nil {
				// node had been whitelisted
				return nil
			}
			b.logger.Error().Err(err).Msg("observer is not whitelisted , will retry a bit later")
			time.Sleep(time.Second * 30)
		}
	}
}

// EnsureNodeWhitelisted will call to mayachain to check whether the observer had been whitelist or not
func (b *mayachainBridge) EnsureNodeWhitelisted() error {
	status, err := b.FetchNodeStatus()
	if err != nil {
		return fmt.Errorf("failed to get node status: %w", err)
	}
	if status == stypes.NodeStatus_Unknown {
		return fmt.Errorf("node account status %s , will not be able to forward transaction to mayachain", status)
	}
	return nil
}

// FetchNodeStatus get current node status from mayachain
func (b *mayachainBridge) FetchNodeStatus() (stypes.NodeStatus, error) {
	bepAddr := b.keys.GetSignerInfo().GetAddress().String()
	if len(bepAddr) == 0 {
		return stypes.NodeStatus_Unknown, errors.New("bep address is empty")
	}
	na, err := b.GetNodeAccount(bepAddr)
	if err != nil {
		return stypes.NodeStatus_Unknown, fmt.Errorf("failed to get node status: %w", err)
	}
	return na.Status, nil
}

// GetKeysignParty call into mayachain to get the node accounts that should be join together to sign the message
func (b *mayachainBridge) GetKeysignParty(vaultPubKey common.PubKey) (common.PubKeys, error) {
	p := fmt.Sprintf(SignerMembershipEndpoint, vaultPubKey.String())
	result, _, err := b.getWithPath(p)
	if err != nil {
		return common.PubKeys{}, fmt.Errorf("fail to get key sign party from mayachain: %w", err)
	}
	var keys common.PubKeys
	if err := json.Unmarshal(result, &keys); err != nil {
		return common.PubKeys{}, fmt.Errorf("fail to unmarshal result to pubkeys:%w", err)
	}
	return keys, nil
}

// IsCatchingUp returns bool for if mayachain is catching up to the rest of the
// nodes. Returns yes, if it is, false if it is caught up.
func (b *mayachainBridge) IsCatchingUp() (bool, error) {
	uri := url.URL{
		Scheme: "http",
		Host:   b.cfg.ChainRPC,
		Path:   StatusEndpoint,
	}

	body, _, err := b.get(uri.String())
	if err != nil {
		return false, fmt.Errorf("failed to get status data: %w", err)
	}

	var resp struct {
		Result struct {
			SyncInfo struct {
				CatchingUp bool `json:"catching_up"`
			} `json:"sync_info"`
		} `json:"result"`
	}

	if err := json.Unmarshal(body, &resp); err != nil {
		return false, fmt.Errorf("failed to unmarshal tendermint status: %w", err)
	}
	return resp.Result.SyncInfo.CatchingUp, nil
}

// HasNetworkFee checks whether the given chain has set a network fee - determined by
// whether the `outbound_tx_size` for the inbound address response is non-zero.
func (b *mayachainBridge) HasNetworkFee(chain common.Chain) (bool, error) {
	buf, s, err := b.getWithPath(InboundAddressesEndpoint)
	if err != nil {
		return false, fmt.Errorf("fail to get inbound addresses: %w", err)
	}
	if s != http.StatusOK {
		return false, fmt.Errorf("unexpected status code: %d", s)
	}

	var resp []openapi.InboundAddress
	if err := json.Unmarshal(buf, &resp); err != nil {
		return false, fmt.Errorf("fail to unmarshal inbound addresses: %w", err)
	}

	for _, addr := range resp {
		if addr.Chain != nil && *addr.Chain == chain.String() && addr.OutboundTxSize != nil {
			size, err := strconv.ParseInt(*addr.OutboundTxSize, 10, 64)
			if err != nil {
				return false, fmt.Errorf("fail to parse outbound_tx_size: %w", err)
			}
			return size > 0, nil
		}
	}

	return false, fmt.Errorf("no inbound address found for chain: %s", chain)
}

// GetInboundAddressForChain fetches the inbound address configuration for a specific chain.
// This includes shielded memo configuration if available (e.g., for ZEC).
func (b *mayachainBridge) GetInboundAddressForChain(chain common.Chain) (*openapi.InboundAddress, error) {
	buf, s, err := b.getWithPath(InboundAddressesEndpoint)
	if err != nil {
		return nil, fmt.Errorf("fail to get inbound addresses: %w", err)
	}
	if s != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code: %d", s)
	}

	var resp []openapi.InboundAddress
	if err := json.Unmarshal(buf, &resp); err != nil {
		return nil, fmt.Errorf("fail to unmarshal inbound addresses: %w", err)
	}

	for _, addr := range resp {
		if addr.Chain != nil && *addr.Chain == chain.String() {
			return &addr, nil
		}
	}

	return nil, fmt.Errorf("no inbound address found for chain: %s", chain)
}

// GetNetworkFee get chain's network fee from THORNode.
func (b *mayachainBridge) GetNetworkFee(chain common.Chain) (transactionSize, transactionFeeRate uint64, err error) {
	buf, s, err := b.getWithPath(InboundAddressesEndpoint)
	if err != nil {
		return 0, 0, fmt.Errorf("fail to get inbound addresses: %w", err)
	}
	if s != http.StatusOK {
		return 0, 0, fmt.Errorf("unexpected status code: %d", s)
	}
	var resp []openapi.InboundAddress
	if err = json.Unmarshal(buf, &resp); err != nil {
		return 0, 0, fmt.Errorf("fail to unmarshal to json: %w", err)
	}

	for _, addr := range resp {
		if addr.Chain != nil && *addr.Chain == chain.String() {
			// Default values if nil or unfound are 0.
			if addr.OutboundTxSize != nil {
				transactionSize, err = strconv.ParseUint(*addr.OutboundTxSize, 10, 64)
				if err != nil {
					return 0, 0, fmt.Errorf("fail to parse outbound_tx_size: %w", err)
				}
			}
			if addr.ObservedFeeRate != nil {
				transactionFeeRate, err = strconv.ParseUint(*addr.ObservedFeeRate, 10, 64)
				if err != nil {
					return 0, 0, fmt.Errorf("fail to parse observed_fee_rate: %w", err)
				}
			}
			// Having found the chain, do not continue through the remaining chains.
			break
		}
	}
	return
}

// WaitToCatchUp wait for mayachain to catch up
func (b *mayachainBridge) WaitToCatchUp() error {
	for {
		yes, err := b.IsCatchingUp()
		if err != nil {
			return err
		}
		if !yes {
			break
		}
		b.logger.Info().Msg("mayachain is not caught up... waiting...")
		time.Sleep(constants.MayachainBlockTime)
	}
	return nil
}

// GetAsgards retrieve all the asgard vaults from mayachain
func (b *mayachainBridge) GetAsgards() (stypes.Vaults, error) {
	buf, s, err := b.getWithPath(AsgardVault)
	if err != nil {
		return nil, fmt.Errorf("fail to get asgard vaults: %w", err)
	}
	if s != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code %d", s)
	}
	var vaults stypes.Vaults
	if err := json.Unmarshal(buf, &vaults); err != nil {
		return nil, fmt.Errorf("fail to unmarshal asgard vaults from json: %w", err)
	}
	return vaults, nil
}

// GetVault retrieves a specific vault from thorchain.
func (b *mayachainBridge) GetVault(pubkey string) (stypes.Vault, error) {
	return b.GetVaultWithContext(context.Background(), pubkey)
}

// GetVaultWithContext allows the caller to cancel the vault lookup and retries.
func (b *mayachainBridge) GetVaultWithContext(ctx context.Context, pubkey string) (stypes.Vault, error) {
	buf, s, err := b.getWithContext(ctx, b.getMayaChainURL(fmt.Sprintf(VaultEndpoint, pubkey)))
	if err != nil {
		return stypes.Vault{}, fmt.Errorf("fail to get vault: %w", err)
	}
	if s != http.StatusOK {
		return stypes.Vault{}, fmt.Errorf("unexpected status code %d", s)
	}
	var vault stypes.Vault
	if err = json.Unmarshal(buf, &vault); err != nil {
		return stypes.Vault{}, fmt.Errorf("fail to unmarshal vault from json: %w", err)
	}
	return vault, nil
}

func (b *mayachainBridge) getVaultPubkeys() ([]byte, error) {
	buf, s, err := b.getWithPath(PubKeysEndpoint)
	if err != nil {
		return nil, fmt.Errorf("fail to get asgard vaults: %w", err)
	}
	if s != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code %d", s)
	}
	return buf, nil
}

// GetPubKeys retrieves vault pubkeys (grouped: one entry per vault with both secp256k1 and ed25519)
func (b *mayachainBridge) GetPubKeys() ([]PubKeyContractAddressPair, error) {
	buf, err := b.getVaultPubkeys()
	if err != nil {
		return nil, fmt.Errorf("fail to get vault pubkeys ,err: %w", err)
	}
	var result openapi.VaultPubkeysResponse
	if err = json.Unmarshal(buf, &result); err != nil {
		return nil, fmt.Errorf("fail to unmarshal pubkeys: %w", err)
	}
	var addressPairs []PubKeyContractAddressPair
	for _, v := range append(result.Asgard, append(result.Yggdrasil, result.Inactive...)...) {
		kp := PubKeyContractAddressPair{
			PubKey:    common.PubKey(v.PubKey), // Main secp256k1 (vault identifier)
			Contracts: make(map[common.Chain]common.Address),
		}
		// Add ed25519 pubkey if available
		if v.PubKeyEddsa != nil && *v.PubKeyEddsa != "" {
			kp.EddsaPubKey = common.PubKey(*v.PubKeyEddsa)
		}
		for _, item := range v.Routers {
			kp.Contracts[common.Chain(*item.Chain)] = common.Address(*item.Router)
		}
		addressPairs = append(addressPairs, kp)
	}
	return addressPairs, nil
}

// GetAsgardPubKeys retrieves asgard vault pubkeys (grouped: one entry per vault with both secp256k1 and ed25519)
func (b *mayachainBridge) GetAsgardPubKeys() ([]PubKeyContractAddressPair, error) {
	buf, err := b.getVaultPubkeys()
	if err != nil {
		return nil, fmt.Errorf("fail to get vault pubkeys ,err: %w", err)
	}
	var result openapi.VaultPubkeysResponse
	if err = json.Unmarshal(buf, &result); err != nil {
		return nil, fmt.Errorf("fail to unmarshal pubkeys: %w", err)
	}
	var addressPairs []PubKeyContractAddressPair
	for _, v := range append(result.Asgard, result.Inactive...) {
		kp := PubKeyContractAddressPair{
			PubKey:    common.PubKey(v.PubKey), // Main secp256k1 (vault identifier)
			Contracts: make(map[common.Chain]common.Address),
		}
		// Add ed25519 pubkey if available
		if v.PubKeyEddsa != nil && *v.PubKeyEddsa != "" {
			kp.EddsaPubKey = common.PubKey(*v.PubKeyEddsa)
		}
		for _, item := range v.Routers {
			kp.Contracts[common.Chain(*item.Chain)] = common.Address(*item.Router)
		}
		addressPairs = append(addressPairs, kp)
	}
	return addressPairs, nil
}

// PostNetworkFee send network fee message to MAYANode
func (b *mayachainBridge) PostNetworkFee(height int64, chain common.Chain, transactionSize, transactionRate uint64) (common.TxID, error) {
	// never vote a network fee for a chain the network has not activated
	activated, err := IsChainActivated(b, chain)
	if err != nil {
		return common.BlankTxID, fmt.Errorf("fail to check activation of %s: %w", chain, err)
	}
	if !activated {
		return common.BlankTxID, fmt.Errorf("network fee for %s: %w", chain, ErrChainNotActivated)
	}
	nodeStatus, err := b.FetchNodeStatus()
	if err != nil {
		return common.BlankTxID, fmt.Errorf("failed to get node status: %w", err)
	}

	if nodeStatus != stypes.NodeStatus_Active {
		return common.BlankTxID, nil
	}
	start := time.Now()
	defer func() {
		b.m.GetHistograms(metrics.SignToMayachainDuration).Observe(time.Since(start).Seconds())
	}()
	msg := stypes.NewMsgNetworkFee(height, chain, transactionSize, transactionRate, b.keys.GetSignerInfo().GetAddress())
	return b.Broadcast(msg)
}

// GetConstants from mayanode
func (b *mayachainBridge) GetConstants() (map[string]int64, error) {
	var result struct {
		Int64Values map[string]int64 `json:"int_64_values"`
	}
	buf, s, err := b.getWithPath(MayachainConstants)
	if err != nil {
		return nil, fmt.Errorf("fail to get constants: %w", err)
	}
	if s != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code: %d", s)
	}
	if err := json.Unmarshal(buf, &result); err != nil {
		return nil, fmt.Errorf("fail to unmarshal to json: %w", err)
	}
	return result.Int64Values, nil
}

// RagnarokInProgress is to query mayachain to check whether ragnarok had been triggered
func (b *mayachainBridge) RagnarokInProgress() (bool, error) {
	buf, s, err := b.getWithPath(RagnarokEndpoint)
	if err != nil {
		return false, fmt.Errorf("fail to get ragnarok status: %w", err)
	}
	if s != http.StatusOK {
		return false, fmt.Errorf("unexpected status code: %d", s)
	}
	var ragnarok bool
	if err := json.Unmarshal(buf, &ragnarok); err != nil {
		return false, fmt.Errorf("fail to unmarshal ragnarok status: %w", err)
	}
	return ragnarok, nil
}

// GetMayachainVersion retrieve mayachain version
func (b *mayachainBridge) GetMayachainVersion() (semver.Version, error) {
	buf, s, err := b.getWithPath(ChainVersionEndpoint)
	if err != nil {
		return semver.Version{}, fmt.Errorf("fail to get BASEChain version: %w", err)
	}
	if s != http.StatusOK {
		return semver.Version{}, fmt.Errorf("unexpected status code: %d", s)
	}
	var version openapi.VersionResponse
	if err := json.Unmarshal(buf, &version); err != nil {
		return semver.Version{}, fmt.Errorf("fail to unmarshal BASEChain version : %w", err)
	}
	v, parseErr := semver.Parse(version.Current)
	if parseErr != nil {
		return semver.Version{}, fmt.Errorf("fail to parse BASEChain version %q: %w", version.Current, parseErr)
	}
	return v, nil
}

// GetMimir - get mimir settings
func (b *mayachainBridge) GetMimir(key string) (int64, error) {
	buf, s, err := b.getWithPath(MimirEndpoint + "/key/" + key)
	if err != nil {
		return 0, fmt.Errorf("fail to get mimir: %w", err)
	}
	if s != http.StatusOK {
		return 0, fmt.Errorf("unexpected status code: %d", s)
	}
	var value int64
	if err := json.Unmarshal(buf, &value); err != nil {
		return 0, fmt.Errorf("fail to unmarshal mimir: %w", err)
	}
	return value, nil
}

// GetAdminMimirLock reports whether the latest mimir value of key was set by
// admin under a lock (see GetAdminMimirLockAtHeight).
func (b *mayachainBridge) GetAdminMimirLock(key string) (bool, error) {
	buf, s, err := b.getWithPath(MimirEndpoint + "/admin_lock/" + key)
	if err != nil {
		return false, fmt.Errorf("fail to get mimir admin lock: %w", err)
	}
	if s != http.StatusOK {
		return false, fmt.Errorf("unexpected status code: %d", s)
	}
	var locked bool
	if err := json.Unmarshal(buf, &locked); err != nil {
		return false, fmt.Errorf("fail to unmarshal mimir admin lock: %w", err)
	}
	return locked, nil
}

// GetConfigInt64 resolves a consensus value the way mayanode's keeper does:
// the mimir override when one is set (>= 0), otherwise the constant default
// for the current version. Use it for any value that consensus also enforces,
// so bifrost can never drift from what the chain validates.
func (b *mayachainBridge) GetConfigInt64(key constants.ConstantName) (int64, error) {
	if v, err := b.GetMimir(key.String()); err == nil && v >= 0 {
		return v, nil
	}
	values, err := b.GetConstants()
	if err != nil {
		return 0, fmt.Errorf("fail to resolve %s: %w", key, err)
	}
	v, ok := values[key.String()]
	if !ok {
		return 0, fmt.Errorf("fail to resolve %s: not a known constant", key)
	}
	return v, nil
}

// GetMimirWithRef is a helper function to more readably insert references (such as Asset MimirString or Chain) into Mimir key templates.
func (b *mayachainBridge) GetMimirWithRef(template, ref string) (int64, error) {
	// 'template' should be something like "Halt%sChain" (to halt an arbitrary specified chain)
	// or "Ragnarok-%s" (to halt the pool of an arbitrary specified Asset (MimirString used for Assets to join Chain and Symbol with a hyphen).
	key := fmt.Sprintf(template, ref)
	return b.GetMimir(key)
}

// PubKeyContractAddressPair is an entry to map pubkey and contract addresses
type PubKeyContractAddressPair struct {
	PubKey      common.PubKey                   // Main secp256k1 (vault identifier)
	EddsaPubKey common.PubKey                   // Vault's ed25519 for address derivation (e.g., ADA)
	Contracts   map[common.Chain]common.Address // Smart contract addresses per chain
}

// GetContractAddress retrieve the contract address from asgard
func (b *mayachainBridge) GetContractAddress() ([]PubKeyContractAddressPair, error) {
	buf, s, err := b.getWithPath(InboundAddressesEndpoint)
	if err != nil {
		return nil, fmt.Errorf("fail to get inbound addresses: %w", err)
	}
	if s != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code: %d", s)
	}
	type address struct {
		Chain   common.Chain   `json:"chain"`
		PubKey  common.PubKey  `json:"pub_key"`
		Address common.Address `json:"address"`
		Router  common.Address `json:"router"`
		Halted  bool           `json:"halted"`
	}
	var resp []address
	if err := json.Unmarshal(buf, &resp); err != nil {
		return nil, fmt.Errorf("fail to unmarshal response: %w", err)
	}
	var result []PubKeyContractAddressPair
	for _, item := range resp {
		exist := false
		for _, pair := range result {
			if item.PubKey.Equals(pair.PubKey) {
				pair.Contracts[item.Chain] = item.Router
				exist = true
				break
			}
		}
		if !exist {
			pair := PubKeyContractAddressPair{
				PubKey:    item.PubKey,
				Contracts: map[common.Chain]common.Address{},
			}
			pair.Contracts[item.Chain] = item.Router
			result = append(result, pair)
		}
	}
	return result, nil
}

// GetPools get pools from MAYAChain
func (b *mayachainBridge) GetPools() (stypes.Pools, error) {
	buf, s, err := b.getWithPath(PoolsEndpoint)
	if err != nil {
		return nil, fmt.Errorf("fail to get pools addresses: %w", err)
	}
	if s != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code: %d", s)
	}
	var pools stypes.Pools
	if err := json.Unmarshal(buf, &pools); err != nil {
		return nil, fmt.Errorf("fail to unmarshal pools from json: %w", err)
	}
	return pools, nil
}

// GetMAYAName get MAYAName from MAYAChain
func (b *mayachainBridge) GetMAYAName(name string) (stypes.MAYAName, error) {
	p := fmt.Sprintf(MAYANameEndpoint, name)
	buf, s, err := b.getWithPath(p)
	if err != nil {
		return stypes.MAYAName{}, fmt.Errorf("fail to get MAYAName: %w", err)
	}
	if s != http.StatusOK {
		return stypes.MAYAName{}, fmt.Errorf("unexpected status code: %d", s)
	}
	var tn stypes.MAYAName
	if err := json.Unmarshal(buf, &tn); err != nil {
		return stypes.MAYAName{}, fmt.Errorf("fail to unmarshal MAYANames from json: %w", err)
	}
	return tn, nil
}

// GetTxDetails returns MAYAChain's observed tx voter for the given hash, the
// inbound voter or, when there is none, the outbound voter. A hash MAYAChain
// has no voter for is reported as an error, like any other failed query.
func (b *mayachainBridge) GetTxDetails(txID common.TxID) (openapi.TxDetailsResponse, error) {
	buf, s, err := b.getWithPath(fmt.Sprintf(TxDetailsEndpoint, txID))
	if err != nil {
		return openapi.TxDetailsResponse{}, fmt.Errorf("fail to get tx details: %w", err)
	}
	if s != http.StatusOK {
		return openapi.TxDetailsResponse{}, fmt.Errorf("unexpected status code: %d", s)
	}
	var details openapi.TxDetailsResponse
	if err := json.Unmarshal(buf, &details); err != nil {
		return openapi.TxDetailsResponse{}, fmt.Errorf("fail to unmarshal tx details from json: %w", err)
	}
	return details, nil
}
