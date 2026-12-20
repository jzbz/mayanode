package keeperv1

import (
	"fmt"
	"math"
	"strings"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// AffiliateLiquidityFee is one entry of the per-block REVSHARE accumulator:
// the swap liquidity fees (in CACAO) attributed to a MAYAName this block.
type AffiliateLiquidityFee struct {
	MAYAName string
	Fee      cosmos.Uint
}

// AddAffiliateLiquidityFee adds a swap liquidity fee (in CACAO) to the
// MAYAName's entry in the per-block REVSHARE accumulator. The swap path calls
// it when the first memo affiliate is an existing MAYAName; the network
// manager pays REVSHARE from the accumulator and clears it at end of block.
func (k KVStore) AddAffiliateLiquidityFee(ctx cosmos.Context, mayaname string, fee cosmos.Uint) error {
	if fee.IsZero() {
		return nil
	}
	if !fee.BigInt().IsUint64() {
		return fmt.Errorf("affiliate liquidity fee for %s overflows uint64: %s", mayaname, fee)
	}
	feeU64 := fee.Uint64()
	key := k.GetKey(ctx, prefixAffiliateLiquidityFee, mayaname)
	var current uint64
	if _, err := k.getUint64(ctx, key, &current); err != nil {
		return err
	}
	if current > math.MaxUint64-feeU64 {
		return fmt.Errorf("affiliate liquidity fee accumulator overflow for %s: current=%d fee=%d", mayaname, current, feeU64)
	}
	k.setUint64(ctx, key, current+feeU64)
	return nil
}

// GetAffiliateLiquidityFees returns every accumulator entry in store order,
// which sorts by the upper-cased key. MAYANames are returned lower-cased, the
// form the affiliate collectors use. An entry that fails to decode is logged
// and skipped, so one bad entry does not drop the others' attribution.
func (k KVStore) GetAffiliateLiquidityFees(ctx cosmos.Context) []AffiliateLiquidityFee {
	out := []AffiliateLiquidityFee{}
	iter := k.getIterator(ctx, prefixAffiliateLiquidityFee)
	defer iter.Close()
	keyPrefix := string(prefixAffiliateLiquidityFee) + "/"
	for ; iter.Valid(); iter.Next() {
		name := strings.ToLower(strings.TrimPrefix(string(iter.Key()), keyPrefix))
		var value ProtoUint64
		if err := k.cdc.Unmarshal(iter.Value(), &value); err != nil {
			ctx.Logger().Error("fail to decode affiliate liquidity fee entry, skipping", "mayaname", name, "error", err)
			continue
		}
		out = append(out, AffiliateLiquidityFee{
			MAYAName: name,
			Fee:      cosmos.NewUint(value.GetValue()),
		})
	}
	return out
}

// DeleteAffiliateLiquidityFees removes every accumulator entry.
func (k KVStore) DeleteAffiliateLiquidityFees(ctx cosmos.Context) {
	iter := k.getIterator(ctx, prefixAffiliateLiquidityFee)
	var keys [][]byte
	for ; iter.Valid(); iter.Next() {
		keys = append(keys, append([]byte(nil), iter.Key()...))
	}
	iter.Close()
	store := ctx.KVStore(k.storeKey)
	for _, key := range keys {
		store.Delete(key)
	}
}
