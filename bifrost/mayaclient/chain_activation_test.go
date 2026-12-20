package mayaclient

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

type ChainActivationSuite struct{}

var _ = Suite(&ChainActivationSuite{})

type versionOnlyBridge struct {
	MayachainBridge
	version semver.Version
	err     error
	calls   int
}

func (b *versionOnlyBridge) GetMayachainVersion() (semver.Version, error) {
	b.calls++
	return b.version, b.err
}

func (s *ChainActivationSuite) TestIsChainActivated(c *C) {
	type tc struct {
		chain   common.Chain
		version string
		err     error
		active  bool
		fails   bool
		queried bool
	}
	unreachable := errors.New("mayanode unreachable")
	cases := []tc{
		// chains outside the activation table never query the version
		{common.BTCChain, "1.0.0", unreachable, true, false, false},
		{common.ETHChain, "1.135.0", nil, true, false, false},
		{common.BASEChain, "1.135.0", nil, true, false, false},
		{common.ZECChain, "1.135.0", nil, true, false, false},
		{"ZZZ", "1.135.0", nil, true, false, false},
		// gated chains below the activation version
		{"BSC", "1.135.0", nil, false, false, true},
		{"BCH", "1.135.9", nil, false, false, true},
		{"SOL", "1.136.0-rc1", nil, false, false, true},
		{"TRON", "0.11.0", nil, false, false, true},
		{"bsc", "1.135.0", nil, false, false, true},
		// gated chains at or above the activation version
		{"BSC", "1.136.0", nil, true, false, true},
		{"BCH", "1.136.1", nil, true, false, true},
		{"SOL", "1.137.0", nil, true, false, true},
		{"TRON", "2.0.0", nil, true, false, true},
		// version query failure: fail closed
		{"BSC", "1.136.0", unreachable, false, true, true},
		{"TRON", "1.999.0", unreachable, false, true, true},
	}
	for _, t := range cases {
		bridge := &versionOnlyBridge{version: semver.MustParse(t.version), err: t.err}
		active, err := IsChainActivated(bridge, t.chain)
		comment := Commentf("chain=%s version=%s err=%v", t.chain, t.version, t.err)
		c.Check(active, Equals, t.active, comment)
		c.Check(err != nil, Equals, t.fails, comment)
		c.Check(bridge.calls > 0, Equals, t.queried, comment)
	}

	// no bridge: gated chains fail closed, other chains stay active
	active, err := IsChainActivated(nil, "SOL")
	c.Check(active, Equals, false)
	c.Check(err, NotNil)
	active, err = IsChainActivated(nil, common.BTCChain)
	c.Check(active, Equals, true)
	c.Check(err, IsNil)
}

func (s *ChainActivationSuite) TestGetMayachainVersionInvalid(c *C) {
	cfg, _, kb := SetupMayachainForTest(c)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.RequestURI, ChainVersionEndpoint) {
			_, _ = rw.Write([]byte(`{"current":"not-a-version","next":"","querier":""}`))
		}
	}))
	defer server.Close()
	cfg.ChainHost = server.Listener.Addr().String()
	cfg.ChainRPC = server.Listener.Addr().String()
	bridge, err := NewMayachainBridge(cfg, GetMetricForTest(c), NewKeysWithKeybase(kb, cfg.SignerName, cfg.SignerPasswd))
	c.Assert(err, IsNil)

	// an unparsable version is an error, not a panic
	_, err = bridge.GetMayachainVersion()
	c.Assert(err, NotNil)
	active, err := IsChainActivated(bridge, "BSC")
	c.Check(active, Equals, false)
	c.Check(err, NotNil)

	// and a network fee for a gated chain is refused
	_, err = bridge.PostNetworkFee(1024, "BSC", 100, 100)
	c.Check(err, NotNil)
}

func (s *MayachainSuite) TestPostNetworkFeeInactiveChain(c *C) {
	s.authAccountFixture = "../../test/fixtures/endpoints/auth/accounts/template.json"
	// the version fixture reports 0.11.0, below every activation version
	txid, err := s.bridge.PostNetworkFee(1024, "BSC", 100, 100)
	c.Assert(err, NotNil)
	c.Check(errors.Is(err, ErrChainNotActivated), Equals, true)
	c.Check(txid.Equals(common.BlankTxID), Equals, true)
}
