package mayachain

import (
	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

// zecWriteDownMinVersion is the network version from which the chaosnet
// scheduled migration writes down the ZEC vault records. Below it the body is
// the KUJI/XRD cleanup that 1.135.4 runs, so a binary of this release computes
// the same state as 1.135.4 at any height armed before every active node has
// upgraded. A 1.135.5 image without this body was published
// (mainnet-1.135.5, sha256:45cd33dd…): it reports the same version, so no
// node may run it when the Mimir is armed. Later releases keep this gate and the helper below unchanged, so a
// node replaying the height at which the write-down ran still runs it.
var zecWriteDownMinVersion = semver.MustParse("1.135.5")

// zecVaultWriteDown is one correction of a vault's recorded ZEC balance. The
// record is set to target only if it currently equals expected.
type zecVaultWriteDown struct {
	pubKey   string
	expected uint64
	target   uint64
}

// writeDownZecVaultRecords lowers recorded ZEC vault balances to their
// on-chain balances after vault spends that bifrost never observed.
//
// It is all-or-nothing and idempotent:
//   - every vault must exist, be an Active vault with no outbound pending
//     within the signing period, and record exactly `expected` ZEC, and
//     `target` must not exceed `expected`; otherwise nothing is written;
//   - after a run the records equal `target`, so a replay of the scheduled
//     migration finds a mismatch and writes nothing.
//
// A skipped run emits a zec_vault_record_writedown_skipped event with the
// reason, so the admin can see on chain that the armed height did nothing.
//
// It touches only vault records. Pools, LP units and trade accounts are
// unchanged: the missing ZEC was counted as unowned vault surplus.
func writeDownZecVaultRecords(ctx cosmos.Context, mgr Manager, writeDowns []zecVaultWriteDown, label string) {
	skip := func(pubKey, reason string, keyvals ...interface{}) {
		ctx.Logger().Error(label+": "+reason+", nothing written", append([]interface{}{"pubkey", pubKey}, keyvals...)...)
		ctx.EventManager().EmitEvent(cosmos.NewEvent("zec_vault_record_writedown_skipped",
			cosmos.NewAttribute("vault", pubKey),
			cosmos.NewAttribute("reason", reason),
		))
	}
	signingPeriod := mgr.GetConstants().GetInt64Value(constants.SigningTransactionPeriod)
	vaults := make([]Vault, 0, len(writeDowns))
	for _, wd := range writeDowns {
		pk, err := common.NewPubKey(wd.pubKey)
		if err != nil {
			skip(wd.pubKey, "invalid vault pubkey", "error", err)
			return
		}
		vault, err := mgr.Keeper().GetVault(ctx, pk)
		if err != nil {
			skip(wd.pubKey, "vault not found", "error", err)
			return
		}
		if vault.Status != ActiveVault {
			skip(wd.pubKey, "vault is not active", "status", vault.Status.String())
			return
		}
		if pending := vault.LenPendingTxBlockHeights(ctx.BlockHeight(), signingPeriod); pending > 0 {
			skip(wd.pubKey, "vault has pending outbounds", "pending", pending)
			return
		}
		recorded := vault.GetCoin(common.ZECAsset).Amount
		if wd.target > wd.expected || !recorded.Equal(cosmos.NewUint(wd.expected)) {
			skip(wd.pubKey, "vault record does not match",
				"recorded", recorded.String(), "expected", wd.expected, "target", wd.target)
			return
		}
		vaults = append(vaults, vault)
	}

	cacheCtx, commit := ctx.CacheContext()
	for i, wd := range writeDowns {
		gap := cosmos.NewUint(wd.expected - wd.target)
		vaults[i].SubFunds(common.NewCoins(common.NewCoin(common.ZECAsset, gap)))
		if err := mgr.Keeper().SetVault(cacheCtx, vaults[i]); err != nil {
			ctx.Logger().Error(label+": fail to save vault, nothing written", "pubkey", wd.pubKey, "error", err)
			return
		}
	}
	commit()

	for _, wd := range writeDowns {
		ctx.EventManager().EmitEvent(cosmos.NewEvent("zec_vault_record_writedown",
			cosmos.NewAttribute("vault", wd.pubKey),
			cosmos.NewAttribute("asset", common.ZECAsset.String()),
			cosmos.NewAttribute("from", cosmos.NewUint(wd.expected).String()),
			cosmos.NewAttribute("to", cosmos.NewUint(wd.target).String()),
			cosmos.NewAttribute("amount", cosmos.NewUint(wd.expected-wd.target).String()),
		))
		ctx.Logger().Info(label+": vault record written down", "pubkey", wd.pubKey, "from", wd.expected, "to", wd.target)
	}
}
