package mayachain

import (
	"errors"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

type ManagersTestSuite struct{}

var _ = Suite(&ManagersTestSuite{})

func (ManagersTestSuite) TestManagers(c *C) {
	_, mgr := setupManagerForTest(c)
	ver := semver.MustParse("0.0.1")

	gasMgr, err := GetGasManager(ver, mgr.Keeper())
	c.Assert(gasMgr, IsNil)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, errInvalidVersion), Equals, true)

	eventMgr, err := GetEventManager(ver)
	c.Assert(eventMgr, IsNil)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, errInvalidVersion), Equals, true)

	txOutStore, err := GetTxOutStore(ver, mgr.Keeper(), mgr.EventMgr(), gasMgr)
	c.Assert(txOutStore, IsNil)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, errInvalidVersion), Equals, true)

	vaultMgr, err := GetNetworkManager(ver, mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(vaultMgr, IsNil)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, errInvalidVersion), Equals, true)

	validatorManager, err := GetValidatorManager(ver, mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(validatorManager, IsNil)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, errInvalidVersion), Equals, true)

	observerMgr, err := GetObserverManager(ver)
	c.Assert(observerMgr, IsNil)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, errInvalidVersion), Equals, true)

	swapQueue, err := GetSwapQueue(ver, mgr.Keeper())
	c.Assert(swapQueue, IsNil)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, errInvalidVersion), Equals, true)

	swapper, err := GetSwapper(ver)
	c.Assert(swapper, IsNil)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, errInvalidVersion), Equals, true)

	slasher, err := GetSlasher(ver, mgr.Keeper(), mgr.EventMgr())
	c.Assert(slasher, IsNil)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, errInvalidVersion), Equals, true)

	yggMgr, err := GetYggManager(ver, mgr.Keeper())
	c.Assert(yggMgr, IsNil)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, errInvalidVersion), Equals, true)
}

func (ManagersTestSuite) TestAffiliateCollectorManagerVersionBoundary(c *C) {
	_, mgr := setupManagerForTest(c)
	for _, tc := range []struct {
		version string
		queue   SwapQueue
		swapper Swapper
	}{
		{"1.132.9", &SwapQueueV129{}, &SwapperV128{}},
		{"1.133.0", &SwapQueueV133{}, &SwapperV128{}},
		{"1.134.0", &SwapQueueV133{}, &SwapperV128{}},
		{"1.134.9", &SwapQueueV133{}, &SwapperV128{}},
		{"1.135.0", &SwapQueueVCUR{}, &SwapperV135{}},
		{"1.136.0", &SwapQueueV136{}, &SwapperVCUR{}},
	} {
		version := semver.MustParse(tc.version)
		queue, err := GetSwapQueue(version, mgr.Keeper())
		c.Assert(err, IsNil)
		c.Check(queue, FitsTypeOf, tc.queue, Commentf("version %s", version))
		swapper, err := GetSwapper(version)
		c.Assert(err, IsNil)
		c.Check(swapper, FitsTypeOf, tc.swapper, Commentf("version %s", version))
	}
}

func (ManagersTestSuite) TestBeginBlockSetsNetworkVersion(c *C) {
	// setupManagerForTest runs the first BeginBlock (version change path)
	ctx, mgr := setupManagerForTest(c)
	current := mgr.GetVersion()
	nv, ok := common.NetworkVersion()
	c.Assert(ok, Equals, true)
	c.Check(nv.String(), Equals, current.String())

	// unchanged network version (early-return path) still republishes it
	common.SetNetworkVersion(semver.MustParse("0.0.1"))
	c.Assert(mgr.BeginBlock(ctx), IsNil)
	nv, ok = common.NetworkVersion()
	c.Assert(ok, Equals, true)
	c.Check(nv.String(), Equals, current.String())

	// network version follows the lowest active node version
	na := GetRandomValidatorNode(NodeActive)
	na.Version = "1.135.0"
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	c.Assert(mgr.BeginBlock(ctx), IsNil)
	c.Check(mgr.GetVersion().String(), Equals, "1.135.0")
	nv, _ = common.NetworkVersion()
	c.Check(nv.String(), Equals, "1.135.0")

	na.Version = "1.136.0"
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	c.Assert(mgr.BeginBlock(ctx), IsNil)
	c.Check(mgr.GetVersion().String(), Equals, "1.136.0")
	nv, _ = common.NetworkVersion()
	c.Check(nv.String(), Equals, "1.136.0")
}
