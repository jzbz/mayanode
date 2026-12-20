package common

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	ret "github.com/radixdlt/radix-engine-toolkit-go/v2/radix_engine_toolkit_uniffi"
	//nolint:staticcheck

	tmed25519 "github.com/tendermint/tendermint/crypto/ed25519"
	tmsecp256k1 "github.com/tendermint/tendermint/crypto/secp256k1"

	"gitlab.com/mayachain/cardano-go"
	dashutil "gitlab.com/mayachain/dashd-go/btcutil"
	dashchaincfg "gitlab.com/mayachain/dashd-go/chaincfg"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"

	"github.com/btcsuite/btcd/btcec/v2"
	"github.com/btcsuite/btcd/chaincfg"
	"github.com/btcsuite/btcutil"
	"github.com/btcsuite/btcutil/bech32"
	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/decred/dcrd/txscript/v4/stdaddr"
	bchchaincfg "github.com/gcash/bchd/chaincfg"
	"github.com/gcash/bchutil"
	"github.com/mr-tron/base58"

	eth "github.com/ethereum/go-ethereum/crypto"
	"github.com/tendermint/tendermint/crypto"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// PubKey used in thorchain, it should be bech32 encoded string
// thus it will be something like
// tmayapub1addwnpepqt7qug8vk9r3saw8n4r803ydj2g3dqwx0mvq5akhnze86fc536xcy7cau6l
// tmayapub1addwnpepqdqvd4r84lq9m54m5kk9sf4k6kdgavvch723pcgadulxd6ey9u70kujkcf2
type (
	PubKey  string
	PubKeys []PubKey
)

var (
	EmptyPubKey            PubKey
	EmptyPubKeySet         PubKeySet
	pubkeyToAddressCache   = make(map[string]Address)
	pubkeyToAddressCacheMu = &sync.Mutex{}
)

// NewPubKey create a new instance of PubKey
// key is bech32 encoded string
func NewPubKey(key string) (PubKey, error) {
	if len(key) == 0 {
		return EmptyPubKey, nil
	}
	_, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, key)
	if err != nil {
		return EmptyPubKey, fmt.Errorf("%s is not bech32 encoded pub key,err : %w", key, err)
	}
	return PubKey(key), nil
}

// NewPubKeyFromCrypto
func NewPubKeyFromCrypto(pk crypto.PubKey) (PubKey, error) {
	tmp, err := codec.FromTmPubKeyInterface(pk)
	if err != nil {
		return EmptyPubKey, fmt.Errorf("fail to create PubKey from crypto.PubKey,err:%w", err)
	}
	s, err := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeAccPub, tmp)
	if err != nil {
		return EmptyPubKey, fmt.Errorf("fail to create PubKey from crypto.PubKey,err:%w", err)
	}
	return PubKey(s), nil
}

// Equals check whether two are the same
func (pubKey PubKey) Equals(pubKey1 PubKey) bool {
	return pubKey == pubKey1
}

// IsEmpty to check whether it is empty
func (pubKey PubKey) IsEmpty() bool {
	return len(pubKey) == 0
}

// String stringer implementation
func (pubKey PubKey) String() string {
	return string(pubKey)
}

// String stringer implementation
func (pubKey PubKey) Bytes() ([]byte, error) {
	pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, string(pubKey))
	if err != nil {
		return []byte{}, err
	}
	return pk.Bytes(), nil
}

// EVMPubkeyToAddress converts a pubkey of an EVM chain to the corresponding address
func (pubKey PubKey) EVMPubkeyToAddress() (Address, error) {
	// retrieve compressed pubkey bytes from bechh32 encoded str
	pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, string(pubKey))
	if err != nil {
		return NoAddress, err
	}
	// parse compressed bytes removing 5 first bytes (amino encoding) to get uncompressed
	pub, err := btcec.ParsePubKey(pk.Bytes())
	if err != nil {
		return NoAddress, err
	}
	str := strings.ToLower(eth.PubkeyToAddress(*pub.ToECDSA()).String())
	return NewAddress(str, LatestVersion)
}

// GetAddress will return an address for the given chain
func (pubKey PubKey) GetAddress(chain Chain) (Address, error) {
	if pubKey.IsEmpty() {
		return NoAddress, nil
	}
	// A chain that is not activated at the network version has no address, as on a
	// binary that does not know it. Checked before the cache so a cached entry can
	// never answer for an inactive chain.
	if !chain.IsActivated() {
		return NoAddress, nil
	}

	// cache pubkey to address, since this is expensive with many vaults in pubkey manager
	key := fmt.Sprintf("%s-%s", chain.String(), pubKey.String())
	pubkeyToAddressCacheMu.Lock()
	defer pubkeyToAddressCacheMu.Unlock()
	if v, ok := pubkeyToAddressCache[key]; ok {
		return v, nil
	}

	chainNetwork := CurrentChainNetwork
	var addressString string

	switch chain {
	case BNBChain, BASEChain, THORChain, KUJIChain:
		pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, string(pubKey))
		if err != nil {
			return NoAddress, err
		}
		str, err := ConvertAndEncode(chain.AddressPrefix(chainNetwork), pk.Address().Bytes())
		if err != nil {
			return NoAddress, fmt.Errorf("fail to bech32 encode the address, err: %w", err)
		}
		addressString = str
	case BTCChain:
		pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, string(pubKey))
		if err != nil {
			return NoAddress, err
		}
		var net *chaincfg.Params
		switch chainNetwork {
		case MockNet:
			net = &chaincfg.RegressionNetParams
		case MainNet, StageNet:
			net = &chaincfg.MainNetParams
		}
		addr, err := btcutil.NewAddressWitnessPubKeyHash(pk.Address().Bytes(), net)
		if err != nil {
			return NoAddress, fmt.Errorf("fail to bech32 encode the address, err: %w", err)
		}
		addressString = addr.String()
	case ZECChain:
		var net *zec.NetworkParams
		switch chainNetwork {
		case MockNet, TestNet:
			net = &zec.RegtestNetParams
		case MainNet, StageNet:
			net = &zec.MainNetParams
		}
		addr, err := zec.NewAddressWitnessPubKeyHash(pubKey.String(), net)
		if err != nil {
			return NoAddress, fmt.Errorf("fail to get zec address from public key: %w", err)
		}
		addressString = addr
	case DASHChain:
		pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, string(pubKey))
		if err != nil {
			return NoAddress, err
		}
		var net *dashchaincfg.Params
		switch chainNetwork {
		case MockNet:
			net = &dashchaincfg.RegressionNetParams
		case TestNet:
			net = &dashchaincfg.TestNet3Params
		case MainNet, StageNet:
			net = &dashchaincfg.MainNetParams
		}
		addr, err := dashutil.NewAddressPubKeyHash(pk.Address().Bytes(), net)
		if err != nil {
			return NoAddress, fmt.Errorf("fail to encode the address, err: %w", err)
		}
		addressString = addr.String()
	case BCHChain:
		pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, string(pubKey))
		if err != nil {
			return NoAddress, err
		}
		var net *bchchaincfg.Params
		switch chainNetwork {
		case MockNet:
			net = &bchchaincfg.RegressionNetParams
		case TestNet:
			net = &bchchaincfg.TestNet3Params
		case MainNet, StageNet:
			net = &bchchaincfg.MainNetParams
		default:
			return NoAddress, fmt.Errorf("no BCH network for chain network %d", chainNetwork)
		}
		// P2PKH CashAddr, without the network prefix, lower-case
		addr, err := bchutil.NewAddressPubKeyHash(pk.Address().Bytes(), net)
		if err != nil {
			return NoAddress, fmt.Errorf("fail to encode the address, err: %w", err)
		}
		addressString = addr.String()
	case DCRChain:
		pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, string(pubKey))
		if err != nil {
			return NoAddress, err
		}
		if SigningAlgo(pk.Type()) != SigningAlgoSecp256k1 {
			return NoAddress, fmt.Errorf("DCR address derivation requires secp256k1 pubkey")
		}
		params := dcrChainParamsForNetwork(chainNetwork)
		if params == nil {
			return NoAddress, fmt.Errorf("no DCR network for chain network %d", chainNetwork)
		}
		// Derive from raw compressed pubkey bytes so stdaddr hashes with
		// RIPEMD160(BLAKE256(pk)) rather than pk.Address().Bytes() (SHA-256).
		pubAddr, err := stdaddr.NewAddressPubKeyEcdsaSecp256k1V0Raw(pk.Bytes(), params)
		if err != nil {
			return NoAddress, fmt.Errorf("fail to derive DCR pubkey address: %w", err)
		}
		addressString = pubAddr.AddressPubKeyHash().String()
	case ADAChain:
		pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, string(pubKey))
		if err != nil {
			return NoAddress, err
		}
		var network cardano.Network
		switch chainNetwork {
		case MockNet:
			network = cardano.NetworkPrivateNet
		case TestNet:
			network = cardano.NetworkPreProd
		case MainNet, StageNet:
			network = cardano.NetworkMainNet
		}
		// Cardano uses ed25519 keys. Require ed25519 pubkeys for address derivation.
		if SigningAlgo(pk.Type()) != SigningAlgoEd25519 {
			return NoAddress, fmt.Errorf("ADA address derivation requires ed25519 pubkey")
		}
		adaPubKey := pk.Bytes()
		addr, err := cardano.EncodeAddress(adaPubKey, network, cardano.AddressTypePayment)
		if err != nil {
			return NoAddress, fmt.Errorf("fail to encode the address, err: %w", err)
		}
		addressString, err = addr.Bech32String(network)
		if err != nil {
			return NoAddress, fmt.Errorf("fail to encode cardano address to bech32, err: %w", err)
		}
	case SOLChain:
		pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, string(pubKey))
		if err != nil {
			return NoAddress, err
		}
		// A Solana address is the base58 of the 32-byte ed25519 public key. A
		// secp256k1 key (e.g. a Yggdrasil vault, which has no EdDSA key) must
		// never derive a SOL address.
		if SigningAlgo(pk.Type()) != SigningAlgoEd25519 {
			return NoAddress, fmt.Errorf("SOL address derivation requires ed25519 pubkey")
		}
		pubBz := pk.Bytes()
		if len(pubBz) != solAddressBytes {
			return NoAddress, fmt.Errorf("invalid ed25519 pubkey length %d", len(pubBz))
		}
		addressString = base58.Encode(pubBz)
	case XRDChain:
		pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, string(pubKey))
		if err != nil {
			return NoAddress, err
		}
		var networkId uint8
		switch chainNetwork {
		case MainNet, StageNet:
			networkId = 1
		case TestNet:
			networkId = 34
		case MockNet:
			networkId = 240
		}
		var radixPk ret.PublicKey
		switch SigningAlgo(pk.Type()) {
		case SigningAlgoSecp256k1:
			radixPk = ret.PublicKeySecp256k1{
				Value: pk.Bytes(),
			}
		case SigningAlgoEd25519:
			radixPk = ret.PublicKeyEd25519{
				Value: pk.Bytes(),
			}
		default:
			// See chain.GetSigningAlgo
			return NoAddress, fmt.Errorf("%v key type not supported, only secp256k1 and ed25519 are supported for now", pk.Type())
		}

		addr, err := ret.DerivePreallocatedAccountAddressFromPublicKey(radixPk, networkId)
		if err != nil {
			return NoAddress, fmt.Errorf("fail to encode the address, err: %w", err)
		}
		addressString = addr.AsStr()
	case TRONChain:
		// TRON: the EVM account id of the secp256k1 key, as a base58check address
		// with the 0x41 version byte.
		pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, string(pubKey))
		if err != nil {
			return NoAddress, err
		}
		pub, err := btcec.ParsePubKey(pk.Bytes())
		if err != nil {
			return NoAddress, fmt.Errorf("fail to parse TRON secp256k1 pubkey: %w", err)
		}
		addressString, err = EncodeTRONAddress(append([]byte{tronAddressVersion}, eth.PubkeyToAddress(*pub.ToECDSA()).Bytes()...))
		if err != nil {
			return NoAddress, err
		}
	default:
		// Only EVM chains remain.
		if !chain.IsEVM() {
			return NoAddress, nil
		}
		addr, err := pubKey.EVMPubkeyToAddress()
		if err != nil {
			return addr, err
		}
		addressString = addr.String()
	}

	address, err := NewAddress(addressString, LatestVersion)
	if err != nil {
		return address, err
	}
	pubkeyToAddressCache[key] = address
	return address, nil
}

func (pubKey PubKey) GetMayaAddress() (cosmos.AccAddress, error) {
	addr, err := pubKey.GetAddress(BASEChain)
	if err != nil {
		return nil, err
	}
	return cosmos.AccAddressFromBech32(addr.String())
}

// MarshalJSON to Marshals to JSON using Bech32
func (pubKey PubKey) MarshalJSON() ([]byte, error) {
	return json.Marshal(pubKey.String())
}

// UnmarshalJSON to Unmarshal from JSON assuming Bech32 encoding
func (pubKey *PubKey) UnmarshalJSON(data []byte) error {
	var s string
	err := json.Unmarshal(data, &s)
	if err != nil {
		return err
	}
	pk, err := NewPubKey(s)
	if err != nil {
		return err
	}
	*pubKey = pk
	return nil
}

func (pks PubKeys) Valid() error {
	for _, pk := range pks {
		if _, err := NewPubKey(pk.String()); err != nil {
			return err
		}
	}
	return nil
}

func (pks PubKeys) Contains(pk PubKey) bool {
	for _, p := range pks {
		if p.Equals(pk) {
			return true
		}
	}
	return false
}

// Equals check whether two pub keys are identical
func (pks PubKeys) Equals(newPks PubKeys) bool {
	if len(pks) != len(newPks) {
		return false
	}

	source := make(PubKeys, len(pks))
	dest := make(PubKeys, len(newPks))
	copy(source, pks)
	copy(dest, newPks)

	// sort both lists
	sort.Slice(source[:], func(i, j int) bool {
		return source[i].String() < source[j].String()
	})
	sort.Slice(dest[:], func(i, j int) bool {
		return dest[i].String() < dest[j].String()
	})
	for i := range source {
		if !source[i].Equals(dest[i]) {
			return false
		}
	}
	return true
}

// String implement stringer interface
func (pks PubKeys) String() string {
	strs := make([]string, len(pks))
	for i := range pks {
		strs[i] = pks[i].String()
	}
	return strings.Join(strs, ", ")
}

func (pks PubKeys) Strings() []string {
	allStrings := make([]string, len(pks))
	for i, pk := range pks {
		allStrings[i] = pk.String()
	}
	return allStrings
}

func (pks PubKeys) Addresses() ([]cosmos.AccAddress, error) {
	var err error
	addrs := make([]cosmos.AccAddress, len(pks))
	for i, pk := range pks {
		addrs[i], err = pk.GetMayaAddress()
		if err != nil {
			return nil, err
		}
	}
	return addrs, nil
}

// ConvertAndEncode converts from a base64 encoded byte string to hex or base32 encoded byte string and then to bech32
func ConvertAndEncode(hrp string, data []byte) (string, error) {
	converted, err := bech32.ConvertBits(data, 8, 5, true)
	if err != nil {
		return "", fmt.Errorf("encoding bech32 failed,%w", err)
	}
	return bech32.Encode(hrp, converted)
}

// NewPubKeySet create a new instance of PubKeySet , which contains two keys
func NewPubKeySet(secp256k1, ed25519 PubKey) PubKeySet {
	return PubKeySet{
		Secp256k1: secp256k1,
		Ed25519:   ed25519,
	}
}

// IsEmpty will determinate whether PubKeySet is an empty
func (pks PubKeySet) IsEmpty() bool {
	return pks.Secp256k1.IsEmpty() || pks.Ed25519.IsEmpty()
}

// Equals check whether two PubKeySet are the same
func (pks PubKeySet) Equals(pks1 PubKeySet) bool {
	return pks.Ed25519.Equals(pks1.Ed25519) && pks.Secp256k1.Equals(pks1.Secp256k1)
}

func (pks PubKeySet) Contains(pk PubKey) bool {
	return pks.Ed25519.Equals(pk) || pks.Secp256k1.Equals(pk)
}

// String implement fmt.Stringer
func (pks PubKeySet) String() string {
	return fmt.Sprintf(`
	secp256k1: %s
	ed25519: %s
`, pks.Secp256k1.String(), pks.Ed25519.String())
}

// GetAddress
func (pks PubKeySet) GetAddress(chain Chain) (Address, error) {
	switch chain.GetSigningAlgo() {
	case SigningAlgoSecp256k1:
		return pks.Secp256k1.GetAddress(chain)
	case SigningAlgoEd25519:
		return pks.Ed25519.GetAddress(chain)
	}
	return NoAddress, fmt.Errorf("unknown signing algorithm")
}

// NewRandomPubKeyForChain returns a random pubkey compatible with a chain's
// signing algorithm.
func NewRandomPubKeyForChain(chain Chain) (PubKey, error) {
	switch chain.GetSigningAlgo() {
	case SigningAlgoSecp256k1:
		return NewPubKeyFromCrypto(tmsecp256k1.GenPrivKey().PubKey())
	case SigningAlgoEd25519:
		return NewPubKeyFromCrypto(tmed25519.GenPrivKey().PubKey())
	default:
		return EmptyPubKey, fmt.Errorf("unsupported signing algorithm: %s", chain.GetSigningAlgo())
	}
}
