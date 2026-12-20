package mayachain

import (
	"fmt"
	"strings"

	"github.com/blang/semver"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

const (
	MimirRecallFund      = `MimirRecallFund`
	MimirUpgradeContract = `MimirUpgradeContract`

	MimirRecallFundTemplate      = `MimirRecallFund%s`
	MimirUpgradeContractTemplate = `MimirUpgradeContract%s`
)

type RouterUpgradeController struct {
	mgr Manager
}

// NewRouterUpgradeController create a new instance of RouterUpgradeController
func NewRouterUpgradeController(mgr Manager) *RouterUpgradeController {
	return &RouterUpgradeController{
		mgr: mgr,
	}
}

// getChainOldAndNewRouters returns the old a new router addresses
func (r *RouterUpgradeController) getChainOldAndNewRouters(chain common.Chain) (string, string, error) {
	switch chain {
	case common.ETHChain:
		return ethOldRouter, ethNewRouter, nil
	case common.AVAXChain:
		return avaxOldRouter, avaxNewRouter, nil
	case common.ARBChain:
		return arbOldRouter, arbNewRouter, nil
	case common.XRDChain:
		return xrdOldRouter, xrdNewRouter, nil
	case common.BSCChain:
		return bscOldRouter, bscNewRouter, nil
	default:
		return "", "", fmt.Errorf("Failed to get old and new routers for chain %s: invalid chain", chain)
	}
}

// getRouterChains gets the chains that have routers for the current version
func (r *RouterUpgradeController) getRouterChains(version semver.Version) ([]common.Chain, error) {
	switch {
	case version.GTE(semver.MustParse("1.136.0")):
		return []common.Chain{common.ETHChain, common.AVAXChain, common.ARBChain, common.XRDChain, common.BSCChain}, nil
	case version.GTE(semver.MustParse("1.111.0")):
		return []common.Chain{common.ETHChain, common.AVAXChain, common.ARBChain, common.XRDChain}, nil
	case version.GTE(semver.MustParse("1.109.0")):
		return []common.Chain{common.ETHChain, common.AVAXChain, common.ARBChain}, nil
	case version.GTE(semver.MustParse("1.94.0")):
		return []common.Chain{common.ETHChain, common.AVAXChain}, nil
	case version.GTE(semver.MustParse("0.1.0")):
		return []common.Chain{common.ETHChain}, nil
	default:
		return nil, fmt.Errorf("invalid version %s", version.String())
	}
}

// upgradeContract updates a chain's router in the KVStore if needed
func (r *RouterUpgradeController) upgradeContract(ctx cosmos.Context, version semver.Version) error {
	switch {
	case version.GTE(semver.MustParse("1.136.0")):
		return r.upgradeContractV136(ctx, version)
	case version.GTE(semver.MustParse("1.109.0")):
		return r.upgradeContractV109(ctx, version)
	case version.GTE(semver.MustParse("1.94.0")):
		return r.upgradeContractV94(ctx, version)
	case version.GTE(semver.MustParse("0.1.0")):
		return r.upgradeContractV1(ctx)
	default:
		return fmt.Errorf("invalid version %s", version.String())
	}
}

func (r *RouterUpgradeController) upgradeContractV136(ctx cosmos.Context, version semver.Version) error {
	chains, err := r.getRouterChains(version)
	if err != nil {
		return fmt.Errorf("fail to get router chains: %w", err)
	}

	// Iterate through all the chains with routers, see if any need their contracts updated
	for _, chain := range chains {
		mimirKey := fmt.Sprintf(MimirUpgradeContractTemplate, chain)
		mimirValue, err := r.mgr.Keeper().GetMimir(ctx, mimirKey)
		if err != nil {
			ctx.Logger().Error("fail to get router upgrade mimir", "chain", chain.String(), "error", err)
			continue
		}

		if mimirValue <= 0 {
			// mimir not set, skip
			continue
		}

		oldRouter, newRouter, err := r.getChainOldAndNewRouters(chain)
		if err != nil {
			ctx.Logger().Error("fail to get old and new router", "chain", chain.String(), "error", err)
			continue
		}

		// no new router for this chain in this release: delete the mimir so it
		// cannot stay set until a later release fills in the address
		if newRouter == "" {
			ctx.Logger().Info("no new router for chain, deleting router upgrade mimir", "chain", chain.String())
			if err = r.mgr.Keeper().DeleteMimir(ctx, mimirKey); err != nil {
				ctx.Logger().Error("fail to unset router upgrade mimir", "chain", chain.String(), "error", err)
			}
			continue
		}

		currentChainContract, err := r.mgr.Keeper().GetChainContract(ctx, chain)
		if err != nil {
			ctx.Logger().Error("fail to get existing contract", "chain", chain.String(), "error", err)
			continue
		}

		// new router already current: nothing left to do, delete the mimir
		if strings.EqualFold(currentChainContract.Router.String(), newRouter) {
			ctx.Logger().Info("new router already set, deleting router upgrade mimir", "chain", chain.String())
			if err = r.mgr.Keeper().DeleteMimir(ctx, mimirKey); err != nil {
				ctx.Logger().Error("fail to unset router upgrade mimir", "chain", chain.String(), "error", err)
			}
			continue
		}

		// old router not current: this release cannot upgrade the chain, delete
		// the mimir so it does not stay set; set it again after a release with
		// the right old router
		if !strings.EqualFold(currentChainContract.Router.String(), oldRouter) {
			ctx.Logger().Error("old router not current router, deleting router upgrade mimir", "chain", chain.String())
			if err = r.mgr.Keeper().DeleteMimir(ctx, mimirKey); err != nil {
				ctx.Logger().Error("fail to unset router upgrade mimir", "chain", chain.String(), "error", err)
			}
			continue
		}

		// Update ChainContract
		// TODO: make this non-EVM agnostic (should not need to be an address)
		newRouterAddr, err := common.NewAddress(newRouter, version)
		if err != nil {
			ctx.Logger().Error("fail to parse new contract address", "chain", chain.String(), "addr", newRouter, "error", err)
			continue
		}
		newChainContract := ChainContract{
			Chain:  chain,
			Router: newRouterAddr,
		}
		r.mgr.Keeper().SetChainContract(ctx, newChainContract)

		// Unset upgrade router mimir
		err = r.mgr.Keeper().DeleteMimir(ctx, mimirKey)
		if err != nil {
			ctx.Logger().Error("fail to unset router upgrade mimir", "chain", chain.String(), "error", err)
		}
	}

	return nil
}

// Process is the main entry of router upgrade controller , it will recall yggdrasil fund , and refund all USDT liquidity , and then upgrade contract
//
//	all these steps are controlled by mimir
func (r *RouterUpgradeController) Process(ctx cosmos.Context) {
	version := r.mgr.GetVersion()

	if version.LT(semver.MustParse("1.109.0")) {
		if err := r.recallYggdrasilFund(ctx, version); err != nil {
			ctx.Logger().Error("fail to recall yggdrasil funds", "error", err)
		}
	}

	if err := r.upgradeContract(ctx, version); err != nil {
		ctx.Logger().Error("fail to upgrade contract", "error", err)
	}
}
