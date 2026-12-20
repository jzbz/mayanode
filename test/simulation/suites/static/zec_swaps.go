package static

import (
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/test/simulation/actors"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// ZecSwaps
////////////////////////////////////////////////////////////////////////////////////////

func ZecSwapsLegacy() *Actor {
	a := &Actor{
		Name: "ZecSwaps",
	}

	// test swaps from ZEC shielded to L1 & CACAO (Z->T->L1/CACAO)
	// ZIP 2006 (NU6.3/Ironwood): the Orchard pool is spend-only — transparent
	// funds can no longer be shielded into Orchard, so Orchard-source swap
	// scenarios cannot be funded on a post-Ironwood regtest.
	for _, zecAddressKind := range []zec.AddressKind{zec.Sapling} {
		for _, destinationChain := range append([]common.Chain{common.BASEChain}, Chains...) { // include CACAO as well
			// skip swap to self
			if destinationChain.Equals(common.ZECChain) {
				continue
			}

			a.Children = append(
				a.Children,
				actors.NewZECShieldedSwapActor(destinationChain.GetGasAsset(), zecAddressKind, true), // use Legacy Memo
			)
		}
	}

	return a
}

func ZecSwaps() *Actor {
	a := &Actor{
		Name: "ZecSwaps",
	}

	// test swaps from ZEC shielded (transparent amount + shielded memo) to L1 & CACAO (Z->T->L1/CACAO)
	// ZIP 2006: Sapling only — see comment above.
	for _, zecAddressKind := range []zec.AddressKind{zec.Sapling} {
		for _, destinationChain := range append([]common.Chain{common.BASEChain}, Chains...) { // include CACAO as well
			// skip swap to self
			if destinationChain.Equals(common.ZECChain) {
				continue
			}

			a.Children = append(
				a.Children,
				actors.NewZECShieldedSwapActor(destinationChain.GetGasAsset(), zecAddressKind, false), // don't use Legacy Memo
			)
		}
	}

	// Test TEX/UA/Shielded refunds
	for _, destChain := range Chains {
		// skip swap to self
		if destChain.Equals(common.ZECChain) {
			continue
		}
		// Test swap from Shielded address with all kinds of refund addresses
		a.Children = append(a.Children,
			actors.NewZECRefundActor(destChain.GetGasAsset(), TEX),
			actors.NewZECRefundActor(destChain.GetGasAsset(), Sapling),
			actors.NewZECRefundActor(destChain.GetGasAsset(), Unified),
			actors.NewZECRefundActor(destChain.GetGasAsset(), UAOrchardSapling),
			actors.NewZECRefundActor(destChain.GetGasAsset(), UASaplingOnly),
		)
	}

	// Swaps to various ZEC address kinds (Transparent, TEX, Sapling, Unified, UAOrchardSapling, UASaplingOnly)
	for _, zecExAddressKind := range []ZECAddressKindExtended{Transparent, TEX, Sapling, Unified, UAOrchardSapling, UASaplingOnly} {
		for _, sourceChain := range Chains {
			// skip swap from self
			if sourceChain.Equals(common.ZECChain) {
				continue
			}
			// skip long memo address kinds on utxo chains
			if zecExAddressKind != Transparent && zecExAddressKind != TEX && (sourceChain.Equals(common.BTCChain) || sourceChain.Equals(common.DASHChain)) {
				continue
			}
			// BCH memos fit 220 bytes: every kind but the full Unified address
			if zecExAddressKind == Unified && sourceChain.Equals(common.BCHChain) {
				continue
			}
			// OUT:<SOL tx id> does not fit the 80-byte transparent ZEC memo: refunded (see swaps.go)
			if (zecExAddressKind == Transparent || zecExAddressKind == TEX) && sourceChain.Equals(common.SOLChain) {
				continue
			}
			// skip long memo address kinds on ARB as well (fee error)
			if zecExAddressKind != Transparent && zecExAddressKind != TEX && sourceChain.Equals(common.ARBChain) {
				continue
			}
			a.Children = append(
				a.Children,
				actors.NewZECSwapToZECKindActor(sourceChain.GetGasAsset(), zecExAddressKind),
			)
		}
	}

	return a
}
