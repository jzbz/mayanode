package types

import (
	"strings"

	"github.com/btcsuite/btcutil/bech32"

	. "gopkg.in/check.v1"
)

type AccountSuite struct{}

var _ = Suite(&AccountSuite{})

func (s *AccountSuite) TestValidatorEd25519Passphrase(c *C) {
	mnemonic := strings.Repeat("dog ", 23) + "fossil"

	withoutPassphrase, err := deriveEd25519PubKey(mnemonic, "")
	c.Assert(err, IsNil)
	assertBech32PayloadEquals(c, withoutPassphrase.String(), "tmayapub1zcjduepqnykq7g6ndrdc8h4usucnpc36atfy6a2hmscaq2a5dknjla3u35lqkt046t")

	withPassphrase, err := deriveEd25519PubKey(mnemonic, "1passw0rd1")
	c.Assert(err, IsNil)
	assertBech32PayloadEquals(c, withPassphrase.String(), "tmayapub1zcjduepqymuemx35xtd6zn45znpjn0xvwrg0lzzhx882e37am7xrhlxwdewqr6pvku")
	c.Assert(withPassphrase, Not(Equals), withoutPassphrase)
}

func assertBech32PayloadEquals(c *C, got, expected string) {
	_, gotPayload, err := bech32.Decode(got)
	c.Assert(err, IsNil)
	_, expectedPayload, err := bech32.Decode(expected)
	c.Assert(err, IsNil)
	c.Assert(gotPayload, DeepEquals, expectedPayload)
}
