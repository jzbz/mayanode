package common

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/blang/semver"
	"github.com/btcsuite/btcd/chaincfg"
	"github.com/btcsuite/btcutil"
	"github.com/btcsuite/btcutil/bech32"
	eth "github.com/ethereum/go-ethereum/common"
	ret "github.com/radixdlt/radix-engine-toolkit-go/v2/radix_engine_toolkit_uniffi"
	"gitlab.com/mayachain/cardano-go"
	dashutil "gitlab.com/mayachain/dashd-go/btcutil"
	dashchaincfg "gitlab.com/mayachain/dashd-go/chaincfg"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
)

var alphaNumRegex = regexp.MustCompile("^[:A-Za-z0-9]*$")

// NewAddressV130 creates an Address with panic-safe Cardano (ADA) address decoding.
func NewAddressV130(address string, version semver.Version) (Address, error) {
	if len(address) == 0 {
		return NoAddress, nil
	}

	if !addressRegexV111.MatchString(address) {
		return NoAddress, fmt.Errorf("address format not supported: %s", address)
	}

	// Reject Sprout addresses permanently as the pool is deprecated and unsupported.
	lowerAddr := strings.ToLower(address)
	if strings.HasPrefix(lowerAddr, zecSproutMainnetPrefix) ||
		strings.HasPrefix(lowerAddr, zecSproutRegtestPrefix) {
		return NoAddress, errors.New("zcash sprout addresses are not supported")
	}

	// Check is eth address
	if eth.IsHexAddress(address) {
		return Address(address), nil
	}

	hrp, _, err := bech32.Decode(address)
	if err == nil {
		isZECUnified := hrp == "u" || hrp == "utest" || hrp == "uregtest"
		if !isZECUnified {
			return Address(address), nil
		}
	}

	_, err = btcutil.DecodeAddress(address, &chaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	_, err = btcutil.DecodeAddress(address, &chaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	_, err = dashutil.DecodeAddress(address, &dashchaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	_, err = dashutil.DecodeAddress(address, &dashchaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	_, err = dashutil.DecodeAddress(address, &dashchaincfg.RegressionNetParams)
	if err == nil {
		return Address(address), nil
	}

	processedAddr := tryUnabbreviateAddress(address, XRDChain)
	_, err = ret.NewAddress(processedAddr)
	if err == nil {
		return Address(processedAddr), nil
	}

	if isValidZcashAddress(address, version) {
		return Address(address), nil
	}

	lowerAddr = strings.ToLower(address)
	if strings.HasPrefix(lowerAddr, "u1") ||
		strings.HasPrefix(lowerAddr, "utest1") ||
		strings.HasPrefix(lowerAddr, "uregtest1") ||
		strings.HasPrefix(lowerAddr, "t1") ||
		strings.HasPrefix(lowerAddr, "t3") ||
		strings.HasPrefix(lowerAddr, "tm") ||
		strings.HasPrefix(lowerAddr, "tn") ||
		strings.HasPrefix(lowerAddr, "tex") {
		var network zec.Network
		switch CurrentChainNetwork {
		case TestNet:
			network = zec.NetworkTest
		case MockNet:
			network = zec.NetworkRegtest
		default:
			network = zec.NetworkMain
		}
		err = zec.ValidateAddress(address, network, version)
		return NoAddress, fmt.Errorf("address format not supported: %s, err: %w", address, err)
	}

	// Check ADA address formats (panic-safe: a malformed bech32 must not crash callers)
	if decodeCardanoAddressSafe(address, cardano.NetworkMainNet) == nil {
		return Address(address), nil
	}

	if decodeCardanoAddressSafe(address, cardano.NetworkPreProd) == nil {
		return Address(address), nil
	}

	if decodeCardanoAddressSafe(address, cardano.NetworkPrivateNet) == nil {
		return Address(address), nil
	}

	return NoAddress, errors.New("address format not supported")
}

// IsChainV130 is IsChainV130 with panic-safe Cardano (ADA) address decoding.
func (addr Address) IsChainV130(chain Chain, version semver.Version) bool {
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
		prefix, _, err := bech32.Decode(addr.String())
		if err == nil && (prefix == "bc" || prefix == "tb") {
			return true
		}
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.MainNetParams)
		if err == nil {
			return true
		}
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		return false
	case DASHChain:
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return true
		}
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.RegressionNetParams)
		if err == nil {
			return true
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

func (addr Address) getChainV129(version semver.Version) Chain {
	for _, chain := range []Chain{ETHChain, BNBChain, BASEChain, BTCChain, DASHChain, THORChain, KUJIChain, AVAXChain, ARBChain, XRDChain, ZECChain, ADAChain} {
		if addr.IsChain(chain, version) {
			return chain
		}
	}
	return EmptyChain
}

// getNetworkV130 is getNetworkV130 with panic-safe Cardano (ADA) address decoding.
func (addr Address) getNetworkV130(chain Chain) ChainNetwork {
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
		prefix, _, _ := bech32.Decode(addr.String())
		switch prefix {
		case "bc":
			return mainNetPredicate()
		case "tb":
			return TestNet
		case "bcrt":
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

func (addr Address) getNetworkV127(chain Chain) ChainNetwork {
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
		prefix, _, _ := bech32.Decode(addr.String())
		switch prefix {
		case "bc":
			return mainNetPredicate()
		case "tb":
			return TestNet
		case "bcrt":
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
		// Check mainnet other formats
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return mainNetPredicate()
		}
		// Check testnet other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return TestNet
		}
		// Check mocknet / regression other formats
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
		if zec.ValidateAddressV127(addr.String(), zec.NetworkMain) == nil { // feat/tex-zec-new
			return mainNetPredicate()
		}
		if zec.ValidateAddressV127(addr.String(), zec.NetworkRegtest) == nil {
			return MockNet
		}
		if zec.ValidateAddressV127(addr.String(), zec.NetworkTest) == nil {
			return TestNet
		}
	}
	return CurrentChainNetwork
}

func (addr Address) getNetworkV129(chain Chain) ChainNetwork {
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
		prefix, _, _ := bech32.Decode(addr.String())
		switch prefix {
		case "bc":
			return mainNetPredicate()
		case "tb":
			return TestNet
		case "bcrt":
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
		_, err := cardano.DecodeAddress(addr.String(), cardano.NetworkMainNet)
		if err == nil {
			return mainNetPredicate()
		}
		_, err = cardano.DecodeAddress(addr.String(), cardano.NetworkPreProd)
		if err == nil {
			return TestNet
		}
		_, err = cardano.DecodeAddress(addr.String(), cardano.NetworkPrivateNet)
		if err == nil {
			return MockNet
		}
	}
	return CurrentChainNetwork
}

func (addr Address) getChainV120(version semver.Version) Chain {
	for _, chain := range []Chain{ETHChain, BNBChain, BASEChain, BTCChain, DASHChain, THORChain, KUJIChain, AVAXChain, ARBChain, XRDChain, ZECChain} {
		if addr.IsChain(chain, version) {
			return chain
		}
	}
	return EmptyChain
}

func (addr Address) IsChainV127(chain Chain, version semver.Version) bool {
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
		prefix, _, err := bech32.Decode(addr.String())
		if err == nil && (prefix == "bc" || prefix == "tb") {
			return true
		}
		// Check mainnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		return false
	case DASHChain:
		// Check mainnet other formats
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		// Check mocknet / regression other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.RegressionNetParams)
		if err == nil {
			return true
		}
		return false
	case XRDChain:
		_, err := ret.NewAddress(addr.String())
		return err == nil
	case ZECChain:
		return addr.isValidZcashAddress(version)
	default:
		return true // if THORNode don't specifically check a chain yet, assume its ok.
	}
}

func (addr Address) IsChainV129(chain Chain, version semver.Version) bool {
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
		prefix, _, err := bech32.Decode(addr.String())
		if err == nil && (prefix == "bc" || prefix == "tb") {
			return true
		}
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.MainNetParams)
		if err == nil {
			return true
		}
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		return false
	case DASHChain:
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return true
		}
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.RegressionNetParams)
		if err == nil {
			return true
		}
		return false
	case XRDChain:
		_, err := ret.NewAddress(addr.String())
		return err == nil
	case ZECChain:
		return addr.isValidZcashAddress(version)
	case ADAChain:
		_, err := cardano.DecodeAddress(addr.String(), cardano.NetworkMainNet)
		if err == nil {
			return true
		}
		_, err = cardano.DecodeAddress(addr.String(), cardano.NetworkPreProd)
		if err == nil {
			return true
		}
		_, err = cardano.DecodeAddress(addr.String(), cardano.NetworkPrivateNet)
		if err == nil {
			return true
		}
		return false
	default:
		return true
	}
}

// NewAddressV129 create a new Address with Cardano address support
func NewAddressV129(address string, version semver.Version) (Address, error) {
	if len(address) == 0 {
		return NoAddress, nil
	}

	if !addressRegexV111.MatchString(address) {
		return NoAddress, fmt.Errorf("address format not supported: %s", address)
	}

	// Reject Sprout addresses permanently as the pool is deprecated and unsupported.
	lowerAddr := strings.ToLower(address)
	if strings.HasPrefix(lowerAddr, zecSproutMainnetPrefix) ||
		strings.HasPrefix(lowerAddr, zecSproutRegtestPrefix) {
		return NoAddress, errors.New("zcash sprout addresses are not supported")
	}

	// Check is eth address
	if eth.IsHexAddress(address) {
		return Address(address), nil
	}

	hrp, _, err := bech32.Decode(address)
	if err == nil {
		isZECUnified := hrp == "u" || hrp == "utest" || hrp == "uregtest"
		if !isZECUnified {
			return Address(address), nil
		}
	}

	_, err = btcutil.DecodeAddress(address, &chaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	_, err = btcutil.DecodeAddress(address, &chaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	_, err = dashutil.DecodeAddress(address, &dashchaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	_, err = dashutil.DecodeAddress(address, &dashchaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	_, err = dashutil.DecodeAddress(address, &dashchaincfg.RegressionNetParams)
	if err == nil {
		return Address(address), nil
	}

	processedAddr := tryUnabbreviateAddress(address, XRDChain)
	_, err = ret.NewAddress(processedAddr)
	if err == nil {
		return Address(processedAddr), nil
	}

	if isValidZcashAddress(address, version) {
		return Address(address), nil
	}

	lowerAddr = strings.ToLower(address)
	if strings.HasPrefix(lowerAddr, "u1") ||
		strings.HasPrefix(lowerAddr, "utest1") ||
		strings.HasPrefix(lowerAddr, "uregtest1") ||
		strings.HasPrefix(lowerAddr, "t1") ||
		strings.HasPrefix(lowerAddr, "t3") ||
		strings.HasPrefix(lowerAddr, "tm") ||
		strings.HasPrefix(lowerAddr, "tn") ||
		strings.HasPrefix(lowerAddr, "tex") {
		var network zec.Network
		switch CurrentChainNetwork {
		case TestNet:
			network = zec.NetworkTest
		case MockNet:
			network = zec.NetworkRegtest
		default:
			network = zec.NetworkMain
		}
		err = zec.ValidateAddress(address, network, version)
		return NoAddress, fmt.Errorf("address format not supported: %s, err: %w", address, err)
	}

	// Check ADA address formats
	_, err = cardano.DecodeAddress(address, cardano.NetworkMainNet)
	if err == nil {
		return Address(address), nil
	}

	_, err = cardano.DecodeAddress(address, cardano.NetworkPreProd)
	if err == nil {
		return Address(address), nil
	}

	_, err = cardano.DecodeAddress(address, cardano.NetworkPrivateNet)
	if err == nil {
		return Address(address), nil
	}

	return NoAddress, errors.New("address format not supported")
}

// NewAddressV127 create a new Address with ZEC TEX address support
func NewAddressV127(address string, version semver.Version) (Address, error) {
	if len(address) == 0 {
		return NoAddress, nil
	}

	if !addressRegexV111.MatchString(address) {
		return NoAddress, fmt.Errorf("address format not supported: %s", address)
	}

	// Reject Sprout addresses permanently as the pool is deprecated and unsupported.
	lowerAddr := strings.ToLower(address)
	if strings.HasPrefix(lowerAddr, zecSproutMainnetPrefix) ||
		strings.HasPrefix(lowerAddr, zecSproutRegtestPrefix) {
		return NoAddress, errors.New("zcash sprout addresses are not supported")
	}

	// Check is eth address
	if eth.IsHexAddress(address) {
		return Address(address), nil
	}

	// Check bech32 addresses for other chains (e.g. MAYA, THOR, BNB, ATOM, BTC segwit)
	//
	// IMPORTANT: Valid ZEC unified addresses NEVER enter this block!
	// They use bech32m encoding, so bech32.Decode always fails on them (checksum mismatch).
	// They skip this entire section and go directly to ZEC Rust validation below.
	//
	// This section only handles:
	// 1. Non-ZEC bech32 addresses (MAYA, THOR, BNB, ATOM, BTC segwit) - accepted
	// 2. Malformed addresses with unified HRPs but wrong encoding - rejected by Rust validation
	hrp, _, err := bech32.Decode(address)
	if err == nil {
		// Successfully decoded as bech32 (not bech32m)
		// Check if it's a malformed address with unified HRP but wrong encoding
		// (HRP is already normalized to lowercase by bech32.Decode per BIP-173)
		isZECUnified := hrp == "u" || hrp == "utest" || hrp == "uregtest"
		if !isZECUnified {
			// Non-ZEC bech32 address (MAYA, THOR, BNB, ATOM, etc.) - accept it
			return Address(address), nil
		}
		// Malformed address: has unified HRP but uses bech32 instead of bech32m
		// Continue to ZEC Rust validation which will reject it
	}

	// Check other BTC address formats with mainnet
	_, err = btcutil.DecodeAddress(address, &chaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check BTC address formats with testnet
	_, err = btcutil.DecodeAddress(address, &chaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with mainnet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with testnet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with mocknet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.RegressionNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check XRD address formats including abbreviated one
	processedAddr := tryUnabbreviateAddress(address, XRDChain)
	_, err = ret.NewAddress(processedAddr)
	if err == nil {
		return Address(processedAddr), nil
	}

	// ZEC address validation using the Rust library (handles bech32m for unified addresses
	// and pure Sapling/Orchard receivers). Any valid ZEC address (transparent, shielded, or TEX)
	// should be accepted here.
	if isValidZcashAddress(address, version) {
		return Address(address), nil
	}

	// If it looks like a ZEC address but is invalid, return the validation error from Rust
	lowerAddr = strings.ToLower(address)
	if strings.HasPrefix(lowerAddr, "u1") ||
		strings.HasPrefix(lowerAddr, "utest1") ||
		strings.HasPrefix(lowerAddr, "uregtest1") ||
		strings.HasPrefix(lowerAddr, "t1") ||
		strings.HasPrefix(lowerAddr, "t3") ||
		strings.HasPrefix(lowerAddr, "tm") ||
		strings.HasPrefix(lowerAddr, "tn") || // testnet/regtest P2SH
		strings.HasPrefix(lowerAddr, "tex") {
		// Return the validation error from Rust
		var network zec.Network
		switch CurrentChainNetwork {
		case TestNet:
			network = zec.NetworkTest
		case MockNet:
			network = zec.NetworkRegtest
		default: // common.MainNet, common.StageNet
			network = zec.NetworkMain
		}
		err = zec.ValidateAddress(address, network, version)
		return NoAddress, fmt.Errorf("address format not supported: %s, err: %w", address, err)
	}

	// Not a valid address for any of the chains
	return NoAddress, errors.New("address format not supported")
}

func (addr Address) IsChainV125(chain Chain, version semver.Version) bool {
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
		prefix, _, err := bech32.Decode(addr.String())
		if err == nil && (prefix == "bc" || prefix == "tb") {
			return true
		}
		// Check mainnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		return false
	case DASHChain:
		// Check mainnet other formats
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		// Check mocknet / regression other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.RegressionNetParams)
		if err == nil {
			return true
		}
		return false
	case XRDChain:
		_, err := ret.NewAddress(addr.String())
		return err == nil
	case ZECChain:
		// Accept transparent addresses and unified addresses with transparent component
		// IsOrHasTransparent returns true for:
		// - Pure transparent addresses (t1, t3, tm)
		// - TEX address - version 126+
		// - Unified addresses that have a transparent receiver
		// It returns false for:
		// - Pure shielded addresses (zs1, zregtestsapling)
		// - Unified addresses without a transparent receiver
		// Try ZEC Mainnet
		if zec.IsOrHasValidTransparentAddress(addr.String(), zec.MainNetParams.Net, version) {
			return true
		}
		// Try ZEC Regtest
		if zec.IsOrHasValidTransparentAddress(addr.String(), zec.RegtestNetParams.Net, version) {
			return true
		}
		return false
	default:
		return true // if THORNode don't specifically check a chain yet, assume its ok.
	}
}

// NewAddressV125 create a new Address with fix for ZEC shielded address validation
func NewAddressV125(address string) (Address, error) {
	if len(address) == 0 {
		return NoAddress, nil
	}

	if !addressRegexV111.MatchString(address) {
		return NoAddress, fmt.Errorf("address format not supported: %s", address)
	}

	// Reject pure shielded ZEC addresses early (v1.125.0+):
	// - Sprout (base58): 'zc' (mainnet), 'zt' (testnet/regtest)
	// - Sapling (bech32): 'zs1' (mainnet), 'ztestsapling1' (testnet), 'zregtestsapling1' (regtest)
	//
	// ZEC Transparent and Unified addresses are NOT rejected here:
	// - Transparent (base58: t1, t3, tm) → skip bech32 section → ZEC Rust validation
	// - Unified (bech32m: u1, utest1, uregtest1) → fail bech32.Decode → skip bech32 section → ZEC Rust validation
	lowerAddr := strings.ToLower(address)
	if strings.HasPrefix(lowerAddr, zecSproutMainnetPrefix) ||
		strings.HasPrefix(lowerAddr, zecSproutRegtestPrefix) ||
		strings.HasPrefix(lowerAddr, zecShieldedMainnetPrefix) ||
		strings.HasPrefix(lowerAddr, zecShieldedTestnetPrefix) ||
		strings.HasPrefix(lowerAddr, zecShieldedRegtestPrefix) {
		return NoAddress, errors.New("only ZEC addresses with transparent component are supported")
	}

	// Check is eth address
	if eth.IsHexAddress(address) {
		return Address(address), nil
	}

	// Check bech32 addresses for other chains (e.g. MAYA, THOR, BNB, ATOM, BTC segwit)
	//
	// IMPORTANT: Valid ZEC unified addresses NEVER enter this block!
	// They use bech32m encoding, so bech32.Decode always fails on them (checksum mismatch).
	// They skip this entire section and go directly to ZEC Rust validation below.
	//
	// This section only handles:
	// 1. Non-ZEC bech32 addresses (MAYA, THOR, BNB, ATOM, BTC segwit) - accepted
	// 2. Malformed addresses with unified HRPs but wrong encoding - rejected by Rust validation
	hrp, _, err := bech32.Decode(address)
	if err == nil {
		// Successfully decoded as bech32 (not bech32m)
		// Check if it's a malformed address with unified HRP but wrong encoding
		// (HRP is already normalized to lowercase by bech32.Decode per BIP-173)
		isZECUnified := hrp == "u" || hrp == "utest" || hrp == "uregtest"
		if !isZECUnified {
			// Non-ZEC bech32 address (MAYA, THOR, BNB, ATOM, etc.) - accept it
			return Address(address), nil
		}
		// Malformed address: has unified HRP but uses bech32 instead of bech32m
		// Continue to ZEC Rust validation which will reject it
	}

	// Check other BTC address formats with mainnet
	_, err = btcutil.DecodeAddress(address, &chaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check BTC address formats with testnet
	_, err = btcutil.DecodeAddress(address, &chaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with mainnet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with testnet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with mocknet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.RegressionNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check XRD address formats including abbreviated one
	processedAddr := tryUnabbreviateAddress(address, XRDChain)
	_, err = ret.NewAddress(processedAddr)
	if err == nil {
		return Address(processedAddr), nil
	}

	// ZEC address validation using Rust library (handles bech32m for unified addresses)
	// This section validates:
	// - Transparent addresses (t1, t3, tm) - base58
	// - Unified addresses (u1, utest1, uregtest1) - bech32m encoding
	// IsOrHasTransparent checks if the address is a transparent address or a unified address
	// with a transparent component.

	// Try ZEC Mainnet - IsOrHasTransparent validates and checks for transparent component
	hasTransparent, err := zec.IsOrHasTransparentV125(address, zec.MainNetParams.Net)
	if err == nil && hasTransparent {
		return Address(address), nil
	} else if err == nil {
		// Valid ZEC address but lacks transparent component
		return NoAddress, errors.New("only ZEC addresses with transparent component are supported")
	}

	// Try ZEC Regtest
	hasTransparent, err = zec.IsOrHasTransparentV125(address, zec.RegtestNetParams.Net)
	if err == nil && hasTransparent {
		return Address(address), nil
	} else if err == nil {
		// Valid ZEC address but lacks transparent component
		return NoAddress, errors.New("only ZEC addresses with transparent component are supported")
	}

	// If it looks like a ZEC address but is invalid, return the validation error from Rust
	lowerAddr = strings.ToLower(address)
	if strings.HasPrefix(lowerAddr, "u1") ||
		strings.HasPrefix(lowerAddr, "utest1") ||
		strings.HasPrefix(lowerAddr, "uregtest1") ||
		strings.HasPrefix(lowerAddr, "t1") ||
		strings.HasPrefix(lowerAddr, "t3") ||
		strings.HasPrefix(lowerAddr, "tm") {
		// Return the validation error from Rust
		return NoAddress, fmt.Errorf("address format not supported: %s, err: %w", address, err)
	}

	// Not a valid address for any of the chains
	return NoAddress, errors.New("address format not supported")
}

// NewAddressV124 create a new Address
func NewAddressV124(address string) (Address, error) {
	if len(address) == 0 {
		return NoAddress, nil
	}

	if !addressRegexV111.MatchString(address) {
		return NoAddress, fmt.Errorf("address format not supported: %s", address)
	}

	// Check is eth address
	if eth.IsHexAddress(address) {
		return Address(address), nil
	}

	// Check bech32 addresses, would succeed any string bech32 encoded (e.g. MAYA, THOR, BNB, ATOM)
	_, _, err := bech32.Decode(address)
	if err == nil {
		return Address(address), nil
	}

	// Check other BTC address formats with mainnet
	_, err = btcutil.DecodeAddress(address, &chaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check BTC address formats with testnet
	_, err = btcutil.DecodeAddress(address, &chaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with mainnet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with testnet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with mocknet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.RegressionNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check XRD address formats including abbreviated one
	processedAddr := tryUnabbreviateAddress(address, XRDChain)
	_, err = ret.NewAddress(processedAddr)
	if err == nil {
		return Address(processedAddr), nil
	}

	err = zec.ValidateAddressV124(address, zec.MainNetParams.Net)
	if err == nil && zec.IsTransparentAddressV124(address, zec.MainNetParams.Net) {
		return Address(address), nil
	}
	err = zec.ValidateAddressV124(address, zec.RegtestNetParams.Net)
	if err == nil && zec.IsTransparentAddressV124(address, zec.RegtestNetParams.Net) {
		return Address(address), nil
	}
	if err == nil {
		err = errors.New("only ZEC addresses with transparent component are supported")
	}
	return NoAddress, fmt.Errorf("address format not supported: %s, err: %w", address, err)
}

// NewAddress create a new Address. Supports Binance, Bitcoin, and Ethereum
func NewAddressV1(address string) (Address, error) {
	if len(address) == 0 {
		return NoAddress, nil
	}

	if !alphaNumRegex.MatchString(address) {
		return NoAddress, fmt.Errorf("address format not supported: %s", address)
	}

	// Check is eth address
	if eth.IsHexAddress(address) {
		return Address(address), nil
	}

	// Check bech32 addresses, would succeed any string bech32 encoded (e.g. MAYA, THOR, BNB, ATOM)
	_, _, err := bech32.Decode(address)
	if err == nil {
		return Address(address), nil
	}

	// Check other BTC address formats with mainnet
	_, err = btcutil.DecodeAddress(address, &chaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check BTC address formats with testnet
	_, err = btcutil.DecodeAddress(address, &chaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with mainnet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with testnet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with mocknet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.RegressionNetParams)
	if err == nil {
		return Address(address), nil
	}

	return NoAddress, fmt.Errorf("address format not supported: %s", address)
}

// NewAddress create a new Address. Supports Binance, Bitcoin, and Ethereum
func NewAddressV111(address string) (Address, error) {
	if len(address) == 0 {
		return NoAddress, nil
	}

	if !addressRegexV111.MatchString(address) {
		return NoAddress, fmt.Errorf("address format not supported: %s", address)
	}

	// Check is eth address
	if eth.IsHexAddress(address) {
		return Address(address), nil
	}

	// Check bech32 addresses, would succeed any string bech32 encoded (e.g. MAYA, THOR, BNB, ATOM)
	_, _, err := bech32.Decode(address)
	if err == nil {
		return Address(address), nil
	}

	// Check other BTC address formats with mainnet
	_, err = btcutil.DecodeAddress(address, &chaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check BTC address formats with testnet
	_, err = btcutil.DecodeAddress(address, &chaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with mainnet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with testnet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with mocknet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.RegressionNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check XRD address formats including abbreviated one
	processedAddr := tryUnabbreviateAddress(address, XRDChain)
	_, err = ret.NewAddress(processedAddr)
	if err == nil {
		return Address(processedAddr), nil
	}

	return NoAddress, fmt.Errorf("address format not supported: %s", address)
}

func NewAddressV120(address string) (Address, error) {
	if len(address) == 0 {
		return NoAddress, nil
	}

	if !addressRegexV111.MatchString(address) {
		return NoAddress, fmt.Errorf("address format not supported: %s", address)
	}

	// Check is eth address
	if eth.IsHexAddress(address) {
		return Address(address), nil
	}

	// Check bech32 addresses, would succeed any string bech32 encoded (e.g. MAYA, THOR, BNB, ATOM)
	_, _, err := bech32.Decode(address)
	if err == nil {
		return Address(address), nil
	}

	// Check other BTC address formats with mainnet
	_, err = btcutil.DecodeAddress(address, &chaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check BTC address formats with testnet
	_, err = btcutil.DecodeAddress(address, &chaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with mainnet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.MainNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with testnet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.TestNet3Params)
	if err == nil {
		return Address(address), nil
	}

	// Check DASH address formats with mocknet
	_, err = dashutil.DecodeAddress(address, &dashchaincfg.RegressionNetParams)
	if err == nil {
		return Address(address), nil
	}

	// Check XRD address formats including abbreviated one
	processedAddr := tryUnabbreviateAddress(address, XRDChain)
	_, err = ret.NewAddress(processedAddr)
	if err == nil {
		return Address(processedAddr), nil
	}

	err = zec.ValidateAddressV1(address, zec.MainNetParams.Net)
	if err == nil {
		return Address(address), nil
	}
	err = zec.ValidateAddressV1(address, zec.RegtestNetParams.Net)
	if err == nil {
		return Address(address), nil
	}
	return NoAddress, fmt.Errorf("address format not supported: %s, err: %w", address, err)
}

func (addr Address) IsChainV120(chain Chain) bool {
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
		prefix, _, err := bech32.Decode(addr.String())
		if err == nil && (prefix == "bc" || prefix == "tb") {
			return true
		}
		// Check mainnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		return false
	case DASHChain:
		// Check mainnet other formats
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		// Check mocknet / regression other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.RegressionNetParams)
		if err == nil {
			return true
		}
		return false
	case XRDChain:
		_, err := ret.NewAddress(addr.String())
		return err == nil
	case ZECChain:
		err := zec.ValidateAddressV1(addr.String(), zec.MainNetParams.Net)
		if err == nil {
			return true
		}
		err = zec.ValidateAddressV1(addr.String(), zec.RegtestNetParams.Net)
		if err == nil {
			return true
		}
		return false
	default:
		return true // if THORNode don't specifically check a chain yet, assume its ok.
	}
}

func (addr Address) getNetworkV120(chain Chain) ChainNetwork {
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
		prefix, _, _ := bech32.Decode(addr.String())
		switch prefix {
		case "bc":
			return mainNetPredicate()
		case "tb":
			return TestNet
		case "bcrt":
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
		// Check mainnet other formats
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return mainNetPredicate()
		}
		// Check testnet other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return TestNet
		}
		// Check mocknet / regression other formats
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
		// Check testnet prefixes
		if strings.HasPrefix(addr.String(), "tm") ||
			strings.HasPrefix(addr.String(), "t2") ||
			strings.HasPrefix(addr.String(), "ztestsapling") ||
			strings.HasPrefix(addr.String(), "uregtest") ||
			strings.HasPrefix(addr.String(), "utest") {
			return TestNet
		}
		// All other valid Zcash addresses are mainnet
		if addr.IsChain(ZECChain, LatestVersion) {
			return mainNetPredicate()
		}
	}
	return CurrentChainNetwork
}

func (addr Address) getNetworkV111(chain Chain) ChainNetwork {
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
		prefix, _, _ := bech32.Decode(addr.String())
		switch prefix {
		case "bc":
			return mainNetPredicate()
		case "tb":
			return TestNet
		case "bcrt":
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
		// Check mainnet other formats
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return mainNetPredicate()
		}
		// Check testnet other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return TestNet
		}
		// Check mocknet / regression other formats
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
	}
	return CurrentChainNetwork
}

func (addr Address) getNetworkV1(ver semver.Version, chain Chain) ChainNetwork {
	mainNetPredicate := func() ChainNetwork {
		if CurrentChainNetwork == StageNet {
			return StageNet
		}
		return MainNet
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
		prefix, _, _ := bech32.Decode(addr.String())
		switch prefix {
		case "bc":
			return mainNetPredicate()
		case "tb":
			return TestNet
		case "bcrt":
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
		// Check mainnet other formats
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return mainNetPredicate()
		}
		// Check testnet other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return TestNet
		}
		// Check mocknet / regression other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.RegressionNetParams)
		if err == nil {
			return MockNet
		}
	}
	switch {
	case ver.GTE(semver.MustParse("1.93.0")):
		return CurrentChainNetwork
	default:
		return MockNet
	}
}

func (addr Address) IsChainV124(chain Chain) bool {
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
		prefix, _, err := bech32.Decode(addr.String())
		if err == nil && (prefix == "bc" || prefix == "tb") {
			return true
		}
		// Check mainnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		return false
	case DASHChain:
		// Check mainnet other formats
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		// Check mocknet / regression other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.RegressionNetParams)
		if err == nil {
			return true
		}
		return false
	case XRDChain:
		_, err := ret.NewAddress(addr.String())
		return err == nil
	case ZECChain:
		err := zec.ValidateAddressV124(addr.String(), zec.MainNetParams.Net)
		if err == nil {
			return true
		}
		err = zec.ValidateAddressV124(addr.String(), zec.RegtestNetParams.Net)
		if err == nil {
			return true
		}
		return false
	default:
		return true // if THORNode don't specifically check a chain yet, assume its ok.
	}
}

func (addr Address) IsChainV112(chain Chain) bool {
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
		prefix, _, err := bech32.Decode(addr.String())
		if err == nil && (prefix == "bc" || prefix == "tb") {
			return true
		}
		// Check mainnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		return false
	case DASHChain:
		// Check mainnet other formats
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		// Check mocknet / regression other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.RegressionNetParams)
		if err == nil {
			return true
		}
		return false
	case XRDChain:
		_, err := ret.NewAddress(addr.String())
		return err == nil
	default:
		return true // if THORNode don't specifically check a chain yet, assume its ok.
	}
}

func (addr Address) IsChainV111(chain Chain) bool {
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
		prefix, _, err := bech32.Decode(addr.String())
		if err == nil && (prefix == "bc" || prefix == "tb") {
			return true
		}
		// Check mainnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		return false
	case DASHChain:
		// Check mainnet other formats
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		// Check mocknet / regression other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.RegressionNetParams)
		if err == nil {
			return true
		}
		return false
	case XRDChain:
		_, err := ret.NewAddress(addr.String())
		return err == nil
	default:
		return true // if THORNode don't specifically check a chain yet, assume its ok.
	}
}

func (addr Address) IsChainV108(chain Chain) bool {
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
		prefix, _, err := bech32.Decode(addr.String())
		if err == nil && (prefix == "bc" || prefix == "tb") {
			return true
		}
		// Check mainnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		return false
	case DASHChain:
		// Check mainnet other formats
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		// Check mocknet / regression other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.RegressionNetParams)
		if err == nil {
			return true
		}
		return false
	default:
		return true // if THORNode don't specifically check a chain yet, assume its ok.
	}
}

func (addr Address) IsChainV107(chain Chain) bool {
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
	case BTCChain:
		prefix, _, err := bech32.Decode(addr.String())
		if err == nil && (prefix == "bc" || prefix == "tb") {
			return true
		}
		// Check mainnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = btcutil.DecodeAddress(addr.String(), &chaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		return false
	case DASHChain:
		// Check mainnet other formats
		_, err := dashutil.DecodeAddress(addr.String(), &dashchaincfg.MainNetParams)
		if err == nil {
			return true
		}
		// Check testnet other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.TestNet3Params)
		if err == nil {
			return true
		}
		// Check mocknet / regression other formats
		_, err = dashutil.DecodeAddress(addr.String(), &dashchaincfg.RegressionNetParams)
		if err == nil {
			return true
		}
		return false
	case XRDChain:
		_, err := ret.NewAddress(addr.String())
		return err == nil
	default:
		return true // if THORNode don't specifically check a chain yet, assume its ok.
	}
}

func (addr Address) getChainV112(version semver.Version) Chain {
	for _, chain := range []Chain{ETHChain, BNBChain, BASEChain, BTCChain, DASHChain, THORChain, KUJIChain, AVAXChain, ARBChain, XRDChain} {
		if addr.IsChain(chain, version) {
			return chain
		}
	}
	return EmptyChain
}

func (addr Address) getChainV109(version semver.Version) Chain {
	for _, chain := range []Chain{ETHChain, BNBChain, BASEChain, BTCChain, DASHChain, THORChain, KUJIChain, AVAXChain, ARBChain} {
		if addr.IsChain(chain, version) {
			return chain
		}
	}
	return EmptyChain
}

func (addr Address) getChainV107(version semver.Version) Chain {
	for _, chain := range []Chain{ETHChain, BNBChain, BASEChain, BTCChain, DASHChain, THORChain, KUJIChain, AVAXChain} {
		if addr.IsChain(chain, version) {
			return chain
		}
	}
	return EmptyChain
}

func (addr Address) getChainV105(version semver.Version) Chain {
	for _, chain := range []Chain{ETHChain, BNBChain, BASEChain, BTCChain, DASHChain, BASEChain, AVAXChain} {
		if addr.IsChain(chain, version) {
			return chain
		}
	}
	return EmptyChain
}
