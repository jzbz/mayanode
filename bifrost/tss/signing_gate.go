package tss

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// authorizeRemoteSign is the central gate between Bifrost chain clients and raw
// TSS signing. Every non-empty RemoteSign call must say why its message may be
// signed. A refusal returns UnauthorizedSignRequestError; a failed MAYAChain
// lookup returns SigningAuthorizationUnavailableError so the caller retries.
func (s *KeySign) authorizeRemoteSign(ctx context.Context, msg []byte, algo common.SigningAlgo, poolPubKey string, intent SigningIntent) error {
	if err := intent.TxOut.Chain.Validate(); err != nil && !intent.TxOut.Chain.IsEmpty() {
		return UnauthorizedSignRequestError{Reason: fmt.Sprintf("invalid signing chain: %v", err)}
	}
	switch intent.Type {
	case SigningIntentTxOut:
		return s.authorizeScheduledTxOutSign(ctx, algo, poolPubKey, intent)
	case SigningIntentEVMUnstuck:
		return s.authorizeEVMUnstuckSign(ctx, msg, algo, poolPubKey, intent)
	case SigningIntentUTXOConsolidation:
		return s.authorizeUTXOConsolidationSign(ctx, algo, poolPubKey, intent)
	default:
		return UnauthorizedSignRequestError{Reason: "missing signing intent"}
	}
}

// authorizeEVMUnstuckSign authorizes a replacement/cancel transaction only when
// it is tied to a scheduled outbound and the EVM wrapper has bound the hash of
// the zero-value vault self-send it inspected.
func (s *KeySign) authorizeEVMUnstuckSign(ctx context.Context, msg []byte, algo common.SigningAlgo, poolPubKey string, intent SigningIntent) error {
	if !intent.TxOut.Chain.IsEVM() {
		return UnauthorizedSignRequestError{Reason: "evm unstuck intent must use an EVM chain"}
	}
	// The replacement transaction is not part of MAYAChain's TxOut, so the
	// wrapper must bind the hash of the transaction it inspected.
	if len(intent.MessageHash) == 0 {
		return UnauthorizedSignRequestError{Reason: "missing evm unstuck message hash"}
	}
	if !bytes.Equal(msg, intent.MessageHash) {
		return UnauthorizedSignRequestError{Reason: "evm unstuck message hash mismatch"}
	}
	return s.authorizeScheduledTxOutSign(ctx, algo, poolPubKey, intent)
}

// authorizeScheduledTxOutSign holds the checks shared by every request that must
// match an item of MAYAChain's /keysign batch.
func (s *KeySign) authorizeScheduledTxOutSign(ctx context.Context, algo common.SigningAlgo, poolPubKey string, intent SigningIntent) error {
	tx := intent.TxOut
	if intent.Height <= 0 {
		return UnauthorizedSignRequestError{Reason: "missing txout height"}
	}
	if tx.Chain.IsEmpty() {
		return UnauthorizedSignRequestError{Reason: "missing txout chain"}
	}
	// The signer must use the algorithm of the outbound chain, so an EdDSA vault
	// key is never used as a secp256k1 signer, or the reverse.
	if tx.Chain.GetSigningAlgo() != algo {
		return UnauthorizedSignRequestError{Reason: fmt.Sprintf("signing algo mismatch: chain=%s algo=%s", tx.Chain, algo)}
	}
	// Never create a new signature for an outbound that already has an
	// observed or broadcast hash attached.
	if !tx.OutHash.IsEmpty() {
		return UnauthorizedSignRequestError{Reason: "txout already has an out hash"}
	}
	if tx.VaultPubKey.IsEmpty() {
		return UnauthorizedSignRequestError{Reason: "missing txout vault pubkey"}
	}
	expectedPoolPubKey := tx.VaultPubKey
	if algo == common.SigningAlgoEd25519 {
		// EdDSA chains sign with the vault's EdDSA key, while /keysign is still
		// keyed by the secp256k1 vault pubkey below.
		expectedPoolPubKey = tx.VaultPubKeyEddsa
	}
	if expectedPoolPubKey.IsEmpty() {
		return UnauthorizedSignRequestError{Reason: "missing txout signing pubkey"}
	}
	if poolPubKey != expectedPoolPubKey.String() {
		return UnauthorizedSignRequestError{Reason: "pool pubkey does not match signing intent"}
	}
	if s.bridge == nil {
		return UnauthorizedSignRequestError{Reason: "mayachain bridge is unavailable"}
	}

	// Re-fetch the signed /keysign batch from MAYAChain rather than trusting
	// only the caller's TxOutItem.
	keysign, err := s.bridge.GetKeysignWithContext(ctx, intent.Height, tx.VaultPubKey.String())
	if err != nil {
		return SigningAuthorizationUnavailableError{Err: fmt.Errorf("fail to fetch scheduled keysign: %w", err)}
	}
	return intent.CheckSchedule(keysign)
}

// CheckSchedule applies the same schedule policy for ordinary signing, EVM
// unstuck preflight and EVM cancel signing.
func (intent SigningIntent) CheckSchedule(keysign stypes.TxOut) error {
	if intent.Type != SigningIntentTxOut && intent.Type != SigningIntentEVMUnstuck {
		return UnauthorizedSignRequestError{Reason: "signing intent does not use a schedule"}
	}
	if len(keysign.TxArray) == 0 {
		return UnauthorizedSignRequestError{Reason: "txout was not found in scheduled keysign"}
	}
	if keysign.Height != intent.Height {
		return UnauthorizedSignRequestError{Reason: fmt.Sprintf("scheduled keysign height mismatch: %d != %d", keysign.Height, intent.Height)}
	}

	reason := "txout was not found in scheduled keysign"
	signable := false
	for _, item := range keysign.TxArray {
		if !scheduledTxOutMatches(item, intent.TxOut) {
			continue
		}
		if scheduledOutHashSignable(intent.Type, item.OutHash) {
			if intent.Type == SigningIntentTxOut {
				return nil
			}
			signable = true
			continue
		}
		reason = "scheduled txout already has an out hash"
		// In EVM unstuck a recorded hash on any matching row requires
		// reconciliation before attempting a cancellation.
		if intent.Type == SigningIntentEVMUnstuck {
			return UnauthorizedSignRequestError{Reason: reason}
		}
	}
	if signable {
		return nil
	}
	return UnauthorizedSignRequestError{Reason: reason}
}

// A schedule row contains one coin. Compare it without sorting or changing
// the caller's data, which may be shared by parallel input signers.
func scheduledTxOutMatches(item stypes.TxArrayItem, tx stypes.TxOutItem) bool {
	return item.Chain == tx.Chain &&
		item.VaultPubKey.Equals(tx.VaultPubKey) &&
		(tx.Chain.GetSigningAlgo() != common.SigningAlgoEd25519 || item.VaultPubKeyEddsa.Equals(tx.VaultPubKeyEddsa)) &&
		common.AddressEqualsV136(tx.Chain, item.ToAddress, tx.ToAddress) &&
		signingTxIDMatches(item.InHash, tx.InHash) &&
		item.Memo == tx.Memo &&
		item.GasRate == tx.GasRate &&
		strings.EqualFold(item.Aggregator, tx.Aggregator) &&
		strings.EqualFold(item.AggregatorTargetAsset, tx.AggregatorTargetAsset) &&
		signingLimitMatches(item.AggregatorTargetLimit, tx.AggregatorTargetLimit) &&
		len(tx.Coins) == 1 && positiveSigningAmount(item.Coin.Amount) &&
		positiveSigningAmount(tx.Coins[0].Amount) && item.Coin.Equals(tx.Coins[0])
}

func signingTxIDMatches(a, b common.TxID) bool {
	if a == b {
		return true
	}
	return a.Equals(b) && !common.IsSOLTxSignature(a.String()) && !common.IsSOLTxSignature(b.String())
}

func signingLimitMatches(a, b *cosmos.Uint) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a != (cosmos.Uint{}) && *b != (cosmos.Uint{}) && !a.LT(cosmos.ZeroUint()) && a.Equal(*b)
}

func positiveSigningAmount(amount cosmos.Uint) bool {
	return amount != (cosmos.Uint{}) && amount.GT(cosmos.ZeroUint())
}

// scheduledOutHashSignable reports whether a matching /keysign item still allows
// the request. A normal outbound is signable only while its out hash is empty.
// An EVM cancel stays allowed after the slasher rescheduled the original (blank
// out hash): the stuck nonce must still be cleared so the vault is not blocked
// and the original cannot pay out after the reschedule did.
func scheduledOutHashSignable(intentType SigningIntentType, outHash common.TxID) bool {
	if outHash.IsEmpty() {
		return true
	}
	return intentType == SigningIntentEVMUnstuck && outHash.IsBlank()
}

// authorizeUTXOConsolidationSign authorizes the local maintenance path that
// spends a vault's UTXOs back into the same Asgard vault. It checks the
// TxOutItem the chain client built, not the signed transaction bytes.
func (s *KeySign) authorizeUTXOConsolidationSign(ctx context.Context, algo common.SigningAlgo, poolPubKey string, intent SigningIntent) error {
	tx := intent.TxOut
	if !tx.Chain.IsUTXO() {
		return UnauthorizedSignRequestError{Reason: "utxo consolidation intent must use a UTXO chain"}
	}
	if tx.Chain.GetSigningAlgo() != algo {
		return UnauthorizedSignRequestError{Reason: fmt.Sprintf("signing algo mismatch: chain=%s algo=%s", tx.Chain, algo)}
	}
	if tx.VaultPubKey.IsEmpty() {
		return UnauthorizedSignRequestError{Reason: "missing consolidation vault pubkey"}
	}
	signingPubKey := tx.VaultPubKey
	if algo == common.SigningAlgoEd25519 {
		signingPubKey = tx.VaultPubKeyEddsa
	}
	if signingPubKey.IsEmpty() {
		return UnauthorizedSignRequestError{Reason: "missing consolidation signing pubkey"}
	}
	if poolPubKey != signingPubKey.String() {
		return UnauthorizedSignRequestError{Reason: "pool pubkey does not match consolidation vault"}
	}
	if !tx.OutHash.IsEmpty() {
		return UnauthorizedSignRequestError{Reason: "consolidation txout already has an out hash"}
	}
	if !tx.InHash.IsEmpty() {
		return UnauthorizedSignRequestError{Reason: "consolidation txout must not have an inbound hash"}
	}
	if !IsUTXOConsolidationTxOut(tx) {
		return UnauthorizedSignRequestError{Reason: "consolidation memo must be consolidate"}
	}
	if len(tx.Coins) != 1 {
		return UnauthorizedSignRequestError{Reason: "consolidation must contain exactly one coin"}
	}
	coin := tx.Coins[0]
	if !coin.Asset.Equals(tx.Chain.GetGasAsset()) {
		return UnauthorizedSignRequestError{Reason: "consolidation coin must be the chain gas asset"}
	}
	if !positiveSigningAmount(coin.Amount) {
		return UnauthorizedSignRequestError{Reason: "consolidation amount must be positive"}
	}
	// The chain clients derive the destination from the signing key, so the
	// derived address must match exactly.
	expectedAddress, err := signingPubKey.GetAddress(tx.Chain)
	if err != nil {
		return UnauthorizedSignRequestError{Reason: fmt.Sprintf("fail to derive consolidation vault address: %v", err)}
	}
	if tx.ToAddress.String() != expectedAddress.String() {
		return UnauthorizedSignRequestError{Reason: "consolidation destination must be the vault address"}
	}
	if s.bridge == nil {
		return UnauthorizedSignRequestError{Reason: "mayachain bridge is unavailable"}
	}
	vault, err := s.bridge.GetVaultWithContext(ctx, tx.VaultPubKey.String())
	if err != nil {
		return SigningAuthorizationUnavailableError{Err: fmt.Errorf("fail to fetch consolidation vault: %w", err)}
	}
	if vault.IsEmpty() {
		return UnauthorizedSignRequestError{Reason: "consolidation vault was not found"}
	}
	if !vault.PubKey.Equals(tx.VaultPubKey) {
		return UnauthorizedSignRequestError{Reason: "consolidation vault pubkey mismatch"}
	}
	if algo == common.SigningAlgoEd25519 && !vault.PubKeyEddsa.Equals(tx.VaultPubKeyEddsa) {
		return UnauthorizedSignRequestError{Reason: "consolidation vault eddsa pubkey mismatch"}
	}
	if !vault.IsAsgard() {
		return UnauthorizedSignRequestError{Reason: "consolidation vault is not an Asgard vault"}
	}
	// The chain clients consolidate every Asgard vault they belong to, and a
	// retiring vault with many small UTXOs is where consolidation helps most.
	if !vault.IsActive() && !vault.IsRetiring() {
		return UnauthorizedSignRequestError{Reason: "consolidation vault is not active or retiring"}
	}
	if !vault.GetChains().Has(tx.Chain) {
		return UnauthorizedSignRequestError{Reason: "consolidation vault does not support chain"}
	}
	return nil
}

// logRefusedSignRequest logs a refused request without the raw message bytes.
// An authorization refusal is a security event; a failed MAYAChain lookup is
// a retryable warning.
func (s *KeySign) logRefusedSignRequest(algo common.SigningAlgo, poolPubKey string, intent SigningIntent, err error) {
	event := s.logger.Warn()
	var unavailable SigningAuthorizationUnavailableError
	if !errors.As(err, &unavailable) {
		event = s.logger.Error().
			Str("security", "SECURITY").
			Str("severity", "CRITICAL").
			Str("event", "unauthorized_tss_sign_request")
	}
	event = event.
		Str("algo", string(algo)).
		Str("pool_pub_key", poolPubKey).
		Str("intent", string(intent.Type)).
		Err(err)
	if intent.Type != "" {
		event = event.
			Int64("height", intent.Height).
			Str("txout_hash", intent.TxOut.Hash()).
			Stringer("txout_chain", intent.TxOut.Chain).
			Stringer("txout_vault_pubkey", intent.TxOut.VaultPubKey).
			Stringer("txout_to_address", intent.TxOut.ToAddress)
	}
	if unavailable.Err != nil {
		event.Msg("cannot check TSS signing request, will retry")
		return
	}
	event.Msg("refuse unauthorized TSS signing request")
}
