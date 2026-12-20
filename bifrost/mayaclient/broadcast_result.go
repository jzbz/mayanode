package mayaclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"gitlab.com/mayachain/mayanode/common"
)

// TxByHashEndpoint is the Cosmos SDK query of a committed tx by its hash. It
// is served from MAYANode's tx index.
const TxByHashEndpoint = "/cosmos/tx/v1beta1/txs/%s"

// ErrTxNotCommitted is returned by GetCommittedTx for a tx that is in no block,
// either because it is still in the mempool or because it was dropped.
var ErrTxNotCommitted = errors.New("tx not committed")

// CommittedTx is the result of a MAYAChain tx that is in a block.
type CommittedTx struct {
	Height int64
	// Code is the DeliverTx code; 0 means every message of the tx was applied.
	Code   uint32
	RawLog string
}

// GetCommittedTx returns the result of the MAYAChain tx with the given hash,
// as returned by Broadcast. A tx that is in no block yet returns
// ErrTxNotCommitted. Any other failure, such as MAYANode not indexing txs,
// returns a different error, so a caller cannot take it for a dropped tx.
func (b *mayachainBridge) GetCommittedTx(txHash common.TxID) (CommittedTx, error) {
	buf, status, err := b.getUncached(b.getMayaChainURL(fmt.Sprintf(TxByHashEndpoint, txHash)))
	if status == http.StatusNotFound && isGRPCNotFound(buf) {
		return CommittedTx{}, ErrTxNotCommitted
	}
	if err != nil {
		return CommittedTx{}, fmt.Errorf("fail to get tx %s: %w", txHash, err)
	}
	var resp struct {
		TxResponse *struct {
			Height int64  `json:"height,string"`
			Code   uint32 `json:"code"`
			RawLog string `json:"raw_log"`
		} `json:"tx_response"`
	}
	if err := json.Unmarshal(buf, &resp); err != nil {
		return CommittedTx{}, fmt.Errorf("fail to unmarshal tx %s: %w", txHash, err)
	}
	if resp.TxResponse == nil || resp.TxResponse.Height <= 0 {
		return CommittedTx{}, fmt.Errorf("tx %s: response without a block height", txHash)
	}
	return CommittedTx{Height: resp.TxResponse.Height, Code: resp.TxResponse.Code, RawLog: resp.TxResponse.RawLog}, nil
}

// grpcCodeNotFound is the gRPC status code NotFound, which the gRPC gateway
// answers for a hash the tx index does not have.
const grpcCodeNotFound = 5

// isGRPCNotFound reports whether a 404 body is the gRPC gateway's NotFound
// status, and not a 404 of a route MAYANode does not serve or a failed request.
func isGRPCNotFound(body []byte) bool {
	var status struct {
		Code *int `json:"code"`
	}
	if err := json.Unmarshal(body, &status); err != nil || status.Code == nil {
		return false
	}
	return *status.Code == grpcCodeNotFound
}
