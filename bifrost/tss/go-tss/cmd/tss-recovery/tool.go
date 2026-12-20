package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"

	"github.com/btcsuite/btcd/btcec/v2"
	coskey "github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	bech32 "github.com/cosmos/cosmos-sdk/types/bech32/legacybech32"
)

type (
	KeygenLocalState struct {
		PubKey          string   `json:"pub_key"`
		LocalData       []byte   `json:"local_data"`
		ParticipantKeys []string `json:"participant_keys"` // the participant of last key gen
		LocalPartyKey   string   `json:"local_party_key"`
	}
)

func getTssSecretFile(file string) (KeygenLocalState, error) {
	_, err := os.Stat(file)
	if err != nil {
		return KeygenLocalState{}, err
	}
	buf, err := os.ReadFile(file)
	if err != nil {
		return KeygenLocalState{}, fmt.Errorf("file to read from file(%s): %w", file, err)
	}
	var localState KeygenLocalState
	if err := json.Unmarshal(buf, &localState); nil != err {
		return KeygenLocalState{}, fmt.Errorf("fail to unmarshal KeygenLocalState: %w", err)
	}
	return localState, nil
}

func setupBech32Prefix() {
	config := sdk.GetConfig()
	// mayachain will import go-tss as a library , thus this is not needed, we copy the prefix here to avoid go-tss to import mayachain
	config.SetBech32PrefixForAccount("maya", "mayapub")
	config.SetBech32PrefixForValidator("mayav", "mayavpub")
	config.SetBech32PrefixForConsensusNode("mayac", "mayacpub")
}

func getTssPubKey(x, y *big.Int) (string, sdk.AccAddress, error) {
	if x == nil || y == nil {
		return "", sdk.AccAddress{}, errors.New("invalid points")
	}
	// Guard against oversized coordinates that would panic FillBytes
	if x.BitLen() > 256 || y.BitLen() > 256 {
		return "", sdk.AccAddress{}, errors.New("coordinate exceeds 256 bits")
	}
	// Serialize the point as uncompressed format: 0x04 || X || Y
	pubKeyBytes := make([]byte, 65)
	pubKeyBytes[0] = 0x04
	x.FillBytes(pubKeyBytes[1:33])
	y.FillBytes(pubKeyBytes[33:65])
	tssPubKey, err := btcec.ParsePubKey(pubKeyBytes)
	if err != nil {
		return "", sdk.AccAddress{}, fmt.Errorf("failed to parse public key: %w", err)
	}
	pubKeyCompressed := coskey.PubKey{
		Key: tssPubKey.SerializeCompressed(),
	}

	pubKey, err := bech32.MarshalPubKey(bech32.AccPK, &pubKeyCompressed)
	addr := sdk.AccAddress(pubKeyCompressed.Address().Bytes())
	return pubKey, addr, err
}

func aesCTRXOR(key, inText, iv []byte) ([]byte, error) {
	// AES-128 is selected due to size of encryptKey.
	aesBlock, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	stream := cipher.NewCTR(aesBlock, iv)
	outText := make([]byte, len(inText))
	stream.XORKeyStream(outText, inText)
	return outText, err
}

func generateRandomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := rand.Read(b)
	// Note that err == nil only if we read len(b) bytes.
	if err != nil {
		return nil, err
	}
	return b, nil
}
