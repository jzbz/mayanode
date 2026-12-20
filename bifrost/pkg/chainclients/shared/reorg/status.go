package reorg

// TxCheckStatus describes reorg re-confirmation outcome for an observed tx.
// TxStatusErrata means the tx should be considered invalidated by reorg logic.
type TxCheckStatus uint8

const (
	TxStatusConfirmed TxCheckStatus = iota
	TxStatusErrata
	TxStatusUnknown
)
