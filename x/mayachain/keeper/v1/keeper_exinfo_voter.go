package keeperv1

import (
	"fmt"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

func (k KVStore) setHaltChainExInfoVoter(ctx cosmos.Context, key string, record HaltChainExInfoVoter) {
	store := ctx.KVStore(k.storeKey)
	buf := k.cdc.MustMarshal(&record)
	if buf == nil {
		store.Delete([]byte(key))
	} else {
		store.Set([]byte(key), buf)
	}
}

func (k KVStore) getHaltChainExInfoVoter(ctx cosmos.Context, key string, record *HaltChainExInfoVoter) (bool, error) {
	store := ctx.KVStore(k.storeKey)
	if !store.Has([]byte(key)) {
		return false, nil
	}

	bz := store.Get([]byte(key))
	if err := k.cdc.Unmarshal(bz, record); err != nil {
		return true, dbError(ctx, fmt.Sprintf("Unmarshal kvstore: (%T) %s", record, key), err)
	}
	return true, nil
}

// SetHaltChainExInfoVoter - save a ExInfo voter object
func (k KVStore) SetHaltChainExInfoVoter(ctx cosmos.Context, exinfoVoter HaltChainExInfoVoter) {
	key := fmt.Sprintf("%d-%s-%s", exinfoVoter.ReasonID, exinfoVoter.Chain, exinfoVoter.ID)
	k.setHaltChainExInfoVoter(ctx, k.GetKey(ctx, prefixHaltChainExInfoVoter, key), exinfoVoter)
}

// GetHaltChainExInfoVoter - gets information of ExInfo voter
func (k KVStore) GetHaltChainExInfoVoter(ctx cosmos.Context, txID common.TxID, reasonID int64, chain common.Chain) (HaltChainExInfoVoter, error) {
	key := fmt.Sprintf("%d-%s-%s", reasonID, chain, txID)
	var exInfoVoter HaltChainExInfoVoter
	_, err := k.getHaltChainExInfoVoter(ctx, k.GetKey(ctx, prefixHaltChainExInfoVoter, key), &exInfoVoter)
	return exInfoVoter, err
}
