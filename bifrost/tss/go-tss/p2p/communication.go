package p2p

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p-core/crypto"
	"github.com/libp2p/go-libp2p-core/host"
	"github.com/libp2p/go-libp2p-core/network"
	"github.com/libp2p/go-libp2p-core/peer"
	"github.com/libp2p/go-libp2p-core/protocol"
	discovery "github.com/libp2p/go-libp2p-discovery"
	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/p2p/protocol/ping"
	maddr "github.com/multiformats/go-multiaddr"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
)

var (
	joinPartyProtocol           protocol.ID = "/p2p/join-party"
	joinPartyProtocolWithLeader protocol.ID = "/p2p/join-party-leader"
)

// TSSProtocolID protocol id used for tss
var TSSProtocolID protocol.ID = "/p2p/tss"

const (
	// TimeoutConnecting maximum time for wait for peers to connect
	TimeoutConnecting = time.Second * 20

	// streamWriteAttempts bounds how many times a single TSS message is pushed
	// to one peer before giving up.
	//
	// Broadcast rounds already tolerate loss: a receiver that misses one asks
	// for it again through the hash-confirmation flow (receiverBroadcastHashToPeers
	// → requestShareFromPeer). Unicast rounds have no such path —
	// processTSSMsg applies a unicast message straight to the local party and
	// never caches or re-requests it — so a single failed write destroys that
	// share for the whole ceremony.
	//
	// Keygen needs *every* party, and at 40 parties round 2a is 40x39 = 1560
	// unicast deliveries that must all land first time. That is why the only
	// round ever observed failing is the unicast one, with a different victim
	// node on each attempt, while the broadcast rounds sit at 39/39.
	//
	// Retrying is safe: updateLocal gates on
	// blameMgr.CheckMsgDuplication(round, partyID) before UpdateFromBytes, so a
	// duplicate is dropped rather than applied twice. Each attempt dials a
	// fresh stream, since a stream whose deadline expired has been reset.
	streamWriteAttempts = 3

	// streamWriteRetryDelay is the base backoff between write attempts; it is
	// multiplied by the attempt number, giving 2s then 4s.
	//
	// This is deliberately longer than a network round trip. When a dial fails,
	// libp2p records its own backoff for that peer and refuses to re-dial for a
	// growing window, so a sub-second retry lands inside that window and fails
	// instantly without ever touching the network. Spacing at 2s and 4s gives
	// the backoff a chance to clear.
	//
	// It costs almost nothing in the case that matters most: a write that
	// burned the full TimeoutWritePayload already took 40s, so a few extra
	// seconds between attempts is noise.
	streamWriteRetryDelay = 2 * time.Second

	// streamWriteRetryBudget caps the total time spent retrying one message, so
	// a retry cannot outlive the ceremony that produced it.
	//
	// A single attempt can take up to TimeoutWritePayload (40s), so three
	// attempts could otherwise run past 120s — well beyond keysign_timeout
	// (45s), leaving a goroutine writing a message whose ceremony has already
	// finished. Keygen has a 5m budget and is unaffected.
	//
	// The effect is deliberately asymmetric: cheap failures (a dial error
	// returns almost immediately) still get all three attempts, while a failure
	// that burned a full write deadline gets one retry rather than two. That is
	// the right trade — a peer that ignored us for 40s is less likely to accept
	// a third attempt than one that refused instantly.
	streamWriteRetryBudget = 60 * time.Second
)

// Message that get transfer across the wire
type Message struct {
	PeerID  peer.ID
	Payload []byte
}

// Communication use p2p to broadcast messages among all the TSS nodes
type Communication struct {
	rendezvous       string // based on group
	bootstrapPeers   []maddr.Multiaddr
	logger           zerolog.Logger
	listenAddr       maddr.Multiaddr
	host             host.Host
	wg               *sync.WaitGroup
	stopChan         chan struct{} // channel to indicate whether we should stop
	subscribers      map[messages.MAYAChainTSSMessageType]*MessageIDSubscriber
	subscriberLocker *sync.Mutex
	streamCount      int64
	BroadcastMsgChan chan *messages.BroadcastMsgChan
	externalAddr     maddr.Multiaddr
	streamMgr        *StreamMgr
}

// NewCommunication create a new instance of Communication
func NewCommunication(rendezvous string, bootstrapPeers []maddr.Multiaddr, port int, externalIP string) (*Communication, error) {
	addr, err := maddr.NewMultiaddr(fmt.Sprintf("/ip4/0.0.0.0/tcp/%d", port))
	if err != nil {
		return nil, fmt.Errorf("fail to create listen addr: %w", err)
	}
	var externalAddr maddr.Multiaddr = nil
	if len(externalIP) != 0 {
		externalAddr, err = maddr.NewMultiaddr(fmt.Sprintf("/ip4/%s/tcp/%d", externalIP, port))
		if err != nil {
			return nil, fmt.Errorf("fail to create listen with given external IP: %w", err)
		}
	}
	return &Communication{
		rendezvous:       rendezvous,
		bootstrapPeers:   bootstrapPeers,
		logger:           log.With().Str("module", "communication").Logger(),
		listenAddr:       addr,
		wg:               &sync.WaitGroup{},
		stopChan:         make(chan struct{}),
		subscribers:      make(map[messages.MAYAChainTSSMessageType]*MessageIDSubscriber),
		subscriberLocker: &sync.Mutex{},
		streamCount:      0,
		BroadcastMsgChan: make(chan *messages.BroadcastMsgChan, 1024),
		externalAddr:     externalAddr,
		streamMgr:        NewStreamMgr(),
	}, nil
}

// GetHost return the host
func (c *Communication) GetHost() host.Host {
	return c.host
}

// GetLocalPeerID from p2p host
func (c *Communication) GetLocalPeerID() string {
	return c.host.ID().String()
}

// Broadcast message to Peers
//
// msgType decides whether a failed write is retried. Only keygen traffic is
// retried; see writeAttemptsFor.
func (c *Communication) Broadcast(peers []peer.ID, msg []byte, msgID string, msgType messages.MAYAChainTSSMessageType) {
	if len(peers) == 0 {
		return
	}
	// try to discover all peers and then broadcast the messages
	c.wg.Add(1)
	go c.broadcastToPeers(peers, msg, msgID, msgType)
}

// writeAttemptsFor returns how many times a write of this message type may be
// attempted.
//
// Retries are scoped to keygen deliberately. A keygen ceremony has a 5m budget
// and its unicast round has no receiver-side recovery, so a retry that takes
// 74-100s is both affordable and the difference between the ceremony
// completing and failing. Keysign has a 45s budget, needs only 2/3+1 signers,
// and already recovers lost broadcasts through the hash-confirmation path — a
// retry there could outlive the ceremony that issued it while buying much
// less. Leaving keysign at a single attempt keeps its behaviour byte-for-byte
// identical to the previous release, so this change cannot regress outbounds.
func writeAttemptsFor(msgType messages.MAYAChainTSSMessageType) int {
	switch msgType {
	case messages.TSSKeyGenMsg, messages.TSSKeyGenVerMsg:
		return streamWriteAttempts
	default:
		return 1
	}
}

func (c *Communication) broadcastToPeers(peers []peer.ID, msg []byte, msgID string, msgType messages.MAYAChainTSSMessageType) {
	defer c.wg.Done()
	defer func() {
		c.logger.Debug().Msgf("finished sending message to peer(%v)", peers)
	}()
	var (
		wgSend    sync.WaitGroup
		failed    int64
		recovered int64
	)
	start := time.Now()
	maxAttempts := writeAttemptsFor(msgType)
	wgSend.Add(len(peers))
	for _, p := range peers {
		go func(p peer.ID) {
			defer wgSend.Done()
			attempts, err := c.writeToStreamWithRetry(p, msg, msgID, maxAttempts)
			if err != nil {
				atomic.AddInt64(&failed, 1)
				c.logger.Error().Err(err).
					Str("peer", p.String()).
					Str("msgID", msgID).
					Int("attempts", attempts).
					Msg("fail to write to stream")
				return
			}
			if attempts > 1 {
				atomic.AddInt64(&recovered, 1)
			}
		}(p)
	}
	wgSend.Wait()

	// One line per fan-out that had trouble, so the retry can be evaluated
	// without debug logging. peers==1 is a unicast round — the only round with
	// no receiver-side recovery, and therefore the one where a recovered write
	// is the difference between the ceremony completing and failing. Silent
	// when everything landed first time, which is the common case.
	if f, r := atomic.LoadInt64(&failed), atomic.LoadInt64(&recovered); f > 0 || r > 0 {
		c.logger.Info().
			Str("msgID", msgID).
			Str("msgType", msgType.String()).
			Int("peers", len(peers)).
			Int("bytes", len(msg)).
			Int64("recovered", r).
			Int64("failed", f).
			Dur("elapsed", time.Since(start)).
			Msg("tss fanout retry summary")
	}
}

// writeToStreamWithRetry pushes msg to a single peer, retrying on a fresh
// stream when the write fails.
//
// See streamWriteAttempts for why this matters: unicast TSS rounds have no
// receiver-side recovery, so without a retry one transient failure — a peer
// briefly too busy to drain its stream, and the write deadline expiring —
// permanently removes that party's share from the ceremony.
//
// The retry is bounded and aborts on stopChan so shutdown is not delayed. It
// deliberately does not distinguish error kinds: a peer that is genuinely
// unreachable fails fast in connectToOnePeer, so the expensive case (a full
// write deadline) only arises when the peer is alive but congested — exactly
// the case worth retrying.
// It returns the number of attempts made so the caller can distinguish a write
// that succeeded first time from one that was recovered by a retry.
func (c *Communication) writeToStreamWithRetry(pID peer.ID, msg []byte, msgID string, maxAttempts int) (int, error) {
	var err error
	deadline := time.Now().Add(streamWriteRetryBudget)
	attempt := 0
	for attempt < maxAttempts {
		attempt++
		err = c.writeToStream(pID, msg, msgID)
		if err == nil {
			if attempt > 1 {
				// Worth surfacing at info: each of these is a share that would
				// previously have been lost for the whole ceremony.
				c.logger.Info().
					Str("peer", pID.String()).
					Str("msgID", msgID).
					Int("attempt", attempt).
					Msg("stream write recovered on retry")
			}
			return attempt, nil
		}
		if attempt >= maxAttempts || time.Now().After(deadline) {
			break
		}
		c.logger.Debug().Err(err).
			Str("peer", pID.String()).
			Int("attempt", attempt).
			Msg("stream write failed, retrying on a new stream")
		select {
		case <-c.stopChan:
			return attempt, err
		case <-time.After(streamWriteRetryDelay * time.Duration(attempt)):
		}
	}
	return attempt, err
}

func (c *Communication) writeToStream(pID peer.ID, msg []byte, msgID string) error {
	// don't send to ourselves
	if pID == c.host.ID() {
		return nil
	}
	stream, err := c.connectToOnePeer(pID)
	if err != nil {
		return fmt.Errorf("fail to open stream to peer(%s): %w", pID, err)
	}
	if nil == stream {
		return nil
	}

	defer func() {
		c.streamMgr.AddStream(msgID, stream)
	}()
	c.logger.Debug().Msgf(">>>writing messages to peer(%s)", pID)

	return WriteStreamWithBuffer(msg, stream)
}

func (c *Communication) readFromStream(stream network.Stream) {
	peerID := stream.Conn().RemotePeer().String()
	c.logger.Debug().Msgf("reading from stream of peer: %s", peerID)

	select {
	case <-c.stopChan:
		return
	default:
		dataBuf, err := ReadStreamWithBuffer(stream)
		if err != nil {
			c.logger.Error().Err(err).Msgf("fail to read from stream,peerID: %s", peerID)
			c.streamMgr.AddStream("UNKNOWN", stream)
			return
		}
		var wrappedMsg messages.WrappedMessage
		if err := json.Unmarshal(dataBuf, &wrappedMsg); nil != err {
			c.logger.Error().Err(err).Msg("fail to unmarshal wrapped message bytes")
			c.streamMgr.AddStream("UNKNOWN", stream)
			return
		}
		c.logger.Debug().Msgf(">>>>>>>[%s] %s", wrappedMsg.MessageType, string(wrappedMsg.Payload))
		channel := c.getSubscriber(wrappedMsg.MessageType, wrappedMsg.MsgID)
		if nil == channel {
			c.logger.Debug().Msgf("no MsgID %s found for this message", wrappedMsg.MsgID)
			c.logger.Debug().Msgf("no MsgID %s found for this message", wrappedMsg.MessageType)
			// No subscriber means no local operation will ever call
			// ReleaseStream for this msgID — parking the stream in StreamMgr
			// would leak it forever. ReleaseStream only resets streams filed
			// under a msgID it is explicitly called with (plus "UNKNOWN"), and
			// its only callers are the keygen/keysign defers, which pass the
			// msgIDs this node actually ran a ceremony for. An orphaned msgID
			// is therefore never swept: the stream stays open on both ends and
			// keeps consuming a yamux stream slot for the life of the process.
			//
			// The common source is late share-recovery traffic
			// (TSSControlMsg) arriving after the ceremony aborted and
			// CancelSubscribe ran, which at 38 parties is continuous.
			//
			// Ported from thornode MR !4886.
			if err := stream.Reset(); err != nil {
				c.logger.Error().Err(err).Msg("fail to reset unsubscribed stream")
			}
			return
		}
		c.streamMgr.AddStream(wrappedMsg.MsgID, stream)
		channel <- &Message{
			PeerID:  stream.Conn().RemotePeer(),
			Payload: dataBuf,
		}

	}
}

func (c *Communication) handleStream(stream network.Stream) {
	peerID := stream.Conn().RemotePeer().String()
	c.logger.Debug().Msgf("handle stream from peer: %s", peerID)
	// we will read from that stream
	c.readFromStream(stream)
}

func (c *Communication) bootStrapConnectivityCheck() error {
	if len(c.bootstrapPeers) == 0 {
		c.logger.Error().Msg("we do not have the bootstrap node set, quit the connectivity check")
		return nil
	}

	var onlineNodes uint32
	var wg sync.WaitGroup
	for _, el := range c.bootstrapPeers {
		peer, err := peer.AddrInfoFromP2pAddr(el)
		if err != nil {
			c.logger.Error().Err(err).Msg("error in decode the bootstrap node, skip it")
			continue
		}
		wg.Add(1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second*2)
			defer cancel()
			defer wg.Done()
			outChan := ping.Ping(ctx, c.host, peer.ID)
			select {
			case ret, ok := <-outChan:
				if !ok {
					return
				}
				if ret.Error == nil {
					c.logger.Debug().Msgf("connect to peer %v with RTT %v\n", peer.ID, ret.RTT)
					atomic.AddUint32(&onlineNodes, 1)
				}
			case <-ctx.Done():
				c.logger.Error().Msgf("fail to ping the node %s within 2 seconds", peer.ID)
			}
		}()
	}
	wg.Wait()

	if onlineNodes > 0 {
		c.logger.Info().Msgf("we have successfully ping pong %d nodes", onlineNodes)
		return nil
	}
	c.logger.Error().Msg("fail to ping any bootstrap node")
	return errors.New("the node cannot ping any bootstrap node")
}

func (c *Communication) startChannel(privKeyBytes []byte) error {
	ctx := context.Background()
	p2pPriKey, err := crypto.UnmarshalSecp256k1PrivateKey(privKeyBytes)
	if err != nil {
		c.logger.Error().Msgf("error is %f", err)
		return err
	}

	addressFactory := func(addrs []maddr.Multiaddr) []maddr.Multiaddr {
		if c.externalAddr != nil {
			return []maddr.Multiaddr{c.externalAddr}
		}
		return addrs
	}

	h, err := libp2p.New(ctx,
		libp2p.ListenAddrs([]maddr.Multiaddr{c.listenAddr}...),
		libp2p.Identity(p2pPriKey),
		libp2p.AddrsFactory(addressFactory),
	)
	if err != nil {
		return fmt.Errorf("fail to create p2p host: %w", err)
	}
	c.host = h
	c.logger.Info().Msgf("Host created, we are: %s, at: %s", h.ID(), h.Addrs())
	h.SetStreamHandler(TSSProtocolID, c.handleStream)
	// Start a DHT, for use in peer discovery. We can't just make a new DHT
	// client because we want each peer to maintain its own local copy of the
	// DHT, so that the bootstrapping node of the DHT can go down without
	// inhibiting future peer discovery.
	kademliaDHT, err := dht.New(ctx, h, dht.Mode(dht.ModeServer))
	if err != nil {
		return fmt.Errorf("fail to create DHT: %w", err)
	}
	c.logger.Debug().Msg("Bootstrapping the DHT")
	if err = kademliaDHT.Bootstrap(ctx); err != nil {
		return fmt.Errorf("fail to bootstrap DHT: %w", err)
	}

	var connectionErr error
	for i := 0; i < 5; i++ {
		connectionErr = c.connectToBootstrapPeers()
		if connectionErr == nil {
			break
		}
		c.logger.Error().Msg("cannot connect to any bootstrap node, retry in 5 seconds")
		time.Sleep(time.Second * 5)
	}
	if connectionErr != nil {
		return fmt.Errorf("fail to connect to bootstrap peer: %w", connectionErr)
	}

	// We use a rendezvous point "meet me here" to announce our location.
	// This is like telling your friends to meet you at the Eiffel Tower.
	routingDiscovery := discovery.NewRoutingDiscovery(kademliaDHT)
	discovery.Advertise(ctx, routingDiscovery, c.rendezvous)
	err = c.bootStrapConnectivityCheck()
	if err != nil {
		return err
	}

	c.logger.Info().Msg("Successfully announced!")
	return nil
}

func (c *Communication) connectToOnePeer(pID peer.ID) (network.Stream, error) {
	c.logger.Debug().Msgf("peer:%s,current:%s", pID, c.host.ID())
	// dont connect to itself
	if pID == c.host.ID() {
		return nil, nil
	}
	c.logger.Debug().Msgf("connect to peer : %s", pID.String())
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutConnecting)
	defer cancel()
	stream, err := c.host.NewStream(ctx, pID, TSSProtocolID)
	if err != nil {
		return nil, fmt.Errorf("fail to create new stream to peer: %s, %w", pID, err)
	}
	return stream, nil
}

func (c *Communication) connectToBootstrapPeers() error {
	// Let's connect to the bootstrap nodes first. They will tell us about the
	// other nodes in the network.
	if len(c.bootstrapPeers) == 0 {
		c.logger.Info().Msg("no bootstrap node set, we skip the connection")
		return nil
	}
	var wg sync.WaitGroup
	connRet := make(chan bool, len(c.bootstrapPeers))
	for _, peerAddr := range c.bootstrapPeers {
		pi, err := peer.AddrInfoFromP2pAddr(peerAddr)
		if err != nil {
			return fmt.Errorf("fail to add peer: %w", err)
		}
		wg.Add(1)
		go func(connRet chan bool) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), TimeoutConnecting)
			defer cancel()
			if err := c.host.Connect(ctx, *pi); err != nil {
				c.logger.Error().Err(err).Msgf("fail to connect to %s", pi.String())
				connRet <- false
				return
			}
			connRet <- true
			c.logger.Info().Msgf("Connection established with bootstrap node: %s", *pi)
		}(connRet)
	}
	wg.Wait()
	for i := 0; i < len(c.bootstrapPeers); i++ {
		if <-connRet {
			return nil
		}
	}
	return errors.New("fail to connect to any peer")
}

// Start will start the communication
func (c *Communication) Start(priKeyBytes []byte) error {
	err := c.startChannel(priKeyBytes)
	if err == nil {
		c.wg.Add(1)
		go c.ProcessBroadcast()
	}
	return err
}

// Stop communication
func (c *Communication) Stop() error {
	// we need to stop the handler and the p2p services firstly, then terminate the our communication threads
	if err := c.host.Close(); err != nil {
		c.logger.Err(err).Msg("fail to close host network")
	}

	close(c.stopChan)
	c.wg.Wait()
	return nil
}

func (c *Communication) SetSubscribe(topic messages.MAYAChainTSSMessageType, msgID string, channel chan *Message) {
	c.subscriberLocker.Lock()
	defer c.subscriberLocker.Unlock()

	messageIDSubscribers, ok := c.subscribers[topic]
	if !ok {
		messageIDSubscribers = NewMessageIDSubscriber()
		c.subscribers[topic] = messageIDSubscribers
	}
	messageIDSubscribers.Subscribe(msgID, channel)
}

func (c *Communication) getSubscriber(topic messages.MAYAChainTSSMessageType, msgID string) chan *Message {
	c.subscriberLocker.Lock()
	defer c.subscriberLocker.Unlock()
	messageIDSubscribers, ok := c.subscribers[topic]
	if !ok {
		c.logger.Debug().Msgf("fail to find subscribers for %s", topic)
		return nil
	}
	return messageIDSubscribers.GetSubscriber(msgID)
}

func (c *Communication) CancelSubscribe(topic messages.MAYAChainTSSMessageType, msgID string) {
	c.subscriberLocker.Lock()
	defer c.subscriberLocker.Unlock()

	messageIDSubscribers, ok := c.subscribers[topic]
	if !ok {
		c.logger.Debug().Msgf("cannot find the given channels %s", topic.String())
		return
	}
	if nil == messageIDSubscribers {
		return
	}
	messageIDSubscribers.UnSubscribe(msgID)
	if messageIDSubscribers.IsEmpty() {
		delete(c.subscribers, topic)
	}
}

func (c *Communication) ProcessBroadcast() {
	c.logger.Debug().Msg("start to process broadcast message channel")
	defer c.logger.Debug().Msg("stop process broadcast message channel")
	defer c.wg.Done()
	for {
		select {
		case msg := <-c.BroadcastMsgChan:
			wrappedMsgBytes, err := json.Marshal(msg.WrappedMessage)
			if err != nil {
				c.logger.Error().Err(err).Msg("fail to marshal a wrapped message to json bytes")
				continue
			}
			c.logger.Debug().Msgf("broadcast message %s to %+v", msg.WrappedMessage, msg.PeersID)
			c.Broadcast(msg.PeersID, wrappedMsgBytes, msg.WrappedMessage.MsgID, msg.WrappedMessage.MessageType)

		case <-c.stopChan:
			return
		}
	}
}

func (c *Communication) ReleaseStream(msgID string) {
	c.streamMgr.ReleaseStream(msgID)
}
