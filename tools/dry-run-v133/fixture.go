//go:build dryrunv133
// +build dryrunv133

package main

import (
	"encoding/json"
	"os"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// v133Fixture is the pre-migration halt state the v133 Go test seeds from.
// It holds exactly the records migrateStoreV133 reads.
type v133Fixture struct {
	Height          int64                     `json:"height"`
	HaltChainGlobal int64                     `json:"halt_chain_global"`
	Pools           []types.Pool              `json:"pools"`
	LinkLPs         []types.LiquidityProvider `json:"link_lps"`
	TradeAccounts   []types.TradeAccount      `json:"trade_accounts"`
	TradeUnits      []types.TradeUnit         `json:"trade_units"`
	AsgardCacao     cosmos.Uint               `json:"asgard_cacao"`
	ReserveCacao    cosmos.Uint               `json:"reserve_cacao"`
	AttackerCacao   cosmos.Uint               `json:"attacker_cacao"`
	SupplyCacao     cosmos.Uint               `json:"supply_cacao"`
	SynthSupply     map[string]cosmos.Uint    `json:"synth_supply"`
	AsgardSynthLink cosmos.Uint               `json:"asgard_synth_link"`
	HonestLPAddr    string                    `json:"honest_lp_addr"`
	AttackerAddr    string                    `json:"attacker_addr"`
	GeneratedBy     string                    `json:"generated_by"`
}

func writeFixture(ctx cosmos.Context, k keeper.Keeper, height int64, poolNames []string, arbLink common.Asset, attacker cosmos.AccAddress, honestLP string) {
	f := v133Fixture{
		Height:       height,
		SynthSupply:  map[string]cosmos.Uint{},
		HonestLPAddr: honestLP,
		AttackerAddr: attacker.String(),
		GeneratedBy:  "go build -tags dryrunv133 ./tools/dry-run-v133 && dry-run-v133 --home=<halt snapshot> --export-fixture=<path>",
	}
	f.HaltChainGlobal, _ = k.GetMimir(ctx, "HaltChainGlobal")
	assets := make([]common.Asset, 0, len(poolNames)+1)
	for _, n := range poolNames {
		a, _ := common.NewAsset(n)
		assets = append(assets, a)
	}
	assets = append(assets, arbLink)
	for _, a := range assets {
		p, err := k.GetPool(ctx, a)
		if err != nil {
			fatal("fixture GetPool %s: %v", a, err)
		}
		f.Pools = append(f.Pools, p)
		syn := a.GetSyntheticAsset()
		if s := k.GetTotalSupply(ctx, syn); !s.IsZero() {
			f.SynthSupply[syn.String()] = s
		}
	}
	for _, addr := range []string{attacker.String(), honestLP} {
		lp, err := k.GetLiquidityProvider(ctx, arbLink, common.Address(addr))
		if err == nil && !lp.Units.IsZero() {
			f.LinkLPs = append(f.LinkLPs, lp)
		}
	}
	for _, n := range mayachain.V133TradeAssets() {
		a, _ := common.NewAsset(n)
		if ta, err := k.GetTradeAccount(ctx, attacker, a); err == nil && !ta.Units.IsZero() {
			f.TradeAccounts = append(f.TradeAccounts, ta)
		}
		if tu, err := k.GetTradeUnit(ctx, a); err == nil {
			f.TradeUnits = append(f.TradeUnits, tu)
		}
	}
	f.AsgardCacao = k.GetRuneBalanceOfModule(ctx, mayachain.AsgardName)
	f.ReserveCacao = k.GetRuneBalanceOfModule(ctx, mayachain.ReserveName)
	f.AttackerCacao = cacaoBalance(k, ctx, attacker)
	f.SupplyCacao = k.GetTotalSupply(ctx, common.BaseNative)
	f.AsgardSynthLink = k.GetBalanceOfModule(ctx, mayachain.AsgardName, arbLink.GetSyntheticAsset().Native())
	out, err := json.MarshalIndent(f, "", " ")
	if err != nil {
		fatal("fixture marshal: %v", err)
	}
	if err := os.WriteFile(*flagFixture, out, 0o644); err != nil {
		fatal("fixture write: %v", err)
	}
}
