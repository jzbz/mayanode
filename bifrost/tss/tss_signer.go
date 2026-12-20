package tss

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"sync"
	"time"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/tendermint/btcd/btcec"
	"github.com/tendermint/tendermint/crypto"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/keysign"
	ctypes "gitlab.com/thorchain/binance-sdk/common/types"
	"gitlab.com/thorchain/binance-sdk/keys"
	"gitlab.com/thorchain/binance-sdk/types/tx"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

const (
	maxKeysignPerRequest = 15 // the maximum number of messages include in one single TSS keysign request
	tssKeysignTimeout    = 5  // in minutes, the maximum time bifrost is going to wait before the tss result come back
)

type tssServer interface {
	KeySign(req keysign.Request) (keysign.Response, error)
}

// KeySign is a proxy between signer and TSS
type KeySign struct {
	logger         zerolog.Logger
	server         tssServer
	bridge         mayaclient.MayachainBridge
	currentVersion semver.Version
	versionLock    sync.Mutex
	lastCheck      time.Time
	wg             *sync.WaitGroup
	taskQueue      chan *tssKeySignTask
	ctx            context.Context
	cancel         context.CancelFunc
}

// NewKeySign create a new instance of KeySign
func NewKeySign(server tssServer, bridge mayaclient.MayachainBridge) (*KeySign, error) {
	ctx, cancel := context.WithCancel(context.Background())
	return &KeySign{
		server:    server,
		bridge:    bridge,
		logger:    log.With().Str("module", "tss_signer").Logger(),
		wg:        &sync.WaitGroup{},
		taskQueue: make(chan *tssKeySignTask),
		ctx:       ctx,
		cancel:    cancel,
	}, nil
}

// GetPrivKey THORNode don't actually have any private key , but just return something
func (s *KeySign) GetPrivKey() crypto.PrivKey {
	return nil
}

func (s *KeySign) GetAddr() ctypes.AccAddress {
	return nil
}

// ExportAsMnemonic THORNode don't need this function for TSS, just keep it to fulfill KeyManager interface
func (s *KeySign) ExportAsMnemonic() (string, error) {
	return "", nil
}

// ExportAsPrivateKey THORNode don't need this function for TSS, just keep it to fulfill KeyManager interface
func (s *KeySign) ExportAsPrivateKey() (string, error) {
	return "", nil
}

// ExportAsKeyStore THORNode don't need this function for TSS, just keep it to fulfill KeyManager interface
func (s *KeySign) ExportAsKeyStore(password string) (*keys.EncryptedKeyJSON, error) {
	return nil, nil
}

func (s *KeySign) makeSignature(msg tx.StdSignMsg, poolPubKey string, intent SigningIntent) (sig tx.StdSignature, err error) {
	var stdSignature tx.StdSignature
	pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, poolPubKey)
	if err != nil {
		return stdSignature, fmt.Errorf("fail to get pub key: %w", err)
	}
	hashedMsg := crypto.Sha256(msg.Bytes())
	signPack, _, err := s.RemoteSign(hashedMsg, common.SigningAlgoSecp256k1, poolPubKey, intent)
	if err != nil {
		return stdSignature, fmt.Errorf("fail to TSS sign: %w", err)
	}

	if signPack == nil {
		return stdSignature, nil
	}
	if pk.VerifySignature(msg.Bytes(), signPack) {
		s.logger.Info().Msg("we can successfully verify the bytes")
	} else {
		s.logger.Error().Msg("Oops! we cannot verify the bytes")
	}

	// this convert the protobuf based pubkey back to the old version tendermint pubkey
	tmPubKey, err := codec.ToTmPubKeyInterface(pk)
	if err != nil {
		return
	}
	return tx.StdSignature{
		AccountNumber: msg.AccountNumber,
		Sequence:      msg.Sequence,
		PubKey:        tmPubKey,
		Signature:     signPack,
	}, nil
}

// Start the keysign workers
func (s *KeySign) Start() {
	s.wg.Add(1)
	go s.processKeySignTasks()
}

// Stop Keysign
func (s *KeySign) Stop() {
	s.cancel()
	s.wg.Wait()
}

func (s *KeySign) Sign(msg tx.StdSignMsg) ([]byte, error) {
	return nil, nil
}

// SignWithPool signs a Binance chain message with the vault key through TSS. The
// intent must name the scheduled TxOutItem the message pays.
func (s *KeySign) SignWithPool(msg tx.StdSignMsg, poolPubKey common.PubKey, intent SigningIntent) ([]byte, error) {
	sig, err := s.makeSignature(msg, poolPubKey.String(), intent)
	if err != nil {
		return nil, err
	}
	if len(sig.Signature) == 0 {
		return nil, errors.New("fail to make signature")
	}
	newTx := tx.NewStdTx(msg.Msgs, []tx.StdSignature{sig}, msg.Memo, msg.Source, msg.Data)
	bz, err := tx.Cdc.MarshalBinaryLengthPrefixed(&newTx)
	if err != nil {
		return nil, err
	}
	return bz, nil
}

// RemoteSign sends an authorized request to the local task queue. Every
// non-empty message must carry a signing intent that names the MAYAChain action
// it belongs to; a request without a valid intent never reaches TSS. The TSS
// round keeps using the live MAYAChain height; intent.Height is only used to
// look up the scheduled TxOut.
func (s *KeySign) RemoteSign(msg []byte, algo common.SigningAlgo, poolPubKey string, intent SigningIntent) ([]byte, []byte, error) {
	return s.remoteSign(msg, algo, poolPubKey, 0, intent)
}

// RemoteSignAtHeight pins the TSS round to a shared MAYAChain signing height.
// It is an optional capability; callers of RemoteSign retain live-height rounds.
// The request goes through the same signing intent gate as RemoteSign.
func (s *KeySign) RemoteSignAtHeight(msg []byte, algo common.SigningAlgo, poolPubKey string, height int64, intent SigningIntent) ([]byte, []byte, error) {
	if height <= 0 {
		return nil, nil, fmt.Errorf("TSS signing height must be positive: %d", height)
	}
	return s.remoteSign(msg, algo, poolPubKey, height, intent)
}

func (s *KeySign) remoteSign(msg []byte, algo common.SigningAlgo, poolPubKey string, height int64, intent SigningIntent) ([]byte, []byte, error) {
	if len(msg) == 0 {
		return nil, nil, nil
	}

	// Check the request before it is encoded and queued, so a refused request
	// never reaches the local TSS server.
	if err := s.ctx.Err(); err != nil {
		return nil, nil, SigningAuthorizationUnavailableError{Err: err}
	}
	ctx, cancel := context.WithTimeout(s.ctx, constants.MayachainBlockTime)
	err := s.authorizeRemoteSign(ctx, msg, algo, poolPubKey, intent)
	if err == nil && ctx.Err() != nil {
		err = SigningAuthorizationUnavailableError{Err: ctx.Err()}
	}
	cancel()
	if err != nil {
		s.logRefusedSignRequest(algo, poolPubKey, intent, err)
		return nil, nil, err
	}

	encodedMsg := base64.StdEncoding.EncodeToString(msg)
	task := tssKeySignTask{
		Algo:       algo,
		PoolPubKey: poolPubKey,
		Height:     height,
		Msg:        encodedMsg,
		Resp:       make(chan tssKeySignResult, 1),
	}
	// Stop cancels producers and the worker. The queue stays open so a send
	// cannot race with a close.
	select {
	case s.taskQueue <- &task:
	case <-s.ctx.Done():
		return nil, nil, SigningAuthorizationUnavailableError{Err: s.ctx.Err()}
	}
	select {
	case resp := <-task.Resp:
		if resp.Err != nil {
			return nil, nil, fmt.Errorf("fail to tss sign: %w", resp.Err)
		}

		if algo == common.SigningAlgoEd25519 {
			// ed25519 signature is not R and S , but a single byte array
			sBytes, err := base64.StdEncoding.DecodeString(resp.S)
			if err != nil {
				return nil, nil, err
			}
			return sBytes, nil, nil
		}

		if len(resp.R) == 0 && len(resp.S) == 0 {
			// Defensive: not expected today. go-tss gives a node outside the keysign
			// committee the committee's signature, or an empty response that
			// toLocalTSSSigner reports as a KeysignError.
			return nil, nil, nil
		}
		s.logger.Debug().Str("R", resp.R).Str("S", resp.S).Str("recovery", resp.RecoveryID).Msg("tss result")
		data, err := getSignature(resp.R, resp.S)
		if err != nil {
			return nil, nil, fmt.Errorf("fail to decode tss signature: %w", err)
		}
		bRecoveryId, err := base64.StdEncoding.DecodeString(resp.RecoveryID)
		if err != nil {
			return nil, nil, fmt.Errorf("fail to decode recovery id: %w", err)
		}
		return data, bRecoveryId, nil
	case <-time.After(time.Minute * tssKeysignTimeout):
		return nil, nil, fmt.Errorf("TIMEOUT: fail to sign message:%s after %d minutes", encodedMsg, tssKeysignTimeout)
	}
}

type tssKeySignTask struct {
	PoolPubKey string
	Height     int64
	Algo       common.SigningAlgo
	Msg        string
	Resp       chan tssKeySignResult
}

type tssKeySignResult struct {
	R          string
	S          string
	RecoveryID string
	Err        error
}

type tssKeySignGroup struct {
	PoolPubKey string
	Algo       common.SigningAlgo
	Height     int64
}

func (s *KeySign) processKeySignTasks() {
	defer s.wg.Done()
	// This map is owned by this goroutine. A pinned height is part of the
	// request identity, so neither a live-height task nor another pinned round
	// may share its TSS batch, even for the same vault and signing algorithm.
	tasks := make(map[tssKeySignGroup][]*tssKeySignTask)
	defer func() {
		for _, group := range tasks {
			// These tasks did not start a ceremony. Let their callers return
			// without waiting for the normal keysign timeout.
			s.setTssKeySignTasksFail(group, SigningAuthorizationUnavailableError{Err: s.ctx.Err()})
		}
	}()
	for s.ctx.Err() == nil {
		select {
		case <-s.ctx.Done():
			return
		case task := <-s.taskQueue:
			if task.Algo != common.SigningAlgoSecp256k1 && task.Algo != common.SigningAlgoEd25519 {
				s.setTssKeySignTasksFail([]*tssKeySignTask{task}, fmt.Errorf("unknown signing algo %s", task.Algo))
				continue
			}
			key := tssKeySignGroup{PoolPubKey: task.PoolPubKey, Algo: task.Algo, Height: task.Height}
			tasks[key] = append(tasks[key], task)
		case <-time.After(time.Second):
			for key, group := range tasks {
				if s.ctx.Err() != nil {
					return
				}
				if len(group) == 0 {
					delete(tasks, key)
					continue
				}
				// Every signer must pair signatures with the same message order.
				sort.SliceStable(group, func(i, j int) bool {
					return group[i].Msg < group[j].Msg
				})
				count := len(group)
				if count > maxKeysignPerRequest {
					count = maxKeysignPerRequest
				}
				signingTasks := group[:count]
				tasks[key] = group[count:]
				// Each launch has exactly one matching Done, including batches
				// for different algorithms or heights under the same vault.
				s.wg.Add(1)
				go s.toLocalTSSSigner(key.PoolPubKey, key.Algo, signingTasks)
			}
		}
	}
}

func getSignature(r, s string) ([]byte, error) {
	rBytes, err := base64.StdEncoding.DecodeString(r)
	if err != nil {
		return nil, err
	}
	sBytes, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}

	R := new(big.Int).SetBytes(rBytes)
	S := new(big.Int).SetBytes(sBytes)
	N := btcec.S256().N
	halfOrder := new(big.Int).Rsh(N, 1)
	// see: https://github.com/ethereum/go-ethereum/blob/f9401ae011ddf7f8d2d95020b7446c17f8d98dc1/crypto/signature_nocgo.go#L90-L93
	if S.Cmp(halfOrder) == 1 {
		S.Sub(N, S)
	}

	// Serialize signature to R || S.
	// R, S are padded to 32 bytes respectively.
	rBytes = R.Bytes()
	sBytes = S.Bytes()

	sigBytes := make([]byte, 64)
	// 0 pad the byte arrays from the left if they aren't big enough.
	copy(sigBytes[32-len(rBytes):32], rBytes)
	copy(sigBytes[64-len(sBytes):64], sBytes)
	return sigBytes, nil
}

// keysignBlameRoundVersion is the network version from which keysign blame
// rounds are reported under their short names. Before it the network still runs
// validateV130/handleV130, which reject the fully qualified tss-lib v3 names; a
// short name would make round 1-7 timeout blames slash and jail, and a round-7
// failure (a commitment round under v3) freeze the vault, during the rollout.
var keysignBlameRoundVersion = semver.MustParse("1.135.0")

// keysignBlameRound returns the blame round to report for the network version.
func keysignBlameRound(round string, algo common.SigningAlgo, version semver.Version) string {
	if version.LT(keysignBlameRoundVersion) {
		return round
	}
	return types.CanonicalTssRound(round, algo)
}

func (s *KeySign) getVersion() semver.Version {
	s.versionLock.Lock()
	defer s.versionLock.Unlock()
	requestTime := time.Now()
	if !s.currentVersion.Equals(semver.Version{}) && requestTime.Sub(s.lastCheck).Seconds() < constants.MayachainBlockTime.Seconds() {
		return s.currentVersion
	}
	version, err := s.bridge.GetMayachainVersion()
	if err != nil {
		s.logger.Err(err).Msg("fail to get current thorchain version")
		return s.currentVersion
	}
	s.currentVersion = version
	s.lastCheck = requestTime
	return s.currentVersion
}

func (s *KeySign) setTssKeySignTasksFail(tasks []*tssKeySignTask, err error) {
	for _, item := range tasks {
		select {
		case item.Resp <- tssKeySignResult{
			Err: err,
		}:
		case <-time.After(time.Second):
			// this is a fallback , if fail to send a failed result back to caller , it doesn't stuck
			continue
		}
	}
}

// toLocalTSSSigner will send the request to local signer
func (s *KeySign) toLocalTSSSigner(poolPubKey string, algo common.SigningAlgo, tasks []*tssKeySignTask) {
	defer s.wg.Done()
	var msgToSign []string
	for _, item := range tasks {
		msgToSign = append(msgToSign, item.Msg)
	}
	tssMsg := keysign.Request{
		Algo:       string(algo),
		PoolPubKey: poolPubKey,
		Messages:   msgToSign,
	}
	currentVersion := s.getVersion()
	tssMsg.Version = currentVersion.String()
	s.logger.Debug().Msg("new TSS join party")
	blockHeight := tasks[0].Height
	if blockHeight == 0 {
		// Unpinned callers retain the existing live-height round selection.
		var err error
		blockHeight, err = s.bridge.GetBlockHeight()
		if err != nil {
			s.setTssKeySignTasksFail(tasks, fmt.Errorf("fail to get block height from thorchain: %w", err))
			return
		}
	}
	// this is just round the block height to the nearest 20
	tssMsg.BlockHeight = blockHeight / 20 * 20

	s.logger.Info().Msgf("msgToSign to tss Local node PoolPubKey: %s, Messages: %+v, block height: %d", tssMsg.PoolPubKey, tssMsg.Messages, tssMsg.BlockHeight)

	keySignResp, err := s.server.KeySign(tssMsg)
	if err != nil {
		s.setTssKeySignTasksFail(tasks, fmt.Errorf("fail tss keysign: %w", err))
		return
	}

	// 1 means success,2 means fail , 0 means NA
	if keySignResp.Status == 1 && len(keySignResp.Blame.BlameNodes) == 0 {
		s.logger.Info().Msgf("response: %+v", keySignResp)
		// success
		for _, t := range tasks {
			found := false
			for _, sig := range keySignResp.Signatures {
				if t.Msg == sig.Msg {
					t.Resp <- tssKeySignResult{
						R:          sig.R,
						S:          sig.S,
						RecoveryID: sig.RecoveryID,
						Err:        nil,
					}
					found = true
					break
				}
			}
			// Didn't find the signature in the tss keysign result , notify the task , so it doesn't get stuck
			if !found {
				t.Resp <- tssKeySignResult{
					Err: fmt.Errorf("didn't find signature for message %s in the keysign result", t.Msg),
				}
			}
		}
		return
	}

	// copy blame to our own struct
	blame := types.Blame{
		FailReason: keySignResp.Blame.FailReason,
		Round:      keysignBlameRound(keySignResp.Blame.Round, algo, currentVersion),
		IsUnicast:  keySignResp.Blame.IsUnicast,
		BlameNodes: make([]types.Node, len(keySignResp.Blame.BlameNodes)),
	}
	for i, n := range keySignResp.Blame.BlameNodes {
		blame.BlameNodes[i].Pubkey = n.Pubkey
		blame.BlameNodes[i].BlameData = n.BlameData
		blame.BlameNodes[i].BlameSignature = n.BlameSignature
	}

	// Blame need to be passed back to thorchain , so as thorchain can use the information to slash relevant node account
	s.setTssKeySignTasksFail(tasks, NewKeysignError(blame))
}
