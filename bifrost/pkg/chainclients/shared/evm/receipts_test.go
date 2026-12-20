package evm

import (
	"errors"
	"fmt"
	"math/big"

	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	. "gopkg.in/check.v1"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/common"
)

type ReceiptsSuite struct{}

var _ = Suite(&ReceiptsSuite{})

func receiptTestBlock(n int64, count int) *etypes.Block {
	to := ecommon.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da")
	txs := make([]*etypes.Transaction, 0, count)
	for i := 0; i < count; i++ {
		txs = append(txs, etypes.NewTransaction(uint64(i), to, big.NewInt(1), 21000, big.NewInt(1), nil))
	}
	return etypes.NewBlockWithHeader(&etypes.Header{Number: big.NewInt(n)}).WithBody(etypes.Body{Transactions: txs})
}

func receiptFor(block *etypes.Block, tx *etypes.Transaction) *etypes.Receipt {
	return &etypes.Receipt{TxHash: tx.Hash(), BlockHash: block.Hash(), BlockNumber: new(big.Int).Set(block.Number()), Status: 1}
}

func (s *ReceiptsSuite) TestCheckReceipt(c *C) {
	block := receiptTestBlock(100, 2)
	tx := block.Transactions()[0]
	c.Check(CheckReceipt(common.ETHChain, block, tx, receiptFor(block, tx)), IsNil)

	otherFork := receiptFor(block, tx)
	otherFork.BlockHash = ecommon.HexToHash("0xdead")
	for _, bad := range []*etypes.Receipt{
		nil,
		{}, // an rpc "null" leaves a zero receipt behind
		receiptFor(block, block.Transactions()[1]),                                           // another tx's receipt
		{TxHash: tx.Hash(), BlockHash: block.Hash(), BlockNumber: big.NewInt(99), Status: 1}, // reorged
		{TxHash: tx.Hash(), BlockHash: block.Hash(), Status: 1},                              // no block number
		otherFork, // same tx and height, block of another fork
	} {
		err := CheckReceipt(common.ETHChain, block, tx, bad)
		c.Check(errors.Is(err, ErrRetryBlock), Equals, true, Commentf("%+v", bad))
		c.Check(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%+v", bad))
	}

	// the hash recomputed for an AVAX block is not the chain's hash, so it is not
	// compared; tx hash and height still are
	c.Check(CheckReceipt(common.AVAXChain, block, tx, otherFork), IsNil)
	err := CheckReceipt(common.AVAXChain, block, tx, &etypes.Receipt{TxHash: tx.Hash(), BlockNumber: big.NewInt(99), Status: 1})
	c.Check(errors.Is(err, ErrRetryBlock), Equals, true)
}

// TestRetryBlockIsRetryableBlockScan: a block retry raised by the EVM scanners used
// to reach the block scanner's generic error branch (error log, unbounded backoff);
// it now takes the retryable branch, as wrapped by FetchTxs, and keeps its own
// identity (MR !885 review).
func (s *ReceiptsSuite) TestRetryBlockIsRetryableBlockScan(c *C) {
	err := fmt.Errorf("failed to process block: %d, err:%w", 10, RetryBlockError("no receipt for tx %s", "0x01"))
	c.Check(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%s", err))
	c.Check(errors.Is(err, ErrRetryBlock), Equals, true)
	c.Check(errors.Is(fmt.Errorf("prevout: %w", btypes.ErrRetryableBlockScan), ErrRetryBlock), Equals, false)
}

func (s *ReceiptsSuite) TestMatchBlockReceipts(c *C) {
	block := receiptTestBlock(7, 3)
	txs := block.Transactions()
	all := []*etypes.Receipt{receiptFor(block, txs[2]), receiptFor(block, txs[0]), receiptFor(block, txs[1])}
	byHash, err := MatchBlockReceipts(common.ETHChain, block, all)
	c.Assert(err, IsNil)
	c.Check(byHash, HasLen, 3)
	c.Check(byHash[txs[1].Hash()], Equals, all[2])

	// truncated response: missed deposits before, a retried block now
	_, err = MatchBlockReceipts(common.ETHChain, block, all[:2])
	c.Check(errors.Is(err, ErrRetryBlock), Equals, true)
	// right count, but one tx has no receipt (duplicate of another)
	_, err = MatchBlockReceipts(common.ETHChain, block, []*etypes.Receipt{all[0], all[1], all[1]})
	c.Check(errors.Is(err, ErrRetryBlock), Equals, true)
	// right count, foreign receipt
	foreign := receiptTestBlock(8, 1)
	_, err = MatchBlockReceipts(common.ETHChain, block, []*etypes.Receipt{all[0], all[1], receiptFor(foreign, foreign.Transactions()[0])})
	c.Check(errors.Is(err, ErrRetryBlock), Equals, true)
	// right count, receipt of the same tx at the same height in another fork
	otherFork := receiptFor(block, txs[1])
	otherFork.BlockHash = ecommon.HexToHash("0xdead")
	_, err = MatchBlockReceipts(common.ETHChain, block, []*etypes.Receipt{all[0], otherFork, all[1]})
	c.Check(errors.Is(err, ErrRetryBlock), Equals, true)
	// nil element
	_, err = MatchBlockReceipts(common.ETHChain, block, []*etypes.Receipt{all[0], all[1], nil})
	c.Check(errors.Is(err, ErrRetryBlock), Equals, true)
	// empty block, empty response
	byHash, err = MatchBlockReceipts(common.ETHChain, receiptTestBlock(9, 0), nil)
	c.Assert(err, IsNil)
	c.Check(byHash, HasLen, 0)
}
