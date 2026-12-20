package tron

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
	"time"

	ecrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/hashicorp/go-multierror"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	sharedtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/types"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

const (
	// expiryMargin: a transaction is unminable once the solidified head is this
	// far past its expiration (TRON rejects a transaction whose expiration is
	// not after the head block time; solidified blocks are final).
	expiryMargin = time.Minute
	// presignMargin: a transaction is only signed while it has at least this
	// long left before expiration on the solidified chain.
	presignMargin = 2 * time.Minute

	checkpointVersion = 1
	maxCheckpointSize = 4096
)

// signCheckpoint pins the exact unsigned transaction of an outbound. After a
// terminal TSS failure the signer retries from it instead of rebuilding, so no
// second, different transaction can ever be signed for the same attempt. It is
// bound to the TxOutItem and is re-verified against it on every restore.
type signCheckpoint struct {
	Version     int    `json:"version"`
	TxOutDigest string `json:"tx_out_digest"`
	Raw         string `json:"raw"`
}

func txOutDigest(item stypes.TxOutItem) (string, error) {
	b, err := json.Marshal(item) // Checkpoint is not serialized
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func encodeCheckpoint(raw []byte, item stypes.TxOutItem) ([]byte, error) {
	digest, err := txOutDigest(item)
	if err != nil {
		return nil, err
	}
	return json.Marshal(signCheckpoint{Version: checkpointVersion, TxOutDigest: digest, Raw: hex.EncodeToString(raw)})
}

func decodeCheckpoint(b []byte, item stypes.TxOutItem) ([]byte, error) {
	if len(b) == 0 || len(b) > maxCheckpointSize {
		return nil, fmt.Errorf("invalid TRON checkpoint size %d", len(b))
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var cp signCheckpoint
	if err := dec.Decode(&cp); err != nil {
		return nil, fmt.Errorf("fail to decode TRON checkpoint: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("TRON checkpoint has trailing data")
	}
	if cp.Version != checkpointVersion {
		return nil, fmt.Errorf("unsupported TRON checkpoint version %d", cp.Version)
	}
	digest, err := txOutDigest(item)
	if err != nil {
		return nil, err
	}
	if cp.TxOutDigest != digest {
		return nil, errors.New("TRON checkpoint does not belong to this outbound")
	}
	raw, err := hex.DecodeString(cp.Raw)
	if err != nil {
		return nil, fmt.Errorf("invalid TRON checkpoint raw: %w", err)
	}
	return raw, nil
}

// SignTx builds, verifies and signs the TRON transaction of an outbound.
//
// Every honest signer builds the same bytes: the payment comes from the
// TxOutItem, the reference block from the MAYAChain-agreed TRON height at the
// outbound height, the timestamp from the MAYAChain block time at that height
// and the expiration from tronTxValidity. A nil result without error means
// "do not sign now" (not activated, an attempt is recorded, not selected, a
// pre-sign check failed, the outbound was recorded paid meanwhile); MAYAChain
// reschedules the outbound. A signed attempt is recorded in the signer cache
// before its bytes are returned (recordSigned).
func (c *Client) SignTx(item stypes.TxOutItem, mayaHeight int64) ([]byte, []byte, *stypes.TxInItem, error) {
	// One signing per vault at a time (the signer pipeline already runs one
	// item per vault and chain); different vaults sign concurrently.
	lock := c.vaultLock(item.VaultPubKey)
	lock.Lock()
	defer lock.Unlock()

	activated, err := mayaclient.IsChainActivated(c.bridge, common.TRONChain)
	if err != nil {
		return nil, nil, nil, err
	}
	if !activated {
		c.logger.Warn().Msg("TRON is not activated on MAYAChain, not signing")
		return nil, nil, nil, nil
	}
	if err = c.checkSigningPeriod(); err != nil {
		return nil, nil, nil, err
	}
	owner, ownerAddr, err := c.vaultAddress(item.VaultPubKey)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("fail to get vault TRON address: %w", err)
	}
	if len(item.Coins) == 1 && !item.Coins[0].Asset.Equals(common.TRXAsset) {
		c.whitelist.verify() // a token outbound may need its metadata first
	}
	p, err := paymentFromTxOut(item, owner, c.whitelist, c.feeLimitCap)
	if errors.Is(err, errTokenUnverified) {
		c.signerError("tron_trc20_unverified")
		return nil, nil, nil, fmt.Errorf("not signing TRON outbound: %w", err)
	}
	if err != nil {
		c.signerError("tron_invalid_outbound")
		return nil, nil, nil, fmt.Errorf("refusing TRON outbound: %w", err)
	}
	if p.IsTRX && !p.Coin.Amount.Equal(item.Coins[0].Amount) {
		c.logger.Warn().Stringer("amount", item.Coins[0].Amount).Int64("sun", p.Sun).
			Stringer("dropped", item.Coins[0].Amount.Sub(p.Coin.Amount)).
			Msg("TRX outbound is not a whole number of sun, paying the amount rounded down")
	}
	head, err := c.api.GetNowBlockSolid()
	if err != nil {
		return nil, nil, nil, err
	}
	headMs := head.Header.RawData.Timestamp

	skip, err := c.reconcileSignedCache(item, headMs)
	if err != nil {
		return nil, nil, nil, err
	}
	if skip {
		c.logger.Info().Str("memo", item.Memo).Msg("TRON outbound has a recorded attempt that is not proven failed, not signing it again")
		return nil, nil, nil, nil
	}

	var raw, checkpoint []byte
	var tx rawTx
	if len(item.Checkpoint) > 0 {
		raw, err = decodeCheckpoint(item.Checkpoint, item)
		if err != nil {
			return nil, nil, nil, err
		}
		if tx, err = decodeRaw(raw); err != nil {
			return nil, nil, nil, fmt.Errorf("checkpointed TRON tx: %w", err)
		}
		if err = verifyRaw(tx, p); err != nil {
			c.signerError("tron_checkpoint_mismatch")
			return nil, nil, nil, fmt.Errorf("checkpointed TRON tx does not match the outbound: %w", err)
		}
		checkpoint = item.Checkpoint
		if headMs > tx.Expiration+expiryMargin.Milliseconds() {
			return nil, nil, nil, fmt.Errorf("%w: checkpointed TRON tx %x expired", sharedtypes.ErrTxExpired, txID(raw))
		}
		if headMs >= tx.Expiration-presignMargin.Milliseconds() {
			return nil, checkpoint, nil, errors.New("checkpointed TRON tx is about to expire, waiting for its expiry")
		}
	} else {
		tx, raw, err = c.build(item, p)
		if err != nil {
			return nil, nil, nil, err
		}
		if headMs >= tx.Expiration-presignMargin.Milliseconds() {
			c.logger.Warn().Int64("expiration", tx.Expiration).Int64("solid_head_ms", headMs).Msg("TRON outbound window has passed, waiting for MAYAChain to reschedule")
			return nil, nil, nil, nil
		}
		// decode the bytes about to be signed and check them again
		decoded, decodeErr := decodeRaw(raw)
		if decodeErr != nil {
			return nil, nil, nil, decodeErr
		}
		if err = verifyRaw(decoded, p); err != nil {
			return nil, nil, nil, err
		}
		if checkpoint, err = encodeCheckpoint(raw, item); err != nil {
			return nil, nil, nil, err
		}
	}

	ok, err := c.preSignChecks(p, tx)
	if err != nil {
		return nil, checkpoint, nil, err
	}
	if !ok {
		return nil, nil, nil, nil
	}

	id := txID(raw)
	sig, err := c.sign(id, item, ownerAddr, mayaHeight)
	if err != nil {
		// A keysign that fails in its terminal round may have left a full
		// signature with other parties, which can broadcast this attempt. Record
		// it, so this node never signs another attempt for the outbound while
		// this one can land. The checkpoint retry signs this same attempt
		// (reconcileSignedCache lets it through).
		var ksErr tss.KeysignError
		if errors.As(err, &ksErr) && ksErr.IsTerminalRound() {
			if _, recErr := c.recordSigned(item, hex.EncodeToString(id), tx.Expiration); recErr != nil && !errors.Is(recErr, errAttemptConflict) {
				err = errors.Join(err, recErr)
			}
		}
		return nil, checkpoint, nil, err
	}
	if sig == nil {
		return nil, nil, nil, nil // not selected for this keysign
	}
	signed, err := encodeSignedTx(raw, sig)
	if err != nil {
		return nil, checkpoint, nil, err
	}
	// Record the attempt now: once signed it can land (any node of the keysign
	// may broadcast it), whatever the signer does with these bytes later. The
	// signer gives up on stored signed bytes SigningTransactionPeriod -
	// RescheduleBufferBlocks blocks after the outbound height (150, about 15
	// minutes, by default), before the 20-minute validity ends, so a record
	// made only by a successful broadcast or at expiry can be missing for an
	// attempt that paid. It also re-checks the cache right before the bytes are
	// released: a payment observed since reconcileSignedCache cleared an
	// attempt (escape hatch) stops this one.
	paidBy, err := c.recordSigned(item, hex.EncodeToString(id), tx.Expiration)
	if errors.Is(err, errAttemptConflict) {
		return nil, nil, nil, nil // reported by recordSigned, the bytes are not released
	}
	if err != nil {
		return nil, checkpoint, nil, err
	}
	if paidBy != "" {
		c.logger.Info().Str("txid", hex.EncodeToString(id)).Str("paid_by", paidBy).
			Msg("TRON outbound recorded as paid while it was signed, not releasing the new attempt")
		return nil, nil, nil, nil
	}
	obs, err := c.selfObservation(tx, id, ownerAddr, item, head.Header.RawData.Number)
	if err != nil {
		c.logger.Err(err).Msg("fail to build TRON self-observation")
		obs = nil
	}
	return signed, nil, obs, nil
}

// checkSigningPeriod refuses to sign while MAYAChain could reschedule an
// outbound before its attempt here has expired. LackSigning moves an outbound
// to another vault SigningTransactionPeriod blocks (the live mimir value, or
// the constant) after its height; that vault has no cache entry for it, so a
// still-valid attempt of the first vault and the new vault's attempt could
// both pay. Nothing floors the mimir, so the window is checked here:
// period x MayachainBlockTime - rescheduleMargin must be >= tronTxValidity.
// It only decides whether to sign now, never what is signed, so every node
// still builds the same bytes.
//
// It fails closed: if the period cannot be read, nothing is signed this round
// (the signer retries the outbound). Bridge.GetConfigInt64 is not used: it
// falls back to the constant when the mimir query fails, and would let a
// lowered, unreadable mimir pass as the default.
func (c *Client) checkSigningPeriod() error {
	period, err := c.signingPeriod()
	if err != nil {
		c.signerError("tron_signing_period_unknown")
		return fmt.Errorf("fail to read %s, not signing TRON: %w", constants.SigningTransactionPeriod, err)
	}
	if window := time.Duration(period)*constants.MayachainBlockTime - rescheduleMargin; window < tronTxValidity {
		c.signerError("tron_signing_period_below_validity")
		c.logger.Error().Int64("signing_period", period).Stringer("reschedule_window", window).Stringer("tx_validity", tronTxValidity).
			Msg("SigningTransactionPeriod is too short for the TRON transaction validity: a rescheduled outbound could be paid twice, not signing")
		return fmt.Errorf("%s %d blocks leaves a reschedule window of %s, below the TRON tx validity %s: not signing",
			constants.SigningTransactionPeriod, period, window, tronTxValidity)
	}
	return nil
}

// signingPeriod resolves SigningTransactionPeriod as the keeper does (a mimir
// >= 0 overrides the constant), but returns every query error.
func (c *Client) signingPeriod() (int64, error) {
	key := constants.SigningTransactionPeriod.String()
	period, err := c.bridge.GetMimir(key)
	if err != nil {
		return 0, err
	}
	if period >= 0 {
		return period, nil
	}
	values, err := c.bridge.GetConstants()
	if err != nil {
		return 0, err
	}
	period, ok := values[key]
	if !ok {
		return 0, fmt.Errorf("%s is not a known constant", key)
	}
	return period, nil
}

// build assembles the transaction of a fresh attempt from consensus data only.
func (c *Client) build(item stypes.TxOutItem, p payment) (rawTx, []byte, error) {
	if item.Height <= 0 {
		return rawTx{}, nil, fmt.Errorf("invalid outbound height %d", item.Height)
	}
	agreed, err := c.bridge.GetLastObservedInHeightAtHeight(common.TRONChain, item.Height)
	if err != nil {
		return rawTx{}, nil, fmt.Errorf("fail to get agreed TRON height: %w", err)
	}
	refHeight, err := refBlockHeight(agreed)
	if err != nil {
		return rawTx{}, nil, err
	}
	block, err := c.api.GetBlockSolid(refHeight)
	if err != nil {
		// a node that has not solidified the reference block yet must not sign
		// anything else
		return rawTx{}, nil, fmt.Errorf("fail to get TRON reference block %d: %w", refHeight, err)
	}
	id, err := hex.DecodeString(block.BlockID)
	if err != nil {
		return rawTx{}, nil, err
	}
	ts, err := c.bridge.GetBlockTimestamp(item.Height)
	if err != nil {
		return rawTx{}, nil, fmt.Errorf("fail to get MAYAChain block time: %w", err)
	}
	return buildRaw(p, refBlock{Height: refHeight, ID: id}, ts.UnixMilli())
}

// preSignChecks are liveness checks against the node: they only decide whether
// to sign now, never what is signed. false means "do not sign".
func (c *Client) preSignChecks(p payment, tx rawTx) (bool, error) {
	ownerAddr, err := common.EncodeTRONAddress(p.Owner)
	if err != nil {
		return false, err
	}
	toAddr, err := common.EncodeTRONAddress(p.To)
	if err != nil {
		return false, err
	}
	if p.IsTRX {
		to, accountErr := c.api.GetAccountSolid(toAddr)
		if accountErr != nil {
			return false, accountErr
		}
		if strings.EqualFold(to.Type, "Contract") {
			c.signerError("tron_trx_to_contract")
			c.logger.Error().Str("to", toAddr).Msg("TRX outbound to a contract account would be rejected, not signing")
			return false, nil
		}
		return true, nil
	}
	vault, err := c.api.GetAccountSolid(ownerAddr)
	if err != nil {
		return false, err
	}
	if vault.Balance < tx.FeeLimit {
		c.signerError("tron_vault_trx_below_fee_limit")
		c.logger.Error().Int64("balance", vault.Balance).Int64("fee_limit", tx.FeeLimit).Msg("vault TRX below the TRC20 fee limit, not signing")
		return false, nil
	}
	res, err := c.api.TriggerConstantSolid(ownerAddr, p.Token.Address, "transfer(address,uint256)", hex.EncodeToString(tx.Trigger.Data[4:]))
	if err != nil {
		return false, err
	}
	if res.reverted() || !constantTrue(res) {
		c.signerError("tron_trc20_dry_run_reverted")
		c.logger.Error().Str("token", p.Token.Address).Str("to", toAddr).Msg("TRC20 transfer dry-run reverts (blacklist, balance), not signing")
		return false, nil
	}
	params, err := c.api.GetChainParameters()
	if err != nil {
		return false, err
	}
	if res.EnergyUsed > 0 && res.EnergyUsed > tx.FeeLimit/params.EnergyFee {
		c.signerError("tron_trc20_energy_above_fee_limit")
		c.logger.Error().Int64("energy", res.EnergyUsed).Int64("energy_fee", params.EnergyFee).Int64("fee_limit", tx.FeeLimit).Msg("TRC20 transfer needs more energy than the fee limit pays, not signing")
		return false, nil
	}
	return true, nil
}

// constantTrue: transfer() of a TRC20 returns bool; tokens returning nothing
// are accepted.
func constantTrue(res apiConstantResult) bool {
	if len(res.ConstantResult) == 0 || res.ConstantResult[0] == "" {
		return true
	}
	b, err := hex.DecodeString(res.ConstantResult[0])
	if err != nil || len(b) != 32 {
		return false
	}
	return new(big.Int).SetBytes(b).Sign() != 0
}

// sign signs the transaction id with the node key (single-node vault) or TSS
// pinned to the outbound's MAYAChain height, then checks the signature
// recovers to the vault. A nil signature without error means this node was
// not selected for the keysign.
func (c *Client) sign(hash []byte, item stypes.TxOutItem, ownerAddr string, height int64) ([]byte, error) {
	var sig []byte
	if item.VaultPubKey.Equals(c.nodePubKey) {
		var err error
		if sig, err = ecrypto.Sign(hash, c.nodePrivKey); err != nil {
			return nil, err
		}
	} else {
		// The intent ties the transaction id to the scheduled TxOut at this height.
		rs, recovery, err := c.tss.RemoteSignAtHeight(hash, common.SigningAlgoSecp256k1, item.VaultPubKey.String(), height, tss.NewTxOutSigningIntent(item, height))
		if err != nil {
			var keysignError tss.KeysignError
			if errors.As(err, &keysignError) && len(keysignError.Blame.BlameNodes) > 0 {
				txid, postErr := c.bridge.PostKeysignFailure(keysignError.Blame, item.Height, item.Memo, item.Coins, item.VaultPubKey)
				if postErr != nil {
					return nil, multierror.Append(err, postErr)
				}
				c.logger.Info().Stringer("txid", txid).Msg("posted TRON keysign failure to MAYAChain")
			}
			return nil, fmt.Errorf("fail to sign TRON tx: %w", err)
		}
		if rs == nil {
			return nil, nil
		}
		if len(rs) != 64 || len(recovery) != 1 {
			return nil, fmt.Errorf("invalid TSS signature (%d bytes, %d recovery bytes)", len(rs), len(recovery))
		}
		sig = append(append([]byte{}, rs...), recovery[0])
	}
	if len(sig) != signatureLen || sig[64] > 1 {
		return nil, errors.New("invalid TRON signature")
	}
	pub, err := ecrypto.SigToPub(hash, sig)
	if err != nil {
		return nil, fmt.Errorf("fail to recover TRON signer: %w", err)
	}
	signer, err := common.EncodeTRONAddress(append([]byte{0x41}, ecrypto.PubkeyToAddress(*pub).Bytes()...))
	if err != nil || signer != ownerAddr {
		return nil, fmt.Errorf("TRON signature recovers to %s, expected vault %s", signer, ownerAddr)
	}
	return sig, nil
}

// selfObservation describes the signed bytes (never the intent) for instant
// observation. Gas is the scheduled rate; the block observation reports the
// real fee later.
func (c *Client) selfObservation(tx rawTx, id []byte, ownerAddr string, item stypes.TxOutItem, height int64) (*stypes.TxInItem, error) {
	to, coin, err := observedPayment(tx, c.whitelist)
	if err != nil {
		return nil, err
	}
	gasAmount := common.TRONChain.NativeGasToMayachain(cosmos.NewUint(uint64(max(item.GasRate, 0))))
	if gasAmount.IsZero() {
		gasAmount = cosmos.OneUint()
	}
	gas := common.NewCoin(common.TRXAsset, gasAmount)
	gas.Decimals = 6
	return stypes.NewTxInItem(height, hex.EncodeToString(id), string(tx.Data), ownerAddr, to,
		common.Coins{coin}, common.Gas{gas}, item.VaultPubKey, "", "", nil), nil
}

// skipSignerCacheMimir names SkipSignerCacheTRON, the operator escape hatch
// for an expired attempt that no TRON index holds: while it is positive, "not
// found" on the primary (and on the secondary, when configured) is accepted as
// absence, so the outbound may be signed again. It is the generic
// SkipSignerCache<chain> mimir (constants.MimirTemplateSkipSignerCache); on
// MAYAChain every such key is an operational mimir (keeper
// IsOperationalMimir, from 1.136.0): set by the operational node vote or the
// admin. It never applies to an attempt that can still land, that an index
// holds, whose lookup fails, or that this node observed paid.
var skipSignerCacheMimir = fmt.Sprintf(constants.MimirTemplateSkipSignerCache, common.TRONChain.String())

// reconcileSignedCache decides whether an outbound already signed by this node
// may be signed again. Only when its recorded transaction has expired on the
// solidified chain and is in it but failed (a revert, OUT_OF_ENERGY): a
// solidified failure is final and paid nothing, and the scanner reports it as
// a vault spend only, so the outbound is still owed. A transaction that can
// still land, that paid, or whose state cannot be read or is not a definitive
// failure, is never signed twice. A payment this node observed
// (OnObservedTxIn) is recorded without expiry and is never looked up again.
//
// "Not found" is not proof that an attempt did not pay: an index can lag the
// solidified chain (a load-balanced provider), and the scanner can be minutes
// behind. An attempt that neither the primary nor the secondary (if
// configured) holds therefore stays signed until an index shows it failed or
// the SkipSignerCacheTRON escape hatch is set (attemptUnknown). That is not an
// error: the outbound is skipped (signer_error tron_attempt_unknown), so the
// signer moves on to the vault's next outbound instead of retrying this one.
func (c *Client) reconcileSignedCache(item stypes.TxOutItem, headMs int64) (bool, error) {
	hash := item.CacheHash()
	if !c.signerCache.HasSigned(hash) {
		return false, nil
	}
	expiry, err := c.signerCache.GetSignedExpiry(hash)
	if err != nil {
		return true, err
	}
	if expiry == nil || *expiry == 0 {
		return true, nil
	}
	if c.retriesRecordedAttempt(item, hash) {
		// the checkpoint holds the recorded attempt itself: signing it again
		// produces the same transaction, which cannot pay twice
		return false, nil
	}
	if headMs <= int64(*expiry)*1000+expiryMargin.Milliseconds() {
		return true, nil
	}
	txid, err := c.signerCache.GetTransactionHash(hash)
	if err != nil {
		return true, err
	}
	if txid == "" {
		return true, errors.New("signed TRON outbound without a recorded txid")
	}
	landed, err := c.api.GetTransactionSolid(txid)
	if err != nil {
		return true, err
	}
	if landed == nil {
		if landed, err = c.attemptAbsent(txid); err != nil {
			return true, err
		}
	}
	if landed == nil {
		if !c.attemptUnknown(txid) {
			return true, nil
		}
	} else {
		failed, failedErr := c.attemptFailed(landed)
		if failedErr != nil || !failed {
			return true, failedErr
		}
	}
	if cleared, err := c.clearAttempt(hash, txid); err != nil || !cleared {
		return true, err
	}
	if landed != nil {
		c.logger.Warn().Str("txid", txid).Str("result", firstRet(landed)).Msg("TRON attempt failed on chain, outbound may be signed again")
	} else {
		c.logger.Warn().Str("txid", txid).Str("mimir", skipSignerCacheMimir).
			Msg("expired TRON attempt not found and treated as absent under the escape hatch, outbound may be signed again")
	}
	return false, nil
}

// retriesRecordedAttempt reports whether item is a checkpoint retry of the
// attempt recorded under hash, i.e. its checkpointed tx has the recorded txid.
func (c *Client) retriesRecordedAttempt(item stypes.TxOutItem, hash string) bool {
	if len(item.Checkpoint) == 0 {
		return false
	}
	raw, err := decodeCheckpoint(item.Checkpoint, item)
	if err != nil {
		return false
	}
	recorded, err := c.signerCache.GetTransactionHash(hash)
	return err == nil && recorded != "" && recorded == hex.EncodeToString(txID(raw))
}

// attemptAbsent is asked when the primary's index has no attempt txid. One
// index answering "not found" (a lagging or load-balanced backend) proves
// nothing, so the secondary API, when configured, is asked too:
//   - an error keeps the outbound signed (the error is returned);
//   - not found there either, or no secondary: nil, the attempt is unknown
//     (attemptUnknown);
//   - found there: the attempt is in a solidified block. It is returned as the
//     primary's own block serves it, at the height of the secondary's receipt,
//     and classified like any landed attempt (attemptFailed): only a
//     definitive failure signs again. If the primary's block does not hold it,
//     the outbound stays signed (an error).
func (c *Client) attemptAbsent(txid string) (*apiTransaction, error) {
	if c.scanner == nil || c.scanner.secondary == nil {
		return nil, nil
	}
	logger := c.logger.With().Str("txid", txid).Str("secondary", c.scanner.secondaryHost).Logger()
	landed, answer, err := c.scanner.locateOnSecondary(txid)
	if err != nil {
		logger.Warn().Err(err).Msg("primary TRON API has no previous attempt and the secondary does not confirm its absence, it stays signed")
		return nil, fmt.Errorf("previous TRON attempt %s absent on the primary, secondary: %w", txid, err)
	}
	if landed == nil {
		return nil, nil
	}
	c.scanner.alert("tron_attempt_absent_on_primary", logger, fmt.Sprintf(
		"previous attempt absent on the primary API, solidified per the secondary (%s), primary block result %q", answer, firstRet(landed)))
	return landed, nil
}

// attemptUnknown decides about an expired attempt that no index holds: an
// empty lookup is unknown, never by itself a reason to sign again. It reports
// true (treat the attempt as absent) only while the SkipSignerCacheTRON mimir
// is positive. Otherwise, or when the mimir cannot be read, the outbound stays
// signed: it is skipped with the alert tron_attempt_unknown, never returned as
// an error, which would make the signer retry this outbound forever and hold
// every later outbound of the vault behind it. The cache key of an outbound
// does not change when MAYAChain reschedules it, so without the escape hatch
// an attempt that expired without landing holds that outbound on every node
// that recorded it.
func (c *Client) attemptUnknown(txid string) bool {
	logger := c.logger.With().Str("txid", txid).Str("mimir", skipSignerCacheMimir).Logger()
	skip, err := c.bridge.GetMimirWithRef(constants.MimirTemplateSkipSignerCache, common.TRONChain.String())
	if err == nil && skip > 0 {
		logger.Warn().Int64("value", skip).Msg("previous TRON attempt not found, escape hatch set: treating it as absent")
		return true
	}
	c.signerError("tron_attempt_unknown")
	ev := logger.Error().Str("alert", "tron_attempt_unknown")
	if err != nil {
		ev = ev.Err(err)
	}
	ev.Msg("previous TRON attempt expired and is not found: it may have paid, so the outbound stays signed and is skipped until an index shows the attempt failed or the escape hatch is set")
	return false
}

// clearAttempt drops the cache entry of attempt txid, unless the cache changed
// while the attempt was checked: the observer may have recorded a payment of
// the same outbound (OnObservedTxIn), with another txid (ClearSignedTransaction
// keeps it without an error) or with this one (recorded without expiry). It
// reports whether the outbound may be signed again.
func (c *Client) clearAttempt(hash, txid string) (bool, error) {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	expiry, err := c.signerCache.GetSignedExpiry(hash)
	if err != nil {
		return false, err
	}
	if expiry == nil || *expiry == 0 {
		c.logger.Info().Str("txid", txid).
			Msg("TRON outbound recorded as paid while its previous attempt was checked, not signing again")
		return false, nil
	}
	if err = c.signerCache.ClearSignedTransaction(hash, txid); err != nil {
		return false, err
	}
	if c.signerCache.HasSigned(hash) {
		current, _ := c.signerCache.GetTransactionHash(hash)
		c.logger.Info().Str("txid", txid).Str("recorded", current).
			Msg("TRON outbound recorded as paid while its previous attempt was checked, not signing again")
		return false, nil
	}
	return true, nil
}

// attemptFailed reports whether a solidified attempt definitively failed, by
// the rules the scanner uses to observe a vault transfer as a payment or as a
// failed spend (attemptOutcome). It is false for an attempt that paid. When
// the primary's answer settles neither, the secondary API, if configured, is
// asked at once (secondaryAttempt): a reschedule means MAYAChain already
// agreed on the attempt, possibly from other nodes' secondaries. Any answer
// that settles nothing on both is an error: the attempt may have paid, so it
// stays signed.
func (c *Client) attemptFailed(tx *apiTransaction) (bool, error) {
	failed, err := attemptOutcome(tx, resultSource{name: primarySource, receipt: c.api.GetTransactionInfoSolid})
	if err == nil || c.scanner == nil || c.scanner.secondary == nil {
		return failed, err
	}
	logger := c.logger.With().Str("txid", tx.TxID).Str("secondary", c.scanner.secondaryHost).Logger()
	failed, answer, secErr := c.scanner.secondaryAttempt(tx)
	if secErr != nil {
		logger.Warn().Str("primary", err.Error()).Str("secondary_error", secErr.Error()).
			Msg("secondary TRON API does not settle the previous attempt either, it stays signed")
		return false, err
	}
	c.scanner.alert("tron_attempt_settled_by_secondary", logger, fmt.Sprintf(
		"previous attempt settled by the secondary API: primary %s; secondary %s; failed %t", err, answer, failed))
	return failed, nil
}

// errAttemptConflict: two attempts of one outbound are exposed and neither is
// known to have failed (recordSigned). It is reported where it is detected.
var errAttemptConflict = errors.New("conflicting TRON attempts of one outbound")

// BroadcastTx broadcasts the signed transaction with /wallet/broadcasthex.
// SignTx already recorded the attempt with its expiration; it is recorded
// again before the broadcast (recordSigned), so signed bytes stored by an
// older bifrost are known too, and the record is checked right before the
// bytes leave this node: if the outbound is now recorded as paid by another
// attempt (an observed payment, also one recorded after reconcileSignedCache
// cleared an attempt under the escape hatch), nothing is broadcast and the
// attempt is retired (ErrTxExpired, never observed as a success). cacheMu is
// not held across the broadcast itself (network I/O): a payment recorded
// during /wallet/broadcasthex is not seen, which leaves only that window.
//
// Signed bytes the signer retries do not go through SignTx again, so their
// outcome is checked here:
//   - expired and failed on the solidified chain: ErrTxExpired and its record
//     is dropped (dropFailedAttempt), it paid nothing and must not replace a
//     newer attempt; the signer drops it and MAYAChain reschedules the
//     outbound;
//   - expired and in no index: recorded, then ErrTxExpired. "Not found" does
//     not prove that it did not land (another node may have broadcast it), so
//     the rescheduled outbound treats it as unknown (reconcileSignedCache);
//   - expired and paid, or with an unsettled result: recorded;
//   - a duplicate is not proof of a payment either: one that already failed
//     on the solidified chain is ErrTxExpired and its record is dropped.
func (c *Client) BroadcastTx(item stypes.TxOutItem, signed []byte) (string, error) {
	raw, tx, _, err := decodeSignedTx(signed)
	if err != nil {
		return "", err
	}
	id := hex.EncodeToString(txID(raw))
	head, err := c.api.GetNowBlockSolid()
	if err != nil {
		return "", err
	}
	if head.Header.RawData.Timestamp > tx.Expiration+expiryMargin.Milliseconds() {
		landed, lookupErr := c.api.GetTransactionSolid(id)
		if lookupErr != nil {
			return "", lookupErr
		}
		if landed != nil && c.landedFailed(landed) {
			if err = c.dropFailedAttempt(item.CacheHash(), id); err != nil {
				return "", err
			}
			return "", fmt.Errorf("%w: TRON tx %s expired, failed on chain", sharedtypes.ErrTxExpired, id)
		}
		if _, err = c.recordSigned(item, id, tx.Expiration); err != nil {
			return "", err
		}
		if landed == nil {
			return "", fmt.Errorf("%w: TRON tx %s expired and is in no index, kept as an unknown attempt", sharedtypes.ErrTxExpired, id)
		}
		return id, nil
	}
	paidBy, err := c.recordSigned(item, id, tx.Expiration)
	if err != nil {
		return "", err
	}
	if paidBy != "" {
		if strings.EqualFold(paidBy, id) {
			return id, nil // this attempt is the recorded payment
		}
		return "", fmt.Errorf("%w: TRON outbound already recorded as paid by %s, not broadcasting %s", sharedtypes.ErrTxExpired, paidBy, id)
	}
	resp, err := c.api.BroadcastHex(signed)
	if err != nil {
		return "", err
	}
	if !resp.Result && resp.Code != "DUP_TRANSACTION_ERROR" {
		msg, _ := hex.DecodeString(resp.Message)
		return "", fmt.Errorf("fail to broadcast TRON tx %s: %s %s", id, resp.Code, string(msg))
	}
	if resp.TxID != "" && !strings.EqualFold(resp.TxID, id) {
		return "", fmt.Errorf("node broadcast %s, expected %s", resp.TxID, id)
	}
	if !resp.Result { // a duplicate: it may be in a block already, and have failed there
		if landed, lookupErr := c.api.GetTransactionSolid(id); lookupErr == nil && landed != nil && c.landedFailed(landed) {
			if err = c.dropFailedAttempt(item.CacheHash(), id); err != nil {
				return "", err
			}
			return "", fmt.Errorf("%w: duplicate TRON tx %s failed on chain", sharedtypes.ErrTxExpired, id)
		}
	}
	return id, nil
}

// dropFailedAttempt removes the record of attempt id once it was found failed
// on the solidified chain (it paid nothing, and TRON never accepts the same
// txid again), unless the cache records another attempt or a payment kept
// without expiry.
func (c *Client) dropFailedAttempt(hash, id string) error {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	recorded, permanent, err := c.recordedAttempt(hash)
	if err != nil || permanent || !strings.EqualFold(recorded, id) {
		return err
	}
	return c.signerCache.ClearSignedTransaction(hash, recorded)
}

// landedFailed reports whether a solidified transaction is a definitive
// failure (attemptFailed); an unsettled outcome is not.
func (c *Client) landedFailed(landed *apiTransaction) bool {
	failed, err := c.attemptFailed(landed)
	return err == nil && failed
}

// recordSigned records attempt id of an outbound with its expiration, so that
// reconcileSignedCache can look it up once expired. It is called when the
// attempt is signed (SignTx) and again before it is broadcast (BroadcastTx).
//
// It never replaces a payment recorded without expiry (OnObservedTxIn, or a
// conflict kept by keepConflicting): it then returns that payment's txid, and
// the caller must not release or broadcast attempt id unless it is that txid.
// Nor does it replace another recorded attempt of the outbound unless that one
// failed on the solidified chain; otherwise both may pay, the recorded one is
// kept without expiry and errAttemptConflict is returned (keepConflicting).
//
// cacheMu is held only to read and write the cache, never across the
// lookup of the recorded attempt (I/O, possibly on the secondary API): the
// record is read again after the lookup, and the lookup is repeated if the
// record changed meanwhile, so a payment the observer recorded meanwhile is
// kept, and the decision is always made on the record that is replaced.
func (c *Client) recordSigned(item stypes.TxOutItem, id string, expirationMs int64) (string, error) {
	expiry := uint32((expirationMs + 999) / 1000)
	hash := item.CacheHash()
	failed := "" // a recorded attempt found failed on chain, outside cacheMu
	for range 4 {
		c.cacheMu.Lock()
		recorded, permanent, err := c.recordedAttempt(hash)
		if err != nil {
			c.cacheMu.Unlock()
			return "", err
		}
		if permanent {
			c.cacheMu.Unlock()
			c.logger.Info().Str("txid", id).Str("recorded", recorded).Msg("TRON outbound already recorded as paid, keeping that record")
			return recorded, nil
		}
		if recorded == "" || strings.EqualFold(recorded, id) || recorded == failed {
			err = c.signerCache.SetSignedWithExpiry(hash, item.CacheVault(common.TRONChain), id, expiry)
			c.cacheMu.Unlock()
			if err != nil {
				return "", fmt.Errorf("fail to record signed TRON tx %s: %w", id, err)
			}
			if recorded == failed && failed != "" {
				c.logger.Info().Str("txid", id).Str("recorded", recorded).Msg("recorded TRON attempt failed on chain, recorded its replacement")
			}
			return "", nil
		}
		c.cacheMu.Unlock()
		landed, lookupErr := c.api.GetTransactionSolid(recorded)
		if lookupErr != nil || landed == nil || !c.landedFailed(landed) {
			return "", c.keepConflicting(hash, recorded, id)
		}
		failed = recorded
	}
	return "", fmt.Errorf("TRON signer cache of the outbound kept changing while attempt %s was recorded, not recording it", id)
}

// recordedAttempt reads, under cacheMu, the attempt recorded for an outbound:
// its txid ("" when there is none) and whether it is recorded without expiry
// (a payment, or a kept conflict).
func (c *Client) recordedAttempt(hash string) (string, bool, error) {
	if !c.signerCache.HasSigned(hash) {
		return "", false, nil
	}
	expiry, err := c.signerCache.GetSignedExpiry(hash)
	if err != nil {
		return "", false, fmt.Errorf("fail to read the TRON signer-cache expiry: %w", err)
	}
	recorded, err := c.signerCache.GetTransactionHash(hash)
	if err != nil {
		return "", false, fmt.Errorf("fail to read the recorded TRON attempt: %w", err)
	}
	return recorded, expiry == nil || *expiry == 0, nil
}

// keepConflicting is called when attempt id was accepted while the cache
// records another attempt of the same outbound that is not known to have
// failed (a retried broadcast of older signed bytes, or two vaults' attempts).
// Both may pay. Neither can be retired safely: if one were later found failed
// while the other, unrecorded, paid, a third attempt would be signed. The
// attempt recorded now is therefore kept without expiry, so this node never
// signs the outbound again, and the error asks the operators to reconcile
// both txids. A payment recorded meanwhile is already kept without expiry.
func (c *Client) keepConflicting(hash, recorded, id string) error {
	c.cacheMu.Lock()
	current, permanent, err := c.recordedAttempt(hash)
	if err == nil && !permanent {
		if current == "" {
			current = recorded
		}
		err = c.signerCache.SetSignedWithExpiry(hash, "", current, 0)
	}
	c.cacheMu.Unlock()
	if err != nil {
		return fmt.Errorf("fail to keep TRON attempt %s: %w", current, err)
	}
	c.signerError("tron_attempt_conflict")
	c.logger.Error().Str("alert", "tron_attempt_conflict").Str("txid", id).Str("recorded", current).
		Msg("two TRON attempts of one outbound were accepted: the recorded one is kept without expiry, reconcile both")
	return fmt.Errorf("%w: TRON attempt %s conflicts with recorded attempt %q: kept without expiry, reconciliation required", errAttemptConflict, id, current)
}
