package evm

import (
	"math/big"
	"strings"

	etypes "github.com/ethereum/go-ethereum/core/types"
	ecrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/rs/zerolog/log"
	. "gopkg.in/check.v1"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/common"
)

type FinalityCheckSuite struct{}

var _ = Suite(&FinalityCheckSuite{})

func observedItem(tx *etypes.Transaction, height int64) stypes.TxInItem {
	return stypes.TxInItem{Tx: strings.TrimPrefix(tx.Hash().Hex(), "0x"), BlockHeight: height}
}

// scanned is the observation the scanner makes of tx, mined at height on the
// current chain.
func (f *reorgFixture) scanned(c *C, tx *etypes.Transaction, height int64) stypes.TxInItem {
	item, err := f.scanner.getTxInItem(tx)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	item.BlockHeight = height
	return *item
}

// TestBSCReplacedDepositNotFinalised: a BSC deposit observed at height 5 is reorged
// out and replaced, with the same nonce, before the scanner sees the reorg. The
// finalized tag reaching height 5 used to finalise it anyway; the observer's check
// now drops it, while the replacement in the canonical block 5 is confirmed.
func (s *FinalityCheckSuite) TestBSCReplacedDepositNotFinalised(c *C) {
	f := newBSCReorgFixture(c)
	defer f.chain.Close()
	client := &EVMClient{
		logger:     log.Logger,
		finality:   &finalityTracker{policy: defaultConfirmationPolicies[f.cfg.ChainID]},
		evmScanner: f.scanner,
	}
	c.Assert(client.finality.policy.mode, Equals, finalityFinalized)

	original := f.deposit(c)
	f.chain.SetBlock(6, 0, original)
	observed := f.scanned(c, original, 6)
	c.Check(client.CheckObservationFinality(observed, 3), Equals, reorg.TxStatusConfirmed)

	// same nonce, another amount: the original can never be mined again
	f.nonce--
	replacement, err := etypes.SignNewTx(f.user, f.signer, &etypes.LegacyTx{
		Nonce: f.nonce, To: &f.vault, Value: big.NewInt(2e18), Gas: 21000, GasPrice: big.NewInt(30e9),
	})
	c.Assert(err, IsNil)
	f.nonce++
	f.chain.SetBlock(6, 1, replacement)

	c.Check(client.CheckObservationFinality(observed, 3), Equals, reorg.TxStatusErrata)
	c.Check(client.CheckObservationFinality(f.scanned(c, replacement, 6), 3), Equals, reorg.TxStatusConfirmed)
}

// TestCheckObservationFinalityCases: the outcomes the observer acts on.
func (s *FinalityCheckSuite) TestCheckObservationFinalityCases(c *C) {
	f := newBSCReorgFixture(c)
	defer f.chain.Close()
	original := f.deposit(c)
	f.chain.SetBlock(6, 0, original)
	observed := f.scanned(c, original, 6)

	// re-mined one block later: errata, the scanner observes it at its new height
	f.chain.SetBlock(6, 1)
	f.chain.SetBlock(7, 1, original)
	c.Check(f.scanner.checkObservationFinality(observed), Equals, reorg.TxStatusErrata)
	atSeven := observed
	atSeven.BlockHeight = 7
	c.Check(f.scanner.checkObservationFinality(atSeven), Equals, reorg.TxStatusConfirmed)

	// a node behind the observed block doesn't know the tx yet: hold
	unknown := f.deposit(c)
	c.Check(f.scanner.checkObservationFinality(observedItem(unknown, 99)), Equals, reorg.TxStatusUnknown)
	// the node has the block and not the tx: dropped
	c.Check(f.scanner.checkObservationFinality(observedItem(unknown, 6)), Equals, reorg.TxStatusErrata)

	// a failing receipt lookup holds the observation
	f.chain.FailReceipts(7, 1)
	c.Check(f.scanner.checkObservationFinality(atSeven), Equals, reorg.TxStatusUnknown)
}

// TestSameHeightReexecution: a tx re-mined at the same height on another fork can
// execute differently there. Only an observation the canonical execution still
// gives is confirmed: a deposit that now reverts moved nothing, and a vault spend
// that now fails paid nothing. A failed vault outbound is observed as its gas spend
// on both forks, so it stays confirmed.
func (s *FinalityCheckSuite) TestSameHeightReexecution(c *C) {
	f := newBSCReorgFixture(c)
	defer f.chain.Close()

	// a deposit that reverts on the replacement block 6
	deposit := f.deposit(c)
	f.chain.SetBlock(6, 0, deposit)
	observed := f.scanned(c, deposit, 6)
	c.Check(f.scanner.checkObservationFinality(observed), Equals, reorg.TxStatusConfirmed)
	f.chain.Revert(deposit.Hash(), true)
	f.chain.SetBlock(6, 1, deposit)
	c.Check(f.scanner.checkObservationFinality(observed), Equals, reorg.TxStatusErrata)

	// a vault spend that fails on the replacement block 7
	spend := f.vaultSpend(c, 0)
	f.chain.SetBlock(7, 0, spend)
	observed = f.scanned(c, spend, 7)
	c.Check(observed.Coins[0].Amount.Uint64() > 1, Equals, true)
	c.Check(f.scanner.checkObservationFinality(observed), Equals, reorg.TxStatusConfirmed)
	f.chain.Revert(spend.Hash(), true)
	f.chain.SetBlock(7, 1, spend)
	c.Check(f.scanner.checkObservationFinality(observed), Equals, reorg.TxStatusErrata)

	// a vault spend that fails on both forks of block 8: its gas spend
	failed := f.vaultSpend(c, 1)
	f.chain.Revert(failed.Hash(), true)
	f.chain.SetBlock(8, 0, failed)
	observed = f.scanned(c, failed, 8)
	c.Check(observed.Memo, Equals, "OUT:"+strings.TrimPrefix(failed.Hash().Hex(), "0x"))
	f.chain.SetBlock(8, 1, failed)
	c.Check(f.scanner.checkObservationFinality(observed), Equals, reorg.TxStatusConfirmed)
}

// vaultSpend is a native outbound of 0.1 from the fixture's vault with nonce.
func (f *reorgFixture) vaultSpend(c *C, nonce uint64) *etypes.Transaction {
	to := ecrypto.PubkeyToAddress(f.user.PublicKey)
	tx, err := etypes.SignNewTx(f.vaultKey, f.signer, &etypes.LegacyTx{
		Nonce: nonce, To: &to, Value: big.NewInt(1e17), Gas: 21000, GasPrice: big.NewInt(25e9),
		Data: []byte("OUT:" + strings.Repeat("AB", 32)),
	})
	c.Assert(err, IsNil)
	return tx
}

// TestInstantFinalityChainsSkipTheCheck: ARB and AVAX finalise as they are scanned,
// so their observations are confirmed without a lookup (none is made: the client
// has no scanner here). A client without a finality rule holds the observation.
func (s *FinalityCheckSuite) TestInstantFinalityChainsSkipTheCheck(c *C) {
	for _, policy := range []confirmationPolicy{
		defaultConfirmationPolicies[common.ARBChain], defaultConfirmationPolicies[common.AVAXChain],
	} {
		c.Assert(policy.mode, Equals, finalityInstant)
		client := &EVMClient{logger: log.Logger, finality: &finalityTracker{policy: policy}}
		c.Check(client.CheckObservationFinality(stypes.TxInItem{Tx: "ab", BlockHeight: 1}, 0), Equals, reorg.TxStatusConfirmed)
	}
	client := &EVMClient{logger: log.Logger}
	c.Check(client.CheckObservationFinality(stypes.TxInItem{Tx: "ab", BlockHeight: 1}, 0), Equals, reorg.TxStatusUnknown)
}
