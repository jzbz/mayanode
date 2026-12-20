package bitcoincash

import (
	"context"
	"errors"

	"github.com/gcash/bchd/bchec"
	"github.com/gcash/bchd/chaincfg/chainhash"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/keysign"
)

// Every input signature of a TSS-signed outbound carries the scheduled TxOut and
// its MAYAChain height, so the signing gate can match it against /keysign.
func (s *BCHSuite) TestSignTxPassesTxOutSigningIntent(c *C) {
	tssKey, err := bchec.NewPrivateKey(bchec.S256())
	c.Assert(err, IsNil)
	km := &fakeKeyManager{key: tssKey}
	s.client.ksWrapper.tssKeyManager = km
	s.vaultUTXO(0.5, 10, false)
	s.vaultUTXO(0.5, 9, false)
	_, _, userAddr := s.newUser(c)
	item := s.outbound(userAddr, 60_000_000, "")
	item.VaultPubKey = pubKeyOf(c, tssKey)

	raw, _, _, err := s.client.SignTx(item, 7)
	c.Assert(err, IsNil)
	c.Assert(raw, NotNil)
	c.Assert(km.intents, HasLen, 2)
	for _, intent := range km.intents {
		c.Check(intent.Type, Equals, tss.SigningIntentTxOut)
		c.Check(intent.Height, Equals, int64(7))
		c.Check(intent.TxOut.Equals(item), Equals, true)
	}

	// a local consolidation is a vault self-send with the consolidate memo
	consolidate := item
	consolidate.Memo = "consolidate"
	c.Check(tss.NewUTXOSigningIntent(consolidate, 7).Type, Equals, tss.SigningIntentUTXOConsolidation)
}

// refusingTssServer fails the test if a refused request ever reaches TSS.
type refusingTssServer struct{ calls int }

func (r *refusingTssServer) KeySign(keysign.Request) (keysign.Response, error) {
	r.calls++
	return keysign.Response{}, errors.New("unexpected keysign")
}

// emptyKeysignBridge reports nothing scheduled in /keysign.
type emptyKeysignBridge struct{ mayaclient.MayachainBridge }

func (emptyKeysignBridge) GetKeysignWithContext(_ context.Context, height int64, _ string) (stypes.TxOut, error) {
	return stypes.TxOut{Height: height}, nil
}

// A BCH input signature without an intent, or for an outbound MAYAChain has not
// scheduled, is refused by the real KeySign before it reaches TSS.
func (s *BCHSuite) TestTssSignableRefusedWithoutAuthorizedIntent(c *C) {
	key, err := bchec.NewPrivateKey(bchec.S256())
	c.Assert(err, IsNil)
	vault := pubKeyOf(c, key)
	server := &refusingTssServer{}
	ks, err := tss.NewKeySign(server, emptyKeysignBridge{})
	c.Assert(err, IsNil)
	ks.Start()
	defer ks.Stop()

	_, _, userAddr := s.newUser(c)
	unscheduled := s.outbound(userAddr, 60_000_000, "")
	unscheduled.VaultPubKey = vault
	msg := chainhash.DoubleHashB([]byte("message"))
	for _, intent := range []tss.SigningIntent{{}, tss.NewTxOutSigningIntent(unscheduled, 7)} {
		signable, err := NewTssSignable(vault, ks, intent)
		c.Assert(err, IsNil)
		_, err = signable.SignECDSA(msg)
		var refused tss.UnauthorizedSignRequestError
		c.Check(errors.As(err, &refused), Equals, true, Commentf("%v", err))
	}
	c.Check(server.calls, Equals, 0)
}
