package zcash

import (
	"encoding/json"
	"errors"
	"fmt"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	sharedtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/blame"
	"gitlab.com/mayachain/mayanode/common"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
)

type consolidationAttempt struct {
	TxOutItem  stypes.TxOutItem
	MayaHeight int64
	Checkpoint []byte
	SignedTx   []byte

	// Only the process creating the attempt can prove that its first signing
	// call never joined a party. This is deliberately absent from the journal:
	// after a crash, even an unsigned checkpoint may already have exposed shares.
	fresh bool
}

type consolidationAttemptStorage interface {
	GetConsolidationAttempt(string) ([]byte, error)
	SetConsolidationAttempt(string, []byte) error
	DeleteConsolidationAttempt(string) error
	DeletePendingTxUtxos(string, ...string) error
}

func loadConsolidationAttempt(store consolidationAttemptStorage, vault common.PubKey) (*consolidationAttempt, error) {
	body, err := store.GetConsolidationAttempt(vault.String())
	if err != nil || len(body) == 0 {
		return nil, err
	}
	var attempt consolidationAttempt
	if err = json.Unmarshal(body, &attempt); err != nil {
		return nil, fmt.Errorf("invalid saved ZEC consolidation: %w", err)
	}
	if !attempt.TxOutItem.VaultPubKey.Equals(vault) || !attempt.TxOutItem.Chain.Equals(common.ZECChain) ||
		attempt.MayaHeight <= 0 || attempt.TxOutItem.Coins.IsEmpty() || len(attempt.Checkpoint) == 0 {
		return nil, errors.New("incomplete or mismatched saved ZEC consolidation")
	}
	return &attempt, nil
}

func saveConsolidationAttempt(store consolidationAttemptStorage, attempt *consolidationAttempt) error {
	body, err := json.Marshal(attempt)
	if err != nil {
		return err
	}
	return store.SetConsolidationAttempt(attempt.TxOutItem.VaultPubKey.String(), body)
}

// resumeConsolidation must run under the vault lock before selecting new inputs.
// A saved or unreadable attempt blocks starting a replacement for this vault.
func (c *Client) resumeConsolidation(vault common.PubKey) (bool, error) {
	attempt, err := loadConsolidationAttempt(c.temporalStorage, vault)
	if err != nil {
		return true, err
	}
	if attempt == nil {
		return false, nil
	}
	return true, replayConsolidation(c.temporalStorage, attempt, c.SignTx, c.BroadcastTx)
}

// signAndBroadcastConsolidation must run under the vault lock. Persist the
// original seed before TSS, and signed bytes before the first broadcast.
func (c *Client) signAndBroadcastConsolidation(tx stypes.TxOutItem, state zecSigningState, utxos []rpc.Utxo) error {
	if existing, err := loadConsolidationAttempt(c.temporalStorage, tx.VaultPubKey); err != nil {
		return err
	} else if existing != nil {
		return errors.New("ZEC consolidation attempt already exists for vault")
	}
	if !tx.Chain.Equals(common.ZECChain) || tx.Coins.IsEmpty() || state.mayaHeight <= 0 {
		return errors.New("invalid new ZEC consolidation")
	}
	_, keys, lookupErr := c.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
	if lookupErr != nil {
		return lookupErr
	}
	if len(keys) != 0 {
		return errors.New("ZEC input reservation exists without checkpoint; refusing to replace an unknown consolidation")
	}
	_, checkpoint, buildErr := c.buildPtxWithInputs(tx, state, utxos)
	if len(checkpoint) == 0 {
		return errors.Join(errors.New("ZEC consolidation has no checkpoint"), buildErr)
	}
	attempt := &consolidationAttempt{TxOutItem: tx, MayaHeight: state.mayaHeight, Checkpoint: checkpoint, fresh: true}
	if err := saveConsolidationAttempt(c.temporalStorage, attempt); err != nil {
		return errors.Join(buildErr, fmt.Errorf("fail to persist ZEC consolidation before signing: %w", err))
	}
	if buildErr != nil {
		return buildErr
	}
	sign := func(tx stypes.TxOutItem, height int64) ([]byte, []byte, *stypes.TxInItem, error) {
		return c.signTx(tx, height, &state.version)
	}
	return replayConsolidation(c.temporalStorage, attempt, sign, c.BroadcastTx)
}

func replayConsolidation(
	store consolidationAttemptStorage,
	attempt *consolidationAttempt,
	signTx func(stypes.TxOutItem, int64) ([]byte, []byte, *stypes.TxInItem, error),
	broadcastTx func(stypes.TxOutItem, []byte) (string, error),
) error {
	tx := attempt.TxOutItem
	tx.Checkpoint = attempt.Checkpoint
	if len(attempt.SignedTx) == 0 {
		fresh := attempt.fresh
		attempt.fresh = false
		signed, checkpoint, _, signErr := signTx(tx, attempt.MayaHeight)
		var partyFailure *consolidationPartyFormationError
		if fresh && len(signed) == 0 && isSelfConsolidation(tx) && errors.As(signErr, &partyFailure) {
			// No local input joined a signing party on this first call. Other
			// peers may still have signed: this exception is restricted to a vault
			// paying itself, never an external payment. Conflicting inputs cannot
			// confirm twice; disjoint attempts only consolidate the same vault.
			// Release the reservation before the synchronous journal deletion: a
			// failed write or
			// crash at either step leaves a checkpoint that can safely be replayed.
			if err := store.DeletePendingTxUtxos(pendingReservationKey(tx)); err != nil {
				return errors.Join(signErr, fmt.Errorf("fail to release unstarted ZEC consolidation: %w", err))
			}
			return errors.Join(signErr, store.DeleteConsolidationAttempt(tx.VaultPubKey.String()))
		}
		if errors.Is(signErr, sharedtypes.ErrTxExpired) {
			return errors.Join(signErr, store.DeleteConsolidationAttempt(tx.VaultPubKey.String()))
		}
		if len(checkpoint) > 0 {
			attempt.Checkpoint = checkpoint
			tx.Checkpoint = checkpoint
		}
		if len(signed) > 0 {
			attempt.SignedTx = signed
		}
		if signErr == nil && len(signed) == 0 {
			// For this nonempty, checkpoint-backed outbound SignTx returns no
			// bytes on success only after reconciling a confirmed transaction.
			return store.DeleteConsolidationAttempt(tx.VaultPubKey.String())
		}
		if err := saveConsolidationAttempt(store, attempt); err != nil {
			return errors.Join(signErr, fmt.Errorf("fail to persist ZEC consolidation before broadcast: %w", err))
		}
		if signErr != nil {
			return signErr
		}
	}
	_, err := broadcastTx(tx, attempt.SignedTx)
	if err != nil && !errors.Is(err, sharedtypes.ErrTxExpired) {
		return err
	}
	return errors.Join(err, store.DeleteConsolidationAttempt(tx.VaultPubKey.String()))
}

// consolidationPartyFormationError is emitted only when every input failed
// before joining a TSS party. Ordinary outbound retries do not consume it.
// A nominal preterminal Round is insufficient: one batched input can have
// revealed shares while the shared blame record names another input's round.
type consolidationPartyFormationError struct{ error }

func (e *consolidationPartyFormationError) Unwrap() error { return e.error }

func isConsolidationPartyFormationFailure(err error) bool {
	switch e := err.(type) {
	case tss.KeysignError:
		return e.Blame.Round == "" && e.Blame.FailReason == blame.TssSyncFail
	case tss.UnauthorizedSignRequestError, tss.SigningAuthorizationUnavailableError:
		// The local signing gate stopped the input before it reached TSS.
		return true
	case interface{ WrappedErrors() []error }:
		return allConsolidationPartyFormationFailures(e.WrappedErrors())
	case interface{ Unwrap() []error }:
		return allConsolidationPartyFormationFailures(e.Unwrap())
	case interface{ Unwrap() error }:
		return isConsolidationPartyFormationFailure(e.Unwrap())
	default:
		return false
	}
}

func allConsolidationPartyFormationFailures(errs []error) bool {
	if len(errs) == 0 {
		return false
	}
	for _, err := range errs {
		if !isConsolidationPartyFormationFailure(err) {
			return false
		}
	}
	return true
}

func isSelfConsolidation(tx stypes.TxOutItem) bool {
	if !tx.Chain.Equals(common.ZECChain) || tx.Memo != mem.NewConsolidateMemo().String() {
		return false
	}
	address, err := tx.VaultPubKey.GetAddress(common.ZECChain)
	return err == nil && tx.ToAddress == address
}
