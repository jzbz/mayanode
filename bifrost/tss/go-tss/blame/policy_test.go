package blame

import (
	"sort"
	"sync"
	"testing"

	"github.com/libp2p/go-libp2p-core/peer"
	bkg "gitlab.com/thorchain/tss/tss-lib-private.git/v3/ecdsa/keygen"
	btss "gitlab.com/thorchain/tss/tss-lib-private.git/v3/tss"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/conversion"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
)

var (
	testPubKeys = [...]string{"mayapub1addwnpepqtdklw8tf3anjz7nn5fly3uvq2e67w2apn560s4smmrt9e3x52nt2kudy4z", "mayapub1addwnpepqtspqyy6gk22u37ztra4hq3hdakc0w0k60sfy849mlml2vrpfr0wva22axk", "mayapub1addwnpepq2ryyje5zr09lq7gqptjwnxqsy2vcdngvwd6z7yt5yjcnyj8c8cn5j4sxnk", "mayapub1addwnpepqfjcw5l4ay5t00c32mmlky7qrppepxzdlkcwfs2fd5u73qrwna0vzmc8mup"}

	testPeers = []string{
		"16Uiu2HAm4TmEzUqy3q3Dv7HvdoSboHk5sFj2FH3npiN5vDbJC6gh",
		"16Uiu2HAm2FzqoUdS6Y9Esg2EaGcAG5rVe1r6BFNnmmQr2H3bqafa",
		"16Uiu2HAmACG5DtqmQsHtXg4G2sLS65ttv84e7MrL4kapkjfmhxAp",
		"16Uiu2HAmAWKWf5vnpiAhfdSQebTbbB3Bg35qtyG7Hr4ce23VFA8V",
	}
)

func TestPackage(t *testing.T) { TestingT(t) }

type policyTestSuite struct {
	blameMgr *Manager
}

var _ = Suite(&policyTestSuite{})

func (p *policyTestSuite) SetUpTest(c *C) {
	p.blameMgr = NewBlameManager()
	conversion.SetupBech32Prefix()
	p1, err := peer.Decode(testPeers[0])
	c.Assert(err, IsNil)
	p2, err := peer.Decode(testPeers[1])
	c.Assert(err, IsNil)
	p3, err := peer.Decode(testPeers[2])
	c.Assert(err, IsNil)
	p.blameMgr.SetLastUnicastPeer(p1, "testType")
	p.blameMgr.SetLastUnicastPeer(p2, "testType")
	p.blameMgr.SetLastUnicastPeer(p3, "testType")
	localTestPubKeys := testPubKeys[:]
	sort.Strings(localTestPubKeys)
	partiesID, localPartyID, err := conversion.GetParties(localTestPubKeys, testPubKeys[0])
	c.Assert(err, IsNil)
	partyIDMap := conversion.SetupPartyIDMap(partiesID)
	err = conversion.SetupIDMaps(partyIDMap, p.blameMgr.PartyIDtoP2PID)
	c.Assert(err, IsNil)
	outCh := make(chan btss.Message, len(partiesID))
	endCh := make(chan *bkg.LocalPartySaveData, len(partiesID))
	ctx := btss.NewPeerContext(partiesID)
	params := btss.NewParameters(btss.S256(), ctx, localPartyID, len(partiesID), 3)
	keyGenParty := bkg.NewLocalParty(params, outCh, endCh)

	testPartyMap := new(sync.Map)
	testPartyMap.Store("", keyGenParty)
	p.blameMgr.SetPartyInfo(testPartyMap, partyIDMap)
}

func (p *policyTestSuite) TestGetUnicastBlame(c *C) {
	_, err := p.blameMgr.GetUnicastBlame("testTypeWrong")
	c.Assert(err, NotNil)
	_, err = p.blameMgr.GetUnicastBlame("testType")
	c.Assert(err, IsNil)
}

func (p *policyTestSuite) TestGetBroadcastBlame(c *C) {
	pi := p.blameMgr.partyInfo

	r1 := btss.MessageRouting{
		From:                    pi.PartyIDMap["1"],
		To:                      nil,
		IsBroadcast:             false,
		IsToOldCommittee:        false,
		IsToOldAndNewCommittees: false,
	}
	msg := messages.WireMessage{
		Routing:   &r1,
		RoundInfo: "key1",
		Message:   nil,
	}

	p.blameMgr.roundMgr.Set("key1", &msg)
	blames, err := p.blameMgr.GetBroadcastBlame("key1")
	c.Assert(err, IsNil)
	var blamePubKeys []string
	for _, el := range blames {
		blamePubKeys = append(blamePubKeys, el.Pubkey)
	}
	sort.Strings(blamePubKeys)
	expected := testPubKeys[2:]
	sort.Strings(expected)
	c.Assert(blamePubKeys, DeepEquals, expected)
}

func (p *policyTestSuite) TestTssWrongShareBlame(c *C) {
	pi := p.blameMgr.partyInfo

	r1 := btss.MessageRouting{
		From:                    pi.PartyIDMap["1"],
		To:                      nil,
		IsBroadcast:             false,
		IsToOldCommittee:        false,
		IsToOldAndNewCommittees: false,
	}
	msg := messages.WireMessage{
		Routing:   &r1,
		RoundInfo: "key2",
		Message:   nil,
	}
	target, err := p.blameMgr.TssWrongShareBlame(&msg)
	c.Assert(err, IsNil)
	c.Assert(target, Equals, "mayapub1addwnpepqfjcw5l4ay5t00c32mmlky7qrppepxzdlkcwfs2fd5u73qrwna0vzmc8mup")
}

func (p *policyTestSuite) TestTssMissingShareBlame(c *C) {
	localTestPubKeys := testPubKeys[:]
	sort.Strings(localTestPubKeys)
	blameMgr := p.blameMgr
	acceptedShares := blameMgr.acceptedShares
	// we only allow a message be updated only once.
	blameMgr.acceptShareLocker.Lock()
	acceptedShares[RoundInfo{0, "testRound", "123:0"}] = []string{"1", "2"}
	acceptedShares[RoundInfo{1, "testRound", "123:0"}] = []string{"1"}
	blameMgr.acceptShareLocker.Unlock()
	nodes, _, err := blameMgr.TssMissingShareBlame(2, messages.ECDSAKEYGEN)
	c.Assert(err, IsNil)
	c.Assert(nodes[0].Pubkey, Equals, localTestPubKeys[3])
	// we test if the missing share happens in round2
	blameMgr.acceptShareLocker.Lock()
	acceptedShares[RoundInfo{0, "testRound", "123:0"}] = []string{"1", "2", "3"}
	blameMgr.acceptShareLocker.Unlock()
	nodes, _, err = blameMgr.TssMissingShareBlame(2, messages.ECDSAKEYGEN)
	c.Assert(err, IsNil)
	results := []string{nodes[0].Pubkey, nodes[1].Pubkey}
	sort.Strings(results)
	c.Assert(results, DeepEquals, localTestPubKeys[2:])
}

func sortedBlamePubkeys(nodes []Node) []string {
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.Pubkey)
	}
	sort.Strings(out)
	return out
}

// A two-message batch with different missing parties must produce the
// order-independent union of the per-message blame, regardless of Go map
// iteration order. Pre-fix, the accumulating peers slice made the result depend
// on map order (a different culprit on each run), which diverged the consensus
// ID and prevented the slashing vote from converging.
func (p *policyTestSuite) TestTssMissingShareBlameDeterministicUnion(c *C) {
	localTestPubKeys := testPubKeys[:]
	sort.Strings(localTestPubKeys)
	blameMgr := p.blameMgr

	// party "0" is local; msgA missing party 3, msgB missing party 2.
	setShares := func() {
		blameMgr.acceptShareLocker.Lock()
		blameMgr.acceptedShares = make(map[RoundInfo][]string)
		blameMgr.acceptedShares[RoundInfo{0, "testRound", "msgA"}] = []string{"1", "2"}
		blameMgr.acceptedShares[RoundInfo{0, "testRound", "msgB"}] = []string{"1", "3"}
		blameMgr.acceptShareLocker.Unlock()
	}

	expected := []string{localTestPubKeys[2], localTestPubKeys[3]}
	sort.Strings(expected)

	// Run many times so the randomized map iteration exercises both orders.
	for i := 0; i < 100; i++ {
		setShares()
		nodes, _, err := blameMgr.TssMissingShareBlame(1, messages.ECDSAKEYGEN)
		c.Assert(err, IsNil)
		c.Assert(sortedBlamePubkeys(nodes), DeepEquals, expected)
	}
}

// A party missing in more than one message of the batch must be blamed exactly
// once; otherwise it is double-counted in both the consensus hash and the
// caller's <= threshold gate.
func (p *policyTestSuite) TestTssMissingShareBlameDedup(c *C) {
	localTestPubKeys := testPubKeys[:]
	sort.Strings(localTestPubKeys)
	blameMgr := p.blameMgr

	blameMgr.acceptShareLocker.Lock()
	blameMgr.acceptedShares = make(map[RoundInfo][]string)
	blameMgr.acceptedShares[RoundInfo{0, "testRound", "msgA"}] = []string{"1", "2"}
	blameMgr.acceptedShares[RoundInfo{0, "testRound", "msgB"}] = []string{"1", "2"}
	blameMgr.acceptShareLocker.Unlock()

	nodes, _, err := blameMgr.TssMissingShareBlame(1, messages.ECDSAKEYGEN)
	c.Assert(err, IsNil)
	c.Assert(sortedBlamePubkeys(nodes), DeepEquals, []string{localTestPubKeys[3]})
}

// A message in the batch with no missing share (every round complete) must
// blame nobody; only the genuinely-incomplete message contributes.
func (p *policyTestSuite) TestTssMissingShareBlameCompleteMessageBlamesNobody(c *C) {
	localTestPubKeys := testPubKeys[:]
	sort.Strings(localTestPubKeys)
	blameMgr := p.blameMgr

	blameMgr.acceptShareLocker.Lock()
	blameMgr.acceptedShares = make(map[RoundInfo][]string)
	// msgComplete: every non-local party sent -> no missing share.
	blameMgr.acceptedShares[RoundInfo{0, "testRound", "msgComplete"}] = []string{"1", "2", "3"}
	// msgIncomplete: party 3 missing.
	blameMgr.acceptedShares[RoundInfo{0, "testRound", "msgIncomplete"}] = []string{"1", "2"}
	blameMgr.acceptShareLocker.Unlock()

	nodes, _, err := blameMgr.TssMissingShareBlame(1, messages.ECDSAKEYGEN)
	c.Assert(err, IsNil)
	c.Assert(sortedBlamePubkeys(nodes), DeepEquals, []string{localTestPubKeys[3]})
}
