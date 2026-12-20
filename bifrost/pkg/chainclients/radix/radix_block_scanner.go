package radix

import (
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"gitlab.com/mayachain/mayanode/common/tokenlist"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/radix/coreapi"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/radix/decimal"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/radix/router"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/radix/types"

	"github.com/radixdlt/maya/radix_core_api_client/models"
	ret "github.com/radixdlt/radix-engine-toolkit-go/v2/radix_engine_toolkit_uniffi"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	memo "gitlab.com/mayachain/mayanode/x/mayachain/memo"
)

type RadixScanner struct {
	cfg                config.BifrostBlockScannerConfiguration
	logger             zerolog.Logger
	scannerStorage     blockscanner.ScannerStorage
	metrics            *metrics.Metrics
	coreApiWrapper     *coreapi.CoreApiWrapper
	network            types.Network
	mayaBridge         mayaclient.MayachainBridge
	pubKeyValidator    pubkeymanager.PubKeyValidator
	tokensByAddress    map[string]tokenlist.RadixToken
	networkFeeSnap     atomic.Pointer[feeSnapshot]
	lastFeePostSV      atomic.Int64 // last state version at which we posted a network fee
	signerCacheManager *signercache.CacheManager
}

// feeSnapshot stores an immutable view of the latest network-fee data.
type feeSnapshot struct {
	txSize   uint64
	feeRate  uint64
	feeTotal cosmos.Uint
}

func NewRadixScanner(
	cfg config.BifrostBlockScannerConfiguration,
	scannerStorage blockscanner.ScannerStorage,
	coreApiWrapper *coreapi.CoreApiWrapper,
	mayaBridge mayaclient.MayachainBridge,
	metrics *metrics.Metrics,
	pubKeyValidator pubkeymanager.PubKeyValidator,
	network types.Network,
	tokensByAddress map[string]tokenlist.RadixToken,
	signerCacheManager *signercache.CacheManager,
) (*RadixScanner, error) {
	if scannerStorage == nil {
		return nil, errors.New("scannerStorage is nil")
	}

	if metrics == nil {
		return nil, errors.New("metrics is nil")
	}

	if coreApiWrapper == nil {
		return nil, errors.New("coreApiWrapper is nil")
	}

	logger := log.Logger.With().
		Str("module", "block_scanner").
		Str("chain", common.XRDChain.String()).Logger()

	rs := &RadixScanner{
		cfg:                cfg,
		logger:             logger,
		scannerStorage:     scannerStorage,
		metrics:            metrics,
		coreApiWrapper:     coreApiWrapper,
		network:            network,
		mayaBridge:         mayaBridge,
		pubKeyValidator:    pubKeyValidator,
		tokensByAddress:    tokensByAddress,
		signerCacheManager: signerCacheManager,
	}

	// seed network fee snapshot with defaults
	rs.setNetworkFee(1, XrdFeeEstimateInRadixSubunits.Uint64(), XrdFeeEstimateInMayaSubunits)

	return rs, nil
}

func (e *RadixScanner) FetchMemPool(_ int64) (stypes.TxIn, error) {
	return stypes.TxIn{}, nil
}

func (e *RadixScanner) FetchTxs(fetchHeight, chainHeight int64) (stypes.TxIn, error) {
	committedTxn, err := e.coreApiWrapper.GetSingleTransactionAtStateVersion(fetchHeight)
	if err != nil {
		return stypes.TxIn{}, fmt.Errorf("failed to get txn at state version %d: %w", fetchHeight, err)
	}

	if committedTxn == nil {
		return stypes.TxIn{}, btypes.ErrUnavailableBlock
	}

	txInItems, err := e.extractTxInItemsFromCommittedTxn(*committedTxn)
	if err != nil {
		return stypes.TxIn{}, fmt.Errorf("failed to process committed transaction: %w", err)
	}
	resultantTxIn := stypes.TxIn{
		Count:   strconv.Itoa(len(txInItems)),
		Chain:   common.XRDChain,
		TxArray: txInItems,
	}

	// Supplementary "FetchTxs" action #1: post network fee information to Maya
	err = e.postNetworkFeeToMayaIfNeeded(*committedTxn)
	if err != nil {
		// Non-fatal; log an error and continue
		e.logger.Err(err).Msg("failed to post Radix transaction fee to Maya")
	}

	return resultantTxIn, nil
}

// networkFeePostInterval is the minimum number of state versions between fee posts.
const networkFeePostInterval int64 = 1000

// postNetworkFeeToMayaIfNeeded publishes the latest Radix network fee (derived from the receipt)
// to Maya at a regular cadence. Only user transactions are sampled because system transactions
// (round changes, epoch transitions) have zero cost units and no meaningful fee data.
func (e *RadixScanner) postNetworkFeeToMayaIfNeeded(committedTxn models.CommittedTransactionable) error {
	stateVersion := *committedTxn.GetResultantStateIdentifiers().GetStateVersion()

	// Only sample user transactions; system transactions have zero cost units.
	if _, ok := committedTxn.GetLedgerTransaction().(models.UserLedgerTransactionable); !ok {
		return nil
	}

	// Rate-limit: only post if at least networkFeePostInterval state versions have passed.
	lastPost := e.lastFeePostSV.Load()
	if stateVersion-lastPost < networkFeePostInterval {
		return nil
	}

	feeSummary := committedTxn.GetReceipt().GetFeeSummary()

	txSize, txFeeRate, totalFeeMaya, err := ExtractNetworkFeeFromSummary(feeSummary)
	if err != nil || txSize == 0 || txFeeRate == 0 || totalFeeMaya.IsZero() {
		e.logger.Warn().Err(err).Int64("state_version", stateVersion).Msg("failed to derive network fee from fee summary, using fallback")
		txSize = 1
		txFeeRate = XrdFeeEstimateInRadixSubunits.Uint64()
		totalFeeMaya = XrdFeeEstimateInMayaSubunits
	}

	e.setNetworkFee(txSize, txFeeRate, totalFeeMaya)

	_, err = e.mayaBridge.PostNetworkFee(stateVersion, common.XRDChain, txSize, txFeeRate)
	if err != nil {
		e.logger.Err(err).Int64("state_version", stateVersion).Msg("failed to broadcast network fee to Maya")
		return err
	}

	e.lastFeePostSV.Store(stateVersion)
	return nil
}

func (e *RadixScanner) convertResourceAddressToAsset(resourceAddress string) (common.Asset, error) {
	token, found := e.tokensByAddress[strings.ToUpper(resourceAddress)]
	if !found {
		e.logger.Warn().Msgf("ignoring deposit event because the token address isn't listed")
		return common.EmptyAsset, nil
	}

	if token.Symbol == common.XRDAsset.Symbol.String() {
		return common.XRDAsset, nil
	}

	asset, err := common.NewAsset(fmt.Sprintf("XRD.%s-%s", token.Symbol, token.Address))
	if err != nil {
		return common.EmptyAsset, fmt.Errorf("failed to create asset: %w", err)
	}

	return asset, nil
}

func (e *RadixScanner) extractTxInItemsFromCommittedTxn(committedTxn models.CommittedTransactionable) ([]*stypes.TxInItem, error) {
	stateVersion := *committedTxn.GetResultantStateIdentifiers().GetStateVersion()
	receipt := committedTxn.GetReceipt()

	var (
		txnId        string
		notarizedTxn models.NotarizedTransactionable
		intent       models.TransactionIntentable
	)
	switch ledgerTransaction := committedTxn.GetLedgerTransaction().(type) {
	case models.UserLedgerTransactionable:
		userTransaction := ledgerTransaction
		notarizedTxn = userTransaction.GetNotarizedTransaction()
		if notarizedTxn == nil || notarizedTxn.GetSignedIntent() == nil || notarizedTxn.GetSignedIntent().GetIntent() == nil {
			return nil, fmt.Errorf("malformed user transaction at state version %d: missing intent", stateVersion)
		}
		intent = notarizedTxn.GetSignedIntent().GetIntent()
		if intent.GetHash() == nil {
			return nil, fmt.Errorf("malformed user transaction at state version %d: missing intent hash", stateVersion)
		}
		txnId = *intent.GetHash()
	default:
		// Not a user transaction, ignore
		return []*stypes.TxInItem{}, nil
	}

	routersAddresses := e.pubKeyValidator.GetContracts(common.XRDChain)

	// Check if the transaction failed on-chain
	// If it failed and it's from a vault, remove from signer cache so it can be retried
	if receipt.GetStatus() != nil && *receipt.GetStatus() != models.SUCCEEDED_TRANSACTIONSTATUS {
		txInItem := e.getTxInFromFailedTransaction(txnId, stateVersion, receipt, intent, notarizedTxn, routersAddresses)
		if txInItem != nil {
			errMsg := ""
			if receipt.GetErrorMessage() != nil {
				errMsg = *receipt.GetErrorMessage()
			}
			e.logger.Info().
				Str("txid", txnId).
				Int64("state_version", stateVersion).
				Str("error_message", errMsg).
				Str("sender", txInItem.Sender).
				Str("to", txInItem.To).
				Msgf("vault tx failed with status: %s", receipt.GetStatus().String())

			if e.signerCacheManager != nil {
				if intentHashBech32m := intent.GetHashBech32m(); intentHashBech32m != nil && *intentHashBech32m != "" {
					e.signerCacheManager.RemoveSigned(*intentHashBech32m)
				}
			}
			return []*stypes.TxInItem{txInItem}, nil
		}
		// Not a vault transaction, skip silently
		return []*stypes.TxInItem{}, nil
	}

	version, err := e.mayaBridge.GetMayachainVersion()
	if err != nil {
		e.logger.Error().Err(err).Msgf("fail to get version: err:%s", err)
	}

	var resultantTxInItems []*stypes.TxInItem

	for _, event := range receipt.GetEvents() {
		emitter := event.GetTypeEscaped().GetEmitter()
		emitterIdentifierable, ok := emitter.(models.MethodEventEmitterIdentifierable)
		if ok {
			emitterEntity, err := common.NewAddress(*emitterIdentifierable.GetEntity().GetEntityAddress(), version)
			if err != nil {
				// Ignore `resultantTxInItems` collected so far and return an error
				return []*stypes.TxInItem{}, fmt.Errorf("invalid event emitter address: %w", err)
			}
			eventName := *event.GetTypeEscaped().GetName()
			if slices.Contains(routersAddresses, emitterEntity) {
				switch eventName {
				case router.DepositEventName:
					depositEvent, err := router.DecodeDepositEventFromApiEvent(event, e.network)
					if err != nil {
						// Ignore `resultantTxInItems` collected so far and return an error
						return []*stypes.TxInItem{}, fmt.Errorf("could not decode router deposit event: %w", err)
					}
					txInItem := &stypes.TxInItem{}
					txInItem.BlockHeight = stateVersion
					txInItem.Tx = txnId
					txInItem.Memo = depositEvent.Memo
					txInItem.Sender = depositEvent.Sender
					txInItem.To = depositEvent.VaultAddress

					asset, err := e.convertResourceAddressToAsset(depositEvent.ResourceAddress)
					if err != nil {
						return []*stypes.TxInItem{}, fmt.Errorf("could not convert resource address at state version %d: %w", stateVersion, err)
					}
					// We use this to indicate a non-fatal error, which results in the event being ignored
					if asset == common.EmptyAsset {
						e.logger.Warn().Msgf("ignoring deposit event at state version %d", stateVersion)
						continue
					}

					amountInMayaSubunits := decimal.DecimalSubunitsToMayaRoundingDown(depositEvent.AmountInDecimalSubunits)
					txInItem.Coins = []common.Coin{common.NewCoin(asset, amountInMayaSubunits)}

					totalFee, err := GetTotalTxnFee(receipt)
					if err != nil {
						// Ignore `resultantTxInItems` collected so far and return an error
						return []*stypes.TxInItem{}, fmt.Errorf("could not calculate transaction fee: %w", err)
					}
					txInItem.Gas = totalFee
					e.logger.Info().Msgf("extracted deposit txIn item at height %d memo %s sender %s to %s coins %s gas %s xrd amount %s",
						stateVersion, depositEvent.Memo, txInItem.Sender, txInItem.To, txInItem.Coins, txInItem.Gas, depositEvent.AmountInDecimalSubunits)
					resultantTxInItems = append(resultantTxInItems, txInItem)
				case router.WithdrawEventName:
					withdrawEvent, err := router.DecodeWithdrawEventFromApiEvent(event, e.network)
					if err != nil {
						// Ignore `resultantTxInItems` collected so far and return an error
						return []*stypes.TxInItem{}, fmt.Errorf("could not decode router withdraw event: %w", err)
					}
					txInItem := &stypes.TxInItem{}
					txInItem.BlockHeight = stateVersion
					txInItem.Tx = txnId
					txInItem.Memo = withdrawEvent.Memo
					txInItem.Sender = withdrawEvent.VaultAddress
					txInItem.To = withdrawEvent.IntendedRecipient

					asset, err := e.convertResourceAddressToAsset(withdrawEvent.ResourceAddress)
					if err != nil {
						return []*stypes.TxInItem{}, fmt.Errorf("could not convert resource address at state version %d: %w", stateVersion, err)
					}
					// We use this to indicate a non-fatal error, which results in the event being ignored
					if asset == common.EmptyAsset {
						e.logger.Warn().Msgf("ignoring withdraw event at state version %d", stateVersion)
						continue
					}

					amountInMayaSubunits := decimal.DecimalSubunitsToMayaRoundingUp(withdrawEvent.AmountInDecimalSubunits)
					txInItem.Coins = []common.Coin{common.NewCoin(asset, amountInMayaSubunits)}

					totalFee, err := GetTotalTxnFee(receipt)
					if err != nil {
						// Ignore `resultantTxInItems` collected so far and return an error
						return []*stypes.TxInItem{}, fmt.Errorf("could not calculate transaction fee: %w", err)
					}
					txInItem.Gas = totalFee
					txInItem.Aggregator = withdrawEvent.AggregatorAddress
					txInItem.AggregatorTarget = withdrawEvent.AggregatorTargetAddress
					txInItem.AggregatorTargetLimit = withdrawEvent.AggregatorMinAmount
					e.logger.Info().Msgf("extracted withdrawal txIn item at height %d memo %s sender %s to %s aggregator (%s %s %s) coins %s gas %s xrd amount %s",
						stateVersion, withdrawEvent.Memo, txInItem.Sender, txInItem.To, txInItem.Aggregator, txInItem.AggregatorTarget, txInItem.AggregatorTargetLimit, txInItem.Coins, txInItem.Gas, withdrawEvent.AmountInDecimalSubunits)
					resultantTxInItems = append(resultantTxInItems, txInItem)
				}
			}
		}
	}

	return resultantTxInItems, nil
}

func (e *RadixScanner) getTxInFromFailedTransaction(
	txnId string,
	blockHeight int64,
	receipt models.TransactionReceiptable,
	intent models.TransactionIntentable,
	notarizedTxn models.NotarizedTransactionable,
	routerAddresses []common.Address,
) *stypes.TxInItem {
	if receipt == nil || receipt.GetStatus() == nil || *receipt.GetStatus() == models.SUCCEEDED_TRANSACTIONSTATUS {
		e.logger.Info().Str("txid", txnId).Msg("successful transaction should not get into getTxInFromFailedTransaction")
		return nil
	}

	sender, err := e.getVaultAddressFromNotary(intent)
	if err != nil {
		e.logger.Info().Err(err).Str("txid", txnId).Msg("failed to derive vault address from notary key")
		return nil
	}

	if ok, _ := e.pubKeyValidator.IsValidPoolAddress(sender, common.XRDChain); !ok {
		return nil
	}

	recipient, err := e.getRecipientFromIntent(intent, notarizedTxn, routerAddresses)
	if err != nil {
		e.logger.Info().Err(err).Str("txid", txnId).Msg("failed to extract recipient from manifest")
		return nil
	}

	totalFee, err := GetTotalTxnFee(receipt)
	if err != nil {
		e.logger.Info().Err(err).Str("txid", txnId).Msg("failed to calculate transaction fee, using estimated fee")
		// Use estimated fee as fallback if fee calculation fails
		totalFee = common.Gas{
			common.NewCoin(common.XRDAsset, XrdFeeEstimateInMayaSubunits),
		}
	}

	return &stypes.TxInItem{
		BlockHeight: blockHeight,
		Tx:          txnId,
		Memo:        memo.NewOutboundMemo(common.TxID(txnId)).String(),
		Sender:      sender,
		To:          recipient,
		Coins:       common.NewCoins(common.NewCoin(common.XRDAsset, cosmos.NewUint(1))),
		Gas:         totalFee,
	}
}

func (e *RadixScanner) getVaultAddressFromNotary(intent models.TransactionIntentable) (string, error) {
	if intent == nil {
		return "", errors.New("intent is nil")
	}
	header := intent.GetHeader()
	if header == nil {
		return "", errors.New("intent header is nil")
	}
	notaryKey := header.GetNotaryPublicKey()
	if notaryKey == nil {
		return "", errors.New("notary public key is nil")
	}

	switch key := notaryKey.(type) {
	case *models.EcdsaSecp256k1PublicKey:
		keyHex := key.GetKeyHex()
		if keyHex == nil || *keyHex == "" {
			return "", errors.New("notary key hex is empty")
		}
		keyBytes, err := hex.DecodeString(*keyHex)
		if err != nil {
			return "", fmt.Errorf("invalid notary key hex: %w", err)
		}
		retPubKey := ret.PublicKeySecp256k1{Value: keyBytes}
		addr, err := ret.DerivePreallocatedAccountAddressFromPublicKey(retPubKey, e.network.Id)
		if err != nil {
			return "", fmt.Errorf("failed to derive vault address: %w", err)
		}
		return addr.AddressString(), nil
	case *models.EddsaEd25519PublicKey:
		keyHex := key.GetKeyHex()
		if keyHex == nil || *keyHex == "" {
			return "", errors.New("notary ed25519 key hex is empty")
		}
		keyBytes, err := hex.DecodeString(*keyHex)
		if err != nil {
			return "", fmt.Errorf("invalid notary ed25519 key hex: %w", err)
		}
		retPubKey := ret.PublicKeyEd25519{Value: keyBytes}
		addr, err := ret.DerivePreallocatedAccountAddressFromPublicKey(retPubKey, e.network.Id)
		if err != nil {
			return "", fmt.Errorf("failed to derive vault address: %w", err)
		}
		return addr.AddressString(), nil
	default:
		return "", fmt.Errorf("unsupported notary public key type %T", notaryKey)
	}
}

func (e *RadixScanner) getRecipientFromIntent(
	intent models.TransactionIntentable,
	notarizedTxn models.NotarizedTransactionable,
	routerAddresses []common.Address,
) (string, error) {
	instructions, err := e.getIntentInstructions(intent, notarizedTxn)
	if err != nil {
		return "", err
	}

	recipient, ok := extractRecipientFromInstructions(instructions, routerAddresses)
	if !ok {
		return "", errors.New("recipient address not found in manifest")
	}
	return recipient, nil
}

func (e *RadixScanner) getIntentInstructions(
	intent models.TransactionIntentable,
	notarizedTxn models.NotarizedTransactionable,
) (string, error) {
	if intent != nil {
		if raw := intent.GetInstructions(); raw != nil && strings.TrimSpace(*raw) != "" {
			return *raw, nil
		}
	}

	if notarizedTxn == nil || notarizedTxn.GetPayloadHex() == nil || *notarizedTxn.GetPayloadHex() == "" {
		return "", errors.New("transaction payload is missing")
	}

	e.logger.Debug().Msg("instructions not available in intent, falling back to decompiling transaction payload")

	payloadBytes, err := hex.DecodeString(*notarizedTxn.GetPayloadHex())
	if err != nil {
		return "", fmt.Errorf("invalid transaction payload hex: %w", err)
	}

	decompiled, err := ret.NotarizedTransactionV1FromPayloadBytes(payloadBytes)
	if err != nil {
		return "", fmt.Errorf("failed to decompile notarized transaction: %w", err)
	}

	signedIntent := decompiled.SignedIntent()
	if signedIntent == nil || signedIntent.Intent() == nil || signedIntent.Intent().Manifest() == nil {
		return "", errors.New("decompiled manifest is missing")
	}

	instructions, err := signedIntent.Intent().Manifest().Instructions().AsStr()
	if err != nil {
		return "", fmt.Errorf("failed to render manifest instructions: %w", err)
	}
	if strings.TrimSpace(instructions) == "" {
		return "", errors.New("manifest instructions are empty")
	}
	return instructions, nil
}

func extractRecipientFromInstructions(instructions string, routerAddresses []common.Address) (string, bool) {
	normalized := strings.Join(strings.Fields(instructions), " ")
	if normalized == "" {
		return "", false
	}

	for _, routerAddress := range routerAddresses {
		router := routerAddress.String()
		if router == "" {
			continue
		}
		pattern := fmt.Sprintf(`CALL_METHOD Address\("%s"\) "(transfer|direct_deposit)" Address\("([^"]+)"\)`, regexp.QuoteMeta(router))
		re := regexp.MustCompile(pattern)
		if match := re.FindStringSubmatch(normalized); match != nil {
			return match[2], true
		}
	}

	re := regexp.MustCompile(`CALL_METHOD Address\("([^"]+)"\) "(transfer|direct_deposit)" Address\("([^"]+)"\)`)
	if match := re.FindStringSubmatch(normalized); match != nil {
		// Don't accept transactions when router list is empty - this prevents false positives
		if len(routerAddresses) == 0 {
			return "", false
		}
		if containsAddress(routerAddresses, match[1]) {
			return match[3], true
		}
	}

	return "", false
}

func containsAddress(addresses []common.Address, value string) bool {
	for _, address := range addresses {
		if strings.EqualFold(address.String(), value) {
			return true
		}
	}
	return false
}

func (e *RadixScanner) GetHeight() (int64, error) {
	return e.coreApiWrapper.GetCurrentStateVersion()
}

// GetNetworkFee returns current chain network fee according to Bifrost.
func (c *RadixScanner) GetNetworkFee() (transactionSize, transactionFeeRate uint64) {
	snap := c.networkFeeSnap.Load()
	if snap == nil {
		return 1, XrdFeeEstimateInRadixSubunits.Uint64()
	}
	return snap.txSize, snap.feeRate
}

// GetLastFeeTotalMaya exposes the last fee total (MAYA subunits) for solvency checks.
func (c *RadixScanner) GetLastFeeTotalMaya() cosmos.Uint {
	snap := c.networkFeeSnap.Load()
	if snap == nil {
		return XrdFeeEstimateInMayaSubunits
	}
	return snap.feeTotal
}

// setNetworkFee atomically replaces the cached network-fee snapshot.
func (c *RadixScanner) setNetworkFee(transactionSize, transactionFeeRate uint64, totalFeeMaya cosmos.Uint) {
	clonedFee := cosmos.NewUintFromBigInt(totalFeeMaya.BigInt())
	c.networkFeeSnap.Store(&feeSnapshot{
		txSize:   transactionSize,
		feeRate:  transactionFeeRate,
		feeTotal: clonedFee,
	})
}

// func (e *RadixScanner) getContextForApiCalls() (context.Context, context.CancelFunc) {
// 	return context.WithTimeout(context.Background(), e.cfg.HTTPRequestTimeout)
// }
