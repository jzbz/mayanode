package types

import (
	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type TypeObservedTxSOLSuite struct{}

var _ = Suite(&TypeObservedTxSOLSuite{})

// Stored SOL out hashes must survive GetOutHashes: SetDone deduplicates on it,
// and the slasher reads it.
func (s TypeObservedTxSOLSuite) TestSOLOutHashes(c *C) {
	tx := GetRandomObservedTx()
	sol := GetRandomSOLTxHash()
	hex := GetRandomTxHash()

	tx.SetDone(sol, 3)
	tx.SetDone(sol, 3) // duplicate: ignored
	tx.SetDone(hex, 3)
	c.Check(tx.OutHashes, DeepEquals, []string{sol.String(), hex.String()})
	c.Check(tx.GetOutHashes(), DeepEquals, common.TxIDs{sol, hex})
	c.Check(tx.GetOutHashes()[0].String(), Equals, sol.String()) // case preserved
	c.Check(tx.IsDone(3), Equals, false)
	c.Check(tx.Status, Equals, Status_incomplete)
}

// solCaseVariant flips the case of one letter of a SOL address, keeping it a
// valid (different) SOL address.
func solCaseVariant(c *C, addr common.Address) common.Address {
	for i := len(addr) - 1; i >= 0; i-- {
		b := []byte(addr.String())
		switch {
		case b[i] >= 'a' && b[i] <= 'z':
			b[i] -= 'a' - 'A'
		case b[i] >= 'A' && b[i] <= 'Z':
			b[i] += 'a' - 'A'
		default:
			continue
		}
		if common.IsValidSOLAddress(string(b)) {
			return common.Address(b)
		}
	}
	c.Fatalf("no case variant for %s", addr)
	return ""
}

// From 1.136.0 a SOL outbound matches its action only on the exact scheduled
// destination: a case variant is another valid account, so AddOutTx must not
// record it (and the handler slashes). Before the gate the case-insensitive
// match recorded it.
func (s TypeObservedTxSOLSuite) TestSOLMatchActionItemExactDestination(c *C) {
	scheduled := GetRandomSOLAddress()
	variant := solCaseVariant(c, scheduled)
	coin := common.NewCoin(common.SOLAsset, cosmos.NewUint(100000000))
	gas := common.Gas{common.NewCoin(common.SOLAsset, cosmos.NewUint(5000))}
	inHash := GetRandomTxHash()
	memo := "OUT:" + inHash.String()
	action := TxOutItem{
		Chain:     common.SOLChain,
		ToAddress: scheduled,
		Coin:      coin,
		Memo:      memo,
		MaxGas:    gas,
		InHash:    inHash,
	}
	from := GetRandomSOLAddress()

	for _, tc := range []struct {
		version  string
		observed common.Address
		matched  bool
	}{
		{"1.135.0", scheduled, true},
		{"1.135.0", variant, true}, // the pre-1.136.0 behaviour, unchanged
		{"1.136.0", scheduled, true},
		{"1.136.0", variant, false},
	} {
		version := semver.MustParse(tc.version)
		out := common.NewTx(GetRandomSOLTxHash(), from, tc.observed, common.Coins{coin}, gas, memo)
		voter := ObservedTxVoter{TxID: inHash, Actions: []TxOutItem{action}}
		comment := Commentf("version %s observed %s", tc.version, tc.observed)
		multipliers := OutboundMaxGasMultipliers{Token: 3, Aggregator: 10}
		c.Check(voter.matchActionItem(out, version, multipliers), Equals, tc.matched, comment)
		c.Check(voter.AddOutTxWithGasHeadroom(out, version, multipliers), Equals, tc.matched, comment)
		c.Check(len(voter.OutTxs) == 1, Equals, tc.matched, comment)
	}
}
