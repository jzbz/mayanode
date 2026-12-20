package mayaclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
)

var ErrNotFound = fmt.Errorf("not found")

type QueryKeysign struct {
	Keysign   types.TxOut `json:"keysign"`
	Signature string      `json:"signature"`
}

// GetKeysign retrieves txout from this block height from thorchain
func (b *mayachainBridge) GetKeysign(blockHeight int64, pk string) (types.TxOut, error) {
	return b.GetKeysignWithContext(context.Background(), blockHeight, pk)
}

// GetKeysignWithContext allows the caller to cancel the schedule lookup and retries.
func (b *mayachainBridge) GetKeysignWithContext(ctx context.Context, blockHeight int64, pk string) (types.TxOut, error) {
	path := fmt.Sprintf("%s/%d/%s", KeysignEndpoint, blockHeight, pk)
	body, status, err := b.getWithContext(ctx, b.getMayaChainURL(path))
	if err != nil {
		if ctx.Err() != nil {
			return types.TxOut{}, ctx.Err()
		}
		if status == http.StatusNotFound {
			return types.TxOut{}, btypes.ErrUnavailableBlock
		}
		return types.TxOut{}, fmt.Errorf("failed to get tx from a block height: %w", err)
	}
	var query QueryKeysign
	if err = json.Unmarshal(body, &query); err != nil {
		return types.TxOut{}, fmt.Errorf("failed to unmarshal TxOut: %w", err)
	}
	// there is no txout item , thus no need to validate signature either
	if len(query.Keysign.TxArray) == 0 {
		return query.Keysign, nil
	}
	if query.Signature == "" {
		return types.TxOut{}, errors.New("invalid keysign signature: empty")
	}
	buf, err := json.Marshal(query.Keysign)
	if err != nil {
		return types.TxOut{}, fmt.Errorf("fail to marshal keysign block to json: %w", err)
	}
	pubKey := b.keys.GetSignerInfo().GetPubKey()
	s, err := base64.StdEncoding.DecodeString(query.Signature)
	if err != nil {
		return types.TxOut{}, errors.New("invalid keysign signature: cannot decode signature")
	}
	if !pubKey.VerifySignature(buf, s) {
		return types.TxOut{}, errors.New("invalid keysign signature: bad signature")
	}

	// ensure the block height received is the one requested. Without this
	// check, an attacker could use a replay attack to steal funds
	if query.Keysign.Height != blockHeight {
		return types.TxOut{}, fmt.Errorf("invalid keysign: block height mismatch (%d vs %d)", query.Keysign.Height, blockHeight)
	}

	return query.Keysign, nil
}
