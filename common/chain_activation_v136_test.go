package common

import (
	"fmt"
	"slices"
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// V136ActivationSuite checks the activation rule for every chain added in V136
// together: at network version 1.135.0, with enforcement on, the V136 address
// functions must answer exactly what the 1.130 ones answer, and every common
// predicate must answer for each new chain exactly what it answers for a chain
// the binary does not know. Each chain's own suite covers its chain alone; this
// one catches a chain whose branch leaks into another chain's answers (e.g. a
// shared V136 address function or list predicate) before activation.
type V136ActivationSuite struct{}

var _ = Suite(&V136ActivationSuite{})

func (s *V136ActivationSuite) SetUpTest(c *C)    { resetChainActivation() }
func (s *V136ActivationSuite) TearDownTest(c *C) { resetChainActivation() }

// v136ActivationChains are the chains added in V136, all activated at 1.136.0.
var v136ActivationChains = []Chain{BSCChain, BCHChain, TRONChain, SOLChain}

// v136TestSOLAddr is base58 of 32 bytes of 9.
const v136TestSOLAddr = "cGfHiC6Kgg3FpFZvgwGcswsCRtp4aBP2fzuXRQPizuN"

// v136ActivationAddresses are one or more addresses of each V136 chain, a few
// addresses of live chains, and strings no chain recognises.
func v136ActivationAddresses() []string {
	bch := cashAddrEncode("bitcoincash", 0x00, bchTestHash)
	return []string{
		// BSC (EVM)
		bscTestEVMAddr,
		// BCH CashAddr, lower and upper case, P2SH, regtest
		bch,
		strings.ToUpper(bch),
		cashAddrEncode("bitcoincash", 0x08, bchTestHash),
		cashAddrEncode("bchreg", 0x00, bchTestHash),
		// TRON, incl. the prefixes the 1.130 ZEC guard rejects, a bad checksum
		// and a case variant
		tronUSDT,
		tronTM,
		tronTN,
		tronTEx,
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6u",
		"TR7nHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
		// SOL: a plain key, one with the ZEC t3 prefix, the system program
		// (refused as a destination), a sysvar, and a base58 64-byte signature
		// (not an address)
		v136TestSOLAddr,
		"t3oy7ETpjhovukfBGDs6x4bA5AYJ84ktmEVJadHj3o7",
		"11111111111111111111111111111111",
		"SysvarRent111111111111111111111111111111111",
		solSig([]byte{0x42}, "combined"),
		// live chains
		"1BvBMSEYstWetqTFn5Au4m4GFg7xJaNVN2",
		"bc1qar0srrr7xfkvy5l643lydnw9re59gtzzwf5mdq",
		"tmaya1f4l5dlqhaujgkxxqmug4stfvmvt58vx2t8l2rc",
		// unrecognised
		"",
		"zzz",
		"notanaddress1234567890",
		"Tz:bad",
	}
}

// v136ActivationPredicates evaluates the common predicates the activation rule
// covers for chain.
func v136ActivationPredicates(c *C, chain Chain) map[string]string {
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
	set("ApproximateBlockMilliseconds", chain.ApproximateBlockMilliseconds())
	set("InboundNotes", chain.InboundNotes())
	set("DefaultCoinbase", chain.DefaultCoinbase())
	set("MaxMemoLength", chain.MaxMemoLength(NoAddress))
	for _, a := range v136ActivationAddresses() {
		set("MaxMemoLength("+a+")", chain.MaxMemoLength(Address(a)))
		set("IsValidAddress("+a+")", chain.IsValidAddress(Address(a)))
	}
	assets := map[string]string{"BNB": "BNB", "BCH": "BCH", "TRX": "TRX", "SOL": "SOL", "<chain>": strings.ToUpper(chain.String())}
	for key, symbol := range assets {
		asset := Asset{Chain: chain, Symbol: Symbol(symbol), Ticker: Ticker(symbol)}
		set("Asset.IsGasAsset("+key+")", asset.IsGasAsset())
		set("Asset.ShortCode("+key+")", asset.ShortCode())
	}

	pk, err := NewPubKey(bscTestPubKey)
	c.Assert(err, IsNil)
	addr, err := pk.GetAddress(chain)
	set("PubKey.GetAddress", fmt.Sprintf("%s/%v", addr, err))
	return out
}

func errString(err error) string {
	if err == nil {
		return "<nil>"
	}
	return err.Error()
}

// checkV136AddressFunctionsMatchV135 asserts that the V136 address functions,
// and the dispatchers at the latest version, answer as the 1.135 ones.
func checkV136AddressFunctionsMatchV135(c *C, label string) {
	unknown := Chain("ZZZ")
	chains := append(append([]Chain{unknown, BTCChain, ETHChain, ZECChain}, v136ActivationChains...),
		Chain(strings.ToLower(BCHChain.String())), Chain(strings.ToLower(BSCChain.String())),
		Chain(strings.ToLower(TRONChain.String())), Chain(strings.ToLower(SOLChain.String())))
	for _, a := range v136ActivationAddresses() {
		comment := Commentf("%s: %q", label, a)
		v135, errV135 := NewAddressV135(a, LatestVersion)
		v136, errV136 := NewAddressV136(a, LatestVersion)
		c.Check(v136, Equals, v135, comment)
		c.Check(errString(errV136), Equals, errString(errV135), comment)
		txV136, errTxV136 := NewTxIDV136(a)
		txID, errTxID := NewTxID(a)
		c.Check(txV136, Equals, txID, comment)
		c.Check(errString(errTxV136), Equals, errString(errTxID), comment)
		latest, errLatest := NewAddress(a, LatestVersion)
		c.Check(latest, Equals, v135, comment)
		c.Check(errString(errLatest), Equals, errString(errV135), comment)

		addr := Address(a)
		c.Check(addr.getChainV136(LatestVersion), Equals, addr.getChainV129(LatestVersion), comment)
		c.Check(addr.GetChain(LatestVersion), Equals, addr.getChainV129(LatestVersion), comment)
		for _, chain := range chains {
			cc := Commentf("%s: %q on %s", label, a, chain)
			c.Check(addr.IsChainV136(chain, LatestVersion), Equals, addr.IsChainV135(chain, LatestVersion), cc)
			c.Check(addr.IsChain(chain, LatestVersion), Equals, addr.IsChainV135(chain, LatestVersion), cc)
			c.Check(addr.getNetworkV136(chain), Equals, addr.getNetworkV135(chain), cc)
			c.Check(addr.GetNetwork(LatestVersion, chain), Equals, addr.getNetworkV135(chain), cc)
		}
		// a new chain is an unknown chain
		for _, chain := range v136ActivationChains {
			cc := Commentf("%s: %q on %s", label, a, chain)
			c.Check(addr.IsChainV136(chain, LatestVersion), Equals, addr.IsChainV135(unknown, LatestVersion), cc)
			c.Check(addr.getNetworkV136(chain), Equals, addr.getNetworkV135(unknown), cc)
		}
	}
}

func checkV136PredicatesMatchUnknown(c *C, label string) {
	unknown := v136ActivationPredicates(c, Chain("ZZZ"))
	for _, chain := range v136ActivationChains {
		for _, variant := range []Chain{chain, Chain(strings.ToLower(chain.String()))} {
			c.Check(v136ActivationPredicates(c, variant), DeepEquals, unknown, Commentf("%s: %s", label, variant))
		}
	}
}

func (s *V136ActivationSuite) TestV136ChainsInactiveBefore136(c *C) {
	EnableChainActivation()

	// no network version recorded yet: fail closed
	checkV136AddressFunctionsMatchV135(c, "version unset")
	checkV136PredicatesMatchUnknown(c, "version unset")

	SetNetworkVersion(semver.MustParse("1.135.0"))
	for _, chain := range v136ActivationChains {
		c.Assert(chain.IsActivated(), Equals, false, Commentf("%s", chain))
	}
	checkV136AddressFunctionsMatchV135(c, "1.135.0")
	checkV136PredicatesMatchUnknown(c, "1.135.0")
}

func (s *V136ActivationSuite) TestV136ChainsActiveFrom136(c *C) {
	EnableChainActivation()
	SetNetworkVersion(semver.MustParse("1.136.0"))
	unknown := v136ActivationPredicates(c, Chain("ZZZ"))
	for _, chain := range v136ActivationChains {
		c.Check(chain.IsActivated(), Equals, true, Commentf("%s", chain))
		c.Check(v136ActivationPredicates(c, chain), Not(DeepEquals), unknown, Commentf("%s", chain))
	}

	// each chain's own address resolves to it once active
	bch := Address(cashAddrEncode(bchCurrentPrefix(), 0x00, bchTestHash))
	c.Check(bch.GetChain(LatestVersion), Equals, BCHChain)
	c.Check(bch.IsChain(BCHChain, LatestVersion), Equals, true)
	c.Check(Address(bscTestEVMAddr).IsChain(BSCChain, LatestVersion), Equals, true)
	c.Check(Address(bscTestEVMAddr).GetChain(LatestVersion), Equals, ETHChain) // ETH stays first
	for _, tron := range []string{tronUSDT, tronTM, tronTN, tronTEx} {
		addr, err := NewAddress(tron, LatestVersion)
		c.Check(err, IsNil, Commentf("%s", tron))
		c.Check(addr.String(), Equals, tron)
		c.Check(addr.GetChain(LatestVersion), Equals, TRONChain, Commentf("%s", tron))
	}
	for _, sol := range []string{v136TestSOLAddr, "t3oy7ETpjhovukfBGDs6x4bA5AYJ84ktmEVJadHj3o7"} {
		addr, err := NewAddress(sol, LatestVersion)
		c.Check(err, IsNil, Commentf("%s", sol))
		c.Check(addr.String(), Equals, sol)
		c.Check(addr.GetChain(LatestVersion), Equals, SOLChain, Commentf("%s", sol))
	}
	c.Check(Address("11111111111111111111111111111111").IsChain(SOLChain, LatestVersion), Equals, false)
	sig := solSig([]byte{0x42}, "combined")
	tx, err := NewTxIDV136(sig)
	c.Check(err, IsNil)
	c.Check(tx.String(), Equals, sig)
	// and an unrecognised one still resolves to no chain
	c.Check(Address("notanaddress1234567890").GetChain(LatestVersion), Equals, EmptyChain)
}
