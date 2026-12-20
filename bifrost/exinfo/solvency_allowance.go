package exinfo

import (
	"fmt"

	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// solvencyAllowances lists, per chain and vault, an amount that is added to
// the wallet balance in the vault's solvency report.
//
// 2026-11-16, THOR: MAYAChain's record of two vaults is too high by fifteen
// payouts it never recorded and their gas (observer.droppedObservations lists
// them). Without the allowance every solvency report would halt THOR for that
// known gap.
//
// Decision of 2026-11-16: the check runs with a known, bounded slack until
// 1.136.0. MAYAChain deducts the outbounds queued on a vault from what the
// vault should hold, and the ten refunds the signer holds back stay queued.
// A shortfall up to the held refunds queued on the vault at the time (about
// 6,000 to 18,000 RUNE per vault, 39,434 RUNE for all ten), plus 1% of the
// larger reported amount, therefore does not halt THOR. Manual checks of the
// vault balances still see it. The alternatives were turned down:
//   - Reporting the bare wallet keeps THOR halted, or the check stopped,
//     until 1.136.0.
//   - Subtracting the held refunds queued on the vault: each one moves to
//     another vault every 300 blocks, and MAYAChain judges a report at the
//     block where a third of the reports have arrived, which bifrost cannot
//     know. A refund that moves in between makes the report too low, and a
//     third of the nodes agreeing on that halts THOR, so THOR would halt and
//     reopen again and again.
//   - Subtracting only the held refunds that stay on the vault for the next
//     100 blocks or so, as a buffer, would cut the slack by about two thirds
//     and make a false halt much less likely, but not impossible: MAYAChain
//     sets no limit on how late a report reaches its third. It would also add
//     a queue read to every report and more logic to an emergency patch that
//     is needed for a few days.
//
// The 1.136.0 upgrade that ends the allowance removes the held refunds and
// corrects the record, so the slack ends with it.
//
// The amounts are the payouts plus 0.02 RUNE of gas each: thirteen from
// ...3tcm, two from ...8zt8.
//
// TODO: Remove in the first release after network version 1.136.0 is active
// (1.137.0 or later), with solvencyAllowanceEndVersion, withSolvencyAllowance
// and observer.droppedObservations. The 1.136.0 migration debits the two
// vaults by exactly these amounts and retires the held refunds, which ends the
// slack described above. The 1.136.0 binary must keep the allowance: it runs
// on mainnet before the network switches to 1.136.0, and without it the
// upgraded nodes would report the uncorrected shortfall, which halts THOR once
// a third of the nodes have upgraded.
var solvencyAllowances = map[common.Chain]map[string]common.Coin{
	common.THORChain: {
		"mayapub1addwnpepqtlu5fw4kfy263rvhlxe8gjfqtgymjd0avtscrekcdfyarh8qrgju0n3tcm": common.NewCoin(common.RUNEAsset, cosmos.NewUint(39440_68245687)),
		"mayapub1addwnpepqg23aru50fek4rkyxzh6dnxesw2fl4jjl3vuz3r6ytqffrv79shjsm28zt8": common.NewCoin(common.RUNEAsset, cosmos.NewUint(4706_87262533)),
	},
}

// solvencyAllowanceEndVersion is the network version from which the allowances
// no longer apply. The MAYAChain upgrade that debits the two vaults has to
// take effect at exactly this version: later, and THOR halts for the known gap
// again; earlier, and the reports overstate the wallets by the allowance.
var solvencyAllowanceEndVersion = semver.MustParse("1.136.0")

// withSolvencyAllowance returns the wallet coins to report for the vault: the
// coins of the wallet, plus the vault's allowance while it applies.
//
// Without the network version it returns an error and the vault is not
// reported. Reporting the bare wallet would add a vote for a halt: a third of
// the active nodes reporting the same shortfall halts the chain.
func (r *solvencyReporter) withSolvencyAllowance(pubKey common.PubKey, coins common.Coins) (common.Coins, error) {
	allowance, ok := solvencyAllowances[r.client.GetChain()][pubKey.String()]
	if !ok {
		return coins, nil
	}
	version, err := r.mayachainBridge.GetMayachainVersion()
	if err != nil {
		return nil, fmt.Errorf("fail to get network version for the solvency allowance: %w", err)
	}
	if version.GTE(solvencyAllowanceEndVersion) {
		return coins, nil
	}

	result := make(common.Coins, 0, len(coins)+1)
	added := false
	for _, coin := range coins {
		if coin.Asset.Equals(allowance.Asset) {
			coin.Amount = coin.Amount.Add(allowance.Amount)
			added = true
		}
		result = append(result, coin)
	}
	if !added {
		result = append(result, allowance)
	}
	return result, nil
}
