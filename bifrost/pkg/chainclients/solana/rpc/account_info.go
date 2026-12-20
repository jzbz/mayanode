package rpc

import (
	"errors"
	"fmt"
)

// AccountMeta is what getAccountInfo says about an account, without its data.
type AccountMeta struct {
	Exists     bool
	Executable bool
	Owner      string
	Lamports   uint64
}

// GetAccountMeta reads an account's existence, owner, executable flag and
// lamports at "confirmed" commitment, without its data (zero-length
// dataSlice). An account that does not exist is not an error.
func (s *SolRPC) GetAccountMeta(address string) (AccountMeta, error) {
	params := []interface{}{
		address,
		map[string]interface{}{
			"encoding":   "base64",
			"commitment": "confirmed",
			"dataSlice":  map[string]int{"offset": 0, "length": 0},
		},
	}
	var response struct {
		Result *struct {
			Value *struct {
				Owner      string `json:"owner"`
				Executable bool   `json:"executable"`
				Lamports   uint64 `json:"lamports"`
			} `json:"value"`
		} `json:"result"`
		Error *RPCError `json:"error"`
	}
	if err := s.post("getAccountInfo", params, &response); err != nil {
		return AccountMeta{}, fmt.Errorf("failed to call getAccountInfo: %w", err)
	}
	if err := rpcErr(response.Error); err != nil {
		return AccountMeta{}, fmt.Errorf("getAccountInfo: %w", err)
	}
	if response.Result == nil {
		return AccountMeta{}, errors.New("getAccountInfo: nil result")
	}
	v := response.Result.Value
	if v == nil {
		return AccountMeta{}, nil
	}
	return AccountMeta{Exists: true, Executable: v.Executable, Owner: v.Owner, Lamports: v.Lamports}, nil
}
