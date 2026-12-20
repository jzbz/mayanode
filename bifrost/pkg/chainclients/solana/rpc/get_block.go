package rpc

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Response struct for getBlock
type GetBlockResponse struct {
	Jsonrpc string          `json:"jsonrpc"`
	Id      int             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *RPCError       `json:"error"`
}

// BlockResult is the getBlock response data.
type BlockResult struct {
	Blockhash         string               `json:"blockhash"`
	PreviousBlockhash string               `json:"previousBlockhash"`
	ParentSlot        uint64               `json:"parentSlot"`
	BlockHeight       *uint64              `json:"blockHeight"`
	Transactions      []*TransactionResult `json:"transactions"`
}

// errSlotSkipped is the JSON-RPC code Agave returns for a skipped slot.
const errSlotSkippedCode = -32007

func (s *SolRPC) getBlock(slot uint64, details string) (*BlockResult, error) {
	params := []interface{}{
		slot,
		map[string]interface{}{
			"encoding":                       "json",
			"transactionDetails":             details,
			"rewards":                        false,
			"commitment":                     "finalized",
			"maxSupportedTransactionVersion": maxSupportedTransactionVersion,
		},
	}

	var response GetBlockResponse
	if err := s.post("getBlock", params, &response); err != nil {
		return nil, fmt.Errorf("failed to call getBlock: %w", err)
	}
	if err := rpcErr(response.Error); err != nil {
		return nil, fmt.Errorf("getBlock %d: %w", slot, err)
	}
	if len(response.Result) == 0 || string(response.Result) == "null" {
		return nil, nil
	}
	var result BlockResult
	if err := json.Unmarshal(response.Result, &result); err != nil {
		return nil, fmt.Errorf("failed to decode getBlock result: %w", err)
	}
	return &result, nil
}

// GetBlock returns a finalized block with its transactions, or (nil, nil) when
// the slot was skipped or holds a transaction of an unsupported version (the
// block cannot be decoded, so it is not sampled). Used only for fee sampling.
func (s *SolRPC) GetBlock(slot uint64) (*BlockResult, error) {
	block, err := s.getBlock(slot, "full")
	if err != nil {
		var re *RPCError
		if errors.As(err, &re) && re.Code == errSlotSkippedCode {
			return nil, nil
		}
		if IsUnsupportedTransactionVersion(err) {
			s.logger.Warn().Err(err).Uint64("slot", slot).Msg("block holds a transaction of an unsupported version, not sampled")
			return nil, nil
		}
		return nil, err
	}
	return block, nil
}

// BlockAnchor is the blockhash and block height of a finalized slot.
type BlockAnchor struct {
	Blockhash   string
	BlockHeight uint64
}

// GetBlockAnchor returns the blockhash and block height of a finalized slot,
// without its transactions. A skipped or missing slot is an error: callers only
// ask for slots from a finalized getBlocks listing.
func (s *SolRPC) GetBlockAnchor(slot uint64) (BlockAnchor, error) {
	block, err := s.getBlock(slot, "none")
	if err != nil {
		return BlockAnchor{}, err
	}
	if block == nil {
		return BlockAnchor{}, fmt.Errorf("getBlock %d: null block", slot)
	}
	if block.Blockhash == "" || block.BlockHeight == nil {
		return BlockAnchor{}, fmt.Errorf("getBlock %d: missing blockhash or block height", slot)
	}
	return BlockAnchor{Blockhash: block.Blockhash, BlockHeight: *block.BlockHeight}, nil
}

// GetBlockHeights returns the finalized (confirmed-block) slots in a range.
func (s *SolRPC) GetBlockHeights(startSlot, endSlot uint64) ([]uint64, error) {
	params := []interface{}{
		startSlot,
		endSlot,
		map[string]interface{}{"commitment": "finalized"},
	}

	var response struct {
		Result []uint64  `json:"result"`
		Error  *RPCError `json:"error"`
	}
	if err := s.post("getBlocks", params, &response); err != nil {
		return nil, fmt.Errorf("failed to call getBlocks: %w", err)
	}
	if err := rpcErr(response.Error); err != nil {
		return nil, fmt.Errorf("getBlocks: %w", err)
	}
	return response.Result, nil
}

// GetFirstAvailableBlock returns the lowest slot the node has not purged from
// its ledger (its retained-history floor).
func (s *SolRPC) GetFirstAvailableBlock() (uint64, error) {
	var response struct {
		Result *uint64   `json:"result"`
		Error  *RPCError `json:"error"`
	}
	if err := s.post("getFirstAvailableBlock", []interface{}{}, &response); err != nil {
		return 0, fmt.Errorf("failed to call getFirstAvailableBlock: %w", err)
	}
	if err := rpcErr(response.Error); err != nil {
		return 0, fmt.Errorf("getFirstAvailableBlock: %w", err)
	}
	if response.Result == nil {
		return 0, errors.New("getFirstAvailableBlock: nil result")
	}
	return *response.Result, nil
}

// GetBlockHeight returns the block height (not the slot) at "finalized".
func (s *SolRPC) GetBlockHeight() (uint64, error) {
	params := []interface{}{map[string]interface{}{"commitment": "finalized"}}
	var response struct {
		Result *uint64   `json:"result"`
		Error  *RPCError `json:"error"`
	}
	if err := s.post("getBlockHeight", params, &response); err != nil {
		return 0, fmt.Errorf("failed to call getBlockHeight: %w", err)
	}
	if err := rpcErr(response.Error); err != nil {
		return 0, fmt.Errorf("getBlockHeight: %w", err)
	}
	if response.Result == nil {
		return 0, errors.New("getBlockHeight: nil result")
	}
	return *response.Result, nil
}
