package zcash

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/blang/semver"
	"github.com/btcsuite/btcd/btcjson"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	sharedtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
)

// ZIP-203 excludes expiry heights >= 500,000,000. Zero disables expiry.
const maxZecExpiryHeight = 500_000_000

// Keep expiry retirement separate from the scanner's 72-block rescan window.
// Ten ZEC blocks allow shallow reorganizations before an unmined attempt is
// forgotten. Deeper reorganizations remain an explicitly accepted risk.
const zecExpiryReorgMargin int64 = 10

var errConsolidationBeforeActivation = errors.New("ZEC consolidation is disabled before deterministic signing activation")

// deterministicSigningVersion activates the shared ZEC signing policy alongside
// the consensus handler's agreed-height heartbeat.
// TODO(ZEC-1.135): Remove these Bifrost gates together once the network has fully
// activated 1.135, no pre-activation outbound or saved consolidation can retry,
// and rounded consolidation references are post-activation. Remove historical
// version queries when unused; retain historical ZEC height queries, validation,
// and exact replay of saved checkpoints and signed transactions.
var deterministicSigningVersion = semver.MustParse("1.135.0")

// Use the committed MAYA version for signing and the target ZEC block for
// ZIP 2009 activation. A node's local relay setting cannot choose signed bytes.
func zip317FeeRule(version semver.Version, network zec.Network, targetHeight int64) zec.Zip317FeeRule {
	if version.GTE(semver.MustParse("1.136.0")) { // zly/zec-zip2009
		return zip317FeeRuleV136(network, targetHeight)
	}
	return zec.Zip317Original
}

func zip317FeeRuleV136(network zec.Network, targetHeight int64) zec.Zip317FeeRule {
	// https://zips.z.cash/zip-2009#deployment
	switch network {
	case zec.NetworkMain:
		return zec.Zip317FeeRule(targetHeight >= 3_590_000)
	case zec.NetworkTest:
		return zec.Zip317FeeRule(targetHeight >= 4_465_026)
	case zec.NetworkRegtest:
		return zec.Zip317Revision2
	default:
		return zec.Zip317Original
	}
}

// zecSigningState is resolved once for a fresh attempt. Checkpoint retries keep
// their saved heights and inputs instead of resolving a new signing reference.
type zecSigningState struct {
	mayaHeight int64
	version    semver.Version
	reference  int64
	expiry     int64
}

func (c *Client) resolveSigningState(mayaHeight int64, version semver.Version) (zecSigningState, error) {
	reference, expiry, err := c.signingHeights(mayaHeight, version)
	return zecSigningState{mayaHeight: mayaHeight, version: version, reference: reference, expiry: expiry}, err
}

func (c *Client) signingHeights(mayaHeight int64, version semver.Version) (reference, expiry int64, err error) {
	delta := int64(expiryHeightDelta)
	// TODO(ZEC-1.135): After deterministicSigningVersion's cleanup conditions hold,
	// keep the historical reference and height validation; delete the local-tip fallback.
	if version.GTE(deterministicSigningVersion) {
		if mayaHeight <= 0 {
			return 0, 0, fmt.Errorf("invalid MAYA signing height: %d", mayaHeight)
		}
		reference, err = c.bridge.GetLastObservedInHeightAtHeight(common.ZECChain, mayaHeight)
	} else {
		// Preserve the seed policy until the network activates 1.135.0.
		reference, err = c.getBlockHeight()
	}
	if err != nil {
		return 0, 0, fmt.Errorf("fail to get ZEC signing reference at MAYA height %d: %w", mayaHeight, err)
	}
	if reference <= 0 || reference >= maxZecExpiryHeight-delta {
		return 0, 0, fmt.Errorf("invalid ZEC signing reference: %d", reference)
	}
	if version.LT(deterministicSigningVersion) {
		return reference, 0, nil
	}
	return reference, reference + delta, nil
}

func checkZecExpiry(expiry uint32, tip int64) error {
	if tip <= 0 || tip >= maxZecExpiryHeight || expiry >= maxZecExpiryHeight {
		return fmt.Errorf("invalid ZEC expiry/tip: %d/%d", expiry, tip)
	}
	// The expiry block itself is valid for inclusion; when tip reaches that
	// block, the next block is already too late. Zero-expiry attempts stay live.
	if expiry != 0 && tip >= int64(expiry) {
		return fmt.Errorf("%w: ZEC expiry %d reached at tip %d", sharedtypes.ErrTxExpired, expiry, tip)
	}
	return nil
}

func (c *Client) checkPartialTxValidity(ptx zec.PartialTx, tip int64) error {
	if err := checkZecExpiry(ptx.ExpiryHeight, tip); err != nil {
		return err
	}
	stale, err := c.checkpointBranchStale(ptx, tip)
	if err != nil {
		return err
	}
	if stale {
		return fmt.Errorf("%w: ZEC target %d belongs to a retired consensus branch at tip %d", sharedtypes.ErrTxExpired, ptx.Height, tip)
	}
	return nil
}

func (c *Client) reservePartialTx(tx stypes.TxOutItem, ptx zec.PartialTx) error {
	if ptx.Height == 0 || ptx.ExpiryHeight >= maxZecExpiryHeight {
		return errors.New("invalid ZEC checkpoint reservation heights")
	}
	keys := make([]string, 0, len(ptx.Inputs))
	for _, input := range ptx.Inputs {
		keys = append(keys, formatUtxoKey(input.Txid, input.Vout))
	}
	// Never refresh reservation age on retry. Save the canonical ID before any
	// signing shares can leave this process, independently of the signer queue.
	if len(ptx.Txid) != 32 {
		return errors.New("ZEC checkpoint has no canonical transaction ID")
	}
	return c.temporalStorage.SavePendingTxUtxos(pendingReservationKey(tx), keys, int64(ptx.Height)-1, ptx.ExpiryHeight, utxo.PendingTxInfo{
		TransactionID: hex.EncodeToString(ptx.Txid), VaultKey: tx.CacheVault(c.GetChain()),
	})
}

// Reconcile expired reservations even if the shared signer has already dropped
// their queue items. A cache marker is durable before pending evidence is freed.
func (c *Client) reconcileExpiredReservations(tip int64) error {
	type outcome struct {
		mined bool
		err   error
	}
	checked := make(map[string]outcome)
	return c.temporalStorage.ReconcileExpiredTxs(tip-zecExpiryReorgMargin, tip-c.cfg.BlockScanner.MaxReorgRescanBlocks,
		func(key string, info utxo.PendingTxInfo, expiry uint32) (bool, error) {
			if previous, ok := checked[info.TransactionID]; ok {
				return previous.mined, previous.err
			}
			mined, err := c.confirmedTransaction(info.TransactionID)
			hash := strings.ToUpper(strings.TrimPrefix(key, "pending:"))
			if err == nil {
				if mined {
					err = c.signerCacheManager.SetSignedWithExpiry(hash, info.VaultKey, info.TransactionID, expiry)
				} else {
					err = c.signerCacheManager.ClearSignedTransaction(hash, info.TransactionID)
				}
			}
			checked[info.TransactionID] = outcome{mined: mined, err: err}
			return mined, err
		})
}

func (c *Client) reconcileSignedCache(tx stypes.TxOutItem, tip int64) (bool, error) {
	hash := tx.CacheHash()
	if !c.signerCacheManager.HasSigned(hash) {
		return false, nil
	}
	expiry, err := c.signerCacheManager.GetSignedExpiry(hash)
	if err != nil || expiry == nil || *expiry == 0 || tip < int64(*expiry)+zecExpiryReorgMargin {
		return true, err
	}
	txID, err := c.signerCacheManager.GetTransactionHash(hash)
	if err != nil {
		return true, err
	}
	mined, err := c.confirmedTransaction(txID)
	if err != nil || mined {
		return true, err
	}
	if err := c.signerCacheManager.ClearSignedTransaction(hash, txID); err != nil {
		return true, err
	}
	return false, nil
}

func (c *Client) recordSignedAttempt(tx stypes.TxOutItem, txID string, expiry uint32) error {
	if err := c.signerCacheManager.SetSignedWithExpiry(tx.CacheHash(), tx.CacheVault(c.GetChain()), txID, expiry); err != nil {
		return err
	}
	return c.finalizeReservation(tx, txID)
}

// An expired attempt stops signing immediately, but ErrTxExpired (which deletes
// queue/journal state) is returned only once unmined retirement is permitted.
func (c *Client) reconcileExpiredAttempt(tx stypes.TxOutItem, ptx zec.PartialTx, tip int64) (bool, error) {
	txID := hex.EncodeToString(ptx.Txid)
	mined, err := c.confirmedTransaction(txID)
	if err != nil {
		return false, err
	}
	if mined {
		return true, c.recordSignedAttempt(tx, txID, ptx.ExpiryHeight)
	}
	if ptx.ExpiryHeight == 0 || tip < int64(ptx.ExpiryHeight)+zecExpiryReorgMargin {
		return false, errors.New("ZEC attempt no longer signable; retaining evidence until retirement")
	}
	if err := c.signerCacheManager.ClearSignedTransaction(tx.CacheHash(), txID); err != nil {
		return false, err
	}
	if err := c.temporalStorage.DeletePendingTxUtxos(pendingReservationKey(tx), txID); err != nil {
		return false, err
	}
	return false, fmt.Errorf("%w: ZEC expiry %d plus reorg margin reached at tip %d", sharedtypes.ErrTxExpired, ptx.ExpiryHeight, tip)
}

// confirmedTransaction distinguishes definitive absence/unconfirmed state from
// an unavailable or malformed RPC response. Only the former may retire an
// otherwise expired attempt. Identity uses the canonical Zcash txid (ZIP-244).
func (c *Client) confirmedTransaction(txID string) (bool, error) {
	decodedID, err := hex.DecodeString(txID)
	if err != nil || len(decodedID) != 32 {
		return false, fmt.Errorf("invalid canonical ZEC txid: %q", txID)
	}
	tx, err := c.client.GetRawTransactionVerbose(txID)
	if err != nil {
		var rpcErr *btcjson.RPCError
		var codedErr interface{ ErrorCode() int }
		if (errors.As(err, &rpcErr) && rpcErr.Code == btcjson.ErrRPCNoTxInfo) ||
			(errors.As(err, &codedErr) && codedErr.ErrorCode() == int(btcjson.ErrRPCNoTxInfo)) {
			return false, nil
		}
		return false, fmt.Errorf("fail to reconcile ZEC transaction %s: %w", txID, err)
	}
	if tx == nil || !strings.EqualFold(tx.Txid, txID) {
		return false, fmt.Errorf("ambiguous ZEC transaction lookup for %s", txID)
	}
	if tx.Confirmations == 0 {
		if tx.BlockHash != "" {
			return false, fmt.Errorf("inconsistent unconfirmed ZEC transaction %s", txID)
		}
		return false, nil
	}
	blockHash, err := hex.DecodeString(tx.BlockHash)
	if err != nil || len(blockHash) != 32 {
		return false, fmt.Errorf("confirmed ZEC transaction %s has no valid block hash", txID)
	}
	return true, nil
}

// zecWireHeader reads only the common v5/v6 header. The node still decodes and
// validates the complete transaction; this never computes a Bitcoin-style ID.
// Layout: ZIP-225 and the pinned librustzcash read_header_fragment implementation.
func zecWireHeader(payload []byte) (branch, expiry uint32, err error) {
	if len(payload) < 20 {
		return 0, 0, errors.New("truncated ZEC transaction header")
	}
	version := binary.LittleEndian.Uint32(payload[:4])
	group := binary.LittleEndian.Uint32(payload[4:8])
	if !((version == 0x80000005 && group == 0x26a7270a) ||
		(version == 0x80000006 && group == 0xd884b698)) {
		return 0, 0, fmt.Errorf("unsupported ZEC transaction header: %08x/%08x", version, group)
	}
	branch = binary.LittleEndian.Uint32(payload[8:12])
	expiry = binary.LittleEndian.Uint32(payload[16:20])
	if branch == 0 || expiry >= maxZecExpiryHeight {
		return 0, 0, errors.New("invalid ZEC branch or expiry in transaction header")
	}
	return branch, expiry, nil
}

// branchWasActive reports whether wanted activated at or before tip in the
// local zebra upgrade schedule. A future/unknown branch can mean our local node
// is behind, so it is retryable.
func (c *Client) branchWasActive(wanted uint32, tip uint32) (bool, error) {
	info, err := c.client.GetBlockchainInfo()
	if err != nil {
		return false, fmt.Errorf("fail to get zcash upgrade schedule: %w", err)
	}
	return branchActiveAtOrBefore(info, wanted, tip)
}

func (c *Client) checkBroadcastValidity(payload []byte, tip int64, txID string) (string, error) {
	branch, expiry, err := zecWireHeader(payload)
	if err != nil {
		return "", err
	}
	validityErr := checkZecExpiry(expiry, tip)
	if validityErr != nil && !errors.Is(validityErr, sharedtypes.ErrTxExpired) {
		return "", validityErr
	}
	if validityErr == nil {
		current, branchErr := c.branchIDForHeight(uint32(tip + 1))
		if branchErr != nil {
			return "", branchErr
		}
		if branch == current {
			return "", nil
		}
		past, branchErr := c.branchWasActive(branch, uint32(tip))
		if branchErr != nil {
			return "", branchErr
		}
		if !past {
			return "", fmt.Errorf("ZEC payload branch %08x is not active at local tip %d", branch, tip)
		}
		validityErr = fmt.Errorf("%w: ZEC payload uses retired branch %08x", sharedtypes.ErrTxExpired, branch)
	}
	mined, err := c.confirmedTransaction(txID)
	if err != nil {
		return "", err
	}
	if mined {
		return txID, nil
	}
	if expiry == 0 || tip < int64(expiry)+zecExpiryReorgMargin {
		return "", errors.New("ZEC payload no longer broadcastable; retaining evidence until retirement")
	}
	return "", validityErr
}

// Match the 20-block party-selection interval in tss.KeySign.toLocalTSSSigner.
const consolidationMayaRoundBlocks int64 = 20

func (c *Client) consolidationSigningState(vaultHeight int64) (zecSigningState, error) {
	version, err := c.bridge.GetMayachainVersion()
	if err != nil {
		return zecSigningState{}, err
	}
	if version.LT(deterministicSigningVersion) {
		return zecSigningState{}, errConsolidationBeforeActivation
	}
	height, err := c.bridge.GetBlockHeight()
	if err != nil {
		return zecSigningState{}, err
	}
	height = height / consolidationMayaRoundBlocks * consolidationMayaRoundBlocks
	if vaultHeight <= 0 || height < vaultHeight {
		return zecSigningState{}, errors.New("ZEC consolidation has no committed MAYA round for this vault yet")
	}
	// The committed MAYA round pins the transaction seed. TSS uses live height.
	version, err = c.bridge.GetMayachainVersionAtHeight(height)
	if err != nil {
		return zecSigningState{}, err
	}
	// TODO(ZEC-1.135): After deterministicSigningVersion's cleanup conditions hold,
	// delete this activation rejection; retain the historical ZEC reference validation.
	if version.LT(deterministicSigningVersion) {
		return zecSigningState{}, errors.New("shared ZEC consolidation reference predates deterministic signing activation")
	}
	return c.resolveSigningState(height, version)
}
