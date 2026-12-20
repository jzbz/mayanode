package mayaclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type BroadcastSuite struct {
	server  *httptest.Server
	bridge  *mayachainBridge
	cfg     config.BifrostClientConfiguration
	fixture string
}

var _ = Suite(&BroadcastSuite{})

func (s *BroadcastSuite) SetUpSuite(c *C) {
	s.server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		switch {
		case strings.HasPrefix(req.RequestURI, AuthAccountEndpoint):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/auth/accounts/template.json")
		case strings.HasPrefix(req.RequestURI, LastBlockEndpoint):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/lastblock/bnb.json")
		case strings.HasPrefix(req.RequestURI, BroadcastTxsEndpoint):
			httpTestHandler(c, rw, s.fixture)
		}
	}))

	cfg, _, kb := SetupMayachainForTest(c)
	s.cfg = cfg
	s.cfg.ChainHost = s.server.Listener.Addr().String()
	s.cfg.ChainRPC = s.server.Listener.Addr().String()
	var err error
	bridge, err := NewMayachainBridge(s.cfg, GetMetricForTest(c), NewKeysWithKeybase(kb, cfg.SignerName, cfg.SignerPasswd))
	c.Assert(err, IsNil)
	var ok bool
	s.bridge, ok = bridge.(*mayachainBridge)
	c.Assert(ok, Equals, true)
	s.bridge.httpClient.RetryMax = 1
	c.Assert(err, IsNil)
	c.Assert(s.bridge, NotNil)
}

func (s *BroadcastSuite) TearDownSuite(c *C) {
	s.server.Close()
}

func (s *BroadcastSuite) TestBroadcast(c *C) {
	s.fixture = "../../test/fixtures/endpoints/txs/success.json"
	msg := types.NewMsgNetworkFee(1, common.BNBChain, 1, 37500, types.GetRandomBech32Addr())
	// the message get broadcast doesn't really matter
	txID, err := s.bridge.Broadcast(msg)
	c.Assert(err, IsNil)
	c.Check(
		txID.String(),
		Equals,
		"D97E8A81417E293F5B28DDB53A4AD87B434CA30F51D683DA758ECC2168A7A005",
	)
	c.Check(s.bridge.accountNumber, Equals, uint64(3))
	c.Check(s.bridge.seqNumber, Equals, uint64(6))

	s.fixture = "../../test/fixtures/endpoints/txs/bad_seq_num.json"
	txID, err = s.bridge.Broadcast(msg)
	c.Assert(err, NotNil)
	c.Check(
		txID.String(),
		Equals,
		"6A9AA734374D567D1FFA794134A66D3BF614C4EE5DDF334F21A52A47C188A6A2",
	)
	c.Check(s.bridge.accountNumber, Equals, uint64(3))
	c.Check(s.bridge.seqNumber, Equals, uint64(6))
}

// A tx that MAYAChain rejects as invalid (code 6) counts as sent for Broadcast,
// which moves on, and is ErrRejectedByMayachain for BroadcastObservations.
func (s *BroadcastSuite) TestBroadcastObservationsReportsRejection(c *C) {
	msg := types.NewMsgNetworkFee(1, common.BNBChain, 1, 37500, types.GetRandomBech32Addr())
	seqNumber := s.bridge.seqNumber

	s.fixture = "../../test/fixtures/endpoints/txs/rejected.json"
	txID, err := s.bridge.BroadcastObservations(msg)
	c.Assert(errors.Is(err, ErrRejectedByMayachain), Equals, true)
	c.Check(txID.String(), Equals, "7C2E9F4A1B6D3E8F5A0C9B7D2E4F6A8C1B3D5E7F9A0B2C4D6E8F0A1B3C5D7E9F")
	// a rejected tx does not use up the sequence number
	c.Check(s.bridge.seqNumber, Equals, seqNumber)

	_, err = s.bridge.Broadcast(msg)
	c.Assert(err, IsNil)
	c.Check(s.bridge.seqNumber, Equals, seqNumber)

	// any other failure is an ordinary error for both
	s.fixture = "../../test/fixtures/endpoints/txs/bad_seq_num.json"
	_, err = s.bridge.BroadcastObservations(msg)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, ErrRejectedByMayachain), Equals, false)

	s.fixture = "../../test/fixtures/endpoints/txs/success.json"
	_, err = s.bridge.BroadcastObservations(msg)
	c.Assert(err, IsNil)
	c.Check(s.bridge.seqNumber, Equals, seqNumber+1)
}

func (s *BroadcastSuite) TestBroadcastWithContextCancelsWhileWaitingForLock(c *C) {
	s.bridge.broadcastLock.Lock()
	defer s.bridge.broadcastLock.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	_, err := s.bridge.BroadcastWithContext(ctx)
	c.Assert(errors.Is(err, context.DeadlineExceeded), Equals, true)
}
