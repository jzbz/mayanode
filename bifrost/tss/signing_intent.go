package tss

import (
	"fmt"
	"strings"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
)

// SigningIntentType names the MAYAChain action a TSS signing request belongs to.
type SigningIntentType string

const (
	// SigningIntentTxOut authorizes a request only while the TxOutItem it names is
	// scheduled by MAYAChain for the same height and vault and is still unsigned.
	SigningIntentTxOut SigningIntentType = "txout"
	// SigningIntentEVMUnstuck authorizes a gas-only EVM replacement transaction
	// that cancels a stuck outbound. The original scheduled TxOutItem stays the
	// source of authority.
	SigningIntentEVMUnstuck SigningIntentType = "evm_unstuck"
	// SigningIntentUTXOConsolidation authorizes the local UTXO maintenance path
	// that folds many vault UTXOs back into the same Asgard vault.
	SigningIntentUTXOConsolidation SigningIntentType = "utxo_consolidation"
)

// consolidateMemo is the memo of a local UTXO consolidation (see
// mem.NewConsolidateMemo). It is repeated here so the TSS package does not
// depend on memo parsing.
const consolidateMemo = "consolidate"

// SigningIntent ties a raw TSS signing request to the MAYAChain action that is
// allowed to produce it.
//
// The intent proves that the action exists. It does not prove that the bytes
// handed to TSS encode that action, except for EVM unstuck, where the wrapper
// inspects the replacement transaction and binds its hash with WithMessageHash.
type SigningIntent struct {
	Type        SigningIntentType
	TxOut       stypes.TxOutItem
	Height      int64
	MessageHash []byte
}

// NewTxOutSigningIntent creates the authorization context for a normal outbound
// keysign. The height is the MAYAChain height of the /keysign batch that holds
// the item. It is kept separately because TxOutItem.Equals ignores height.
func NewTxOutSigningIntent(tx stypes.TxOutItem, height int64) SigningIntent {
	return SigningIntent{
		Type:   SigningIntentTxOut,
		TxOut:  tx,
		Height: height,
	}
}

// NewEVMUnstuckSigningIntent creates the authorization context for a gas-only
// replacement transaction that cancels an already scheduled EVM outbound.
func NewEVMUnstuckSigningIntent(tx stypes.TxOutItem, height int64) SigningIntent {
	return SigningIntent{
		Type:   SigningIntentEVMUnstuck,
		TxOut:  tx,
		Height: height,
	}
}

// NewUTXOConsolidationSigningIntent creates the authorization context for a
// local vault self-send that consolidates UTXOs.
func NewUTXOConsolidationSigningIntent(tx stypes.TxOutItem, height int64) SigningIntent {
	return SigningIntent{
		Type:   SigningIntentUTXOConsolidation,
		TxOut:  tx,
		Height: height,
	}
}

// NewUTXOSigningIntent selects the intent for a UTXO chain SignTx call: a local
// consolidation gets the consolidation intent, everything else must be a
// scheduled TxOut. MAYAChain never schedules an outbound with the consolidate
// memo, and the consolidation gate still checks the vault self-send itself.
func NewUTXOSigningIntent(tx stypes.TxOutItem, height int64) SigningIntent {
	if IsUTXOConsolidationTxOut(tx) {
		return NewUTXOConsolidationSigningIntent(tx, height)
	}
	return NewTxOutSigningIntent(tx, height)
}

// IsUTXOConsolidationTxOut reports whether the item is a local UTXO
// consolidation built by a chain client.
func IsUTXOConsolidationTxOut(tx stypes.TxOutItem) bool {
	return tx.Chain.IsUTXO() && strings.EqualFold(strings.TrimSpace(tx.Memo), consolidateMemo)
}

// WithMessageHash binds an already validated chain transaction to the exact raw
// message handed to TSS. EVM unstuck uses it: the wrapper inspects the
// replacement transaction before only its hash reaches RemoteSign.
func (i SigningIntent) WithMessageHash(msg []byte) SigningIntent {
	i.MessageHash = append([]byte(nil), msg...)
	return i
}

// UnauthorizedSignRequestError marks a signing request that was refused before it
// reached the local TSS server.
type UnauthorizedSignRequestError struct {
	Reason string
}

// Error returns a stable, grep-friendly message for blocked signing attempts.
func (e UnauthorizedSignRequestError) Error() string {
	return fmt.Sprintf("unauthorized TSS signing request: %s", e.Reason)
}

// SigningAuthorizationUnavailableError reports an unavailable lookup or
// interrupted signing admission. The request did not reach the local TSS
// server and can be retried.
type SigningAuthorizationUnavailableError struct {
	Err error
}

// Error returns the wrapped lookup failure.
func (e SigningAuthorizationUnavailableError) Error() string {
	return fmt.Sprintf("TSS signing authorization unavailable: %v", e.Err)
}

// Unwrap returns the lookup failure.
func (e SigningAuthorizationUnavailableError) Unwrap() error {
	return e.Err
}
