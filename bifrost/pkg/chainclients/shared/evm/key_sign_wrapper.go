package evm

import (
	"crypto/ecdsa"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/cosmos/cosmos-sdk/crypto/codec"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	etypes "github.com/ethereum/go-ethereum/core/types"
	ecrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

func GetPrivateKey(key cryptotypes.PrivKey) (*ecdsa.PrivateKey, error) {
	return ecrypto.ToECDSA(key.Bytes())
}

// KeySignWrapper is a wrap of private key and also tss instance
type KeySignWrapper struct {
	privKey       *ecdsa.PrivateKey
	pubKey        common.PubKey
	tssKeyManager tss.ThorchainKeyManager
	logger        zerolog.Logger
	signer        etypes.Signer
	chainID       *big.Int
}

// NewKeySignWrapper create a new instance of keysign wrapper. chainID must be the
// pinned chain id (see ResolveChainID); every signature is bound to it.
func NewKeySignWrapper(privateKey *ecdsa.PrivateKey, pubKey common.PubKey, keyManager tss.ThorchainKeyManager, chainID *big.Int, chain string) (*KeySignWrapper, error) {
	if chainID == nil || chainID.Sign() <= 0 {
		return nil, fmt.Errorf("invalid chain id %v", chainID)
	}
	return &KeySignWrapper{
		privKey:       privateKey,
		pubKey:        pubKey,
		tssKeyManager: keyManager,
		signer:        etypes.NewLondonSigner(chainID),
		chainID:       new(big.Int).Set(chainID),
		logger:        log.With().Str("module", "signer").Str("chain", chain).Logger(),
	}, nil
}

// ChainID returns the chain id every signature is bound to.
func (w *KeySignWrapper) ChainID() *big.Int {
	return new(big.Int).Set(w.chainID)
}

// GetPrivKey return the private key
func (w *KeySignWrapper) GetPrivKey() *ecdsa.PrivateKey {
	return w.privKey
}

// GetPubKey return the public key
func (w *KeySignWrapper) GetPubKey() common.PubKey {
	return w.pubKey
}

// Sign signs the given transaction either with the local private key or, for an
// Asgard vault, through TSS with the given signing intent.
func (w *KeySignWrapper) Sign(tx *etypes.Transaction, poolPubKey common.PubKey, intent tss.SigningIntent) ([]byte, error) {
	if tx == nil {
		return nil, errors.New("tx is nil")
	}
	if poolPubKey.IsEmpty() {
		return nil, errors.New("pool public key is empty")
	}
	// typed transactions carry their chain id: refuse one built for another chain
	// before anything is signed (legacy transactions get it from the signer)
	if tx.Type() != etypes.LegacyTxType && (tx.ChainId() == nil || tx.ChainId().Cmp(w.chainID) != 0) {
		return nil, fmt.Errorf("refusing to sign tx for chain id %v, pinned chain id is %s", tx.ChainId(), w.chainID)
	}
	var err error
	var sig []byte
	if w.pubKey.Equals(poolPubKey) {
		sig, err = w.sign(tx)
	} else {
		sig, err = w.signTSS(tx, poolPubKey.String(), intent)
	}
	if err != nil {
		return nil, fmt.Errorf("fail to sign tx: %w", err)
	}
	newTx, err := tx.WithSignature(w.signer, sig)
	if err != nil {
		return nil, fmt.Errorf("fail to apply signature to tx: %w", err)
	}
	// the signed tx must be replay-protected for the pinned chain and recover to the
	// vault that was asked to sign
	if !newTx.Protected() || newTx.ChainId().Cmp(w.chainID) != 0 {
		return nil, fmt.Errorf("signed tx chain id %v does not match pinned chain id %s", newTx.ChainId(), w.chainID)
	}
	if err = w.verifySender(newTx, poolPubKey); err != nil {
		return nil, err
	}
	enc, err := newTx.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("fail to marshal tx to json: %w", err)
	}
	return enc, nil
}

// verifySender checks that signedTx recovers, under the pinned signer, to the EVM
// address of poolPubKey (identical for every EVM chain).
func (w *KeySignWrapper) verifySender(signedTx *etypes.Transaction, poolPubKey common.PubKey) error {
	sender, err := etypes.Sender(w.signer, signedTx)
	if err != nil {
		return fmt.Errorf("fail to recover signer of signed tx: %w", err)
	}
	expected, err := poolPubKey.GetAddress(common.ETHChain)
	if err != nil {
		return fmt.Errorf("fail to get address of %s: %w", poolPubKey, err)
	}
	if !strings.EqualFold(sender.Hex(), expected.String()) {
		return fmt.Errorf("signed tx recovers to %s, expected %s", sender.Hex(), expected)
	}
	return nil
}

func (w *KeySignWrapper) sign(tx *etypes.Transaction) ([]byte, error) {
	hash := w.signer.Hash(tx)
	return ecrypto.Sign(hash[:], w.privKey)
}

// signTSS hands the EVM transaction hash to TSS. RemoteSign checks the intent.
func (w *KeySignWrapper) signTSS(tx *etypes.Transaction, poolPubKey string, intent tss.SigningIntent) ([]byte, error) {
	pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, poolPubKey)
	if err != nil {
		return nil, fmt.Errorf("fail to get pub key: %w", err)
	}

	hash := w.signer.Hash(tx)
	if intent.Type == tss.SigningIntentEVMUnstuck {
		// Unstuck signs a replacement transaction, not the scheduled outbound.
		// Check its shape here, while the full transaction is available, then
		// bind its exact hash into the intent.
		if err = validateEVMUnstuckTx(tx, poolPubKey, intent); err != nil {
			return nil, err
		}
		intent = intent.WithMessageHash(hash[:])
	}
	sig, recovery, err := w.tssKeyManager.RemoteSign(hash[:], common.SigningAlgoSecp256k1, poolPubKey, intent)
	if err != nil || sig == nil {
		return nil, fmt.Errorf("fail to TSS sign: %w", err)
	}
	secpPubKey, err := codec.ToTmPubKeyInterface(pk)
	if err != nil {
		return nil, err
	}
	if ecrypto.VerifySignature(secpPubKey.Bytes(), hash[:], sig) {
		w.logger.Info().Msg("we can successfully verify the bytes")
	} else {
		w.logger.Error().Msg("Oops! we cannot verify the bytes")
	}
	// add the recovery id at the end
	result := make([]byte, 65)
	copy(result, sig)
	result[64] = recovery[0]
	return result, nil
}

// validateEVMUnstuckTx keeps the unstuck exception narrow: only a gas-only
// replacement that sends zero value and no calldata back to the vault address
// can use SigningIntentEVMUnstuck.
func validateEVMUnstuckTx(tx *etypes.Transaction, poolPubKey string, intent tss.SigningIntent) error {
	if !intent.TxOut.Chain.IsEVM() {
		return errors.New("evm unstuck signing intent must use an EVM chain")
	}
	if intent.TxOut.VaultPubKey.String() != poolPubKey {
		return errors.New("evm unstuck pool pubkey does not match txout vault")
	}
	to := tx.To()
	if to == nil {
		return errors.New("evm unstuck replacement tx must have a recipient")
	}
	if tx.Value() == nil || tx.Value().Sign() != 0 {
		return errors.New("evm unstuck replacement tx must have zero value")
	}
	if len(tx.Data()) != 0 {
		return errors.New("evm unstuck replacement tx must not contain calldata")
	}
	vaultAddress, err := intent.TxOut.VaultPubKey.GetAddress(intent.TxOut.Chain)
	if err != nil {
		return fmt.Errorf("fail to derive evm unstuck vault address: %w", err)
	}
	if !strings.EqualFold(to.Hex(), vaultAddress.String()) {
		return errors.New("evm unstuck replacement tx must send to the vault address")
	}
	return nil
}
