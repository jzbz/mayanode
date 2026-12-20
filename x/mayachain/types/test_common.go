// Please put all the test related function to here
package types

import (
	"math/rand"
	"os"
	"path"
	"runtime"
	"strings"
	"time"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/types"
	simtypes "github.com/cosmos/cosmos-sdk/types/simulation"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/mr-tron/base58"
	"github.com/tendermint/tendermint/crypto"

	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

// GetRandomValidatorNode creates a random validator node account, used for testing
func GetRandomValidatorNode(status NodeStatus) NodeAccount {
	s := rand.NewSource(time.Now().UnixNano())
	r := rand.New(s) // #nosec G404 this is a method only used for test purpose
	accts := simtypes.RandomAccounts(r, 1)

	k, _ := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeConsPub, accts[0].ConsKey.PubKey())
	pubKeys := common.PubKeySet{
		Secp256k1: GetRandomPubKey(),
		Ed25519:   GetRandomPubKey(),
	}
	addr, _ := pubKeys.Secp256k1.GetMayaAddress()
	bondAddr := common.Address(addr.String())
	na := NewNodeAccount(addr, status, pubKeys, k, "", cosmos.NewUint(100*common.One), bondAddr, 1)
	na.Version = constants.SWVersion.String()
	if na.Status == NodeStatus_Active {
		na.ActiveBlockHeight = 10
		na.Reward = cosmos.ZeroUint()
	}
	na.IPAddress = "192.168.0.1"
	na.Type = NodeType_TypeValidator

	return na
}

// GetRandomVaultNode creates a random vault node account, used for testing
func GetRandomVaultNode(status NodeStatus) NodeAccount {
	s := rand.NewSource(time.Now().UnixNano())
	r := rand.New(s) // #nosec G404 this is a method only used for test purpose
	accts := simtypes.RandomAccounts(r, 1)

	k, _ := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeConsPub, accts[0].ConsKey.PubKey())
	pubKeys := common.PubKeySet{
		Secp256k1: GetRandomPubKey(),
		Ed25519:   GetRandomPubKey(),
	}
	addr, _ := pubKeys.Secp256k1.GetMayaAddress()
	bondAddr := common.Address(addr.String())
	na := NewNodeAccount(addr, status, pubKeys, k, "", cosmos.NewUint(100*common.One), bondAddr, 1)
	na.Version = constants.SWVersion.String()
	if na.Status == NodeStatus_Active {
		na.ActiveBlockHeight = 10
		na.Reward = cosmos.ZeroUint()
	}
	na.IPAddress = "192.168.0.1"
	na.Type = NodeType_TypeVault

	return na
}

func GetRandomObservedTx() ObservedTx {
	return NewObservedTx(GetRandomTx(), 33, GetRandomPubKey(), 33)
}

func GetRandomTxOutItem() TxOutItem {
	return TxOutItem{
		Chain:       common.BNBChain,
		ToAddress:   GetRandomBNBAddress(),
		VaultPubKey: GetRandomPubKey(),
		Coin:        common.NewCoin(common.BNBAsset, cosmos.NewUint(100000)),
		Memo:        "OUT:xyz",
		MaxGas:      common.Gas{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))},
		InHash:      GetRandomTxHash(),
	}
}

func GetRandomObservedTxVoter() ObservedTxVoter {
	observedTx := GetRandomObservedTx()
	return ObservedTxVoter{
		TxID:    GetRandomTxHash(),
		Tx:      observedTx,
		Height:  10,
		Txs:     ObservedTxs{observedTx},
		Actions: []TxOutItem{GetRandomTxOutItem()},
	}
}

// GetRandomTx
func GetRandomTx() common.Tx {
	return common.NewTx(
		GetRandomTxHash(),
		GetRandomBNBAddress(),
		GetRandomBNBAddress(),
		common.Coins{common.NewCoin(common.BNBAsset, cosmos.OneUint())},
		common.Gas{
			{Asset: common.BNBAsset, Amount: cosmos.NewUint(37500)},
		},
		"",
	)
}

// GetRandomBech32Addr is an account address used for test
func GetRandomBech32Addr() cosmos.AccAddress {
	name := common.RandHexString(10)
	return cosmos.AccAddress(crypto.AddressHash([]byte(name)))
}

func GetRandomBech32ConsensusPubKey() string {
	r := rand.New(rand.NewSource(time.Now().UnixNano())) // #nosec G404 this is a method only used for test purpose
	accts := simtypes.RandomAccounts(r, 1)
	result, err := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeConsPub, accts[0].ConsKey.PubKey())
	if err != nil {
		panic(err)
	}
	return result
}

// GetRandomBaseAddress will just create a random base address used for test purpose
func GetRandomBaseAddress() common.Address {
	name := common.RandHexString(10)
	str, _ := common.ConvertAndEncode(cmd.Bech32PrefixAccAddr, crypto.AddressHash([]byte(name)))
	base, _ := common.NewAddress(str, GetCurrentVersion())
	return base
}

// GetRandomTHORAddress will just create a random thorchain address used for test purpose
func GetRandomTHORAddress() common.Address {
	name := common.RandHexString(10)
	str, _ := common.ConvertAndEncode("thor", crypto.AddressHash([]byte(name)))
	base, _ := common.NewAddress(str, GetCurrentVersion())
	return base
}

// GetRandomAZTECAddress will just create a random aztec address used for test purpose
func GetRandomAZTECAddress() common.Address {
	name := common.RandHexString(10)
	str, _ := common.ConvertAndEncode("aztec", crypto.AddressHash([]byte(name)))
	aztec, _ := common.NewAddress(str, GetCurrentVersion())
	return aztec
}

// GetRandomBNBAddress will just create a random bnb address used for test purpose
func GetRandomBNBAddress() common.Address {
	name := common.RandHexString(10)
	str, _ := common.ConvertAndEncode("tbnb", crypto.AddressHash([]byte(name)))
	bnb, _ := common.NewAddress(str, GetCurrentVersion())
	return bnb
}

// GetRandomETHAddress get a random ETH address for test purpose
func GetRandomETHAddress() common.Address {
	pKey := GetRandomPubKey()
	addr, _ := pKey.GetAddress(common.ETHChain)
	return addr
}

// GetRandomKUJIAddress will just create a random terra address used for test purpose
func GetRandomKUJIAddress() common.Address {
	name := common.RandHexString(10)
	str, _ := common.ConvertAndEncode("kujira", crypto.AddressHash([]byte(name)))
	kuji, _ := common.NewAddress(str, GetCurrentVersion())
	return kuji
}

func GetRandomBTCAddress() common.Address {
	pubKey := GetRandomPubKey()
	addr, _ := pubKey.GetAddress(common.BTCChain)
	return addr
}

func GetRandomDASHAddress() common.Address {
	pubKey := GetRandomPubKey()
	addr, _ := pubKey.GetAddress(common.DASHChain)
	return addr
}

func GetRandomBCHAddress() common.Address {
	pubKey := GetRandomPubKey()
	addr, _ := pubKey.GetAddress(common.BCHChain)
	return addr
}

func GetRandomXRDAddress() common.Address {
	pubKey := GetRandomPubKey()
	addr, _ := pubKey.GetAddress(common.XRDChain)
	return addr
}

func GetRandomZECAddress() common.Address {
	pubKey := GetRandomPubKey()
	addr, _ := pubKey.GetAddress(common.ZECChain)
	return addr
}

// GetRandomTRONAddress returns the TRON address of a random secp256k1 key.
func GetRandomTRONAddress() common.Address {
	pubKey := GetRandomPubKey()
	addr, _ := pubKey.GetAddress(common.TRONChain)
	return addr
}

// GetRandomSOLAddress returns a random Solana address, the base58 of a random
// ed25519 public key.
func GetRandomSOLAddress() common.Address {
	addr, _ := GetRandomEd25519PubKey().GetAddress(common.SOLChain)
	return addr
}

// GetRandomSOLTxHash returns a random Solana transaction signature: the base58
// of 64 random bytes, case preserved.
func GetRandomSOLTxHash() common.TxID {
	r := rand.New(rand.NewSource(time.Now().UnixNano())) // #nosec G404
	b := make([]byte, 64)
	_, _ = r.Read(b)
	b[0] |= 0x80 // never a leading zero byte, so always 87 or 88 characters
	txHash, _ := common.NewTxIDV136(base58.Encode(b))
	return txHash
}

// GetRandomTxHash create a random txHash used for test purpose
func GetRandomTxHash() common.TxID {
	txHash, _ := common.NewTxID(common.RandHexString(64))
	return txHash
}

// GetRandomPubKeySet return a random common.PubKeySet for test purpose
func GetRandomPubKeySet() common.PubKeySet {
	return common.NewPubKeySet(GetRandomPubKey(), GetRandomPubKey())
}

func GetRandomVault() Vault {
	//	return NewVault(32, VaultStatus_ActiveVault, VaultType_AsgardVault, GetRandomPubKey(), common.Chains{common.BNBChain, common.ETHChain, common.BTCChain}.Strings(), []ChainContract{})
	return NewVault(32, VaultStatus_ActiveVault, VaultType_AsgardVault, GetRandomPubKey(), common.Chains{common.BNBChain}.Strings(), []ChainContract{})
}

func GetRandomYggVault() Vault {
	return NewVault(32, VaultStatus_ActiveVault, VaultType_YggdrasilVault, GetRandomPubKey(), common.Chains{common.BNBChain}.Strings(), []ChainContract{})
}

func GetRandomPubKey() common.PubKey {
	r := rand.New(rand.NewSource(time.Now().UnixNano())) // #nosec G404
	accts := simtypes.RandomAccounts(r, 1)
	bech32PubKey, _ := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeAccPub, accts[0].PubKey)
	pk, _ := common.NewPubKey(bech32PubKey)
	return pk
}

func GetRandomEd25519PubKey() common.PubKey {
	privKey := ed25519.GenPrivKey()
	bech32PubKey, _ := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeAccPub, privKey.PubKey())
	pk, _ := common.NewPubKey(bech32PubKey)
	return pk
}

func GetRandomPubkeyForChain(chain common.Chain) common.PubKey {
	if chain.GetSigningAlgo() == common.SigningAlgoEd25519 {
		return GetRandomEd25519PubKey()
	}

	return GetRandomPubKey()
}

// SetupConfigForTest used for test purpose
func SetupConfigForTest() {
	config := cosmos.GetConfig()
	config.SetBech32PrefixForAccount(cmd.Bech32PrefixAccAddr, cmd.Bech32PrefixAccPub)
	config.SetBech32PrefixForValidator(cmd.Bech32PrefixValAddr, cmd.Bech32PrefixValPub)
	config.SetBech32PrefixForConsensusNode(cmd.Bech32PrefixConsAddr, cmd.Bech32PrefixConsPub)
	config.SetCoinType(cmd.BASEChainCoinType)
	config.SetPurpose(cmd.BASEChainCoinPurpose)
	types.SetCoinDenomRegex(func() string {
		return cmd.DenomRegex
	})
}

// nolint: deadcode unused
// create a codec used only for testing
func MakeTestCodec() *codec.LegacyAmino {
	cdc := codec.NewLegacyAmino()
	banktypes.RegisterLegacyAminoCodec(cdc)
	authtypes.RegisterLegacyAminoCodec(cdc)
	RegisterCodec(cdc)
	cosmos.RegisterCodec(cdc)
	// codec.RegisterCrypto(cdc)
	return cdc
}

// GetCurrentVersion - intended for unit tests, fetches the current version of
// THORNode via `version` file
// #nosec G304 this is a method only used for test purpose
func GetCurrentVersion() semver.Version {
	_, filename, _, _ := runtime.Caller(0)
	dir := path.Join(path.Dir(filename), "../../..")
	dat, err := os.ReadFile(path.Join(dir, "version"))
	if err != nil {
		panic(err)
	}
	v, err := semver.Make(strings.TrimSpace(string(dat)))
	if err != nil {
		panic(err)
	}
	return v
}
