package p2p

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p-core/host"
	"github.com/libp2p/go-libp2p-core/network"
	mocknet "github.com/libp2p/go-libp2p/p2p/net/mock"

	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
)

// deliverWrappedMessage opens a TSS stream from `from` to `to`, writes a
// WrappedMessage carrying msgID, and returns both ends of the stream: the
// sender's handle (to observe whether the receiver reset it) and the
// receiver's handle (to feed to readFromStream).
func deliverWrappedMessage(t *testing.T, ctx context.Context, from, to host.Host, msgID string) (network.Stream, network.Stream) {
	t.Helper()

	received := make(chan network.Stream, 1)
	to.SetStreamHandler(TSSProtocolID, func(s network.Stream) {
		received <- s
	})

	sender, err := from.NewStream(ctx, to.ID(), TSSProtocolID)
	if err != nil {
		t.Fatalf("fail to open stream: %v", err)
	}

	buf, err := json.Marshal(messages.WrappedMessage{
		MessageType: messages.TSSKeyGenMsg,
		MsgID:       msgID,
		Payload:     []byte("payload"),
	})
	if err != nil {
		t.Fatalf("fail to marshal wrapped message: %v", err)
	}
	if err := WriteStreamWithBuffer(buf, sender); err != nil {
		t.Fatalf("fail to write to stream: %v", err)
	}

	select {
	case receiver := <-received:
		return sender, receiver
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the receiver to accept the stream")
		return nil, nil
	}
}

// TestReadFromStreamDoesNotLeakUnsubscribedStreams covers the leak fixed by
// thornode MR !4886. A message arriving for a msgID with no local subscriber
// must not be parked in StreamMgr: ReleaseStream is only ever called with the
// msgIDs this node actually ran a ceremony for, so an orphaned entry is never
// swept and the stream stays open on both ends for the life of the process.
// The common source is late share-recovery traffic (TSSControlMsg) arriving
// after the ceremony aborted and CancelSubscribe ran.
func TestReadFromStreamDoesNotLeakUnsubscribedStreams(t *testing.T) {
	ApplyDeadline.Store(false)
	defer ApplyDeadline.Store(true)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	mn := mocknet.New(ctx)
	sender, err := mn.GenPeer()
	if err != nil {
		t.Fatalf("fail to generate sender peer: %v", err)
	}
	receiver, err := mn.GenPeer()
	if err != nil {
		t.Fatalf("fail to generate receiver peer: %v", err)
	}
	if err := mn.LinkAll(); err != nil {
		t.Fatalf("fail to link peers: %v", err)
	}
	if err := mn.ConnectAllButSelf(); err != nil {
		t.Fatalf("fail to connect peers: %v", err)
	}

	comm, err := NewCommunication("test-stream-leak", nil, 0, "")
	if err != nil {
		t.Fatalf("fail to create communication: %v", err)
	}
	comm.host = receiver

	t.Run("unsubscribed msgID is reset, not parked", func(t *testing.T) {
		senderSide, receiverSide := deliverWrappedMessage(t, ctx, sender, receiver, "no-such-ceremony")

		comm.readFromStream(receiverSide)

		comm.streamMgr.streamLocker.RLock()
		parked := len(comm.streamMgr.unusedStreams)
		comm.streamMgr.streamLocker.RUnlock()
		if parked != 0 {
			t.Fatalf("stream for an unsubscribed msgID was parked in StreamMgr (%d entries); "+
				"nothing will ever ReleaseStream it, so it leaks for the life of the process", parked)
		}

		// The reset must be observable by the peer, otherwise the stream slot
		// stays allocated on the sending side too. Mocknet streams do not
		// support deadlines, so bound the read with a timer instead.
		readErr := make(chan error, 1)
		go func() {
			_, err := senderSide.Read(make([]byte, 1))
			readErr <- err
		}()
		select {
		case err := <-readErr:
			if err == nil {
				t.Fatal("expected the sender side to observe the stream reset, got no error")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("sender side never observed the stream reset; the peer's stream slot stays allocated")
		}
	})

	t.Run("subscribed msgID is parked for ReleaseStream", func(t *testing.T) {
		const msgID = "live-ceremony"
		comm.SetSubscribe(messages.TSSKeyGenMsg, msgID, make(chan *Message, 1))
		defer comm.CancelSubscribe(messages.TSSKeyGenMsg, msgID)

		_, receiverSide := deliverWrappedMessage(t, ctx, sender, receiver, msgID)

		comm.readFromStream(receiverSide)

		comm.streamMgr.streamLocker.RLock()
		_, ok := comm.streamMgr.unusedStreams[msgID]
		comm.streamMgr.streamLocker.RUnlock()
		if !ok {
			t.Fatalf("stream for a subscribed msgID %q was not parked for ReleaseStream", msgID)
		}

		comm.streamMgr.ReleaseStream(msgID)
		comm.streamMgr.streamLocker.RLock()
		_, ok = comm.streamMgr.unusedStreams[msgID]
		comm.streamMgr.streamLocker.RUnlock()
		if ok {
			t.Fatalf("ReleaseStream did not clear msgID %q", msgID)
		}
	})
}
