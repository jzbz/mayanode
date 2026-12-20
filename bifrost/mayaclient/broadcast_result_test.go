package mayaclient

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

type CommittedTxSuite struct {
	server *httptest.Server
	bridge *mayachainBridge
}

var _ = Suite(&CommittedTxSuite{})

const (
	committedTxHash    = "1111111111111111111111111111111111111111111111111111111111111111"
	failedTxHash       = "2222222222222222222222222222222222222222222222222222222222222222"
	uncommittedTxHash  = "3333333333333333333333333333333333333333333333333333333333333333"
	unservedRouteHash  = "4444444444444444444444444444444444444444444444444444444444444444"
	indexingOffTxHash  = "5555555555555555555555555555555555555555555555555555555555555555"
	malformedReplyHash = "6666666666666666666666666666666666666666666666666666666666666666"
)

func (s *CommittedTxSuite) SetUpSuite(c *C) {
	s.server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		hash := strings.TrimPrefix(req.RequestURI, "/cosmos/tx/v1beta1/txs/")
		switch hash {
		case committedTxHash:
			_, _ = rw.Write([]byte(`{"tx":{},"tx_response":{"height":"1234","txhash":"` + hash + `","code":0,"raw_log":"[]"}}`))
		case failedTxHash:
			_, _ = rw.Write([]byte(`{"tx":{},"tx_response":{"height":"1235","txhash":"` + hash + `","code":99,"raw_log":"failed"}}`))
		case uncommittedTxHash:
			// the gRPC gateway's answer for a hash the tx index does not have
			rw.WriteHeader(http.StatusNotFound)
			_, _ = rw.Write([]byte(`{"code":5,"message":"tx not found: ` + hash + `","details":[]}`))
		case unservedRouteHash:
			rw.WriteHeader(http.StatusNotFound)
			_, _ = rw.Write([]byte("404 page not found"))
		case indexingOffTxHash:
			rw.WriteHeader(http.StatusInternalServerError)
			_, _ = rw.Write([]byte(`{"code":2,"message":"transaction indexing is disabled","details":[]}`))
		case malformedReplyHash:
			_, _ = rw.Write([]byte(`{"tx_response":{"code":0}}`))
		}
	}))

	cfg, _, kb := SetupMayachainForTest(c)
	cfg.ChainHost = s.server.Listener.Addr().String()
	cfg.ChainRPC = s.server.Listener.Addr().String()
	bridge, err := NewMayachainBridge(cfg, GetMetricForTest(c), NewKeysWithKeybase(kb, cfg.SignerName, cfg.SignerPasswd))
	c.Assert(err, IsNil)
	var ok bool
	s.bridge, ok = bridge.(*mayachainBridge)
	c.Assert(ok, Equals, true)
	s.bridge.httpClient.RetryMax = 0
}

func (s *CommittedTxSuite) TearDownSuite(c *C) {
	s.server.Close()
}

func (s *CommittedTxSuite) TestGetCommittedTx(c *C) {
	tx, err := s.bridge.GetCommittedTx(common.TxID(committedTxHash))
	c.Assert(err, IsNil)
	c.Check(tx, DeepEquals, CommittedTx{Height: 1234, Code: 0, RawLog: "[]"})

	tx, err = s.bridge.GetCommittedTx(common.TxID(failedTxHash))
	c.Assert(err, IsNil)
	c.Check(tx, DeepEquals, CommittedTx{Height: 1235, Code: 99, RawLog: "failed"})

	_, err = s.bridge.GetCommittedTx(common.TxID(uncommittedTxHash))
	c.Check(errors.Is(err, ErrTxNotCommitted), Equals, true, Commentf("%v", err))

	// none of these says the tx is in no block
	for _, hash := range []string{unservedRouteHash, indexingOffTxHash, malformedReplyHash} {
		_, err = s.bridge.GetCommittedTx(common.TxID(hash))
		c.Check(err, NotNil, Commentf("%s", hash))
		c.Check(errors.Is(err, ErrTxNotCommitted), Equals, false, Commentf("%s: %v", hash, err))
	}
}
