package common

import (
	"errors"
	"strings"

	"github.com/blang/semver"
	"github.com/btcsuite/btcd/chaincfg"
	"github.com/cosmos/cosmos-sdk/types"
	"github.com/hashicorp/go-multierror"
	dashchaincfg "gitlab.com/mayachain/dashd-go/chaincfg"
	btypes "gitlab.com/thorchain/binance-sdk/common/types"

	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

var (
	EmptyChain = Chain("")
	BNBChain   = Chain("BNB")
	ETHChain   = Chain("ETH")
	BTCChain   = Chain("BTC")
	DASHChain  = Chain("DASH")
	BASEChain  = Chain("MAYA")
	AZTECChain = Chain("AZTEC")
	THORChain  = Chain("THOR")
	AVAXChain  = Chain("AVAX")
	KUJIChain  = Chain("KUJI")
	ARBChain   = Chain("ARB")
	XRDChain   = Chain("XRD")
	ZECChain   = Chain("ZEC")
	ADAChain   = Chain("ADA")
	// BSCChain is BNB Smart Chain. Not to be confused with BNBChain, the legacy
	// Binance Beacon Chain. Activated at network version 1.136.0 (chain_activation.go).
	BSCChain = Chain("BSC")
	// BCHChain is Bitcoin Cash. Activated at network version 1.136.0 (chain_activation.go).
	BCHChain = Chain("BCH")
	// TRONChain is TRON (gas asset TRX, 6 decimals). Activated at network
	// version 1.136.0 (chain_activation.go).
	TRONChain = Chain("TRON")
	// SOLChain is Solana. Activated at network version 1.136.0 (chain_activation.go).
	SOLChain = Chain("SOL")
	// DCRChain is Decred. Activated at network version 1.137.0 (chain_activation.go).
	DCRChain = Chain("DCR")

	SigningAlgoSecp256k1 = SigningAlgo("secp256k1")
	SigningAlgoEd25519   = SigningAlgo("ed25519")
)

var AllChains = Chains{
	ETHChain,
	BTCChain,
	DASHChain,
	BASEChain,
	THORChain,
	KUJIChain,
	ARBChain,
	XRDChain,
	ZECChain,
	ADAChain,
	BSCChain,
	BCHChain,
	TRONChain,
	SOLChain,
	DCRChain,
}

type SigningAlgo string

type Chain string

// Chains represent a slice of Chain
type Chains []Chain

// Validate validates chain format, should consist only of uppercase letters
func (c Chain) Validate() error {
	if len(c) < 3 {
		return errors.New("chain id len is less than 3")
	}
	if len(c) > 10 {
		return errors.New("chain id len is more than 10")
	}
	for _, ch := range string(c) {
		if ch < 'A' || ch > 'Z' {
			return errors.New("chain id can consist only of uppercase letters")
		}
	}
	return nil
}

// Valid validates chain format, should consist only of uppercase letters
func (c Chain) Valid() error {
	if len(c) < 3 {
		return errors.New("chain id len is less than 3")
	}
	if len(c) > 10 {
		return errors.New("chain id len is more than 10")
	}
	for _, ch := range string(c) {
		if ch < 'A' || ch > 'Z' {
			return errors.New("chain id can consist only of uppercase letters")
		}
	}
	return nil
}

// NewChain create a new Chain and default the siging_algo to Secp256k1
func NewChain(chainID string) (Chain, error) {
	chain := Chain(strings.ToUpper(chainID))
	if err := chain.Validate(); err != nil {
		return chain, err
	}
	return chain, nil
}

// Equals compare two chain to see whether they represent the same chain
func (c Chain) Equals(c2 Chain) bool {
	return strings.EqualFold(c.String(), c2.String())
}

func (c Chain) IsBASEChain() bool {
	return c.Equals(BASEChain)
}

// GetEVMChains returns all "EVM" chains connected to THORChain
// "EVM" is defined, in thornode's context, as a chain that:
// - uses 0x as an address prefix
// - has a "Router" Smart Contract
//
// Chains not yet activated at the network version (see Chain.IsActivated) are
// left out, so every IsEVM caller treats them as an unknown chain until then.
func GetEVMChains() []Chain {
	if BSCChain.IsActivated() {
		return []Chain{ETHChain, AVAXChain, ARBChain, BSCChain}
	}
	return []Chain{ETHChain, AVAXChain, ARBChain}
}

// GetUTXOChains returns all "UTXO" chains connected to THORChain.
// Chains not yet activated at the network version (see Chain.IsActivated) are
// left out.
func GetUTXOChains() []Chain {
	chains := []Chain{BTCChain, DASHChain, ZECChain, ADAChain}
	if BCHChain.IsActivated() {
		chains = append(chains, BCHChain)
	}
	if DCRChain.IsActivated() {
		chains = append(chains, DCRChain)
	}
	return chains
}

// IsEVM returns true if given chain is an EVM chain.
// See working definition of an "EVM" chain in the
// `GetEVMChains` function description
func (c Chain) IsEVM() bool {
	evmChains := GetEVMChains()
	for _, evm := range evmChains {
		if c.Equals(evm) {
			return true
		}
	}
	return false
}

// IsBSC determinate whether it is BSCChain (BNB Smart Chain, not the legacy BNBChain)
func (c Chain) IsBSC() bool {
	return c.Equals(BSCChain)
}

// IsARB determinate whether it is ARBChain
func (c Chain) IsARB() bool {
	return c.Equals(ARBChain)
}

// IsUTXO returns true if given chain is a UTXO chain.
func (c Chain) IsUTXO() bool {
	utxoChains := GetUTXOChains()
	for _, utxo := range utxoChains {
		if c.Equals(utxo) {
			return true
		}
	}
	return false
}

// IsEmpty is to determinate whether the chain is empty
func (c Chain) IsEmpty() bool {
	return strings.TrimSpace(c.String()) == ""
}

// String implement fmt.Stringer
func (c Chain) String() string {
	// convert it to upper case again just in case someone created a ticker via Chain("rune")
	return strings.ToUpper(string(c))
}

// IsBNB determinate whether it is BNBChain
func (c Chain) IsBNB() bool {
	return c.Equals(BNBChain)
}

// GetSigningAlgo get the signing algorithm for the given chain
func (c Chain) GetSigningAlgo() SigningAlgo {
	switch c {
	case ADAChain:
		return SigningAlgoEd25519
	case SOLChain:
		if c.IsActivated() {
			return SigningAlgoEd25519
		}
		return SigningAlgoSecp256k1
	default:
		return SigningAlgoSecp256k1
	}
}

// GetGasAsset chain's base asset
func (c Chain) GetGasAsset() Asset {
	switch c {
	case AZTECChain:
		return BaseNative
	case BASEChain:
		return BaseNative
	case BNBChain:
		return BNBAsset
	case BTCChain:
		return BTCAsset
	case DASHChain:
		return DASHAsset
	case ETHChain:
		return ETHAsset
	case THORChain:
		return RUNEAsset
	case AVAXChain:
		return AVAXAsset
	case KUJIChain:
		return KUJIAsset
	case ARBChain:
		return AETHAsset
	case XRDChain:
		return XRDAsset
	case ZECChain:
		return ZECAsset
	case ADAChain:
		return ADAAsset
	case BSCChain:
		if c.IsActivated() {
			return BNBBEP20Asset
		}
		return EmptyAsset
	case BCHChain:
		if c.IsActivated() {
			return BCHAsset
		}
		return EmptyAsset
	case TRONChain:
		if c.IsActivated() {
			return TRXAsset
		}
		return EmptyAsset
	case SOLChain:
		if c.IsActivated() {
			return SOLAsset
		}
		return EmptyAsset
	case DCRChain:
		if c.IsActivated() {
			return DCRAsset
		}
		return EmptyAsset
	default:
		return EmptyAsset
	}
}

// GetGasUnits returns name of the gas unit for each chain and the conversion factor
func (c Chain) GetGasUnits() (gasRateUnits string, gasRateUnitsPerOne cosmos.Uint) {
	switch c {
	case AVAXChain:
		return "nAVAX", cosmos.NewUint(1e9)
	case BNBChain:
		return "ubnb", cosmos.NewUint(1e8)
	case BTCChain, DASHChain, ZECChain:
		return "satsperbyte", cosmos.NewUint(1e8)
	case ETHChain:
		return "gwei", cosmos.NewUint(1e9)
	case ARBChain:
		return "centigwei", cosmos.NewUint(1e11) // centigwei = 1e7 wei, so 1e18/1e7
	case KUJIChain:
		return "ukuji", cosmos.NewUint(1e6)
	case THORChain:
		return "rune", cosmos.NewUint(1e8)
	case XRDChain:
		return "attoxrdpercostunit", cosmos.NewUint(1e18)
	case BASEChain:
		return "cacao", cosmos.NewUint(CacaoOne) // 1e10 - CACAO uses 10 decimals
	case ADAChain:
		return "lovelace", cosmos.NewUint(1e6) // ADA uses 6 decimals
	case BSCChain:
		if c.IsActivated() {
			return "centigwei", cosmos.NewUint(1e11) // centigwei = 1e7 wei, so 1e18/1e7
		}
		return "", cosmos.OneUint()
	case BCHChain:
		if c.IsActivated() {
			return "satsperbyte", cosmos.NewUint(1e8)
		}
		return "", cosmos.OneUint()
	case TRONChain:
		if c.IsActivated() {
			return "sun", cosmos.NewUint(1e6) // 1 TRX = 1e6 sun
		}
		return "", cosmos.OneUint()
	case SOLChain:
		if c.IsActivated() {
			return "lamport", cosmos.NewUint(1e9) // SOL uses 9 decimals
		}
		return "", cosmos.OneUint()
	case DCRChain:
		if c.IsActivated() {
			return "satsperbyte", cosmos.NewUint(1e8)
		}
		return "", cosmos.OneUint()
	default:
		return "", cosmos.OneUint() // Avoid any divide-by-zero.
	}
}

// NativeGasToMayachain converts native gas units to MAYAChain units (1e8).
func (c Chain) NativeGasToMayachain(native cosmos.Uint) cosmos.Uint {
	_, gasRateUnitsPerOne := c.GetGasUnits()
	return native.MulUint64(One).Quo(gasRateUnitsPerOne)
}

// MayachainToNativeGas converts MAYAChain units (1e8) to native gas units.
func (c Chain) MayachainToNativeGas(mayachain cosmos.Uint) cosmos.Uint {
	_, gasRateUnitsPerOne := c.GetGasUnits()
	return mayachain.Mul(gasRateUnitsPerOne).QuoUint64(One)
}

// GetGasAssetDecimal for the gas asset of given chain , what kind of precision it is using
// BASEChain is using 1E10, if an external chain's gas asset is larger than 1E8, just return cosmos.DefaultCoinDecimals
func (c Chain) GetGasAssetDecimal() int64 {
	switch c {
	case BASEChain:
		return 10
	case THORChain:
		return 8
	case KUJIChain, ADAChain:
		return 6
	case TRONChain:
		if c.IsActivated() {
			return 6
		}
		return cosmos.DefaultCoinDecimals
	default:
		return cosmos.DefaultCoinDecimals
	}
}

// IsValidAddress make sure the address is correct for the chain
// And this also make sure testnet doesn't use mainnet address vice versa
func (c Chain) IsValidAddress(addr Address) bool {
	if c.Equals(DCRChain) && c.IsActivated() {
		_, params, ok := decodeDCRAddressV137(addr.String())
		return ok && params.Net == dcrNetworkParamsV137().Net
	}
	network := CurrentChainNetwork
	prefix := c.AddressPrefix(network)
	return strings.HasPrefix(addr.String(), prefix)
}

// AddressPrefix return the address prefix used by the given network (testnet/mainnet)
func (c Chain) AddressPrefix(cn ChainNetwork) string {
	if c.IsEVM() {
		return "0x"
	}
	// TRON uses the same base58check version byte (0x41, "T...") on every network.
	if c.Equals(TRONChain) && c.IsActivated() {
		return "T"
	}
	switch cn {
	case MockNet:
		switch c {
		case AZTECChain:
			return "taztec"
		case BNBChain:
			return btypes.TestNetwork.Bech32Prefixes()
		case THORChain:
			return "tthor"
		case KUJIChain:
			return "kujira"
		case ETHChain:
			return "0x"
		case BASEChain:
			// TODO update this to use testnet address prefix
			return types.GetConfig().GetBech32AccountAddrPrefix()
		case BTCChain:
			return chaincfg.RegressionNetParams.Bech32HRPSegwit
		case DASHChain:
			return dashchaincfg.RegressionNetParams.Bech32HRPSegwit
		case XRDChain:
			return "account_loc"
		case ZECChain:
			return "tm"
		case ADAChain:
			return "addr_test1"
		case DCRChain:
			if c.IsActivated() {
				return "Rs"
			}
		}
	case TestNet:
		switch c {
		case AZTECChain:
			return "taztec"
		case BNBChain:
			return btypes.TestNetwork.Bech32Prefixes()
		case THORChain:
			return "tthor"
		case KUJIChain:
			return "kujira"
		case ETHChain:
			return "0x"
		case BASEChain:
			// TODO update this to use testnet address prefix
			return types.GetConfig().GetBech32AccountAddrPrefix()
		case BTCChain:
			return chaincfg.TestNet3Params.Bech32HRPSegwit
		case DASHChain:
			return dashchaincfg.TestNet3Params.Bech32HRPSegwit
		case XRDChain:
			return "account_tdx_22_"
		case ZECChain:
			return "tm"
		case ADAChain:
			return "addr_test1"
		case DCRChain:
			if c.IsActivated() {
				return "Ts"
			}
		}
	case StageNet:
		switch c {
		case AZTECChain:
			return "saztec"
		case BNBChain:
			return btypes.ProdNetwork.Bech32Prefixes()
		case THORChain:
			return "thor"
		case KUJIChain:
			return "kujira"
		case ETHChain:
			return "0x"
		case BASEChain:
			return types.GetConfig().GetBech32AccountAddrPrefix()
		case BTCChain:
			return chaincfg.MainNetParams.Bech32HRPSegwit
		case DASHChain:
			return dashchaincfg.MainNetParams.Bech32HRPSegwit
		case XRDChain:
			return "account_rdx"
		case ZECChain:
			return "t"
		case ADAChain:
			return "addr1"
		case DCRChain:
			if c.IsActivated() {
				return "Ds"
			}
		}
	case MainNet:
		switch c {
		case AZTECChain:
			return "aztec"
		case BNBChain:
			return btypes.ProdNetwork.Bech32Prefixes()
		case THORChain:
			return "thor"
		case KUJIChain:
			return "kujira"
		case ETHChain:
			return "0x"
		case BASEChain:
			return types.GetConfig().GetBech32AccountAddrPrefix()
		case BTCChain:
			return chaincfg.MainNetParams.Bech32HRPSegwit
		case DASHChain:
			return dashchaincfg.MainNetParams.Bech32HRPSegwit
		case XRDChain:
			return "account_rdx"
		case ZECChain:
			return "t"
		case ADAChain:
			return "addr1"
		case DCRChain:
			if c.IsActivated() {
				return "Ds"
			}
		}
	}
	return ""
}

// DustThreshold returns the min dust threshold for each chain
// The min dust threshold defines the lower end of the withdraw range of memoless savers txs
// The native coin value provided in a memoless tx defines a basis points amount of Withdraw or Add to a savers position as follows:
// Withdraw range: (dust_threshold + 1) -> (dust_threshold + 10_000)
// Add range: dust_threshold -> Inf
// NOTE: these should all be in 8 decimal places
func (c Chain) DustThreshold() cosmos.Uint {
	switch c {
	case BTCChain, DASHChain, ZECChain:
		return cosmos.NewUint(10_000)
	case ETHChain, BNBChain, BASEChain, THORChain, AZTECChain, KUJIChain, ARBChain, XRDChain:
		return cosmos.NewUint(0)
	case ADAChain:
		// Cardano requires every UTxO output to be above minUtxoThreshold.
		// The value has historically been 1 ADA (1,000,000 lovelace) and is
		// currently ~0.849 ADA after the Babbage/Vasil hard fork. Using 1 ADA
		// (100,000,000 protocol units) as a safe conservative floor that also
		// covers outputs with datum/script hashes which have higher minimums.
		return cosmos.NewUint(100_000_000)
	case BSCChain:
		// 0.0001 BNB: inbound spam is very cheap on BSC
		if c.IsActivated() {
			return cosmos.NewUint(10_000)
		}
		return cosmos.NewUint(0)
	case BCHChain:
		if c.IsActivated() {
			return cosmos.NewUint(10_000)
		}
		return cosmos.NewUint(0)
	case TRONChain:
		// 0.1 TRX: TRX inbounds below it are ignored by bifrost.
		if c.IsActivated() {
			return cosmos.NewUint(10_000_000)
		}
		return cosmos.NewUint(0)
	case SOLChain:
		// 0.001 SOL (1,000,000 lamports). A Solana account must keep at least
		// the rent-exempt minimum (890,880 lamports for a 0-byte account), so
		// a smaller transfer to a new account fails. The same amount is kept
		// in each vault as its rent reserve.
		if c.IsActivated() {
			return cosmos.NewUint(100_000)
		}
		return cosmos.NewUint(0)
	case DCRChain:
		// 0.0001 DCR (10,000 atoms), safely above dcrd's 6,030-atom P2PKH dust rule.
		if c.IsActivated() {
			return cosmos.NewUint(10_000)
		}
		return cosmos.NewUint(0)
	default:
		return cosmos.NewUint(0)
	}
}

// MaxMemoLength returns the max memo length for each chain. Returns 0 if no max is configured.
func (c Chain) MaxMemoLength(dest Address) int {
	switch c {
	case BTCChain, DASHChain:
		return 80
	case ZECChain:
		if !dest.IsEmpty() && dest.IsShieldedZcashAddress() {
			return 512
		} else {
			return 80
		}
	case BCHChain:
		// BCH relays one OP_RETURN of up to 223 script bytes: 220 data bytes
		// behind OP_RETURN OP_PUSHDATA1 <len>. Long enough for an OUT: memo
		// with any supported txid.
		if c.IsActivated() {
			return 220
		}
		return constants.MaxMayaMemoSize
	case DCRChain:
		// Decred relays version-0 OP_RETURN up to 256 bytes (MaxDataCarrierSizeV0);
		// cap at 255 bytes so every memo fits a canonical 1-byte OP_PUSHDATA1 push.
		if c.IsActivated() {
			return 255
		}
		return constants.MaxMayaMemoSize
	default:
		// Default to the max memo size that we will process, regardless
		// of any higher memo size capable on other chains.
		return constants.MaxMayaMemoSize
	}
}

// MaxOutboundMemoLength is the memo limit for an outbound paid to dest under
// the rules of the given network version. From 1.136.0 a ZEC destination gets
// the 512-byte shielded memo only when Bifrost pays it on a shielded receiver,
// the one NormalizeZcashAddressForOutbound selects (Sapling first, then
// transparent). A unified address with Orchard + transparent and no Sapling
// receiver is paid on its transparent receiver, where the memo is an 80-byte
// OP_RETURN.
func (c Chain) MaxOutboundMemoLength(dest Address, version semver.Version) int {
	if c == ZECChain && version.GTE(semver.MustParse("1.136.0")) {
		if !dest.IsEmpty() && dest.IsShieldedZcashOutboundWithVersion(version) {
			return 512
		}
		return 80
	}
	return c.MaxMemoLength(dest)
}

// MaxInboundMemoLength is the memo limit for an inbound sent from source under
// the rules of the given network version. From 1.136.0 a ZEC shielded sender
// (Sapling, or a Revision 0 or 2 unified address with a shielded receiver) gets
// the 512-byte shielded memo only when shieldedMemoReadable is set, that is
// when Bifrost reads shielded memos (ZECShieldedMemoEnabled and
// ZECShieldedMemoTrialDecryption). Otherwise the memo must fit an 80-byte
// OP_RETURN.
func (c Chain) MaxInboundMemoLength(source Address, version semver.Version, shieldedMemoReadable bool) int {
	if c == ZECChain && version.GTE(semver.MustParse("1.136.0")) {
		if shieldedMemoReadable && !source.IsEmpty() && source.IsShieldedZcashAddressWithVersion(version) {
			return 512
		}
		return 80
	}
	return c.MaxMemoLength(source)
}

// DefaultCoinbase returns the default coinbase address for each chain, returns 0 if no
// coinbase emission is used. This is used used at the time of writing as a fallback
// value in Bifrost, and for inbound confirmation count estimates in the quote APIs.
func (c Chain) DefaultCoinbase() float64 {
	switch c {
	case BTCChain:
		return 3.125 // halving every 210,000 blocks
	case DASHChain:
		return 1.902 // nSubsidy/14 every 210,240 blocks (https://github.com/dashpay/dash/blob/develop/src/validation.cpp#L1071)
	case ZECChain:
		return 1.5625 // halving every 840,000 blocks
	case BCHChain:
		if c.IsActivated() {
			return 3.125 // halving every 210,000 blocks
		}
		return 0
	case DCRChain:
		if c.IsActivated() {
			return 5.0 // total block subsidy across PoW + PoS + Treasury (~4.95 DCR)
		}
		return 0
	default:
		return 0
	}
}

func (c Chain) ApproximateBlockMilliseconds() int64 {
	switch c {
	case BTCChain:
		return 600_000
	case DASHChain:
		return 150_000
	case ETHChain:
		return 12_000
	case AVAXChain:
		return 3_000
	case BNBChain:
		return 500
	case KUJIChain:
		return 3_500
	case THORChain:
		return 6_000
	case BASEChain:
		return 6_000
	case ARBChain:
		return 260
	case XRDChain:
		return 500
	case ZECChain:
		return 75_000
	case ADAChain:
		return 20_000 // Cardano block time is ~20 seconds
	case BSCChain:
		if c.IsActivated() {
			return 450
		}
		return 0
	case BCHChain:
		if c.IsActivated() {
			return 600_000
		}
		return 0
	case TRONChain:
		if c.IsActivated() {
			return 3_000
		}
		return 0
	case SOLChain:
		if c.IsActivated() {
			return 300 // ~265-300ms measured since SIMD-0525 (THORNode; was 400)
		}
		return 0
	case DCRChain:
		if c.IsActivated() {
			return 300_000 // 5 minutes
		}
		return 0
	default:
		return 0
	}
}

const (
	evmInboundNotes       = "Base Asset: Send the inbound_address the asset with the memo encoded in hex in the data field. Tokens: First approve router to spend tokens from user: asset.approve(router, amount). Then call router.depositWithExpiry(inbound_address, asset, amount, memo, expiry). Asset is the token contract address. Amount should be in native asset decimals (eg 1e18 for most tokens). Do not send to or from contract addresses."
	bscInboundNotesSuffix = " Smart-contract wallets and relayed (account abstraction or EIP-7702) senders must put a refund address in the memo, otherwise refunds go to the transaction signer. Outbounds of BNB to a contract that cannot receive it with 2300 gas are returned to the vault and not retried. Inbounds below 0.0001 BNB are ignored."
)

const tronInboundNotes = "TRX: send TRX to the inbound_address with a TransferContract and the memo in the transaction data (raw_data.data). TRC20 (whitelisted tokens only): call transfer(inbound_address, amount) on the token contract with the memo in the transaction data. Only a direct transaction signed by the sender is credited: transferFrom, contract-internal transfers, TRC10 tokens and multi-contract transactions are not credited and are lost. Do not send from contracts or multi-signature accounts. TRX inbounds below 0.1 TRX are ignored. Outbounds to contract accounts may fail."

func (c Chain) InboundNotes() string {
	switch c {
	case ADAChain:
		return "Send ADA to the inbound_address with the memo in auxiliary data (CBOR tag 259). Structure: {259: {0: {0: {6676: {\"memo\": [\"segment1\", \"segment2\", ...]}}}}}. Long memos must be split into 64-byte segments. Do not send below 1 ADA minimum."
	case BTCChain, DASHChain:
		return "First output should be to inbound_address, second output should be change back to self, third output should be OP_RETURN, limited to 80 bytes. Do not send below the dust threshold. Do not use exotic spend scripts, locks or address formats (P2WSH with Bech32 address format preferred)."
	case BCHChain:
		if c.IsActivated() {
			return "First output should be to inbound_address, second output should be change back to self, third output should be OP_RETURN, limited to 220 bytes. Addresses are CashAddr without the bitcoincash: prefix; legacy (1... or 3...) addresses are not accepted as destinations or refund addresses. The first input must spend a single-key P2PKH or P2SH output, otherwise the deposit is not observed and is not refunded. Never send CashTokens: outputs carrying tokens are not observed and are lost. Do not send below the dust threshold."
		}
		return ""
	case ZECChain:
		return "First output should be to the address field of inbound_address endpoint (transparent address), second output should be change back to self (shielded or transparent), third output should be either OP_RETURN (transparent output with 80 byte limit) or shielded note (orchard/sapling with 512 byte limit) with 0 value and memo to process. Do not send below the dust threshold. Do not send value to shielded note/memo (funds will be lost), use exotic spend scripts, locks or address formats (P2WSH with Bech32 address format preferred)."
	case BSCChain:
		if c.IsActivated() {
			return evmInboundNotes + bscInboundNotesSuffix
		}
		return ""
	case ETHChain, AVAXChain, ARBChain:
		return evmInboundNotes
	case BNBChain, THORChain, KUJIChain:
		return "Transfer the inbound_address the asset with the memo. Do not use multi-in, multi-out transactions."
	case BASEChain:
		return "Broadcast a MsgDeposit to the MAYAChain network with the appropriate memo. Do not use multi-in, multi-out transactions."
	case TRONChain:
		if c.IsActivated() {
			return tronInboundNotes
		}
		return ""
	case SOLChain:
		if c.IsActivated() {
			return "Send SOL to the inbound_address with a System Program transfer and exactly one Memo Program instruction holding the memo. Only one System transfer to the inbound_address per transaction is credited. SPL tokens, transfers made by other programs (CPI) and TransferWithSeed are not credited and are lost. Do not send below 0.001 SOL."
		}
		return ""
	case DCRChain:
		if c.IsActivated() {
			return "Send DCR to the inbound_address (Ds...) with the ASCII memo in one or more version-0 0-atom OP_RETURN outputs (up to 255 bytes per output; multiple outputs are concatenated up to 512 bytes for inbounds, while outbounds are capped at 255 bytes). Only canonical P2PKH (Ds...) and P2SH (Dc...) addresses are accepted as destinations or refund addresses; bare P2PK (Dk...), Ed25519 (De...), and Schnorr (DS...) addresses are rejected. The first input must spend a single-key version-0 P2PKH or P2SH output. Do not use stake, treasury, or non-zero script-version outputs. Do not send below the dust threshold (0.0001 DCR). Deposits require PoS stakeholder vote approval."
		}
		return ""
	case XRDChain:
		return "Transfer a bucket of resources to the router component (component_rdx1...) using the `user_deposit` method call. Router address doesn't usually change (although it can be upgraded in the future), a single router instance handles all inbound addresses. The `sender` parameter is user's Radix address, which must be one of the signers of the transaction. `vault_address` parameter is the Asgard vault address (AKA inbound_address). Do not send the funds directly to the vault address, always use a router! Do not send less than 1 XRD."
	default:
		return ""
	}
}

func NewChains(raw []string) (Chains, error) {
	var returnErr error
	var chains Chains
	for _, c := range raw {
		chain, err := NewChain(c)
		if err == nil {
			chains = append(chains, chain)
		} else {
			returnErr = multierror.Append(returnErr, err)
		}
	}
	return chains, returnErr
}

// Has check whether chain c is in the list
func (chains Chains) Has(c Chain) bool {
	for _, ch := range chains {
		if ch.Equals(c) {
			return true
		}
	}
	return false
}

// Distinct return a distinct set of chains, no duplicates
func (chains Chains) Distinct() Chains {
	var newChains Chains
	for _, chain := range chains {
		if !newChains.Has(chain) {
			newChains = append(newChains, chain)
		}
	}
	return newChains
}

func (chains Chains) Strings() []string {
	strings := make([]string, len(chains))
	for i, c := range chains {
		strings[i] = c.String()
	}
	return strings
}

// ChainsThatCanBundleMultipleBlocks
// Returns a list of chains for which bifrost observer is allowed to bundle
// transactions from multiple blocks in a single TxIn.
// These are the chains with a very short block time (e.g. shorter than `MayachainBlockTime`).
func ChainsThatCanBundleMultipleBlocks() []Chain {
	chains := []Chain{ARBChain, BNBChain, KUJIChain, XRDChain}
	for _, chain := range []Chain{BSCChain, TRONChain, SOLChain} {
		if chain.IsActivated() {
			chains = append(chains, chain)
		}
	}
	return chains
}
