package common

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	"github.com/blang/semver"
	"github.com/btcsuite/btcd/chaincfg"
	"github.com/btcsuite/btcutil"
	"github.com/btcsuite/btcutil/bech32"
	bchchaincfg "github.com/gcash/bchd/chaincfg"
	"github.com/gcash/bchutil"
	ret "github.com/radixdlt/radix-engine-toolkit-go/v2/radix_engine_toolkit_uniffi"
	"gitlab.com/mayachain/cardano-go"
	dashutil "gitlab.com/mayachain/dashd-go/btcutil"
	dashchaincfg "gitlab.com/mayachain/dashd-go/chaincfg"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type Address string

const (
	// MaxAddressLength bounds decoder work while accommodating Zcash unified and
	// Cardano Byron addresses. Address encodings use ASCII, so this is a byte limit.
	MaxAddressLength = 512

	NoAddress      = Address("")
	NoopAddress    = Address("noop")
	EVMNullAddress = Address("0x0000000000000000000000000000000000000000")
	// TreasuryAddress is defined in address_treasury_*.go with build tags for network-specific addresses

	// ZEC shielded address prefixes (include bech32 separator '1' for precision)
	// Sprout (deprecated legacy shielded pool) - uses base58, no separator
	zecSproutMainnetPrefix = "zc"
	zecSproutRegtestPrefix = "zt" // Also used for testnet

	// Sapling (current shielded pool) - bech32 format with '1' separator
	zecShieldedMainnetPrefix = "zs1"
	zecShieldedTestnetPrefix = "ztestsapling1"
	zecShieldedRegtestPrefix = "zregtestsapling1"

	// Note: Orchard (newest shielded pool) does not have standalone address prefixes.
	// Orchard only exists as a component within unified addresses (u1, utest, uregtest).
)

var addressRegexV111 = regexp.MustCompile("^[:_A-Za-z0-9]*$")

func NewAddress(address string, version semver.Version) (Address, error) {
	switch {
	case version.GTE(semver.MustParse("1.137.0")): // V137 chains: DCR
		return NewAddressV137(address, version)
	case version.GTE(semver.MustParse("1.136.0")): // V136 chains: BSC, BCH, TRON, SOL
		return NewAddressV136(address, version)
	case version.GTE(semver.MustParse("1.135.0")):
		return NewAddressV135(address, version)
	case version.GTE(semver.MustParse("1.130.0")): // C1: panic-safe ADA address decode
		return NewAddressV130(address, version)
	case version.GTE(semver.MustParse("1.129.0")): // add cardano
		return NewAddressV129(address, version)
	case version.GTE(semver.MustParse("1.127.0")): // feat/tex-zec-new
		return NewAddressV127(address, version)
	case version.GTE(semver.MustParse("1.125.0")): // fix-zec-shielded-validation
		return NewAddressV125(address)
	case version.GTE(semver.MustParse("1.124.0")): // zec-shielded
		return NewAddressV124(address)
	case version.GTE(semver.MustParse("1.120.0")): // zcash
		return NewAddressV120(address)
	case version.GTE(semver.MustParse("1.111.0")):
		return NewAddressV111(address)
	default:
		return NewAddressV1(address)
	}
}

// NewAddressV137 parses an address from network version 1.137.0.
//
// Decred canonical version-0 P2PKH ECDSA secp256k1 (Ds/Ts/Rs) and P2SH
// (Dc/Tc/Rc) Base58Check addresses are checked once DCRChain is activated; all
// other inputs take the 1.136 rules verbatim.
func NewAddressV137(address string, version semver.Version) (Address, error) {
	if len(address) > MaxAddressLength {
		return NoAddress, fmt.Errorf("address exceeds maximum length of %d bytes", MaxAddressLength)
	}
	if DCRChain.IsActivated() {
		if _, _, ok := decodeDCRAddressV137(address); ok {
			return Address(address), nil
		}
	}
	return NewAddressV136(address, version)
}

// NewAddressV136 parses an address from network version 1.136.0.
//
// The input is length-bounded first, as in NewAddressV135. Each chain added in
// V136 is then checked, and only once it is activated; any other address takes
// the 1.135 rules, exactly as on a 1.135 binary. BSC needs no rule of its own:
// its 0x addresses are already accepted by the 1.135 parser.
// BCH: a CashAddr written without prefix, returned lower-case so one address has
// one key (decodeBCHCashAddrV136 never accepts a Sprout or ZEC-prefixed string).
//
// TRON is checked first: the ZEC prefix guard of the 1.135 rules rejects every
// address whose lower-cased form starts with tm/tn/tex, which includes valid TRON
// addresses (TM..., TN..., TEx...), vault addresses among them. Only canonical
// base58check TRON addresses with a valid checksum are accepted (DecodeTRONAddress).
func NewAddressV136(address string, version semver.Version) (Address, error) {
	if len(address) > MaxAddressLength {
		return NoAddress, fmt.Errorf("address exceeds maximum length of %d bytes", MaxAddressLength)
	}
	if TRONChain.IsActivated() && IsValidTRONAddress(address) {
		return Address(address), nil
	}
	// SOL: checked before the 1.135 rules, whose ZEC prefix guard (t1, t3, tm,
	// tn, tex, u1, ...) and Sprout guard (zc, zt) would reject some valid SOL
	// addresses. A base58 string that decodes to 32 bytes is no other chain's
	// address format (a TRON address decodes to 25 bytes, a CashAddr is not
	// 32-byte base58), except some bech32 strings (maya1..., thor1...), which
	// isSOLAddressV136 leaves to the 1.135 rules. The address is returned
	// unchanged: base58 is case sensitive.
	if SOLChain.IsActivated() && isSOLAddressV136(address) {
		return Address(address), nil
	}
	if BCHChain.IsActivated() {
		if canonical, _, ok := decodeBCHCashAddrV136(address); ok {
			return Address(canonical), nil
		}
	}
	return NewAddressV135(address, version)
}

// NewAddressV135 bounds input before any address decoder. NewAddress also runs
// during transaction execution, so earlier versions retain their parsing rules.
func NewAddressV135(address string, version semver.Version) (Address, error) {
	if len(address) > MaxAddressLength {
		return NoAddress, fmt.Errorf("address exceeds maximum length of %d bytes", MaxAddressLength)
	}
	return NewAddressV130(address, version)
}

func (addr Address) IsChain(chain Chain, version semver.Version) bool {
	switch {
	case version.GTE(semver.MustParse("1.137.0")): // V137 chains: DCR
		return addr.IsChainV137(chain, version)
	case version.GTE(semver.MustParse("1.136.0")): // V136 chains: BSC, BCH, TRON, SOL
		return addr.IsChainV136(chain, version)
	case version.GTE(semver.MustParse("1.135.0")): // BTC segwit HRP allow-list
		return addr.IsChainV135(chain, version)
	case version.GTE(semver.MustParse("1.130.0")): // C1: panic-safe ADA address decode
		return addr.IsChainV130(chain, version)
	case version.GTE(semver.MustParse("1.129.0")): // add cardano
		return addr.IsChainV129(chain, version)
	case version.GTE(semver.MustParse("1.127.0")): // feat/tex-zec-new
		return addr.IsChainV127(chain, version)
	case version.GTE(semver.MustParse("1.125.0")): // fix-zec-shielded-validation
		return addr.IsChainV125(chain, version)
	case version.GTE(semver.MustParse("1.124.0")): // zec-shielded
		return addr.IsChainV124(chain)
	case version.GTE(semver.MustParse("1.120.0")): // zcash
		return addr.IsChainV120(chain)
	case version.GTE(semver.MustParse("1.112.0")):
		return addr.IsChainV112(chain)
	case version.GTE(semver.MustParse("1.111.0")):
		return addr.IsChainV111(chain)
	case version.GTE(semver.MustParse("1.108.0")):
		return addr.IsChainV108(chain)
	default:
		return addr.IsChainV107(chain)
	}
}

// IsChainV137 reports whether addr belongs to chain from network version 1.137.0.
// Once DCRChain is activated, only canonical version-0 P2PKH ECDSA secp256k1
// and P2SH addresses for the current Decred network (dcrNetworkParamsV137) are
// accepted; before activation DCR takes the 1.136 default branch.
func (addr Address) IsChainV137(chain Chain, version semver.Version) bool {
	if chain.Equals(DCRChain) && chain.IsActivated() {
		_, params, ok := decodeDCRAddressV137(addr.String())
		return ok && params.Net == dcrNetworkParamsV137().Net
	}
	return addr.IsChainV136(chain, version)
}

// IsChainV136 reports whether addr belongs to chain from network version 1.136.0.
// BSC is an EVM chain (GetEVMChains), so a BSC address is a 0x address, the same
// rule IsChainV135 applies to every EVM chain. Before BSC is activated, IsEVM is
// false for BSC and the default branch answers, as it does on a 1.135 binary.
// BCH accepts CashAddr only (legacy base58 is byte-identical to BTC; prefixed,
// token-aware, P2SH32 and public key forms are rejected), and only of the BCH
// network the current network signs on (bchNetworkParamsV136): the signer
// cannot decode a CashAddr of another network, so an outbound to one would
// stay in the queue. Before activation BCH is an unknown chain and takes the
// 1.135 default. A TRON address is a canonical base58check address
// (DecodeTRONAddress); while TRON is not activated it takes the default branch
// of the 1.135 rules, as on a binary without TRON.
func (addr Address) IsChainV136(chain Chain, version semver.Version) bool {
	if chain.Equals(TRONChain) && chain.IsActivated() {
		return IsValidTRONAddress(addr.String())
	}
	// SOL: bech32 strings (maya1..., thor1...) and program and sysvar accounts
	// are refused as destinations.
	if chain.Equals(SOLChain) && chain.IsActivated() {
		return isSOLAddressV136(addr.String()) && !isSOLBlacklistedAddress(addr.String())
	}
	if chain == BCHChain && chain.IsActivated() {
		_, params, ok := decodeBCHCashAddrV136(addr.String())
		return ok && params.Net == bchNetworkParamsV136().Net
	}
	return addr.IsChainV135(chain, version)
}

// bchNetworkParamsV136 returns the BCH network of the current network, as the
// BCH signer maps it: MainNet and StageNet sign on BCH mainnet, TestNet on
// testnet3 and MockNet on regtest.
func bchNetworkParamsV136() *bchchaincfg.Params {
	switch CurrentChainNetwork {
	case MockNet:
		return &bchchaincfg.RegressionNetParams
	case TestNet:
		return &bchchaincfg.TestNet3Params
	default:
		return &bchchaincfg.MainNetParams
	}
}

// IsChainV135 is IsChainV130 with BTC segwit addresses restricted to BTC HRPs.
func (addr Address) IsChainV135(chain Chain, version semver.Version) bool {
	if addr.String() == "" {
		return false
	}

	if chain.IsEVM() {
		return strings.HasPrefix(addr.String(), "0x")
	}
	switch chain {
	case BNBChain:
		prefix, _, _ := bech32.Decode(addr.String())
		return prefix == "bnb" || prefix == "tbnb"
	case AZTECChain:
		prefix, _, _ := bech32.Decode(addr.String())
		return prefix == "aztec" || prefix == "taztec" || prefix == "saztec"
	case BASEChain:
		prefix, _, _ := bech32.Decode(addr.String())
		return prefix == "maya" || prefix == "tmaya" || prefix == "smaya"
	case THORChain:
		prefix, _, _ := bech32.Decode(addr.String())
		return prefix == "thor" || prefix == "tthor"
	case KUJIChain:
		prefix, _, _ := bech32.Decode(addr.String())
		return prefix == "kujira"
	case BTCChain:
		// A bech32/bech32m string is a BTC address only under a BTC HRP. The
		// btcutil decoders below accept any registered segwit HRP (e.g. simnet
		// "sb") regardless of the params they are given, so they must not see one.
		//
		// Under a BTC HRP the string must still decode as a segwit address: a
		// checksum-valid string with a bad witness version or program length is
		// not payable, and the signer would fail on it on every attempt.
		if hrp, ok := segwitHRP(addr.String()); ok {
			if hrp != "bc" && hrp != "tb" && hrp != "bcrt" {
				return false
			}
			for _, params := range []*chaincfg.Params{&chaincfg.MainNetParams, &chaincfg.TestNet3Params, &chaincfg.RegressionNetParams} {
				if _, err := btcutil.DecodeAddress(addr.String(), params); err == nil {
					return true
				}
			}
			return false
		}
		_, err := btcutil.DecodeAddress(addr.String(), &chaincfg.MainNetParams)
		if err == nil {
			return true
		}
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		return false
	case DASHChain:
		// Dash has no segwit: only P2PKH and P2SH outputs are payable. The dashd-go
		// btcutil fork also decodes segwit/taproot strings (e.g. bc1...) and raw
		// pubkeys, which the DASH signer cannot pay.
		for _, params := range []*dashchaincfg.Params{&dashchaincfg.MainNetParams, &dashchaincfg.TestNet3Params, &dashchaincfg.RegressionNetParams} {
			decoded, err := dashutil.DecodeAddress(addr.String(), params)
			if err != nil {
				continue
			}
			switch decoded.(type) {
			case *dashutil.AddressPubKeyHash, *dashutil.AddressScriptHash:
				return true
			}
		}
		return false
	case XRDChain:
		_, err := ret.NewAddress(addr.String())
		return err == nil
	case ZECChain:
		return addr.isValidZcashAddress(version)
	case ADAChain:
		if decodeCardanoAddressSafe(addr.String(), cardano.NetworkMainNet) == nil {
			return true
		}
		if decodeCardanoAddressSafe(addr.String(), cardano.NetworkPreProd) == nil {
			return true
		}
		if decodeCardanoAddressSafe(addr.String(), cardano.NetworkPrivateNet) == nil {
			return true
		}
		return false
	default:
		return true
	}
}

func (addr Address) GetChain(version semver.Version) Chain {
	switch {
	case version.GTE(semver.MustParse("1.137.0")): // V137 chains: DCR
		return addr.getChainV137(version)
	case version.GTE(semver.MustParse("1.136.0")): // V136 chains: BSC, BCH, TRON, SOL
		return addr.getChainV136(version)
	case version.GTE(semver.MustParse("1.129.0")): // add cardano
		return addr.getChainV129(version)
	case version.GTE(semver.MustParse("1.120.0")): // zcash
		return addr.getChainV120(version)
	case version.GTE(semver.MustParse("1.112.0")):
		return addr.getChainV112(version)
	case version.GTE(semver.MustParse("1.109.0")):
		return addr.getChainV109(version)
	case version.GTE(semver.MustParse("1.107.0")):
		return addr.getChainV107(version)
	default:
		return addr.getChainV105(version)
	}
}

// getChainV137 extends getChainV136 with DCRChain once activated.
func (addr Address) getChainV137(version semver.Version) Chain {
	if chain := addr.getChainV136(version); !chain.IsEmpty() {
		return chain
	}
	if DCRChain.IsActivated() && addr.IsChain(DCRChain, version) {
		return DCRChain
	}
	return EmptyChain
}

// getChainV136 adds each V136 chain to the candidate chains once it is activated.
// ETH stays first, so a 0x address still resolves to ETH. Before activation a
// chain is left out: IsChain answers true for any address on a chain it does not
// know, so listing an inactive chain would map an unrecognised address to it
// instead of EmptyChain.
func (addr Address) getChainV136(version semver.Version) Chain {
	chains := []Chain{ETHChain, BNBChain, BASEChain, BTCChain, DASHChain, THORChain, KUJIChain, AVAXChain, ARBChain, XRDChain, ZECChain, ADAChain}
	for _, chain := range []Chain{BSCChain, BCHChain, TRONChain, SOLChain} {
		if chain.IsActivated() {
			chains = append(chains, chain)
		}
	}
	for _, chain := range chains {
		if addr.IsChain(chain, version) {
			return chain
		}
	}
	return EmptyChain
}

func (addr Address) GetNetwork(version semver.Version, chain Chain) ChainNetwork {
	switch {
	case version.GTE(semver.MustParse("1.137.0")): // V137 chains: DCR
		return addr.getNetworkV137(chain)
	case version.GTE(semver.MustParse("1.136.0")): // V136 chains: BSC, BCH, TRON, SOL; ZEC: classify ZIP 316 Rev 2 UAs
		return addr.getNetworkV136(chain)
	case version.GTE(semver.MustParse("1.135.0")): // BTC segwit HRP allow-list
		return addr.getNetworkV135(chain)
	case version.GTE(semver.MustParse("1.130.0")): // C1: panic-safe ADA address decode
		return addr.getNetworkV130(chain)
	case version.GTE(semver.MustParse("1.129.0")): // add cardano
		return addr.getNetworkV129(chain)
	case version.GTE(semver.MustParse("1.127.0")): // feat/tex-zec-new
		return addr.getNetworkV127(chain)
	case version.GTE(semver.MustParse("1.120.0")): // zcash
		return addr.getNetworkV120(chain)
	case version.GTE(semver.MustParse("1.111.0")):
		return addr.getNetworkV111(chain)
	default:
		return addr.getNetworkV1(version, chain)
	}
}

// getNetworkV137 returns the network of addr from network version 1.137.0.
func (addr Address) getNetworkV137(chain Chain) ChainNetwork {
	if chain.Equals(DCRChain) && chain.IsActivated() {
		if _, params, ok := decodeDCRAddressV137(addr.String()); ok {
			switch params.Net {
			case dcrMainNetParams.Net:
				if CurrentChainNetwork == StageNet {
					return StageNet
				}
				return MainNet
			case dcrTestNet3Params.Net:
				return TestNet
			case dcrRegNetParams.Net:
				return MockNet
			}
		}
	}
	return addr.getNetworkV136(chain)
}

// getNetworkV136 returns the network of addr from network version 1.136.0. BSC
// addresses carry no network prefix, so BSC takes the EVM branch of getNetworkV135
// (the current network). A BCH CashAddr is matched against each network's prefix.
// TRON uses one address prefix on every network and takes the 1.135 default (the
// current network). A ZEC address is classified by the 1.136 validator, so ZIP
// 316 Revision 2 unified addresses (zu…/tu…) resolve to their own network.
func (addr Address) getNetworkV136(chain Chain) ChainNetwork {
	if chain == ZECChain && addr != NoAddress {
		switch {
		case zec.ValidateAddressV136(addr.String(), zec.NetworkMain) == nil:
			if CurrentChainNetwork == StageNet {
				return StageNet
			}
			return MainNet
		case zec.ValidateAddressV136(addr.String(), zec.NetworkRegtest) == nil:
			return MockNet
		case zec.ValidateAddressV136(addr.String(), zec.NetworkTest) == nil:
			return TestNet
		}
		return CurrentChainNetwork
	}
	if chain == BCHChain && chain.IsActivated() {
		if _, params, ok := decodeBCHCashAddrV136(addr.String()); ok {
			switch params.Net {
			case bchchaincfg.MainNetParams.Net:
				if CurrentChainNetwork == StageNet {
					return StageNet
				}
				return MainNet
			case bchchaincfg.TestNet3Params.Net:
				return TestNet
			case bchchaincfg.RegressionNetParams.Net:
				return MockNet
			}
		}
	}
	return addr.getNetworkV135(chain)
}

// getNetworkV135 is getNetworkV130 with any non-BTC segwit HRP resolved to MockNet,
// never to mainnet.
func (addr Address) getNetworkV135(chain Chain) ChainNetwork {
	mainNetPredicate := func() ChainNetwork {
		if CurrentChainNetwork == StageNet {
			return StageNet
		}
		return MainNet
	}
	if addr == NoAddress {
		return mainNetPredicate()
	}
	// EVM addresses don't have different prefixes per network
	if chain.IsEVM() {
		return CurrentChainNetwork
	}
	switch chain {
	case BNBChain:
		prefix, _, _ := bech32.Decode(addr.String())
		if strings.EqualFold(prefix, "bnb") {
			return mainNetPredicate()
		}
		if strings.EqualFold(prefix, "tbnb") {
			return TestNet
		}
	case AZTECChain:
		return CurrentChainNetwork
	case BASEChain:
		prefix, _, _ := bech32.Decode(addr.String())
		if strings.EqualFold(prefix, "maya") {
			return mainNetPredicate()
		}
		if strings.EqualFold(prefix, "tmaya") {
			return TestNet
		}
		if strings.EqualFold(prefix, "smaya") {
			return StageNet
		}
	case KUJIChain:
		return CurrentChainNetwork
	case THORChain:
		prefix, _, _ := bech32.Decode(addr.String())
		if strings.EqualFold(prefix, "thor") {
			return mainNetPredicate()
		}
		if strings.EqualFold(prefix, "tthor") {
			return TestNet
		}
	case BTCChain:
		prefix, isSegwit := segwitHRP(addr.String())
		switch {
		case prefix == "bc":
			return mainNetPredicate()
		case prefix == "tb":
			return TestNet
		case prefix == "bcrt":
			return MockNet
		case isSegwit:
			// Any other segwit HRP (e.g. simnet "sb") is never this network's
			// mainnet, whatever btcutil would decode it as.
			return MockNet
		default:
			_, err := btcutil.DecodeAddress(addr.String(), &chaincfg.MainNetParams)
			if err == nil {
				return mainNetPredicate()
			}
			_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.TestNet3Params)
			if err == nil {
				return TestNet
			}
			_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.RegressionNetParams)
			if err == nil {
				return MockNet
			}
		}
	case DASHChain:
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return mainNetPredicate()
		}
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return TestNet
		}
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.RegressionNetParams)
		if err == nil {
			return MockNet
		}
	case XRDChain:
		retAddr, err := ret.NewAddress(addr.String())
		if err != nil {
			return mainNetPredicate()
		}
		switch retAddr.NetworkId() {
		case 1:
			return mainNetPredicate()
		case 2:
			return StageNet
		case 34:
			return TestNet
		case 240:
			return MockNet
		default:
			return mainNetPredicate()
		}
	case ZECChain:
		if zec.ValidateAddressV127(addr.String(), zec.NetworkMain) == nil {
			return mainNetPredicate()
		}
		if zec.ValidateAddressV127(addr.String(), zec.NetworkRegtest) == nil {
			return MockNet
		}
		if zec.ValidateAddressV127(addr.String(), zec.NetworkTest) == nil {
			return TestNet
		}
	case ADAChain:
		if decodeCardanoAddressSafe(addr.String(), cardano.NetworkMainNet) == nil {
			return mainNetPredicate()
		}
		if decodeCardanoAddressSafe(addr.String(), cardano.NetworkPreProd) == nil {
			return TestNet
		}
		if decodeCardanoAddressSafe(addr.String(), cardano.NetworkPrivateNet) == nil {
			return MockNet
		}
	}
	return CurrentChainNetwork
}

// bchCashAddrParamsV136 are the networks whose CashAddr prefix is accepted.
var bchCashAddrParamsV136 = []*bchchaincfg.Params{
	&bchchaincfg.MainNetParams,
	&bchchaincfg.TestNet3Params,
	&bchchaincfg.RegressionNetParams,
}

// decodeBCHCashAddrV136 decodes a BCH CashAddr written without its network
// prefix. It returns the canonical lower-case form and the network on success.
//
// Only P2PKH and P2SH with a 20-byte hash, in their canonical encoding, are
// accepted. bchutil.DecodeAddress alone is not enough: it lower-cases mixed
// case, decodes legacy base58 (the same bytes as a BTC address) and raw public
// keys, and maps any unknown version byte, including the token-aware ones, to
// P2PKH. Re-encoding the decoded hash and comparing catches every
// non-canonical form.
func decodeBCHCashAddrV136(address string) (string, *bchchaincfg.Params, bool) {
	if address == "" || strings.Contains(address, ":") {
		return "", nil, false
	}
	lower := strings.ToLower(address)
	if address != lower && address != strings.ToUpper(address) {
		return "", nil, false // mixed case is invalid CashAddr
	}
	for _, params := range bchCashAddrParamsV136 {
		decoded, err := bchutil.DecodeAddress(lower, params)
		if err != nil {
			continue
		}
		switch decoded.(type) {
		case *bchutil.AddressPubKeyHash, *bchutil.AddressScriptHash:
		default:
			continue
		}
		if decoded.EncodeAddress() != lower {
			continue
		}
		return lower, params, true
	}
	return "", nil, false
}

func (addr Address) AccAddress() (cosmos.AccAddress, error) {
	return cosmos.AccAddressFromBech32(addr.String())
}

func (addr Address) Equals(addr2 Address) bool {
	return strings.EqualFold(addr.String(), addr2.String())
}

// AddressEqualsV136 compares addresses by the identity rules of chain.
//
//   - SOL base58 is case sensitive and has no checksum, so a case variant of a
//     SOL address is another valid account: SOL addresses must match exactly.
//   - TRON base58check is case sensitive too. MAYAChain only accepts the
//     canonical spelling (DecodeTRONAddress) and bifrost reports every TRON
//     address re-encoded from its bytes, so honest strings are canonical and
//     an exact match is the byte match.
//
// Every other chain keeps Address.Equals (case-insensitive): EVM hex,
// bech32/bech32m, BCH CashAddr and the UTXO base58 chains (BTC legacy, DASH,
// transparent ZEC), whose checksums make a case variant an invalid address.
func AddressEqualsV136(chain Chain, addr, addr2 Address) bool {
	if chain.Equals(SOLChain) || chain.Equals(TRONChain) {
		return addr.String() == addr2.String()
	}
	return addr.Equals(addr2)
}

// segwitHRP returns the lower-cased human-readable part of a bech32 or bech32m
// string, and whether the string decodes as one.
func segwitHRP(addr string) (string, bool) {
	hrp, _, _, err := bech32.DecodeGeneric(addr)
	if err != nil {
		return "", false
	}
	return strings.ToLower(hrp), true
}

// OutboundReceiver returns the address the signer pays for a scheduled destination.
// ZEC TEX and unified addresses can encode a different on-chain receiver.
func (addr Address) OutboundReceiver(chain Chain, version semver.Version) Address {
	if chain.Equals(ZECChain) {
		return addr.NormalizeZcashAddressForOutbound(version)
	}
	return addr
}

// SameOutboundDestination reports whether an observed outbound destination is the
// scheduled one. For BTC it compares the segwit witness version and program, so
// the same output script matches whatever HRP either side is spelled with (the
// chain daemon reports its canonical spelling). Everything else falls back to
// Address.Equals.
func SameOutboundDestination(chain Chain, scheduled, observed Address) bool {
	if scheduled.Equals(observed) {
		return true
	}
	if !chain.Equals(BTCChain) {
		return false
	}
	_, a, _, errA := bech32.DecodeGeneric(scheduled.String())
	_, b, _, errB := bech32.DecodeGeneric(observed.String())
	if errA != nil || errB != nil || len(a) == 0 {
		return false
	}
	return bytes.Equal(a, b)
}

// SameOutboundDestinationV136 is SameOutboundDestination with the destinations
// compared by AddressEqualsV136 first, so a SOL or TRON outbound only matches
// the exact scheduled address: a SOL case variant is another valid account, and
// paying it must leave the outbound unmatched (and the vault slashed) instead
// of marking it done. The BTC witness-program fallback is unchanged.
func SameOutboundDestinationV136(chain Chain, scheduled, observed Address) bool {
	if AddressEqualsV136(chain, scheduled, observed) {
		return true
	}
	if !chain.Equals(BTCChain) {
		return false
	}
	_, a, _, errA := bech32.DecodeGeneric(scheduled.String())
	_, b, _, errB := bech32.DecodeGeneric(observed.String())
	if errA != nil || errB != nil || len(a) == 0 {
		return false
	}
	return bytes.Equal(a, b)
}

func (addr Address) IsEmpty() bool {
	return strings.TrimSpace(addr.String()) == ""
}

func (addr Address) IsNoop() bool {
	return addr.Equals(NoopAddress)
}

func (addr Address) String() string {
	return string(addr)
}

func (addr Address) AbbreviatedString(version semver.Version) string {
	if addr.GetChain(version) == XRDChain {
		abbreviatedAddr, _ := strings.CutPrefix(addr.String(), RadixAccountAddressPrefix)
		return abbreviatedAddr
	}

	return addr.String()
}

// tryUnabbreviateAddress try to unabbreviate the address with specific rule
func tryUnabbreviateAddress(addr string, chain Chain) string {
	if chain == XRDChain {
		// unabbreviate into an account address, but only if this isn't already a valid address
		if _, err := ret.NewAddress(addr); err != nil {
			addrWithoutPrefix := addr
			match := false
			for _, nextPrefix := range RadixPrefixAbbreviations {
				addrWithoutPrefix, match = strings.CutPrefix(addr, nextPrefix)
				if match {
					break
				}
			}
			return RadixAccountAddressPrefix + addrWithoutPrefix
		}
	}

	return addr
}

// DecodeCardanoAddressSafe wraps cardano.DecodeAddress with panic recovery and returns the
// decoded address. It hardens the parser against malformed input: the underlying decoder
// indexes the decoded payload's first byte without a length check and panics on an
// empty/short bech32 data section (e.g. the valid-checksum, empty-payload string
// "addr1mykd6t"). Callers running outside a recover() — bifrost signer goroutines and
// unrecovered consensus contexts such as the EndBlock swap queue and refund processing —
// use this to reject a malformed ADA address cleanly rather than crashing. Scoping the
// recover to the decode (rather than the whole caller) keeps unrelated panics visible.
func DecodeCardanoAddressSafe(address string, network cardano.Network) (addr cardano.Address, err error) {
	defer func() {
		if r := recover(); r != nil {
			addr, err = nil, fmt.Errorf("invalid cardano address %q: %v", address, r)
		}
	}()
	return cardano.DecodeAddress(address, network)
}

// decodeCardanoAddressSafe validates a Cardano (ADA) bech32 address for the given network,
// discarding the decoded value. See DecodeCardanoAddressSafe for the panic it guards.
func decodeCardanoAddressSafe(address string, network cardano.Network) error {
	_, err := DecodeCardanoAddressSafe(address, network)
	return err
}

func (addr Address) isValidZcashAddress(version semver.Version) bool {
	return isValidZcashAddress(addr.String(), version)
}

func isValidZcashAddress(address string, version semver.Version) bool {
	if strings.TrimSpace(address) == "" {
		return false
	}
	for _, network := range []zec.Network{zec.NetworkMain, zec.NetworkRegtest, zec.NetworkTest} {
		if zec.ValidateAddress(address, network, version) == nil {
			return true
		}
	}
	return false
}

// IsOrHasTransparentZcashAddress checks if the Zcash address has transparent component
func (addr Address) IsOrHasTransparentZcashAddress(version semver.Version) bool {
	// Check mainnet
	if zec.IsOrHasValidTransparentAddress(addr.String(), zec.NetworkMain, version) {
		return true
	}
	// Check regtest
	if zec.IsOrHasValidTransparentAddress(addr.String(), zec.NetworkRegtest, version) {
		return true
	}
	return false
}

// IsShieldedZcashAddress checks if the address is a shielded Zcash address (Sapling or Orchard)
func (addr Address) IsShieldedZcashAddress() bool {
	// Check mainnet
	if valid, err := zec.ValidateShieldedSource(addr.String(), zec.NetworkMain); err == nil && valid {
		return true
	}
	// Check regtest
	if valid, err := zec.ValidateShieldedSource(addr.String(), zec.NetworkRegtest); err == nil && valid {
		return true
	}
	return false
}

// IsShieldedZcashAddressWithVersion is IsShieldedZcashAddress under the
// address rules of the given network version (Revision 2 unified addresses
// count from 1.136.0).
func (addr Address) IsShieldedZcashAddressWithVersion(version semver.Version) bool {
	return zec.IsShieldedSource(addr.String(), zec.NetworkMain, version) ||
		zec.IsShieldedSource(addr.String(), zec.NetworkRegtest, version)
}

func (addr Address) IsShieldedSourceMarkerAddress() bool {
	var shieldedSourceMarkerAddress string
	switch CurrentChainNetwork {
	case MockNet, TestNet:
		shieldedSourceMarkerAddress = zec.RegtestNetParams.ShieldedSourceMarkerAddress
	default: // common.MainNet, common.StageNet
		shieldedSourceMarkerAddress = zec.MainNetParams.ShieldedSourceMarkerAddress
	}
	return addr.String() == shieldedSourceMarkerAddress
}

// NormalizeZcashAddressForOutbound mirrors the Rust builder's receiver selection so
// address comparisons during outbound matching use the same canonical form that the
// transaction builder will actually emit on-chain.
//
// Selection logic is consensus-relevant and therefore gated on the active
// network version (all validators must compute the same normalized form for
// the same block, including mid-rolling-upgrade with mixed binaries):
//   - TEX -> convert to transparent
//   - Transparent -> keep transparent
//   - Unified below 1.131.0 -> prefer Orchard, then Sapling, then Transparent
//     (the historical v127 order every pre-upgrade binary computes)
//   - Unified from 1.131.0 -> prefer Sapling, then Transparent, then Orchard as
//     a last resort (ZIP 2006 makes Orchard outputs invalid from NU6.3;
//     orchard-only UAs are rejected by address validation from v1.131.0)
//   - Sapling/Orchard -> keep as-is
//
// If no component can be derived (invalid/unknown), returns the original address.
func (addr Address) NormalizeZcashAddressForOutbound(version semver.Version) Address {
	s := addr.String()
	if s == "" {
		return addr
	}

	// Prefer the Rust FFI (exact parity with builder); will require UniFFI regen.
	if normalized, err := zec.NormalizeAddressForOutbound(s, zcashNetwork(), version); err == nil && normalized != "" {
		return Address(normalized)
	}
	return addr
}

// IsShieldedZcashOutboundWithVersion reports whether an outbound to addr is
// paid on a shielded receiver: the receiver NormalizeZcashAddressForOutbound
// selects under the given network version is a shielded address. A unified
// address with Orchard + transparent and no Sapling receiver is paid on its
// transparent receiver, so it does not count. An address that cannot be
// normalized does not count either.
func (addr Address) IsShieldedZcashOutboundWithVersion(version semver.Version) bool {
	receiver, err := zec.NormalizeAddressForOutbound(addr.String(), zcashNetwork(), version)
	if err != nil || receiver == "" {
		return false
	}
	return Address(receiver).IsShieldedZcashAddressWithVersion(version)
}

// zcashNetwork is the ZEC library network for CurrentChainNetwork.
func zcashNetwork() zec.Network {
	switch CurrentChainNetwork {
	case MockNet:
		return zec.NetworkRegtest
	case TestNet:
		return zec.NetworkTest
	default:
		return zec.NetworkMain
	}
}
