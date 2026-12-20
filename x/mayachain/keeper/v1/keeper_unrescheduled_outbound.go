package keeperv1

import (
	"fmt"
	"strconv"
	"strings"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// UnrescheduledOutbound is an unsigned TxOut item that outbound rescheduling left
// at its original height, identified by that height and its index in the TxArray.
type UnrescheduledOutbound struct {
	Height int64
	Index  int
	Item   TxOutItem
}

func (k KVStore) unrescheduledOutboundKey(ctx cosmos.Context, height int64, index int) string {
	return k.GetKey(ctx, prefixUnrescheduledOutbound, fmt.Sprintf("%d/%d", height, index))
}

// SetUnrescheduledOutbound records the unsigned TxOut item at (height, index) that
// outbound rescheduling left in place.
func (k KVStore) SetUnrescheduledOutbound(ctx cosmos.Context, height int64, index int, item TxOutItem) {
	store := ctx.KVStore(k.storeKey)
	record := TxOut{Height: height, TxArray: []TxOutItem{item}}
	store.Set([]byte(k.unrescheduledOutboundKey(ctx, height, index)), k.cdc.MustMarshal(&record))
}

// RemoveUnrescheduledOutbound drops the record for (height, index), if any.
func (k KVStore) RemoveUnrescheduledOutbound(ctx cosmos.Context, height int64, index int) {
	k.del(ctx, k.unrescheduledOutboundKey(ctx, height, index))
}

// decodeUnrescheduledOutbound decodes the record stored under key.
func (k KVStore) decodeUnrescheduledOutbound(key, value []byte) (UnrescheduledOutbound, error) {
	parts := strings.Split(string(key), "/")
	if len(parts) < 2 {
		return UnrescheduledOutbound{}, fmt.Errorf("malformed key")
	}
	index, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil {
		return UnrescheduledOutbound{}, fmt.Errorf("malformed key: %w", err)
	}
	var record TxOut
	if err = k.cdc.Unmarshal(value, &record); err != nil {
		return UnrescheduledOutbound{}, fmt.Errorf("fail to unmarshal record: %w", err)
	}
	if len(record.TxArray) != 1 {
		return UnrescheduledOutbound{}, fmt.Errorf("record holds %d items, expected 1", len(record.TxArray))
	}
	return UnrescheduledOutbound{
		Height: record.Height,
		Index:  index,
		Item:   record.TxArray[0],
	}, nil
}

// listUnrescheduledOutbounds returns every decodable record in store key order
// in one pass. A record that cannot be decoded is skipped and logged, so one bad
// record does not stop solvency accounting or pruning; with removeMalformed it is
// also deleted, and the number deleted is returned.
func (k KVStore) listUnrescheduledOutbounds(ctx cosmos.Context, removeMalformed bool) ([]UnrescheduledOutbound, int) {
	iter := k.getIterator(ctx, prefixUnrescheduledOutbound)
	var result []UnrescheduledOutbound
	var malformed []string
	for ; iter.Valid(); iter.Next() {
		rec, err := k.decodeUnrescheduledOutbound(iter.Key(), iter.Value())
		if err != nil {
			ctx.Logger().Error("skipping malformed unrescheduled outbound record", "key", string(iter.Key()), "error", err)
			if removeMalformed {
				malformed = append(malformed, string(iter.Key()))
			}
			continue
		}
		result = append(result, rec)
	}
	iter.Close()
	for _, key := range malformed {
		k.del(ctx, key)
	}
	return result, len(malformed)
}

// GetUnrescheduledOutbounds returns every decodable record in store key order,
// skipping (and logging) undecodable ones. It is read-only, so solvency
// accounting and queries can use it.
func (k KVStore) GetUnrescheduledOutbounds(ctx cosmos.Context) []UnrescheduledOutbound {
	result, _ := k.listUnrescheduledOutbounds(ctx, false)
	return result
}

// PruneMalformedUnrescheduledOutbounds returns what GetUnrescheduledOutbounds
// returns, and in the same pass deletes every undecodable record, returning how
// many it deleted. It writes state: EndBlock pruning only.
func (k KVStore) PruneMalformedUnrescheduledOutbounds(ctx cosmos.Context) ([]UnrescheduledOutbound, int) {
	return k.listUnrescheduledOutbounds(ctx, true)
}

// SetLackSigningHeight records the last TxOut height LackSigning processed.
func (k KVStore) SetLackSigningHeight(ctx cosmos.Context, height int64) {
	k.setInt64(ctx, k.GetKey(ctx, prefixLackSigningHeight, ""), height)
}

// GetLackSigningHeight returns the last TxOut height LackSigning processed, and
// false if none was recorded yet.
func (k KVStore) GetLackSigningHeight(ctx cosmos.Context) (int64, bool) {
	var height int64
	found, err := k.getInt64(ctx, k.GetKey(ctx, prefixLackSigningHeight, ""), &height)
	if err != nil || !found {
		return 0, false
	}
	return height, true
}
