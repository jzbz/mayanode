package utxo

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/go-multierror"
	"github.com/rs/zerolog"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
)

// SignCheckpoint is used to checkpoint the built transaction before signing, for use in
// round 7 signing errors which must reuse the same inputs.
type SignCheckpoint struct {
	UnsignedTx        []byte           `json:"unsigned_tx"`
	IndividualAmounts map[string]int64 `json:"individual_amounts"`
}

func PostKeysignFailure(
	mayachainBridge mayaclient.MayachainBridge,
	tx stypes.TxOutItem,
	logger zerolog.Logger,
	thorchainHeight int64,
	utxoErr error,
) error {
	// PostKeysignFailure only once per SignTx, to not broadcast duplicate messages.
	keysignErrors := tss.KeysignErrors(utxoErr)
	if len(keysignErrors) > 0 {
		keysignError, ok := blameToPost(keysignErrors)
		if !ok {
			// TSS doesn't know which node to blame
			utxoErr = multierror.Append(utxoErr, fmt.Errorf("fail to sign UTXO"))
			return fmt.Errorf("fail to sign the message: %w", utxoErr)
		}

		// key sign error forward the keysign blame to thorchain
		txID, err := mayachainBridge.PostKeysignFailure(keysignError.Blame, thorchainHeight, tx.Memo, tx.Coins, tx.VaultPubKey)
		if err != nil {
			logger.Error().Err(err).Msg("fail to post keysign failure to thorchain")
			utxoErr = multierror.Append(utxoErr, fmt.Errorf("fail to post keysign failure to THORChain: %w", err))
			return fmt.Errorf("fail to sign the message: %w", utxoErr)
		}
		logger.Info().Str("tx_id", txID.String()).Str("round", keysignError.Blame.Round).Msgf("post keysign failure to thorchain")
	}
	return utxoErr
}

// blameToPost picks the one blame a failed UTXO SignTx posts, from the keysign
// errors of all its inputs. A terminal-round failure with blame nodes comes first:
// it is the only report MAYAChain counts towards freezing the vault, which stops
// the outbound from being signed again with other inputs. Otherwise any blame with
// nodes is posted. Ties break on the round and the sorted blame nodes, not on the
// order the keysigns finished in, so nodes that saw the same failures post the
// same report. It returns false when no error names a node to blame.
func blameToPost(keysignErrors []tss.KeysignError) (tss.KeysignError, bool) {
	var best tss.KeysignError
	bestRank := 0
	for _, ksErr := range keysignErrors {
		if len(ksErr.Blame.BlameNodes) == 0 {
			continue
		}
		rank := 1
		if ksErr.IsTerminalRound() {
			rank = 2
		}
		if rank > bestRank || (rank == bestRank && blameKey(ksErr) < blameKey(best)) {
			best, bestRank = ksErr, rank
		}
	}
	return best, bestRank > 0
}

func blameKey(ksErr tss.KeysignError) string {
	nodes := make([]string, 0, len(ksErr.Blame.BlameNodes))
	for _, node := range ksErr.Blame.BlameNodes {
		nodes = append(nodes, node.Pubkey)
	}
	sort.Strings(nodes)
	return ksErr.Blame.Round + "|" + strings.Join(nodes, ",")
}

// AllNotSelectedForKeysign reports whether every one of the inputs of a UTXO tx
// failed with ErrNotSelectedForKeysign, that is TSS returned no signature and no
// error (THORNode 5f2141c33e). err is the multierror of the per-input signing
// errors. The check is defensive: MAYA's KeySign does not return that today, as a
// node outside the keysign committee gets the committee's signature or a
// KeysignError.
//
// It only applies before a checkpoint exists: SignTx then returns no tx, no
// checkpoint and no error, and posts no blame. A retry from a checkpoint keeps
// the checkpoint and returns an error, because an earlier attempt may have
// produced signature shares of that tx, and dropping the checkpoint would let a
// later attempt build a different one. This is stricter than THORNode, whose
// SignTx stands down with or without a checkpoint. Any other error, or an input
// that signed, keeps the normal failure handling. Classify before
// PostKeysignFailure, which appends to the multierror in place.
func AllNotSelectedForKeysign(err error, inputs int) bool {
	var merr *multierror.Error
	if !errors.As(err, &merr) || inputs == 0 || len(merr.Errors) != inputs {
		return false
	}
	for _, item := range merr.Errors {
		if !errors.Is(item, tss.ErrNotSelectedForKeysign) {
			return false
		}
	}
	return true
}

// AllJoinPartyFailures reports whether every one of the inputs of a UTXO tx failed
// to form a keysign party (THORNode c69669e840). err is the multierror of the
// per-input signing errors. An input that signed, or that failed after the party
// formed, may have exposed a signature share, so any such input returns false.
// Classify before PostKeysignFailure, which appends to the multierror in place.
func AllJoinPartyFailures(err error, inputs int) bool {
	var merr *multierror.Error
	if !errors.As(err, &merr) || inputs == 0 || len(merr.Errors) != inputs {
		return false
	}
	for _, item := range merr.Errors {
		ksErr := tss.KeysignError{}
		if !errors.As(item, &ksErr) || !ksErr.IsJoinPartyFailure() {
			return false
		}
	}
	return true
}
