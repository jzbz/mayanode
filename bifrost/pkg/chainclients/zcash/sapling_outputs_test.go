package zcash

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// saplingGateBridge answers the historical version and the
// ZECSaplingOutputsDisabled mimir the signer reads at the outbound's height.
type saplingGateBridge struct {
	*inputSelectionVersionBridge
	mimir       int64
	mimirErr    error
	mimirReads  int
	mimirHeight int64
	versionErr  error
	// The latest MAYA state: version and mimir (-1 = unset).
	latestMimir int64
	// The admin lock on the mimir, at the outbound's height and at the latest
	// height. The zero value is locked, as after the 1.135.5 admin set.
	unlocked       bool
	latestUnlocked bool
	lockErr        error
	lockReads      int
	lockHeight     int64
}

func (b *saplingGateBridge) GetAdminMimirLockAtHeight(key string, height int64) (bool, error) {
	if key != constants.MimirKeyZECSaplingOutputsDisabled {
		return false, fmt.Errorf("unexpected historical mimir admin lock read: %s", key)
	}
	b.lockReads++
	b.lockHeight = height
	return !b.unlocked, b.lockErr
}

func (b *saplingGateBridge) GetAdminMimirLock(key string) (bool, error) {
	if key != constants.MimirKeyZECSaplingOutputsDisabled {
		return false, fmt.Errorf("unexpected mimir admin lock read: %s", key)
	}
	return !b.latestUnlocked, b.lockErr
}

func (b *saplingGateBridge) GetMimir(key string) (int64, error) {
	if key == constants.MimirKeyZECSaplingOutputsDisabled {
		return b.latestMimir, nil
	}
	return b.inputSelectionVersionBridge.GetMimir(key)
}

func (b *saplingGateBridge) GetMayachainVersionAtHeight(height int64) (semver.Version, error) {
	if b.versionErr != nil {
		return semver.Version{}, b.versionErr
	}
	return b.inputSelectionVersionBridge.GetMayachainVersionAtHeight(height)
}

func (b *saplingGateBridge) GetMimirAtHeight(key string, height int64) (int64, error) {
	if key != constants.MimirKeyZECSaplingOutputsDisabled {
		return 0, fmt.Errorf("unexpected historical mimir read: %s", key)
	}
	b.mimirReads++
	b.mimirHeight = height
	return b.mimir, b.mimirErr
}

// saplingGateFixture: a vault with three confirmed inputs, an agreed ZEC
// reference of 1420 and a local tip of 1450. nu8 makes the local zebra
// schedule activate NU8 at 1400, so the target height 1421 is NU8.
func (s *ZcashSuite) saplingGateFixture(c *C, version string, nu8 bool) (*saplingGateBridge, func()) {
	return s.saplingGateFixtureWithInputs(c, version, nu8, []rpc.Utxo{
		inputSelectionUTXO(strings.Repeat("aa", 32), 1400, 0),
		inputSelectionUTXO(strings.Repeat("bb", 32), 1410, 0),
		inputSelectionUTXO(strings.Repeat("cc", 32), 1420, 0),
	})
}

// saplingGateFixtureWithInputs is saplingGateFixture with the vault's
// confirmed inputs supplied by the caller.
func (s *ZcashSuite) saplingGateFixtureWithInputs(c *C, version string, nu8 bool, inputs []rpc.Utxo) (*saplingGateBridge, func()) {
	original := s.client.bridge
	bridge := &saplingGateBridge{
		inputSelectionVersionBridge: &inputSelectionVersionBridge{
			outboundHeightBridge: &outboundHeightBridge{MayachainBridge: original, sharedHeight: 1420},
			version:              semver.MustParse(version),
		},
		mimir:       -1,
		latestMimir: -1,
	}
	s.client.bridge = bridge
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		switch method {
		case "getaddressutxos":
			return inputs, true
		case "getblockcount":
			return int64(1450), true
		case "getblockchaininfo":
			if !nu8 {
				return nil, false
			}
			return rpc.BlockchainInfo{
				Blocks: 1450,
				Upgrades: map[string]rpc.NetworkUpgradeInfo{
					"c8e71055": {Name: "NU6", ActivationHeight: 3, Status: "active"},
					"37a5165b": {Name: "NU6.3", ActivationHeight: 6, Status: "active"},
					"77190ad9": {Name: "NU7", ActivationHeight: 100, Status: "active"},
					"42e13092": {Name: "NU8", ActivationHeight: 1400, Status: "active"},
				},
				Consensus: rpc.ConsensusBranchInfo{ChainTip: "42e13092", NextBlock: "42e13092"},
			}, true
		}
		return nil, false
	})
	return bridge, func() {
		restore()
		s.client.bridge = original
	}
}

// zecGateDestinations returns, for the client network: a transparent address,
// a unified address with Sapling and transparent receivers (and that
// transparent receiver), a Sapling address and a Sapling + Orchard unified
// address without a transparent receiver.
func (s *ZcashSuite) zecGateDestinations(c *C) (transparent, ua, uaTransparent, sapling, shieldedUA string) {
	net := s.client.getChainCfg().Net
	info, err := zec.DeriveInboundShieldedInfo("letter advice cage absurd amount doctor acoustic avoid letter advice cage above", net)
	c.Assert(err, IsNil)
	transparent = types2.GetRandomZECAddress().String()
	uaTransparent = types2.GetRandomZECAddress().String()
	ua, err = zec.BuildUnifiedAddressFromComponents(zec.UnifiedAddressComponents{Transparent: &uaTransparent, Sapling: &info.SaplingReceiver}, net)
	c.Assert(err, IsNil)
	return transparent, ua, uaTransparent, info.SaplingReceiver, info.Ua
}

func (s *ZcashSuite) TestSaplingOutputsDisabledBuild(c *C) {
	net := s.client.getChainCfg().Net
	transparent, ua, uaTransparent, sapling, shieldedUA := s.zecGateDestinations(c)
	build := func(dest string) (zec.PartialTx, error) {
		tx := s.lifecycleOutbound()
		tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(1000000)))
		tx.ToAddress = common.Address(dest)
		ptx, _, err := s.client.buildPtx(tx, 1234)
		s.client.cleanupPendingReservation(tx)
		return ptx, err
	}
	reserved := func(dest string) int {
		tx := s.lifecycleOutbound()
		tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(1000000)))
		tx.ToAddress = common.Address(dest)
		_, keys, err := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
		c.Assert(err, IsNil)
		return len(keys)
	}

	for _, tc := range []struct {
		version string
		mimir   int64
		on      bool
	}{
		{"1.135.4", 1, false}, // below the gate: the mimir is not read
		{"1.135.5", -1, false},
		{"1.135.5", 0, false},
		{"1.135.5", 1, true},
		{"1.136.0", 1, true},
	} {
		bridge, restore := s.saplingGateFixture(c, tc.version, false)
		bridge.mimir = tc.mimir
		comment := Commentf("%s %d", tc.version, tc.mimir)

		// A transparent destination is the same either way: no mimir read.
		ptx, err := build(transparent)
		c.Assert(err, IsNil, comment)
		c.Check(ptx.Outputs[0].Address, Equals, transparent, comment)
		c.Check(bridge.mimirReads, Equals, 0, comment)

		// A unified address: Sapling first with the switch off, its
		// transparent receiver with it on.
		ptx, err = build(ua)
		c.Assert(err, IsNil, comment)
		if tc.on {
			c.Check(ptx.Outputs[0].Address, Equals, uaTransparent, comment)
		} else {
			c.Check(ptx.Outputs[0].Address, Equals, sapling, comment)
		}
		for _, out := range ptx.Outputs {
			c.Check(zec.IsTransparentReceiver(out.Address, net), Equals, tc.on || out.Address != sapling, comment)
		}
		if tc.version == "1.135.4" {
			c.Check(bridge.mimirReads, Equals, 0, comment)
		} else {
			c.Check(bridge.mimirReads, Equals, 1, comment)
			c.Check(bridge.mimirHeight, Equals, int64(1234), comment) // the outbound's MAYA height
		}

		// No transparent receiver: refused while the switch is on, before
		// any input is reserved.
		for _, dest := range []string{sapling, shieldedUA} {
			ptx, err = build(dest)
			if tc.on {
				c.Assert(err, NotNil, comment)
				c.Check(strings.Contains(err.Error(), "while Sapling outputs are disabled"), Equals, true, comment)
				c.Check(errors.Is(err, zec.ErrNoTransparentReceiver), Equals, true, comment)
			} else {
				c.Assert(err, IsNil, comment)
				c.Check(zec.IsTransparentReceiver(ptx.Outputs[0].Address, net), Equals, false, comment)
			}
			c.Check(reserved(dest), Equals, 0, comment)
		}
		restore()
	}
}

// A failed mimir read fails the attempt (it is retried): the parties must not
// guess and sign different bytes. So does a failed historical version read.
func (s *ZcashSuite) TestSaplingOutputsDisabledReadError(c *C) {
	_, ua, _, _, _ := s.zecGateDestinations(c)
	bridge, restore := s.saplingGateFixture(c, "1.135.5", false)
	defer restore()
	bridge.mimirErr = errors.New("historical state pruned")
	tx := s.lifecycleOutbound()
	tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(1000000)))
	tx.ToAddress = common.Address(ua)
	_, checkpoint, err := s.client.buildPtx(tx, 1234)
	c.Assert(err, ErrorMatches, ".*ZECSaplingOutputsDisabled at MAYA height 1234.*historical state pruned.*")
	c.Check(checkpoint, IsNil)
	_, keys, err := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
	c.Assert(err, IsNil)
	c.Check(keys, HasLen, 0)

	// A failed historical version read fails the attempt before the mimir is
	// read, as before.
	bridge.mimirErr, bridge.mimirReads = nil, 0
	bridge.versionErr = errors.New("version unavailable")
	_, checkpoint, err = s.client.buildPtx(tx, 1234)
	c.Assert(err, ErrorMatches, ".*historical MAYA signing version.*version unavailable.*")
	c.Check(checkpoint, IsNil)
	c.Check(bridge.mimirReads, Equals, 0)
}

// A positive mimir without the admin lock (a node vote or an admin set before
// 1.135.5) leaves the switch off, as the state machine does
// (zecSaplingOutputsSwitch): the signer keeps paying Sapling receivers while
// MAYA still accepts them, so those outbounds are not stuck. The lock is read
// at the outbound's MAYA height. A failed lock read fails the attempt.
func (s *ZcashSuite) TestSaplingOutputsDisabledNeedsAdminLock(c *C) {
	_, ua, uaTransparent, sapling, _ := s.zecGateDestinations(c)
	build := func(dest string) (zec.PartialTx, error) {
		tx := s.lifecycleOutbound()
		tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(1000000)))
		tx.ToAddress = common.Address(dest)
		ptx, _, err := s.client.buildPtx(tx, 1234)
		s.client.cleanupPendingReservation(tx)
		return ptx, err
	}

	for _, tc := range []struct {
		version  string
		unlocked bool
		on       bool
	}{
		{"1.135.5", true, false},
		{"1.135.5", false, true},
		{"1.136.0", true, false},
		{"1.136.0", false, true},
	} {
		bridge, restore := s.saplingGateFixture(c, tc.version, false)
		bridge.mimir, bridge.latestMimir = 1, 1
		bridge.unlocked, bridge.latestUnlocked = tc.unlocked, tc.unlocked
		comment := Commentf("%s unlocked=%v", tc.version, tc.unlocked)

		ptx, err := build(ua)
		c.Assert(err, IsNil, comment)
		if tc.on {
			c.Check(ptx.Outputs[0].Address, Equals, uaTransparent, comment)
		} else {
			c.Check(ptx.Outputs[0].Address, Equals, sapling, comment)
		}
		c.Check(bridge.lockReads > 0, Equals, true, comment)
		c.Check(bridge.lockHeight, Equals, int64(1234), comment)

		// A Sapling destination is refused only with the lock.
		_, err = build(sapling)
		c.Check(err != nil, Equals, tc.on, comment)
		restore()
	}

	// No lock is read while the mimir is unset.
	bridge, restore := s.saplingGateFixture(c, "1.135.5", false)
	_, err := build(ua)
	c.Assert(err, IsNil)
	c.Check(bridge.lockReads, Equals, 0)
	restore()

	// A failed lock read fails the attempt.
	bridge, restore = s.saplingGateFixture(c, "1.135.5", false)
	defer restore()
	bridge.mimir = 1
	bridge.lockErr = errors.New("historical state pruned")
	_, err = build(ua)
	c.Assert(err, ErrorMatches, ".*ZECSaplingOutputsDisabled admin lock at MAYA height 1234.*historical state pruned.*")
}

// Under the NU8 branch a shielded output is refused even with the switch off
// (ZIP 219), so no keysign is spent on a transaction the network rejects. A
// transparent payment is built as usual.
func (s *ZcashSuite) TestSaplingOutputRefusedUnderNU8(c *C) {
	transparent, ua, uaTransparent, _, _ := s.zecGateDestinations(c)
	for _, tc := range []struct {
		mimir int64
		dest  string
		want  string // "" = refused
	}{
		{-1, transparent, transparent},
		{-1, ua, ""},
		{1, ua, uaTransparent},
	} {
		bridge, restore := s.saplingGateFixture(c, "1.135.5", true)
		bridge.mimir = tc.mimir
		comment := Commentf("%d %s", tc.mimir, tc.dest[:8])
		tx := s.lifecycleOutbound()
		tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(1000000)))
		tx.ToAddress = common.Address(tc.dest)
		ptx, _, err := s.client.buildPtx(tx, 1234)
		if tc.want == "" {
			c.Assert(err, NotNil, comment)
			c.Check(strings.Contains(err.Error(), "refusing to sign a shielded ZEC output"), Equals, true, comment)
		} else {
			c.Assert(err, IsNil, comment)
			c.Check(ptx.BranchId, Equals, zecBranchNU8, comment)
			c.Check(ptx.Outputs[0].Address, Equals, tc.want, comment)
		}
		s.client.cleanupPendingReservation(tx)
		restore()
	}
}

func (s *ZcashSuite) TestCheckShieldedOutputs(c *C) {
	net := s.client.getChainCfg().Net
	transparent, ua, _, sapling, _ := s.zecGateDestinations(c)
	vault, err := s.client.nodePubKey.GetAddress(common.ZECChain)
	c.Assert(err, IsNil)
	ptx := func(branch uint32, to string) zec.PartialTx {
		return zec.PartialTx{BranchId: branch, Outputs: []zec.Output{{Address: to}, {Address: vault.String()}}}
	}
	for _, tc := range []struct {
		branch   uint32
		off      bool
		to       string
		refusesT bool
	}{
		{nu7Branch, false, sapling, false},
		{nu7Branch, true, sapling, true},
		{zecBranchNU8, false, sapling, true},
		{zecBranchNU8, false, ua, true}, // never handed to the builder, which would pay Sapling first
		{zecBranchNU8, false, transparent, false},
		{nu7Branch, true, transparent, false},
	} {
		err := checkShieldedOutputs(ptx(tc.branch, tc.to), tc.off, net)
		c.Check(err != nil, Equals, tc.refusesT, Commentf("%#x %t %s", tc.branch, tc.off, tc.to[:8]))
	}
}

// A checkpoint recorded under NU8 with a Sapling output (signed by a binary
// without the guard) is kept unsigned: it can never be mined, and is retired
// once it expires.
func (s *ZcashSuite) TestSaplingCheckpointUnderNU8NotSigned(c *C) {
	_, ua, _, sapling, _ := s.zecGateDestinations(c)
	tx := s.lifecycleOutbound()
	tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(1000000)))
	tx.ToAddress = common.Address(ua)

	// The seed as built before NU8: Sapling output.
	_, restore := s.saplingGateFixture(c, "1.135.5", false)
	ptx, _, err := s.client.buildPtx(tx, 1234)
	c.Assert(err, IsNil)
	c.Assert(ptx.Outputs[0].Address, Equals, sapling)
	s.client.cleanupPendingReservation(tx)
	restore()

	seed := ptx
	seed.BranchId = zecBranchNU8
	seed.Txid, seed.Sighashes = nil, nil
	checkpoint, err := json.Marshal(seed)
	c.Assert(err, IsNil)
	tx.Checkpoint = checkpoint

	_, restore = s.saplingGateFixture(c, "1.135.5", true)
	defer restore()
	signed, kept, observation, err := s.client.SignTx(tx, 1234)
	c.Assert(err, NotNil)
	c.Check(strings.Contains(err.Error(), "refusing to sign a shielded ZEC output"), Equals, true, Commentf("%s", err))
	c.Check(signed, IsNil)
	c.Check(observation, IsNil)
	c.Check(kept, DeepEquals, checkpoint)
}

// An outbound scheduled before the switch (mimir off at its height) is not
// built with a shielded output once the mimir is on at the latest MAYA
// height: the attempt is refused and waits for MAYAChain to reschedule it.
// A transparent payment is unaffected.
func (s *ZcashSuite) TestSaplingOutputRefusedWhenLatestMimirOn(c *C) {
	transparent, ua, _, _, _ := s.zecGateDestinations(c)
	for _, tc := range []struct {
		latest int64
		dest   string
		refuse bool
	}{
		{-1, ua, false},
		{1, ua, true},
		{1, transparent, false},
	} {
		bridge, restore := s.saplingGateFixture(c, "1.135.5", false)
		bridge.latestMimir = tc.latest
		comment := Commentf("%d %s", tc.latest, tc.dest[:8])
		tx := s.lifecycleOutbound()
		tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(1000000)))
		tx.ToAddress = common.Address(tc.dest)
		_, _, err := s.client.buildPtx(tx, 1234)
		if tc.refuse {
			c.Assert(err, NotNil, comment)
			c.Check(strings.Contains(err.Error(), "disabled at the latest MAYA height"), Equals, true, comment)
			_, keys, findErr := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
			c.Assert(findErr, IsNil)
			c.Check(keys, HasLen, 0, comment)
		} else {
			c.Assert(err, IsNil, comment)
		}
		s.client.cleanupPendingReservation(tx)
		restore()
	}
}

// A checkpointed seed with a Sapling output (signed before the switch) is not
// re-signed while the mimir is on at the outbound's height or at the latest
// MAYA height, even outside NU8.
func (s *ZcashSuite) TestSaplingCheckpointNotSignedWhenMimirOn(c *C) {
	_, ua, _, sapling, _ := s.zecGateDestinations(c)
	tx := s.lifecycleOutbound()
	tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(1000000)))
	tx.ToAddress = common.Address(ua)
	_, restore := s.saplingGateFixture(c, "1.135.5", false)
	ptx, checkpoint, err := s.client.buildPtx(tx, 1234)
	c.Assert(err, IsNil)
	c.Assert(ptx.Outputs[0].Address, Equals, sapling)
	s.client.cleanupPendingReservation(tx)
	restore()
	tx.Checkpoint = checkpoint

	for _, tc := range []struct {
		atHeight, latest int64
	}{{1, -1}, {-1, 1}} {
		bridge, restore := s.saplingGateFixture(c, "1.135.5", false)
		bridge.mimir, bridge.latestMimir = tc.atHeight, tc.latest
		_, kept, _, signErr := s.client.SignTx(tx, 1234)
		comment := Commentf("%d %d", tc.atHeight, tc.latest)
		c.Assert(signErr, NotNil, comment)
		c.Check(strings.Contains(signErr.Error(), "refusing to sign a shielded ZEC output"), Equals, true, Commentf("%d %d %s", tc.atHeight, tc.latest, signErr))
		c.Check(kept, DeepEquals, checkpoint, comment)
		restore()
	}
}

// TestHasTransparentOutput covers the Fix 2 guard helper. A ZEC vault payout
// must keep at least one transparent output, or the transparent-input observer
// cannot see it on chain and MAYA double-pays it after a reschedule.
func (s *ZcashSuite) TestHasTransparentOutput(c *C) {
	net := s.client.getChainCfg().Net
	transparent, _, _, sapling, shieldedUA := s.zecGateDestinations(c)

	// A changeless payout to a shielded recipient has no transparent output.
	for _, dest := range []string{sapling, shieldedUA} {
		ptx := zec.PartialTx{Outputs: []zec.Output{{Address: dest, Amount: 1000000}}}
		c.Check(hasTransparentOutput(ptx, net), Equals, false, Commentf("dest %s", dest))
	}

	// A transparent recipient is observable.
	c.Check(hasTransparentOutput(zec.PartialTx{Outputs: []zec.Output{{Address: transparent, Amount: 1000000}}}, net), Equals, true)
	// A shielded recipient with transparent change is observable.
	c.Check(hasTransparentOutput(zec.PartialTx{Outputs: []zec.Output{{Address: sapling, Amount: 1000000}, {Address: transparent, Amount: 500000}}}, net), Equals, true)
}

// TestPaymentInputCapReached covers the Fix 3 cap helper. An ordinary payment
// stops at the input count its MaxGas can fund at ZIP-317. Consolidation
// ignores the cap because it deliberately spends many inputs.
func (s *ZcashSuite) TestPaymentInputCapReached(c *C) {
	c.Check(paymentInputCapReached(15, 16, false), Equals, false) // below the cap: keep selecting
	c.Check(paymentInputCapReached(16, 16, false), Equals, true)  // at the cap: stop
	c.Check(paymentInputCapReached(17, 16, false), Equals, true)  // past the cap: stop
	c.Check(paymentInputCapReached(40, 16, true), Equals, false)  // consolidation ignores the cap
}

// The payment input cap follows the outbound's MaxGas: the largest input count
// whose ZIP-317 fee still fits under it, so it never refuses a payout MaxGas
// can fund and never lets the fee pass MaxGas.
func (s *ZcashSuite) TestPaymentInputCap(c *C) {
	linear := func(inputs uint64) (uint64, error) { return (inputs + 2) * zec.AddMarginalFee, nil }
	c.Check(paymentInputCap(0, linear), Equals, int64(maxUTXOsToSpend))               // no MaxGas: the constant
	c.Check(paymentInputCap(90_000, linear), Equals, int64(16))                       // (16+2)*5000 = 90000
	c.Check(paymentInputCap(89_999, linear), Equals, int64(15))                       // one zat short of 16
	c.Check(paymentInputCap(1_000, linear), Equals, int64(1))                         // never below one input
	c.Check(paymentInputCap(^uint64(0), linear), Equals, int64(maxPaymentInputsScan)) // bounded search
	failing := func(inputs uint64) (uint64, error) {
		if inputs > 4 {
			return 0, errors.New("fee domain")
		}
		return linear(inputs)
	}
	c.Check(paymentInputCap(90_000, failing), Equals, int64(4)) // a fee error stops the search

	// With the real fee function, under either fee rule, today's MaxGas (3/2
	// of the 10-input network fee) funds more than maxUTXOsToSpend inputs to
	// every receiver kind, and the cap is exactly the last count whose fee fits.
	net := s.client.getChainCfg().Net
	transparent, _, _, sapling, shieldedUA := s.zecGateDestinations(c)
	memo := "OUT:" + testOutboundTxIDHex
	for _, rule := range []zec.Zip317FeeRule{zec.Zip317Original, zec.Zip317Revision2} {
		networkFee, err := getMaxGasForInputs(maxUTXOsToSpend, rule)
		c.Assert(err, IsNil)
		maxGas := networkFee * 3 / 2
		for _, dest := range []string{transparent, sapling, shieldedUA} {
			fee := func(inputs uint64) (uint64, error) {
				return rule.CalculateOutboundFee(inputs, dest, memo, true, 1421, net)
			}
			capped := paymentInputCap(maxGas, fee)
			comment := Commentf("rule %v dest %s cap %d", rule, dest[:8], capped)
			c.Check(capped > maxUTXOsToSpend, Equals, true, comment)
			atCap, feeErr := fee(uint64(capped))
			c.Assert(feeErr, IsNil)
			pastCap, feeErr := fee(uint64(capped) + 1)
			c.Assert(feeErr, IsNil)
			c.Check(atCap <= maxGas, Equals, true, comment)
			c.Check(pastCap > maxGas, Equals, true, comment)
		}
	}
}

// A payout that needs more inputs than maxUTXOsToSpend but whose fee still
// fits under MaxGas is built, as it was before the cap, under the original
// fee rule and under ZIP 2009 (1.136.0 on regtest). One past what MaxGas can
// fund is refused at selection and reserves nothing.
func (s *ZcashSuite) TestPaymentSelectsUpToMaxGasInputs(c *C) {
	_, _, _, sapling, _ := s.zecGateDestinations(c)
	net := s.client.getChainCfg().Net
	inputs := make([]rpc.Utxo, 0, 24)
	for i := 0; i < 24; i++ {
		inputs = append(inputs, inputSelectionUTXO(fmt.Sprintf("%064x", i+1), int64(1390+i), 0))
	}
	for _, version := range []string{"1.135.5", "1.136.0"} {
		_, restore := s.saplingGateFixtureWithInputs(c, version, false, inputs)
		rule := zip317FeeRule(semver.MustParse(version), net, 1421)
		networkFee, err := getMaxGasForInputs(maxUTXOsToSpend, rule)
		c.Assert(err, IsNil)
		maxGas := networkFee * 3 / 2
		capped := paymentInputCap(maxGas, func(n uint64) (uint64, error) {
			return rule.CalculateOutboundFee(n, sapling, "OUT:"+testOutboundTxIDHex, true, 1421, net)
		})
		c.Assert(capped > maxUTXOsToSpend, Equals, true, Commentf(version))

		payout := func(needInputs int64) stypes.TxOutItem {
			tx := s.lifecycleOutbound()
			tx.ToAddress = common.Address(sapling)
			tx.MaxGas = common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(maxGas))}
			// Each input is 2000000: needInputs-1 inputs fall just short of amount + MaxGas.
			amount := uint64(needInputs-1)*2_000_000 + 1 - maxGas
			tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(amount)))
			return tx
		}
		for _, need := range []int64{maxUTXOsToSpend + 2, capped} {
			tx := payout(need)
			ptx, _, buildErr := s.client.buildPtx(tx, 1234)
			comment := Commentf("%s %d inputs", version, need)
			c.Assert(buildErr, IsNil, comment)
			c.Check(int64(len(ptx.Inputs)), Equals, need, comment)
			c.Check(ptx.Fee <= maxGas, Equals, true, comment)
			s.client.cleanupPendingReservation(tx)
		}

		tx := payout(capped + 1)
		_, checkpoint, err := s.client.buildPtx(tx, 1234)
		c.Assert(err, NotNil, Commentf(version))
		c.Check(err, ErrorMatches, fmt.Sprintf(".*capped at %d by the gas limit.*", capped))
		c.Check(checkpoint, IsNil)
		_, keys, err := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
		c.Assert(err, IsNil)
		c.Check(keys, HasLen, 0)
		restore()
	}
}

// A fresh payout to a shielded receiver whose inputs equal amount + fee
// exactly has no transparent output. It is refused while it is built, before
// a checkpoint or an input reservation exists, so the vault's other payouts
// can still spend the same inputs.
func (s *ZcashSuite) TestShieldedPayoutWithoutChangeRefusedBeforeReservation(c *C) {
	transparent, _, _, sapling, _ := s.zecGateDestinations(c)
	_, restore := s.saplingGateFixture(c, "1.135.5", false)
	defer restore()

	tx := s.lifecycleOutbound()
	tx.ToAddress = common.Address(sapling)
	fee, err := zec.CalculateZip317Fee(1, sapling, tx.Memo, true, 1421, s.client.getChainCfg().Net)
	c.Assert(err, IsNil)
	// One 2000000 input pays the amount and the fee with nothing left over.
	tx.MaxGas = common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(fee))}
	tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(2_000_000-fee)))

	signed, checkpoint, observation, err := s.client.SignTx(tx, 1234)
	c.Assert(err, NotNil)
	c.Check(err, ErrorMatches, ".*refuse to build ZEC payout to .* with no transparent output \\(1 outputs\\).*")
	c.Check(signed, IsNil)
	c.Check(observation, IsNil)
	c.Check(checkpoint, IsNil)
	_, keys, err := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
	c.Assert(err, IsNil)
	c.Check(keys, HasLen, 0)
	pending, err := s.client.temporalStorage.IsUtxoPending(formatUtxoKey(strings.Repeat("aa", 32), 0))
	c.Assert(err, IsNil)
	c.Check(pending, Equals, false)

	// Another payout of the vault selects the same oldest input.
	other := s.lifecycleOutbound()
	other.ToAddress = common.Address(transparent)
	other.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(1_000_000)))
	ptx, _, err := s.client.buildPtx(other, 1234)
	c.Assert(err, IsNil)
	c.Check(ptx.Inputs[0].Txid, Equals, strings.Repeat("aa", 32))
	s.client.cleanupPendingReservation(other)
}

// A checkpoint written by an earlier binary without the build-time guard is
// still refused by signTx when it has no transparent output.
func (s *ZcashSuite) TestShieldedCheckpointWithoutChangeNotSigned(c *C) {
	_, _, _, sapling, _ := s.zecGateDestinations(c)
	_, restore := s.saplingGateFixture(c, "1.135.5", false)
	defer restore()

	tx := s.lifecycleOutbound()
	tx.ToAddress = common.Address(sapling)
	tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(1_000_000)))
	ptx, _, err := s.client.buildPtx(tx, 1234)
	c.Assert(err, IsNil)
	c.Assert(ptx.Outputs, HasLen, 2)
	s.client.cleanupPendingReservation(tx)

	// The seed an earlier binary would have built for an exact-change payout.
	total := uint64(0)
	for _, input := range ptx.Inputs {
		total += input.Value
	}
	seed := ptx
	seed.Outputs = []zec.Output{{Address: sapling, Amount: total - ptx.Fee, Memo: tx.Memo}}
	seed.Txid, seed.Sighashes = nil, nil
	checkpoint, err := json.Marshal(seed)
	c.Assert(err, IsNil)
	tx.Checkpoint = checkpoint

	signed, kept, _, err := s.client.SignTx(tx, 1234)
	c.Assert(err, NotNil)
	c.Check(err, ErrorMatches, ".*refuse to sign ZEC vault payout with no transparent output.*")
	c.Check(signed, IsNil)
	c.Check(kept, DeepEquals, checkpoint)
	s.client.cleanupPendingReservation(tx)
}
