package zcash

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// nu7ScheduleServer serves a zebra node at tip whose schedule activates NU7
// (0x77190ad9) at nu7Height; schedErr makes getblockchaininfo fail.
func nu7ScheduleServer(c *C, tip *int64, nu7Height int64, schedErr *bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		var rpcReq struct {
			Method string `json:"method"`
		}
		c.Assert(json.NewDecoder(req.Body).Decode(&rpcReq), IsNil)
		var body string
		switch rpcReq.Method {
		case "getblockcount":
			body = `{"result":` + jsonInt(*tip) + `,"error":null,"id":1}`
		case "getrawmempool":
			body = `{"result":[],"error":null,"id":1}`
		case "getaddressutxos":
			body = `{"result":[{"txid":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","outputIndex":0,"script":"76a91422db56f1d0f603ca56d85c2cb7b65d18c2802d1488ac","satoshis":250000,"height":900}],"error":null,"id":1}`
		case "getblockchaininfo":
			if *schedErr {
				body = `{"result":null,"error":{"code":-28,"message":"loading"},"id":1}`
			} else {
				body = `{"result":{"blocks":` + jsonInt(*tip) + `,"upgrades":{` +
					`"c8e71055":{"name":"NU6","activationheight":3,"status":"active"},` +
					`"37a5165b":{"name":"NU6.3","activationheight":6,"status":"active"},` +
					`"77190ad9":{"name":"NU7","activationheight":` + jsonInt(nu7Height) + `,"status":"pending"}},` +
					`"consensus":{"chaintip":"37a5165b","nextblock":"37a5165b"}},"error":null,"id":1}`
			}
		default:
			c.Fatalf("unexpected rpc method: %s", rpcReq.Method)
		}
		_, err := rw.Write([]byte(body))
		c.Assert(err, IsNil)
	}))
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func nu7TestTxOut(s *ZcashSuite) stypes.TxOutItem {
	return stypes.TxOutItem{
		Chain:       common.ZECChain,
		VaultPubKey: s.client.nodePubKey,
		ToAddress:   types2.GetRandomZECAddress(),
		Coins:       common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(100))},
		MaxGas:      common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(50000))},
		Memo:        "=:c",
	}
}

// The branch is taken from the node for the tx's target height and recorded in
// the checkpoint; a tip that has since crossed NU7 does not change it, and the
// checkpoint is then reported stale instead of being re-signed under NU6.3.
func (s *ZcashSuite) TestNU7BranchRecordedAcrossBoundary(c *C) {
	tip, schedErr := int64(1000), false
	srv := nu7ScheduleServer(c, &tip, 1003, &schedErr)
	defer srv.Close()
	defer s.withRPCClientFromServer(c, srv)()

	ptx, checkpoint, err := s.client.buildPtx(nu7TestTxOut(s), 4)
	c.Assert(err, IsNil)
	c.Assert(ptx.Height, Equals, uint32(1001))
	c.Assert(ptx.BranchId, Equals, nu63Branch)

	var saved zec.PartialTx
	c.Assert(json.Unmarshal(checkpoint, &saved), IsNil)
	c.Assert(saved.BranchId, Equals, nu63Branch)

	// Rebuilding the checkpoint after the tip crossed NU7 signs the same digest.
	tip = 1010
	vault, err := s.client.nodePubKey.Bytes()
	c.Assert(err, IsNil)
	rebuilt, err := zec.BuildPtxChecked(vault, saved, s.client.getChainCfg().Net)
	c.Assert(err, IsNil)
	c.Assert(rebuilt.Txid, DeepEquals, ptx.Txid)
	c.Assert(rebuilt.Sighashes, DeepEquals, ptx.Sighashes)

	// ...and the NU6.3-signed checkpoint is stale once the next block is NU7.
	stale, err := s.client.checkpointBranchStale(saved, tip)
	c.Assert(err, IsNil)
	c.Assert(stale, Equals, true)

	// Before the boundary it is not.
	stale, err = s.client.checkpointBranchStale(saved, 1001)
	c.Assert(err, IsNil)
	c.Assert(stale, Equals, false)
}

// A tx targeting a post-NU7 height signs under 0x77190ad9, so its digest
// differs from the same tx under NU6.3.
func (s *ZcashSuite) TestNU7SighashDiffersFromNU63(c *C) {
	tip, schedErr := int64(1005), false
	srv := nu7ScheduleServer(c, &tip, 1003, &schedErr)
	defer srv.Close()
	defer s.withRPCClientFromServer(c, srv)()

	ptx, _, err := s.client.buildPtx(nu7TestTxOut(s), 4)
	c.Assert(err, IsNil)
	c.Assert(ptx.BranchId, Equals, nu7Branch)

	vault, err := s.client.nodePubKey.Bytes()
	c.Assert(err, IsNil)
	asNU63 := ptx
	asNU63.BranchId = nu63Branch
	asNU63.Txid, asNU63.Sighashes = nil, nil
	nu63, err := zec.BuildPtxChecked(vault, asNU63, s.client.getChainCfg().Net)
	c.Assert(err, IsNil)
	c.Assert(nu63.Txid, Not(DeepEquals), ptx.Txid)
	c.Assert(nu63.Sighashes, Not(DeepEquals), ptx.Sighashes)
}

// NU8 (ZIP 280, 0x42e13092) is a branch the linked library knows: a ptx the
// node schedules under NU8 builds, and its digests commit to the NU8 id.
func (s *ZcashSuite) TestNU8BranchBuilds(c *C) {
	tip, schedErr := int64(1005), false
	srv := nu7ScheduleServer(c, &tip, 1003, &schedErr)
	defer srv.Close()
	defer s.withRPCClientFromServer(c, srv)()

	ptx, _, err := s.client.buildPtx(nu7TestTxOut(s), 4)
	c.Assert(err, IsNil)
	c.Assert(ptx.BranchId, Equals, nu7Branch)

	vault, err := s.client.nodePubKey.Bytes()
	c.Assert(err, IsNil)
	asNU8 := ptx
	asNU8.BranchId = zecBranchNU8
	asNU8.Txid, asNU8.Sighashes = nil, nil
	nu8, err := zec.BuildPtxChecked(vault, asNU8, s.client.getChainCfg().Net)
	c.Assert(err, IsNil)
	c.Assert(nu8.Txid, Not(DeepEquals), ptx.Txid)
	c.Assert(nu8.Sighashes, Not(DeepEquals), ptx.Sighashes)
}

// A branch id the library does not know is refused rather than signed under
// another branch.
func (s *ZcashSuite) TestUnknownBranchFailsClosed(c *C) {
	tip, schedErr := int64(1005), false
	srv := nu7ScheduleServer(c, &tip, 1003, &schedErr)
	defer srv.Close()
	defer s.withRPCClientFromServer(c, srv)()

	ptx, _, err := s.client.buildPtx(nu7TestTxOut(s), 4)
	c.Assert(err, IsNil)
	vault, err := s.client.nodePubKey.Bytes()
	c.Assert(err, IsNil)
	ptx.BranchId = 0xdeadbeef
	ptx.Txid, ptx.Sighashes = nil, nil
	_, err = zec.BuildPtxChecked(vault, ptx, s.client.getChainCfg().Net)
	c.Assert(err, ErrorMatches, ".*unsupported consensus branch id.*")
}

// Without a schedule from zebra nothing is built or signed.
func (s *ZcashSuite) TestZebraUnavailableFailsClosed(c *C) {
	tip, schedErr := int64(1000), true
	srv := nu7ScheduleServer(c, &tip, 1003, &schedErr)
	defer srv.Close()
	defer s.withRPCClientFromServer(c, srv)()

	_, _, err := s.client.buildPtx(nu7TestTxOut(s), 4)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "upgrade schedule"), Equals, true)

	_, err = s.client.checkpointBranchStale(zec.PartialTx{Height: 1001, BranchId: nu63Branch}, tip)
	c.Assert(err, NotNil)
}

// Incident shape: bifrost <= 1.135.3 wrote checkpoints without a branch id and
// signed them under NU6.3 even for target heights past NU7. Such a checkpoint
// must rebuild to the same NU6.3 tx (so it still matches its reservation) and
// be reported branch-stale, never be re-signed under 0x77190ad9.
func (s *ZcashSuite) TestLegacyCheckpointPastNU7IsBranchStale(c *C) {
	tip, schedErr := int64(1004), false
	srv := nu7ScheduleServer(c, &tip, 1003, &schedErr)
	defer srv.Close()
	defer s.withRPCClientFromServer(c, srv)()

	ptx, _, err := s.client.buildPtx(nu7TestTxOut(s), 4)
	c.Assert(err, IsNil)
	c.Assert(ptx.Height, Equals, uint32(1005))
	c.Assert(ptx.BranchId, Equals, nu7Branch)

	vault, err := s.client.nodePubKey.Bytes()
	c.Assert(err, IsNil)
	// What the 1.135.3 signer built for this target height: NU6.3.
	legacy := ptx
	legacy.BranchId = nu63Branch
	legacy.Txid, legacy.Sighashes = nil, nil
	original, err := zec.BuildPtxChecked(vault, legacy, s.client.getChainCfg().Net)
	c.Assert(err, IsNil)

	// Its checkpoint carries no branch id; it resolves to the branch it was
	// signed under and rebuilds the same tx.
	branch, err := s.client.legacyCheckpointBranch(legacy.Height)
	c.Assert(err, IsNil)
	c.Assert(branch, Equals, nu63Branch)
	legacy.BranchId = branch
	rebuilt, err := zec.BuildPtxChecked(vault, legacy, s.client.getChainCfg().Net)
	c.Assert(err, IsNil)
	c.Assert(rebuilt.Txid, DeepEquals, original.Txid)
	c.Assert(rebuilt.Txid, Not(DeepEquals), ptx.Txid)

	tip = 1010
	stale, err := s.client.checkpointBranchStale(zec.PartialTx{Height: 1005}, tip)
	c.Assert(err, IsNil)
	c.Assert(stale, Equals, true)
	stale, err = s.client.checkpointBranchStale(rebuilt, tip)
	c.Assert(err, IsNil)
	c.Assert(stale, Equals, true)
	c.Assert(s.client.checkPartialTxValidity(rebuilt, tip), ErrorMatches, ".*retired consensus branch.*")

	// A fresh attempt signed by this version under NU7 is live.
	stale, err = s.client.checkpointBranchStale(ptx, tip)
	c.Assert(err, IsNil)
	c.Assert(stale, Equals, false)
}

func (s *ZcashSuite) TestZip2009FreshPayoutUsesCommittedVersionAndEnforcesMaxGas(c *C) {
	s.setNetVersion("1.136.0")
	originalBridge := s.client.bridge
	bridge := &inputSelectionVersionBridge{
		outboundHeightBridge: &outboundHeightBridge{MayachainBridge: originalBridge, sharedHeight: 3_590_000},
		version:              semver.MustParse("1.135.4"),
	}
	s.client.bridge = bridge
	defer func() { s.client.bridge = originalBridge }()

	tip, scheduleErr := int64(3_590_001), false
	srv := nu7ScheduleServer(c, &tip, 3_543_405, &scheduleErr)
	defer srv.Close()
	defer s.withRPCClientFromServer(c, srv)()

	tx := nu7TestTxOut(s)
	tx.Coins[0].Amount = cosmos.NewUint(100_000)
	original, seed, err := s.client.buildPtx(tx, 4)
	c.Assert(err, IsNil)
	c.Assert(original.Fee, Equals, uint64(15_000))
	var saved zec.PartialTx
	c.Assert(json.Unmarshal(seed, &saved), IsNil)
	c.Assert(saved.Fee, Equals, original.Fee)
	s.client.cleanupPendingReservation(tx)

	bridge.version = semver.MustParse("1.136.0")
	tx.MaxGas[0].Amount = cosmos.NewUint(2_999)
	_, checkpoint, observation, err := s.client.SignTx(tx, 4)
	c.Assert(err, ErrorMatches, ".*ZIP 2009 fee 3000 exceeds MaxGas 2999.*")
	c.Assert(checkpoint, IsNil)
	c.Assert(observation, IsNil)
	_, reserved, err := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
	c.Assert(err, IsNil)
	c.Assert(reserved, HasLen, 0)

	// A fee allowance equal to the requirement funds the payout and its change.
	tx.MaxGas[0].Amount = cosmos.NewUint(3_000)
	current, seed, err := s.client.buildPtx(tx, 4)
	c.Assert(err, IsNil)
	c.Assert(current.Fee, Equals, uint64(3_000))
	c.Assert(current.Outputs, HasLen, 2)
	c.Assert(current.Outputs[0].Amount, Equals, uint64(100_000))
	c.Assert(current.Outputs[1].Amount, Equals, uint64(147_000))
	c.Assert(current.Txid, Not(DeepEquals), original.Txid)
	c.Assert(json.Unmarshal(seed, &saved), IsNil)
	c.Assert(saved.Fee, Equals, current.Fee)
	s.client.cleanupPendingReservation(tx)
}
