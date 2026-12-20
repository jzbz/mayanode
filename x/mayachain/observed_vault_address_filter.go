package mayachain

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// observationAddressMatches returns true when the vault named by an observed
// transaction's ObservedPubKey owns the expected on-chain address
// (FromAddress for outbounds, ToAddress for inbounds). It applies to every
// chain.
//
// This closes the observed-tx consensus poisoning window described in Least
// Authority Issue A (Maya Protocol Integration initial audit, 2026-06-11):
// getConsensusTx counts signers across observations whose Tx.EqualsEx
// matches, and Tx.EqualsEx excludes ObservedPubKey, so an attacker with one
// active observer could submit the first observation for a real transaction
// under a valid-but-wrong ObservedPubKey and have subsequent honest
// observations finalise the poisoned entry. The audit found it on ADA, but
// nothing in that path is chain-specific, so the check is not either.
//
// Honest observations always pass: bifrost only observes a transaction after
// its pubkey manager matched the address against the same PubKey.GetAddress
// derivation used here (bifrost/pubkeymanager/pubkey_manager.go matchAddress),
// and it reports the matched vault's secp256k1 key as ObservedPubKey.
//
// Fail-closed cases, all of which drop the observation:
//   - no vault stored under ObservedPubKey (KVStore.GetVault returns
//     ErrVaultNotFound; it never synthesises one — pinned by
//     TestUnknownVaultIsDropped);
//   - address derivation errors;
//   - the chain has no mayanode-side address derivation (empty result). A
//     chain that cannot be validated must not be waved through; adding
//     derivation to common.PubKey.GetAddress is part of onboarding it.
func observationAddressMatches(
	ctx cosmos.Context,
	k keeper.Keeper,
	tx types.ObservedTx,
	expected common.Address,
) bool {
	vault, err := k.GetVault(ctx, tx.ObservedPubKey)
	if err != nil {
		ctx.Logger().Info("dropping observation: failed to load vault for ObservedPubKey",
			"error", err, "chain", tx.Tx.Chain, "observed_pubkey", tx.ObservedPubKey)
		return false
	}
	derived, err := vault.GetAddress(tx.Tx.Chain)
	if err != nil {
		ctx.Logger().Info("dropping observation: failed to derive vault address",
			"error", err, "chain", tx.Tx.Chain, "observed_pubkey", tx.ObservedPubKey)
		return false
	}
	if derived.IsEmpty() {
		ctx.Logger().Error("dropping observation: no vault address derivation for chain; add it to common.PubKey.GetAddress",
			"chain", tx.Tx.Chain, "observed_pubkey", tx.ObservedPubKey)
		return false
	}
	// Base58 (SOL) is case sensitive: a case variant of the vault address is a
	// different, unowned account. Before SOL is activated no SOL address is
	// derived (handled above), so this only applies from 1.136.0.
	if !derived.Equals(expected) || (tx.Tx.Chain.Equals(common.SOLChain) && derived.String() != expected.String()) {
		ctx.Logger().Info("dropping observation: observed address does not match vault-derived address",
			"chain", tx.Tx.Chain,
			"observed_pubkey", tx.ObservedPubKey,
			"observed_address", expected,
			"vault_address", derived)
		return false
	}
	return true
}

// filterPoisonedOutbounds drops observations whose ObservedPubKey does not own
// the observed FromAddress. See observationAddressMatches for the rationale.
func filterPoisonedOutbounds(
	ctx cosmos.Context,
	k keeper.Keeper,
	txs types.ObservedTxs,
) types.ObservedTxs {
	filtered := make(types.ObservedTxs, 0, len(txs))
	for _, tx := range txs {
		if !observationAddressMatches(ctx, k, tx, tx.Tx.FromAddress) {
			continue
		}
		filtered = append(filtered, tx)
	}
	return filtered
}

// filterPoisonedInbounds drops observations whose ObservedPubKey does not own
// the observed ToAddress. See observationAddressMatches for the rationale.
func filterPoisonedInbounds(
	ctx cosmos.Context,
	k keeper.Keeper,
	txs types.ObservedTxs,
) types.ObservedTxs {
	filtered := make(types.ObservedTxs, 0, len(txs))
	for _, tx := range txs {
		if !observationAddressMatches(ctx, k, tx, tx.Tx.ToAddress) {
			continue
		}
		filtered = append(filtered, tx)
	}
	return filtered
}
