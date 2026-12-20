package common

import (
	"crypto/sha256"
	"fmt"
	"slices"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/tendermint/tendermint/crypto/secp256k1"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// BSCSuite covers BNB Smart Chain and its activation rule: until the network
// reaches 1.136.0, every predicate must answer for BSC exactly what it answers for
// a chain the binary does not know (what a 1.135 binary answers for "BSC").
type BSCSuite struct{}

var _ = Suite(&BSCSuite{})

func (s *BSCSuite) SetUpTest(c *C)    { resetChainActivation() }
func (s *BSCSuite) TearDownTest(c *C) { resetChainActivation() }

const bscTestEVMAddr = "0x3fd2d4ce97b082d4bce3f9fee2a3d60668d2f473"

// bscTestPubKey is a fixed secp256k1 vault key in the configured bech32 prefix.
var bscTestPubKey = func() string {
	seed := sha256.Sum256([]byte("bsc-test-vault"))
	priv := secp256k1.PrivKey(seed[:])
	pub := priv.PubKey()
	tmp, err := codec.FromTmPubKeyInterface(pub)
	if err != nil {
		panic(err)
	}
	s, err := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeAccPub, tmp)
	if err != nil {
		panic(err)
	}
	return s
}()

// bscPredicates evaluates every chain predicate the activation rule covers for chain.
func bscPredicates(c *C, chain Chain) map[string]string {
	out := map[string]string{}
	set := func(k string, v interface{}) { out[k] = fmt.Sprintf("%v", v) }

	set("IsEVM", chain.IsEVM())
	set("IsUTXO", chain.IsUTXO())
	set("GetEVMChains", slices.Contains(GetEVMChains(), chain))
	set("GetUTXOChains", slices.Contains(GetUTXOChains(), chain))
	set("ChainsThatCanBundleMultipleBlocks", slices.Contains(ChainsThatCanBundleMultipleBlocks(), chain))
	set("GetSigningAlgo", chain.GetSigningAlgo())
	set("GetGasAsset", chain.GetGasAsset())
	units, perOne := chain.GetGasUnits()
	set("GetGasUnits", units+"/"+perOne.String())
	set("NativeGasToMayachain", chain.NativeGasToMayachain(cosmos.NewUint(1e12)))
	set("MayachainToNativeGas", chain.MayachainToNativeGas(cosmos.NewUint(1e8)))
	set("GetGasAssetDecimal", chain.GetGasAssetDecimal())
	set("DustThreshold", chain.DustThreshold())
	for _, n := range []ChainNetwork{MainNet, StageNet, MockNet, TestNet} {
		set(fmt.Sprintf("AddressPrefix(%d)", n), chain.AddressPrefix(n))
	}
	set("MaxMemoLength", chain.MaxMemoLength(NoAddress))
	set("MaxMemoLength(0x)", chain.MaxMemoLength(Address(bscTestEVMAddr)))
	set("ApproximateBlockMilliseconds", chain.ApproximateBlockMilliseconds())
	set("InboundNotes", chain.InboundNotes())
	set("DefaultCoinbase", chain.DefaultCoinbase())
	set("IsValidAddress", chain.IsValidAddress(Address(bscTestEVMAddr)))

	// the chain's "BNB" asset
	asset := Asset{Chain: chain, Symbol: "BNB", Ticker: "BNB"}
	set("Asset.IsGasAsset", asset.IsGasAsset())
	set("Asset.ShortCode", asset.ShortCode())

	pk, err := NewPubKey(bscTestPubKey)
	c.Assert(err, IsNil)
	addr, err := pk.GetAddress(chain)
	set("PubKey.GetAddress", fmt.Sprintf("%s/%v", addr, err))

	// address validation goes through the versioned functions with the network version
	v, _ := NetworkVersion()
	set("IsChain(0x)", Address(bscTestEVMAddr).IsChain(chain, v))
	set("IsChain(maya)", Address("tmaya1uuds8pd92qnnq0udw0rpg0szpgcslc9p8gps0z").IsChain(chain, v))
	set("GetNetwork(0x)", Address(bscTestEVMAddr).GetNetwork(v, chain))
	return out
}

// TestPredicatesBeforeActivation is the activation-rule table test: at 1.135.0 with
// enforcement on, BSC answers every predicate like an unknown chain.
func (s *BSCSuite) TestPredicatesBeforeActivation(c *C) {
	EnableChainActivation()
	SetNetworkVersion(semver.MustParse("1.135.0"))

	bsc := bscPredicates(c, BSCChain)
	unknown := bscPredicates(c, Chain("ZZZ"))
	c.Assert(len(bsc), Equals, len(unknown))
	for k, v := range unknown {
		c.Check(bsc[k], Equals, v, Commentf("predicate %s", k))
	}
	// lower case cannot bypass the gate either
	for k, v := range bscPredicates(c, Chain("bsc")) {
		c.Check(v, Equals, unknown[k], Commentf("predicate %s (lower case)", k))
	}

	// Never set (fail closed) behaves the same as below the activation version.
	resetChainActivation()
	EnableChainActivation()
	unknown = bscPredicates(c, Chain("ZZZ"))
	for k, v := range bscPredicates(c, BSCChain) {
		c.Check(v, Equals, unknown[k], Commentf("predicate %s (version unset)", k))
	}
}

func (s *BSCSuite) TestPredicatesAfterActivation(c *C) {
	check := func() {
		c.Check(BSCChain.IsEVM(), Equals, true)
		c.Check(BSCChain.IsUTXO(), Equals, false)
		c.Check(BSCChain.IsBSC(), Equals, true)
		c.Check(BSCChain.IsBNB(), Equals, false)
		c.Check(BNBChain.IsBSC(), Equals, false)
		c.Check(slices.Contains(GetEVMChains(), BSCChain), Equals, true)
		c.Check(slices.Contains(ChainsThatCanBundleMultipleBlocks(), BSCChain), Equals, true)
		c.Check(BSCChain.GetSigningAlgo(), Equals, SigningAlgoSecp256k1)
		c.Check(BSCChain.GetGasAsset().Equals(BNBBEP20Asset), Equals, true)
		c.Check(BNBBEP20Asset.String(), Equals, "BSC.BNB")
		c.Check(BNBBEP20Asset.Equals(BNBAsset), Equals, false)
		c.Check(BNBBEP20Asset.IsGasAsset(), Equals, true)
		c.Check(BNBBEP20Asset.ShortCode(), Equals, "") // no short codes in V136
		units, perOne := BSCChain.GetGasUnits()
		c.Check(units, Equals, "centigwei")
		c.Check(perOne.String(), Equals, "100000000000")
		// 5 centigwei (0.05 gwei) is 5 in gas units; 1e8 of BNB is 1e11 centigwei
		c.Check(BSCChain.MayachainToNativeGas(cosmos.NewUint(1e8)).String(), Equals, "100000000000")
		c.Check(BSCChain.NativeGasToMayachain(cosmos.NewUint(1e11)).String(), Equals, "100000000")
		c.Check(BSCChain.GetGasAssetDecimal(), Equals, int64(cosmos.DefaultCoinDecimals))
		c.Check(BSCChain.DustThreshold().Uint64(), Equals, uint64(10_000))
		for _, n := range []ChainNetwork{MainNet, StageNet, MockNet, TestNet} {
			c.Check(BSCChain.AddressPrefix(n), Equals, "0x")
		}
		c.Check(BSCChain.MaxMemoLength(NoAddress), Equals, ETHChain.MaxMemoLength(NoAddress))
		c.Check(BSCChain.ApproximateBlockMilliseconds(), Equals, int64(450))
		c.Check(BSCChain.InboundNotes(), Matches, "Base Asset: Send the inbound_address.*Smart-contract wallets.*0.0001 BNB.*")
		c.Check(ETHChain.InboundNotes(), Equals, evmInboundNotes)
		c.Check(BSCChain.DefaultCoinbase(), Equals, float64(0))

		// same vault address as ETH
		pk, err := NewPubKey(bscTestPubKey)
		c.Assert(err, IsNil)
		bscAddr, err := pk.GetAddress(BSCChain)
		c.Assert(err, IsNil)
		ethAddr, err := pk.GetAddress(ETHChain)
		c.Assert(err, IsNil)
		c.Check(bscAddr.String(), Equals, ethAddr.String())
		c.Check(bscAddr.IsEmpty(), Equals, false)
	}

	// enforcement off (bifrost, CLI, tests of other packages)
	check()
	// enforcement on, at and above the activation version
	EnableChainActivation()
	SetNetworkVersion(semver.MustParse("1.136.0"))
	check()
	SetNetworkVersion(semver.MustParse("1.999.0"))
	check()
}

// TestGetAddressGuardBeforeCache: an address cached while the chain was active must
// not answer once the chain is not active.
func (s *BSCSuite) TestGetAddressGuardBeforeCache(c *C) {
	pk, err := NewPubKey(bscTestPubKey)
	c.Assert(err, IsNil)
	EnableChainActivation()
	SetNetworkVersion(semver.MustParse("1.136.0"))
	addr, err := pk.GetAddress(BSCChain)
	c.Assert(err, IsNil)
	c.Assert(addr.IsEmpty(), Equals, false)

	SetNetworkVersion(semver.MustParse("1.135.0"))
	addr, err = pk.GetAddress(BSCChain)
	c.Assert(err, IsNil)
	c.Check(addr, Equals, NoAddress)
	// other chains are untouched
	eth, err := pk.GetAddress(ETHChain)
	c.Assert(err, IsNil)
	c.Check(eth.IsEmpty(), Equals, false)
}

func (s *BSCSuite) TestAddressV136(c *C) {
	v135 := semver.MustParse("1.135.0")
	v136 := semver.MustParse("1.136.0")
	evm := Address(bscTestEVMAddr)

	// parsing: 0x addresses parse identically before and after 1.136.0
	for _, v := range []semver.Version{v135, v136} {
		a, err := NewAddress(bscTestEVMAddr, v)
		c.Assert(err, IsNil)
		c.Check(a, Equals, evm)
		_, err = NewAddress("0xnothex", v)
		c.Check(err, NotNil)
	}

	// a 0x address is a BSC address, a maya address is not
	c.Check(evm.IsChain(BSCChain, v136), Equals, true)
	c.Check(Address("tmaya1uuds8pd92qnnq0udw0rpg0szpgcslc9p8gps0z").IsChain(BSCChain, v136), Equals, false)
	c.Check(evm.IsChainV136(ETHChain, v136), Equals, evm.IsChainV130(ETHChain, v136))

	// ETH stays first: a 0x address resolves to ETH, never to BSC
	c.Check(evm.GetChain(v136), Equals, ETHChain)
	c.Check(evm.getChainV136(v136), Equals, ETHChain)
	c.Check(Address("tmaya1uuds8pd92qnnq0udw0rpg0szpgcslc9p8gps0z").GetChain(v136), Equals, BASEChain)
	c.Check(Address("bogus").getChainV136(v136), Equals, EmptyChain)

	// EVM addresses carry no network
	c.Check(evm.GetNetwork(v136, BSCChain), Equals, CurrentChainNetwork)
	c.Check(evm.getNetworkV136(ETHChain), Equals, evm.getNetworkV130(ETHChain))

	// With enforcement on below 1.136.0, BSC is not an EVM chain: the default branch
	// of IsChainV130 answers (true for any address), as a 1.135 binary does.
	EnableChainActivation()
	SetNetworkVersion(v135)
	c.Check(Address("tmaya1uuds8pd92qnnq0udw0rpg0szpgcslc9p8gps0z").IsChain(BSCChain, v135), Equals, true)
	c.Check(evm.IsChain(BSCChain, v135), Equals, true)
}

// TestAddressV136BeforeActivation: with enforcement on at 1.135.0, the V136 address
// functions (reached by any caller passing a version >= 1.136.0, e.g. LatestVersion)
// answer exactly as the V130 ones for BSC, for an unrecognised address and for an EVM
// address.
func (s *BSCSuite) TestAddressV136BeforeActivation(c *C) {
	EnableChainActivation()
	SetNetworkVersion(semver.MustParse("1.135.0"))
	v := semver.MustParse("1.136.0")
	for _, raw := range []string{"bogus", bscTestEVMAddr, "tmaya1uuds8pd92qnnq0udw0rpg0szpgcslc9p8gps0z"} {
		addr := Address(raw)
		c.Check(addr.getChainV136(v), Equals, addr.getChainV129(v), Commentf("%s", raw))
		c.Check(addr.GetChain(v), Equals, addr.getChainV129(v), Commentf("%s", raw))
		for _, chain := range []Chain{BSCChain, ETHChain, Chain("ZZZ")} {
			c.Check(addr.IsChainV136(chain, v), Equals, addr.IsChainV130(chain, v), Commentf("%s %s", raw, chain))
			c.Check(addr.getNetworkV136(chain), Equals, addr.getNetworkV130(chain), Commentf("%s %s", raw, chain))
		}
		a136, err136 := NewAddressV136(raw, v)
		a130, err130 := NewAddressV130(raw, v)
		c.Check(a136, Equals, a130)
		c.Check(err136 == nil, Equals, err130 == nil)
	}
	// an unrecognised address maps to no chain, never to the inactive BSC
	c.Check(Address("bogus").GetChain(v), Equals, EmptyChain)

	// once activated, BSC is a candidate (after ETH, so 0x still resolves to ETH)
	SetNetworkVersion(v)
	c.Check(Address(bscTestEVMAddr).GetChain(v), Equals, ETHChain)
	c.Check(Address("bogus").GetChain(v), Equals, EmptyChain)
}
