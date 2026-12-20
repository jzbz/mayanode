package observer

import (
	"crypto/sha256"
	"strings"

	"github.com/mr-tron/base58"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	stypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// solSignature returns a deterministic 64-byte signature whose base58 form has
// the requested length (86, 87 or 88 characters).
func solSignature(c *C, length int) string {
	for i := 0; i < 1_000_000; i++ {
		h1 := sha256.Sum256([]byte{byte(i), byte(i >> 8), byte(i >> 16), 1})
		h2 := sha256.Sum256([]byte{byte(i), byte(i >> 8), byte(i >> 16), 2})
		b := append(h1[:], h2[:]...)
		if length == 86 {
			b[0], b[1] = 0, 0
			b[2] %= 16
		}
		if s := base58.Encode(b); len(s) == length {
			return s
		}
	}
	c.Fatalf("no %d-character signature found", length)
	return ""
}

func flipCase(c *C, addr string) string {
	for i, r := range addr {
		var f string
		switch {
		case r >= 'a' && r <= 'z':
			f = addr[:i] + strings.ToUpper(string(r)) + addr[i+1:]
		case r >= 'A' && r <= 'Z':
			f = addr[:i] + strings.ToLower(string(r)) + addr[i+1:]
		default:
			continue
		}
		if common.IsValidSOLAddress(f) {
			return f
		}
	}
	c.Fatalf("no case variant of %s", addr)
	return ""
}

// SOL observations keep the exact base58 signature (86-88 characters) as the
// tx id, and an item whose vault only matches case-insensitively is dropped.
func (s *ObserverSuite) TestGetMayachainTxInsSOL(c *C) {
	obs := s.newObserverForGetThorchainTxInsTests(c)
	secp := stypes.GetRandomPubKey()
	eddsa := stypes.GetRandomEd25519PubKey()
	obs.pubkeyMgr.AddPubKey(secp, eddsa, false)
	vaultAddr, err := eddsa.GetAddress(common.SOLChain)
	c.Assert(err, IsNil)
	user := base58.Encode(bytesOf(7))

	item := func(sig, to string) *types.TxInItem {
		return &types.TxInItem{
			BlockHeight:         100,
			Tx:                  sig,
			Memo:                "SWAP:BTC.BTC:" + stypes.GetRandomBTCAddress().String(),
			Sender:              user,
			To:                  to,
			Coins:               common.Coins{common.NewCoin(common.SOLAsset, cosmos.NewUint(1_000_000))},
			Gas:                 common.Gas{common.NewCoin(common.SOLAsset, cosmos.NewUint(500))},
			ObservedVaultPubKey: secp,
		}
	}
	sig86 := solSignature(c, 86)
	sig88 := solSignature(c, 88)
	txIn := types.TxIn{
		Chain: common.SOLChain,
		TxArray: []*types.TxInItem{
			item(sig86, vaultAddr.String()),
			item(sig88, flipCase(c, vaultAddr.String())),
			item(solSignature(c, 87), vaultAddr.String()),
		},
	}
	txs, err := obs.getMayachainTxIns(txIn)
	c.Assert(err, IsNil)
	c.Assert(txs, HasLen, 2)
	c.Check(txs[0].Tx.ID.String(), Equals, sig86)
	c.Check(txs[1].Tx.ID.String(), Equals, txIn.TxArray[2].Tx)
	c.Check(txs[0].Tx.ToAddress.String(), Equals, vaultAddr.String())
	c.Check(txs[0].ObservedPubKey.Equals(secp), Equals, true)
}

func bytesOf(v byte) []byte {
	b := make([]byte, 32)
	for i := range b {
		b[i] = v + byte(i)
	}
	return b
}
