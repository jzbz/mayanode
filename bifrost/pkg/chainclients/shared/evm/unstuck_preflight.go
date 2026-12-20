package evm

import (
	"context"
	"errors"
	"fmt"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/constants"
)

// ErrKeepUnstuckPending tells the worker to retain a still-pending record
// when the schedule does not authorize cancellation.
var ErrKeepUnstuckPending = errors.New("keep pending outbound")

// EVMUnstuckIntent checks the schedule before either a local key or TSS signs
// a cancel. A schedule hash can belong to another attempt at the payout, so
// it cannot by itself retire the tracked transaction.
func EVMUnstuckIntent(ctx context.Context, bridge mayaclient.MayachainBridge, tx *stypes.TxOutItem, chain common.Chain, vault common.PubKey) (tss.SigningIntent, error) {
	if tx == nil || tx.Height <= 0 || tx.VaultPubKey.IsEmpty() {
		return tss.SigningIntent{}, fmt.Errorf("%w: missing original txout context", ErrKeepUnstuckPending)
	}
	if tx.Chain != chain || !chain.IsEVM() || !tx.VaultPubKey.Equals(vault) {
		return tss.SigningIntent{}, fmt.Errorf("%w: txout chain or vault mismatch", ErrKeepUnstuckPending)
	}

	ctx, cancel := context.WithTimeout(ctx, constants.MayachainBlockTime)
	defer cancel()
	keysign, err := bridge.GetKeysignWithContext(ctx, tx.Height, tx.VaultPubKey.String())
	if err != nil {
		return tss.SigningIntent{}, fmt.Errorf("fail to fetch scheduled keysign: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return tss.SigningIntent{}, fmt.Errorf("fail to fetch scheduled keysign: %w", err)
	}
	intent := tss.NewEVMUnstuckSigningIntent(*tx, tx.Height)
	if err = intent.CheckSchedule(keysign); err != nil {
		return tss.SigningIntent{}, fmt.Errorf("%w: %w", ErrKeepUnstuckPending, err)
	}
	return intent, nil
}
