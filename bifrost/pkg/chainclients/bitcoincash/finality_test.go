package bitcoincash

import (
	"fmt"
	"path/filepath"

	"github.com/btcsuite/btcd/btcjson"
	"github.com/syndtr/goleveldb/leveldb"
	. "gopkg.in/check.v1"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
)

// scannedHash is the hash setBlock gives the block at height.
func scannedHash(height int64) string {
	return fmt.Sprintf("%064x", 1_000_000+height)
}

// scanTo has the node mine empty blocks from..to and the scan report each,
// none with a deck.
func (s *BCHSuite) scanTo(c *C, from, to int64) {
	for h := from; h <= to; h++ {
		s.setBlock(h)
		c.Check(s.fetchAll(c, h), HasLen, 0, Commentf("height %d", h))
		s.tipAt(h)
	}
}

// A re-orged deposit mined again before its deck's confirmation window
// opens: the scan finds it there and records that block. When the window
// opens and the node's txindex still shows the deposit in its stale block,
// the block the scan found it in is still in the chain: the deposit waits for
// the index, is never dropped nor reported as errata, and is final once the
// index shows it deep enough.
func (s *BCHSuite) TestReMinedBeforeWindowIndexLag(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	const base = 260
	deck, deposit := s.reOrgToMempool(c, base)
	// the blocks of observed txs are kept as long as on a node (see
	// TestTxBlockPruned)
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 72
	confirm := deck.ConfirmationRequired
	minedAt := int64(base + 3)
	mined := s.setBlock(minedAt, deposit)
	delete(s.node.mempool, deposit.Txid)
	s.node.lagIndex(deposit.Txid, scannedHash(base+1))
	c.Check(s.fetchAll(c, minedAt), HasLen, 0)
	c.Check(s.txBlock(c, deposit.Txid), DeepEquals, &utxo.TxBlock{Height: minedAt, BlockHash: mined.Hash})

	windowOpens := base + 1 + confirm
	for h := minedAt + 1; h <= windowOpens+10; h++ {
		s.scanTo(c, h, h)
		c.Check(s.client.ConfirmationCountReady(deck), Equals, h >= windowOpens, Commentf("height %d", h))
		c.Check(s.status(deck), Equals, reorg.TxStatusUnknown, Commentf("height %d", h))
		c.Check(errataQueue, HasLen, 0, Commentf("errata sent at height %d", h))
	}
	// the index catches up
	s.node.lagIndex(deposit.Txid, "")
	c.Check(s.status(deck), Equals, reorg.TxStatusConfirmed)
	c.Check(errataQueue, HasLen, 0)
	s.client.wg.Wait()
}

// The block the scan found a deposit in survives a restart: it is in the
// scanner's storage, not in memory. After the restart a lagging txindex
// still only keeps the deposit on deck.
func (s *BCHSuite) TestStaleIndexAfterRestart(c *C) {
	path := filepath.Join(c.MkDir(), "temporal")
	open := func() *leveldb.DB {
		db, err := leveldb.OpenFile(path, nil)
		c.Assert(err, IsNil)
		ts, err := utxo.NewTemporalStorage(db, 0)
		c.Assert(err, IsNil)
		s.client.temporalStorage = ts
		return db
	}
	db := open()
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	const base = 280
	deck, deposit := s.reOrgToMempool(c, base)
	confirm := deck.ConfirmationRequired
	minedAt := int64(base + 3)
	mined := s.setBlock(minedAt, deposit)
	delete(s.node.mempool, deposit.Txid)
	s.node.lagIndex(deposit.Txid, scannedHash(base+1))
	c.Check(s.fetchAll(c, minedAt), HasLen, 0)
	s.client.wg.Wait()
	c.Assert(db.Close(), IsNil)

	// restart: the storage is reopened, what the client held in memory is lost
	db = open()
	defer db.Close()
	s.forgetMemory()
	c.Check(s.txBlock(c, deposit.Txid), DeepEquals, &utxo.TxBlock{Height: minedAt, BlockHash: mined.Hash})
	windowOpens := base + 1 + confirm
	for h := minedAt + 1; h <= windowOpens+5; h++ {
		s.scanTo(c, h, h)
		c.Check(s.status(deck), Equals, reorg.TxStatusUnknown, Commentf("height %d", h))
		c.Check(errataQueue, HasLen, 0, Commentf("errata sent at height %d", h))
	}
	s.node.lagIndex(deposit.Txid, "")
	c.Check(s.status(deck), Equals, reorg.TxStatusConfirmed)
	c.Check(errataQueue, HasLen, 0)
	s.client.wg.Wait()
}

// The block the scan found a re-orged deposit mined again in is re-orged
// out too, and the deposit is in no block of the new chain nor in the
// mempool (it was double spent): it is dropped, without errata, its block
// forgotten, and it is untracked, so the scan reports it again when a later
// block mines it.
func (s *BCHSuite) TestReMinedThenReOrgedOutDropped(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	const base = 300
	deck, deposit := s.reOrgToMempool(c, base)
	confirm := deck.ConfirmationRequired
	minedAt := int64(base + 3)
	s.setBlock(minedAt, deposit)
	delete(s.node.mempool, deposit.Txid)
	s.node.lagIndex(deposit.Txid, scannedHash(base+1))
	c.Check(s.fetchAll(c, minedAt), HasLen, 0)
	windowOpens := base + 1 + confirm
	s.scanTo(c, minedAt+1, windowOpens)
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)

	// the index catches up, then a re-org replaces minedAt and the blocks
	// above it with blocks without the deposit
	s.node.lagIndex(deposit.Txid, "")
	prev := scannedHash(minedAt - 1)
	for h := minedAt; h <= windowOpens; h++ {
		b := &blockResult{Hash: fmt.Sprintf("%064x", 3_000_000+h), Height: h, PreviousHash: prev}
		s.node.addBlock(b)
		prev = b.Hash
	}
	next := windowOpens + 1
	s.node.addBlock(&blockResult{Hash: scannedHash(next), Height: next, PreviousHash: prev})
	c.Check(s.fetchAll(c, next), HasLen, 0)
	s.tipAt(next)
	stale, err := s.client.rpc.getRawTransactionVerbose(deposit.Txid)
	c.Assert(err, IsNil)
	c.Check(stale.BlockHash, Equals, scannedHash(minedAt))
	c.Check(stale.Confirmations, Equals, uint64(0))

	c.Check(s.status(deck), Equals, reorg.TxStatusErrata)
	c.Check(errataQueue, HasLen, 0)
	c.Check(s.txBlock(c, deposit.Txid), IsNil)

	// mined again later: the scan reports it again
	later := s.setBlock(next+1, deposit)
	decks := s.fetchAll(c, next+1)
	c.Assert(decks, HasLen, 1)
	c.Check(txIDsOf(decks[0]), DeepEquals, []string{deposit.Txid})
	c.Check(decks[0].TxArray[0].BlockHeight, Equals, next+1)
	c.Check(s.txBlock(c, deposit.Txid), DeepEquals, &utxo.TxBlock{Height: next + 1, BlockHash: later.Hash})
	c.Check(errataQueue, HasLen, 0)
	s.client.wg.Wait()
}

// A re-orged deposit the node mined again above the scanner's height. With
// the txindex caught up it waits for its own confirmations. With the index
// lagging (the node restarted), the block the scan last found it in has
// left the chain, but the scan has not reached the node's tip: it is held,
// not dropped, until the scan finds it in the block that mined it. It is
// then final at its observed height once the index catches up, as on a node
// whose index never lagged: dropping it and reporting it again from the new
// block would split this node's vote from theirs.
func (s *BCHSuite) TestReMinedAboveScannerHeight(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	const base = 320
	deck, deposit := s.reOrgToMempool(c, base)
	confirm := deck.ConfirmationRequired
	windowOpens := base + 1 + confirm
	s.scanTo(c, base+3, windowOpens)
	minedAt := windowOpens + 2
	s.setBlock(windowOpens + 1)
	mined := s.setBlock(minedAt, deposit)
	delete(s.node.mempool, deposit.Txid)
	s.node.mu.Lock()
	s.node.blockCount = minedAt
	s.node.mu.Unlock()

	// the scanner is at windowOpens, the node at minedAt: one confirmation
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)
	stale := &utxo.TxBlock{Height: base + 1, BlockHash: scannedHash(base + 1)}
	c.Check(s.txBlock(c, deposit.Txid), DeepEquals, stale)

	// the node restarted and its index lags: held while the scan is behind
	s.node.lagIndex(deposit.Txid, scannedHash(base+1))
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)
	c.Check(s.txBlock(c, deposit.Txid), DeepEquals, stale)
	c.Check(errataQueue, HasLen, 0)

	// the scan reaches the block that mined it: already observed, its block
	// recorded
	c.Check(s.fetchAll(c, windowOpens+1), HasLen, 0)
	c.Check(s.fetchAll(c, minedAt), HasLen, 0)
	c.Check(s.txBlock(c, deposit.Txid), DeepEquals, &utxo.TxBlock{Height: minedAt, BlockHash: mined.Hash})
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)

	// the index catches up: final at the observed height once deep enough
	s.node.lagIndex(deposit.Txid, "")
	s.scanTo(c, minedAt+1, minedAt+confirm-1)
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)
	s.scanTo(c, minedAt+confirm, minedAt+confirm)
	c.Check(s.status(deck), Equals, reorg.TxStatusConfirmed)
	c.Check(deck.TxArray[0].BlockHeight, Equals, int64(base+1))
	c.Check(errataQueue, HasLen, 0)
	s.client.wg.Wait()
}

// A lookup without a definitive answer keeps a deposit on deck, never
// dropped: here the deposit is gone and its block left the chain, but the
// node cannot give the block hash at that height (an error, or a node behind
// that height), or its mempool.
func (s *BCHSuite) TestFinalityLookupFailureHeld(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	const base = 340
	deck, deposit := s.reOrgToMempool(c, base)
	windowOpens := base + 1 + deck.ConfirmationRequired
	s.scanTo(c, base+3, windowOpens)
	// double spent
	delete(s.node.mempool, deposit.Txid)

	for i, fail := range []func(){
		func() { s.node.hashFail[base+1] = btcjson.NewRPCError(btcjson.ErrRPCMisc, "database read failure") },
		func() {
			s.node.hashFail[base+1] = btcjson.NewRPCError(btcjson.ErrRPCOutOfRange, "Block height out of range")
		},
		func() { s.node.fail["getmempoolentry"] = btcjson.NewRPCError(btcjson.ErrRPCMisc, "busy") },
	} {
		s.node.mu.Lock()
		fail()
		s.node.mu.Unlock()
		c.Check(s.status(deck), Equals, reorg.TxStatusUnknown, Commentf("failure %d", i))
		s.node.mu.Lock()
		delete(s.node.hashFail, base+1)
		delete(s.node.fail, "getmempoolentry")
		s.node.mu.Unlock()
	}
	c.Check(s.txBlock(c, deposit.Txid), NotNil)
	c.Check(errataQueue, HasLen, 0)

	// answered: dropped
	c.Check(s.status(deck), Equals, reorg.TxStatusErrata)
	c.Check(errataQueue, HasLen, 0)
	s.client.wg.Wait()
}

// The block of an observed tx is pruned with the observed txs,
// max_reorg_rescan_blocks heights after it. A deposit that needs more
// confirmations than that, and that a lagging txindex does not show, is
// then looked up in the block at its observed height, which the node
// answers without the index: found there, it waits for the index, and that
// block is recorded again, kept as long as a record of the scanner height
// it was written at, so the next scans do not prune it at once.
func (s *BCHSuite) TestTxBlockPruned(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 10
	const base = 360
	const confirm = 20
	s.canonicalMeta(c, s.setBlock(base))
	deposit, _ := s.deposit(c, 1)
	observed := s.setBlock(base+1, deposit)
	decks := s.fetchAll(c, base+1)
	c.Assert(decks, HasLen, 1)
	deck := decks[0]
	deck.ConfirmationRequired = confirm
	found := &utxo.TxBlock{Height: base + 1, BlockHash: observed.Hash}
	c.Check(s.txBlock(c, deposit.Txid), DeepEquals, found)

	windowOpens := int64(base + 1 + confirm)
	s.scanTo(c, base+2, windowOpens)
	// pruned once the scan passed base+1+10
	c.Check(s.txBlock(c, deposit.Txid), IsNil)

	s.node.lagIndex(deposit.Txid, fmt.Sprintf("%064x", 4_000_000+base+1))
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)
	rebuilt := s.txBlock(c, deposit.Txid)
	c.Assert(rebuilt, NotNil)
	c.Check(rebuilt.Height, Equals, found.Height)
	c.Check(rebuilt.BlockHash, Equals, found.BlockHash)
	for h := windowOpens + 1; h <= windowOpens+3; h++ {
		s.scanTo(c, h, h)
		c.Check(s.txBlock(c, deposit.Txid), DeepEquals, rebuilt, Commentf("pruned by the scan of %d", h))
		c.Check(s.status(deck), Equals, reorg.TxStatusUnknown, Commentf("height %d", h))
		c.Check(errataQueue, HasLen, 0, Commentf("errata sent at height %d", h))
	}

	s.node.lagIndex(deposit.Txid, "")
	c.Check(s.status(deck), Equals, reorg.TxStatusConfirmed)
	c.Check(errataQueue, HasLen, 0)
	s.client.wg.Wait()
}

// A lookup that found a deposit gone can be answered after the scan found it
// in a new block: the block recorded is then not the one the lookup checked,
// so nothing is dropped and the deposit stays tracked, and the next lookup
// checks the new block.
func (s *BCHSuite) TestGoneLookupRacesBlockScan(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	const base = 380
	deck, deposit := s.reOrgToMempool(c, base)
	windowOpens := base + 1 + deck.ConfirmationRequired
	s.scanTo(c, base+3, windowOpens)
	delete(s.node.mempool, deposit.Txid)
	item := *deck.TxArray[0]
	lookup := s.client.startTxDepth(item)
	<-lookup.done

	// the scan finds it mined again, the index lags
	mined := s.setBlock(windowOpens+1, deposit)
	s.node.lagIndex(deposit.Txid, scannedHash(base+1))
	c.Check(s.fetchAll(c, windowOpens+1), HasLen, 0)

	// the finished lookup's answer: gone, in a block the scan no longer records
	c.Check(s.client.CheckObservationFinality(item, deck.ConfirmationRequired), Equals, reorg.TxStatusUnknown)
	c.Check(s.txBlock(c, deposit.Txid), DeepEquals, &utxo.TxBlock{Height: windowOpens + 1, BlockHash: mined.Hash})
	// the next lookup checks the new block, in the chain: still on deck
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)
	// still tracked: the scan does not report it again
	c.Check(s.fetchAll(c, windowOpens+1), HasLen, 0)
	c.Check(errataQueue, HasLen, 0)
	s.client.wg.Wait()
}

// reOrgFinalDeposit scans a deposit at base+1 that the observer posts
// (OnObservedTxIn records it in the block meta), then re-orgs base+1 out
// with a block without it. The deposit is in no mempool (double spent), so
// Bitcoin Cash Node's txindex keeps only its stale entry. It returns the
// deposit and the height whose scan processes the re-org.
func (s *BCHSuite) reOrgFinalDeposit(c *C, base int64) (txResult, int64) {
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 10
	s.canonicalMeta(c, s.setBlock(base))
	deposit, _ := s.deposit(c, 1)
	s.setBlock(base+1, deposit)
	decks := s.fetchAll(c, base+1)
	c.Assert(decks, HasLen, 1)
	s.client.OnObservedTxIn(*decks[0].TxArray[0], base+1)
	replaced := &blockResult{Hash: fmt.Sprintf("%064x", 3_000_000+base+1), Height: base + 1, PreviousHash: s.node.blocks[base].Hash}
	s.node.addBlock(replaced)
	s.node.addBlock(&blockResult{Hash: scannedHash(base + 2), Height: base + 2, PreviousHash: replaced.Hash})
	stale, err := s.client.rpc.getRawTransactionVerbose(deposit.Txid)
	c.Assert(err, IsNil)
	c.Assert(stale.BlockHash, Equals, scannedHash(base+1))
	c.Assert(stale.Confirmations, Equals, uint64(0))
	return deposit, base + 2
}

// Review of !887: a deposit already posted is re-orged out and double spent.
// The txindex finds it only in its stale block, with no confirmations: the
// re-org pass must not take that for the tx still existing. The index has
// the node's tip, so the deposit is reported as errata.
func (s *BCHSuite) TestReOrgStaleIndexEntryErrata(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	const base = 500
	deposit, scanAt := s.reOrgFinalDeposit(c, base)
	c.Check(s.fetchAll(c, scanAt), HasLen, 0)
	c.Assert(errataQueue, HasLen, 1)
	errata := <-errataQueue
	c.Check(errata.Height, Equals, int64(base+1))
	c.Check(errataIDs(errata), DeepEquals, []string{deposit.Txid})
	meta, err := s.client.temporalStorage.GetBlockMeta(base + 1)
	c.Assert(err, IsNil)
	c.Check(meta.CustomerTransactions, HasLen, 0)
	s.client.wg.Wait()
}

// The same while the txindex lags behind the node's tip (it has not indexed
// the tip's coinbase): a block it has not indexed may mine the deposit
// again. The re-org is not committed (no errata, the block meta keeps the
// old hash) and is checked again; once the index has the tip, the errata
// is sent.
func (s *BCHSuite) TestReOrgStaleIndexEntryIndexBehindRetried(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	const base = 520
	deposit, scanAt := s.reOrgFinalDeposit(c, base)
	s.node.mu.Lock()
	s.node.indexBehind = true
	s.node.mu.Unlock()
	for i := 0; i < 2; i++ {
		_, err := s.client.FetchTxs(scanAt, scanAt)
		c.Assert(err, NotNil)
		c.Check(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%v", err))
		c.Check(errataQueue, HasLen, 0)
		meta, err := s.client.temporalStorage.GetBlockMeta(base + 1)
		c.Assert(err, IsNil)
		c.Check(meta.BlockHash, Equals, scannedHash(base+1))
		c.Check(meta.CustomerTransactions, DeepEquals, []string{deposit.Txid})
	}
	s.node.mu.Lock()
	s.node.indexBehind = false
	s.node.mu.Unlock()
	c.Check(s.fetchAll(c, scanAt), HasLen, 0)
	c.Assert(errataQueue, HasLen, 1)
	c.Check(errataIDs(<-errataQueue), DeepEquals, []string{deposit.Txid})
	s.client.wg.Wait()
}

// A posted deposit re-orged out of base+1 and mined again in the new block
// at base+2, while the txindex lags (stale entry, tip not indexed). The
// re-org pass runs after the rescan, which finds the deposit in base+2 and
// records that block: in the chain, so no errata, and the re-org is
// committed without waiting for the index.
func (s *BCHSuite) TestReOrgStaleIndexEntryMinedAgainInRescan(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	const base = 540
	deposit, _ := s.reOrgFinalDeposit(c, base)
	// base+2 of the new chain holds the deposit, base+3 is the tip
	again := &blockResult{Hash: scannedHash(base + 2), Height: base + 2, PreviousHash: s.node.blocks[base+1].Hash, Tx: []txResult{deposit}}
	s.node.addBlock(again)
	s.node.lagIndex(deposit.Txid, scannedHash(base+1))
	s.node.mu.Lock()
	s.node.indexBehind = true
	s.node.mu.Unlock()
	// the scanner saw the old base+2 (without the deposit)
	c.Assert(s.client.temporalStorage.SaveBlockMeta(base+2, utxo.NewBlockMeta(scannedHash(base+1), base+2, fmt.Sprintf("%064x", 2_000_000+base+2))), IsNil)
	s.setBlock(base + 3)
	c.Check(s.fetchAll(c, base+3), HasLen, 0)
	c.Check(errataQueue, HasLen, 0)
	c.Check(s.txBlock(c, deposit.Txid), DeepEquals, &utxo.TxBlock{Height: base + 2, BlockHash: again.Hash})
	meta, err := s.client.temporalStorage.GetBlockMeta(base + 1)
	c.Assert(err, IsNil)
	c.Check(meta.BlockHash, Equals, s.node.blocks[base+1].Hash)
	c.Check(meta.CustomerTransactions, DeepEquals, []string{deposit.Txid})
	s.client.wg.Wait()
}
