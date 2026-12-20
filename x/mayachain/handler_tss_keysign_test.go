package mayachain

import (
	"errors"

	"github.com/blang/semver"
	se "github.com/cosmos/cosmos-sdk/types/errors"
	. "gopkg.in/check.v1"

	tssMessages "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

type HandlerTssKeysignSuite struct{}

var _ = Suite(&HandlerTssKeysignSuite{})

type tssKeysignFailHandlerTestHelper struct {
	ctx           cosmos.Context
	version       semver.Version
	keeper        *tssKeysignKeeperHelper
	constAccessor constants.ConstantValues
	nodeAccount   NodeAccount
	mgr           Manager
	blame         Blame
	retiringVault Vault
}

type tssKeysignKeeperHelper struct {
	keeper.Keeper
	errListActiveAccounts           bool
	errGetTssVoter                  bool
	errFailToGetNodeAccountByPubKey bool
	errFailSetNodeAccount           bool
}

func newTssKeysignFailKeeperHelper(keeper keeper.Keeper) *tssKeysignKeeperHelper {
	return &tssKeysignKeeperHelper{
		Keeper: keeper,
	}
}

func (k *tssKeysignKeeperHelper) GetNodeAccountByPubKey(ctx cosmos.Context, pk common.PubKey) (NodeAccount, error) {
	if k.errFailToGetNodeAccountByPubKey {
		return NodeAccount{}, errKaboom
	}
	return k.Keeper.GetNodeAccountByPubKey(ctx, pk)
}

func (k *tssKeysignKeeperHelper) SetNodeAccount(ctx cosmos.Context, na NodeAccount) error {
	if k.errFailSetNodeAccount {
		return errKaboom
	}
	return k.Keeper.SetNodeAccount(ctx, na)
}

func (k *tssKeysignKeeperHelper) GetTssKeysignFailVoter(ctx cosmos.Context, id string) (TssKeysignFailVoter, error) {
	if k.errGetTssVoter {
		return TssKeysignFailVoter{}, errKaboom
	}
	return k.Keeper.GetTssKeysignFailVoter(ctx, id)
}

func (k *tssKeysignKeeperHelper) ListActiveValidators(ctx cosmos.Context) (NodeAccounts, error) {
	if k.errListActiveAccounts {
		return NodeAccounts{}, errKaboom
	}
	return k.Keeper.ListActiveValidators(ctx)
}

func signVoter(ctx cosmos.Context, keeper keeper.Keeper, except cosmos.AccAddress) (result []cosmos.AccAddress) {
	active, _ := keeper.ListActiveValidators(ctx)
	for _, na := range active {
		if na.NodeAddress.Equals(except) {
			continue
		}
		result = append(result, na.NodeAddress)
	}
	return
}

func newTssKeysignHandlerTestHelper(c *C) tssKeysignFailHandlerTestHelper {
	ctx, k := setupKeeperForTest(c)
	ctx = ctx.WithBlockHeight(1023)
	keeperHelper := newTssKeysignFailKeeperHelper(k)
	// active account
	nodeAccount := GetRandomValidatorNode(NodeActive)
	bp := NewBondProviders(nodeAccount.NodeAddress)
	acc, err := nodeAccount.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp.Providers = append(bp.Providers, NewBondProvider(acc))
	bp.Providers[0].Bonded = true
	SetupLiquidityBondForTest(c, ctx, k, common.BNBAsset, nodeAccount.BondAddress, nodeAccount, cosmos.NewUint(100*common.One))
	c.Assert(keeperHelper.SetNodeAccount(ctx, nodeAccount), IsNil)
	constAccessor := constants.GetConstantValues(GetCurrentVersion())
	mgr := NewDummyMgr()

	var members []Node
	for i := 0; i < 8; i++ {
		na := GetRandomValidatorNode(NodeActive)
		members = append(members, Node{Pubkey: na.PubKeySet.Secp256k1.String()})
		_ = keeperHelper.SetNodeAccount(ctx, na)
	}
	blame := Blame{
		FailReason: "whatever",
		BlameNodes: []Node{members[0], members[1]},
	}
	asgardVault := NewVault(ctx.BlockHeight(), ActiveVault, AsgardVault, GetRandomPubKey(), common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	c.Assert(keeperHelper.SetVault(ctx, asgardVault), IsNil)
	retiringVault := NewVault(ctx.BlockHeight(), RetiringVault, AsgardVault, GetRandomPubKey(), common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	for _, item := range members {
		retiringVault.Membership = append(retiringVault.Membership, item.Pubkey)
	}
	c.Assert(keeperHelper.SetVault(ctx, retiringVault), IsNil)
	return tssKeysignFailHandlerTestHelper{
		ctx:           ctx,
		version:       GetCurrentVersion(),
		keeper:        keeperHelper,
		constAccessor: constAccessor,
		nodeAccount:   nodeAccount,
		mgr:           mgr,
		blame:         blame,
		retiringVault: retiringVault,
	}
}

func (h HandlerTssKeysignSuite) TestTssKeysignFailHandler(c *C) {
	testCases := []struct {
		name           string
		messageCreator func(helper tssKeysignFailHandlerTestHelper) cosmos.Msg
		runner         func(handler TssKeysignHandler, msg cosmos.Msg, helper tssKeysignFailHandlerTestHelper) (*cosmos.Result, error)
		validator      func(helper tssKeysignFailHandlerTestHelper, msg cosmos.Msg, result *cosmos.Result, c *C)
		expectedResult error
	}{
		{
			name: "invalid message should return an error",
			messageCreator: func(helper tssKeysignFailHandlerTestHelper) cosmos.Msg {
				return NewMsgNoOp(GetRandomObservedTx(), helper.nodeAccount.NodeAddress, "")
			},
			runner: func(handler TssKeysignHandler, msg cosmos.Msg, helper tssKeysignFailHandlerTestHelper) (*cosmos.Result, error) {
				return handler.Run(helper.ctx, msg)
			},
			expectedResult: errInvalidMessage,
		},
		{
			name: "Not signed by an active account should return an error",
			messageCreator: func(helper tssKeysignFailHandlerTestHelper) cosmos.Msg {
				msg, err := NewMsgTssKeysignFail(helper.ctx.BlockHeight(), helper.blame, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, GetRandomBech32Addr(), GetRandomPubKey())
				c.Assert(err, IsNil)
				return msg
			},
			runner: func(handler TssKeysignHandler, msg cosmos.Msg, helper tssKeysignFailHandlerTestHelper) (*cosmos.Result, error) {
				return handler.Run(helper.ctx, msg)
			},
			expectedResult: se.ErrUnauthorized,
		},
		{
			name: "empty signer should return an error",
			messageCreator: func(helper tssKeysignFailHandlerTestHelper) cosmos.Msg {
				msg, err := NewMsgTssKeysignFail(helper.ctx.BlockHeight(), helper.blame, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, cosmos.AccAddress{}, GetRandomPubKey())
				c.Assert(err, IsNil)
				return msg
			},
			runner: func(handler TssKeysignHandler, msg cosmos.Msg, helper tssKeysignFailHandlerTestHelper) (*cosmos.Result, error) {
				return handler.Run(helper.ctx, msg)
			},
			expectedResult: se.ErrInvalidAddress,
		},
		{
			name: "empty id should return an error",
			messageCreator: func(helper tssKeysignFailHandlerTestHelper) cosmos.Msg {
				tssMsg, err := NewMsgTssKeysignFail(helper.ctx.BlockHeight(), helper.blame, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, helper.nodeAccount.NodeAddress, GetRandomPubKey())
				c.Assert(err, IsNil)
				tssMsg.ID = ""
				return tssMsg
			},
			runner: func(handler TssKeysignHandler, msg cosmos.Msg, helper tssKeysignFailHandlerTestHelper) (*cosmos.Result, error) {
				return handler.Run(helper.ctx, msg)
			},
			expectedResult: se.ErrUnknownRequest,
		},
		{
			name: "empty member pubkeys should return an error",
			messageCreator: func(helper tssKeysignFailHandlerTestHelper) cosmos.Msg {
				msg, err := NewMsgTssKeysignFail(helper.ctx.BlockHeight(), Blame{
					FailReason: "",
					BlameNodes: []Node{},
				}, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, helper.nodeAccount.NodeAddress, GetRandomPubKey())
				c.Assert(err, IsNil)
				return msg
			},
			runner: func(handler TssKeysignHandler, msg cosmos.Msg, helper tssKeysignFailHandlerTestHelper) (*cosmos.Result, error) {
				return handler.Run(helper.ctx, msg)
			},
			expectedResult: se.ErrUnknownRequest,
		},
		{
			name: "normal blame should works fine",
			messageCreator: func(helper tssKeysignFailHandlerTestHelper) cosmos.Msg {
				msg, err := NewMsgTssKeysignFail(helper.ctx.BlockHeight(), helper.blame, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, helper.nodeAccount.NodeAddress, helper.retiringVault.PubKey)
				c.Assert(err, IsNil)
				return msg
			},
			runner: func(handler TssKeysignHandler, msg cosmos.Msg, helper tssKeysignFailHandlerTestHelper) (*cosmos.Result, error) {
				return handler.Run(helper.ctx, msg)
			},
			expectedResult: nil,
		},
		{
			name: "when the same signer already sign the tss keysign failure , it should not do anything",
			messageCreator: func(helper tssKeysignFailHandlerTestHelper) cosmos.Msg {
				msg, err := NewMsgTssKeysignFail(helper.ctx.BlockHeight(), helper.blame, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, helper.nodeAccount.NodeAddress, GetRandomPubKey())
				c.Assert(err, IsNil)
				voter, _ := helper.keeper.Keeper.GetTssKeysignFailVoter(helper.ctx, msg.ID)
				voter.Sign(msg.Signer)
				helper.keeper.Keeper.SetTssKeysignFailVoter(helper.ctx, voter)
				return msg
			},
			runner: func(handler TssKeysignHandler, msg cosmos.Msg, helper tssKeysignFailHandlerTestHelper) (*cosmos.Result, error) {
				return handler.Run(helper.ctx, msg)
			},
			expectedResult: nil,
		},
		{
			name: "fail to list active node accounts should return an error",
			messageCreator: func(helper tssKeysignFailHandlerTestHelper) cosmos.Msg {
				msg, err := NewMsgTssKeysignFail(helper.ctx.BlockHeight(), helper.blame, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, helper.nodeAccount.NodeAddress, GetRandomPubKey())
				c.Assert(err, IsNil)
				return msg
			},
			runner: func(handler TssKeysignHandler, msg cosmos.Msg, helper tssKeysignFailHandlerTestHelper) (*cosmos.Result, error) {
				helper.keeper.errListActiveAccounts = true
				return handler.Run(helper.ctx, msg)
			},
			expectedResult: errKaboom,
		},
		{
			name: "fail to get Tss Keysign fail voter should return an error",
			messageCreator: func(helper tssKeysignFailHandlerTestHelper) cosmos.Msg {
				msg, err := NewMsgTssKeysignFail(helper.ctx.BlockHeight(), helper.blame, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, helper.nodeAccount.NodeAddress, GetRandomPubKey())
				c.Assert(err, IsNil)
				return msg
			},
			runner: func(handler TssKeysignHandler, msg cosmos.Msg, helper tssKeysignFailHandlerTestHelper) (*cosmos.Result, error) {
				helper.keeper.errGetTssVoter = true
				return handler.Run(helper.ctx, msg)
			},
			expectedResult: errKaboom,
		},
		{
			name: "fail to get node account should return an error",
			messageCreator: func(helper tssKeysignFailHandlerTestHelper) cosmos.Msg {
				msg, err := NewMsgTssKeysignFail(helper.ctx.BlockHeight(), helper.blame, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, helper.nodeAccount.NodeAddress, GetRandomPubKey())
				c.Assert(err, IsNil)
				return msg
			},
			runner: func(handler TssKeysignHandler, msg cosmos.Msg, helper tssKeysignFailHandlerTestHelper) (*cosmos.Result, error) {
				mmsg, ok := msg.(*MsgTssKeysignFail)
				c.Assert(ok, Equals, true)
				// prepopulate the voter with other signers
				voter, _ := helper.keeper.GetTssKeysignFailVoter(helper.ctx, mmsg.ID)
				signers := signVoter(helper.ctx, helper.keeper, mmsg.Signer)
				voter.Signers = make([]string, len(signers))
				for i, sign := range signers {
					voter.Signers[i] = sign.String()
				}
				helper.keeper.SetTssKeysignFailVoter(helper.ctx, voter)
				helper.keeper.errFailToGetNodeAccountByPubKey = true
				return handler.Run(helper.ctx, msg)
			},
			expectedResult: errInternal,
		},
		{
			name: "without majority it should not take any actions",
			messageCreator: func(helper tssKeysignFailHandlerTestHelper) cosmos.Msg {
				msg, err := NewMsgTssKeysignFail(helper.ctx.BlockHeight(), helper.blame, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, helper.nodeAccount.NodeAddress, helper.retiringVault.PubKey)
				c.Assert(err, IsNil)
				return msg
			},
			runner: func(handler TssKeysignHandler, msg cosmos.Msg, helper tssKeysignFailHandlerTestHelper) (*cosmos.Result, error) {
				for i := 0; i < 3; i++ {
					na := GetRandomValidatorNode(NodeActive)
					if err := helper.keeper.SetNodeAccount(helper.ctx, na); err != nil {
						return nil, ErrInternal(err, "fail to set node account")
					}
				}
				return handler.Run(helper.ctx, msg)
			},
			expectedResult: nil,
		},
		{
			name: "with majority it should take actions",
			messageCreator: func(helper tssKeysignFailHandlerTestHelper) cosmos.Msg {
				msg, err := NewMsgTssKeysignFail(helper.ctx.BlockHeight(), helper.blame, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, helper.nodeAccount.NodeAddress, helper.retiringVault.PubKey)
				c.Assert(err, IsNil)
				return msg
			},
			runner: func(handler TssKeysignHandler, msg cosmos.Msg, helper tssKeysignFailHandlerTestHelper) (*cosmos.Result, error) {
				var na NodeAccount
				for i := 0; i < 3; i++ {
					na = GetRandomValidatorNode(NodeActive)
					if err := helper.keeper.SetNodeAccount(helper.ctx, na); err != nil {
						return nil, ErrInternal(err, "fail to set node account")
					}
				}
				_, err := handler.Run(helper.ctx, msg)
				if err != nil {
					return nil, err
				}
				msg, err = NewMsgTssKeysignFail(helper.ctx.BlockHeight(), helper.blame, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, na.NodeAddress, helper.retiringVault.PubKey)
				c.Assert(err, IsNil)
				return handler.Run(helper.ctx, msg)
			},
			expectedResult: nil,
		},
	}
	for _, tc := range testCases {
		helper := newTssKeysignHandlerTestHelper(c)
		handler := NewTssKeysignHandler(NewDummyMgrWithKeeper(helper.keeper))
		msg := tc.messageCreator(helper)

		c.Logf(">Name: %s\n", tc.name)
		result, err := tc.runner(handler, msg, helper)
		if tc.expectedResult == nil {
			c.Logf("Name: %s, %s\n", tc.name, err)
			c.Assert(err, IsNil)
		} else {
			c.Assert(errors.Is(err, tc.expectedResult), Equals, true, Commentf("name:%s, %w", tc.name, err))
		}
		if tc.validator != nil {
			tc.validator(helper, msg, result, c)
		}
	}
}

func (h HandlerTssKeysignSuite) TestTssKeysignFailHandler_accept_standby_node_messages(c *C) {
	helper := newTssKeysignHandlerTestHelper(c)
	handler := NewTssKeysignHandler(NewDummyMgrWithKeeper(helper.keeper))
	vault := NewVault(1024, RetiringVault, AsgardVault, GetRandomPubKey(), []string{
		common.BNBChain.String(),
	}, []ChainContract{})
	accounts := NodeAccounts{}
	for i := 0; i < 8; i++ {
		na := GetRandomValidatorNode(NodeActive)
		_ = helper.keeper.SetNodeAccount(helper.ctx, na)
		vault.Membership = append(vault.Membership, na.PubKeySet.Secp256k1.String())
		accounts = append(accounts, na)
	}
	naStandby := GetRandomValidatorNode(NodeStandby)
	_ = helper.keeper.SetNodeAccount(helper.ctx, naStandby)
	vault.Membership = append(vault.Membership, naStandby.PubKeySet.Secp256k1.String())
	c.Assert(helper.keeper.SetVault(helper.ctx, vault), IsNil)
	for idx, item := range accounts {
		if idx >= 4 {
			break
		}
		msg, err := NewMsgTssKeysignFail(helper.ctx.BlockHeight(), helper.blame, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, item.NodeAddress, vault.PubKey)
		c.Assert(err, IsNil)
		result, err := handler.Run(helper.ctx, msg)
		c.Assert(result, NotNil)
		c.Assert(err, IsNil)
	}
	msg, err := NewMsgTssKeysignFail(helper.ctx.BlockHeight(), helper.blame, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, naStandby.NodeAddress, vault.PubKey)
	c.Assert(err, IsNil)
	result, err := handler.Run(helper.ctx, msg)
	c.Assert(result, NotNil)
	c.Assert(err, IsNil)

	msg1, err := NewMsgTssKeysignFail(helper.ctx.BlockHeight(), helper.blame, "hello", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, naStandby.NodeAddress, vault.PubKey)
	msg1.Blame.BlameNodes = []Node{}
	c.Assert(err, IsNil)
	result, err = handler.Run(helper.ctx, msg1)
	c.Assert(result, IsNil)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, se.ErrUnknownRequest), Equals, true)
}

// TestTssKeysignFailTerminalRoundV135 covers the tss-lib v3 ECDSA rounds: from
// 1.135.0 blames from rounds 8 and 9 are accepted, and a terminal-round (9)
// failure reported by the vault members freezes the vault, while a round 7
// failure (a commitment round under v3) does not.
func (h HandlerTssKeysignSuite) TestTssKeysignFailTerminalRoundV135(c *C) {
	setup := func() (cosmos.Context, keeper.Keeper, TssKeysignHandler, NodeAccounts, Vault) {
		ctx, k := setupKeeperForTest(c)
		ctx = ctx.WithBlockHeight(1023)
		var nodes NodeAccounts
		vault := NewVault(ctx.BlockHeight(), ActiveVault, AsgardVault, GetRandomPubKey(), common.Chains{common.BNBChain}.Strings(), []ChainContract{})
		for i := 0; i < 4; i++ {
			na := GetRandomValidatorNode(NodeActive)
			c.Assert(k.SetNodeAccount(ctx, na), IsNil)
			nodes = append(nodes, na)
			vault.Membership = append(vault.Membership, na.PubKeySet.Secp256k1.String())
		}
		c.Assert(k.SetVault(ctx, vault), IsNil)
		return ctx, k, NewTssKeysignHandler(NewDummyMgrWithKeeper(k)), nodes, vault
	}
	newMsg := func(ctx cosmos.Context, round string, blamed, signer NodeAccount, vault Vault) *MsgTssKeysignFail {
		blame := Blame{
			FailReason: "fail to keysign",
			Round:      round,
			BlameNodes: []Node{{Pubkey: blamed.PubKeySet.Secp256k1.String()}},
		}
		msg, err := NewMsgTssKeysignFail(ctx.BlockHeight(), blame, "OUT:terminal", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, signer.NodeAddress, vault.PubKey)
		c.Assert(err, IsNil)
		return msg
	}

	// validation: rounds 8 and 9 are rejected before 1.135.0 and accepted from it
	ctx, _, handler, nodes, vault := setup()
	for _, round := range []string{tssMessages.KEYSIGN8, tssMessages.KEYSIGN9} {
		msg := newMsg(ctx, round, nodes[3], nodes[0], vault)
		err := handler.validateV130(ctx, *msg)
		c.Assert(err, NotNil, Commentf("round %s", round))
		c.Assert(err.Error(), Matches, ".*invalid blame round.*")
		c.Assert(handler.validateV135(ctx, *msg), IsNil, Commentf("round %s", round))
	}
	c.Assert(handler.validateV135(ctx, *newMsg(ctx, "SignRound10Message", nodes[3], nodes[0], vault)), NotNil)
	// tss-lib v3 reports fully qualified message names; they are normalized
	for _, round := range []string{"binance.tsslib.ecdsa.signing.SignRound8Message", "binance.tsslib.ecdsa.signing.SignRound9Message", "binance.tsslib.eddsa.signing.SignRound3Message"} {
		c.Assert(handler.validateV135(ctx, *newMsg(ctx, round, nodes[3], nodes[0], vault)), IsNil, Commentf("round %s", round))
	}

	// a terminal-round failure reported by the vault members freezes the vault
	// and jails the blamed node
	for _, signer := range nodes[:3] {
		_, err := handler.Run(ctx, newMsg(ctx, tssMessages.KEYSIGN9, nodes[3], signer, vault))
		c.Assert(err, IsNil)
	}
	k := handler.mgr.Keeper()
	frozen, err := k.GetVault(ctx, vault.PubKey)
	c.Assert(err, IsNil)
	c.Assert(frozen.Frozen, DeepEquals, []string{common.BNBChain.String()})
	jail, err := k.GetNodeAccountJail(ctx, nodes[3].NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(jail.ReleaseHeight > ctx.BlockHeight(), Equals, true)

	// a round 7 failure is a commitment round under tss-lib v3: it is accepted
	// and slashed, but does not freeze the vault
	ctx, k, handler, nodes, vault = setup()
	for _, signer := range nodes[:3] {
		_, err = handler.Run(ctx, newMsg(ctx, tssMessages.KEYSIGN7, nodes[3], signer, vault))
		c.Assert(err, IsNil)
	}
	notFrozen, err := k.GetVault(ctx, vault.PubKey)
	c.Assert(err, IsNil)
	c.Assert(notFrozen.Frozen, HasLen, 0)
	jail, err = k.GetNodeAccountJail(ctx, nodes[3].NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(jail.ReleaseHeight > ctx.BlockHeight(), Equals, true)

	// a terminal-round failure reported with the fully qualified tss-lib v3
	// message name, as bifrost emits it, freezes the vault as well
	ctx, k, handler, nodes, vault = setup()
	for _, signer := range nodes[:3] {
		_, err = handler.Run(ctx, newMsg(ctx, "binance.tsslib.ecdsa.signing.SignRound9Message", nodes[3], signer, vault))
		c.Assert(err, IsNil)
	}
	frozen, err = k.GetVault(ctx, vault.PubKey)
	c.Assert(err, IsNil)
	c.Assert(frozen.Frozen, DeepEquals, []string{common.BNBChain.String()})

	// terminal-round reports that blame nobody do not count towards a freeze
	ctx, k, handler, nodes, vault = setup()
	for _, signer := range nodes[:3] {
		msg, msgErr := NewMsgTssKeysignFail(ctx.BlockHeight(), Blame{FailReason: "fail to keysign", Round: tssMessages.KEYSIGN9}, "OUT:terminal", common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))}, signer.NodeAddress, vault.PubKey)
		c.Assert(msgErr, IsNil)
		_, err = handler.Run(ctx, msg)
		c.Assert(err, IsNil)
	}
	notFrozen, err = k.GetVault(ctx, vault.PubKey)
	c.Assert(err, IsNil)
	c.Assert(notFrozen.Frozen, HasLen, 0)
}
