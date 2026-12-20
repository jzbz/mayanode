package mayachain

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

type ObservationAddressFilterSuite struct{}

var _ = Suite(&ObservationAddressFilterSuite{})

// storeVault persists a fresh asgard vault for chain and returns it with the
// address it owns on that chain.
func storeVault(c *C, ctx cosmos.Context, k keeper.Keeper, chain common.Chain) (Vault, common.Address) {
	vault := GetRandomVault()
	vault.Chains = common.Chains{chain}.Strings()
	if chain.GetSigningAlgo() == common.SigningAlgoEd25519 {
		vault.PubKeyEddsa = GetRandomEd25519PubKey()
	}
	c.Assert(k.SetVault(ctx, vault), IsNil)
	addr, err := vault.GetAddress(chain)
	c.Assert(err, IsNil)
	c.Assert(addr.IsEmpty(), Equals, false)
	return vault, addr
}

func observationTo(chain common.Chain, to common.Address, observedPubKey common.PubKey) ObservedTx {
	tx := GetRandomObservedTx()
	tx.Tx.Chain = chain
	tx.Tx.ToAddress = to
	tx.ObservedPubKey = observedPubKey
	return tx
}

// TestPoisonedVaultIsDroppedOnEveryChain is the Least Authority Issue A vector:
// a real transaction observed under a different, real vault's pubkey. The
// consensus grouping ignores ObservedPubKey, so this must be rejected before
// the vote on every chain, not only Ed25519 ones.
func (s *ObservationAddressFilterSuite) TestPoisonedVaultIsDroppedOnEveryChain(c *C) {
	ctx, k := setupKeeperForTest(c)

	for _, chain := range []common.Chain{common.ETHChain, common.BTCChain, common.ADAChain} {
		vaultA, addrA := storeVault(c, ctx, k, chain)
		vaultB, _ := storeVault(c, ctx, k, chain)

		honest := observationTo(chain, addrA, vaultA.PubKey)
		c.Assert(observationAddressMatches(ctx, k, honest, honest.Tx.ToAddress), Equals, true,
			Commentf("%s: honest observation must pass", chain))

		poisoned := observationTo(chain, addrA, vaultB.PubKey)
		c.Assert(observationAddressMatches(ctx, k, poisoned, poisoned.Tx.ToAddress), Equals, false,
			Commentf("%s: observation naming another real vault must be dropped", chain))
	}
}

// TestUnknownVaultIsDropped pins the fail-closed property for an ObservedPubKey
// with no stored vault. The expected address is derived from that very pubkey,
// which is exactly the self-comparison that would pass if the keeper
// synthesised a vault for an unknown key. It only fails closed because
// KVStore.GetVault returns ErrVaultNotFound for a missing key. The control case
// stores the vault and shows the same observation is then accepted.
func (s *ObservationAddressFilterSuite) TestUnknownVaultIsDropped(c *C) {
	ctx, k := setupKeeperForTest(c)

	for _, chain := range []common.Chain{common.ETHChain, common.ADAChain} {
		pubKey := GetRandomPubKey()
		if chain.GetSigningAlgo() == common.SigningAlgoEd25519 {
			pubKey = GetRandomEd25519PubKey()
		}
		selfDerived, err := pubKey.GetAddress(chain)
		c.Assert(err, IsNil)

		tx := observationTo(chain, selfDerived, pubKey)

		c.Assert(k.VaultExists(ctx, pubKey), Equals, false)
		c.Assert(observationAddressMatches(ctx, k, tx, selfDerived), Equals, false,
			Commentf("%s: unknown vault must be dropped", chain))

		vault := GetRandomVault()
		vault.PubKey = pubKey
		if chain.GetSigningAlgo() == common.SigningAlgoEd25519 {
			vault.PubKeyEddsa = pubKey
		}
		vault.Chains = common.Chains{chain}.Strings()
		c.Assert(k.SetVault(ctx, vault), IsNil)
		c.Assert(observationAddressMatches(ctx, k, tx, selfDerived), Equals, true,
			Commentf("%s: same observation passes once the vault exists", chain))
	}
}

// TestChainWithoutAddressDerivationFailsClosed: a chain mayanode cannot derive
// a vault address for cannot be validated, so its observations are dropped
// rather than waved through. Adding address derivation is part of onboarding a
// chain; this makes forgetting it loud in mocknet instead of silent on mainnet.
func (s *ObservationAddressFilterSuite) TestChainWithoutAddressDerivationFailsClosed(c *C) {
	ctx, k := setupKeeperForTest(c)

	noDerivation := common.Chain("NODERIVE")
	vault := GetRandomVault()
	c.Assert(k.SetVault(ctx, vault), IsNil)
	derived, err := vault.GetAddress(noDerivation)
	c.Assert(err, IsNil)
	c.Assert(derived.IsEmpty(), Equals, true)

	tx := observationTo(noDerivation, GetRandomETHAddress(), vault.PubKey)
	c.Assert(observationAddressMatches(ctx, k, tx, tx.Tx.ToAddress), Equals, false)
}

// TestFiltersKeepHonestAndDropPoisoned exercises the list-level helpers the
// handlers call, mixing chains and directions.
func (s *ObservationAddressFilterSuite) TestFiltersKeepHonestAndDropPoisoned(c *C) {
	ctx, k := setupKeeperForTest(c)

	ethVault, ethAddr := storeVault(c, ctx, k, common.ETHChain)
	adaVault, adaAddr := storeVault(c, ctx, k, common.ADAChain)
	otherVault, _ := storeVault(c, ctx, k, common.ETHChain)

	honestETH := observationTo(common.ETHChain, ethAddr, ethVault.PubKey)
	honestADA := observationTo(common.ADAChain, adaAddr, adaVault.PubKey)
	poisonedETH := observationTo(common.ETHChain, ethAddr, otherVault.PubKey)

	inbound := filterPoisonedInbounds(ctx, k, ObservedTxs{honestETH, poisonedETH, honestADA})
	c.Assert(inbound, HasLen, 2)
	c.Assert(inbound[0].ObservedPubKey.Equals(ethVault.PubKey), Equals, true)
	c.Assert(inbound[1].ObservedPubKey.Equals(adaVault.PubKey), Equals, true)

	// outbound direction keys on FromAddress
	outHonest := honestETH
	outHonest.Tx.FromAddress, outHonest.Tx.ToAddress = ethAddr, GetRandomETHAddress()
	outPoisoned := outHonest
	outPoisoned.ObservedPubKey = otherVault.PubKey

	outbound := filterPoisonedOutbounds(ctx, k, ObservedTxs{outPoisoned, outHonest})
	c.Assert(outbound, HasLen, 1)
	c.Assert(outbound[0].ObservedPubKey.Equals(ethVault.PubKey), Equals, true)
}
