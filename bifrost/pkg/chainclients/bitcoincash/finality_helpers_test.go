package bitcoincash

import (
	. "gopkg.in/check.v1"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
)

// finality returns what the observer decides for each tx of deck this
// round, as sendDeck does: nil while ConfirmationCountReady says the deck
// lacks confirmations, else the CheckObservationFinality of each tx
// (splitByFinality).
func (s *BCHSuite) finality(deck stypes.TxIn) []reorg.TxCheckStatus {
	if !s.client.ConfirmationCountReady(deck) {
		return nil
	}
	statuses := make([]reorg.TxCheckStatus, 0, len(deck.TxArray))
	for _, item := range deck.TxArray {
		statuses = append(statuses, s.client.CheckObservationFinality(*item, deck.ConfirmationRequired))
	}
	return statuses
}

// status is finality for a deck of one tx: TxStatusUnknown (held) while the
// deck lacks confirmations.
func (s *BCHSuite) status(deck stypes.TxIn) reorg.TxCheckStatus {
	statuses := s.finality(deck)
	if len(statuses) == 0 {
		return reorg.TxStatusUnknown
	}
	return statuses[0]
}

// txBlock returns the block the client recorded for txID, nil when none.
func (s *BCHSuite) txBlock(c *C, txID string) *utxo.TxBlock {
	block, err := s.client.temporalStorage.GetTxBlock(txID)
	c.Assert(err, IsNil)
	return block
}

// unproven reports whether txID waits for its grace with no known block.
func (s *BCHSuite) unproven(txID string) bool {
	_, ok := s.client.unprovenTxs.Load(txID)
	return ok
}

// forgetMemory drops what the client keeps in memory only, as a restart does.
func (s *BCHSuite) forgetMemory() {
	s.client.unprovenTxs.Clear()
	s.client.depthLookups.Clear()
	s.client.asgardCache.Store(nil)
}
