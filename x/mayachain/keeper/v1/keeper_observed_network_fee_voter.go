package keeperv1

import (
	"fmt"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper/types"
)

func (k KVStore) setObservedNetworkFeeVoter(ctx cosmos.Context, key string, record ObservedNetworkFeeVoter) {
	store := ctx.KVStore(k.storeKey)
	buf := k.cdc.MustMarshal(&record)
	if buf == nil {
		store.Delete([]byte(key))
	} else {
		store.Set([]byte(key), buf)
	}
}

func (k KVStore) getObservedNetworkFeeVoter(ctx cosmos.Context, key string, record *ObservedNetworkFeeVoter) (bool, error) {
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

// SetObservedNetworkFeeVoter - save a observed network fee voter object
func (k KVStore) SetObservedNetworkFeeVoter(ctx cosmos.Context, networkFeeVoter ObservedNetworkFeeVoter) {
	k.setObservedNetworkFeeVoter(ctx, k.GetKey(ctx, prefixNetworkFeeVoter, networkFeeVoter.String()), networkFeeVoter)
}

// GetObservedNetworkFeeVoterIterator iterates fee voters for one chain, or all
// chains when chain is empty. The chain delimiter excludes similarly named chains.
func (k KVStore) GetObservedNetworkFeeVoterIterator(ctx cosmos.Context, chain common.Chain) cosmos.Iterator {
	if chain.IsEmpty() {
		return k.getIterator(ctx, prefixNetworkFeeVoter)
	}
	prefix := k.GetKey(ctx, prefixNetworkFeeVoter, chain.String()+"-")
	return k.getIterator(ctx, types.DbPrefix(prefix))
}

// GetObservedNetworkFeeVoter - gets information of an observed network fee voter
func (k KVStore) GetObservedNetworkFeeVoter(ctx cosmos.Context, height int64, chain common.Chain, rate int64) (ObservedNetworkFeeVoter, error) {
	record := NewObservedNetworkFeeVoter(height, chain)
	if rate > 0 {
		record.FeeRate = rate
	}
	_, err := k.getObservedNetworkFeeVoter(ctx, k.GetKey(ctx, prefixNetworkFeeVoter, record.String()), &record)
	return record, err
}
