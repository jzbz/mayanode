package mayaclient

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/crypto/hd"
	cKeys "github.com/cosmos/cosmos-sdk/crypto/keyring"
	ckeys "github.com/cosmos/cosmos-sdk/crypto/keyring"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	stypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func TestPackage(t *testing.T) { TestingT(t) }

type MayachainSuite struct {
	server             *httptest.Server
	cfg                config.BifrostClientConfiguration
	bridge             *mayachainBridge
	authAccountFixture string
	nodeAccountFixture string
}

var _ = Suite(&MayachainSuite{})

func (s *MayachainSuite) SetUpTest(c *C) {
	cfg2 := cosmos.GetConfig()
	cfg2.SetBech32PrefixForAccount(cmd.Bech32PrefixAccAddr, cmd.Bech32PrefixAccAddr)
	cfg, _, kb := SetupMayachainForTest(c)
	s.cfg = cfg
	s.server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		switch {
		case strings.HasPrefix(req.RequestURI, AuthAccountEndpoint):
			httpTestHandler(c, rw, s.authAccountFixture)
		case strings.HasPrefix(req.RequestURI, NodeAccountEndpoint):
			httpTestHandler(c, rw, s.nodeAccountFixture)
		case strings.HasPrefix(req.RequestURI, LastBlockEndpoint):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/lastblock/bnb.json")
		case strings.HasPrefix(req.RequestURI, StatusEndpoint):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/status/status.json")
		case strings.HasPrefix(req.RequestURI, KeysignEndpoint):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/keysign/template.json")
		case strings.HasPrefix(req.RequestURI, "/mayachain/vaults") && strings.HasSuffix(req.RequestURI, "/signers"):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/tss/keysign_party.json")
		case strings.HasPrefix(req.RequestURI, AsgardVault):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/vaults/asgard.json")
		case strings.HasPrefix(req.RequestURI, PubKeysEndpoint):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/vaults/pubKeys.json")
		case strings.EqualFold(req.RequestURI, BroadcastTxsEndpoint):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/txs/success.json")
		case strings.HasPrefix(req.RequestURI, MayachainConstants):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/constants/constants.json")
		case strings.HasPrefix(req.RequestURI, RagnarokEndpoint):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/ragnarok/ragnarok.json")
		case strings.HasPrefix(req.RequestURI, ChainVersionEndpoint):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/version/version.json")
		case strings.HasPrefix(req.RequestURI, MimirEndpoint):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/mimir/mimir.json")
		case strings.HasPrefix(req.RequestURI, InboundAddressesEndpoint):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/inbound_addresses/inbound_addresses.json")
		case strings.HasPrefix(req.RequestURI, "/mayachain/mayaname/"):
			httpTestHandler(c, rw, "../../test/fixtures/endpoints/mayaname/mayaname.json")
		case strings.HasPrefix(req.RequestURI, "/mayachain/tx/details/"):
			// MAYANode answers 404 for a hash it has no voter for
			if strings.HasSuffix(req.RequestURI, "/"+unknownTxDetailsHash) {
				rw.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = rw.Write([]byte(`{"tx_id":"` + strings.TrimPrefix(req.RequestURI, "/mayachain/tx/details/") + `","tx":{},"txs":[],"actions":[],"out_txs":[],"reverted":true}`))
		}
	}))
	s.cfg.ChainHost = s.server.Listener.Addr().String()
	s.cfg.ChainRPC = s.server.Listener.Addr().String()

	var err error
	bridge, err := NewMayachainBridge(s.cfg, GetMetricForTest(c), NewKeysWithKeybase(kb, cfg.SignerName, cfg.SignerPasswd))
	var ok bool
	s.bridge, ok = bridge.(*mayachainBridge)
	c.Assert(ok, Equals, true)
	s.bridge.httpClient.RetryMax = 1 // fail fast
	c.Assert(err, IsNil)
	c.Assert(s.bridge, NotNil)
}

func (s *MayachainSuite) TearDownTest(c *C) {
	s.server.Close()
}

func (s *MayachainSuite) TestGetThorChainURL(c *C) {
	uri := s.bridge.getMayaChainURL("")
	c.Assert(uri, Equals, "http://"+s.server.Listener.Addr().String())
}

func httpTestHandler(c *C, rw http.ResponseWriter, fixture string) {
	var content []byte
	var err error

	switch fixture {
	case "500":
		rw.WriteHeader(http.StatusInternalServerError)
	default:
		content, err = os.ReadFile(fixture)
		if err != nil {
			c.Fatal(err)
		}
	}

	rw.Header().Set("Content-Type", "application/json")
	if _, err := rw.Write(content); err != nil {
		c.Fatal(err)
	}
}

func (s *MayachainSuite) TestGet(c *C) {
	buf, status, err := s.bridge.getWithPath("")
	c.Check(status, Equals, http.StatusOK)
	c.Assert(err, IsNil)
	c.Assert(buf, NotNil)
}

func (s *MayachainSuite) TestGetObservationStdTx_OutboundShouldHaveNotConfirmationCounting(c *C) {
	pk := stypes.GetRandomPubKey()
	vaultAddr, err := pk.GetAddress(common.BNBChain)
	c.Assert(err, IsNil)
	tx := stypes.NewObservedTx(
		common.NewTx(
			stypes.GetRandomTxHash(),
			vaultAddr,
			"bnb1ntqj0v0sv62ut0ehxt7jqh7lenfrd3hmfws0aq",
			common.Coins{
				common.NewCoin(common.BNBAsset, cosmos.NewUint(123400000)),
			},
			common.Gas{
				common.NewCoin(common.BNBAsset, cosmos.NewUint(37500)),
			},
			"This is my memo!",
		),
		1,
		pk,
		100,
	)

	signedMsg, accepted, unresolved, err := s.bridge.GetObservationsStdTx(stypes.ObservedTxs{tx})
	c.Assert(signedMsg, NotNil)
	c.Assert(err, IsNil)
	c.Assert(accepted, DeepEquals, []int{0})
	c.Assert(unresolved, HasLen, 0)
	m, ok := signedMsg[0].(*stypes.MsgObservedTxOut)
	c.Assert(ok, Equals, true)
	c.Assert(m.Txs[0].FinaliseHeight == m.Txs[0].BlockHeight, Equals, true)
}

// thorObservedTx builds a valid THOR observation of amount RUNE between from
// and to, observed for the vault pk at block 10 and finalised at finaliseHeight.
func thorObservedTx(pk common.PubKey, from, to common.Address, amount uint64, memo string, finaliseHeight int64) stypes.ObservedTx {
	return stypes.NewObservedTx(
		common.NewTx(
			stypes.GetRandomTxHash(),
			from,
			to,
			common.Coins{common.NewCoin(common.RUNEAsset, cosmos.NewUint(amount))},
			common.Gas{common.NewCoin(common.RUNEAsset, cosmos.NewUint(2000000))},
			memo,
		),
		10,
		pk,
		finaliseHeight,
	)
}

// splitObservationMsgs returns the inbound and outbound txs of the messages
// built by GetObservationsStdTx.
func splitObservationMsgs(c *C, msgs []cosmos.Msg) (inbound, outbound stypes.ObservedTxs) {
	for _, msg := range msgs {
		switch m := msg.(type) {
		case *stypes.MsgObservedTxIn:
			c.Assert(inbound, HasLen, 0, Commentf("more than one inbound message"))
			c.Assert(m.ValidateBasic(), IsNil)
			inbound = m.Txs
		case *stypes.MsgObservedTxOut:
			c.Assert(outbound, HasLen, 0, Commentf("more than one outbound message"))
			c.Assert(m.ValidateBasic(), IsNil)
			outbound = m.Txs
		default:
			c.Fatalf("unexpected message type %T", msg)
		}
	}
	return inbound, outbound
}

// A chain tx that carries the same message twice (two identical MsgSend in one
// THORChain tx) reaches the bridge as two identical inbound observations. It
// must not fail the batch: the vault outbound observed in the same block has
// to reach MAYAChain, or it is rescheduled and paid a second time.
func (s *MayachainSuite) TestGetObservationStdTx_DuplicateInboundDoesNotFailBatch(c *C) {
	pk := stypes.GetRandomPubKey()
	vaultAddr, err := pk.GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	userAddr, err := stypes.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)

	dust := thorObservedTx(pk, userAddr, vaultAddr, 100000, "", 10)
	refund := thorObservedTx(pk, vaultAddr, userAddr, 303809434059, "REFUND:A00305B179AD955C78E41D3FF68FBD0B8BA4FA86C724217A0EC8D7747B111892", 10)

	// every order: the outbound must go out whether it is scanned before or after
	// the duplicate, and the dropped copy is not among the accepted txs
	for _, t := range []struct {
		txs      stypes.ObservedTxs
		accepted []int
	}{
		{stypes.ObservedTxs{dust, dust, refund}, []int{0, 2}},
		{stypes.ObservedTxs{refund, dust, dust}, []int{0, 1}},
		{stypes.ObservedTxs{dust, refund, dust}, []int{0, 1}},
	} {
		msgs, accepted, unresolved, buildErr := s.bridge.GetObservationsStdTx(t.txs)
		c.Assert(buildErr, IsNil)
		c.Assert(accepted, DeepEquals, t.accepted)
		c.Assert(unresolved, HasLen, 0)
		inbound, outbound := splitObservationMsgs(c, msgs)
		c.Assert(inbound, HasLen, 1)
		c.Assert(inbound[0].Tx.ID.Equals(dust.Tx.ID), Equals, true)
		c.Assert(outbound, HasLen, 1)
		c.Assert(outbound[0].Tx.ID.Equals(refund.Tx.ID), Equals, true)
	}

	// the same chain tx with a different amount is not a duplicate and is still sent
	other := dust
	other.Tx.Coins = common.Coins{common.NewCoin(common.RUNEAsset, cosmos.NewUint(200000))}
	msgs, accepted, unresolved, err := s.bridge.GetObservationsStdTx(stypes.ObservedTxs{dust, other, refund})
	c.Assert(err, IsNil)
	c.Assert(accepted, DeepEquals, []int{0, 1, 2})
	c.Assert(unresolved, HasLen, 0)
	inbound, outbound := splitObservationMsgs(c, msgs)
	c.Assert(inbound, HasLen, 2)
	c.Assert(outbound, HasLen, 1)
}

// An outbound is sent with its finalise height set to its block height, so a
// second copy has to be compared in that form to be recognised as a duplicate.
func (s *MayachainSuite) TestGetObservationStdTx_DuplicateOutboundIsSentOnce(c *C) {
	pk := stypes.GetRandomPubKey()
	vaultAddr, err := pk.GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	userAddr, err := stypes.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)

	// finalise height above the block height, as on a chain with confirmation counting
	out := thorObservedTx(pk, vaultAddr, userAddr, 303809434059, "OUT:A8AD9EB1830CD0A95AA6B6102A3DA59FEF5CA0CC00A57025C3C28D71BC6DEF40", 15)

	msgs, accepted, unresolved, err := s.bridge.GetObservationsStdTx(stypes.ObservedTxs{out, out})
	c.Assert(err, IsNil)
	c.Assert(accepted, DeepEquals, []int{0})
	c.Assert(unresolved, HasLen, 0)
	inbound, outbound := splitObservationMsgs(c, msgs)
	c.Assert(inbound, HasLen, 0)
	c.Assert(outbound, HasLen, 1)
	c.Assert(outbound[0].FinaliseHeight, Equals, outbound[0].BlockHeight)
}

// A vault to same vault tx (consolidation) is on deck twice and goes out once
// as inbound and once as outbound; further copies are dropped.
func (s *MayachainSuite) TestGetObservationStdTx_VaultToSameVault(c *C) {
	pk := stypes.GetRandomPubKey()
	vaultAddr, err := pk.GetAddress(common.THORChain)
	c.Assert(err, IsNil)

	consolidate := thorObservedTx(pk, vaultAddr, vaultAddr, 100000000, "consolidate", 10)

	for _, txs := range []stypes.ObservedTxs{
		{consolidate, consolidate},
		{consolidate, consolidate, consolidate},
	} {
		msgs, accepted, unresolved, buildErr := s.bridge.GetObservationsStdTx(txs)
		c.Assert(buildErr, IsNil)
		c.Assert(accepted, DeepEquals, []int{0, 1})
		c.Assert(unresolved, HasLen, 0)
		inbound, outbound := splitObservationMsgs(c, msgs)
		c.Assert(inbound, HasLen, 1)
		c.Assert(outbound, HasLen, 1)
		c.Assert(inbound[0].Tx.ID.Equals(consolidate.Tx.ID), Equals, true)
		c.Assert(outbound[0].Tx.ID.Equals(consolidate.Tx.ID), Equals, true)
	}
}

// A tx that cannot be sent is left out on its own; the rest of the batch goes out.
func (s *MayachainSuite) TestGetObservationStdTx_BadTxDoesNotSinkBatch(c *C) {
	pk := stypes.GetRandomPubKey()
	vaultAddr, err := pk.GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	userAddr, err := stypes.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	otherAddr, err := stypes.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)

	deposit := thorObservedTx(pk, userAddr, vaultAddr, 500000000, "SWAP:MAYA.CACAO", 10)
	payout := thorObservedTx(pk, vaultAddr, userAddr, 303809434059, "OUT:A8AD9EB1830CD0A95AA6B6102A3DA59FEF5CA0CC00A57025C3C28D71BC6DEF40", 10)

	// neither from nor to the observed vault: a THOR vault address is derived
	// from the key, so the answer never changes and the tx is dropped
	unrelated := thorObservedTx(pk, userAddr, otherAddr, 500000000, "", 10)
	msgs, accepted, unresolved, err := s.bridge.GetObservationsStdTx(stypes.ObservedTxs{unrelated, deposit, payout})
	c.Assert(err, IsNil)
	c.Assert(accepted, DeepEquals, []int{1, 2})
	c.Assert(unresolved, HasLen, 0)
	inbound, outbound := splitObservationMsgs(c, msgs)
	c.Assert(inbound, HasLen, 1)
	c.Assert(inbound[0].Tx.ID.Equals(deposit.Tx.ID), Equals, true)
	c.Assert(outbound, HasLen, 1)
	c.Assert(outbound[0].Tx.ID.Equals(payout.Tx.ID), Equals, true)

	// txs MAYAChain would reject: they would get the whole message rejected
	zeroAmount := thorObservedTx(pk, userAddr, vaultAddr, 0, "", 10)
	noGas := thorObservedTx(pk, vaultAddr, userAddr, 500000000, "OUT:A8AD9EB1830CD0A95AA6B6102A3DA59FEF5CA0CC00A57025C3C28D71BC6DEF40", 10)
	noGas.Tx.Gas = nil
	msgs, accepted, unresolved, err = s.bridge.GetObservationsStdTx(stypes.ObservedTxs{zeroAmount, deposit, noGas, payout})
	c.Assert(err, IsNil)
	c.Assert(accepted, DeepEquals, []int{1, 3})
	c.Assert(unresolved, HasLen, 0)
	inbound, outbound = splitObservationMsgs(c, msgs)
	c.Assert(inbound, HasLen, 1)
	c.Assert(inbound[0].Tx.ID.Equals(deposit.Tx.ID), Equals, true)
	c.Assert(outbound, HasLen, 1)
	c.Assert(outbound[0].Tx.ID.Equals(payout.Tx.ID), Equals, true)

	// Inbound and outbound messages share one MAYAChain tx. An inbound set with
	// no valid tx must not be sent, or it gets the valid outbound rejected too.
	msgs, accepted, unresolved, err = s.bridge.GetObservationsStdTx(stypes.ObservedTxs{zeroAmount, payout})
	c.Assert(err, IsNil)
	c.Assert(accepted, DeepEquals, []int{1})
	c.Assert(unresolved, HasLen, 0)
	c.Assert(msgs, HasLen, 1)
	inbound, outbound = splitObservationMsgs(c, msgs)
	c.Assert(inbound, HasLen, 0)
	c.Assert(outbound, HasLen, 1)
	c.Assert(outbound[0].Tx.ID.Equals(payout.Tx.ID), Equals, true)

	// and the other way round
	msgs, accepted, unresolved, err = s.bridge.GetObservationsStdTx(stypes.ObservedTxs{deposit, noGas})
	c.Assert(err, IsNil)
	c.Assert(accepted, DeepEquals, []int{0})
	c.Assert(unresolved, HasLen, 0)
	c.Assert(msgs, HasLen, 1)
	inbound, outbound = splitObservationMsgs(c, msgs)
	c.Assert(inbound, HasLen, 1)
	c.Assert(inbound[0].Tx.ID.Equals(deposit.Tx.ID), Equals, true)
	c.Assert(outbound, HasLen, 0)

	// nothing valid: nothing to send
	msgs, accepted, unresolved, err = s.bridge.GetObservationsStdTx(stypes.ObservedTxs{zeroAmount, noGas, unrelated})
	c.Assert(err, IsNil)
	c.Assert(msgs, HasLen, 0)
	c.Assert(accepted, HasLen, 0)
	c.Assert(unresolved, HasLen, 0)

	// a vault key that cannot be derived is dropped too
	badKey := deposit
	badKey.ObservedPubKey = common.PubKey("not-a-pubkey")
	msgs, accepted, unresolved, err = s.bridge.GetObservationsStdTx(stypes.ObservedTxs{badKey, payout})
	c.Assert(err, IsNil)
	c.Assert(msgs, HasLen, 1)
	c.Assert(accepted, DeepEquals, []int{1})
	c.Assert(unresolved, HasLen, 0)
}

// On a chain whose vault address comes from the address lookup, the txs of a
// vault the lookup cannot place yet are kept for a retry, not dropped: one of
// them can be an outbound. The address is resolved once per batch, so both
// sides of a vault to same vault tx get the same answer.
func (s *MayachainSuite) TestGetObservationStdTx_UnresolvedVaultAddress(c *C) {
	vault := stypes.GetRandomPubKey()
	vaultEddsa := stypes.GetRandomEd25519PubKey()
	vaultAddr, err := vaultEddsa.GetAddress(common.ADAChain)
	c.Assert(err, IsNil)
	userAddr, err := stypes.GetRandomEd25519PubKey().GetAddress(common.ADAChain)
	c.Assert(err, IsNil)
	otherAddr, err := stypes.GetRandomEd25519PubKey().GetAddress(common.ADAChain)
	c.Assert(err, IsNil)
	adaTx := func(from, to common.Address, memo string) stypes.ObservedTx {
		return stypes.NewObservedTx(
			common.NewTx(
				stypes.GetRandomTxHash(),
				from,
				to,
				common.Coins{common.NewCoin(common.ADAAsset, cosmos.NewUint(145_365_417_600))},
				common.Gas{common.NewCoin(common.ADAAsset, cosmos.NewUint(32_436_400))},
				memo,
			),
			10,
			vault,
			10,
		)
	}
	consolidate := adaTx(vaultAddr, vaultAddr, "consolidate")
	payout := adaTx(vaultAddr, userAddr, "OUT:A8AD9EB1830CD0A95AA6B6102A3DA59FEF5CA0CC00A57025C3C28D71BC6DEF40")
	thorVault := stypes.GetRandomPubKey()
	thorVaultAddr, err := thorVault.GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	thorUser, err := stypes.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	deposit := thorObservedTx(thorVault, thorUser, thorVaultAddr, 500000000, "SWAP:MAYA.CACAO", 10)
	batch := stypes.ObservedTxs{consolidate, consolidate, payout, deposit}

	// the lookup fails on its first call and works afterwards
	lookups := 0
	resolve := func(pk common.PubKey, chain common.Chain) (common.Address, error) {
		lookups++
		if lookups == 1 {
			return common.NoAddress, errors.New("vault key not loaded yet")
		}
		return vaultAddr, nil
	}
	s.bridge.SetAddressLookup(resolve)

	// one lookup for the vault in this batch: all its txs are kept, the rest goes out
	msgs, accepted, unresolved, err := s.bridge.GetObservationsStdTx(batch)
	c.Assert(err, IsNil)
	c.Assert(lookups, Equals, 1)
	c.Assert(unresolved, DeepEquals, []int{0, 1, 2})
	c.Assert(accepted, DeepEquals, []int{3})
	inbound, outbound := splitObservationMsgs(c, msgs)
	c.Assert(inbound, HasLen, 1)
	c.Assert(outbound, HasLen, 0)

	// once it resolves, the vault to same vault tx goes out as one inbound and one outbound
	msgs, accepted, unresolved, err = s.bridge.GetObservationsStdTx(batch)
	c.Assert(err, IsNil)
	c.Assert(lookups, Equals, 2)
	c.Assert(unresolved, HasLen, 0)
	c.Assert(accepted, DeepEquals, []int{0, 1, 2, 3})
	inbound, outbound = splitObservationMsgs(c, msgs)
	c.Assert(inbound, HasLen, 2)
	c.Assert(outbound, HasLen, 2)
	c.Assert(inbound[0].Tx.ID.Equals(consolidate.Tx.ID), Equals, true)
	c.Assert(outbound[0].Tx.ID.Equals(consolidate.Tx.ID), Equals, true)
	c.Assert(outbound[1].Tx.ID.Equals(payout.Tx.ID), Equals, true)

	// an address that resolves to something else places none of them: kept too
	s.bridge.SetAddressLookup(func(common.PubKey, common.Chain) (common.Address, error) {
		return otherAddr, nil
	})
	_, accepted, unresolved, err = s.bridge.GetObservationsStdTx(batch)
	c.Assert(err, IsNil)
	c.Assert(unresolved, DeepEquals, []int{0, 1, 2})
	c.Assert(accepted, DeepEquals, []int{3})

	// without the lookup the ADA address is derived from the main key, the same
	// answer every time: the txs it does not place are dropped, not kept
	s.bridge.SetAddressLookup(nil)
	_, accepted, unresolved, err = s.bridge.GetObservationsStdTx(batch)
	c.Assert(err, IsNil)
	c.Assert(unresolved, HasLen, 0)
	c.Assert(accepted, DeepEquals, []int{3})
}

// The groups are positions in the set handed in. Every group passes validation,
// whatever the reason the set fails.
func (s *MayachainSuite) TestValidObservedTxGroups(c *C) {
	pk := stypes.GetRandomPubKey()
	vaultAddr, err := pk.GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	userAddr, err := stypes.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	a := thorObservedTx(pk, userAddr, vaultAddr, 100000000, "a", 10)
	b := thorObservedTx(pk, userAddr, vaultAddr, 200000000, "b", 10)
	bad := thorObservedTx(pk, userAddr, vaultAddr, 300000000, "bad", 10)

	badTx := func(txs stypes.ObservedTxs) error {
		for _, tx := range txs {
			if tx.Tx.Memo == "bad" {
				return errors.New("bad tx")
			}
		}
		return nil
	}

	// a valid set stays one group
	c.Assert(s.bridge.validObservedTxGroups(stypes.ObservedTxs{a, b}, badTx), DeepEquals, [][]int{{0, 1}})

	// the invalid tx is dropped, the valid ones stay together and in order
	c.Assert(s.bridge.validObservedTxGroups(stypes.ObservedTxs{a, bad, b}, badTx), DeepEquals, [][]int{{0, 2}})

	// no valid tx, no group
	c.Assert(s.bridge.validObservedTxGroups(stypes.ObservedTxs{bad, bad}, badTx), HasLen, 0)
	c.Assert(s.bridge.validObservedTxGroups(nil, badTx), HasLen, 0)

	// txs that are valid one by one but not together go out one per group
	onlyOne := func(txs stypes.ObservedTxs) error {
		if len(txs) > 1 {
			return errors.New("only one tx per message")
		}
		return badTx(txs)
	}
	c.Assert(s.bridge.validObservedTxGroups(stypes.ObservedTxs{a, bad, b}, onlyOne), DeepEquals, [][]int{{0}, {2}})
}

// TestGetObservationStdTx_CoinlessUsesTxChain: a tx without coins is split by the
// vault address of its own chain, not the legacy Binance chain. It can never pass
// ValidateBasic, so it is dropped without failing the valid tx built with it.
func (s *MayachainSuite) TestGetObservationStdTx_CoinlessUsesTxChain(c *C) {
	pk := stypes.GetRandomPubKey()
	vaultAddr, err := pk.GetAddress(common.BSCChain)
	c.Assert(err, IsNil)
	to := common.Address("0x3fd2d4ce97b082d4bce3f9fee2a3d60668d2f473")
	gas := common.Gas{common.NewCoin(common.BNBBEP20Asset, cosmos.NewUint(21000))}
	coinless := stypes.NewObservedTx(
		common.Tx{ID: stypes.GetRandomTxHash(), Chain: common.BSCChain, FromAddress: vaultAddr, ToAddress: to, Gas: gas},
		1, pk, 1,
	)
	spend := stypes.NewObservedTx(
		common.NewTx(stypes.GetRandomTxHash(), vaultAddr, to,
			common.Coins{common.NewCoin(common.BNBBEP20Asset, cosmos.NewUint(1e8))}, gas,
			"OUT:"+stypes.GetRandomTxHash().String()),
		1, pk, 1,
	)
	msgs, accepted, unresolved, err := s.bridge.GetObservationsStdTx(stypes.ObservedTxs{coinless, spend})
	c.Assert(err, IsNil)
	c.Check(accepted, DeepEquals, []int{1})
	c.Check(unresolved, HasLen, 0)
	c.Assert(msgs, HasLen, 1)
	out, ok := msgs[0].(*stypes.MsgObservedTxOut)
	c.Assert(ok, Equals, true)
	c.Assert(out.Txs, HasLen, 1)
	c.Check(out.Txs[0].Tx.ID.Equals(spend.Tx.ID), Equals, true)
}

func (s *MayachainSuite) TestSign(c *C) {
	pk := stypes.GetRandomPubKey()
	vaultAddr, err := pk.GetAddress(common.BNBChain)
	c.Assert(err, IsNil)
	tx := stypes.NewObservedTx(
		common.NewTx(
			stypes.GetRandomTxHash(),
			vaultAddr,
			"bnb1ntqj0v0sv62ut0ehxt7jqh7lenfrd3hmfws0aq",
			common.Coins{
				common.NewCoin(common.BNBAsset, cosmos.NewUint(123400000)),
			},
			common.Gas{
				common.NewCoin(common.BNBAsset, cosmos.NewUint(37500)),
			},
			"This is my memo!",
		),
		1,
		pk,
		1,
	)

	signedMsg, accepted, unresolved, err := s.bridge.GetObservationsStdTx(stypes.ObservedTxs{tx})
	c.Log(err)
	c.Assert(signedMsg, NotNil)
	c.Assert(err, IsNil)
	c.Assert(accepted, DeepEquals, []int{0})
	c.Assert(unresolved, HasLen, 0)
}

func (MayachainSuite) TestNewMayachainBridge(c *C) {
	testFunc := func(cfg config.BifrostClientConfiguration, errChecker, sbChecker Checker) {
		kb := ckeys.NewInMemory()
		_, _, err := kb.NewMnemonic(cfg.SignerName, cKeys.English, cmd.BASEChainHDPath, cfg.SignerPasswd, hd.Secp256k1)
		c.Assert(err, IsNil)
		sb, err := NewMayachainBridge(cfg, m, NewKeysWithKeybase(kb, cfg.SignerName, cfg.SignerPasswd))
		c.Assert(err, errChecker)
		c.Assert(sb, sbChecker)
	}
	testFunc(config.BifrostClientConfiguration{
		ChainID:         "",
		ChainHost:       "localhost",
		ChainHomeFolder: "~/.thorcli",
		SignerName:      "signer",
		SignerPasswd:    "signerpassword",
	}, NotNil, IsNil)
	testFunc(config.BifrostClientConfiguration{
		ChainID:         "chainid",
		ChainHost:       "",
		ChainHomeFolder: "~/.thorcli",
		SignerName:      "signer",
		SignerPasswd:    "signerpassword",
	}, NotNil, IsNil)
}

func (s *MayachainSuite) TestGetAccountNumberAndSequenceNumber_Success(c *C) {
	s.nodeAccountFixture = "../../test/fixtures/endpoints/nodeaccount/template.json"
	s.authAccountFixture = "../../test/fixtures/endpoints/auth/accounts/template.json"
	accNumber, sequence, err := s.bridge.getAccountNumberAndSequenceNumber()
	c.Assert(err, IsNil)
	c.Assert(accNumber, Equals, uint64(3))
	c.Assert(sequence, Equals, uint64(5))
}

func (s *MayachainSuite) TestGetAccountNumberAndSequenceNumber_Fail(c *C) {
	s.nodeAccountFixture = "../../test/fixtures/endpoints/nodeaccount/template.json"
	s.authAccountFixture = ""
	accNumber, sequence, err := s.bridge.getAccountNumberAndSequenceNumber()
	c.Assert(err, NotNil)
	c.Assert(accNumber, Equals, uint64(0))
	c.Assert(sequence, Equals, uint64(0))
}

func (s *MayachainSuite) TestGetAccountNumberAndSequenceNumber_Fail_500(c *C) {
	s.nodeAccountFixture = "../../test/fixtures/endpoints/nodeaccount/template.json"
	s.authAccountFixture = "500"
	accNumber, sequence, err := s.bridge.getAccountNumberAndSequenceNumber()
	c.Assert(err, NotNil)
	c.Assert(accNumber, Equals, uint64(0))
	c.Assert(sequence, Equals, uint64(0))
}

func (s *MayachainSuite) TestGetAccountNumberAndSequenceNumber_Fail_Unmarshal(c *C) {
	s.nodeAccountFixture = "../../test/fixtures/endpoints/nodeaccount/template.json"
	s.authAccountFixture = "../../test/fixtures/endpoints/auth/accounts/malformed.json"
	accNumber, sequence, err := s.bridge.getAccountNumberAndSequenceNumber()
	c.Assert(err, NotNil)
	c.Assert(true, Equals, strings.HasPrefix(err.Error(), "failed to unmarshal account resp"))
	c.Assert(accNumber, Equals, uint64(0))
	c.Assert(sequence, Equals, uint64(0))
}

func (s *MayachainSuite) TestEnsureNodeWhitelisted_Success(c *C) {
	s.authAccountFixture = "../../test/fixtures/endpoints/auth/accounts/template.json"
	s.nodeAccountFixture = "../../test/fixtures/endpoints/nodeaccount/template.json"
	err := s.bridge.EnsureNodeWhitelisted()
	c.Assert(err, IsNil)
}

func (s *MayachainSuite) TestEnsureNodeWhitelisted_Fail(c *C) {
	s.authAccountFixture = "../../test/fixtures/endpoints/auth/accounts/template.json"
	s.nodeAccountFixture = "../../test/fixtures/endpoints/nodeaccount/disabled.json"
	err := s.bridge.EnsureNodeWhitelisted()
	c.Assert(err, NotNil)
}

func (s *MayachainSuite) TestGetKeysignParty(c *C) {
	pubKey := stypes.GetRandomPubKey()
	pubKeys, err := s.bridge.GetKeysignParty(pubKey)
	c.Assert(err, IsNil)
	c.Assert(pubKeys, HasLen, 3)
}

func (s *MayachainSuite) TestIsCatchingUp(c *C) {
	ok, err := s.bridge.IsCatchingUp()
	c.Assert(err, IsNil)
	c.Assert(ok, Equals, false)
}

func (s *MayachainSuite) TestGetAsgards(c *C) {
	vaults, err := s.bridge.GetAsgards()
	c.Assert(err, IsNil)
	c.Assert(vaults, NotNil)
}

func (s *MayachainSuite) TestGetPubKeys(c *C) {
	pks, err := s.bridge.GetPubKeys()
	c.Assert(err, IsNil)
	c.Assert(pks, HasLen, 8)
}

func (s *MayachainSuite) TestPostNetworkFee(c *C) {
	s.authAccountFixture = "../../test/fixtures/endpoints/auth/accounts/template.json"
	txid, err := s.bridge.PostNetworkFee(1024, common.BNBChain, 100, 100)
	c.Assert(err, IsNil)
	c.Assert(txid.IsEmpty(), Equals, false)
}

func (s *MayachainSuite) TestGetConstants(c *C) {
	result, err := s.bridge.GetConstants()
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
}

func (s *MayachainSuite) TestGetRagnarok(c *C) {
	result, err := s.bridge.RagnarokInProgress()
	c.Assert(err, IsNil)
	c.Assert(result, Equals, false)
}

func (s *MayachainSuite) TestGetMayachainVersion(c *C) {
	result, err := s.bridge.GetMayachainVersion()
	c.Assert(err, IsNil)
	c.Assert(result.EQ(semver.MustParse("0.11.0")), Equals, true)
}

func (s *MayachainSuite) TestGetMimir(c *C) {
	result, err := s.bridge.GetMimir("HaltBNBChain")
	c.Assert(err, IsNil)
	c.Assert(result, Equals, int64(10))
}

func (s *MayachainSuite) TestGetContractAddress(c *C) {
	result, err := s.bridge.GetContractAddress()
	c.Assert(err, IsNil)
	c.Assert(result[0].Contracts[common.ETHChain].String(), Equals, "0xE65e9d372F8cAcc7b6dfcd4af6507851Ed31bb44")
}

func (s *MayachainSuite) TestMAYAName(c *C) {
	result, err := s.bridge.GetMAYAName("test1")
	c.Assert(err, IsNil)
	c.Assert(result.Name, Equals, "test1")
	c.Assert(result.ExpireBlockHeight, Equals, int64(10000))
	c.Assert(result.Aliases, HasLen, 1)
	c.Assert(result.Aliases[0].Chain, Equals, common.BASEChain)
	c.Assert(result.Aliases[0].Address, Equals, common.Address("tmaya1tdfqy34uptx207scymqsy4k5uzfmry5sffuam7"))
}

const unknownTxDetailsHash = "FEDCBA9876543210FEDCBA9876543210FEDCBA9876543210FEDCBA9876543210"

func (s *MayachainSuite) TestGetTxDetails(c *C) {
	txID := common.TxID("0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF")
	result, err := s.bridge.GetTxDetails(txID)
	c.Assert(err, IsNil)
	c.Assert(result.TxId, NotNil)
	c.Check(*result.TxId, Equals, txID.String())
	c.Assert(result.Reverted, NotNil)
	c.Check(*result.Reverted, Equals, true)

	_, err = s.bridge.GetTxDetails(common.TxID(unknownTxDetailsHash))
	c.Check(err, NotNil)
}

// splitCounts returns the number of inbound and outbound observations in msgs.
func splitCounts(c *C, msgs []cosmos.Msg) (int, int) {
	in, out := 0, 0
	for _, msg := range msgs {
		switch m := msg.(type) {
		case *stypes.MsgObservedTxIn:
			in += len(m.Txs)
		case *stypes.MsgObservedTxOut:
			out += len(m.Txs)
			for _, tx := range m.Txs {
				c.Check(tx.FinaliseHeight, Equals, tx.BlockHeight)
			}
		default:
			c.Fatalf("unexpected msg %T", msg)
		}
	}
	return in, out
}

// TestGetObservationStdTx_DropsDuplicates: a vault-to-vault transfer reported
// twice (e.g. a SOL transfer listed by the scans of both vaults) gives the
// outbound of the sender vault and the inbound of the recipient vault once each,
// with the first two copies accepted; a UTXO consolidate (From and To the same
// vault) given twice or more still gives one inbound and one outbound.
func (s *MayachainSuite) TestGetObservationStdTx_DropsDuplicates(c *C) {
	pkA, pkB := stypes.GetRandomPubKey(), stypes.GetRandomPubKey()
	addrA, err := pkA.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)
	addrB, err := pkB.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)
	tx := common.Tx{
		ID:          stypes.GetRandomTxHash(),
		Chain:       common.BTCChain,
		Coins:       common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))},
		Gas:         common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(1000))},
		Memo:        "MIGRATE:10",
		FromAddress: addrA,
		ToAddress:   addrB,
	}

	// finalise height equal to the block height (a finalised observation),
	// and above it
	for _, finalise := range []int64{10, 12} {
		out := stypes.NewObservedTx(tx, 10, pkA, finalise)
		in := stypes.NewObservedTx(tx, 10, pkB, finalise)
		msgs, accepted, unresolved, splitErr := s.bridge.GetObservationsStdTx(stypes.ObservedTxs{out, in, out, in})
		c.Assert(splitErr, IsNil, Commentf("finalise %d", finalise))
		c.Check(accepted, DeepEquals, []int{0, 1}, Commentf("finalise %d", finalise))
		c.Check(unresolved, HasLen, 0, Commentf("finalise %d", finalise))
		inCount, outCount := splitCounts(c, msgs)
		c.Check(inCount, Equals, 1, Commentf("finalise %d", finalise))
		c.Check(outCount, Equals, 1, Commentf("finalise %d", finalise))
	}

	consolidate := tx
	consolidate.ToAddress = addrA
	consolidate.Memo = "consolidate"
	obs := stypes.NewObservedTx(consolidate, 10, pkA, 10)
	msgs, accepted, _, err := s.bridge.GetObservationsStdTx(stypes.ObservedTxs{obs, obs})
	c.Assert(err, IsNil)
	c.Check(accepted, DeepEquals, []int{0, 1})
	inCount, outCount := splitCounts(c, msgs)
	c.Check(inCount, Equals, 1)
	c.Check(outCount, Equals, 1)
	msgs, accepted, _, err = s.bridge.GetObservationsStdTx(stypes.ObservedTxs{obs, obs, obs, obs})
	c.Assert(err, IsNil)
	c.Check(accepted, DeepEquals, []int{0, 1})
	inCount, outCount = splitCounts(c, msgs)
	c.Check(inCount, Equals, 1)
	c.Check(outCount, Equals, 1)

	// an observation whose vault is neither the sender nor the recipient is
	// dropped, not kept for a retry
	foreign := stypes.NewObservedTx(tx, 10, stypes.GetRandomPubKey(), 10)
	msgs, accepted, unresolved, err := s.bridge.GetObservationsStdTx(stypes.ObservedTxs{foreign})
	c.Check(err, IsNil)
	c.Check(msgs, HasLen, 0)
	c.Check(accepted, HasLen, 0)
	c.Check(unresolved, HasLen, 0)
}
