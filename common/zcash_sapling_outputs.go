package common

import (
	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
)

// zecSaplingOutputsDisabledVersion is the network version from which the
// ZECSaplingOutputsDisabled mimir takes effect.
var zecSaplingOutputsDisabledVersion = semver.MustParse("1.135.5")

// ZECSaplingOutputsDisabled reports whether ZEC outbounds are paid on a
// transparent receiver only: the network version is at least 1.135.5 and the
// admin mimir ZECSaplingOutputsDisabled (mimirValue, -1 when unset) is
// positive.
//
// ZIP 219 (NU8) makes a Sapling output funded from outside the Sapling pool
// consensus-invalid ("from NU8 activation, every transaction's Sapling value
// balance must be nonnegative"), and ZIP 2006 (NU6.3) already did so for
// Orchard. MAYA vaults hold transparent funds, so once NU8 is active only a
// transparent receiver can be paid. MAYA cannot know the mainnet NU8 height in
// advance, so the switch is a mimir that operators set at activation. The state
// machine reads it at the current block; the signer reads it at the outbound's
// MAYA height, so every TSS party builds the same transaction.
func ZECSaplingOutputsDisabled(version semver.Version, mimirValue int64) bool {
	return version.GTE(zecSaplingOutputsDisabledVersion) && mimirValue > 0
}

// ZcashTransparentReceiver returns the transparent receiver an outbound to
// addr is paid on once ZEC Sapling outputs are disabled, and false when addr
// has none (a Sapling address, a unified address without a transparent
// receiver, or an address that is not valid at version). See
// zec.NormalizeAddressForTransparentOutbound.
func (addr Address) ZcashTransparentReceiver(version semver.Version) (Address, bool) {
	if addr.IsEmpty() {
		return NoAddress, false
	}
	receiver, err := zec.NormalizeAddressForTransparentOutbound(addr.String(), zcashNetwork(), version)
	if err != nil || receiver == "" {
		return NoAddress, false
	}
	return Address(receiver), true
}

// IsZcashTransparentOutboundTo reports whether, from network version 1.135.5,
// observed is the transparent receiver of the scheduled ZEC destination addr.
// Outbound matching accepts it next to NormalizeZcashAddressForOutbound,
// whatever the ZECSaplingOutputsDisabled mimir says at the observation block:
// the signer picks the receiver from the mimir at the outbound's scheduled
// height, which can differ, and both receivers belong to the same unified
// address. Accepting both cannot pay twice: the signer releases an attempt's
// inputs and signs a new one only after the earlier attempt can no longer be
// mined. Below 1.135.5 it is always false.
func (addr Address) IsZcashTransparentOutboundTo(observed Address, version semver.Version) bool {
	if !version.GTE(zecSaplingOutputsDisabledVersion) {
		return false
	}
	receiver, ok := addr.ZcashTransparentReceiver(version)
	return ok && receiver.Equals(observed)
}

// MaxOutboundMemoLengthV1355 is MaxOutboundMemoLength under the
// ZECSaplingOutputsDisabled switch: while zecSaplingOutputsDisabled is set a
// ZEC outbound is paid on a transparent receiver, where the memo is an 80-byte
// OP_RETURN, whatever the destination.
func (c Chain) MaxOutboundMemoLengthV1355(dest Address, version semver.Version, zecSaplingOutputsDisabled bool) int {
	if c == ZECChain && zecSaplingOutputsDisabled {
		return 80
	}
	return c.MaxOutboundMemoLength(dest, version)
}
