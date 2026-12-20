package ed25519

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/mr-tron/base58"
	. "gopkg.in/check.v1"
)

func TestEd25519(t *testing.T) { TestingT(t) }

type Ed25519Suite struct{}

var _ = Suite(&Ed25519Suite{})

func (s *Ed25519Suite) TestAlgo(c *C) {
	mnemonic := "dog dog dog dog dog dog dog dog dog dog dog dog dog dog dog dog dog dog dog dog dog dog dog fossil"

	// 64 bytes private key
	pk, err := Ed25519.Derive()(mnemonic, "", HDPath)
	c.Assert(err, IsNil)
	c.Assert(pk, NotNil)
	c.Assert(len(pk), Equals, 64)

	// 64 bytes cosmos.ed25519 private key
	privKey := Ed25519.Generate()(pk)
	b := privKey.Bytes()
	c.Assert(b, NotNil)
	c.Assert(len(b), Equals, 64)
	addr := base58.Encode(privKey.PubKey().Bytes())
	c.Assert(addr, Equals, "BJvLwohMSn9iL7x5oV7tc1eGH8D6qUiMd8ip6eVCtF73")
}

// TestSLIP0010Vector1 validates the SLIP-0010 implementation against official test vector 1.
// Source: https://github.com/satoshilabs/slips/blob/master/slip-0010.md#test-vector-1-for-ed25519
func (s *Ed25519Suite) TestSLIP0010Vector1(c *C) {
	// Test master key derivation
	seed, _ := hex.DecodeString("000102030405060708090a0b0c0d0e0f")
	masterKey, chainCode, err := MasterKeyFromSeed(seed)
	c.Assert(err, IsNil)

	expectedMasterKey, _ := hex.DecodeString("2b4be7f19ee27bbf30c667b642d5f4aa69fd169872f8fc3059c08ebae2eb19e7")
	expectedChainCode, _ := hex.DecodeString("90046a93de5380a72b5e45010748567d5ea02bbf6522f979e05c0d8d8ca9fffb")

	c.Assert(hex.EncodeToString(masterKey), Equals, hex.EncodeToString(expectedMasterKey))
	c.Assert(hex.EncodeToString(chainCode), Equals, hex.EncodeToString(expectedChainCode))

	// Test child key derivation m/0'
	path, _ := ParseDerivationPath("m/0'")
	childKey, childChainCode, err := DerivePrivateKey(path, masterKey, chainCode)
	c.Assert(err, IsNil)

	expectedChildKey, _ := hex.DecodeString("68e0fe46dfb67e368c75379acec591dad19df3cde26e63b93a8e704f1dade7a3")
	expectedChildChainCode, _ := hex.DecodeString("8b59aa11380b624e81507a27fedda59fea6d0b779a778918a2fd3590e16e9c69")

	c.Assert(hex.EncodeToString(childKey), Equals, hex.EncodeToString(expectedChildKey))
	c.Assert(hex.EncodeToString(childChainCode), Equals, hex.EncodeToString(expectedChildChainCode))
}

// TestSLIP0010Vector2 validates the SLIP-0010 implementation against official test vector 2.
// Source: https://github.com/satoshilabs/slips/blob/master/slip-0010.md#test-vector-2-for-ed25519
func (s *Ed25519Suite) TestSLIP0010Vector2(c *C) {
	seed, _ := hex.DecodeString("fffcf9f6f3f0edeae7e4e1dedbd8d5d2cfccc9c6c3c0bdbab7b4b1aeaba8a5a29f9c999693908d8a8784817e7b7875726f6c696663605d5a5754514e4b484542")
	masterKey, chainCode, err := MasterKeyFromSeed(seed)
	c.Assert(err, IsNil)

	expectedMasterKey, _ := hex.DecodeString("171cb88b1b3c1db25add599712e36245d75bc65a1a5c9e18d76f9f2b1eab4012")
	expectedChainCode, _ := hex.DecodeString("ef70a74db9c3a5af931b5fe73ed8e1a53464133654fd55e7a66f8570b8e33c3b")

	c.Assert(hex.EncodeToString(masterKey), Equals, hex.EncodeToString(expectedMasterKey))
	c.Assert(hex.EncodeToString(chainCode), Equals, hex.EncodeToString(expectedChainCode))
}

// TestNonHardenedKeyRejection verifies that non-hardened key derivation is rejected per SLIP-0010.
// SLIP-0010 specifies that for ed25519, only hardened key derivation is supported.
// Source: https://github.com/satoshilabs/slips/blob/master/slip-0010.md
// Quote: "For the ed25519 and curve25519 curves the private keys are no longer multipliers
// for the group generator... For this reason, ed25519 does not support public key derivation,
// and thus only hardened key generation from private parent key to private child key is supported."
func (s *Ed25519Suite) TestNonHardenedKeyRejection(c *C) {
	seed, _ := hex.DecodeString("000102030405060708090a0b0c0d0e0f")
	masterKey, chainCode, err := MasterKeyFromSeed(seed)
	c.Assert(err, IsNil)

	// Test non-hardened path rejection (m/0 without apostrophe)
	path, err := ParseDerivationPath("m/0")
	c.Assert(err, IsNil)

	_, _, err = DerivePrivateKey(path, masterKey, chainCode)
	c.Assert(err, NotNil)
	c.Assert(err.Error(), Equals, "non-hardened key derivation is not supported for Ed25519")
}

// TestDeepDerivation validates multi-level key derivation against official test vector 1.
// Source: https://github.com/satoshilabs/slips/blob/master/slip-0010.md#test-vector-1-for-ed25519
func (s *Ed25519Suite) TestDeepDerivation(c *C) {
	// Test m/0'/1'/2' derivation matches official vector
	seed, _ := hex.DecodeString("000102030405060708090a0b0c0d0e0f")
	masterKey, chainCode, _ := MasterKeyFromSeed(seed)

	path, _ := ParseDerivationPath("m/0'/1'/2'")
	derivedKey, derivedChainCode, err := DerivePrivateKey(path, masterKey, chainCode)
	c.Assert(err, IsNil)

	expectedKey, _ := hex.DecodeString("92a5b23c0b8a99e37d07df3fb9966917f5d06e02ddbd909c7e184371463e9fc9")
	expectedChainCode, _ := hex.DecodeString("2e69929e00b5ab250f49c3fb1c12f252de4fed2c1db88387094a0f8c4c9ccd6c")

	c.Assert(hex.EncodeToString(derivedKey), Equals, hex.EncodeToString(expectedKey))
	c.Assert(hex.EncodeToString(derivedChainCode), Equals, hex.EncodeToString(expectedChainCode))
}

// TestParseDerivationPathErrors validates BIP-32 path parsing error handling.
// The path format follows BIP-32: https://github.com/bitcoin/bips/blob/master/bip-0032.mediawiki
func (s *Ed25519Suite) TestParseDerivationPathErrors(c *C) {
	// Missing m/ prefix
	_, err := ParseDerivationPath("0'/1'/2'")
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "should start with 'm/'"), Equals, true)

	// Invalid segment
	_, err = ParseDerivationPath("m/abc")
	c.Assert(err, NotNil)

	// Invalid hardened segment
	_, err = ParseDerivationPath("m/abc'")
	c.Assert(err, NotNil)
}

// TestSignerNameEDDSA verifies the EdDSA key naming convention.
// Keys are prefixed with "ed-" to distinguish from secp256k1 keys in the keyring.
// This follows the same pattern as THORNode: https://github.com/thorchain/thornode
func (s *Ed25519Suite) TestSignerNameEDDSA(c *C) {
	c.Assert(SignerNameEDDSA("mayachain"), Equals, "ed-mayachain")
	c.Assert(SignerNameEDDSA("thorchain"), Equals, "ed-thorchain")
	c.Assert(SignerNameEDDSA(""), Equals, "ed-")
}
