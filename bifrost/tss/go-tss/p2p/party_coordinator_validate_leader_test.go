package p2p

import (
	"github.com/libp2p/go-libp2p-core/peer"
	. "gopkg.in/check.v1"
)

type ValidateLeaderPartyListTestSuite struct{}

var _ = Suite(&ValidateLeaderPartyListTestSuite{})

func (s *ValidateLeaderPartyListTestSuite) TestValidateLeaderPartyList(c *C) {
	peers := generateRandomPeers(c, 5)
	leader := peers[0]
	outsider := generateRandomPeers(c, 1)[0]
	threshold := 2

	// an honest success response: threshold+1 eligible peers including the leader
	c.Assert(validateLeaderPartyList([]peer.ID{peers[0], peers[1], peers[2]}, peers, leader, threshold), IsNil)
	// the local node not being selected is a legitimate outcome
	c.Assert(validateLeaderPartyList([]peer.ID{peers[0], peers[2], peers[3]}, peers, leader, threshold), IsNil)
	// full membership
	c.Assert(validateLeaderPartyList(peers, peers, leader, threshold), IsNil)

	// a party of size threshold must be rejected
	err := validateLeaderPartyList([]peer.ID{peers[0], peers[2]}, peers, leader, threshold)
	c.Assert(err, ErrorMatches, "leader returned 2 peers, need at least 3")
	// a duplicated peer must be rejected
	err = validateLeaderPartyList([]peer.ID{peers[0], peers[2], peers[2]}, peers, leader, threshold)
	c.Assert(err, ErrorMatches, "leader returned duplicate peer .*")
	// duplicates may not pad an undersized party up to threshold+1
	err = validateLeaderPartyList([]peer.ID{peers[0], peers[0], peers[0]}, peers, leader, threshold)
	c.Assert(err, ErrorMatches, "leader returned duplicate peer .*")
	// a peer outside the ceremony membership must be rejected
	err = validateLeaderPartyList([]peer.ID{peers[0], peers[2], outsider}, peers, leader, threshold)
	c.Assert(err, ErrorMatches, "leader returned ineligible peer .*")
	// the leader must be part of the party it formed
	err = validateLeaderPartyList([]peer.ID{peers[1], peers[2], peers[3]}, peers, leader, threshold)
	c.Assert(err, ErrorMatches, "leader is not in the party list it returned")
	// an empty response must be rejected
	err = validateLeaderPartyList(nil, peers, leader, threshold)
	c.Assert(err, ErrorMatches, "leader returned 0 peers, need at least 3")
}
