package types

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/blang/semver"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// ObservedTxs a list of ObservedTx
type ObservedTxs []ObservedTx

// NewObservedTx create a new instance of ObservedTx
func NewObservedTx(tx common.Tx, height int64, pk common.PubKey, finalisedHeight int64) ObservedTx {
	return ObservedTx{
		Tx:             tx,
		Status:         Status_incomplete,
		BlockHeight:    height,
		ObservedPubKey: pk,
		FinaliseHeight: finalisedHeight,
	}
}

// Valid check whether the observed tx represent valid information
func (m *ObservedTx) Valid(version semver.Version) error {
	if err := m.Tx.Valid(version); err != nil {
		return err
	}
	// Memo should not be empty, but it can't be checked here, because a
	// message failed validation will be rejected by THORNode.
	// Thus THORNode can't refund customer accordingly , which will result fund lost
	if m.BlockHeight <= 0 {
		return errors.New("block height can't be zero")
	}
	if m.ObservedPubKey.IsEmpty() {
		return errors.New("observed pool pubkey is empty")
	}
	if m.FinaliseHeight <= 0 {
		return errors.New("finalise block height can't be zero")
	}
	return nil
}

// IsEmpty check whether the Tx is empty
func (m *ObservedTx) IsEmpty() bool {
	return m.Tx.IsEmpty()
}

// Equals compare two ObservedTx
func (m ObservedTx) Equals(tx2 ObservedTx) bool {
	if !m.Tx.Equals(tx2.Tx) {
		return false
	}
	if !m.ObservedPubKey.Equals(tx2.ObservedPubKey) {
		return false
	}
	if m.BlockHeight != tx2.BlockHeight {
		return false
	}
	if m.FinaliseHeight != tx2.FinaliseHeight {
		return false
	}
	if !strings.EqualFold(m.Aggregator, tx2.Aggregator) {
		return false
	}
	if !strings.EqualFold(m.AggregatorTarget, tx2.AggregatorTarget) {
		return false
	}
	emptyAmt := cosmos.ZeroUint()
	if m.AggregatorTargetLimit == nil {
		m.AggregatorTargetLimit = &emptyAmt
	}
	if tx2.AggregatorTargetLimit == nil {
		tx2.AggregatorTargetLimit = &emptyAmt
	}
	if !m.AggregatorTargetLimit.Equal(*tx2.AggregatorTargetLimit) {
		return false
	}
	return true
}

// HasEquivalentAggregator compares the aggregator metadata that
// CommonOutboundTxHandler authorizes outbounds against. Both the voter's
// candidate partitioning (Equals) and the consensus tally (EqualsConsensus)
// must agree on it, or a first-inserted candidate can inherit quorum for
// metadata nobody else voted for.
func (m ObservedTx) HasEquivalentAggregator(tx2 ObservedTx) bool {
	if !strings.EqualFold(m.Aggregator, tx2.Aggregator) {
		return false
	}
	if !strings.EqualFold(m.AggregatorTarget, tx2.AggregatorTarget) {
		return false
	}
	return aggregatorTargetLimit(m.AggregatorTargetLimit).Equal(aggregatorTargetLimit(tx2.AggregatorTargetLimit))
}

// aggregatorTargetLimit treats a nil limit as zero, without mutating the caller.
func aggregatorTargetLimit(u *cosmos.Uint) cosmos.Uint {
	if u == nil {
		return cosmos.ZeroUint()
	}
	return *u
}

// EqualsConsensus is the identity signers are tallied on when looking for
// consensus: the observed Tx plus its aggregator metadata. Block heights are
// deliberately excluded, as honest observers may report different ones.
func (m ObservedTx) EqualsConsensus(tx2 ObservedTx) bool {
	return m.Tx.EqualsEx(tx2.Tx) && m.HasEquivalentAggregator(tx2)
}

// EqualsConsensusV136 is EqualsConsensus with the Tx compared by
// Tx.EqualsExV136: exact SOL tx id, exact SOL and TRON addresses, exact memo.
func (m ObservedTx) EqualsConsensusV136(tx2 ObservedTx) bool {
	return m.Tx.EqualsExV136(tx2.Tx) && m.HasEquivalentAggregator(tx2)
}

// EqualsV136 is Equals with the Tx compared by Tx.EqualsExV136, the partition
// ObservedTxVoter.AddV136 groups votes on. It must stay at least as strict as
// EqualsConsensusV136, or a vote could be added to a candidate it does not
// match in the tally.
func (m ObservedTx) EqualsV136(tx2 ObservedTx) bool {
	return m.EqualsConsensusV136(tx2) &&
		m.ObservedPubKey.Equals(tx2.ObservedPubKey) &&
		m.BlockHeight == tx2.BlockHeight &&
		m.FinaliseHeight == tx2.FinaliseHeight
}

// IsFinal indicate whether ObserveTx is final
func (m *ObservedTx) IsFinal() bool {
	return m.FinaliseHeight == m.BlockHeight
}

func (m *ObservedTx) GetOutHashes() common.TxIDs {
	txIDs := make(common.TxIDs, 0)
	for _, o := range m.OutHashes {
		// NewTxIDV136 so that SOL out hashes are kept (see GetObservedLink).
		txID, err := common.NewTxIDV136(o)
		if err != nil {
			continue
		}
		txIDs = append(txIDs, txID)
	}
	return txIDs
}

// GetSigners return all the node address that had sign the tx
func (m *ObservedTx) GetSigners() []cosmos.AccAddress {
	addrs := make([]cosmos.AccAddress, 0)
	for _, a := range m.Signers {
		addr, err := cosmos.AccAddressFromBech32(a)
		if err != nil {
			continue
		}
		addrs = append(addrs, addr)
	}
	return addrs
}

// String implement fmt.Stringer
func (m *ObservedTx) String() string {
	return m.Tx.String()
}

// HasSigned - check if given address has signed
func (m *ObservedTx) HasSigned(signer cosmos.AccAddress) bool {
	for _, sign := range m.GetSigners() {
		if sign.Equals(signer) {
			return true
		}
	}
	return false
}

// Sign add the given node account to signers list
// if the given signer is already in the list, it will return false, otherwise true
func (m *ObservedTx) Sign(signer cosmos.AccAddress) bool {
	if m.HasSigned(signer) {
		return false
	}
	m.Signers = append(m.Signers, signer.String())
	return true
}

// SetDone check the ObservedTx status, update it's status to done if the outbound tx had been processed
func (m *ObservedTx) SetDone(hash common.TxID, numOuts int) {
	for _, done := range m.GetOutHashes() {
		if done.Equals(hash) {
			return
		}
	}
	m.OutHashes = append(m.OutHashes, hash.String())
	if m.IsDone(numOuts) {
		m.Status = Status_done
	}
}

// IsDone will only return true when the number of out hashes is larger or equals the input number
func (m *ObservedTx) IsDone(numOuts int) bool {
	return len(m.OutHashes) >= numOuts
}

// ObservedTxVoters a list of observed tx voter
type ObservedTxVoters []ObservedTxVoter

// NewObservedTxVoter create a new instance of ObservedTxVoter
func NewObservedTxVoter(txID common.TxID, txs []ObservedTx) ObservedTxVoter {
	observedTxVoter := ObservedTxVoter{
		TxID: txID,
		Txs:  txs,
	}
	return observedTxVoter
}

// Valid check whether the tx is valid , if it is not , then an error will be returned
func (m *ObservedTxVoter) Valid(version semver.Version) error {
	if m.TxID.IsEmpty() {
		return errors.New("cannot have an empty tx id")
	}

	// check all other normal tx
	for _, in := range m.Txs {
		if err := in.Valid(version); err != nil {
			return err
		}
	}

	return nil
}

// Key is to get the txid
func (m *ObservedTxVoter) Key() common.TxID {
	return m.TxID
}

// String implement fmt.Stringer
func (m *ObservedTxVoter) String() string {
	return m.TxID.String()
}

// matchActionItem is to check the given outboundTx against the list of actions, return true if the outboundTx matched any of the actions
func (m *ObservedTxVoter) matchActionItem(outboundTx common.Tx, version semver.Version, multipliers OutboundMaxGasMultipliers) bool {
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // compare SOL and TRON destinations exactly
		return m.matchActionItemV136(outboundTx, version, multipliers)
	case version.GTE(semver.MustParse("1.135.0")): // compare BTC destinations by output script
		return m.matchActionItemV135(outboundTx, version, multipliers)
	case version.GTE(semver.MustParse("1.133.0")):
		return m.matchActionItemV133(outboundTx, version, multipliers)
	case version.GTE(semver.MustParse("1.127.0")): // feat/tex-zec-new
		return m.matchActionItemV127(outboundTx, version)
	default:
		return m.matchActionItemV1(outboundTx)
	}
}

// OutboundMaxGasMultipliers is the gas headroom (x scheduled MaxGas) a signer
// is allowed on non-gas-asset outbounds. The handler resolves it from the
// TokenOutboundMaxGasMultiplier / AggregatorOutboundMaxGasMultiplier constants
// (mimir-overridable), and bifrost signs against the same on-chain values, so
// consensus and signer cannot drift (Least Authority Issue B, MR !812 review).
type OutboundMaxGasMultipliers struct {
	Token      uint64
	Aggregator uint64
}

// For returns the headroom that applies to toi: aggregator swap-outs get the
// aggregator allowance, every other non-gas-asset outbound the token one.
func (m OutboundMaxGasMultipliers) For(toi TxOutItem) uint64 {
	if toi.Aggregator != "" {
		return m.Aggregator
	}
	return m.Token
}

// matchActionItemV133 mirrors matchActionItemV127 and additionally requires
// non-gas-asset outbounds' observed gas to stay within the scheduled MaxGas
// ceiling. Non-gas-asset outbounds previously escaped this ceiling because
// the gas-asset branch was only exercised when the primary coin match had
// failed. See Least Authority Issue B.
func (m *ObservedTxVoter) matchActionItemV133(outboundTx common.Tx, version semver.Version, multipliers OutboundMaxGasMultipliers) bool {
	for _, toi := range m.Actions {
		// note: Coins.Contains will match amount as well
		matchCoin := outboundTx.Coins.Contains(toi.Coin)
		if !matchCoin && toi.Coin.Asset.Equals(toi.Chain.GetGasAsset()) {
			asset := toi.Chain.GetGasAsset()
			intendToSpend := toi.Coin.Amount.Add(toi.MaxGas.ToCoins().GetCoin(asset).Amount)
			actualSpend := outboundTx.Coins.GetCoin(asset).Amount.Add(outboundTx.Gas.ToCoins().GetCoin(asset).Amount)
			if intendToSpend.Equal(actualSpend) {
				matchCoin = true
			}
		}
		// Least Authority Issue B: reject matches whose observed gas exceeds
		// the scheduled MaxGas for any gas coin, so non-gas-asset outbound
		// signers cannot silently drain excess gas from the vault. Only
		// applied to non-gas-asset outbounds — same-asset gas cases (e.g.
		// BTC gas on a BTC outbound) are reconciled by the gas-asset branch
		// above and slashed there when appropriate, without punishing an
		// honest signer whose real-network fee reflects the current gas rate.
		//
		// The ceiling is the scheduled MaxGas scaled by the headroom bifrost is
		// configured to spend on this outbound kind. Comparing against the raw
		// MaxGas would slash honest signers, because bifrost signs non-gas-asset
		// outbounds with a gas limit deliberately above it.
		if matchCoin && !toi.Coin.Asset.Equals(toi.Chain.GetGasAsset()) &&
			!outboundTx.Gas.WithinMaxGas(toi.MaxGas, multipliers.For(toi)) {
			matchCoin = false
		}
		toiAddress := toi.ToAddress
		if toi.Chain.Equals(common.ZECChain) {
			toiAddress = toiAddress.NormalizeZcashAddressForOutbound(version)
		}
		if strings.EqualFold(toi.Memo, outboundTx.Memo) &&
			toiAddress.Equals(outboundTx.ToAddress) &&
			toi.Chain.Equals(outboundTx.Chain) &&
			matchCoin {
			return true
		}
	}
	return false
}

// matchActionItemV136 is matchActionItemV135 with the destinations compared by
// common.SameOutboundDestinationV136: SOL and TRON destinations must match
// exactly, BTC still matches by output script.
func (m *ObservedTxVoter) matchActionItemV136(outboundTx common.Tx, version semver.Version, multipliers OutboundMaxGasMultipliers) bool {
	for _, toi := range m.Actions {
		// note: Coins.Contains will match amount as well
		matchCoin := outboundTx.Coins.Contains(toi.Coin)
		if !matchCoin && toi.Coin.Asset.Equals(toi.Chain.GetGasAsset()) {
			asset := toi.Chain.GetGasAsset()
			intendToSpend := toi.Coin.Amount.Add(toi.MaxGas.ToCoins().GetCoin(asset).Amount)
			actualSpend := outboundTx.Coins.GetCoin(asset).Amount.Add(outboundTx.Gas.ToCoins().GetCoin(asset).Amount)
			if intendToSpend.Equal(actualSpend) {
				matchCoin = true
			}
		}
		// Least Authority Issue B: reject matches whose observed gas exceeds
		// the scheduled MaxGas for any gas coin, so non-gas-asset outbound
		// signers cannot silently drain excess gas from the vault. Only
		// applied to non-gas-asset outbounds — same-asset gas cases (e.g.
		// BTC gas on a BTC outbound) are reconciled by the gas-asset branch
		// above and slashed there when appropriate, without punishing an
		// honest signer whose real-network fee reflects the current gas rate.
		//
		// The ceiling is the scheduled MaxGas scaled by the headroom bifrost is
		// configured to spend on this outbound kind. Comparing against the raw
		// MaxGas would slash honest signers, because bifrost signs non-gas-asset
		// outbounds with a gas limit deliberately above it.
		if matchCoin && !toi.Coin.Asset.Equals(toi.Chain.GetGasAsset()) &&
			!outboundTx.Gas.WithinMaxGas(toi.MaxGas, multipliers.For(toi)) {
			matchCoin = false
		}
		if matchCoin && toi.Chain.Equals(outboundTx.Chain) && strings.EqualFold(toi.Memo, outboundTx.Memo) &&
			(common.SameOutboundDestinationV136(toi.Chain, toi.ToAddress.OutboundReceiver(toi.Chain, version), outboundTx.ToAddress) ||
				zecTransparentOutboundTo(toi, outboundTx.ToAddress, version)) {
			return true
		}
	}
	return false
}

// matchActionItemV126 is to check the given outboundTx against the list of actions, return true if the outboundTx matched any of the actions
// The version is threaded through to Zcash address normalization, whose
// receiver-selection order is itself version-gated (v127 orchard-first vs
// v130 sapling-first from 1.131.0).
func (m *ObservedTxVoter) matchActionItemV127(outboundTx common.Tx, version semver.Version) bool {
	for _, toi := range m.Actions {
		// note: Coins.Contains will match amount as well
		matchCoin := outboundTx.Coins.Contains(toi.Coin)
		if !matchCoin && toi.Coin.Asset.Equals(toi.Chain.GetGasAsset()) {
			asset := toi.Chain.GetGasAsset()
			intendToSpend := toi.Coin.Amount.Add(toi.MaxGas.ToCoins().GetCoin(asset).Amount)
			actualSpend := outboundTx.Coins.GetCoin(asset).Amount.Add(outboundTx.Gas.ToCoins().GetCoin(asset).Amount)
			if intendToSpend.Equal(actualSpend) {
				matchCoin = true
			}

		}
		toiAddress := toi.ToAddress
		if toi.Chain.Equals(common.ZECChain) {
			toiAddress = toiAddress.NormalizeZcashAddressForOutbound(version)
		}
		if strings.EqualFold(toi.Memo, outboundTx.Memo) &&
			toiAddress.Equals(outboundTx.ToAddress) &&
			toi.Chain.Equals(outboundTx.Chain) &&
			matchCoin {
			return true
		}
	}
	return false
}

// AddOutTx trying to add the outbound tx into OutTxs ,
// return value false indicate the given outbound tx doesn't match any of the
// actions items , node account should be slashed for a malicious tx
// true indicated the outbound tx matched an action item , and it has been
// added into internal OutTxs
func (m *ObservedTxVoter) AddOutTx(in common.Tx, version semver.Version) bool {
	return m.AddOutTxWithGasHeadroom(in, version, OutboundMaxGasMultipliers{})
}

// zecTransparentOutboundTo reports whether, from network version 1.135.5,
// observed is the transparent receiver of the ZEC action toi (see
// common.Address.IsZcashTransparentOutboundTo).
func zecTransparentOutboundTo(toi TxOutItem, observed common.Address, version semver.Version) bool {
	return toi.Chain.Equals(common.ZECChain) && toi.ToAddress.IsZcashTransparentOutboundTo(observed, version)
}

// AddOutTxWithGasHeadroom is AddOutTx for handlers at 1.133.0 and later, which
// must supply the on-chain non-gas-asset gas headroom (see
// OutboundMaxGasMultipliers). The two-argument AddOutTx is kept byte-for-byte
// for the pre-1.133 handlers, whose matchers ignore the headroom; calling it
// at 1.133.0+ would enforce the exact scheduled MaxGas and slash honest
// ERC20 signers.
func (m *ObservedTxVoter) AddOutTxWithGasHeadroom(in common.Tx, version semver.Version, multipliers OutboundMaxGasMultipliers) bool {
	if !m.matchActionItem(in, version, multipliers) {
		// no action item match the outbound tx
		return false
	}
	for _, t := range m.OutTxs {
		if in.ID.Equals(t.ID) {
			return true
		}
	}
	m.OutTxs = append(m.OutTxs, in)
	for i := range m.Txs {
		m.Txs[i].SetDone(in.ID, len(m.Actions))
	}

	if !m.Tx.IsEmpty() {
		m.Tx.SetDone(in.ID, len(m.Actions))
	}

	return true
}

// IsDone check whether BASEChain finished process the tx, all outbound tx had
// been sent and observed
func (m *ObservedTxVoter) IsDone() bool {
	return len(m.Actions) <= len(m.OutTxs)
}

// Add is trying to add the given observed tx into the voter , if the signer
// already sign , they will not add twice , it simply return false
func (m *ObservedTxVoter) Add(observedTx ObservedTx, signer cosmos.AccAddress) bool {
	// check if this signer has already signed, no take backs allowed
	votedIdx := -1
	for idx, transaction := range m.Txs {
		if !transaction.Equals(observedTx) {
			continue
		}
		votedIdx = idx
		// check whether the signer is already in the list
		for _, siggy := range transaction.GetSigners() {
			if siggy.Equals(signer) {
				return false
			}
		}

	}
	if votedIdx != -1 {
		return m.Txs[votedIdx].Sign(signer)
	}
	observedTx.Signers = []string{signer.String()}
	m.Txs = append(m.Txs, observedTx)
	return true
}

// HasConsensus is to check whether the tx with finalise = false in this ObservedTxVoter reach consensus
// if ObservedTxVoter HasFinalised , then this function will return true as well
func (m *ObservedTxVoter) HasConsensus(nodeAccounts NodeAccounts) bool {
	consensusTx := m.GetTx(nodeAccounts)
	return !consensusTx.IsEmpty()
}

// HasFinalised is to check whether the tx with finalise = true  reach super majority
func (m *ObservedTxVoter) HasFinalised(nodeAccounts NodeAccounts) bool {
	finalTx := m.GetTx(nodeAccounts)
	if finalTx.IsEmpty() {
		return false
	}
	return finalTx.IsFinal()
}

// GetTx return the tx that has super majority
func (m *ObservedTxVoter) GetTx(nodeAccounts NodeAccounts) ObservedTx {
	if !m.Tx.IsEmpty() && m.Tx.IsFinal() {
		return m.Tx
	}
	finalTx := m.getConsensusTx(nodeAccounts, true)
	if !finalTx.IsEmpty() {
		m.Tx = finalTx
	} else {
		discoverTx := m.getConsensusTx(nodeAccounts, false)
		if !discoverTx.IsEmpty() {
			m.Tx = discoverTx
		}
	}
	return m.Tx
}

func (m *ObservedTxVoter) getConsensusTx(accounts NodeAccounts, final bool) ObservedTx {
	for _, txFinal := range m.Txs {
		voters := make(map[string]bool)
		if txFinal.IsFinal() != final {
			continue
		}
		for _, txIn := range m.Txs {
			if txIn.IsFinal() != final {
				continue
			}
			if !txFinal.Tx.EqualsEx(txIn.Tx) {
				continue
			}
			for _, signer := range txIn.GetSigners() {
				_, exist := voters[signer.String()]
				if !exist && accounts.IsNodeKeys(signer) {
					voters[signer.String()] = true
				}
			}
		}
		if HasSuperMajority(len(voters), len(accounts)) {
			return txFinal
		}
	}
	return ObservedTx{}
}

// HasConsensusV135 is HasConsensus tallied with EqualsConsensus (see GetTxV135).
func (m *ObservedTxVoter) HasConsensusV135(nodeAccounts NodeAccounts) bool {
	consensusTx := m.GetTxV135(nodeAccounts)
	return !consensusTx.IsEmpty()
}

// HasFinalisedV135 is HasFinalised tallied with EqualsConsensus (see GetTxV135).
func (m *ObservedTxVoter) HasFinalisedV135(nodeAccounts NodeAccounts) bool {
	finalTx := m.GetTxV135(nodeAccounts)
	if finalTx.IsEmpty() {
		return false
	}
	return finalTx.IsFinal()
}

// GetTxV135 is GetTx with signers tallied across candidates by EqualsConsensus,
// which includes the aggregator metadata. Add partitions candidates on the full
// Equals (aggregator included), but getConsensusTx tallies them on Tx.EqualsEx
// alone and returns the first-inserted candidate of the winning class, so an
// observation with forged aggregator metadata submitted first would inherit the
// honest signers' quorum.
func (m *ObservedTxVoter) GetTxV135(nodeAccounts NodeAccounts) ObservedTx {
	if !m.Tx.IsEmpty() && m.Tx.IsFinal() {
		return m.Tx
	}
	finalTx := m.getConsensusTxV135(nodeAccounts, true)
	if !finalTx.IsEmpty() {
		m.Tx = finalTx
	} else {
		discoverTx := m.getConsensusTxV135(nodeAccounts, false)
		if !discoverTx.IsEmpty() {
			m.Tx = discoverTx
		}
	}
	return m.Tx
}

func (m *ObservedTxVoter) getConsensusTxV135(accounts NodeAccounts, final bool) ObservedTx {
	for _, txFinal := range m.Txs {
		voters := make(map[string]bool)
		if txFinal.IsFinal() != final {
			continue
		}
		for _, txIn := range m.Txs {
			if txIn.IsFinal() != final {
				continue
			}
			if !txFinal.EqualsConsensus(txIn) {
				continue
			}
			for _, signer := range txIn.GetSigners() {
				_, exist := voters[signer.String()]
				if !exist && accounts.IsNodeKeys(signer) {
					voters[signer.String()] = true
				}
			}
		}
		if HasSuperMajority(len(voters), len(accounts)) {
			return txFinal
		}
	}
	return ObservedTx{}
}

// AddV136 is Add with candidates partitioned by ObservedTx.EqualsV136. Add
// partitions on ObservedTx.Equals, which compares addresses and the memo case
// insensitively, so an observation that changes only the case of a SOL
// address (the sender, or a destination in the memo) would collect the honest
// signers' votes and, submitted first, become the consensus tx.
func (m *ObservedTxVoter) AddV136(observedTx ObservedTx, signer cosmos.AccAddress) bool {
	// check if this signer has already signed, no take backs allowed
	votedIdx := -1
	for idx, transaction := range m.Txs {
		if !transaction.EqualsV136(observedTx) {
			continue
		}
		votedIdx = idx
		// check whether the signer is already in the list
		for _, siggy := range transaction.GetSigners() {
			if siggy.Equals(signer) {
				return false
			}
		}
	}
	if votedIdx != -1 {
		return m.Txs[votedIdx].Sign(signer)
	}
	observedTx.Signers = []string{signer.String()}
	m.Txs = append(m.Txs, observedTx)
	return true
}

// HasConsensusV136 is HasConsensusV135 tallied with EqualsConsensusV136.
func (m *ObservedTxVoter) HasConsensusV136(nodeAccounts NodeAccounts) bool {
	consensusTx := m.GetTxV136(nodeAccounts)
	return !consensusTx.IsEmpty()
}

// HasFinalisedV136 is HasFinalisedV135 tallied with EqualsConsensusV136.
func (m *ObservedTxVoter) HasFinalisedV136(nodeAccounts NodeAccounts) bool {
	finalTx := m.GetTxV136(nodeAccounts)
	if finalTx.IsEmpty() {
		return false
	}
	return finalTx.IsFinal()
}

// GetTxV136 is GetTxV135 with signers tallied by EqualsConsensusV136, so a
// case variant of a SOL tx id or address, or of the memo, never shares the
// quorum of the observation the honest signers voted for.
func (m *ObservedTxVoter) GetTxV136(nodeAccounts NodeAccounts) ObservedTx {
	if !m.Tx.IsEmpty() && m.Tx.IsFinal() {
		return m.Tx
	}
	finalTx := m.getConsensusTxV136(nodeAccounts, true)
	if !finalTx.IsEmpty() {
		m.Tx = finalTx
	} else {
		discoverTx := m.getConsensusTxV136(nodeAccounts, false)
		if !discoverTx.IsEmpty() {
			m.Tx = discoverTx
		}
	}
	return m.Tx
}

func (m *ObservedTxVoter) getConsensusTxV136(accounts NodeAccounts, final bool) ObservedTx {
	for _, txFinal := range m.Txs {
		voters := make(map[string]bool)
		if txFinal.IsFinal() != final {
			continue
		}
		for _, txIn := range m.Txs {
			if txIn.IsFinal() != final {
				continue
			}
			if !txFinal.EqualsConsensusV136(txIn) {
				continue
			}
			for _, signer := range txIn.GetSigners() {
				_, exist := voters[signer.String()]
				if !exist && accounts.IsNodeKeys(signer) {
					voters[signer.String()] = true
				}
			}
		}
		if HasSuperMajority(len(voters), len(accounts)) {
			return txFinal
		}
	}
	return ObservedTx{}
}

// SetReverted set all the tx status to `Reverted` , only when a relevant errata tx had been processed
func (m *ObservedTxVoter) SetReverted() {
	m.setStatus(Status_reverted)
	m.Reverted = true
}

func (m *ObservedTxVoter) setStatus(toStatus Status) {
	for _, item := range m.Txs {
		item.Status = toStatus
	}
	if !m.Tx.IsEmpty() {
		m.Tx.Status = toStatus
	}
}

// SetDone set all the tx status to `done`
// usually the status will be set to done once the outbound tx get observed and processed
// there are some situation , it doesn't have outbound , those will need to set manually
func (m *ObservedTxVoter) SetDone() {
	m.setStatus(Status_done)
}

// MarshalJSON marshal Status to JSON in string form
func (x Status) MarshalJSON() ([]byte, error) {
	return json.Marshal(x.String())
}

// UnmarshalJSON convert string form back to Status
func (x *Status) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if val, ok := Status_value[s]; ok {
		*x = Status(val)
		return nil
	}
	return fmt.Errorf("%s is not a valid status", s)
}

func (txs ObservedTxs) Contains(tx ObservedTx) bool {
	for _, item := range txs {
		if item.Equals(tx) {
			return true
		}
	}
	return false
}

// NewStreamingRefundMetadata create a new instance of StreamingRefundMetadata
func NewStreamingRefundMetadata(height int64, amount cosmos.Uint, partial bool, reason string) *StreamingRefundMetadata {
	return &StreamingRefundMetadata{
		Height:  height,
		Amount:  amount,
		Partial: partial,
		Reason:  reason,
	}
}
