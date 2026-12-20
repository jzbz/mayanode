package tss

import (
	"context"
	"errors"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/keysign"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/p2p"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type heightSigningBridge struct {
	mayaclient.MayachainBridge
	height      int64
	heightErr   error
	heightCalls atomic.Int64
}

type delayedAuthorizationBridge struct {
	heightSigningBridge
	started chan context.Context
	release chan struct{}
}

func (b *delayedAuthorizationBridge) GetKeysignWithContext(ctx context.Context, height int64, vault string) (stypes.TxOut, error) {
	b.started <- ctx
	<-b.release
	return b.heightSigningBridge.GetKeysignWithContext(ctx, height, vault)
}

func TestStopCancelsSigningAuthorization(t *testing.T) {
	bridge := &delayedAuthorizationBridge{
		heightSigningBridge: heightSigningBridge{height: 140},
		started:             make(chan context.Context, 1),
		release:             make(chan struct{}),
	}
	server := &recordingHeightSigner{}
	signer, err := NewKeySign(server, bridge)
	if err != nil {
		t.Fatal(err)
	}
	signer.Start()
	releaseLookup := sync.OnceFunc(func() { close(bridge.release) })
	defer func() {
		releaseLookup()
		signer.cancel()
		signer.Stop()
	}()

	result := make(chan error, 1)
	go func() {
		_, _, signErr := signer.RemoteSign([]byte("digest"), common.SigningAlgoSecp256k1, "vault", heightTestIntent("vault"))
		result <- signErr
	}()
	var authorization context.Context
	select {
	case authorization = <-bridge.started:
	case <-time.After(5 * time.Second):
		t.Fatal("signing authorization did not start")
	}
	if _, ok := authorization.Deadline(); !ok {
		t.Fatal("signing authorization has no deadline")
	}

	stopped := make(chan struct{})
	go func() {
		signer.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("stop is waiting on signing authorization")
	}
	if !errors.Is(authorization.Err(), context.Canceled) {
		t.Fatalf("stop did not cancel authorization: %v", authorization.Err())
	}
	// Even a successful lookup that returns late must not reach the queue.
	releaseLookup()
	select {
	case err = <-result:
		var unavailable SigningAuthorizationUnavailableError
		if !errors.As(err, &unavailable) || !errors.Is(err, context.Canceled) {
			t.Fatalf("want retryable cancellation, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("remote signing did not finish")
	}
	if len(server.requests) != 0 {
		t.Fatal("a stopped signer submitted a ceremony")
	}
}

func TestStopReleasesQueuedKeysigns(t *testing.T) {
	signer, err := NewKeySign(&recordingHeightSigner{}, &heightSigningBridge{height: 140})
	if err != nil {
		t.Fatal(err)
	}
	signer.Start()
	defer signer.Stop()
	task := &tssKeySignTask{
		PoolPubKey: "vault",
		Algo:       common.SigningAlgoSecp256k1,
		Resp:       make(chan tssKeySignResult, 1),
	}
	select {
	case signer.taskQueue <- task:
	case <-time.After(5 * time.Second):
		t.Fatal("signer did not accept the task")
	}
	signer.Stop()
	select {
	case result := <-task.Resp:
		var unavailable SigningAuthorizationUnavailableError
		if !errors.As(result.Err, &unavailable) || !errors.Is(result.Err, context.Canceled) {
			t.Fatalf("want queued task cancellation, got %v", result.Err)
		}
	default:
		t.Fatal("queued task was lost during shutdown")
	}
}

type unavailableLeaderSigner struct {
	recordingHeightSigner
	unavailable string
}

func (s *unavailableLeaderSigner) KeySign(req keysign.Request) (keysign.Response, error) {
	// Keep the digest fixed while exercising the actual leader selection rule.
	leader, err := p2p.LeaderNode(req.Messages[0], req.BlockHeight, []string{"a", "b", "c", "d"})
	if err != nil {
		return keysign.Response{}, err
	}
	if s.unavailable == "" {
		s.unavailable = leader
	}
	if leader == s.unavailable {
		return keysign.Response{}, errors.New("leader unavailable")
	}
	return s.recordingHeightSigner.KeySign(req)
}

func TestLiveHeightRetryRecoversWhenLeaderChanges(t *testing.T) {
	bridge := &heightSigningBridge{height: 139}
	server := &unavailableLeaderSigner{}
	signer, err := NewKeySign(server, bridge)
	if err != nil {
		t.Fatal(err)
	}
	signer.Start()
	defer signer.Stop()
	digest := []byte("unchanged-ZEC-checkpoint-digest")
	if _, _, err = signer.RemoteSign(digest, common.SigningAlgoSecp256k1, "vault", heightTestIntent("vault")); err == nil {
		t.Fatal("unavailable leader succeeded")
	}
	for height := int64(140); height < 400; height += 20 {
		bridge.height = height
		_, _, err = signer.RemoteSign(digest, common.SigningAlgoSecp256k1, "vault", heightTestIntent("vault"))
		if err == nil {
			if len(server.requests) != 1 || server.requests[0].BlockHeight != height {
				t.Fatal("retry did not use live round")
			}
			return
		}
	}
	t.Fatal("fixed fixture never rotated away from unavailable leader")
}

func TestLiveHeightRetriesAcrossRoundBoundary(t *testing.T) {
	server := &recordingHeightSigner{}
	var wg sync.WaitGroup
	for _, height := range []int64{139, 140} {
		wg.Add(1)
		go func(height int64) {
			defer wg.Done()
			signer, err := NewKeySign(server, &heightSigningBridge{height: height})
			if err != nil {
				t.Error(err)
				return
			}
			signer.Start()
			defer signer.Stop()
			if _, _, err = signer.RemoteSign([]byte("same-digest"), common.SigningAlgoSecp256k1, "vault", heightTestIntent("vault")); err != nil {
				t.Error(err)
			}
		}(height)
	}
	wg.Wait()
	if len(server.requests) != 2 {
		t.Fatalf("lost overlapping request: %+v", server.requests)
	}
	a, b := server.requests[0], server.requests[1]
	if a.Messages[0] != b.Messages[0] || a.BlockHeight+b.BlockHeight != 260 || a.BlockHeight == b.BlockHeight {
		t.Fatal("boundary changed digest or lost round separation")
	}
}

// heightTestTxOut is the outbound every heightSigningBridge reports as
// scheduled, so the signing gate lets these round-height tests through.
func heightTestTxOut(vault string) stypes.TxOutItem {
	return stypes.TxOutItem{
		Chain:       common.BTCChain,
		ToAddress:   "to-address",
		VaultPubKey: common.PubKey(vault),
		Coins:       common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(1))},
		Memo:        "OUT:height-test",
	}
}

func heightTestIntent(vault string) SigningIntent {
	return NewTxOutSigningIntent(heightTestTxOut(vault), 100)
}

func (*heightSigningBridge) GetKeysignWithContext(_ context.Context, height int64, vault string) (stypes.TxOut, error) {
	return stypes.TxOut{Height: height, TxArray: []stypes.TxArrayItem{scheduledItem(heightTestTxOut(vault), "")}}, nil
}

func (b *heightSigningBridge) GetBlockHeight() (int64, error) {
	b.heightCalls.Add(1)
	return b.height, b.heightErr
}

func (*heightSigningBridge) GetMayachainVersion() (semver.Version, error) {
	return semver.MustParse("1.133.0"), nil
}

type recordingHeightSigner struct {
	mu       sync.Mutex
	requests []keysign.Request
}

func (s *recordingHeightSigner) KeySign(req keysign.Request) (keysign.Response, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	s.mu.Unlock()
	resp := keysign.Response{Status: 1}
	for _, msg := range req.Messages {
		resp.Signatures = append(resp.Signatures, keysign.Signature{
			Msg: msg, R: "AQ==", S: "AQ==", RecoveryID: "AA==",
		})
	}
	return resp, nil
}

func TestRemoteSignAtHeightPinsRoundWithoutLiveHeight(t *testing.T) {
	for _, localHeight := range []int64{1000, 9000} {
		bridge := &heightSigningBridge{height: localHeight, heightErr: errors.New("live height unavailable")}
		server := &recordingHeightSigner{}
		signer, err := NewKeySign(server, bridge)
		if err != nil {
			t.Fatal(err)
		}
		signer.Start()
		sig, recovery, err := signer.RemoteSignAtHeight([]byte("shared-digest"), common.SigningAlgoSecp256k1, "vault", 139, heightTestIntent("vault"))
		signer.Stop()
		if err != nil {
			t.Fatal(err)
		}
		if len(sig) != 64 || len(recovery) != 1 {
			t.Fatalf("unexpected signature sizes: %d/%d", len(sig), len(recovery))
		}
		if bridge.heightCalls.Load() != 0 {
			t.Fatal("pinned signing queried the local moving height")
		}
		if len(server.requests) != 1 || server.requests[0].BlockHeight != 120 {
			t.Fatalf("unexpected pinned request: %+v", server.requests)
		}
	}
}

func TestRemoteSignAtHeightRejectsInvalidHeight(t *testing.T) {
	signer, err := NewKeySign(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, height := range []int64{0, -1} {
		if _, _, err := signer.RemoteSignAtHeight([]byte("digest"), common.SigningAlgoSecp256k1, "vault", height, heightTestIntent("vault")); err == nil {
			t.Fatalf("accepted invalid signing height %d", height)
		}
	}
}

func TestKeysignBatchesSeparateVaultAlgorithmAndPinnedHeight(t *testing.T) {
	bridge := &heightSigningBridge{height: 889}
	server := &recordingHeightSigner{}
	signer, err := NewKeySign(server, bridge)
	if err != nil {
		t.Fatal(err)
	}
	signer.Start()
	tasks := []*tssKeySignTask{
		{PoolPubKey: "vault-a", Algo: common.SigningAlgoSecp256k1, Height: 123, Msg: "z"},
		{PoolPubKey: "vault-a", Algo: common.SigningAlgoSecp256k1, Height: 123, Msg: "a"},
		{PoolPubKey: "vault-a", Algo: common.SigningAlgoSecp256k1, Height: 124, Msg: "height124"},
		{PoolPubKey: "vault-a", Algo: common.SigningAlgoEd25519, Height: 123, Msg: "ed25519"},
		{PoolPubKey: "vault-b", Algo: common.SigningAlgoSecp256k1, Height: 123, Msg: "vault-b"},
		{PoolPubKey: "vault-a", Algo: common.SigningAlgoSecp256k1, Height: 0, Msg: "live"},
	}
	for _, task := range tasks {
		task.Resp = make(chan tssKeySignResult, 1)
		signer.taskQueue <- task
	}
	for _, task := range tasks {
		select {
		case resp := <-task.Resp:
			if resp.Err != nil {
				t.Error(resp.Err)
			}
		case <-time.After(5 * time.Second):
			t.Error("timed out waiting for queued keysign task")
		}
	}
	// Stop waits for every launched group. Mixed algorithms previously launched
	// two workers for a single WaitGroup increment.
	signer.Stop()
	if bridge.heightCalls.Load() != 1 {
		t.Fatalf("want one live-height lookup, got %d", bridge.heightCalls.Load())
	}
	if len(server.requests) != 5 {
		t.Fatalf("want five independent batches, got %+v", server.requests)
	}
	seen := make(map[string]bool)
	for _, req := range server.requests {
		if !sort.StringsAreSorted(req.Messages) {
			t.Errorf("messages not deterministically sorted: %+v", req.Messages)
		}
		for _, msg := range req.Messages {
			seen[msg] = true
			switch msg {
			case "a", "z":
				if len(req.Messages) != 2 || req.PoolPubKey != "vault-a" || req.Algo != string(common.SigningAlgoSecp256k1) || req.BlockHeight != 120 {
					t.Errorf("incorrect common-height batch: %+v", req)
				}
			case "live":
				if len(req.Messages) != 1 || req.BlockHeight != 880 {
					t.Errorf("legacy live-height behavior changed: %+v", req)
				}
			default:
				if len(req.Messages) != 1 || req.BlockHeight != 120 {
					t.Errorf("different task identity merged into batch: %+v", req)
				}
			}
		}
	}
	if len(seen) != len(tasks) {
		t.Fatalf("lost or duplicated queued messages: %v", seen)
	}
}
