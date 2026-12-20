package bitcoincash

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"

	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/gcash/bchd/bchec"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// TssSignable is a bchd-txscript Signable backed by TSS. It is written by hand
// (THORNode's template only logs a failed verification): a signature that does
// not verify against the message and the vault key is an error.
type TssSignable struct {
	poolPubKey    common.PubKey
	tssKeyManager tss.ThorchainKeyManager
	signingIntent tss.SigningIntent
	logger        zerolog.Logger
}

// NewTssSignable create a new instance of TssSignable. The signing intent names
// the MAYAChain action every input signature of this transaction belongs to.
func NewTssSignable(pubKey common.PubKey, manager tss.ThorchainKeyManager, signingIntent tss.SigningIntent) (*TssSignable, error) {
	return &TssSignable{
		poolPubKey:    pubKey,
		tssKeyManager: manager,
		signingIntent: signingIntent,
		logger:        log.Logger.With().Str("module", "tss_signable").Str("chain", "BCH").Logger(),
	}, nil
}

// SignECDSA signs the given sighash with the vault key and verifies the result.
func (ts *TssSignable) SignECDSA(payload []byte) (*bchec.Signature, error) {
	ts.logger.Info().Msgf("msg to sign: %s", base64.StdEncoding.EncodeToString(payload))
	result, _, err := ts.tssKeyManager.RemoteSign(payload, common.SigningAlgoSecp256k1, ts.poolPubKey.String(), ts.signingIntent)
	if err != nil {
		return nil, err
	}
	if len(result) != 64 {
		return nil, fmt.Errorf("unexpected TSS signature length %d", len(result))
	}
	pubKey := ts.GetPubKey()
	if pubKey == nil {
		return nil, fmt.Errorf("fail to get the vault public key %s", ts.poolPubKey)
	}
	sig := &bchec.Signature{
		R: new(big.Int).SetBytes(result[:32]),
		S: new(big.Int).SetBytes(result[32:]),
	}
	if !sig.Verify(payload, pubKey) {
		ts.logger.Error().Msg("TSS signature verification failed - signature does not match message")
		return nil, errors.New("signature verification failed: TSS produced invalid signature for message")
	}
	return sig, nil
}

// SignSchnorr is not supported by TSS; the client signs ECDSA only.
func (ts *TssSignable) SignSchnorr(_ []byte) (*bchec.Signature, error) {
	return nil, errors.New("schnorr signatures are not supported by TSS")
}

// GetPubKey returns the vault public key, or nil if it cannot be parsed.
func (ts *TssSignable) GetPubKey() *bchec.PublicKey {
	cpk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, ts.poolPubKey.String())
	if err != nil {
		ts.logger.Err(err).Str("pubkey", ts.poolPubKey.String()).Msg("fail to get pubic key from the bech32 pool public key string")
		return nil
	}
	secpPubKey, err := codec.ToTmPubKeyInterface(cpk)
	if err != nil {
		ts.logger.Err(err).Msgf("%s is not a secp256 k1 public key", ts.poolPubKey)
		return nil
	}
	newPubkey, err := bchec.ParsePubKey(secpPubKey.Bytes(), bchec.S256())
	if err != nil {
		ts.logger.Err(err).Msg("fail to parse public key")
		return nil
	}
	return newPubkey
}
