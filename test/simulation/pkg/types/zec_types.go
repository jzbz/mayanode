package types

import "gitlab.com/mayachain/mayanode/chain/zec/go/zec"

type ZECAddressKindExtended int

const (
	Transparent ZECAddressKindExtended = ZECAddressKindExtended(zec.Transparent)
	Unified     ZECAddressKindExtended = ZECAddressKindExtended(zec.Unified)
	Sapling     ZECAddressKindExtended = ZECAddressKindExtended(zec.Sapling)
	Orchard     ZECAddressKindExtended = ZECAddressKindExtended(zec.Orchard)
	Sprout      ZECAddressKindExtended = ZECAddressKindExtended(zec.Sprout)
	TEX         ZECAddressKindExtended = ZECAddressKindExtended(zec.TEX)
)

// Extended ZEC address kinds
const (
	UAOrchardSapling ZECAddressKindExtended = ZECAddressKindExtended(zec.TEX) + 1 + iota
	UASaplingOnly
)

func (ak ZECAddressKindExtended) String() string {
	switch ak {
	case Transparent, Unified, Sapling, Orchard, Sprout, TEX:
		return zec.AddressKind(ak).String()
	case UAOrchardSapling:
		return "UAOrchardSapling"
	case UASaplingOnly:
		return "UASaplingOnly"
	default:
		return "Unknown"
	}
}

func (ak ZECAddressKindExtended) ZecKind() zec.AddressKind {
	switch ak {
	case Transparent, Unified, Sapling, Orchard, Sprout, TEX:
		return zec.AddressKind(ak)
	default:
		return zec.Unified
	}
}
