package common

import (
	"sync"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"
)

type ChainActivationSuite struct{}

var _ = Suite(&ChainActivationSuite{})

// resetChainActivation restores the process-wide defaults (enforcement off,
// no network version) so other tests in this package are not affected.
func resetChainActivation() {
	chainActivationEnforced.Store(false)
	networkVersion.Store(nil)
}

func (s *ChainActivationSuite) SetUpTest(c *C) {
	resetChainActivation()
}

func (s *ChainActivationSuite) TearDownTest(c *C) {
	resetChainActivation()
}

func (s *ChainActivationSuite) TestActivationTable(c *C) {
	v136 := semver.MustParse("1.136.0")
	for _, chain := range []Chain{"BSC", "BCH", "SOL", "TRON"} {
		v, ok := ChainActivationVersion(chain)
		c.Check(ok, Equals, true, Commentf("%s", chain))
		c.Check(v.Equals(v136), Equals, true, Commentf("%s", chain))
	}
	// Case-insensitive like Chain.Equals, so a lower-case chain cannot bypass it.
	v, ok := ChainActivationVersion(Chain("bsc"))
	c.Check(ok, Equals, true)
	c.Check(v.Equals(v136), Equals, true)

	v137 := semver.MustParse("1.137.0")
	v, ok = ChainActivationVersion(DCRChain)
	c.Check(ok, Equals, true)
	c.Check(v.Equals(v137), Equals, true)
	v, ok = ChainActivationVersion(Chain("dcr"))
	c.Check(ok, Equals, true)
	c.Check(v.Equals(v137), Equals, true)

	// Chains already live, and unknown chains, are not subject to activation.
	for _, chain := range append(Chains{EmptyChain, Chain("ZZZ")}, AllChains...) {
		if chain.Equals(BSCChain) || chain.Equals(BCHChain) || chain.Equals(TRONChain) || chain.Equals(SOLChain) || chain.Equals(DCRChain) {
			continue // gated by chainActivationVersions
		}
		_, ok = ChainActivationVersion(chain)
		c.Check(ok, Equals, false, Commentf("%s", chain))
	}
}

func (s *ChainActivationSuite) TestChainActivationVersionReturnsCopy(c *C) {
	v, ok := ChainActivationVersion("BSC")
	c.Assert(ok, Equals, true)
	v.Minor = 1
	v.Pre = []semver.PRVersion{{VersionStr: "x"}}
	again, _ := ChainActivationVersion("BSC")
	c.Check(again.String(), Equals, "1.136.0")
}

func (s *ChainActivationSuite) TestIsActivated(c *C) {
	type step struct {
		enforce bool
		version string // "" = never set
		chain   Chain
		active  bool
	}
	steps := []step{
		// enforcement off: everything is active, whatever the version
		{false, "", "BSC", true},
		{false, "1.135.0", "BSC", true},
		{false, "1.135.0", "TRON", true},
		{false, "1.136.0", "SOL", true},
		{false, "", "ZZZ", true},
		// enforcement on, version never set: gated chains fail closed
		{true, "", "BSC", false},
		{true, "", "BCH", false},
		{true, "", "SOL", false},
		{true, "", "TRON", false},
		{true, "", "bsc", false},
		// ... chains not in the table stay active
		{true, "", "BTC", true},
		{true, "", "ETH", true},
		{true, "", "MAYA", true},
		{true, "", "ZZZ", true},
		{true, "", EmptyChain, true},
		// enforcement on, below the activation version
		{true, "1.135.0", "BSC", false},
		{true, "1.135.9", "BCH", false},
		{true, "1.136.0-rc1", "SOL", false},
		{true, "1.0.0", "TRON", false},
		{true, "1.135.0", "Tron", false},
		{true, "1.135.0", "ARB", true},
		{true, "1.135.0", "ZEC", true},
		// at and above the activation version
		{true, "1.136.0", "BSC", true},
		{true, "1.136.0", "BCH", true},
		{true, "1.136.1", "SOL", true},
		{true, "1.137.0", "TRON", true},
		{true, "1.999.0", "BSC", true},
		{true, "2.0.0", "bch", true},
		{true, "1.136.0", "ZZZ", true},
	}
	for i, st := range steps {
		resetChainActivation()
		if st.enforce {
			EnableChainActivation()
		}
		if st.version != "" {
			SetNetworkVersion(semver.MustParse(st.version))
		}
		c.Check(st.chain.IsActivated(), Equals, st.active,
			Commentf("step %d: enforce=%v version=%q chain=%s", i, st.enforce, st.version, st.chain))
	}
}

func (s *ChainActivationSuite) TestNetworkVersion(c *C) {
	_, ok := NetworkVersion()
	c.Check(ok, Equals, false)

	in := semver.MustParse("1.136.0-rc.1+build.5")
	SetNetworkVersion(in)
	// mutating the caller's value must not change the stored version
	in.Pre[0] = semver.PRVersion{VersionStr: "zzz"}
	in.Build[0] = "zzz"
	in.Minor = 1

	out, ok := NetworkVersion()
	c.Assert(ok, Equals, true)
	c.Check(out.String(), Equals, "1.136.0-rc.1+build.5")
	// mutating the returned value must not change the stored version either
	out.Pre[0] = semver.PRVersion{VersionStr: "yyy"}
	again, _ := NetworkVersion()
	c.Check(again.String(), Equals, "1.136.0-rc.1+build.5")

	// the version follows BeginBlock, including a lower value
	SetNetworkVersion(semver.MustParse("1.135.0"))
	out, _ = NetworkVersion()
	c.Check(out.String(), Equals, "1.135.0")
}

func (s *ChainActivationSuite) TestEnforcementTransitions(c *C) {
	EnableChainActivation()
	chain := Chain("BSC")
	c.Check(chain.IsActivated(), Equals, false)
	SetNetworkVersion(semver.MustParse("1.135.0"))
	c.Check(chain.IsActivated(), Equals, false)
	SetNetworkVersion(semver.MustParse("1.136.0"))
	c.Check(chain.IsActivated(), Equals, true)
	// EnableChainActivation is idempotent
	EnableChainActivation()
	c.Check(chain.IsActivated(), Equals, true)
	SetNetworkVersion(semver.MustParse("1.135.0"))
	c.Check(chain.IsActivated(), Equals, false)
}

// TestConcurrentAccess exercises the readers against concurrent writers; it is
// meant to be run with -race.
func (s *ChainActivationSuite) TestConcurrentAccess(c *C) {
	versions := []semver.Version{
		semver.MustParse("1.135.0"),
		semver.MustParse("1.136.0"),
		semver.MustParse("1.136.0-rc.1+build.5"),
	}
	const workers = 8
	const iterations = 2000
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		EnableChainActivation()
	}()
	for w := 0; w < workers; w++ {
		wg.Add(2)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				SetNetworkVersion(versions[(w+i)%len(versions)])
			}
		}(w)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				_ = Chain("BSC").IsActivated()
				_ = Chain("BTC").IsActivated()
				if v, ok := NetworkVersion(); ok {
					_ = v.String()
				}
				_, _ = ChainActivationVersion("SOL")
			}
		}()
	}
	wg.Wait()

	// once the writers are done the last value wins and is consistent
	SetNetworkVersion(semver.MustParse("1.136.0"))
	c.Check(Chain("BSC").IsActivated(), Equals, true)
	SetNetworkVersion(semver.MustParse("1.135.0"))
	c.Check(Chain("BSC").IsActivated(), Equals, false)
}

func (s *ChainActivationSuite) TestSetChainActivationForTesting(c *C) {
	v135 := semver.MustParse("1.135.0")
	restore := SetChainActivationForTesting(true, &v135)
	c.Check(Chain("TRON").IsActivated(), Equals, false)
	v136 := semver.MustParse("1.136.0")
	inner := SetChainActivationForTesting(true, &v136)
	c.Check(Chain("TRON").IsActivated(), Equals, true)
	inner()
	c.Check(Chain("TRON").IsActivated(), Equals, false)
	restore()
	c.Check(chainActivationEnforced.Load(), Equals, false)
	_, ok := NetworkVersion()
	c.Check(ok, Equals, false)
	c.Check(Chain("TRON").IsActivated(), Equals, true)
}
