package keeperv1

import (
	"fmt"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

func affiliateCollectorInvariantV1(k KVStore) common.Invariant {
	return func(ctx cosmos.Context) (msg []string, broken bool) {
		affColModuleCacao := k.GetBalanceOfModule(ctx, AffiliateCollectorName, common.BaseAsset().Native())
		affCols, err := k.GetLegacyAffiliateCollectors(ctx)
		if err != nil {
			if affColModuleCacao.IsZero() {
				return nil, false
			}
			msg = append(msg, err.Error())
			return msg, true
		}

		totalAffCacao := cosmos.ZeroUint()
		for _, ac := range affCols {
			totalAffCacao = totalAffCacao.Add(ac.CacaoAmount)
		}

		if totalAffCacao.GT(affColModuleCacao) {
			broken = true
			diff := totalAffCacao.Sub(affColModuleCacao)
			coin, _ := common.NewCoin(common.BaseAsset(), diff).Native()
			msg = append(msg, fmt.Sprintf("insolvent: %s", coin))
		} else if totalAffCacao.LT(affColModuleCacao) {
			broken = true
			diff := affColModuleCacao.Sub(totalAffCacao)
			coin, _ := common.NewCoin(common.BaseAsset(), diff).Native()
			msg = append(msg, fmt.Sprintf("oversolvent: %s", coin))
		}

		return msg, broken
	}
}
