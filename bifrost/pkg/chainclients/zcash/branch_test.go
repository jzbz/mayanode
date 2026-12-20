package zcash

import (
	"encoding/json"
	"errors"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
)

// regtestBlockchainInfoResponse mirrors zebra's regtest upgrade schedule
// (chain/zec/src/network.rs): NU5..NU6.3 at heights 2..6.
const regtestBlockchainInfoResponse = `{"result":{"blocks":186,"upgrades":{
"5ba81b19":{"name":"Overwinter","activationheight":1,"status":"active"},
"76b809bb":{"name":"Sapling","activationheight":1,"status":"active"},
"2bb40e60":{"name":"Blossom","activationheight":1,"status":"active"},
"f5b9230b":{"name":"Heartwood","activationheight":1,"status":"active"},
"e9ff75a6":{"name":"Canopy","activationheight":1,"status":"active"},
"c2d6d0b4":{"name":"NU5","activationheight":2,"status":"active"},
"c8e71055":{"name":"NU6","activationheight":3,"status":"active"},
"4dec4df0":{"name":"NU6.1","activationheight":4,"status":"active"},
"5437f330":{"name":"NU6.2","activationheight":5,"status":"active"},
"37a5165b":{"name":"NU6.3","activationheight":6,"status":"active"}},
"consensus":{"chaintip":"37a5165b","nextblock":"37a5165b"}},"error":null,"id":1}`

const (
	nu63Branch = uint32(0x37a5165b)
	nu7Branch  = uint32(0x77190ad9)
)

type BranchSuite struct{}

var _ = Suite(&BranchSuite{})

func nu7Schedule(activation int64) *rpc.BlockchainInfo {
	return &rpc.BlockchainInfo{
		Upgrades: map[string]rpc.NetworkUpgradeInfo{
			"c8e71055": {Name: "NU6", ActivationHeight: 2_726_400, Status: "active"},
			"37a5165b": {Name: "NU6.3", ActivationHeight: 3_428_143, Status: "active"},
			"77190ad9": {Name: "NU7", ActivationHeight: activation, Status: "pending"},
		},
		Consensus: rpc.ConsensusBranchInfo{ChainTip: "37a5165b", NextBlock: "37a5165b"},
	}
}

func (s *BranchSuite) TestBranchAroundNU7(c *C) {
	const nu7 = 3_500_000
	info := nu7Schedule(nu7)

	branch, err := branchIDFromSchedule(info, nu7-1)
	c.Assert(err, IsNil)
	c.Assert(branch, Equals, nu63Branch)

	branch, err = branchIDFromSchedule(info, nu7)
	c.Assert(err, IsNil)
	c.Assert(branch, Equals, nu7Branch)

	branch, err = branchIDFromSchedule(info, nu7+100)
	c.Assert(err, IsNil)
	c.Assert(branch, Equals, nu7Branch)
}

func (s *BranchSuite) TestBranchKeysOnTargetHeightNotTip(c *C) {
	// The branch follows the height passed in, whatever the node's tip is:
	// the tip reports NU7 but a target height before activation stays NU6.3.
	info := nu7Schedule(3_500_000)
	info.Consensus = rpc.ConsensusBranchInfo{ChainTip: "77190ad9", NextBlock: "77190ad9"}
	branch, err := branchIDFromSchedule(info, 3_499_999)
	c.Assert(err, IsNil)
	c.Assert(branch, Equals, nu63Branch)
}

func (s *BranchSuite) TestSharedActivationHeight(c *C) {
	info := &rpc.BlockchainInfo{
		Upgrades: map[string]rpc.NetworkUpgradeInfo{
			"37a5165b": {Name: "NU6.3", ActivationHeight: 100},
			"77190ad9": {Name: "NU7", ActivationHeight: 100},
		},
		Consensus: rpc.ConsensusBranchInfo{ChainTip: "37a5165b", NextBlock: "77190ad9"},
	}
	branch, err := branchIDFromSchedule(info, 150)
	c.Assert(err, IsNil)
	c.Assert(branch, Equals, nu7Branch)

	// Node names neither of the tied upgrades: refuse rather than guess.
	info.Consensus = rpc.ConsensusBranchInfo{ChainTip: "c8e71055", NextBlock: "c8e71055"}
	_, err = branchIDFromSchedule(info, 150)
	c.Assert(errors.Is(err, errNoZcashBranch), Equals, true)

	// Nextblock takes precedence over chaintip when both name a tied upgrade.
	info.Upgrades["c8e71055"] = rpc.NetworkUpgradeInfo{Name: "NU6", ActivationHeight: 100}
	info.Consensus = rpc.ConsensusBranchInfo{ChainTip: "c8e71055", NextBlock: "77190ad9"}
	branch, err = branchIDFromSchedule(info, 150)
	c.Assert(err, IsNil)
	c.Assert(branch, Equals, nu7Branch)
}

func (s *BranchSuite) TestScheduleRejectsBadInput(c *C) {
	_, err := branchIDFromSchedule(nil, 10)
	c.Assert(errors.Is(err, errNoZcashBranch), Equals, true)

	_, err = branchIDFromSchedule(&rpc.BlockchainInfo{}, 10)
	c.Assert(errors.Is(err, errNoZcashBranch), Equals, true)

	// No upgrade active yet at this height.
	_, err = branchIDFromSchedule(nu7Schedule(3_500_000), 1)
	c.Assert(errors.Is(err, errNoZcashBranch), Equals, true)

	bad := nu7Schedule(3_500_000)
	bad.Upgrades["zz"] = rpc.NetworkUpgradeInfo{ActivationHeight: 1}
	_, err = branchIDFromSchedule(bad, 3_600_000)
	c.Assert(err, NotNil)

	zero := nu7Schedule(3_500_000)
	zero.Upgrades["00000000"] = rpc.NetworkUpgradeInfo{ActivationHeight: 1}
	_, err = branchIDFromSchedule(zero, 3_600_000)
	c.Assert(err, NotNil)
}

func (s *BranchSuite) TestBranchActiveAtOrBefore(c *C) {
	info := nu7Schedule(3_500_000)
	active, err := branchActiveAtOrBefore(info, nu63Branch, 3_499_999)
	c.Assert(err, IsNil)
	c.Assert(active, Equals, true)
	active, err = branchActiveAtOrBefore(info, nu7Branch, 3_499_999)
	c.Assert(err, IsNil)
	c.Assert(active, Equals, false)
	active, err = branchActiveAtOrBefore(info, nu7Branch, 3_500_000)
	c.Assert(err, IsNil)
	c.Assert(active, Equals, true)
	active, err = branchActiveAtOrBefore(info, 0xdeadbeef, 4_000_000)
	c.Assert(err, IsNil)
	c.Assert(active, Equals, false)
}

// mainnetNU7BlockchainInfo is the getblockchaininfo shape zebra 7.0.0 reports
// on mainnet after NU7: NU6.3 at 3428143, NU7 at 3543405, tip on 0x77190ad9.
const mainnetNU7BlockchainInfo = `{"blocks":3543500,"upgrades":{
"5ba81b19":{"name":"Overwinter","activationheight":347500,"status":"active"},
"76b809bb":{"name":"Sapling","activationheight":419200,"status":"active"},
"2bb40e60":{"name":"Blossom","activationheight":653600,"status":"active"},
"f5b9230b":{"name":"Heartwood","activationheight":903000,"status":"active"},
"e9ff75a6":{"name":"Canopy","activationheight":1046400,"status":"active"},
"c2d6d0b4":{"name":"NU5","activationheight":1687104,"status":"active"},
"c8e71055":{"name":"NU6","activationheight":2726400,"status":"active"},
"4dec4df0":{"name":"NU6.1","activationheight":3146400,"status":"active"},
"5437f330":{"name":"NU6.2","activationheight":3364600,"status":"active"},
"37a5165b":{"name":"NU6.3","activationheight":3428143,"status":"active"},
"77190ad9":{"name":"NU7","activationheight":3543405,"status":"active"}},
"consensus":{"chaintip":"77190ad9","nextblock":"77190ad9"}}`

// Mainnet NU7 boundary as reported by zebra: 3543404 is the last NU6.3 block,
// 3543405 the first NU7 block.
func (s *BranchSuite) TestMainnetNU7Boundary(c *C) {
	var info rpc.BlockchainInfo
	c.Assert(json.Unmarshal([]byte(mainnetNU7BlockchainInfo), &info), IsNil)

	branch, err := branchIDFromSchedule(&info, 3_543_404)
	c.Assert(err, IsNil)
	c.Assert(branch, Equals, uint32(0x37a5165b))

	branch, err = branchIDFromSchedule(&info, 3_543_405)
	c.Assert(err, IsNil)
	c.Assert(branch, Equals, uint32(0x77190ad9))

	active, err := branchActiveAtOrBefore(&info, nu63Branch, 3_543_500)
	c.Assert(err, IsNil)
	c.Assert(active, Equals, true)
}

// The linked library compiles mainnet NU7 at 3543405 but no NU8 height, which
// is why signing takes the branch from zebra. A legacy (pre-1.135.4)
// checkpoint was signed under the 993e39ff schedule, i.e. NU6.3, on both sides
// of 3543405, so the legacy mapping folds the compiled NU7 back to NU6.3.
func (s *BranchSuite) TestLegacyBranchStopsAtNU63(c *C) {
	compiled, err := zec.BranchIdValueForHeight(3_543_405, zec.NetworkMain)
	c.Assert(err, IsNil)
	c.Assert(compiled, Equals, uint32(0x77190ad9))
	compiled, err = zec.BranchIdValueForHeight(5_000_000, zec.NetworkMain)
	c.Assert(err, IsNil)
	c.Assert(compiled, Not(Equals), zecBranchNU8, Commentf("mainnet NU8 height is not set yet"))

	for _, h := range []uint32{3_543_404, 3_543_405, 3_600_000, 5_000_000} {
		branch, lerr := legacyBranchForHeight(h, zec.NetworkMain)
		c.Assert(lerr, IsNil)
		c.Assert(branch, Equals, nu63Branch, Commentf("height %d", h))
	}
	branch, err := legacyBranchForHeight(3_428_142, zec.NetworkMain)
	c.Assert(err, IsNil)
	c.Assert(branch, Equals, uint32(0x5437f330))
}
