package actors

import (
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/go-multierror"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	openapi "gitlab.com/mayachain/mayanode/openapi/gen"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/mayanode"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// DualLPActor
////////////////////////////////////////////////////////////////////////////////////////

type DualLPActor struct {
	Actor

	asset          common.Asset
	account        *Account
	mayaAddress    common.Address
	mayaAccAddress cosmos.AccAddress
	l1Address      common.Address
	runeAmount     cosmos.Uint
	l1Amount       cosmos.Uint
	prevLPUnits    cosmos.Uint
	prevCacaoValue cosmos.Uint
	prevAssetValue cosmos.Uint
}

func NewDualLPActor(asset common.Asset) *Actor {
	a := &DualLPActor{
		Actor: Actor{
			Name: fmt.Sprintf("DualLP-%s", asset),
			Ops:  []Op{},
		},
		asset: asset,
	}

	// Set chain-specific timeout based on consensus requirements
	// DASH requires additional time for InstantSend + ChainLock confirmations
	// ZEC requires additional time for UTXO confirmations + Rust FFI operations
	// ADA requires additional time for block confirmations and LP processing
	switch asset.Chain {
	case common.DASHChain:
		a.Actor.Timeout = 3 * time.Minute // DASH needs extra time for InstantSend/ChainLock
	case common.ZECChain:
		a.Actor.Timeout = 3 * time.Minute // ZEC needs extra time for UTXO confirmations + Rust FFI
	case common.SOLChain:
		a.Actor.Timeout = 3 * time.Minute // SOL waits for finalized slots + EdDSA keysign
	case common.ADAChain:
		a.Actor.Timeout = 5 * time.Minute // ADA needs extra time for ~20s block times + bifrost scanning + LP processing
	case common.TRONChain:
		a.Actor.Timeout = 6 * time.Minute // TRON is observed from solidified blocks
	default:
		a.Actor.Timeout = time.Minute // Keep default timeout (1 minute) for other chains
	}

	// lock a user that has L1 and CACAO balance
	a.Ops = append(a.Ops, a.acquireUser)

	// deposit 40% of the user CACAO balance (2x the previous 20%)
	a.Ops = append(a.Ops, a.depositCacao)

	// deposit 40% of the user L1 balance to match (2x the previous 20%)
	a.Ops = append(a.Ops, a.depositL1)

	// ensure the lp is created and release the account
	a.Ops = append(a.Ops, a.verifyLP)

	return &a.Actor
}

const (
	dualLPCacaoPercent = uint64(40)
	dualLPL1Percent    = uint64(40)
)

////////////////////////////////////////////////////////////////////////////////////////
// Ops
////////////////////////////////////////////////////////////////////////////////////////

func (a *DualLPActor) acquireUser(config *OpConfig) OpResult {
	for _, user := range config.UserAccounts {
		a.SetLogger(a.Log().With().Str("user", user.Name()).Logger())

		// skip users already being used
		if !user.Acquire() {
			continue
		}

		// skip users that don't have CACAO balance
		mayaAddress, err := user.GetAddress(common.BASEChain)
		if err != nil {
			a.Log().Error().Err(err).Msg("failed to get maya address")
			user.Release()
			continue
		}
		mayaBalances, err := mayanode.GetBalances(mayaAddress)
		if err != nil {
			a.Log().Error().Err(err).Msg("failed to get mayachain balances")
			user.Release()
			continue
		}
		if mayaBalances.GetCoin(common.BaseAsset()).Amount.IsZero() {
			a.Log().Error().Msg("user has no CACAO balance")
			user.Release()
			continue
		}

		// skip users that don't have L1 balance
		l1Acct, err := user.ChainClients[a.asset.Chain].GetAccount(nil)
		if err != nil {
			a.Log().Error().Err(err).Msg("failed to get L1 account")
			user.Release()
			continue
		}
		if l1Acct.Coins.GetCoin(a.asset).Amount.IsZero() {
			a.Log().Error().Msg("user has no L1 balance")
			user.Release()
			continue
		}

		// TODO: skip users that already have a position in this pool

		// get l1 address to store in state context
		l1Address, err := user.GetAddress(a.asset.Chain)
		if err != nil {
			a.Log().Error().Err(err).Msg("failed to get L1 address")
			user.Release()
			continue
		}

		// get maya account address
		mayaAccAddress, err := mayaAddress.AccAddress()
		if err != nil {
			a.Log().Error().Err(err).Msg("failed to get maya acc address")
			user.Release()
			continue
		}

		// set acquired account and amounts in state context
		a.Log().Info().
			Stringer("address", mayaAddress).
			Stringer("l1_address", l1Address).
			Msg("acquired user")
		a.mayaAddress = mayaAddress
		a.mayaAccAddress = mayaAccAddress
		a.l1Address = l1Address
		a.runeAmount = mayaBalances.GetCoin(common.BaseAsset()).Amount.
			MulUint64(dualLPCacaoPercent).
			QuoUint64(100)
		a.l1Amount = l1Acct.Coins.GetCoin(a.asset).Amount.
			MulUint64(dualLPL1Percent).
			QuoUint64(100)

		a.account = user

		// Cache any existing LP state so verification accounts for pre-existing liquidity.
		if err := a.cacheLPBaseline(); err != nil {
			a.Log().Error().Err(err).Msg("failed to cache existing LP state")
			user.Release()
			a.account = nil
			continue
		}

		// TODO: above amounts could check for existing pool and use same exchange rate

		break
	}

	// remain pending if no user is available
	return OpResult{
		Continue: a.account != nil,
	}
}

func (a *DualLPActor) depositL1(config *OpConfig) OpResult {
	// get inbound address
	inboundAddr, _, err := mayanode.GetInboundAddress(a.asset.Chain)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to get inbound address")
		return OpResult{
			Continue: false,
		}
	}

	if inboundAddr.IsEmpty() {
		a.Log().Fatal().Msg("missing inbound address")
	}
	destAddr := inboundAddr

	// create tx out
	memo := fmt.Sprintf("+:%s:%s", a.asset, a.mayaAddress)
	tx := SimTx{
		Chain:     a.asset.Chain,
		ToAddress: destAddr,
		Coin:      common.NewCoin(a.asset, a.l1Amount),
		Memo:      memo,
	}

	client := a.account.ChainClients[a.asset.Chain]

	// sign transaction
	signed, err := client.SignTx(tx)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to sign tx")
		return OpResult{
			Continue: false,
		}
	}

	// broadcast transaction
	txid, err := client.BroadcastTx(signed)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to broadcast tx")
		return OpResult{
			Continue: false,
		}
	}

	a.Log().Info().Str("txid", txid).Msg("broadcasted L1 add liquidity tx")
	return OpResult{
		Continue: true,
	}
}

func (a *DualLPActor) depositCacao(config *OpConfig) OpResult {
	memo := fmt.Sprintf("+:%s:%s", a.asset, a.l1Address)
	deposit := types.NewMsgDeposit(
		common.NewCoins(common.NewCoin(common.BaseAsset(), a.runeAmount)),
		memo,
		a.mayaAccAddress,
	)
	txid, err := a.account.Mayachain.Broadcast(deposit)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to broadcast tx")
		return OpResult{
			Continue: false,
		}
	}

	a.Log().Info().Stringer("txid", txid).Msg("broadcasted CACAO add liquidity tx")
	return OpResult{
		Continue: true,
	}
}

// cacheLPBaseline captures any existing LP units and deposit values for this user/asset.
// This makes verification resilient when the pool already has liquidity.
func (a *DualLPActor) cacheLPBaseline() error {
	// Default to zero in case there is no existing LP record.
	a.prevLPUnits = cosmos.ZeroUint()
	a.prevCacaoValue = cosmos.ZeroUint()
	a.prevAssetValue = cosmos.ZeroUint()

	// Query existing LPs and ignore "not found" when no pool exists yet.
	lps, err := mayanode.GetLiquidityProviders(a.asset)
	if err != nil {
		if strings.Contains(err.Error(), "HTTP: 404") {
			return nil
		}
		return err
	}

	// Look for the LP that matches the user addresses.
	for _, lp := range lps {
		if lp.CacaoAddress == nil || lp.AssetAddress == nil {
			continue
		}
		if !common.Address(*lp.CacaoAddress).Equals(a.mayaAddress) ||
			!common.Address(*lp.AssetAddress).Equals(a.l1Address) {
			continue
		}
		if lp.PendingAsset != "0" || lp.PendingCacao != "0" {
			// Avoid mixing pending liquidity into the baseline.
			return fmt.Errorf("existing LP has pending liquidity")
		}

		// Parse the existing LP values so we can compute expected deltas later.
		units, err := cosmos.ParseUint(lp.Units)
		if err != nil {
			return fmt.Errorf("parse LP units: %w", err)
		}
		cacaoValue, err := cosmos.ParseUint(lp.CacaoDepositValue)
		if err != nil {
			return fmt.Errorf("parse LP cacao deposit value: %w", err)
		}
		assetValue, err := cosmos.ParseUint(lp.AssetDepositValue)
		if err != nil {
			return fmt.Errorf("parse LP asset deposit value: %w", err)
		}

		a.prevLPUnits = units
		a.prevCacaoValue = cacaoValue
		a.prevAssetValue = assetValue
		// Log for visibility when we start from a non-zero baseline.
		a.Log().Info().
			Str("lp_units", units.String()).
			Str("cacao_value", cacaoValue.String()).
			Str("asset_value", assetValue.String()).
			Msg("cached existing LP state")
		return nil
	}

	return nil
}

// expectedDepositValues returns the expected LP deposit values based on pool-share accounting.
// This mirrors the chain logic, so pre-existing liquidity doesn't cause false mismatches.
func (a *DualLPActor) expectedDepositValues(lp openapi.LiquidityProvider) (cosmos.Uint, cosmos.Uint, error) {
	// Parse current LP units and ensure they did not decrease.
	lpUnits, err := cosmos.ParseUint(lp.Units)
	if err != nil {
		return cosmos.ZeroUint(), cosmos.ZeroUint(), fmt.Errorf("parse LP units: %w", err)
	}
	if lpUnits.LT(a.prevLPUnits) {
		return cosmos.ZeroUint(), cosmos.ZeroUint(), fmt.Errorf("LP units decreased from %s to %s", a.prevLPUnits, lpUnits)
	}

	// Fetch current pool state for the share calculation.
	pool, err := mayanode.GetPool(a.asset)
	if err != nil {
		return cosmos.ZeroUint(), cosmos.ZeroUint(), err
	}
	poolUnits, err := cosmos.ParseUint(pool.PoolUnits)
	if err != nil {
		return cosmos.ZeroUint(), cosmos.ZeroUint(), fmt.Errorf("parse pool units: %w", err)
	}
	balanceCacao, err := cosmos.ParseUint(pool.BalanceCacao)
	if err != nil {
		return cosmos.ZeroUint(), cosmos.ZeroUint(), fmt.Errorf("parse pool cacao balance: %w", err)
	}
	balanceAsset, err := cosmos.ParseUint(pool.BalanceAsset)
	if err != nil {
		return cosmos.ZeroUint(), cosmos.ZeroUint(), fmt.Errorf("parse pool asset balance: %w", err)
	}

	// Compute expected deposit values from the delta in LP units.
	addedUnits := lpUnits.Sub(a.prevLPUnits)
	// Deposit values are tracked as pool shares, so compute the expected delta the same way.
	expectedCacao := a.prevCacaoValue.Add(common.GetSafeShare(addedUnits, poolUnits, balanceCacao))
	expectedAsset := a.prevAssetValue.Add(common.GetSafeShare(addedUnits, poolUnits, balanceAsset))
	return expectedCacao, expectedAsset, nil
}

func (a *DualLPActor) verifyLP(config *OpConfig) OpResult {
	lps, err := mayanode.GetLiquidityProviders(a.asset)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to get liquidity providers")
		return OpResult{
			Continue: false,
		}
	}

	for _, lp := range lps {
		// skip pending lps
		if lp.PendingAsset != "0" || lp.PendingCacao != "0" {
			continue
		}

		// find the matching lp record
		if lp.CacaoAddress == nil || lp.AssetAddress == nil {
			continue
		}

		if common.Address(*lp.CacaoAddress).Equals(a.mayaAddress) &&
			common.Address(*lp.AssetAddress).Equals(a.l1Address) {

			// found the matching lp record
			res := OpResult{
				Finish: true,
			}

			expectedCacao, expectedAsset, err := a.expectedDepositValues(lp)
			if err != nil {
				res.Error = multierror.Append(res.Error, err)
			} else {
				// verify the amounts using pool-share accounting
				actualCacao, err := cosmos.ParseUint(lp.CacaoDepositValue)
				if err != nil {
					res.Error = multierror.Append(res.Error, fmt.Errorf("invalid CACAO amount %q: %w", lp.CacaoDepositValue, err))
				} else if !actualCacao.Equal(expectedCacao) {
					err = fmt.Errorf("mismatch CACAO amount: %s != %s", actualCacao, expectedCacao)
					res.Error = multierror.Append(res.Error, err)
				}
				actualAsset, err := cosmos.ParseUint(lp.AssetDepositValue)
				if err != nil {
					res.Error = multierror.Append(res.Error, fmt.Errorf("invalid L1 amount %q: %w", lp.AssetDepositValue, err))
				} else if !actualAsset.Equal(expectedAsset) {
					err = fmt.Errorf("mismatch L1 amount: %s != %s", actualAsset, expectedAsset)
					res.Error = multierror.Append(res.Error, err)
				}
			}
			if res.Error != nil {
				a.Log().Error().Err(res.Error).Msg("invalid liquidity provider")
			} else {
				a.Log().Info().Str("user", a.account.Name()).Stringer("asset", a.asset).Str("ratio asset:cacao", fmt.Sprintf("%s:%s", a.l1Amount, a.runeAmount)).Msg("LP added")
			}

			a.account.Release() // release the user on success
			return res
		}
	}

	// remain pending if no lp is available
	return OpResult{
		Continue: false,
	}
}
