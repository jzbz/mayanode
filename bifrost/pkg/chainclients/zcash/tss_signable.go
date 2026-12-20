package zcash

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"

	"github.com/btcsuite/btcd/btcec"
	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// TssSignable is a signable implementation backed by tss
type TssSignable struct {
	mayachainHeight int64
	poolPubKey      common.PubKey
	tssKeyManager   tss.ThorchainKeyManager
	signingIntent   tss.SigningIntent
	logger          zerolog.Logger
}

// NewTssSignable create a new instance of TssSignable. The signing intent names
// the MAYAChain action every input signature of this transaction belongs to.
func NewTssSignable(pubKey common.PubKey, manager tss.ThorchainKeyManager, signingIntent tss.SigningIntent) (*TssSignable, error) {
	return &TssSignable{
		poolPubKey:    pubKey,
		tssKeyManager: manager,
		signingIntent: signingIntent,
		logger:        log.Logger.With().Str("module", "tss_signable").Logger(),
	}, nil
}

// Sign the given payload
func (ts *TssSignable) Sign(payload []byte) (*btcec.Signature, error) {
	ts.logger.Info().Msgf("msg to sign: %s", base64.StdEncoding.EncodeToString(payload))
	var result []byte
	var err error
	if ts.mayachainHeight > 0 {
		manager, ok := ts.tssKeyManager.(interface {
			RemoteSignAtHeight([]byte, common.SigningAlgo, string, int64, tss.SigningIntent) ([]byte, []byte, error)
		})
		if !ok {
			return nil, errors.New("TSS manager does not support a pinned MAYA height")
		}
		result, _, err = manager.RemoteSignAtHeight(payload, common.SigningAlgoSecp256k1, ts.poolPubKey.String(), ts.mayachainHeight, ts.signingIntent)
	} else {
		result, _, err = ts.tssKeyManager.RemoteSign(payload, common.SigningAlgoSecp256k1, ts.poolPubKey.String(), ts.signingIntent)
	}
	if err != nil {
		return nil, err
	}
	if result == nil || len(result) != 64 {
		return nil, errors.New("invalid tss remote sign result")
	}
	var sig btcec.Signature
	sig.R = new(big.Int).SetBytes(result[:32])
	sig.S = new(big.Int).SetBytes(result[32:])
	// Verify the signature before returning
	if sig.Verify(payload, ts.GetPubKey()) {
		ts.logger.Info().Msg("signature verified successfully")
	} else {
		ts.logger.Error().Msg("TSS signature verification failed - signature does not match message")
		return nil, fmt.Errorf("signature verification failed: TSS produced invalid signature for message")
	}
	return &sig, nil
}

func (ts *TssSignable) GetPubKey() *btcec.PublicKey {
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
	newPubkey, err := btcec.ParsePubKey(secpPubKey.Bytes(), btcec.S256())
	if err != nil {
		ts.logger.Err(err).Msg("fail to parse public key")
		return nil
	}
	return newPubkey
}
