package mayachain

import (
	"fmt"
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// Regtest fixtures (mocknet normalizes against the regtest network).
const (
	// Transparent + Sapling + Orchard, Revision 0, and its transparent and
	// Sapling receivers.
	zecTestUA            = "uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04"
	zecTestUATransparent = "tmW8vdHND198SPheYfb3c8PAQSJsSLBNEP4"
	zecTestUASapling     = "zregtestsapling1n8cv8ef3gq6avyvtpg9erspwewx5va374f6x0vr2hr6u3klrl9ammd3ldrmswxr7z5usud9cz4q"
	// A Sapling address and a Sapling-only unified address: no transparent
	// receiver.
	zecTestSapling     = "zregtestsapling18wz9q62v2t872a0dt70xtrfrk06hpa8a8kgej4hs7xsazk86u9er3xlkzkkmc9llx2zvz85l232"
	zecTestSaplingOnly = "uregtest1yza8lfdp5l0gfek92x8kjztdg2a385re8kvx80apfwy6ymy77xjx2gwf0f8llgpdmhrk4tvkzw6du9mmz6lvrufaw0r6f66wys5grjq0"
	// Transparent + Sapling unified address.
	zecTestUASaplingTransparent = "uregtest1x5f6a9gfqzfwv9d9eqks96kc3mwr2uddtpqm822hvl2e3t5ry0c0elycc7u4lj3au70d38yc6kd8mp0vmatakuc75ee8jg392u089dlr834a53nuue5668ncmtyn4sjfqqpmx25ves6"
	zecTestTransparent          = "tmPqRmAf3fPtBBCbHigHbXCt4dP9B9LA5ua"
)

type ZECSaplingOutputsSuite struct{}

var _ = Suite(&ZECSaplingOutputsSuite{})

func (s *ZECSaplingOutputsSuite) SetUpSuite(c *C) {
	SetupConfigForTest()
	c.Assert(zec.InitZec(), IsNil)
}

// setZECSaplingOutputsDisabled stores the mimir as the 1.135.5 admin path does
// (value, admin lock); a negative value deletes both.
func setZECSaplingOutputsDisabled(ctx cosmos.Context, mgr *Mgrs, value int64) {
	if value < 0 {
		_ = mgr.Keeper().DeleteMimir(ctx, constants.MimirKeyZECSaplingOutputsDisabled)
		mgr.Keeper().DeleteAdminMimirLock(ctx, constants.MimirKeyZECSaplingOutputsDisabled)
		return
	}
	mgr.Keeper().SetMimir(ctx, constants.MimirKeyZECSaplingOutputsDisabled, value)
	mgr.Keeper().SetAdminMimirLock(ctx, constants.MimirKeyZECSaplingOutputsDisabled)
}

func (s *ZECSaplingOutputsSuite) TestGate(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.5"))
	for _, tc := range []struct {
		version string
		value   int64
		want    bool
	}{
		{"1.135.4", 1, false}, // the mimir is not read below 1.135.5
		{"1.135.5", -1, false},
		{"1.135.5", 0, false},
		{"1.135.5", 1, true},
		{"1.136.0", 1, true},
		{"1.136.0", 0, false},
	} {
		setZECSaplingOutputsDisabled(ctx, mgr, tc.value)
		c.Check(zecSaplingOutputsDisabled(ctx, mgr.Keeper(), semver.MustParse(tc.version)), Equals, tc.want, Commentf("%s %d", tc.version, tc.value))
	}
	// A value without the admin lock (set before 1.135.5, by admin or a node
	// supermajority) is ignored.
	mgr.Keeper().SetMimir(ctx, constants.MimirKeyZECSaplingOutputsDisabled, 1)
	mgr.Keeper().DeleteAdminMimirLock(ctx, constants.MimirKeyZECSaplingOutputsDisabled)
	c.Check(zecSaplingOutputsDisabled(ctx, mgr.Keeper(), semver.MustParse("1.135.5")), Equals, false)
}

// From 1.135.5 only admin sets ZECSaplingOutputsDisabled: a node vote is
// refused. The admin value is replaced by the observed ZEC height, the key is
// admin-locked, and it is one-way: it can no longer be changed or deleted.
// Below 1.135.5 votes and admin changes are handled as before.
func (s *ZECSaplingOutputsSuite) TestMimirAdminOnlyAndOneWay(c *C) {
	for _, tc := range []struct {
		version string
		gated   bool
	}{
		{"1.135.4", false},
		{"1.135.5", true},
		{"1.136.0", true},
	} {
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(tc.version))
		c.Assert(mgr.Keeper().SetLastChainHeight(ctx, common.ZECChain, 3_700_000), IsNil)
		nodes := setupMimirV135Nodes(c, ctx, mgr.Keeper(), 3)
		handler := NewMimirHandler(mgr)
		comment := Commentf("%s", tc.version)
		get := func() int64 {
			val, err := mgr.Keeper().GetMimir(ctx, constants.MimirKeyZECSaplingOutputsDisabled)
			c.Assert(err, IsNil)
			return val
		}

		for _, na := range nodes {
			_, err := handler.Run(ctx, NewMsgMimir(constants.MimirKeyZECSaplingOutputsDisabled, 1, na.NodeAddress))
			if tc.gated {
				c.Assert(err, NotNil, comment)
				c.Check(strings.Contains(err.Error(), "set by admin"), Equals, true, comment)
			} else {
				c.Assert(err, IsNil, comment)
			}
			// Case-insensitive key match.
			_, err = handler.Run(ctx, NewMsgMimir(strings.ToUpper(constants.MimirKeyZECSaplingOutputsDisabled), 1, na.NodeAddress))
			c.Check(err != nil, Equals, tc.gated, comment)
		}
		if tc.gated {
			c.Check(get(), Equals, int64(-1), comment)
		} else {
			c.Check(get(), Equals, int64(1), comment) // 3/3 nodes: supermajority, as for any economic key
		}

		admin, err := cosmos.AccAddressFromBech32(ADMINS[0])
		c.Assert(err, IsNil)
		_, err = handler.Run(ctx, NewMsgMimir(constants.MimirKeyZECSaplingOutputsDisabled, 7, admin))
		c.Assert(err, IsNil, comment)
		if tc.gated {
			// The observed ZEC height is recorded, and the switch is on.
			c.Check(get(), Equals, int64(3_700_000), comment)
			c.Check(mgr.Keeper().HasAdminMimirLock(ctx, constants.MimirKeyZECSaplingOutputsDisabled), Equals, true, comment)
			c.Check(zecSaplingOutputsDisabled(ctx, mgr.Keeper(), mgr.GetVersion()), Equals, true, comment)
			for _, value := range []int64{-1, 0, 1, 9} {
				_, err = handler.Run(ctx, NewMsgMimir(constants.MimirKeyZECSaplingOutputsDisabled, value, admin))
				c.Assert(err, NotNil, Commentf("%s %d", tc.version, value))
				c.Check(strings.Contains(err.Error(), "cannot be changed or deleted"), Equals, true, comment)
			}
			c.Check(get(), Equals, int64(3_700_000), comment)
		} else {
			c.Check(get(), Equals, int64(7), comment)
			_, err = handler.Run(ctx, NewMsgMimir(constants.MimirKeyZECSaplingOutputsDisabled, -1, admin))
			c.Assert(err, IsNil, comment)
			c.Check(get(), Equals, int64(-1), comment)
		}

		// Other keys are unaffected.
		_, err = handler.Run(ctx, NewMsgMimir("ZECSomethingElse", 1, nodes[0].NodeAddress))
		c.Check(err, IsNil, comment)
	}
}

// A value node votes set before 1.135.5 has no admin lock: it does not turn
// the switch on, and admin can still take the key over.
func (s *ZECSaplingOutputsSuite) TestPre1355NodeValueIgnored(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.5"))
	c.Assert(mgr.Keeper().SetLastChainHeight(ctx, common.ZECChain, 3_700_000), IsNil)
	mgr.Keeper().SetMimir(ctx, constants.MimirKeyZECSaplingOutputsDisabled, 1)
	c.Check(zecSaplingOutputsDisabled(ctx, mgr.Keeper(), mgr.GetVersion()), Equals, false)
	admin, err := cosmos.AccAddressFromBech32(ADMINS[0])
	c.Assert(err, IsNil)
	_, err = NewMimirHandler(mgr).Run(ctx, NewMsgMimir(constants.MimirKeyZECSaplingOutputsDisabled, 1, admin))
	c.Assert(err, IsNil)
	c.Check(zecSaplingOutputsDisabled(ctx, mgr.Keeper(), mgr.GetVersion()), Equals, true)
}

// From 1.135.5 the admin set is refused while MAYAChain has no observed ZEC
// height: the switch is one-way, and a placeholder height would put the
// recovery bound in the past. Nothing is stored or locked; admin retries once
// ZEC is observed again.
func (s *ZECSaplingOutputsSuite) TestMimirAdminRefusedWithoutZECHeight(c *C) {
	for _, version := range []string{"1.135.5", "1.136.0"} {
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(version))
		comment := Commentf("%s", version)
		admin, err := cosmos.AccAddressFromBech32(ADMINS[0])
		c.Assert(err, IsNil)
		handler := NewMimirHandler(mgr)

		_, err = handler.Run(ctx, NewMsgMimir(constants.MimirKeyZECSaplingOutputsDisabled, 1, admin))
		c.Assert(err, NotNil, comment)
		c.Check(strings.Contains(err.Error(), "no observed ZEC height"), Equals, true, comment)
		value, err := mgr.Keeper().GetMimir(ctx, constants.MimirKeyZECSaplingOutputsDisabled)
		c.Assert(err, IsNil)
		c.Check(value, Equals, int64(-1), comment)
		c.Check(mgr.Keeper().HasAdminMimirLock(ctx, constants.MimirKeyZECSaplingOutputsDisabled), Equals, false, comment)
		c.Check(zecSaplingOutputsDisabled(ctx, mgr.Keeper(), mgr.GetVersion()), Equals, false, comment)

		// Values of 0 or below need no height.
		_, err = handler.Run(ctx, NewMsgMimir(constants.MimirKeyZECSaplingOutputsDisabled, 0, admin))
		c.Assert(err, IsNil, comment)

		// Once ZEC is observed, the retry records that height.
		c.Assert(mgr.Keeper().SetLastChainHeight(ctx, common.ZECChain, 3_685_010), IsNil)
		_, err = handler.Run(ctx, NewMsgMimir(constants.MimirKeyZECSaplingOutputsDisabled, 1, admin))
		c.Assert(err, IsNil, comment)
		value, err = mgr.Keeper().GetMimir(ctx, constants.MimirKeyZECSaplingOutputsDisabled)
		c.Assert(err, IsNil)
		c.Check(value, Equals, int64(3_685_010), comment)
		c.Check(zecSaplingOutputsDisabled(ctx, mgr.Keeper(), mgr.GetVersion()), Equals, true, comment)
	}
}

func (s *ZECSaplingOutputsSuite) TestValidateZcashOutboundDestination(c *C) {
	zecSynth := common.ZECAsset.GetSyntheticAsset()
	zecTrade := common.ZECAsset.GetTradeAsset()
	for _, tc := range []struct {
		version string
		value   int64
		on      bool
	}{
		{"1.135.4", 1, false},
		{"1.135.5", -1, false},
		{"1.135.5", 1, true},
		{"1.136.0", 0, false},
		{"1.136.0", 1, true},
	} {
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(tc.version))
		setZECSaplingOutputsDisabled(ctx, mgr, tc.value)
		comment := Commentf("%s %d", tc.version, tc.value)
		// Payable whatever the gate.
		for _, dest := range []string{zecTestTransparent, zecTestUA, zecTestUASaplingTransparent, ""} {
			c.Check(validateZcashOutboundDestination(ctx, mgr, common.ZECAsset, common.Address(dest)), IsNil, comment)
		}
		// No transparent receiver: refused while the gate is on.
		for _, dest := range []string{zecTestSapling, zecTestSaplingOnly, zecTestUASapling} {
			err := validateZcashOutboundDestination(ctx, mgr, common.ZECAsset, common.Address(dest))
			c.Check(err != nil, Equals, tc.on, Commentf("%s %d %s", tc.version, tc.value, dest[:20]))
			// Not paid on the Zcash chain: never refused.
			c.Check(validateZcashOutboundDestination(ctx, mgr, zecSynth, common.Address(dest)), IsNil, comment)
			c.Check(validateZcashOutboundDestination(ctx, mgr, zecTrade, common.Address(dest)), IsNil, comment)
			c.Check(validateZcashOutboundDestination(ctx, mgr, common.BTCAsset, common.Address(dest)), IsNil, comment)
		}
	}
}

func (s *ZECSaplingOutputsSuite) TestSwapValidateZECDestination(c *C) {
	for _, tc := range []struct {
		version string
		value   int64
		on      bool
	}{
		{"1.135.4", 1, false},
		{"1.135.5", -1, false},
		{"1.135.5", 1, true},
		{"1.136.0", 1, true},
	} {
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(tc.version))
		setZECSaplingOutputsDisabled(ctx, mgr, tc.value)
		na := GetRandomValidatorNode(NodeActive)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
		pool := NewPool()
		pool.Asset = common.ZECAsset
		pool.Status = PoolAvailable
		pool.BalanceAsset = cosmos.NewUint(100 * common.One)
		pool.BalanceCacao = cosmos.NewUint(100 * common.One)
		pool.LPUnits = cosmos.NewUint(100 * common.One)
		c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
		handler := NewSwapHandler(mgr)
		signer := GetRandomBaseAddress()
		build := func(dest string) MsgSwap {
			tx := common.NewTx(GetRandomTxHash(), signer, signer,
				common.Coins{common.NewCoin(common.BaseAsset(), cosmos.NewUint(common.One*100))},
				common.Gas{common.NewCoin(common.BaseAsset(), cosmos.NewUint(10000))},
				"=:ZEC.ZEC:"+dest)
			return *NewMsgSwap(tx, common.ZECAsset, common.Address(dest), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, na.NodeAddress)
		}
		comment := Commentf("%s %d", tc.version, tc.value)
		for _, dest := range []string{zecTestTransparent, zecTestUA} {
			c.Check(handler.validate(ctx, build(dest)), IsNil, comment)
		}
		for _, dest := range []string{zecTestSapling, zecTestSaplingOnly} {
			err := handler.validate(ctx, build(dest))
			if tc.on {
				c.Assert(err, NotNil, comment)
				c.Check(strings.Contains(err.Error(), "no transparent receiver"), Equals, true, comment)
			} else {
				c.Check(err, IsNil, comment)
			}
		}
	}
}

// An observed outbound to a scheduled unified address matches its Sapling
// receiver (the pre-switch choice) always, and from 1.135.5 its transparent
// receiver too, whatever the mimir says at the observation block. 1.135.5
// runs handleV135 and 1.136.0 handleV136.
func (s *ZECSaplingOutputsSuite) TestObservedOutboundMatchesTransparentReceiver(c *C) {
	for _, tc := range []struct {
		version  string
		value    int64
		observed string
		matched  bool
	}{
		{"1.135.5", -1, zecTestUASapling, true},
		{"1.135.5", -1, zecTestUATransparent, true}, // whatever the mimir says
		{"1.135.5", 1, zecTestUASapling, true},
		{"1.135.5", 1, zecTestUATransparent, true},
		{"1.135.4", 1, zecTestUATransparent, false},
		{"1.136.0", -1, zecTestUATransparent, true},
		{"1.136.0", 1, zecTestUATransparent, true},
		{"1.136.0", 1, zecTestUASapling, true},
		{"1.136.0", 1, zecTestTransparent, false}, // another address
	} {
		comment := Commentf("%s %d %s", tc.version, tc.value, tc.observed[:16])
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(tc.version))
		setZECSaplingOutputsDisabled(ctx, mgr, tc.value)
		handler := NewCommonOutboundTxHandler(mgr)

		inTxID, txID := GetRandomTxHash(), GetRandomTxHash()
		coin := common.NewCoin(common.ZECAsset, cosmos.NewUint(123456789))
		memo := "OUT:" + inTxID.String()
		vaultPK := GetRandomPubKey()
		gas := common.Gas{common.NewCoin(common.ZECAsset, cosmos.ZeroUint())}
		tx := common.NewTx(txID, common.Address(zecTestTransparent), common.Address(tc.observed), common.Coins{coin}, gas, memo)
		observed := NewObservedTx(tx, ctx.BlockHeight(), vaultPK, ctx.BlockHeight())
		action := TxOutItem{
			Chain:       common.ZECChain,
			ToAddress:   common.Address(zecTestUA),
			VaultPubKey: vaultPK,
			Coin:        coin,
			Memo:        memo,
			MaxGas:      gas,
			InHash:      inTxID,
		}
		mgr.Keeper().SetObservedTxInVoter(ctx, ObservedTxVoter{
			TxID:            inTxID,
			Tx:              observed,
			Height:          ctx.BlockHeight(),
			FinalisedHeight: ctx.BlockHeight(),
			OutboundHeight:  ctx.BlockHeight(),
			Txs:             ObservedTxs{observed},
			Actions:         []TxOutItem{action},
		})
		c.Assert(mgr.Keeper().SetTxOut(ctx, &TxOut{Height: ctx.BlockHeight(), TxArray: []TxOutItem{action}}), IsNil)

		_, err := handler.handle(ctx, observed, inTxID)
		if tc.matched {
			c.Assert(err, IsNil, comment)
		}
		stored, err := mgr.Keeper().GetTxOut(ctx, ctx.BlockHeight())
		c.Assert(err, IsNil)
		c.Check(stored.TxArray[0].OutHash.Equals(txID), Equals, tc.matched, comment)
		voter, err := mgr.Keeper().GetObservedTxInVoter(ctx, inTxID)
		c.Assert(err, IsNil)
		c.Check(len(voter.OutTxs) == 1, Equals, tc.matched, comment)
	}
}

// A ZEC outbound queued before the switch whose destination has no
// transparent receiver is recovered by LackSigning (here to the treasury: the
// inbound is not a swap) instead of being rescheduled forever, but only once
// the observed ZEC height is 50 blocks past the one recorded at the switch,
// and not while ZEC trading is halted. A preferred-asset payout is swapped back
// to CACAO for the MAYAName owner. With the switch off, or below 1.135.5, the
// outbound is rescheduled as before.
func (s *ZECSaplingOutputsSuite) TestLackSigningRecoversUnpayableZECOutbound(c *C) {
	const switchHeight = 3_700_000
	for _, tc := range []struct {
		version   string
		value     int64
		zecHeight int64
		to        string
		memo      string
		halt      bool
		recovered bool
	}{
		{"1.135.5", switchHeight, switchHeight + 50, zecTestSapling, "OUT", false, true},
		{"1.135.5", switchHeight, switchHeight + 50, zecTestSaplingOnly, "REFUND", false, true},
		{"1.136.0", switchHeight, switchHeight + 50, zecTestSapling, "OUT", false, true},
		{"1.136.0", switchHeight, switchHeight + 49, zecTestSapling, "OUT", false, false},      // a pre-switch attempt may still be minable
		{"1.136.0", switchHeight, switchHeight + 50, zecTestSapling, "OUT", true, false},       // ZEC trading halted
		{"1.136.0", switchHeight, switchHeight + 50, zecTestSapling, "PREFERRED", false, true}, // to the MAYAName owner
		{"1.136.0", switchHeight, switchHeight + 50, zecTestUA, "OUT", false, false},           // payable on its transparent receiver
		{"1.136.0", switchHeight, switchHeight + 50, zecTestUA, "OUT-LONG", false, true},       // payable, but its memo no longer fits
		{"1.136.0", -1, switchHeight + 50, zecTestSapling, "OUT", false, false},                // switch off
		{"1.135.4", switchHeight, switchHeight + 50, zecTestSapling, "OUT", false, false},      // below the gate
		{"1.136.0", switchHeight, switchHeight + 50, zecTestSapling, "RAGNAROK", false, false}, // ragnarok is rescheduled, never recovered
	} {
		comment := Commentf("%s %d %d %s %s halt=%t", tc.version, tc.value, tc.zecHeight, tc.to[:16], tc.memo, tc.halt)
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(tc.version))
		setZECSaplingOutputsDisabled(ctx, mgr, tc.value)
		c.Assert(mgr.Keeper().SetLastChainHeight(ctx, common.ZECChain, tc.zecHeight), IsNil)
		if tc.halt {
			mgr.Keeper().SetMimir(ctx, "HaltZECTrading", 1)
		}
		owner := GetRandomBech32Addr()
		mgr.Keeper().SetMAYAName(ctx, NewMAYAName("zecaff", 100_000, nil, common.ZECAsset, owner, cosmos.ZeroUint(), nil))

		na := GetRandomValidatorNode(NodeActive)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
		vault := GetRandomVault()
		vault.Type = AsgardVault
		vault.Status = types2.VaultStatus_ActiveVault
		vault.PubKey = na.PubKeySet.Secp256k1
		vault.Membership = []string{na.PubKeySet.Secp256k1.String()}
		vault.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(100*common.One)))
		c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)
		pool := NewPool()
		pool.Asset = common.ZECAsset
		pool.BalanceCacao = cosmos.NewUint(1000 * common.One)
		pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
		pool.Status = PoolAvailable
		c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

		signingTransPeriod := mgr.Keeper().GetConfigInt64(ctx, constants.SigningTransactionPeriod)
		txOutHeight := ctx.BlockHeight()
		inHash := GetRandomTxHash()
		var memo string
		inboundMemo := ""
		switch tc.memo {
		case "OUT":
			memo = NewOutboundMemo(inHash).String()
		case "PREFERRED":
			memo = NewOutboundMemo(inHash).String()
			inboundMemo = PreferredAssetSwapMemoPrefix + "-zecaff"
		case "OUT-LONG":
			memo = NewOutboundMemo(inHash).String() + "|" + strings.Repeat("x", 100)
		case "REFUND":
			memo = NewRefundMemo(inHash).String()
		case "RAGNAROK":
			memo = fmt.Sprintf("RAGNAROK:%d", txOutHeight)
		}
		item := TxOutItem{
			Chain:       common.ZECChain,
			InHash:      inHash,
			VaultPubKey: vault.PubKey,
			ToAddress:   common.Address(tc.to),
			Coin:        common.NewCoin(common.ZECAsset, cosmos.NewUint(1*common.One)),
			Memo:        memo,
		}
		txOut := NewTxOut(txOutHeight)
		txOut.TxArray = append(txOut.TxArray, item)
		c.Assert(mgr.Keeper().SetTxOut(ctx, txOut), IsNil)
		// The inbound (not a swap, so recovery goes to the treasury), with the
		// queued outbound as its pending action.
		inbound := common.NewTx(inHash, GetRandomBaseAddress(), GetRandomBaseAddress(),
			common.Coins{common.NewCoin(common.BaseAsset(), cosmos.NewUint(common.One))}, nil, inboundMemo)
		mgr.Keeper().SetObservedTxInVoter(ctx, ObservedTxVoter{
			TxID:            inHash,
			Tx:              NewObservedTx(inbound, txOutHeight, vault.PubKey, txOutHeight),
			Height:          txOutHeight,
			FinalisedHeight: txOutHeight,
			Actions:         []TxOutItem{item},
		})
		ctx = ctx.WithBlockHeight(txOutHeight + signingTransPeriod)

		slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())
		c.Assert(slasher.LackSigning(ctx, mgr), IsNil, comment)

		hasSwap, swap := firstQueuedSwap(ctx, mgr)
		c.Check(hasSwap, Equals, tc.recovered, comment)
		if tc.recovered {
			c.Check(swap.TargetAsset.Equals(common.BaseAsset()), Equals, true, comment)
			destination := common.TreasuryAddress
			if tc.memo == "PREFERRED" {
				destination = common.Address(owner.String())
			}
			c.Check(swap.Destination.Equals(destination), Equals, true, comment)
		}
		// Handled exactly once either way: recovered, or rescheduled to the
		// current height.
		stored, err := mgr.Keeper().GetTxOut(ctx, txOutHeight)
		c.Assert(err, IsNil)
		c.Check(stored.TxArray[0].OutHash.Equals(common.BlankTxID), Equals, true, comment)
		rescheduled, err := mgr.Keeper().GetTxOut(ctx, ctx.BlockHeight())
		c.Assert(err, IsNil)
		c.Check(len(rescheduled.TxArray) == 1, Equals, !tc.recovered, comment)
	}
}

// From 1.136.0 an outbound memo to a shielded receiver may take 512 bytes; with
// the switch on every ZEC outbound is held to the 80-byte OP_RETURN.
func (s *ZECSaplingOutputsSuite) TestOutboundMemoLimit(c *C) {
	v136 := semver.MustParse("1.136.0")
	memo := "OUT:" + strings.Repeat("A", 64) + "|" + strings.Repeat("x", 100)
	trimmed, ok := trimMemoToChainLimitV136(memo, common.ZECChain, common.Address(zecTestUA), v136, false)
	c.Check(ok, Equals, false)
	c.Check(trimmed, Equals, memo)
	trimmed, ok = trimMemoToChainLimitV136(memo, common.ZECChain, common.Address(zecTestUA), v136, true)
	c.Check(ok, Equals, true)
	c.Check(len(trimmed), Equals, 80)
	c.Check(strings.HasPrefix(trimmed, "OUT:"+strings.Repeat("A", 64)+"|"), Equals, true)
	c.Check(outboundMemoBaseExceedsLimit(memo, common.ZECChain, common.Address(zecTestUA), v136, true), Equals, false)

	signer := GetRandomBaseAddress()
	tx := ObservedTx{Tx: common.NewTx(GetRandomTxHash(), signer, signer, nil, nil, "=:ZEC.ZEC:"+zecTestUA+"|"+strings.Repeat("x", 100))}
	msg := NewMsgSwap(tx.Tx, common.ZECAsset, common.Address(zecTestUA), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	c.Check(validateOutboundMemoLengthV136(msg, tx, v136, false), IsNil)
	c.Check(validateOutboundMemoLengthV136(msg, tx, v136, true), ErrorMatches, "outbound memo length .* exceeds ZEC max 80")
}

// Refunds while the switch is on: a refund address without a transparent
// receiver falls back to a transparent sender; with a shielded sender too, the
// coins cannot be refunded (the existing shielded-source rule). A unified
// refund address with a transparent receiver is kept.
func (s *MultipleAffiliatesSuite) TestZECRefundsSaplingOutputsDisabled(c *C) {
	v := GetCurrentVersion()
	c.Assert(v.GTE(semver.MustParse("1.135.5")), Equals, true)

	pool := NewPool()
	pool.Asset = common.ZECAsset
	pool.BalanceCacao = cosmos.NewUint(10000000000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(10000000 * common.One)
	pool.LPUnits = cosmos.NewUint(10000000000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(s.mgr.Keeper().SetPool(s.ctx, pool), IsNil)
	zecFee, err := zec.CalculateFee(10, 5)
	c.Assert(err, IsNil)
	c.Assert(s.mgr.Keeper().SaveNetworkFee(s.ctx, common.ZECChain, NewNetworkFee(common.ZECChain, 1, zecFee)), IsNil)

	marker := zec.RegtestNetParams.ShieldedSourceMarkerAddress
	testCases := []struct {
		name     string
		gate     int64
		from, to string
		asset    common.Asset
		memo     string
		queueErr string // a native swap is validated when the queue runs
		treasury bool   // no refund; a recovery swap to the treasury is queued
		err      string
		refund   bool
	}{
		{
			name: "1. off: Sapling refund address is used", gate: -1,
			from: zecTestTransparent, to: zecTestSapling, asset: common.ZECAsset,
			memo: fmt.Sprintf("=:c:/%s", zecTestSapling), err: "swap destination address is not the same chain", refund: true,
		},
		{
			name: "2. on: Sapling refund address falls back to the transparent sender", gate: 1,
			from: zecTestTransparent, to: zecTestTransparent, asset: common.ZECAsset,
			memo: fmt.Sprintf("=:c:/%s", zecTestSapling), err: "swap destination address is not the same chain", refund: true,
		},
		{
			name: "3. on: Sapling-only UA refund address falls back to the transparent sender", gate: 1,
			from: zecTestTransparent, to: zecTestTransparent, asset: common.ZECAsset,
			memo: fmt.Sprintf("=:c:/%s", zecTestSaplingOnly), err: "swap destination address is not the same chain", refund: true,
		},
		{
			name: "4. on: shielded source with a Sapling refund address goes to the treasury", gate: 1,
			from: marker, asset: common.ZECAsset,
			memo: fmt.Sprintf("=:c:/%s", zecTestSapling), err: "swap destination address is not the same chain", refund: false,
			treasury: true,
		},
		{
			name: "5. on: shielded source with a UA refund address keeps it (paid on its transparent receiver)", gate: 1,
			from: marker, to: zecTestUA, asset: common.ZECAsset,
			memo: fmt.Sprintf("=:c:/%s", zecTestUA), err: "swap destination address is not the same chain", refund: true,
		},
		{
			name: "6. on: CACAO to a Sapling destination is refunded", gate: 1,
			asset: common.BaseNative,
			memo:  fmt.Sprintf("=:z:%s", zecTestSapling), queueErr: "no transparent receiver",
		},
		{
			name: "7. on: CACAO to a Sapling-only UA destination is refunded", gate: 1,
			asset: common.BaseNative,
			memo:  fmt.Sprintf("=:z:%s", zecTestSaplingOnly), queueErr: "no transparent receiver",
		},
		{
			name: "8. off: CACAO to a Sapling destination swaps", gate: -1,
			asset: common.BaseNative, to: zecTestSapling,
			memo: fmt.Sprintf("=:z:%s", zecTestSapling),
		},
		{
			name: "9. on: CACAO to a UA destination swaps; the item keeps the UA", gate: 1,
			asset: common.BaseNative, to: zecTestUA,
			memo: fmt.Sprintf("=:z:%s", zecTestUA),
		},
	}

	for _, tc := range testCases {
		if tc.gate < 0 {
			_ = s.mgr.Keeper().DeleteMimir(s.ctx, constants.MimirKeyZECSaplingOutputsDisabled)
			s.mgr.Keeper().DeleteAdminMimirLock(s.ctx, constants.MimirKeyZECSaplingOutputsDisabled)
		} else {
			s.mgr.Keeper().SetMimir(s.ctx, constants.MimirKeyZECSaplingOutputsDisabled, tc.gate)
			s.mgr.Keeper().SetAdminMimirLock(s.ctx, constants.MimirKeyZECSaplingOutputsDisabled)
		}
		if tc.asset.IsNative() {
			amt := cosmos.NewUint(100 * common.One * 100)
			err = s.handleDeposit(NewMsgDeposit(common.Coins{common.NewCoin(tc.asset, amt)}, tc.memo, s.signer))
		} else {
			s.tx.FromAddress, err = common.NewAddress(tc.from, v)
			c.Assert(err, IsNil, Commentf(tc.name))
			s.tx.Coins = common.Coins{common.NewCoin(tc.asset, cosmos.NewUint(100*common.One))}
			s.tx.Memo = tc.memo
			err = s.processTx()
		}

		if tc.err == "" {
			c.Assert(err, IsNil, Commentf(tc.name))
			swaps, fetchErr := s.fetchQueue()
			c.Assert(fetchErr, IsNil)
			c.Assert(swaps, HasLen, 1, Commentf(tc.name))
			if tc.queueErr != "" {
				err = s.queueEndBlock()
				c.Assert(err, NotNil, Commentf(tc.name))
				c.Assert(strings.Contains(err.Error(), tc.queueErr), Equals, true, Commentf("%s: %s", tc.name, err))
				// The CACAO is refunded to the sender, no ZEC is paid.
				c.Assert(s.mockTxOutStore.tois, HasLen, 1, Commentf(tc.name))
				c.Assert(s.mockTxOutStore.tois[0].Coin.Asset.IsNativeBase(), Equals, true, Commentf(tc.name))
			} else {
				c.Assert(s.queueEndBlock(), IsNil)
				c.Assert(s.mockTxOutStore.tois, HasLen, 1, Commentf(tc.name))
				c.Assert(s.mockTxOutStore.tois[0].ToAddress.String(), Equals, tc.to, Commentf(tc.name))
			}
		} else {
			c.Assert(err, NotNil, Commentf(tc.name))
			c.Assert(strings.Contains(err.Error(), tc.err), Equals, true, Commentf("%s: %s", tc.name, err))
			if tc.refund {
				c.Assert(s.mockTxOutStore.tois, HasLen, 1, Commentf(tc.name))
				c.Assert(s.mockTxOutStore.tois[0].ToAddress.String(), Equals, tc.to, Commentf(tc.name))
			} else {
				c.Assert(s.mockTxOutStore.tois, HasLen, 0, Commentf(tc.name))
			}
			if tc.treasury {
				hasSwap, swap := firstQueuedSwap(s.ctx, s.mgr)
				c.Assert(hasSwap, Equals, true, Commentf(tc.name))
				c.Check(swap.Destination.Equals(common.TreasuryAddress), Equals, true, Commentf(tc.name))
				c.Check(swap.Tx.Coins[0].Asset.Equals(common.ZECAsset), Equals, true, Commentf(tc.name))
				s.mgr.Keeper().RemoveSwapQueueItem(s.ctx, swap.Tx.ID, 0)
			}
		}
		s.clear()
	}
	_ = s.mgr.Keeper().DeleteMimir(s.ctx, constants.MimirKeyZECSaplingOutputsDisabled)
	s.mgr.Keeper().DeleteAdminMimirLock(s.ctx, constants.MimirKeyZECSaplingOutputsDisabled)
}

// A ZEC MAYAName alias needs a transparent receiver while the switch is on.
func (s *ZECSaplingOutputsSuite) TestMAYANameZECAlias(c *C) {
	for _, tc := range []struct {
		version string
		value   int64
		on      bool
	}{
		{"1.135.4", 1, false},
		{"1.136.0", -1, false},
		{"1.136.0", 1, true},
	} {
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(tc.version))
		setZECSaplingOutputsDisabled(ctx, mgr, tc.value)
		handler := NewManageMAYANameHandler(mgr)
		coin := common.NewCoin(common.BaseAsset(), cosmos.NewUint(1001*common.One))
		acc := GetRandomBech32Addr()
		comment := Commentf("%s %d", tc.version, tc.value)
		for _, dest := range []string{zecTestTransparent, zecTestUA} {
			msg := NewMsgManageMAYAName("zecname", common.ZECChain, common.Address(dest), coin, 0, common.EmptyAsset, cosmos.ZeroUint(), []cosmos.Uint{}, []string{}, acc, acc)
			c.Check(handler.validate(ctx, *msg), IsNil, comment)
		}
		for _, dest := range []string{zecTestSapling, zecTestSaplingOnly} {
			msg := NewMsgManageMAYAName("zecname", common.ZECChain, common.Address(dest), coin, 0, common.EmptyAsset, cosmos.ZeroUint(), []cosmos.Uint{}, []string{}, acc, acc)
			err := handler.validate(ctx, *msg)
			c.Check(err != nil, Equals, tc.on, comment)
		}
	}
}

// The LP affiliate address of a ZEC pool becomes the asset address of the
// affiliate position, so it needs a transparent receiver too.
func (s *ZECSaplingOutputsSuite) TestAddLiquidityAffiliateAddress(c *C) {
	for _, tc := range []struct {
		value int64
		on    bool
	}{{-1, false}, {1, true}} {
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.136.0"))
		setZECSaplingOutputsDisabled(ctx, mgr, tc.value)
		pool := NewPool()
		pool.Asset = common.ZECAsset
		pool.Status = PoolAvailable
		pool.BalanceAsset = cosmos.NewUint(100 * common.One)
		pool.BalanceCacao = cosmos.NewUint(100 * common.One)
		pool.LPUnits = cosmos.NewUint(100 * common.One)
		c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
		handler := NewAddLiquidityHandler(mgr)
		build := func(affiliate string) MsgAddLiquidity {
			tx := common.NewTx(GetRandomTxHash(), common.Address(zecTestTransparent), GetRandomZECAddress(),
				common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(10*common.One))},
				common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(100000))}, "+:ZEC.ZEC")
			return *NewMsgAddLiquidity(tx, common.ZECAsset, cosmos.ZeroUint(), cosmos.NewUint(10*common.One),
				common.NoAddress, common.Address(zecTestTransparent), common.Address(affiliate), cosmos.NewUint(100), GetRandomBech32Addr(), 1)
		}
		comment := Commentf("%d", tc.value)
		for _, aff := range []string{zecTestTransparent, zecTestUA, GetRandomBaseAddress().String()} {
			err := handler.validate(ctx, build(aff))
			c.Check(err == nil || !strings.Contains(err.Error(), "affiliate address"), Equals, true, Commentf("%d %s %v", tc.value, aff, err))
		}
		for _, aff := range []string{zecTestSapling, zecTestSaplingOnly} {
			err := handler.validate(ctx, build(aff))
			c.Check(err != nil && strings.Contains(err.Error(), "affiliate address"), Equals, tc.on, comment)
		}
	}
}

// A reverse swap back to ZEC pays a refund address without a transparent
// receiver nowhere: it falls back to a transparent sender, and to the
// treasury (an error for the caller) when the sender has none either.
func (s *ZECSaplingOutputsSuite) TestReverseSwapRefundFallback(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.136.0"))
	setZECSaplingOutputsDisabled(ctx, mgr, 1)
	for _, asset := range []common.Asset{common.ZECAsset, common.BTCAsset} {
		pool := NewPool()
		pool.Asset = asset
		pool.Status = PoolAvailable
		pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
		pool.BalanceCacao = cosmos.NewUint(1000 * common.One)
		pool.LPUnits = cosmos.NewUint(1000 * common.One)
		c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
	}
	vault := GetRandomVault()
	vault.Coins = common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(10*common.One)))
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)
	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())
	for _, tc := range []struct {
		from, refund, want string
	}{
		{zecTestTransparent, zecTestSapling, zecTestTransparent},
		{zecTestTransparent, zecTestUA, zecTestUA},
		{zec.RegtestNetParams.ShieldedSourceMarkerAddress, zecTestSaplingOnly, ""},
	} {
		inHash := GetRandomTxHash()
		original := ObservedTx{Tx: common.NewTx(inHash, common.Address(tc.from), GetRandomZECAddress(),
			common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(common.One))}, nil,
			"=:BTC.BTC:"+GetRandomBTCAddress().String()+"/"+tc.refund)}
		swapMemo := SwapMemo{RefundAddress: common.Address(tc.refund)}
		toi := TxOutItem{
			Chain: common.BTCChain, InHash: inHash, ToAddress: GetRandomBTCAddress(),
			VaultPubKey: vault.PubKey, Coin: common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One/10)),
			Memo: NewOutboundMemo(inHash).String(),
		}
		err := slasher.sendFailedSwapReverseSwap(ctx, mgr, toi, vault, original, swapMemo)
		comment := Commentf("%s %s", tc.from[:8], tc.refund[:12])
		if tc.want == "" {
			c.Check(err, NotNil, comment)
			continue
		}
		c.Assert(err, IsNil, comment)
		hasSwap, swap := firstQueuedSwap(ctx, mgr)
		c.Assert(hasSwap, Equals, true, comment)
		c.Check(swap.Destination.String(), Equals, tc.want, comment)
		mgr.Keeper().RemoveSwapQueueItem(ctx, swap.Tx.ID, 0)
	}
}

// In a pool ragnarok, an LP whose ZEC asset address has no transparent
// receiver is withdrawn to CACAO while the switch is on, instead of failing on
// every iteration. With the switch off its ZEC share is paid to that address
// as before.
func (s *ZECSaplingOutputsSuite) TestRagnarokLPWithShieldedAssetAddress(c *C) {
	for _, on := range []bool{false, true} {
		ctx, k := setupKeeperForTest(c)
		ctx = ctx.WithBlockHeight(100000)
		na := GetRandomValidatorNode(NodeActive)
		c.Assert(k.SetNodeAccount(ctx, na), IsNil)
		vault := GetRandomVault()
		vault.Coins = common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(100*common.One))}
		c.Assert(k.SetVault(ctx, vault), IsNil)
		pool := NewPool()
		pool.Asset = common.ZECAsset
		pool.BalanceCacao = cosmos.NewUint(1000 * common.One)
		pool.BalanceAsset = cosmos.NewUint(10 * common.One)
		pool.LPUnits = cosmos.NewUint(1600)
		pool.Status = PoolStaged
		c.Assert(k.SetPool(ctx, pool), IsNil)
		lp := LiquidityProvider{
			Asset: common.ZECAsset, CacaoAddress: GetRandomBaseAddress(), AssetAddress: common.Address(zecTestSapling),
			LastAddHeight: 5, Units: pool.LPUnits.QuoUint64(2),
			PendingCacao: cosmos.ZeroUint(), PendingAsset: cosmos.ZeroUint(),
			AssetDepositValue: cosmos.ZeroUint(), CacaoDepositValue: cosmos.ZeroUint(),
		}
		k.SetLiquidityProvider(ctx, lp)
		if on {
			k.SetMimir(ctx, constants.MimirKeyZECSaplingOutputsDisabled, 1)
			k.SetAdminMimirLock(ctx, constants.MimirKeyZECSaplingOutputsDisabled)
		}
		mgr := NewDummyMgrWithKeeper(k)
		networkMgr := newNetworkMgrVCUR(k, mgr.TxOutStore(), mgr.EventMgr())
		c.Assert(networkMgr.withdrawLPs(ctx, pool, na, mgr), Equals, true)

		items, err := mgr.TxOutStore().GetOutboundItems(ctx)
		c.Assert(err, IsNil)
		comment := Commentf("on=%t items=%v", on, items)
		zecItems := 0
		for _, item := range items {
			if item.Chain.Equals(common.ZECChain) {
				zecItems++
			}
		}
		wantZEC := 1
		if on {
			wantZEC = 0
		}
		c.Check(zecItems, Equals, wantZEC, comment)
		left, err := k.GetLiquidityProvider(ctx, common.ZECAsset, lp.CacaoAddress)
		c.Assert(err, IsNil)
		c.Check(left.Units.IsZero(), Equals, true, comment)
	}
}

// A MAYAName ZEC alias stored before the switch (or before 1.135.5) is never
// re-validated. Its preferred-asset payout is refused by the swap validation
// once the switch is on, and the swap queue restores the collector: the
// affiliate keeps the fee and no ZEC outbound is queued.
func (s *ZECSaplingOutputsSuite) TestPreferredAssetPayoutToStoredShieldedAlias(c *C) {
	for _, version := range []string{"1.135.5", "1.136.0"} {
		comment := Commentf("version %s", version)
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(version))
		k := mgr.Keeper()
		pool := NewPool()
		pool.Asset = common.ZECAsset
		pool.BalanceCacao = cosmos.NewUint(1000000 * common.One)
		pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
		pool.LPUnits = cosmos.NewUint(1000000 * common.One)
		pool.Status = PoolAvailable
		c.Assert(k.SetPool(ctx, pool), IsNil)
		c.Assert(k.SaveNetworkFee(ctx, common.ZECChain, NewNetworkFee(common.ZECChain, 1, 10000)), IsNil)
		vault := GetRandomVault()
		vault.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, pool.BalanceAsset))
		c.Assert(k.SetVault(ctx, vault), IsNil)
		name := NewMAYAName("zecold", ctx.BlockHeight()+1000,
			[]MAYANameAlias{{Chain: common.ZECChain, Address: common.Address(zecTestSapling)}},
			common.ZECAsset, GetRandomBech32Addr(), cosmos.ZeroUint(), nil)
		k.SetMAYAName(ctx, name)
		k.SetMimir(ctx, constants.MAYANameGracePeriodBlocks.String(), 0)
		setZECSaplingOutputsDisabled(ctx, mgr, 1)

		amount := uint64(1000 * common.One)
		collector := fundNamedCollector(c, ctx, k, name.Name, amount)
		c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil, comment)
		queued := affiliateIntegrationQueuedSwaps(c, ctx, k)
		c.Assert(queued, HasLen, 1, comment)
		assertNamedAffiliateBalance(c, ctx, k, name.Name, 0)

		queue, err := GetSwapQueue(mgr.GetVersion(), k)
		c.Assert(err, IsNil)
		c.Assert(queue.EndBlock(ctx, mgr), IsNil, comment)

		c.Check(k.HasSwapQueueItem(ctx, queued[0].Tx.ID, 1), Equals, false, comment)
		assertNamedAffiliateBalance(c, ctx, k, name.Name, amount)
		c.Check(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Equal(cosmos.NewUint(amount)), Equals, true, comment)
		items, err := mgr.TxOutStore().GetOutboundItems(ctx)
		c.Assert(err, IsNil)
		c.Check(items, HasLen, 0, comment)
		assertAffiliateIntegrationInvariant(c, ctx, k)
	}
}

// zecRecoveryFixture stores, at 1.136.0 or the given version, a ZEC pool, an
// active vault and the unsigned ZEC outbound item (scheduled at the returned
// height) with its inbound voter, and turns the switch on at a recorded ZEC
// height the observed ZEC height is zecBlocks past. The voter is returned
// for the caller to add actions, completed outbounds and observations.
type zecRecoveryFixture struct {
	ctx         cosmos.Context
	mgr         *Mgrs
	vault       Vault
	item        TxOutItem
	voter       ObservedTxVoter
	txOutHeight int64
	owner       cosmos.AccAddress
}

func newZECRecoveryFixture(c *C, version string, zecBlocks int64, to, memo string) zecRecoveryFixture {
	const switchHeight = 3_700_000
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(version))
	setZECSaplingOutputsDisabled(ctx, mgr, switchHeight)
	c.Assert(mgr.Keeper().SetLastChainHeight(ctx, common.ZECChain, switchHeight+zecBlocks), IsNil)
	owner := GetRandomBech32Addr()
	mgr.Keeper().SetMAYAName(ctx, NewMAYAName("zecaff", 100_000, nil, common.ZECAsset, owner, cosmos.ZeroUint(), nil))

	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	vault := GetRandomVault()
	vault.Type = AsgardVault
	vault.Status = types2.VaultStatus_ActiveVault
	vault.PubKey = na.PubKeySet.Secp256k1
	vault.Membership = []string{na.PubKeySet.Secp256k1.String()}
	vault.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(100*common.One)))
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)
	pool := NewPool()
	pool.Asset = common.ZECAsset
	pool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	txOutHeight := ctx.BlockHeight()
	inHash := GetRandomTxHash()
	outMemo := NewOutboundMemo(inHash).String()
	inboundMemo := ""
	switch memo {
	case "PREFERRED":
		inboundMemo = PreferredAssetSwapMemoPrefix + "-zecaff"
	case "OUT-LONG":
		outMemo += "|" + strings.Repeat("x", 100)
	}
	item := TxOutItem{
		Chain:       common.ZECChain,
		InHash:      inHash,
		VaultPubKey: vault.PubKey,
		ToAddress:   common.Address(to),
		Coin:        common.NewCoin(common.ZECAsset, cosmos.NewUint(1*common.One)),
		Memo:        outMemo,
	}
	txOut := NewTxOut(txOutHeight)
	txOut.TxArray = append(txOut.TxArray, item)
	c.Assert(mgr.Keeper().SetTxOut(ctx, txOut), IsNil)
	inbound := common.NewTx(inHash, GetRandomBaseAddress(), GetRandomBaseAddress(),
		common.Coins{common.NewCoin(common.BaseAsset(), cosmos.NewUint(common.One))}, nil, inboundMemo)
	voter := ObservedTxVoter{
		TxID:            inHash,
		Tx:              NewObservedTx(inbound, txOutHeight, vault.PubKey, txOutHeight),
		Height:          txOutHeight,
		FinalisedHeight: txOutHeight,
		Actions:         []TxOutItem{item},
	}
	return zecRecoveryFixture{ctx: ctx, mgr: mgr, vault: vault, item: item, voter: voter, txOutHeight: txOutHeight, owner: owner}
}

// observeOutbound records an outbound observation of the fixture's inbound
// (the observed link and its txout voter, finalised or not), and returns it.
func (f zecRecoveryFixture) observeOutbound(chain common.Chain, to string, coin common.Coin, finalised bool) common.Tx {
	out := common.NewTx(GetRandomTxHash(), GetRandomBaseAddress(), common.Address(to), common.Coins{coin}, nil, NewOutboundMemo(f.item.InHash).String())
	out.Chain = chain
	outVoter := NewObservedTxVoter(out.ID, []ObservedTx{NewObservedTx(out, f.txOutHeight, f.vault.PubKey, f.txOutHeight)})
	if finalised {
		outVoter.FinalisedHeight = f.txOutHeight + 1
	}
	f.mgr.Keeper().SetObservedTxOutVoter(f.ctx, outVoter)
	f.mgr.Keeper().SetObservedLink(f.ctx, f.item.InHash, out.ID)
	return out
}

// lackSigning stores the voter and runs LackSigning one signing period after
// the item's height. It returns the queued recovery swap, if any, the stored
// item and whether the item was rescheduled to the current height.
func (f zecRecoveryFixture) lackSigning(c *C, comment CommentInterface) (bool, MsgSwap, TxOutItem, bool) {
	f.mgr.Keeper().SetObservedTxInVoter(f.ctx, f.voter)
	signingTransPeriod := f.mgr.Keeper().GetConfigInt64(f.ctx, constants.SigningTransactionPeriod)
	ctx := f.ctx.WithBlockHeight(f.txOutHeight + signingTransPeriod)
	slasher := newSlasherVCUR(f.mgr.Keeper(), f.mgr.EventMgr())
	c.Assert(slasher.LackSigning(ctx, f.mgr), IsNil, comment)
	hasSwap, swap := firstQueuedSwap(ctx, f.mgr)
	stored, err := f.mgr.Keeper().GetTxOut(ctx, f.txOutHeight)
	c.Assert(err, IsNil, comment)
	rescheduled, err := f.mgr.Keeper().GetTxOut(ctx, ctx.BlockHeight())
	c.Assert(err, IsNil, comment)
	return hasSwap, swap, stored.TxArray[0], len(rescheduled.TxArray) == 1
}

// An unpayable ZEC outbound is held back from recovery only by an outbound of
// its inbound that may be its own payout: a completed or observed outbound on
// another chain or asset, or to another destination (an affiliate fee, a
// partial refund), does not hold it back, nor does the paid half of a payout
// split across vaults. A matching or unreadable observation still does, and
// the item is then left owed, unrescheduled, as before.
func (s *ZECSaplingOutputsSuite) TestLackSigningZECRecoveryInProgressGuard(c *C) {
	cacaoCoin := common.NewCoin(common.BaseAsset(), cosmos.NewUint(common.One))
	halfZEC := common.NewCoin(common.ZECAsset, cosmos.NewUint(common.One/2))
	for _, tc := range []struct {
		name      string
		to        string
		memo      string
		setup     func(f *zecRecoveryFixture)
		recovered bool
	}{
		{name: "no other outbound", to: zecTestSapling, memo: "OUT", setup: func(f *zecRecoveryFixture) {}, recovered: true},
		{
			name: "affiliate fee paid in CACAO", to: zecTestSapling, memo: "OUT", recovered: true,
			setup: func(f *zecRecoveryFixture) {
				fee := TxOutItem{Chain: common.BASEChain, InHash: f.item.InHash, ToAddress: GetRandomBaseAddress(), Coin: cacaoCoin}
				f.voter.Actions = append([]TxOutItem{fee}, f.voter.Actions...)
				out := common.NewTx(GetRandomTxHash(), GetRandomBaseAddress(), fee.ToAddress, common.Coins{cacaoCoin}, nil, "")
				out.Chain = common.BASEChain
				f.voter.OutTxs = append(f.voter.OutTxs, out)
			},
		},
		{
			name: "affiliate fee paid in ZEC to a transparent address", to: zecTestSapling, memo: "OUT", recovered: true,
			setup: func(f *zecRecoveryFixture) {
				fee := TxOutItem{Chain: common.ZECChain, InHash: f.item.InHash, ToAddress: zecTestTransparent, Coin: halfZEC}
				f.voter.Actions = append([]TxOutItem{fee}, f.voter.Actions...)
				f.voter.OutTxs = append(f.voter.OutTxs, f.observeOutbound(common.ZECChain, zecTestTransparent, halfZEC, true))
			},
		},
		{
			name: "partial refund of a streaming swap paid", to: zecTestSapling, memo: "OUT", recovered: true,
			setup: func(f *zecRecoveryFixture) {
				sender := GetRandomBaseAddress()
				refund := TxOutItem{Chain: common.BASEChain, InHash: f.item.InHash, ToAddress: sender, Coin: cacaoCoin, Memo: NewRefundMemo(f.item.InHash).String()}
				f.voter.Actions = append(f.voter.Actions, refund)
				out := common.NewTx(GetRandomTxHash(), GetRandomBaseAddress(), sender, common.Coins{cacaoCoin}, nil, refund.Memo)
				out.Chain = common.BASEChain
				f.voter.OutTxs = append(f.voter.OutTxs, out)
			},
		},
		{
			name: "split-vault payout: the other half paid", to: zecTestSapling, memo: "OUT", recovered: true,
			setup: func(f *zecRecoveryFixture) {
				other := f.item
				other.VaultPubKey = GetRandomPubKey()
				other.Coin = halfZEC
				f.voter.Actions = append(f.voter.Actions, other)
				f.voter.OutTxs = append(f.voter.OutTxs, f.observeOutbound(common.ZECChain, zecTestSapling, halfZEC, true))
			},
		},
		{
			name: "split-vault payout: both halves paid or in flight", to: zecTestSapling, memo: "OUT", recovered: false,
			setup: func(f *zecRecoveryFixture) {
				other := f.item
				other.VaultPubKey = GetRandomPubKey()
				other.Coin = halfZEC
				f.voter.Actions = append(f.voter.Actions, other)
				f.voter.OutTxs = append(f.voter.OutTxs, f.observeOutbound(common.ZECChain, zecTestSapling, halfZEC, true))
				f.observeOutbound(common.ZECChain, zecTestSapling, f.item.Coin, false)
			},
		},
		{
			name: "matching observation in flight", to: zecTestSapling, memo: "OUT", recovered: false,
			setup: func(f *zecRecoveryFixture) {
				f.observeOutbound(common.ZECChain, zecTestSapling, f.item.Coin, false)
			},
		},
		{
			name: "matching completed outbound", to: zecTestSapling, memo: "OUT", recovered: false,
			setup: func(f *zecRecoveryFixture) {
				f.voter.OutTxs = append(f.voter.OutTxs, f.observeOutbound(common.ZECChain, zecTestSapling, f.item.Coin, true))
			},
		},
		{
			name: "observation paying the destination's transparent receiver", to: zecTestUA, memo: "OUT-LONG", recovered: false,
			setup: func(f *zecRecoveryFixture) {
				f.observeOutbound(common.ZECChain, zecTestUATransparent, f.item.Coin, false)
			},
		},
		{
			name: "unreadable observation", to: zecTestSapling, memo: "OUT", recovered: false,
			setup: func(f *zecRecoveryFixture) {
				f.mgr.Keeper().SetObservedLink(f.ctx, f.item.InHash, GetRandomTxHash())
			},
		},
	} {
		comment := Commentf(tc.name)
		f := newZECRecoveryFixture(c, "1.136.0", 50, tc.to, tc.memo)
		tc.setup(&f)
		hasSwap, swap, stored, rescheduled := f.lackSigning(c, comment)
		c.Check(hasSwap, Equals, tc.recovered, comment)
		c.Check(rescheduled, Equals, false, comment)
		if tc.recovered && hasSwap {
			c.Check(swap.Destination.Equals(common.TreasuryAddress), Equals, true, comment)
			c.Check(swap.Tx.Coins[0].Equals(f.item.Coin), Equals, true, comment)
			c.Check(stored.OutHash.Equals(common.BlankTxID), Equals, true, comment)
		} else {
			// Left owed at its height, as the in-progress guard always did.
			c.Check(stored.OutHash.IsEmpty(), Equals, true, comment)
		}
	}
}

// With MaxOutboundAttempts reached, an unpayable ZEC outbound is still only
// recovered once zecSaplingOutputsRecoveryReady (the pre-switch attempts have
// expired and ZEC trading is not halted), and by the ZEC recovery (a
// MAYAName preferred-asset payout goes to the owner): until then it is
// rescheduled. A payable ZEC outbound keeps the generic max-attempts recovery.
func (s *ZECSaplingOutputsSuite) TestLackSigningZECMaxOutboundAttempts(c *C) {
	for _, tc := range []struct {
		version   string
		zecBlocks int64
		to        string
		memo      string
		halt      bool
		recovered bool
	}{
		{"1.135.5", 49, zecTestSapling, "OUT", false, false},
		{"1.136.0", 49, zecTestSapling, "OUT", false, false},
		{"1.136.0", 49, zecTestSapling, "PREFERRED", false, false},
		{"1.136.0", 50, zecTestSapling, "OUT", true, false},
		{"1.136.0", 50, zecTestSapling, "PREFERRED", true, false},
		{"1.135.5", 50, zecTestSapling, "OUT", false, true},
		{"1.136.0", 50, zecTestSapling, "PREFERRED", false, true},
		{"1.136.0", 49, zecTestTransparent, "OUT", false, true}, // payable: generic recovery
	} {
		comment := Commentf("%s +%d %s %s halt=%t", tc.version, tc.zecBlocks, tc.to[:16], tc.memo, tc.halt)
		f := newZECRecoveryFixture(c, tc.version, tc.zecBlocks, tc.to, tc.memo)
		f.mgr.Keeper().SetMimir(f.ctx, constants.MaxOutboundAttempts.String(), 3)
		signingTransPeriod := f.mgr.Keeper().GetConfigInt64(f.ctx, constants.SigningTransactionPeriod)
		f.voter.FinalisedHeight = f.txOutHeight - 3*signingTransPeriod
		if tc.halt {
			f.mgr.Keeper().SetMimir(f.ctx, "HaltZECTrading", 1)
		}
		hasSwap, swap, stored, rescheduled := f.lackSigning(c, comment)
		c.Check(hasSwap, Equals, tc.recovered, comment)
		c.Check(stored.OutHash.Equals(common.BlankTxID), Equals, true, comment)
		c.Check(rescheduled, Equals, !tc.recovered, comment)
		if tc.recovered && hasSwap {
			destination := common.TreasuryAddress
			if tc.memo == "PREFERRED" {
				destination = common.Address(f.owner.String())
			}
			c.Check(swap.Destination.Equals(destination), Equals, true, comment)
		}
	}
}

// A ZEC deposit from a shielded sender without a transparent refund address
// is recovered to the treasury by a swap. While trading is halted the swap is
// queued and held: the deposit stays counted as owed (no oversolvency
// surplus), nothing is refunded, and the swap runs exactly once when trading
// resumes.
func (s *ZECSaplingOutputsSuite) TestUnrefundableZECHeldWhileTradingHalted(c *C) {
	for _, tc := range []struct {
		version string
		halt    string
	}{
		{"1.135.5", "HaltTrading"},
		{"1.135.5", "HaltZECTrading"},
		{"1.136.0", "HaltTrading"},
		{"1.136.0", "HaltZECTrading"},
	} {
		comment := Commentf("%s %s", tc.version, tc.halt)
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(tc.version))
		k := mgr.Keeper()
		setZECSaplingOutputsDisabled(ctx, mgr, 1)
		pool := NewPool()
		pool.Asset = common.ZECAsset
		pool.BalanceCacao = cosmos.NewUint(100_000 * common.One)
		pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
		pool.LPUnits = cosmos.NewUint(100_000 * common.One)
		pool.Status = PoolAvailable
		c.Assert(k.SetPool(ctx, pool), IsNil)
		c.Assert(k.SaveNetworkFee(ctx, common.ZECChain, NewNetworkFee(common.ZECChain, 1, 10000)), IsNil)
		FundModule(c, ctx, k, AsgardName, 100_000*common.One)

		deposit := common.NewCoin(common.ZECAsset, cosmos.NewUint(common.One))
		vault := GetRandomVault()
		vault.Type = AsgardVault
		vault.Status = types2.VaultStatus_ActiveVault
		vault.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, pool.BalanceAsset.Add(deposit.Amount)))
		c.Assert(k.SetVault(ctx, vault), IsNil)
		vaultAddr, err := vault.GetAddress(common.ZECChain)
		c.Assert(err, IsNil)

		k.SetMimir(ctx, tc.halt, 1)
		inbound := common.NewTx(GetRandomTxHash(), common.Address(zec.RegtestNetParams.ShieldedSourceMarkerAddress), vaultAddr,
			common.Coins{deposit}, common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(10000))},
			fmt.Sprintf("=:c:/%s", zecTestSapling))
		inbound.Chain = common.ZECChain
		observed := NewObservedTx(inbound, ctx.BlockHeight(), vault.PubKey, ctx.BlockHeight())
		c.Assert(refundTx(ctx, observed, mgr, CodeSwapFail, "trading halted", ""), IsNil, comment)

		zecSurplus := func() int64 {
			net := newNetworkMgrVCUR(k, mgr.TxOutStore(), mgr.EventMgr())
			surpluses, solvencyErr := net.calculateNetworkSolvency(ctx, mgr)
			c.Assert(solvencyErr, IsNil, comment)
			for _, sa := range surpluses {
				if sa.Asset.Equals(common.ZECAsset) {
					return sa.Amount.Int64()
				}
			}
			return 0
		}
		hasSwap, swap := firstQueuedSwap(ctx, mgr)
		c.Assert(hasSwap, Equals, true, comment)
		c.Check(swap.Destination.Equals(common.TreasuryAddress), Equals, true, comment)
		c.Check(swap.Tx.Coins[0].Equals(deposit), Equals, true, comment)
		c.Check(zecSurplus(), Equals, int64(0), comment)

		queue, err := GetSwapQueue(mgr.GetVersion(), k)
		c.Assert(err, IsNil)
		// Held while trading is halted: nothing swapped or refunded.
		for i := 0; i < 2; i++ {
			ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1)
			c.Assert(queue.EndBlock(ctx, mgr), IsNil, comment)
			c.Check(k.HasSwapQueueItem(ctx, swap.Tx.ID, 0), Equals, true, comment)
			c.Check(zecSurplus(), Equals, int64(0), comment)
		}
		items, err := mgr.TxOutStore().GetOutboundItems(ctx)
		c.Assert(err, IsNil)
		c.Check(items, HasLen, 0, comment)

		// Trading resumes: swapped once into the pool, for the treasury.
		k.SetMimir(ctx, tc.halt, 0)
		for i := 0; i < 2; i++ {
			ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1)
			c.Assert(queue.EndBlock(ctx, mgr), IsNil, comment)
			c.Check(k.HasSwapQueueItem(ctx, swap.Tx.ID, 0), Equals, false, comment)
			after, poolErr := k.GetPool(ctx, common.ZECAsset)
			c.Assert(poolErr, IsNil)
			c.Check(after.BalanceAsset.Equal(pool.BalanceAsset.Add(deposit.Amount)), Equals, true, Commentf("%s: %s", tc.version, after.BalanceAsset))
			c.Check(zecSurplus(), Equals, int64(0), comment)
		}
	}
}
