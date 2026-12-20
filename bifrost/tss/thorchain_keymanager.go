package tss

import (
	"gitlab.com/thorchain/binance-sdk/keys"
	"gitlab.com/thorchain/binance-sdk/types/tx"

	"gitlab.com/mayachain/mayanode/common"
)

// ThorchainKeyManager it is a composite of binance chain keymanager
type ThorchainKeyManager interface {
	keys.KeyManager
	SignWithPool(msg tx.StdSignMsg, poolPubKey common.PubKey, intent SigningIntent) ([]byte, error)
	// RemoteSign signs msg with the vault key through TSS. The intent names the
	// MAYAChain action the message belongs to; see SigningIntent.
	RemoteSign(msg []byte, algo common.SigningAlgo, poolPubKey string, intent SigningIntent) ([]byte, []byte, error)
}
