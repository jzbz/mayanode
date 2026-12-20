package zcash

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/blang/semver"
	"github.com/btcsuite/btcd/btcjson"
	. "gopkg.in/check.v1"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
)

// These tests pin when a payout can end up with zero change. Selection funds
// amount + MaxGas and paymentInputCap keeps the ZIP-317 fee at or under
// MaxGas, so change = inputs - amount - fee >= MaxGas - fee. Change is zero
// only when the fee equals MaxGas and the selected inputs sum to exactly
// amount + MaxGas. A shielded payout's fee rises with every input, so for it
// that is only at the cap; it is refused before anything is reserved, and
// consolidation clears it. A transparent payout's fee is flat while its
// outputs outweigh its inputs, so it can reach zero change below the cap; it
// still has a transparent output and is built as usual.

// zeroChangeView is a vault whose confirmed inputs and dust-proof
// transactions the test can change between attempts.
type zeroChangeView struct {
	inputs       []rpc.Utxo
	transactions map[string]*btcjson.TxRawResult
	script       string
	next         int
}

// zeroChangeFixture serves the vault inputs at an agreed ZEC reference of 1420
// and a local tip of 1450, with Sapling outputs allowed. The returned bridge's
// version picks the fee rule: 1.135.5 the original ZIP-317 rule, 1.136.0
// the ZIP 2009 revision.
func (s *ZcashSuite) zeroChangeFixture(c *C) (*zeroChangeView, *saplingGateBridge, func()) {
	pubKey, err := s.client.nodePubKey.Bytes()
	c.Assert(err, IsNil)
	script, err := createP2PKHScript(pubKey)
	c.Assert(err, IsNil)
	view := &zeroChangeView{transactions: make(map[string]*btcjson.TxRawResult), script: script}

	restoreMimir := s.withShieldedMimir(map[string]int64{"MaxUTXOsToSpend": maxUTXOsToSpend})
	original := s.client.bridge
	bridge := &saplingGateBridge{
		inputSelectionVersionBridge: &inputSelectionVersionBridge{
			outboundHeightBridge: &outboundHeightBridge{MayachainBridge: original, sharedHeight: 1420},
			version:              semver.MustParse("1.135.5"),
		},
		mimir:       -1,
		latestMimir: -1,
	}
	s.client.bridge = bridge
	restoreRPC := s.lifecycleRPC(c, func(method string, params []json.RawMessage) (any, bool) {
		switch method {
		case "getaddressutxos":
			return view.inputs, true
		case "getblockcount":
			return int64(1450), true
		case "getrawtransaction":
			var id string
			c.Assert(json.Unmarshal(params[0], &id), IsNil)
			if tx, ok := view.transactions[id]; ok {
				return tx, true
			}
			return rpcErrorResponse{-5, "unexpected dust proof transaction"}, true
		}
		return nil, false
	})
	return view, bridge, func() {
		restoreRPC()
		s.client.bridge = original
		restoreMimir()
	}
}

func (v *zeroChangeView) txid() string {
	v.next++
	return fmt.Sprintf("%064x", v.next)
}

// add appends a confirmed vault input.
func (v *zeroChangeView) add(value, height int64) rpc.Utxo {
	utxo := rpc.Utxo{Txid: v.txid(), Script: v.script, Value: value, Height: height}
	v.inputs = append(v.inputs, utxo)
	return utxo
}

// addDust appends a confirmed dust input. Own change (its creating tx spends a
// vault input) is selectable; other dust is skipped by selection.
func (v *zeroChangeView) addDust(value, height int64, ownChange bool) rpc.Utxo {
	utxo := v.add(value, height)
	creating := &btcjson.TxRawResult{
		Txid: utxo.Txid,
		Vout: []btcjson.Vout{{N: 0, ScriptPubKey: btcjson.ScriptPubKeyResult{Hex: v.script}}},
	}
	if ownChange {
		previous := v.txid()
		v.transactions[previous] = &btcjson.TxRawResult{
			Txid: previous,
			Vout: []btcjson.Vout{{N: 0}, {N: 1, ScriptPubKey: btcjson.ScriptPubKeyResult{Hex: v.script}}},
		}
		creating.Vin = []btcjson.Vin{{Txid: previous, Vout: 1}}
	}
	v.transactions[utxo.Txid] = creating
	return utxo
}

// spend removes the inputs a confirmed transaction spent.
func (v *zeroChangeView) spend(inputs []zec.Utxo) {
	spent := make(map[string]bool, len(inputs))
	for _, input := range inputs {
		spent[formatUtxoKey(input.Txid, input.Vout)] = true
	}
	kept := v.inputs[:0]
	for _, input := range v.inputs {
		if !spent[formatUtxoKey(input.Txid, input.Vout)] {
			kept = append(kept, input)
		}
	}
	v.inputs = kept
}

// zeroChangeStep returns the fee of one more input for a shielded receiver,
// after checking that the shielded fee rises with every input.
func zeroChangeStep(c *C, fee func(uint64) (uint64, error)) uint64 {
	previous, err := fee(1)
	c.Assert(err, IsNil)
	step := uint64(0)
	for inputs := uint64(2); inputs <= 100; inputs++ {
		current, feeErr := fee(inputs)
		c.Assert(feeErr, IsNil)
		c.Assert(current > previous, Equals, true, Commentf("shielded fee flat at %d inputs", inputs))
		step = current - previous
		previous = current
	}
	return step
}

// zeroChangeRand is a fixed-seed splitmix64, so every run checks the same cases.
type zeroChangeRand struct{ state uint64 }

func (r *zeroChangeRand) next() uint64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// between returns a value in [low, high].
func (r *zeroChangeRand) between(low, high int64) int64 {
	return low + int64(r.next()%uint64(high-low+1))
}

func (s *ZcashSuite) zeroChangePayout(dest, memo string, amount, maxGas uint64) stypes.TxOutItem {
	tx := s.lifecycleOutbound()
	tx.ToAddress = common.Address(dest)
	tx.Memo = memo
	tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(amount)))
	tx.MaxGas = common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(maxGas))}
	return tx
}

// zeroChangeRule is the fee rule the builder uses for version at target 1421.
func (s *ZcashSuite) zeroChangeRule(version semver.Version) zec.Zip317FeeRule {
	return zip317FeeRule(version, s.client.getChainCfg().Net, 1421)
}

func (s *ZcashSuite) zeroChangeFee(rule zec.Zip317FeeRule, dest, memo string) func(uint64) (uint64, error) {
	net := s.client.getChainCfg().Net
	return func(inputs uint64) (uint64, error) {
		return rule.CalculateOutboundFee(inputs, dest, memo, true, 1421, net)
	}
}

// zeroChangeVersions covers both fee rules.
func (s *ZcashSuite) zeroChangeVersions(c *C) []semver.Version {
	versions := []semver.Version{semver.MustParse("1.135.5"), semver.MustParse("1.136.0")}
	c.Assert(s.zeroChangeRule(versions[0]), Equals, zec.Zip317Original)
	c.Assert(s.zeroChangeRule(versions[1]), Equals, zec.Zip317Revision2)
	return versions
}

// vaultChange returns the amount ptx pays back to the vault.
func (s *ZcashSuite) vaultChange(c *C, ptx zec.PartialTx) uint64 {
	vault, err := s.client.nodePubKey.GetAddress(common.ZECChain)
	c.Assert(err, IsNil)
	change := uint64(0)
	for _, output := range ptx.Outputs[1:] {
		c.Assert(output.Address, Equals, vault.String())
		change += output.Amount
	}
	return change
}

// assertNothingReserved checks a refused payout left no reservation and no
// pending input behind.
func (s *ZcashSuite) assertNothingReserved(c *C, tx stypes.TxOutItem, inputs []rpc.Utxo, comment CommentInterface) {
	_, keys, err := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
	c.Assert(err, IsNil)
	c.Assert(keys, HasLen, 0, comment)
	for _, input := range inputs {
		pending, pendingErr := s.client.temporalStorage.IsUtxoPending(formatUtxoKey(input.Txid, input.Vout))
		c.Assert(pendingErr, IsNil)
		c.Assert(pending, Equals, false, comment)
	}
}

// (a) A Sapling payout whose oldest cap inputs sum to exactly amount + MaxGas,
// with the fee at the cap equal to MaxGas, has zero change. It is refused on
// every attempt without a checkpoint or a reservation. A consolidation, or
// another payout that spends the oldest inputs, changes the selection, and
// the next attempt builds with transparent change. Both fee rules.
func (s *ZcashSuite) TestShieldedZeroChangeOnlyAtCapAndClearedByConsolidation(c *C) {
	view, bridge, restore := s.zeroChangeFixture(c)
	defer restore()
	for _, version := range s.zeroChangeVersions(c) {
		bridge.version = version
		s.shieldedZeroChangeAtCap(c, view, s.zeroChangeRule(version))
	}
}

func (s *ZcashSuite) shieldedZeroChangeAtCap(c *C, view *zeroChangeView, rule zec.Zip317FeeRule) {
	_, _, _, sapling, _ := s.zecGateDestinations(c)
	memo := "OUT:" + testOutboundTxIDHex
	fee := s.zeroChangeFee(rule, sapling, memo)
	networkFee, err := getMaxGasForInputs(maxUTXOsToSpend, rule)
	c.Assert(err, IsNil)
	posted := networkFee * 3 / 2 // the MaxGas MAYA grants today
	capped := paymentInputCap(posted, fee)
	c.Assert(capped > maxUTXOsToSpend, Equals, true)
	// Change can be zero only when MaxGas is exactly the fee at the cap.
	maxGas, err := fee(uint64(capped))
	c.Assert(err, IsNil)
	c.Assert(paymentInputCap(maxGas, fee), Equals, capped)
	if rule == zec.Zip317Original {
		c.Assert(maxGas, Equals, posted) // today's MaxGas is such a fee
	}

	// (c) One more input is never affordable at the cap: its fee is over
	// MaxGas, so the builder would clamp and underpay it.
	pastCap, err := fee(uint64(capped) + 1)
	c.Assert(err, IsNil)
	c.Assert(pastCap > maxGas, Equals, true)

	const value = 1_000_000
	amount := uint64(capped)*value - maxGas
	setup := func(view *zeroChangeView) []rpc.Utxo {
		view.inputs = nil
		prefix := make([]rpc.Utxo, 0, capped)
		for i := int64(0); i < capped; i++ {
			prefix = append(prefix, view.add(value, 1100+i))
		}
		for i := int64(0); i < 4; i++ {
			view.add(1_234_567, 1300+i) // younger inputs of another size
		}
		return prefix
	}

	refuse := func(view *zeroChangeView, prefix []rpc.Utxo, label string) stypes.TxOutItem {
		tx := s.zeroChangePayout(sapling, memo, amount, maxGas)
		comment := Commentf("%s, fee rule %v", label, rule)
		// Selection lands exactly at the cap with inputs = amount + MaxGas.
		selected, selErr := s.client.selectZecUtxos(tx.VaultPubKey, s.client.getZECPaymentAmount(tx), 1420, false, capped)
		c.Assert(selErr, IsNil, comment)
		c.Assert(inputSelectionKeys(selected), DeepEquals, inputSelectionKeys(prefix), comment)
		for attempt := 0; attempt < 2; attempt++ { // deterministic: same refusal every time
			signed, checkpoint, observation, signErr := s.client.SignTx(tx, 1234)
			c.Assert(signErr, ErrorMatches, ".*refuse to build ZEC payout to .* with no transparent output \\(1 outputs\\).*", comment)
			c.Assert(signed, IsNil, comment)
			c.Assert(checkpoint, IsNil, comment)
			c.Assert(observation, IsNil, comment)
			s.assertNothingReserved(c, tx, view.inputs, comment)
		}
		return tx
	}

	expectChange := func(tx stypes.TxOutItem, label string) {
		ptx, checkpoint, buildErr := s.client.buildPtx(tx, 1234)
		c.Assert(buildErr, IsNil, Commentf("%s", label))
		c.Assert(checkpoint, NotNil)
		c.Assert(hasTransparentOutput(ptx, s.client.getChainCfg().Net), Equals, true)
		change := s.vaultChange(c, ptx)
		c.Assert(change > 0, Equals, true, Commentf("%s", label))
		c.Assert(ptx.Fee <= maxGas, Equals, true)
		s.client.cleanupPendingReservation(tx)
	}

	// Consolidation: the refusal reserved nothing, the vault holds at least
	// MaxUTXOsToSpend inputs, so consolidateUTXOs selects the oldest of them
	// and builds. Once it confirms, the payout builds with change.
	prefix := setup(view)
	tx := refuse(view, prefix, "before consolidation")
	consolidating, err := s.client.selectZecUtxos(s.client.nodePubKey, cosmos.ZeroUint(), 1420, true, 0)
	c.Assert(err, IsNil)
	c.Assert(int64(len(consolidating)) >= s.client.getMaximumUtxosToSpend(), Equals, true) // consolidateUTXOs' trigger
	c.Assert(inputSelectionKeys(consolidating), DeepEquals, inputSelectionKeys(prefix[:len(consolidating)]))
	total := uint64(0)
	for _, input := range consolidating {
		total += uint64(input.Value)
	}
	vault, err := s.client.nodePubKey.GetAddress(common.ZECChain)
	c.Assert(err, IsNil)
	consolidation := stypes.TxOutItem{
		Chain:       common.ZECChain,
		ToAddress:   vault,
		VaultPubKey: s.client.nodePubKey,
		Coins:       common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(total))},
		Memo:        mem.NewConsolidateMemo().String(),
	}
	merged, _, err := s.client.buildPtx(consolidation, 1234)
	c.Assert(err, IsNil)
	s.client.cleanupPendingReservation(consolidation)
	c.Assert(merged.Inputs, HasLen, len(consolidating))
	view.spend(merged.Inputs)
	view.add(int64(merged.Outputs[0].Amount), 1449)
	expectChange(tx, "after consolidation")

	// Another payout of the vault: it spends the oldest inputs the refusal
	// left unreserved. Once it confirms, the payout builds with change.
	prefix = setup(view)
	tx = refuse(view, prefix, "before another payout")
	transparent := s.zeroChangePayout(s.lifecycleOutbound().ToAddress.String(), memo, 3_000_000, maxGas)
	other, _, err := s.client.buildPtx(transparent, 1234)
	c.Assert(err, IsNil)
	s.client.cleanupPendingReservation(transparent)
	c.Assert(other.Inputs[0].Txid, Equals, prefix[0].Txid)
	view.spend(other.Inputs)
	view.add(int64(s.vaultChange(c, other)), 1449)
	expectChange(tx, "after another payout")
}

// (b) Random vaults (sizes, values, own and foreign dust), amounts (many
// landing exactly on amount + MaxGas), MaxGas around the posted value,
// payouts and refunds, transparent, Sapling and shielded UA receivers, all
// through the real selection and fee path. Change is always at least
// MaxGas - fee and is zero only with the fee equal to MaxGas. For a shielded
// receiver that is only at the cap, where the payout is refused with nothing
// reserved; below the cap it always has change. A transparent receiver can
// reach zero change below the cap only where its fee is flat, and is built. Cases alternate between the two fee rules.
func (s *ZcashSuite) TestZeroChangeOnlyAtCapProperty(c *C) {
	transparent, _, _, sapling, shieldedUA := s.zecGateDestinations(c)
	versions := s.zeroChangeVersions(c)
	net := s.client.getChainCfg().Net
	view, bridge, restore := s.zeroChangeFixture(c)
	defer restore()
	steps := make(map[zec.Zip317FeeRule]int64, len(versions))
	for _, version := range versions {
		rule := s.zeroChangeRule(version)
		memo0 := "OUT:" + testOutboundTxIDHex
		zeroChangeStep(c, s.zeroChangeFee(rule, shieldedUA, memo0))
		steps[rule] = int64(zeroChangeStep(c, s.zeroChangeFee(rule, sapling, memo0)))
	}

	rng := &zeroChangeRand{state: 20261217}
	dests := []string{transparent, sapling, shieldedUA}
	memos := []string{"OUT:" + testOutboundTxIDHex, "REFUND:" + testOutboundTxIDHex}
	counts := map[string]int{}
	// Each built Sapling payout runs the Rust builder, so the case count is
	// kept small and most amounts are aimed at the exact-sum boundary.
	for i := 0; i < 150; i++ {
		bridge.version = versions[i%len(versions)]
		rule := s.zeroChangeRule(bridge.version)
		networkFee, err := getMaxGasForInputs(maxUTXOsToSpend, rule)
		c.Assert(err, IsNil)
		posted := int64(networkFee * 3 / 2)
		step := steps[rule]
		dest := dests[rng.between(0, int64(len(dests)-1))]
		memo := memos[rng.between(0, int64(len(memos)-1))]
		var maxGas uint64
		switch rng.between(0, 5) {
		case 0:
			maxGas = uint64(posted)
		case 1:
			maxGas = uint64(posted + rng.between(-1, 1))
		case 2, 3:
			// A whole number of marginal fees inside [posted/2, 2*posted].
			maxGas = uint64(rng.between((posted/2+step-1)/step, 2*posted/step) * step)
		default:
			maxGas = uint64(rng.between(posted/2, 2*posted))
		}
		fee := s.zeroChangeFee(rule, dest, memo)
		capped := paymentInputCap(maxGas, fee)
		// (c) at every cap, one more input costs more than MaxGas.
		pastCap, feeErr := fee(uint64(capped) + 1)
		c.Assert(feeErr, IsNil)
		c.Assert(pastCap > maxGas, Equals, true)

		view.inputs, view.transactions = nil, make(map[string]*btcjson.TxRawResult)
		var selectable []int64
		count := rng.between(1, capped+6)
		if rng.between(0, 1) == 0 {
			count = rng.between(capped+2, 2*capped) // enough inputs to reach the cap
		}
		for j := int64(0); j < count; j++ {
			height := 1000 + j
			switch rng.between(0, 5) {
			case 0:
				value := rng.between(1, 9_999)
				view.addDust(value, height, true)
				selectable = append(selectable, value)
			case 1:
				view.addDust(rng.between(1, 9_999), height, false)
			default:
				value := rng.between(10_000, 3_000_000)
				view.add(value, height)
				selectable = append(selectable, value)
			}
		}
		var amount int64
		if mode := rng.between(0, 4); mode > 0 && len(selectable) > 0 {
			// Land exactly on amount + MaxGas after k selectable inputs, often at the cap.
			k := rng.between(1, int64(len(selectable)))
			if mode >= 2 && int64(len(selectable)) >= capped {
				k = capped
			}
			sum := int64(0)
			for _, value := range selectable[:k] {
				sum += value
			}
			amount = sum - int64(maxGas) + rng.between(-1, 1)*rng.between(0, 1)
		} else {
			amount = rng.between(1, 20_000_000)
		}
		if amount <= 0 {
			counts["skipped"]++
			continue
		}

		tx := s.zeroChangePayout(dest, memo, uint64(amount), maxGas)
		comment := Commentf("case %d rule %v dest %s memo %s amount %d maxGas %d cap %d inputs %d", i, rule, dest[:8], memo[:4], amount, maxGas, capped, count)
		ptx, checkpoint, buildErr := s.client.buildPtx(tx, 1234)
		switch {
		case buildErr == nil:
			n := uint64(len(ptx.Inputs))
			expected, feeErr := fee(n)
			c.Assert(feeErr, IsNil)
			c.Assert(ptx.Fee, Equals, expected, comment) // never clamped
			c.Assert(ptx.Fee <= maxGas, Equals, true, comment)
			c.Assert(int64(n) <= capped, Equals, true, comment)
			change := s.vaultChange(c, ptx)
			c.Assert(change >= maxGas-ptx.Fee, Equals, true, comment)
			if !zec.IsTransparentReceiver(dest, net) {
				c.Assert(change > 0, Equals, true, comment)
			}
			if change == 0 {
				c.Assert(ptx.Fee, Equals, maxGas, comment)
				c.Assert(zec.IsTransparentReceiver(dest, net), Equals, true, comment)
				counts["built, zero change, transparent receiver"]++
				if int64(n) < capped {
					// Only where the transparent fee is flat.
					next, nextErr := fee(n + 1)
					c.Assert(nextErr, IsNil)
					c.Assert(next, Equals, ptx.Fee, comment)
					counts["built, zero change below the cap, flat transparent fee"]++
				}
			} else {
				counts["built with change"]++
			}
			s.client.cleanupPendingReservation(tx)
		case strings.Contains(buildErr.Error(), "with no transparent output"):
			c.Assert(checkpoint, IsNil, comment)
			s.assertNothingReserved(c, tx, view.inputs, comment)
			selected, selErr := s.client.selectZecUtxos(tx.VaultPubKey, s.client.getZECPaymentAmount(tx), 1420, false, capped)
			c.Assert(selErr, IsNil, comment)
			total := uint64(0)
			for _, input := range selected {
				total += uint64(input.Value)
			}
			refusedFee, feeErr := fee(uint64(len(selected)))
			c.Assert(feeErr, IsNil)
			c.Assert(int64(len(selected)), Equals, capped, comment)
			c.Assert(refusedFee, Equals, maxGas, comment)
			c.Assert(total, Equals, uint64(amount)+maxGas, comment)
			c.Assert(zec.IsTransparentReceiver(dest, net), Equals, false, comment)
			counts["refused, zero change at cap"]++
			receiver := "shielded UA"
			if dest == sapling {
				receiver = "sapling"
			}
			kind, _, _ := strings.Cut(memo, ":")
			counts["refused to "+receiver]++
			counts["refused "+kind]++
			counts[fmt.Sprintf("refused under fee rule %v", rule)]++
		case strings.Contains(buildErr.Error(), "by the gas limit"):
			c.Assert(checkpoint, IsNil, comment)
			s.assertNothingReserved(c, tx, view.inputs, comment)
			counts["capped, needs consolidation"]++
		case strings.Contains(buildErr.Error(), "insufficient confirmed ZEC inputs"):
			counts["insufficient"]++
		default:
			c.Fatalf("unexpected build error: %v (%s)", buildErr, comment.CheckCommentString())
		}
	}
	c.Logf("zero change property cases: %v", counts)
	// The interesting outcomes all occurred.
	c.Assert(counts["refused, zero change at cap"] > 0, Equals, true)
	c.Assert(counts["refused to sapling"] > 0, Equals, true)
	c.Assert(counts["refused to shielded UA"] > 0, Equals, true)
	c.Assert(counts["refused OUT"] > 0, Equals, true)
	c.Assert(counts["refused REFUND"] > 0, Equals, true)
	c.Assert(counts[fmt.Sprintf("refused under fee rule %v", zec.Zip317Original)] > 0, Equals, true)
	c.Assert(counts[fmt.Sprintf("refused under fee rule %v", zec.Zip317Revision2)] > 0, Equals, true)
	c.Assert(counts["built, zero change, transparent receiver"] > 0, Equals, true)
	c.Assert(counts["built with change"] > 40, Equals, true)
	c.Assert(counts["capped, needs consolidation"] > 0, Equals, true)
}
