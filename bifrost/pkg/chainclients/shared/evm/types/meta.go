package types

import (
	"sort"

	"github.com/ethereum/go-ethereum/core/types"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
)

type SignedTxItem struct {
	Hash        string            `json:"hash,omitempty"`
	Height      int64             `json:"height,omitempty"`
	VaultPubKey string            `json:"vault_pub_key,omitempty"`
	TxOutItem   *stypes.TxOutItem `json:"tx_out_item,omitempty"`
}

// String implement fmt.Stringer
func (st SignedTxItem) String() string {
	return st.Hash
}

// BlockMeta is a structure to store the blocks bifrost scanned
type BlockMeta struct {
	PreviousHash string            `json:"previous_hash"`
	Height       int64             `json:"height"`
	BlockHash    string            `json:"block_hash"`
	Transactions []TransactionMeta `json:"transactions"`
}

// TransactionMeta transaction meta data
type TransactionMeta struct {
	Hash        string `json:"hash"`
	BlockHeight int64  `json:"block_height"`
}

// PendingRescan holds the heights of the blocks a reorg replaced. They are stored
// before the new block hashes, which hide the reorg from later blocks, and are
// rescanned by every block until one delivers their observations; DeliveredAt is
// that block's height. They are cleared once a higher block is scanned, as the block
// scanner queued the delivering block's observations before asking for it.
type PendingRescan struct {
	Heights     []int64 `json:"heights"`
	DeliveredAt int64   `json:"delivered_at"`
}

// Add adds heights not pending yet; they are not delivered yet.
func (p *PendingRescan) Add(heights ...int64) {
	for _, height := range heights {
		found := false
		for _, pending := range p.Heights {
			if pending == height {
				found = true
				break
			}
		}
		if !found {
			p.Heights = append(p.Heights, height)
			p.DeliveredAt = 0
		}
	}
	sort.Slice(p.Heights, func(i, j int) bool { return p.Heights[i] < p.Heights[j] })
}

// TokenMeta is a struct to store token meta data
type TokenMeta struct {
	Symbol  string `json:"symbol"`
	Address string `json:"address"`
	Decimal uint64 `json:"decimal"` // Decimal means the number of decimals https://docs.openzeppelin.com/contracts/3.x/api/token/erc20#ERC20-decimals--
}

// NewBlockMeta create a new instance of BlockMeta
func NewBlockMeta(block *types.Header, txIn stypes.TxIn) *BlockMeta {
	// record every observed tx at scan time, so a reorg before the observation
	// is sent to MAYAChain can still detect dropped txs and emit errata
	txsMeta := make([]TransactionMeta, 0, len(txIn.TxArray))
	for _, tx := range txIn.TxArray {
		if tx == nil {
			continue
		}
		txsMeta = append(txsMeta, TransactionMeta{
			Hash:        tx.Tx,
			BlockHeight: block.Number.Int64(),
		})
	}
	return &BlockMeta{
		PreviousHash: block.ParentHash.Hex(),
		Height:       block.Number.Int64(),
		BlockHash:    block.Hash().Hex(),
		Transactions: txsMeta,
	}
}

// NewTokenMeta create a new instance of TokenMeta
func NewTokenMeta(symbol, address string, decimal uint64) TokenMeta {
	return TokenMeta{
		Symbol:  symbol,
		Address: address,
		Decimal: decimal,
	}
}

// IsEmpty return true when both symbol and address are empty
func (tm TokenMeta) IsEmpty() bool {
	return tm.Symbol == "" && tm.Address == ""
}
