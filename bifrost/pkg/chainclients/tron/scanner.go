package tron

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
)

const (
	// feeUpdateInterval: the network fee is recomputed every 20 TRON blocks (1 min).
	feeUpdateInterval = 20
	// feeHeartbeatInterval: at these heights the fee is posted even when it did
	// not change. A quorum fee records the TRON height on MAYAChain
	// (NetworkFeeHandler V136), which anchors the reference block of outbounds
	// even when there are no inbounds. 200 blocks = 10 minutes.
	feeHeartbeatInterval = 200

	// Bandwidth of the transactions bifrost signs: raw transaction + 65-byte
	// signature + protobuf overhead + 64 bytes java-tron reserves for the
	// result, with a margin for long memos. TestBandwidthEstimates checks them
	// against the encoder.
	bandwidthTRXBytes   = 400
	bandwidthTRC20Bytes = 480
	// accountActivationSun: creating the recipient account costs 1 TRX plus
	// 0.1 TRX of bandwidth.
	accountActivationSun = 1_100_000

	// secondaryAfterRetries: a vault transfer the primary node does not settle
	// is looked up on the secondary endpoint (block_scanner.secondary_chain_api)
	// once its block has been retried this many times in a row. Retries are
	// block_height_discover_back_off apart (5s by default), so about 3 minutes:
	// long enough for a primary that briefly serves an incomplete answer (a
	// solidity node still indexing receipts, a load balancer switching
	// backends) to recover by itself, short against the outbound expiration
	// (20 minutes) during which signing is paused.
	secondaryAfterRetries = 36
)

var transferEventTopic, _ = hex.DecodeString("ddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef")

// tronScanner implements blockscanner.BlockScannerFetcher over solidified
// TRON blocks only.
type tronScanner struct {
	cfg        config.BifrostBlockScannerConfiguration
	logger     zerolog.Logger
	api        *tronAPI
	bridge     mayaclient.MayachainBridge
	pubkeyMgr  pubkeymanager.PubKeyValidator
	whitelist  *whitelist
	refAddress string
	metrics    *metrics.Metrics

	feeMu      sync.Mutex
	currentFee atomic.Uint64
	lastPosted int64

	// secondary is an independent solidity API that may settle a vault
	// transfer the primary keeps unsettled; nil when not configured.
	secondary     *tronAPI
	secondaryHost string // scheme://host only, for logs
	unsettledMu   sync.Mutex
	unsettledTxs  map[string]unsettledTx // txid -> retries of its block
}

// unsettledTx counts the consecutive retries of a block on one vault
// transfer whose result is not final.
type unsettledTx struct {
	height  int64
	retries int
}

// resultSource is the node that answers for the result of a transaction: the
// block's ret comes with the transaction, the receipt from receipt.
type resultSource struct {
	name    string
	receipt func(txid string) (apiTransactionInfo, error)
}

const primarySource = "primary"

// resultNotFinal marks the errors of a transaction whose result or receipt
// does not settle it (as opposed to, say, an unverified token).
type resultNotFinal struct{ error }

func (e resultNotFinal) Unwrap() error { return e.error }

func newTronScanner(cfg config.BifrostBlockScannerConfiguration, api *tronAPI, bridge mayaclient.MayachainBridge,
	pubkeyMgr pubkeymanager.PubKeyValidator, wl *whitelist, m *metrics.Metrics,
) (*tronScanner, error) {
	if pubkeyMgr == nil {
		return nil, errors.New("pubkey manager is nil")
	}
	s := &tronScanner{
		cfg:        cfg,
		logger:     log.Logger.With().Str("module", "blockscanner").Str("chain", common.TRONChain.String()).Logger(),
		api:        api,
		bridge:     bridge,
		pubkeyMgr:  pubkeyMgr,
		whitelist:  wl,
		refAddress: strings.TrimSpace(cfg.ReferenceAddress),
		metrics:    m,

		unsettledTxs: map[string]unsettledTx{},
	}
	s.setSecondary(strings.TrimSpace(cfg.SecondaryChainAPI))
	// Without a reference address the TRC20 energy estimate, and so the fee
	// estimate, fails; everything else (TRX and TRC20 observation, signing
	// with the agreed fee, the heartbeat once a rate exists) keeps working.
	if s.hasTokens() && !s.validRefAddress() {
		s.alert("tron_reference_address_missing", s.logger, fmt.Sprintf(
			"TRC20 tokens are whitelisted but reference_address %q is not a valid TRON address: no network fee can be estimated until it is set", s.refAddress))
	}
	return s, nil
}

// setSecondary configures the secondary solidity API. A URL that cannot be
// used, or that is the primary's, leaves it unset: the scanner then behaves
// as without one.
func (s *tronScanner) setSecondary(u string) {
	if u == "" {
		return
	}
	sec, err := newTronAPI(u, u, s.cfg.HTTPRequestTimeout)
	switch {
	case err != nil:
		s.alert("tron_secondary_invalid", s.logger, fmt.Sprintf("secondary_chain_api is not usable (%s), running without it", err))
	case s.api != nil && sec.solidity == s.api.solidity:
		s.alert("tron_secondary_invalid", s.logger, "secondary_chain_api is the primary solidity API, running without it")
	default:
		s.secondary, s.secondaryHost = sec, redactURL(u)
		s.logger.Info().Str("secondary", s.secondaryHost).Msg("secondary TRON solidity API configured")
	}
}

func (s *tronScanner) primary() resultSource {
	return resultSource{name: primarySource, receipt: s.api.GetTransactionInfoSolid}
}

func (s *tronScanner) hasTokens() bool {
	return len(s.whitelist.all())+len(s.whitelist.pending()) > 0
}

func (s *tronScanner) validRefAddress() bool {
	return common.IsValidTRONAddress(s.refAddress)
}

// GetHeight returns the latest solidified block.
func (s *tronScanner) GetHeight() (int64, error) {
	b, err := s.api.GetNowBlockSolid()
	if err != nil {
		return 0, err
	}
	return b.Header.RawData.Number, nil
}

// FetchMemPool: TRON is observed from solidified blocks only.
func (s *tronScanner) FetchMemPool(_ int64) (stypes.TxIn, error) {
	return stypes.TxIn{Chain: common.TRONChain}, nil
}

// GetNetworkFee returns the current fee (size 1, rate in sun).
func (s *tronScanner) GetNetworkFee() (uint64, uint64) {
	return 1, s.currentFee.Load()
}

// FetchTxs scans one solidified block. A block the node does not return
// exactly (missing, "{}", another height, a broken id) and any receipt that
// cannot be read are ErrUnavailableBlock: the height is retried, never skipped.
// So is a block with a vault-relevant call to a whitelisted TRC20 whose
// metadata is not verified yet (verified here, lazily, with backoff).
func (s *tronScanner) FetchTxs(height, chainHeight int64) (stypes.TxIn, error) {
	s.whitelist.verify()
	block, err := s.api.GetBlockSolid(height)
	if err != nil {
		return stypes.TxIn{}, fmt.Errorf("%w: TRON block %d: %w", btypes.ErrUnavailableBlock, height, err)
	}
	items, err := s.processTxs(block)
	if err != nil {
		return stypes.TxIn{}, err
	}
	s.forgetUnsettled(height)
	if chainHeight-height <= s.cfg.ObservationFlexibilityBlocks {
		s.updateFees(height)
	}
	return stypes.TxIn{
		Chain:    common.TRONChain,
		TxArray:  items,
		Filtered: false,
		MemPool:  false,
	}, nil
}

// vaultMatch reports whether addr is exactly (case-sensitive) the address of a
// known vault. The pubkey manager compares case-insensitively; base58 is not
// case-insensitive.
func (s *tronScanner) vaultMatch(addr string) bool {
	if addr == "" {
		return false
	}
	ok, cpi := s.pubkeyMgr.IsValidPoolAddress(addr, common.TRONChain)
	return ok && cpi.PoolAddress.String() == addr
}

func (s *tronScanner) alert(name string, logger zerolog.Logger, msg string) {
	logger.Error().Str("alert", name).Msg(msg)
	if s.metrics != nil {
		s.metrics.GetCounterVec(metrics.CommonBlockScannerError).WithLabelValues(name, common.TRONChain.String()).Inc()
	}
}

func hexToTRONAddress(h string) (string, []byte, error) {
	raw, err := hex.DecodeString(h)
	if err != nil {
		return "", nil, err
	}
	addr, err := common.EncodeTRONAddress(raw)
	return addr, raw, err
}

// processTxs turns the transactions of a solidified block into observations.
func (s *tronScanner) processTxs(block apiBlock) ([]*stypes.TxInItem, error) {
	height := block.Header.RawData.Number
	var items []*stypes.TxInItem
	for i := range block.Transactions {
		item, err := s.processTx(&block.Transactions[i], height)
		if err != nil {
			return nil, err
		}
		if item != nil {
			items = append(items, item)
		}
	}
	return items, nil
}

// processTx classifies a transaction with the primary node's answers. A vault
// transfer the primary does not settle is retried; after
// secondaryAfterRetries retries the secondary endpoint, when configured, is
// asked for the same transaction (settleFromSecondary).
func (s *tronScanner) processTx(tx *apiTransaction, height int64) (*stypes.TxInItem, error) {
	item, err := s.classifyTx(tx, height, s.primary())
	if err == nil {
		return item, nil
	}
	if !errors.As(err, &resultNotFinal{}) || !s.fromVault(tx) {
		return nil, err
	}
	return s.settleFromSecondary(tx, height, err)
}

func (s *tronScanner) fromVault(tx *apiTransaction) bool {
	if len(tx.RawData.Contract) == 0 {
		return false
	}
	sender, _, err := hexToTRONAddress(tx.RawData.Contract[0].Parameter.Value.OwnerAddress)
	return err == nil && s.vaultMatch(sender)
}

// settleFromSecondary asks the secondary endpoint for a vault transfer the
// primary has left unsettled for secondaryAfterRetries retries of its block.
// Its answer is classified by the same rules (classifyTx), with its own
// result and receipt, and used only when it settles the transfer as paid or
// failed and its receipt is this transaction at this height. Anything else
// returns the primary's error: the block keeps being retried.
func (s *tronScanner) settleFromSecondary(tx *apiTransaction, height int64, primaryErr error) (*stypes.TxInItem, error) {
	retries := s.countUnsettled(tx.TxID, height)
	if s.secondary == nil || retries < secondaryAfterRetries {
		return nil, primaryErr
	}
	logger := s.logger.With().Str("txid", tx.TxID).Int64("height", height).
		Str("secondary", s.secondaryHost).Int("retries", retries).Logger()
	second, err := s.secondary.GetTransactionSolid(tx.TxID)
	if err == nil && second == nil {
		err = errors.New("not in a solidified block")
	}
	if err != nil {
		logger.Warn().Str("primary", primaryErr.Error()).Str("secondary_error", err.Error()).
			Msg("secondary TRON API has no answer for the unsettled vault transfer, block stays retried")
		return nil, primaryErr
	}
	info, infoErr := s.secondary.GetTransactionInfoSolid(tx.TxID)
	alt := *tx
	alt.Ret = second.Ret
	item, err := s.classifyTx(&alt, height, resultSource{
		name:    "secondary",
		receipt: func(string) (apiTransactionInfo, error) { return info, infoErr },
	})
	answer := secondaryAnswer(second, info, infoErr)
	if err != nil || item == nil {
		logger.Warn().Str("primary", primaryErr.Error()).Str("secondary_answer", answer).
			Msg("secondary TRON API does not settle the vault transfer either, block stays retried")
		return nil, primaryErr
	}
	s.alert("tron_result_settled_by_secondary", logger, fmt.Sprintf(
		"vault transfer settled by the secondary API: primary %s; secondary %s; observed with memo %q", primaryErr, answer, item.Memo))
	return item, nil
}

func secondaryAnswer(second *apiTransaction, info apiTransactionInfo, infoErr error) string {
	if infoErr != nil {
		return fmt.Sprintf("result %q, no receipt (%s)", firstRet(second), infoErr)
	}
	return fmt.Sprintf("result %q, receipt %s %q/%q at height %d", firstRet(second), info.ID, info.Result, info.Receipt.Result, info.BlockNumber)
}

// secondaryAttempt classifies a previous outbound attempt (landed, as the
// primary serves it) from the secondary API's result and receipt, by the
// rules of attemptOutcome. As in the scanner, the secondary's receipt must be
// this transaction at a height whose solidified block on the primary holds
// it. Any other answer is an error.
func (s *tronScanner) secondaryAttempt(landed *apiTransaction) (failed bool, answer string, err error) {
	if s.secondary == nil {
		return false, "", errors.New("no secondary TRON API configured")
	}
	second, err := s.secondary.GetTransactionSolid(landed.TxID)
	if err == nil && second == nil {
		err = errors.New("not in a solidified block")
	}
	if err != nil {
		return false, "", err
	}
	info, err := s.secondary.GetTransactionInfoSolid(landed.TxID)
	answer = secondaryAnswer(second, info, err)
	if err != nil {
		return false, answer, fmt.Errorf("%s: %w", answer, err)
	}
	fixed := resultSource{name: "secondary", receipt: func(string) (apiTransactionInfo, error) { return info, nil }}
	if _, err = s.blockReceipt(fixed, landed.TxID, info.BlockNumber); err != nil {
		return false, answer, err
	}
	if err = s.inPrimaryBlock(landed.TxID, info.BlockNumber); err != nil {
		return false, answer, fmt.Errorf("%s: %w", answer, err)
	}
	alt := *landed
	alt.Ret = second.Ret
	failed, err = attemptOutcome(&alt, fixed)
	return failed, answer, err
}

// locateOnSecondary looks up, on the secondary API, an attempt the primary's
// index does not return. nil without error: the secondary has no record of it
// either. Otherwise the secondary's receipt must be this transaction, and the
// attempt is returned as the primary's solidified block at the receipt's
// height holds it (its raw data and result, never the secondary's); anything
// else is an error.
func (s *tronScanner) locateOnSecondary(txid string) (*apiTransaction, string, error) {
	if s.secondary == nil {
		return nil, "", errors.New("no secondary TRON API configured")
	}
	second, err := s.secondary.GetTransactionSolid(txid)
	if err != nil || second == nil {
		return nil, "", err
	}
	info, err := s.secondary.GetTransactionInfoSolid(txid)
	answer := secondaryAnswer(second, info, err)
	if err != nil {
		return nil, answer, fmt.Errorf("%s: %w", answer, err)
	}
	if !strings.EqualFold(info.ID, txid) {
		return nil, answer, fmt.Errorf("asked receipt of %s, secondary returned %s", txid, info.ID)
	}
	tx, err := s.primaryBlockTx(txid, info.BlockNumber)
	if err != nil {
		return nil, answer, fmt.Errorf("%s: %w", answer, err)
	}
	return tx, answer, nil
}

// inPrimaryBlock checks that the primary's solidified block at height holds txid.
func (s *tronScanner) inPrimaryBlock(txid string, height int64) error {
	_, err := s.primaryBlockTx(txid, height)
	return err
}

// primaryBlockTx returns txid as the primary's solidified block at height holds it.
func (s *tronScanner) primaryBlockTx(txid string, height int64) (*apiTransaction, error) {
	if height <= 0 {
		return nil, fmt.Errorf("no block height for %s", txid)
	}
	block, err := s.api.GetBlockSolid(height)
	if err != nil {
		return nil, err
	}
	for i := range block.Transactions {
		if strings.EqualFold(block.Transactions[i].TxID, txid) {
			return &block.Transactions[i], nil
		}
	}
	return nil, fmt.Errorf("primary block %d does not hold %s", height, txid)
}

// attemptOutcome reports whether a solidified vault attempt definitively
// failed, by the rules the scanner observes vault transfers with: its result
// names a failure and, for a TRC20 call, so does its receipt from src
// (trc20Result). It is false for an attempt that paid. Any other answer (a
// missing, empty, unknown or disagreeing result or receipt) is an error.
func attemptOutcome(tx *apiTransaction, src resultSource) (bool, error) {
	if len(tx.Ret) == 0 || tx.Ret[0].ContractRet == "" {
		return false, fmt.Errorf("solidified TRON tx %s without a result", tx.TxID)
	}
	ret := tx.Ret[0].ContractRet
	if ret != "SUCCESS" && !tronFailures[ret] {
		return false, fmt.Errorf("solidified TRON tx %s with unknown result %s", tx.TxID, ret)
	}
	if len(tx.RawData.Contract) != 1 || tx.RawData.Contract[0].Type != "TriggerSmartContract" {
		return ret != "SUCCESS", nil
	}
	info, err := src.receipt(tx.TxID)
	if err != nil {
		return false, err
	}
	if !strings.EqualFold(info.ID, tx.TxID) {
		return false, fmt.Errorf("asked receipt of %s, node returned %s", tx.TxID, info.ID)
	}
	if paid, failed := trc20Result(ret, info); paid || failed {
		return failed, nil
	}
	return false, fmt.Errorf("solidified TRON tx %s: result %s does not match receipt %q/%q",
		tx.TxID, ret, info.Result, info.Receipt.Result)
}

func firstRet(tx *apiTransaction) string {
	if len(tx.Ret) == 0 {
		return ""
	}
	return tx.Ret[0].ContractRet
}

// countUnsettled records one more retry of the block of txid and returns the
// count; a transaction seen at another height starts again from one. Counts
// are dropped when the whole block is scanned (forgetUnsettled).
func (s *tronScanner) countUnsettled(txid string, height int64) int {
	s.unsettledMu.Lock()
	defer s.unsettledMu.Unlock()
	e := s.unsettledTxs[txid]
	if e.height != height {
		e = unsettledTx{height: height}
	}
	e.retries++
	s.unsettledTxs[txid] = e
	return e.retries
}

// forgetUnsettled drops the counts of blocks up to height once it is scanned.
// Only then: a transfer settled while a later one in its block still stops
// the scan keeps its count, so the next retry asks the secondary at once
// instead of waiting secondaryAfterRetries retries again.
func (s *tronScanner) forgetUnsettled(height int64) {
	s.unsettledMu.Lock()
	defer s.unsettledMu.Unlock()
	for id, e := range s.unsettledTxs {
		if e.height <= height {
			delete(s.unsettledTxs, id)
		}
	}
}

// classifyTx turns one transaction into an observation, with the result of
// tx.Ret and the receipts of src.
func (s *tronScanner) classifyTx(tx *apiTransaction, height int64, src resultSource) (*stypes.TxInItem, error) {
	logger := s.logger.With().Str("txid", tx.TxID).Int64("height", height).Str("source", src.name).Logger()
	if len(tx.RawData.Contract) == 0 {
		return nil, nil
	}
	if _, err := hex.DecodeString(tx.TxID); err != nil || len(tx.TxID) != 64 {
		logger.Warn().Msg("transaction with an invalid id")
		return nil, nil
	}
	first := tx.RawData.Contract[0]
	sender, _, err := hexToTRONAddress(first.Parameter.Value.OwnerAddress)
	if err != nil {
		return nil, nil
	}
	fromVault := s.vaultMatch(sender)

	var ret string
	if len(tx.Ret) > 0 {
		ret = tx.Ret[0].ContractRet
	}
	transfer := len(tx.RawData.Contract) == 1 &&
		(first.Type == "TransferContract" || first.Type == "TriggerSmartContract")
	// a TRC20 call is classified below, with its receipt
	if !transfer || (first.Type == "TransferContract" && ret != "SUCCESS") {
		if !fromVault {
			return nil, nil
		}
		if !transfer {
			s.alert("tron_vault_unexpected_contract", logger, fmt.Sprintf("vault %s signed a %d-contract %s transaction", sender, len(tx.RawData.Contract), first.Type))
		} else if !tronFailures[ret] {
			// a vault transfer that may have paid is neither a payment nor a failure yet
			return nil, s.unsettled(logger, src, tx.TxID, ret, apiTransactionInfo{})
		}
		// Every vault spend must reach vault accounting, failures included.
		return s.vaultSpendObservation(src, tx, height, sender, first)
	}

	var coins common.Coins
	var dest string
	memoBytes, err := hex.DecodeString(tx.RawData.Data)
	if err != nil {
		memoBytes = nil
	}
	switch first.Type {
	case "TransferContract":
		v := first.Parameter.Value
		dest, _, err = hexToTRONAddress(v.ToAddress)
		if err != nil || v.Amount <= 0 {
			return nil, nil
		}
		amount := cosmos.NewUint(uint64(v.Amount)).MulUint64(sunToMaya)
		toVault := s.vaultMatch(dest)
		if !fromVault && !toVault {
			return nil, nil
		}
		// dust filter on inbounds only: an outbound is always observed
		if !fromVault && amount.LT(common.TRONChain.DustThreshold()) {
			logger.Debug().Msg("dropping TRX inbound below dust threshold")
			return nil, nil
		}
		coin := common.NewCoin(common.TRXAsset, amount)
		coin.Decimals = 6
		coins = common.Coins{coin}
	case "TriggerSmartContract":
		v := first.Parameter.Value
		var contract string
		var contractRaw []byte
		contract, contractRaw, err = hexToTRONAddress(v.ContractAddress)
		if err != nil {
			return nil, nil
		}
		token, ok := s.whitelist.byRaw(contractRaw)
		data, _ := hex.DecodeString(v.Data)
		if !ok && s.whitelist.pendingRaw(contractRaw) && (fromVault || s.transferToVault(data)) {
			// the token's decimals are not verified yet: neither credit nor
			// skip, retry the block until they are
			return nil, fmt.Errorf("%w: tx %s calls TRC20 %s, whose metadata is not verified yet",
				btypes.ErrUnavailableBlock, tx.TxID, contract)
		}
		isTransferCall := len(data) >= 4 && bytes.Equal(data[:4], trc20TransferSelector)
		if !ok || !isTransferCall || v.CallValue != 0 || v.CallTokenValue != 0 || v.TokenID != 0 {
			if fromVault {
				s.alert("tron_vault_unexpected_call", logger, fmt.Sprintf("vault %s called %s (whitelisted %t, transfer %t)", sender, contract, ok, isTransferCall))
				return s.vaultSpendObservation(src, tx, height, sender, first)
			}
			return nil, nil
		}
		var to []byte
		var value *big.Int
		to, value, err = decodeTRC20Transfer(data)
		if err != nil {
			if fromVault {
				return s.vaultSpendObservation(src, tx, height, sender, first)
			}
			return nil, nil
		}
		dest, err = common.EncodeTRONAddress(to)
		if err != nil {
			if fromVault {
				return s.vaultSpendObservation(src, tx, height, sender, first)
			}
			return nil, nil
		}
		toVault := s.vaultMatch(dest)
		if !fromVault && !toVault {
			return nil, nil
		}
		if !fromVault && ret != "SUCCESS" {
			if ret == "" {
				return nil, s.unsettled(logger, src, tx.TxID, ret, apiTransactionInfo{})
			}
			return nil, nil // a failed inbound credits nothing
		}
		var info apiTransactionInfo
		info, err = s.blockReceipt(src, tx.TxID, height)
		if err != nil {
			return nil, err
		}
		paid, failed := trc20Result(ret, info)
		switch {
		case paid:
		case fromVault && failed:
			return s.observation(tx, height, sender, contract, failedOutboundMemo(tx.TxID), oneUnitTRX(), info), nil
		case fromVault || info.Receipt.Result == "":
			// Reported as a failure, an outbound that paid would be paid
			// again by another vault; reported as a payment, a failure would
			// be booked as paid. Retry until the node serves the final result.
			return nil, s.unsettled(logger, src, tx.TxID, ret, info)
		default:
			// an inbound with a complete result that is not a success credits
			// nothing; a permanent result (UNKNOWN) must not stall the chain
			return nil, nil
		}
		// Credit what the token's Transfer event says moved to the recipient,
		// never more than the call asked for: a token that returns false
		// without reverting, or takes a fee, must not be credited in full.
		moved := transferredAmount(info.Log, token.Raw, mustRaw(sender), to)
		if fromVault {
			// the vault is debited what it asked to send
			moved = value
		} else if moved.Cmp(value) > 0 {
			moved = value
		}
		if moved.Sign() <= 0 {
			s.alert("tron_trc20_no_transfer_event", logger, "TRC20 transfer to a vault without a matching Transfer event")
			return nil, nil
		}
		var amount cosmos.Uint
		amount, err = mayaAmountFromToken(moved, token.Decimals)
		if err != nil || amount.IsZero() {
			return nil, nil
		}
		coin := common.NewCoin(token.Asset, amount)
		coin.Decimals = int64(token.Decimals)
		return s.observation(tx, height, sender, dest, s.inboundMemo(memoBytes, fromVault), common.Coins{coin}, info), nil
	}

	info, err := s.blockReceipt(src, tx.TxID, height)
	if err != nil {
		return nil, err
	}
	return s.observation(tx, height, sender, dest, s.inboundMemo(memoBytes, fromVault), coins, info), nil
}

// transferToVault reports whether calldata is a TRC20 transfer to a vault.
func (s *tronScanner) transferToVault(data []byte) bool {
	to, _, err := decodeTRC20Transfer(data)
	if err != nil {
		return false
	}
	dest, err := common.EncodeTRONAddress(to)
	return err == nil && s.vaultMatch(dest)
}

// inboundMemo returns the memo carried in raw_data.data. An unusable memo
// (not UTF-8 or longer than MAYAChain accepts) becomes empty, so the inbound is
// still observed and refunded instead of being dropped.
func (s *tronScanner) inboundMemo(memo []byte, fromVault bool) string {
	m := strings.TrimSpace(string(memo))
	if !fromVault && (!utf8.ValidString(m) || len(m) > constants.MaxMayaMemoSize) {
		return ""
	}
	return m
}

func mustRaw(addr string) []byte {
	raw, _ := common.DecodeTRONAddress(addr)
	return raw
}

// logContractAddress decodes the address of a receipt log to its 20-byte
// account id. java-tron reports it without the 0x41 prefix (20 bytes); the
// prefixed form (21 bytes, first byte 0x41) is accepted too. The prefix is
// removed from the decoded bytes, never from the hex text: an account id whose
// first byte is 0x41 must keep it.
func logContractAddress(h string) ([]byte, bool) {
	b, err := hex.DecodeString(h)
	if err != nil {
		return nil, false
	}
	switch {
	case len(b) == tronAddressLen-1:
		return b, true
	case len(b) == tronAddressLen && b[0] == 0x41:
		return b[1:], true
	}
	return nil, false
}

// transferredAmount sums Transfer(from, to, value) events emitted by the token.
func transferredAmount(logs []apiLog, token, from, to []byte) *big.Int {
	sum := new(big.Int)
	if len(token) != 21 || len(from) != 21 || len(to) != 21 {
		return sum
	}
	for _, l := range logs {
		addr, ok := logContractAddress(l.Address)
		if !ok || !bytes.Equal(addr, token[1:]) || len(l.Topics) != 3 {
			continue
		}
		topic0, err0 := hex.DecodeString(l.Topics[0])
		topic1, err1 := hex.DecodeString(l.Topics[1])
		topic2, err2 := hex.DecodeString(l.Topics[2])
		data, err3 := hex.DecodeString(l.Data)
		if err0 != nil || err1 != nil || err2 != nil || err3 != nil || len(topic1) != 32 || len(topic2) != 32 || len(data) != 32 {
			continue
		}
		if !bytes.Equal(topic0, transferEventTopic) || !bytes.Equal(topic1[12:], from[1:]) || !bytes.Equal(topic2[12:], to[1:]) {
			continue
		}
		sum.Add(sum, new(big.Int).SetBytes(data))
	}
	return sum
}

// tronFailures are the java-tron contract results of a transaction that ran
// and failed, so moved nothing but its fee. DEFAULT (no result) and UNKNOWN
// (java-tron's catch-all for an unclassified VM error) are not definitive.
var tronFailures = map[string]bool{
	"REVERT": true, "BAD_JUMP_DESTINATION": true, "OUT_OF_MEMORY": true, "PRECOMPILED_CONTRACT": true,
	"STACK_TOO_SMALL": true, "STACK_TOO_LARGE": true, "ILLEGAL_OPERATION": true, "STACK_OVERFLOW": true,
	"OUT_OF_ENERGY": true, "OUT_OF_TIME": true, "JVM_STACK_OVER_FLOW": true, "TRANSFER_FAILED": true,
	"INVALID_CODE": true,
}

// trc20Result classifies a TRC20 call by its result and its receipt, for the
// scanner and the signer alike: paid when both succeeded, failed when both
// name a java-tron failure. Any other answer (an empty or missing receipt, an
// unknown or disagreeing result) is neither: the call may have paid.
func trc20Result(ret string, info apiTransactionInfo) (paid, failed bool) {
	paid = ret == "SUCCESS" && info.Result == "" && info.Receipt.Result == "SUCCESS"
	failed = tronFailures[ret] && tronFailures[info.Receipt.Result]
	return paid, failed
}

// unsettled retries the block of a transaction whose outcome is not final.
// Only the primary's answer alerts; settleFromSecondary logs the secondary's.
func (s *tronScanner) unsettled(logger zerolog.Logger, src resultSource, txid, ret string, info apiTransactionInfo) error {
	msg := fmt.Sprintf("result %q, receipt %q/%q is neither a success nor a failure", ret, info.Result, info.Receipt.Result)
	if src.name == primarySource {
		s.alert("tron_result_not_final", logger, msg)
	} else {
		logger.Warn().Msg(msg)
	}
	return resultNotFinal{fmt.Errorf("%w: TRON tx %s has no final result (result %q, receipt %q/%q)",
		btypes.ErrUnavailableBlock, txid, ret, info.Result, info.Receipt.Result)}
}

func failedOutboundMemo(txid string) string {
	return mem.NewOutboundMemo(common.TxID(strings.ToUpper(txid))).String()
}

func oneUnitTRX() common.Coins {
	c := common.NewCoin(common.TRXAsset, cosmos.OneUint())
	c.Decimals = 6
	return common.Coins{c}
}

// vaultSpendObservation reports a vault transaction that is not a successful
// whitelisted transfer (a failed outbound, or anything else the vault key
// signed) as OUT:<own txid> with 1 unit, like the EVM clients, so the fee it
// burned is debited from the vault.
func (s *tronScanner) vaultSpendObservation(src resultSource, tx *apiTransaction, height int64, sender string, c apiContract) (*stypes.TxInItem, error) {
	dest := sender
	if c.Parameter.Value.ToAddress != "" {
		if a, _, err := hexToTRONAddress(c.Parameter.Value.ToAddress); err == nil {
			dest = a
		}
	} else if c.Parameter.Value.ContractAddress != "" {
		if a, _, err := hexToTRONAddress(c.Parameter.Value.ContractAddress); err == nil {
			dest = a
		}
	}
	info, err := s.blockReceipt(src, tx.TxID, height)
	if err != nil {
		return nil, err
	}
	return s.observation(tx, height, sender, dest, failedOutboundMemo(tx.TxID), oneUnitTRX(), info), nil
}

func (s *tronScanner) observation(tx *apiTransaction, height int64, sender, dest, memo string, coins common.Coins, info apiTransactionInfo) *stypes.TxInItem {
	gasAmount := cosmos.NewUint(uint64(info.Fee)).MulUint64(sunToMaya)
	if gasAmount.IsZero() {
		gasAmount = cosmos.OneUint() // an observation must carry gas
	}
	gas := common.NewCoin(common.TRXAsset, gasAmount)
	gas.Decimals = 6
	return &stypes.TxInItem{
		BlockHeight: height,
		Tx:          strings.ToLower(tx.TxID),
		Memo:        memo,
		Sender:      sender,
		To:          dest,
		Coins:       coins,
		Gas:         common.Gas{gas},
	}
}

// blockReceipt returns the receipt (from src) of a transaction of the block
// being scanned; anything but this transaction in this block retries the
// block.
func (s *tronScanner) blockReceipt(src resultSource, txid string, height int64) (apiTransactionInfo, error) {
	info, err := src.receipt(txid)
	if err != nil {
		return apiTransactionInfo{}, resultNotFinal{fmt.Errorf("%w: receipt of %s: %w", btypes.ErrUnavailableBlock, txid, err)}
	}
	if !strings.EqualFold(info.ID, txid) || info.BlockNumber != height || info.Fee < 0 {
		return apiTransactionInfo{}, resultNotFinal{fmt.Errorf("%w: receipt of %s is %s at height %d, want height %d",
			btypes.ErrUnavailableBlock, txid, info.ID, info.BlockNumber, height)}
	}
	return info, nil
}

// estimateFee returns the network fee in sun: energy (TRC20 only, twice the
// estimate: a first transfer to an address costs about double) + bandwidth +
// memo fee + account activation. Any failure returns an error; a fee is never
// posted from partial data: a whitelisted token whose metadata is not
// verified yet, or a missing reference address, is an error too (a TRX-only
// fee would underpay TRC20 outbounds).
func (s *tronScanner) estimateFee() (uint64, error) {
	if pending := s.whitelist.pending(); len(pending) > 0 {
		return 0, fmt.Errorf("TRC20 %s not verified yet", pending[0].Address)
	}
	tokens := s.whitelist.all()
	if len(tokens) > 0 && !s.validRefAddress() {
		return 0, fmt.Errorf("TRC20 tokens are whitelisted but reference_address %q is not a valid TRON address", s.refAddress)
	}
	params, err := s.api.GetChainParameters()
	if err != nil {
		return 0, err
	}
	bandwidth := int64(bandwidthTRXBytes)
	var energy int64
	if len(tokens) > 0 {
		bandwidth = bandwidthTRC20Bytes
		refRaw := mustRaw(s.refAddress)
		param := hex.EncodeToString(mustTransferParams(refRaw, big.NewInt(1)))
		for _, t := range tokens {
			res, err := s.api.TriggerConstantSolid(s.refAddress, t.Address, "transfer(address,uint256)", param)
			if err != nil {
				return 0, err
			}
			if res.reverted() || res.EnergyUsed <= 0 {
				return 0, fmt.Errorf("energy estimate for %s failed (reference address %s must hold the token)", t.Address, s.refAddress)
			}
			energy = max(energy, 2*res.EnergyUsed)
		}
	}
	fee := energy*params.EnergyFee + bandwidth*params.BandwidthFee + params.MemoFee + accountActivationSun
	if fee <= 0 {
		return 0, errors.New("non-positive TRON fee estimate")
	}
	rate := uint64(fee)
	if res := uint64(s.cfg.GasPriceResolution); res > 1 {
		rate = (rate + res - 1) / res * res
	}
	return rate, nil
}

func mustTransferParams(to []byte, value *big.Int) []byte {
	data, err := trc20TransferData(to, value)
	if err != nil {
		return nil
	}
	return data[4:]
}

// updateFees recomputes the fee every feeUpdateInterval blocks and posts it
// when it changed, and at every feeHeartbeatInterval block regardless. When
// the estimate fails at a heartbeat height, the last good rate is posted
// again: the fee does not change, but the heartbeat keeps the agreed TRON
// height (the reference block of outbounds) moving. A rate that was never
// estimated is never posted.
func (s *tronScanner) updateFees(height int64) {
	if height%feeUpdateInterval != 0 {
		return
	}
	heartbeat := height%feeHeartbeatInterval == 0
	rate, err := s.estimateFee()
	if err != nil {
		last := s.currentFee.Load()
		if !heartbeat || last == 0 {
			s.logger.Err(err).Int64("height", height).Msg("fail to estimate TRON network fee, not posting")
			return
		}
		s.logger.Err(err).Int64("height", height).Uint64("rate", last).Msg("fail to estimate TRON network fee, posting the last rate as heartbeat")
		rate = last
	}
	s.feeMu.Lock()
	changed := rate != s.currentFee.Load()
	if (!changed && !heartbeat) || height <= s.lastPosted {
		s.feeMu.Unlock()
		return
	}
	s.currentFee.Store(rate)
	s.lastPosted = height
	s.feeMu.Unlock()

	txid, err := s.bridge.PostNetworkFee(height, common.TRONChain, 1, rate)
	if err != nil {
		s.logger.Err(err).Int64("height", height).Msg("fail to post TRON network fee")
		return
	}
	s.logger.Info().Stringer("txid", txid).Int64("height", height).Uint64("rate", rate).Bool("heartbeat", heartbeat && !changed).Msg("posted TRON network fee")
}
