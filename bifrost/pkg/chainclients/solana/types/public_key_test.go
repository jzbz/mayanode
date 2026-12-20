package types

import (
	"testing"

	"github.com/mr-tron/base58"
	. "gopkg.in/check.v1"
)

func TestPackage(t *testing.T) { TestingT(t) }

type PubKeyTestSuite struct{}

var _ = Suite(&PubKeyTestSuite{})

func (s *PubKeyTestSuite) TestPubKeyFromString(c *C) {
	pkString := "BEcrPLugbAY1zEJGUNYgzcsxMi72rPeVwG6qKm96LK5g"
	pk, err := PublicKeyFromString(pkString)
	c.Assert(err, IsNil)
	c.Assert(pk.String(), Equals, pkString)
}

func (s *PubKeyTestSuite) TestPubKeyFromStringError(c *C) {
	_, err := PublicKeyFromString("not-valid-base58!!!")
	c.Assert(err, NotNil)
}

// A value that does not decode to exactly 32 bytes is rejected, never padded
// or truncated into another account.
func (s *PubKeyTestSuite) TestPubKeyFromStringStrictLength(c *C) {
	for _, n := range []int{0, 1, 31, 33, 64} {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(i + 1)
		}
		_, err := PublicKeyFromString(base58.Encode(b))
		c.Check(err, NotNil, Commentf("%d bytes", n))
		_, err = PublicKeyFromBytes(b)
		c.Check(err, NotNil, Commentf("%d bytes", n))
	}
	c.Assert(func() { MustPublicKeyFromString("abc") }, PanicMatches, ".*invalid public key length.*")
}

func (s *PubKeyTestSuite) TestPubKeyBytes(c *C) {
	pk := MustPublicKeyFromString("BEcrPLugbAY1zEJGUNYgzcsxMi72rPeVwG6qKm96LK5g")
	b := pk.Bytes()
	c.Assert(len(b), Equals, PublicKeyLength)
	pk2, err := PublicKeyFromBytes(b)
	c.Assert(err, IsNil)
	c.Assert(pk2, DeepEquals, pk)
}

// EqualsString is case sensitive: a case variant is a different account.
func (s *PubKeyTestSuite) TestPubKeyEqualsString(c *C) {
	pkString := "BEcrPLugbAY1zEJGUNYgzcsxMi72rPeVwG6qKm96LK5g"
	pk := MustPublicKeyFromString(pkString)
	c.Assert(pk.EqualsString(pkString), Equals, true)
	c.Assert(pk.EqualsString("bEcrPLugbAY1zEJGUNYgzcsxMi72rPeVwG6qKm96LK5g"), Equals, false)
	c.Assert(pk.EqualsString("11111111111111111111111111111111"), Equals, false)
}

func (s *PubKeyTestSuite) TestProgramIDs(c *C) {
	c.Assert(IsMemoProgram("MemoSq4gqABAXKb96qnH8TysNcWxMyWCqXgDLGmfcHr"), Equals, true)
	c.Assert(IsMemoProgram("Memo1UhkJRfHyvLMcVucJwxXeuD728EqVDDwQDxFMNo"), Equals, true)
	c.Assert(IsMemoProgram("memoSq4gqABAXKb96qnH8TysNcWxMyWCqXgDLGmfcHr"), Equals, false)
	c.Assert(IsMemoProgram("11111111111111111111111111111111"), Equals, false)
}
