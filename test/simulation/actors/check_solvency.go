package actors

import (
	"fmt"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/evm"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/mayanode"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// SolvencyCheckActor
////////////////////////////////////////////////////////////////////////////////////////

type SolvencyCheckActor struct {
	Actor
}

func NewSolvencyCheckActor() *Actor {
	a := &SolvencyCheckActor{
		Actor: Actor{
			Name: "SolvencyCheck",
			Ops:  []Op{},
		},
	}

	a.Ops = append(a.Ops, a.checkSolvency)

	return &a.Actor
}

////////////////////////////////////////////////////////////////////////////////////////
// Ops
////////////////////////////////////////////////////////////////////////////////////////

func (a *SolvencyCheckActor) checkSolvency(config *OpConfig) OpResult {
	// get all vaults
	vaults, err := mayanode.GetVaults()
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to get vaults")
		return OpResult{
			Continue: false,
		}
	}
	vaultCoinAmounts := make(map[string]cosmos.Uint)
	for _, vault := range vaults {
		for _, coin := range vault.Coins {
			if _, ok := vaultCoinAmounts[coin.Asset]; !ok {
				vaultCoinAmounts[coin.Asset] = cosmos.ZeroUint()
			}
			vaultCoinAmounts[coin.Asset] = vaultCoinAmounts[coin.Asset].Add(cosmos.NewUintFromString(coin.Amount))
		}
	}

	// assert only one vault
	if len(vaults) != 1 {
		a.Log().Error().Msg("expected only one vault")
		return OpResult{
			Continue: false,
		}
	}
	pubkey, err := common.NewPubKey(*vaults[0].PubKey)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to parse vault pubkey")
		return OpResult{
			Continue: false,
		}
	}
	var pubkeyEddsa common.PubKey
	if vaults[0].PubKeyEddsa != nil && *vaults[0].PubKeyEddsa != "" {
		pubkeyEddsa, err = common.NewPubKey(*vaults[0].PubKeyEddsa)
		if err != nil {
			a.Log().Error().Err(err).Msg("failed to parse vault eddsa pubkey")
			return OpResult{
				Continue: false,
			}
		}
	}

	// find a user to lookup L1 balances
	var user *Account
	acquired := false
	for _, candidate := range config.UserAccounts {
		a.SetLogger(a.Log().With().Str("user", candidate.Name()).Logger())

		if candidate.Acquire() {
			user = candidate
			acquired = true
			defer func(u *Account) {
				u.Release()
				a.Log().Info().Msgf("check solvency succeeded, user %s released", u.Name())
			}(user)
			break
		}
	}
	if !acquired {
		a.Log().Error().Msg("no user available")
		return OpResult{
			Continue: false,
		}
	}

	// get all L1 balances
	l1CoinAmounts := make(map[string]cosmos.Uint)
	vaultAddrs := make(map[string]common.Address)
	for assetStr := range vaultCoinAmounts {
		asset, err := common.NewAsset(assetStr)
		if err != nil {
			a.Log().Error().Err(err).Msg("failed to parse asset")
			return OpResult{
				Continue: false,
			}
		}

		switch {
		case asset.IsGasAsset():
			switch asset.Chain.GetSigningAlgo() {
			case common.SigningAlgoEd25519:
				if pubkeyEddsa.IsEmpty() {
					a.Log().Error().Msg("vault has no eddsa pubkey for ed25519 chain")
					return OpResult{
						Continue: false,
					}
				}
				vaultAddr, err := pubkeyEddsa.GetAddress(asset.Chain)
				if err != nil {
					a.Log().Error().Err(err).Msg("failed to get vault address for eddsa pubkey")
					return OpResult{
						Continue: false,
					}
				}
				vaultAddrs[assetStr] = vaultAddr
				l1Acct, err := user.ChainClients[asset.Chain].GetAccount(&pubkeyEddsa)
				if err != nil {
					a.Log().Error().Err(err).Msg("failed to get L1 account for eddsa pubkey")
					return OpResult{
						Continue: false,
					}
				}
				l1CoinAmounts[assetStr] = l1Acct.Coins.GetCoin(asset).Amount
			case common.SigningAlgoSecp256k1:
				vaultAddr, err := pubkey.GetAddress(asset.Chain)
				if err != nil {
					a.Log().Error().Err(err).Msg("failed to get vault address for secp256k1 pubkey")
					return OpResult{
						Continue: false,
					}
				}
				vaultAddrs[assetStr] = vaultAddr
				l1Acct, err := user.ChainClients[asset.Chain].GetAccount(&pubkey)
				if err != nil {
					a.Log().Error().Err(err).Msg("failed to get L1 account")
					return OpResult{
						Continue: false,
					}
				}
				l1CoinAmounts[assetStr] = l1Acct.Coins.GetCoin(asset).Amount
			default:
				a.Log().Fatal().Msgf("unsupported signing algo %s for chain %s", asset.Chain.GetSigningAlgo(), asset.Chain)
			}
		case asset.Chain.IsEVM():
			// for EVM chains, we need to get the balance from the contract
			_, routerAddr, err := mayanode.GetInboundAddress(asset.Chain)
			if err != nil {
				a.Log().Error().Err(err).Msg("failed to get router address")
				return OpResult{
					Continue: false,
				}
			}
			vaultAddr, err := pubkey.GetAddress(asset.Chain)
			if err != nil {
				a.Log().Error().Err(err).Msg("failed to get vault address")
				return OpResult{
					Continue: false,
				}
			}
			vaultAddrs[assetStr] = vaultAddr
			evmClient, ok := user.ChainClients[asset.Chain].(*evm.Client)
			if !ok {
				a.Log().Error().Msg("failed to cast chain client to evm.Client")
				return OpResult{
					Continue: false,
				}
			}
			balance, err := evmClient.GetVaultAllowance(*routerAddr, vaultAddr, asset)
			if err != nil {
				a.Log().Error().Err(err).Msg("failed to get vault allowance")
				return OpResult{
					Continue: false,
				}
			}
			l1CoinAmounts[assetStr] = balance
		default:
			a.Log().Error().Msgf("unsupported asset %s", asset)
			return OpResult{
				Continue: false,
				Error:    fmt.Errorf("unsupported asset %s", asset),
			}
		}
	}

	// verify vault and on chain amount are equal for all assets
	vaultL1Mismatch := false
	for asset, vaultAmount := range vaultCoinAmounts {
		l1Amount, ok := l1CoinAmounts[asset]
		if !ok {
			a.Log().Error().Str("asset", asset).Msg("L1 amount not found for asset")
		}
		if !vaultAmount.Equal(l1Amount) {
			a.Log().Error().
				Str("asset", asset).
				Str("vault_address", vaultAddrs[asset].String()).
				Str("vault_pubkey", pubkey.String()).
				Str("vault_pubkey_eddsa", pubkeyEddsa.String()).
				Str("vault_amount", vaultAmount.String()).
				Str("l1_amount", l1Amount.String()).
				Msg("vault and L1 amounts do not match")
			vaultL1Mismatch = true
		}
	}
	if vaultL1Mismatch {
		return OpResult{
			Continue: false,
			Error:    fmt.Errorf("vault and L1 amounts do not match"),
			Finish:   true,
		}
	}

	return OpResult{
		Continue: true,
	}
}
