package keysign

import (
	bc "gitlab.com/thorchain/tss/tss-lib-private.git/v3/common"

	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/common"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/p2p"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/storage"
)

type TssKeySign interface {
	GetTssKeySignChannels() chan *p2p.Message
	GetTssCommonStruct() *common.TssCommon
	// version is the consensus-agreed MAYAChain network version from the
	// keysign request; it gates session-nonce activation.
	SignMessage(msgToSign [][]byte, localStateItem storage.KeygenLocalState, parties []string, version string) ([]*bc.SignatureData, error)
}
