package pubkeymanager

import (
	"strings"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// solCaseVariant flips the case of one letter so that the result is still a
// valid 32-byte SOL address: a different account than addr.
func solCaseVariant(c *C, addr string) string {
	for i, r := range addr {
		var flipped string
		switch {
		case r >= 'a' && r <= 'z':
			flipped = addr[:i] + strings.ToUpper(string(r)) + addr[i+1:]
		case r >= 'A' && r <= 'Z':
			flipped = addr[:i] + strings.ToLower(string(r)) + addr[i+1:]
		default:
			continue
		}
		if common.IsValidSOLAddress(flipped) {
			return flipped
		}
	}
	c.Fatalf("no case variant for %s", addr)
	return ""
}

// A case variant of a SOL vault address is a different account; it must
// never match the vault (S17).
func (s *PubKeyMgrSuite) TestIsValidPoolAddressSOLExactCase(c *C) {
	secpPk := types.GetRandomPubKey()
	eddsaPk := types.GetRandomEd25519PubKey()

	pubkeyMgr, err := NewPubKeyManager(nil, nil)
	c.Assert(err, IsNil)
	pubkeyMgr.AddPubKey(secpPk, eddsaPk, false)

	addr, err := eddsaPk.GetAddress(common.SOLChain)
	c.Assert(err, IsNil)

	ok, cpi := pubkeyMgr.IsValidPoolAddress(addr.String(), common.SOLChain)
	c.Assert(ok, Equals, true)
	c.Assert(cpi.PubKey.Equals(secpPk), Equals, true)
	c.Assert(cpi.PoolAddress.String(), Equals, addr.String())

	variant := solCaseVariant(c, addr.String())
	c.Assert(variant != addr.String(), Equals, true)
	ok, _ = pubkeyMgr.IsValidPoolAddress(variant, common.SOLChain)
	c.Assert(ok, Equals, false)

	// other chains keep the case-insensitive comparison
	ethAddr, err := secpPk.GetAddress(common.ETHChain)
	c.Assert(err, IsNil)
	ok, _ = pubkeyMgr.IsValidPoolAddress(strings.ToUpper(ethAddr.String()[2:]), common.ETHChain)
	c.Assert(ok, Equals, false) // missing 0x prefix
	ok, _ = pubkeyMgr.IsValidPoolAddress("0x"+strings.ToUpper(ethAddr.String()[2:]), common.ETHChain)
	c.Assert(ok, Equals, true)
}

func (s *PubKeyMgrSuite) TestGetPoolAddressForPubKeySOL(c *C) {
	secpPk := types.GetRandomPubKey()
	eddsaPk := types.GetRandomEd25519PubKey()

	pubkeyMgr, err := NewPubKeyManager(nil, nil)
	c.Assert(err, IsNil)
	pubkeyMgr.AddPubKey(secpPk, eddsaPk, false)

	addr, err := pubkeyMgr.GetPoolAddressForPubKey(secpPk, common.SOLChain)
	c.Assert(err, IsNil)
	expected, err := eddsaPk.GetAddress(common.SOLChain)
	c.Assert(err, IsNil)
	c.Assert(addr.String(), Equals, expected.String())
}
