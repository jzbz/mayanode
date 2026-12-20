package evm

import (
	"fmt"

	evmtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm/types"
)

// BlockMetaAccessor define methods need to access block meta storage
type BlockMetaAccessor interface {
	GetBlockMetas() ([]*evmtypes.BlockMeta, error)
	GetBlockMeta(height int64) (*evmtypes.BlockMeta, error)
	SaveBlockMeta(height int64, block *evmtypes.BlockMeta) error
	PruneBlockMeta(height int64) error
	AddSignedTxItem(item evmtypes.SignedTxItem) error
	RemoveSignedTxItem(hash string) error
	GetSignedTxItems() ([]evmtypes.SignedTxItem, error)
	GetPendingRescan() (*evmtypes.PendingRescan, error)
	SavePendingRescan(pending *evmtypes.PendingRescan) error
}

// LoadPendingRescan returns the pending rescans for a scan of height, first
// clearing those a lower block delivered: the block scanner queued that block's
// observations before asking for height.
func LoadPendingRescan(accessor BlockMetaAccessor, height int64) (*evmtypes.PendingRescan, error) {
	pending, err := accessor.GetPendingRescan()
	if err != nil {
		return nil, fmt.Errorf("fail to get pending rescans: %w", err)
	}
	if pending.DeliveredAt > 0 && height > pending.DeliveredAt {
		pending = &evmtypes.PendingRescan{}
		if err = accessor.SavePendingRescan(pending); err != nil {
			return nil, fmt.Errorf("fail to clear delivered rescans: %w", err)
		}
	}
	return pending, nil
}

// MarkRescanDelivered records that the block at height delivered the observations of
// pending (a no-op when nothing is pending), so a higher block clears them while a
// retry or a re-fetch of this block delivers them again.
func MarkRescanDelivered(accessor BlockMetaAccessor, pending *evmtypes.PendingRescan, height int64) error {
	if pending == nil || len(pending.Heights) == 0 || pending.DeliveredAt == height {
		return nil
	}
	pending.DeliveredAt = height
	if err := accessor.SavePendingRescan(pending); err != nil {
		return fmt.Errorf("fail to mark rescans delivered at %d: %w", height, err)
	}
	return nil
}
