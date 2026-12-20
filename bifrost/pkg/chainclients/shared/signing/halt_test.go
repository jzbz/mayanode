package signing

import (
	"errors"
	"testing"

	"github.com/rs/zerolog"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

func TestPackage(t *testing.T) { TestingT(t) }

type HaltSuite struct{}

var _ = Suite(&HaltSuite{})

type mimirStub struct {
	values map[string]int64
	fail   map[string]bool
}

func (m mimirStub) GetMimir(key string) (int64, error) {
	if m.fail[key] {
		return 0, errors.New("unavailable")
	}
	return m.values[key], nil
}

func (s *HaltSuite) TestChainHaltKey(c *C) {
	c.Check(ChainHaltKey(common.ETHChain), Equals, "HALTSIGNINGETH")
	c.Check(ChainHaltKey(common.ARBChain), Equals, "HALTSIGNINGARB")
}

func (s *HaltSuite) TestCheckSigningHalt(c *C) {
	halted, global, err := CheckSigningHalt(mimirStub{}, common.ETHChain)
	c.Assert(err, IsNil)
	c.Check(halted, Equals, false)
	c.Check(global, Equals, false)

	halted, global, err = CheckSigningHalt(mimirStub{values: map[string]int64{"HALTSIGNING": 1}}, common.ETHChain)
	c.Assert(err, IsNil)
	c.Check(halted, Equals, true)
	c.Check(global, Equals, true)

	halted, global, err = CheckSigningHalt(mimirStub{values: map[string]int64{"HALTSIGNINGARB": 5}}, common.ARBChain)
	c.Assert(err, IsNil)
	c.Check(halted, Equals, true)
	c.Check(global, Equals, false)

	// another chain's halt does not apply
	halted, _, err = CheckSigningHalt(mimirStub{values: map[string]int64{"HALTSIGNINGARB": 5}}, common.ETHChain)
	c.Assert(err, IsNil)
	c.Check(halted, Equals, false)

	// zero / negative values do not halt
	halted, _, err = CheckSigningHalt(mimirStub{values: map[string]int64{"HALTSIGNING": -1, "HALTSIGNINGETH": 0}}, common.ETHChain)
	c.Assert(err, IsNil)
	c.Check(halted, Equals, false)

	_, _, err = CheckSigningHalt(mimirStub{fail: map[string]bool{"HALTSIGNING": true}}, common.ETHChain)
	c.Check(err, NotNil)
	_, _, err = CheckSigningHalt(mimirStub{fail: map[string]bool{"HALTSIGNINGETH": true}}, common.ETHChain)
	c.Check(err, NotNil)
}

func (s *HaltSuite) TestIsSigningHaltedFailsClosed(c *C) {
	log := zerolog.Nop()
	c.Check(IsSigningHalted(mimirStub{}, common.ETHChain, log), Equals, false)
	c.Check(IsSigningHalted(mimirStub{values: map[string]int64{"HALTSIGNINGETH": 1}}, common.ETHChain, log), Equals, true)
	c.Check(IsSigningHalted(mimirStub{fail: map[string]bool{"HALTSIGNINGETH": true}}, common.ETHChain, log), Equals, true)
}
