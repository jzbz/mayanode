package types

import (
	"crypto/sha256"
	"fmt"
	"strings"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
)

type TxIn struct {
	Count                string       `json:"count"`
	Chain                common.Chain `json:"chain"`
	TxArray              []*TxInItem  `json:"txArray"`
	Filtered             bool         `json:"filtered"`
	MemPool              bool         `json:"mem_pool"`          // indicate whether this item is in the mempool or not
	SentUnFinalised      bool         `json:"sent_un_finalised"` // indicate whether unfinalised tx had been sent to BASEChain
	Finalised            bool         `json:"finalised"`
	ConfirmationRequired int64        `json:"confirmation_required"`

	// OnDeckSaved, when set, receives the result of saving the observer deck
	// that holds this TxIn. A scanner waits for it before moving its cursor
	// past the txs, so a restart in between reports them again. It must be
	// buffered (capacity 1); it is never stored.
	OnDeckSaved chan error `json:"-"`
}

// AckOnDeckSaved sends err to OnDeckSaved, if set. It never blocks.
func (t TxIn) AckOnDeckSaved(err error) {
	if t.OnDeckSaved == nil {
		return
	}
	select {
	case t.OnDeckSaved <- err:
	default:
	}
}

type TxInItem struct {
	BlockHeight           int64         `json:"block_height"`
	Tx                    string        `json:"tx"`
	Memo                  string        `json:"memo"`
	Sender                string        `json:"sender"`
	To                    string        `json:"to"` // to address
	Coins                 common.Coins  `json:"coins"`
	Gas                   common.Gas    `json:"gas"`
	ObservedVaultPubKey   common.PubKey `json:"observed_vault_pub_key"`
	Aggregator            string        `json:"aggregator"`
	AggregatorTarget      string        `json:"aggregator_target"`
	AggregatorTargetLimit *cosmos.Uint  `json:"aggregator_target_limit"`
}
type TxInStatus byte

func NewTxInItem(
	blockHeight int64,
	tx string,
	memo string,
	sender string,
	to string,
	coins common.Coins,
	gas common.Gas,
	observedVaultPubKey common.PubKey,
	aggregator string,
	aggregatorTarget string,
	aggregatorTargetLimit *cosmos.Uint,
) *TxInItem {
	return &TxInItem{
		BlockHeight:           blockHeight,
		Tx:                    tx,
		Memo:                  memo,
		Sender:                sender,
		To:                    to,
		Coins:                 coins,
		Gas:                   gas,
		ObservedVaultPubKey:   observedVaultPubKey,
		Aggregator:            aggregator,
		AggregatorTarget:      aggregatorTarget,
		AggregatorTargetLimit: aggregatorTargetLimit,
	}
}

const (
	Processing TxInStatus = iota
	Failed
)

// TxInStatusItem represent the TxIn item status
type TxInStatusItem struct {
	TxIn   TxIn       `json:"tx_in"`
	Status TxInStatus `json:"status"`
}

// IsEmpty return true only when every field in TxInItem is empty
func (t *TxInItem) IsEmpty() bool {
	if t == nil {
		return true
	}
	if t.BlockHeight == 0 &&
		t.Tx == "" &&
		t.Memo == "" &&
		t.Sender == "" &&
		t.To == "" &&
		t.Coins.IsEmpty() &&
		t.Gas.IsEmpty() &&
		t.ObservedVaultPubKey.IsEmpty() {
		return true
	}
	return false
}

// Equals reports whether t and other are the same observation: every field
// matches, the tx id, memo and addresses exactly (a SOL signature or address
// differing only in case is another observation). A nil item equals only nil.
func (t *TxInItem) Equals(other *TxInItem) bool {
	if t == nil || other == nil {
		return t == other
	}
	return t.ObservedVaultPubKey.Equals(other.ObservedVaultPubKey) && t.EqualsIgnoreVault(other)
}

// EqualsIgnoreVault is Equals without ObservedVaultPubKey, which the observer
// sets when it filters an item: a scanner's unfiltered item matches the
// filtered copies the observer made of the same observation.
func (t *TxInItem) EqualsIgnoreVault(other *TxInItem) bool {
	if t == nil || other == nil {
		return t == other
	}
	if t.BlockHeight != other.BlockHeight ||
		t.Tx != other.Tx ||
		t.Memo != other.Memo ||
		t.Sender != other.Sender ||
		t.To != other.To ||
		t.Aggregator != other.Aggregator ||
		t.AggregatorTarget != other.AggregatorTarget {
		return false
	}
	if (t.AggregatorTargetLimit == nil) != (other.AggregatorTargetLimit == nil) {
		return false
	}
	if t.AggregatorTargetLimit != nil && !t.AggregatorTargetLimit.Equal(*other.AggregatorTargetLimit) {
		return false
	}
	// common.Gas.Equals sorts both slices in place: compare copies instead
	return t.Coins.EqualsEx(other.Coins) && common.Coins(t.Gas).EqualsEx(common.Coins(other.Gas))
}

// CacheHash calculate the hash used for signer cache
func (t *TxInItem) CacheHash(chain common.Chain, inboundHash string) string {
	if t == nil {
		return ""
	}
	str := fmt.Sprintf("%s|%s|%s|%s|%s", chain, t.To, t.Coins, t.Memo, inboundHash)
	return fmt.Sprintf("%X", sha256.Sum256([]byte(str)))
}

func (t *TxInItem) CacheVault(chain common.Chain) string {
	if t == nil {
		return ""
	}
	return InboundCacheKey(t.ObservedVaultPubKey.String(), chain.String())
}

// GetTotalTransactionValue return the total value of the requested asset
func (t TxIn) GetTotalTransactionValue(asset common.Asset, excludeFrom []common.Address) cosmos.Uint {
	total := cosmos.ZeroUint()
	if len(t.TxArray) == 0 {
		return total
	}
	for _, item := range t.TxArray {
		if item == nil {
			continue
		}
		fromAsgard := false
		for _, fromAddress := range excludeFrom {
			if strings.EqualFold(fromAddress.String(), item.Sender) {
				fromAsgard = true
			}
		}
		if fromAsgard {
			continue
		}
		// skip confirmation counting if it is internal tx
		m, err := mem.ParseMemo(common.LatestVersion, item.Memo)
		if err == nil && m.IsInternal() {
			continue
		}
		c := item.Coins.GetCoin(asset)
		if c.IsEmpty() {
			continue
		}
		total = total.Add(c.Amount)
	}
	return total
}

// GetTotalGas return the total gas
func (t TxIn) GetTotalGas() cosmos.Uint {
	total := cosmos.ZeroUint()
	if len(t.TxArray) == 0 {
		return total
	}
	for _, item := range t.TxArray {
		if item == nil {
			continue
		}
		if item.Gas == nil {
			continue
		}
		if err := item.Gas.Valid(); err != nil {
			continue
		}
		total = total.Add(item.Gas[0].Amount)
	}
	return total
}

func InboundCacheKey(vault, chain string) string {
	return fmt.Sprintf("inbound-%s-%s", vault, chain)
}
