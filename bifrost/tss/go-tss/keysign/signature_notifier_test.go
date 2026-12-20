package keysign

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p-core/peer"
	tnet "github.com/libp2p/go-libp2p-testing/net"
	mocknet "github.com/libp2p/go-libp2p/p2p/net/mock"
	"github.com/stretchr/testify/assert"
	tsslibcommon "gitlab.com/thorchain/tss/tss-lib-private.git/v3/common"

	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/common"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/conversion"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/p2p"
)

func TestSignatureNotifierHappyPath(t *testing.T) {
	conversion.SetupBech32Prefix()
	poolPubKey := `mayapub1addwnpepqdqvyvk2fyxrvyh6jhaa82gexymly343ycs6npf7686lxwqfaf8hs7fz4x5`
	messageToSign := "yhEwrxWuNBGnPT/L7PNnVWg7gFWNzCYTV+GuX3tKRH8="
	buf, err := base64.StdEncoding.DecodeString(messageToSign)
	assert.Nil(t, err)
	messageID, err := common.MsgToHashString(buf)
	assert.Nil(t, err)
	p2p.ApplyDeadline.Store(false)
	id1 := tnet.RandIdentityOrFatal(t)
	id2 := tnet.RandIdentityOrFatal(t)
	id3 := tnet.RandIdentityOrFatal(t)
	mn := mocknet.New(context.Background())
	// add peers to mock net

	a1 := tnet.RandLocalTCPAddress()
	a2 := tnet.RandLocalTCPAddress()
	a3 := tnet.RandLocalTCPAddress()

	h1, err := mn.AddPeer(id1.PrivateKey(), a1)
	if err != nil {
		t.Fatal(err)
	}
	p1 := h1.ID()
	h2, err := mn.AddPeer(id2.PrivateKey(), a2)
	if err != nil {
		t.Fatal(err)
	}
	p2 := h2.ID()
	h3, err := mn.AddPeer(id3.PrivateKey(), a3)
	if err != nil {
		t.Fatal(err)
	}
	p3 := h3.ID()
	if err := mn.LinkAll(); err != nil {
		t.Error(err)
	}
	if err := mn.ConnectAllButSelf(); err != nil {
		t.Error(err)
	}
	n1 := NewSignatureNotifier(h1)
	n2 := NewSignatureNotifier(h2)
	n3 := NewSignatureNotifier(h3)
	assert.NotNil(t, n1)
	assert.NotNil(t, n2)
	assert.NotNil(t, n3)
	sigFile := "../test_data/signature_notify/sig1.json"
	content, err := os.ReadFile(sigFile)
	assert.Nil(t, err)
	assert.NotNil(t, content)
	var signature tsslibcommon.SignatureData
	err = json.Unmarshal(content, &signature)
	assert.Nil(t, err)
	sigChan := make(chan string)
	wg := sync.WaitGroup{}
	wg.Add(1)
	go func() {
		defer wg.Done()
		sig, err := n1.WaitForSignature(messageID, [][]byte{buf}, poolPubKey, time.Second*30, sigChan)
		assert.Nil(t, err)
		assert.NotNil(t, sig)
	}()

	assert.Nil(t, n2.BroadcastSignature(messageID, []*tsslibcommon.SignatureData{&signature}, []peer.ID{
		p1, p3,
	}))
	assert.Nil(t, n3.BroadcastSignature(messageID, []*tsslibcommon.SignatureData{&signature}, []peer.ID{
		p1, p2,
	}))
	wg.Wait()
}

func TestSignatureNotifierBroadcastFirst(t *testing.T) {
	conversion.SetupBech32Prefix()
	poolPubKey := `mayapub1addwnpepqdqvyvk2fyxrvyh6jhaa82gexymly343ycs6npf7686lxwqfaf8hs7fz4x5`
	messageToSign := "yhEwrxWuNBGnPT/L7PNnVWg7gFWNzCYTV+GuX3tKRH8="
	buf, err := base64.StdEncoding.DecodeString(messageToSign)
	assert.Nil(t, err)
	messageID, err := common.MsgToHashString(buf)
	assert.Nil(t, err)
	p2p.ApplyDeadline.Store(false)
	id1 := tnet.RandIdentityOrFatal(t)
	id2 := tnet.RandIdentityOrFatal(t)
	id3 := tnet.RandIdentityOrFatal(t)
	mn := mocknet.New(context.Background())
	// add peers to mock net

	a1 := tnet.RandLocalTCPAddress()
	a2 := tnet.RandLocalTCPAddress()
	a3 := tnet.RandLocalTCPAddress()

	h1, err := mn.AddPeer(id1.PrivateKey(), a1)
	if err != nil {
		t.Fatal(err)
	}
	p1 := h1.ID()
	h2, err := mn.AddPeer(id2.PrivateKey(), a2)
	if err != nil {
		t.Fatal(err)
	}
	p2 := h2.ID()
	h3, err := mn.AddPeer(id3.PrivateKey(), a3)
	if err != nil {
		t.Fatal(err)
	}
	p3 := h3.ID()
	if err := mn.LinkAll(); err != nil {
		t.Error(err)
	}
	if err := mn.ConnectAllButSelf(); err != nil {
		t.Error(err)
	}
	n1 := NewSignatureNotifier(h1)
	n2 := NewSignatureNotifier(h2)
	n3 := NewSignatureNotifier(h3)
	assert.NotNil(t, n1)
	assert.NotNil(t, n2)
	assert.NotNil(t, n3)
	sigFile := "../test_data/signature_notify/sig1.json"
	content, err := os.ReadFile(sigFile)
	assert.Nil(t, err)
	assert.NotNil(t, content)
	var signature tsslibcommon.SignatureData
	err = json.Unmarshal(content, &signature)
	assert.Nil(t, err)
	sigChan := make(chan string)

	assert.NotContains(t, n1.notifiers, messageID)

	assert.Nil(t, n2.BroadcastSignature(messageID, []*tsslibcommon.SignatureData{&signature}, []peer.ID{
		p1, p3,
	}))

	assert.Nil(t, n3.BroadcastSignature(messageID, []*tsslibcommon.SignatureData{&signature}, []peer.ID{
		p1, p2,
	}))

	// Wait for broadcasts to be processed
	// The handleStream goroutines need time to create the notifier
	var notifier *notifier
	for i := 0; i < 300; i++ {
		time.Sleep(20 * time.Millisecond)
		n1.notifierLock.Lock()
		if n, ok := n1.notifiers[messageID]; ok {
			notifier = n
			n1.notifierLock.Unlock()
			break
		}
		n1.notifierLock.Unlock()
	}
	if !assert.NotNil(t, notifier, "notifier for messageID should have been created") {
		return
	}
	notifier.mu.Lock()
	assert.False(t, notifier.readyToProcess())
	assert.Equal(t, defaultNotifierTTL, notifier.ttl)
	notifier.mu.Unlock()

	sig, err := n1.WaitForSignature(messageID, [][]byte{buf}, poolPubKey, time.Second*30, sigChan)
	assert.Nil(t, err)
	assert.NotNil(t, sig)

	n1.notifierLock.Lock()
	assert.NotContains(t, n1.notifiers, messageID)
	n1.notifierLock.Unlock()

	// check ttl logic and cleanup
	n3.notifierLock.Lock()
	assert.Contains(t, n3.notifiers, messageID)
	notifier = n3.notifiers[messageID]
	n3.notifierLock.Unlock()
	notifier.mu.Lock()
	notifier.ttl = 0
	notifier.mu.Unlock()

	n3.Start()
	defer n3.Stop()

	// let cleanup goroutine run
	time.Sleep(time.Second)

	n3.notifierLock.Lock()
	assert.NotContains(t, n3.notifiers, messageID)
	n3.notifierLock.Unlock()
}
