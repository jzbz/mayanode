package mayachain

import (
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

type ObservationAddressFilterSOLSuite struct{}

var _ = Suite(&ObservationAddressFilterSOLSuite{})

// The keeper-only setup runs no BeginBlock, so the network version is whatever
// an earlier test left. Pin it above every activation height (as BCHSuite does)
// so SOL is activated.
func (s *ObservationAddressFilterSOLSuite) SetUpTest(c *C) {
	common.SetNetworkVersion(semver.MustParse("999.0.0"))
}

func (s *ObservationAddressFilterSOLSuite) TearDownTest(c *C) {
	common.SetNetworkVersion(semver.MustParse("999.0.0"))
}

// Base58 is case sensitive: a case variant of the vault's SOL address is a
// different, unowned account. An observation to (or from) it must be dropped
// before it can credit (or debit) the vault. Case-insensitive chains are
// unchanged.
func (s *ObservationAddressFilterSOLSuite) TestCaseVariantVaultAddressDropped(c *C) {
	ctx, k := setupKeeperForTest(c)
	vault, addr := storeVault(c, ctx, k, common.SOLChain)
	variant := caseVariant(c, addr)

	honest := observationTo(common.SOLChain, addr, vault.PubKey)
	c.Check(observationAddressMatches(ctx, k, honest, honest.Tx.ToAddress), Equals, true)
	spoof := observationTo(common.SOLChain, variant, vault.PubKey)
	c.Check(observationAddressMatches(ctx, k, spoof, spoof.Tx.ToAddress), Equals, false)

	in := filterPoisonedInbounds(ctx, k, ObservedTxs{honest, spoof})
	c.Assert(in, HasLen, 1)
	c.Check(in[0].Tx.ToAddress.String(), Equals, addr.String())

	out := honest
	out.Tx.FromAddress = variant
	out.Tx.ToAddress = GetRandomSOLAddress()
	c.Check(filterPoisonedOutbounds(ctx, k, ObservedTxs{out}), HasLen, 0)

	// EVM addresses stay case-insensitive (checksummed vs lower case)
	ethVault, ethAddr := storeVault(c, ctx, k, common.ETHChain)
	upper := common.Address("0x" + strings.ToUpper(ethAddr.String()[2:]))
	eth := observationTo(common.ETHChain, upper, ethVault.PubKey)
	c.Check(observationAddressMatches(ctx, k, eth, eth.Tx.ToAddress), Equals, true)
}

func (s *ObservationAddressFilterSOLSuite) TestVaultSelfSendV136(c *C) {
	sol := GetRandomSOLAddress()
	variant := caseVariant(c, sol)
	tx := common.Tx{Chain: common.SOLChain, FromAddress: sol, ToAddress: sol}
	c.Check(isVaultSelfSendV136(tx), Equals, true)
	tx.ToAddress = variant
	c.Check(isVaultSelfSendV136(tx), Equals, false)
	c.Check(tx.FromAddress.Equals(tx.ToAddress), Equals, true) // the pre-1.136 check

	eth := GetRandomETHAddress()
	tx = common.Tx{Chain: common.ETHChain, FromAddress: eth, ToAddress: common.Address(strings.ToUpper(eth.String()))}
	c.Check(isVaultSelfSendV136(tx), Equals, true)
}
