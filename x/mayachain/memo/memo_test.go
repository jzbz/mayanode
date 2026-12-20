package mayachain

import (
	"fmt"
	"math/big"
	"os"
	"strings"
	"testing"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/simapp"
	"github.com/cosmos/cosmos-sdk/store"
	"github.com/tendermint/tendermint/libs/log"
	. "gopkg.in/check.v1"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	capabilitykeeper "github.com/cosmos/cosmos-sdk/x/capability/keeper"
	capabilitytypes "github.com/cosmos/cosmos-sdk/x/capability/types"
	paramskeeper "github.com/cosmos/cosmos-sdk/x/params/keeper"
	paramstypes "github.com/cosmos/cosmos-sdk/x/params/types"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	upgradekeeper "github.com/cosmos/cosmos-sdk/x/upgrade/keeper"
	ibctransferkeeper "github.com/cosmos/ibc-go/v2/modules/apps/transfer/keeper"
	ibctransfertypes "github.com/cosmos/ibc-go/v2/modules/apps/transfer/types"
	ibccoreclienttypes "github.com/cosmos/ibc-go/v2/modules/core/02-client/types"
	ibcconnectiontypes "github.com/cosmos/ibc-go/v2/modules/core/03-connection/types"
	ibchost "github.com/cosmos/ibc-go/v2/modules/core/24-host"
	ibckeeper "github.com/cosmos/ibc-go/v2/modules/core/keeper"
	tmproto "github.com/tendermint/tendermint/proto/tendermint/types"
	dbm "github.com/tendermint/tm-db"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	kv1 "gitlab.com/mayachain/mayanode/x/mayachain/keeper/v1"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type MemoSuite struct {
	ctx sdk.Context
	k   keeper.Keeper
}

func TestPackage(t *testing.T) { TestingT(t) }

var _ = Suite(&MemoSuite{})

func (s *MemoSuite) SetUpSuite(c *C) {
	types.SetupConfigForTest()
	keyThorchain := cosmos.NewKVStoreKey(types.StoreKey)
	types.SetupConfigForTest()
	keyAcc := cosmos.NewKVStoreKey(authtypes.StoreKey)
	keyBank := cosmos.NewKVStoreKey(banktypes.StoreKey)
	keyIBC := cosmos.NewKVStoreKey(ibctransfertypes.StoreKey)
	keyIBCHost := cosmos.NewKVStoreKey(ibchost.StoreKey)
	keyCap := cosmos.NewKVStoreKey(capabilitytypes.StoreKey)
	keyParams := cosmos.NewKVStoreKey(paramstypes.StoreKey)
	tkeyParams := cosmos.NewTransientStoreKey(paramstypes.TStoreKey)
	memKeys := sdk.NewMemoryStoreKeys(capabilitytypes.MemStoreKey)

	db := dbm.NewMemDB()
	ms := store.NewCommitMultiStore(db)
	ms.MountStoreWithDB(keyAcc, cosmos.StoreTypeIAVL, db)
	ms.MountStoreWithDB(keyParams, cosmos.StoreTypeIAVL, db)
	ms.MountStoreWithDB(keyThorchain, cosmos.StoreTypeIAVL, db)
	ms.MountStoreWithDB(keyBank, cosmos.StoreTypeIAVL, db)
	ms.MountStoreWithDB(keyCap, cosmos.StoreTypeIAVL, db)
	ms.MountStoreWithDB(keyIBCHost, cosmos.StoreTypeIAVL, db)
	ms.MountStoreWithDB(keyIBC, cosmos.StoreTypeIAVL, db)
	ms.MountStoreWithDB(tkeyParams, cosmos.StoreTypeTransient, db)
	err := ms.LoadLatestVersion()
	c.Assert(err, IsNil)

	s.ctx = cosmos.NewContext(ms, tmproto.Header{ChainID: "mayachain"}, false, log.NewNopLogger())
	s.ctx = s.ctx.WithBlockHeight(18)
	legacyCodec := types.MakeTestCodec()
	marshaler := simapp.MakeTestEncodingConfig().Marshaler

	pk := paramskeeper.NewKeeper(marshaler, legacyCodec, keyParams, tkeyParams)
	pkt := ibctransfertypes.ParamKeyTable().RegisterParamSet(&ibccoreclienttypes.Params{}).RegisterParamSet(&ibcconnectiontypes.Params{})
	pk.Subspace(ibctransfertypes.ModuleName).WithKeyTable(pkt)
	sSIBC, _ := pk.GetSubspace(ibctransfertypes.ModuleName)
	ak := authkeeper.NewAccountKeeper(marshaler, keyAcc, pk.Subspace(authtypes.ModuleName), authtypes.ProtoBaseAccount, map[string][]string{
		types.ModuleName:            {authtypes.Minter, authtypes.Burner},
		ibctransfertypes.ModuleName: {authtypes.Minter, authtypes.Burner},
		types.AsgardName:            {},
		types.BondName:              {},
		types.ReserveName:           {},
		types.MayaFund:              {},
		types.CACAOPoolName:         {},
		types.MayaAutoBuyerName:     {},
		types.POLReserveName:        {},
	})

	bk := bankkeeper.NewBaseKeeper(marshaler, keyBank, ak, pk.Subspace(banktypes.ModuleName), nil)
	ck := capabilitykeeper.NewKeeper(marshaler, keyCap, memKeys[capabilitytypes.MemStoreKey])
	scopedIBCKeeper := ck.ScopeToModule(ibchost.ModuleName)
	scopedTransferKeeper := ck.ScopeToModule(ibctransfertypes.ModuleName)
	ck.Seal()
	IBCKeeper := ibckeeper.NewKeeper(marshaler, keyIBCHost, sSIBC, stakingkeeper.Keeper{}, upgradekeeper.Keeper{}, scopedIBCKeeper)
	ibck := ibctransferkeeper.NewKeeper(marshaler, keyIBC, sSIBC, IBCKeeper.ChannelKeeper, &IBCKeeper.PortKeeper, ak, bk, scopedTransferKeeper)
	ibck.SetParams(s.ctx, ibctransfertypes.Params{})
	c.Assert(bk.MintCoins(s.ctx, types.ModuleName, cosmos.Coins{
		cosmos.NewCoin(common.BaseAsset().Native(), cosmos.NewInt(200_000_000_00000000)),
	}), IsNil)
	s.k = kv1.NewKVStore(marshaler, bk, ak, ibck, keyThorchain, types.GetCurrentVersion())
	err = s.k.SaveNetworkFee(s.ctx, common.BNBChain, types.NetworkFee{
		Chain:              common.BNBChain,
		TransactionSize:    1,
		TransactionFeeRate: 37500,
	})
	c.Assert(err, IsNil)
	err = s.k.SaveNetworkFee(s.ctx, common.BASEChain, types.NetworkFee{
		Chain:              common.BASEChain,
		TransactionSize:    1,
		TransactionFeeRate: 2_000000,
	})

	c.Assert(err, IsNil)
	os.Setenv("NET", "mocknet")
}

func (s *MemoSuite) TestTxType(c *C) {
	for _, trans := range []TxType{TxAdd, TxWithdraw, TxSwap, TxOutbound, TxDonate, TxBond, TxUnbond, TxLeave} {
		tx, err := StringToTxType(trans.String())
		c.Assert(err, IsNil)
		c.Check(tx, Equals, trans)
		c.Check(tx.IsEmpty(), Equals, false)
	}
}

func (s *MemoSuite) TestParseWithAbbreviated(c *C) {
	ctx := s.ctx
	k := s.k

	// happy paths
	memo, err := ParseMemoWithMAYANames(ctx, k, "d:"+common.BaseAsset().String())
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxDonate), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.IsInbound(), Equals, true)
	c.Check(memo.IsInternal(), Equals, false)
	c.Check(memo.IsOutbound(), Equals, false)

	memo, err = ParseMemoWithMAYANames(ctx, k, "+:"+common.BaseAsset().String())
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxAdd), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.IsInbound(), Equals, true)
	c.Check(memo.IsInternal(), Equals, false)
	c.Check(memo.IsOutbound(), Equals, false)

	_, err = ParseMemoWithMAYANames(ctx, k, "add:BTC.BTC:tbnb1yeuljgpkg2c2qvx3nlmgv7gvnyss6ye2u8rasf:xxxx")
	c.Assert(err.Error(), Equals, "MEMO: add:BTC.BTC:tbnb1yeuljgpkg2c2qvx3nlmgv7gvnyss6ye2u8rasf:xxxx\n"+"PARSE FAILURE(S): cannot parse 'xxxx' as an Address: xxxx is not recognizable")

	baseAddr := types.GetRandomBaseAddress()
	name := types.NewMAYAName("xxxx", 50, []types.MAYANameAlias{{Chain: common.BASEChain, Address: baseAddr}}, common.EmptyAsset, nil, cosmos.ZeroUint(), nil)
	name.Owner, _ = baseAddr.AccAddress()
	k.SetMAYAName(ctx, name)

	_, err = ParseMemoWithMAYANames(ctx, k, "add:BTC.BTC:tbnb1yeuljgpkg2c2qvx3nlmgv7gvnyss6ye2u8rasf:xxxx")
	c.Assert(err, IsNil)

	memo, err = ParseMemoWithMAYANames(ctx, k, fmt.Sprintf("-:%s:25", common.BaseAsset().String()))
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxWithdraw), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetAmount().Uint64(), Equals, uint64(25), Commentf("%d", memo.GetAmount().Uint64()))
	c.Check(memo.IsInbound(), Equals, true)
	c.Check(memo.IsInternal(), Equals, false)
	c.Check(memo.IsOutbound(), Equals, false)

	memo, err = ParseMemoWithMAYANames(ctx, k, "=:c:bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6:87e7")
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxSwap), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetDestination().String(), Equals, "bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Log(memo.GetSlipLimit().Uint64())
	c.Check(memo.GetSlipLimit().Equal(cosmos.NewUint(870000000)), Equals, true)
	c.Check(memo.IsInbound(), Equals, true)
	c.Check(memo.IsInternal(), Equals, false)
	c.Check(memo.IsOutbound(), Equals, false)
	c.Check(memo.GetAsset().String(), Equals, "MAYA.CACAO")

	// trade account unit tests
	trAccAddr := types.GetRandomBech32Addr()
	memo, err = ParseMemoWithMAYANames(ctx, k, fmt.Sprintf("trade+:%s", trAccAddr))
	c.Assert(err, IsNil)
	tr1, ok := memo.(TradeAccountDepositMemo)
	c.Assert(ok, Equals, true)
	c.Check(tr1.GetAccAddress().Equals(trAccAddr), Equals, true)

	bnbAddr := types.GetRandomBNBAddress()
	memo, err = ParseMemoWithMAYANames(ctx, k, fmt.Sprintf("trade-:%s", bnbAddr))
	c.Assert(err, IsNil)
	tr2, ok := memo.(TradeAccountWithdrawalMemo)
	c.Assert(ok, Equals, true)
	fmt.Println(tr2)
	c.Check(tr2.GetAddress().Equals(bnbAddr), Equals, true)

	// custom refund address
	refundAddr := types.GetRandomBaseAddress()
	memo, err = ParseMemoWithMAYANames(ctx, k, fmt.Sprintf("=:b:bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6/%s:87e7", refundAddr.String()))
	c.Assert(err, IsNil)
	c.Check(memo.GetDestination().String(), Equals, "bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Check(memo.GetRefundAddress().String(), Equals, refundAddr.String())

	// if refund address is present, but destination is not, should work
	_, err = ParseMemoWithMAYANames(ctx, k, fmt.Sprintf("=:b:/%s:87e7", refundAddr.String()))
	c.Assert(err, IsNil)

	memo, err = ParseMemoWithMAYANames(ctx, k, "=:"+common.BaseAsset().String()+":bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxSwap), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetDestination().String(), Equals, "bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Check(memo.GetSlipLimit().Uint64(), Equals, uint64(0))
	c.Check(memo.IsInbound(), Equals, true)

	memo, err = ParseMemoWithMAYANames(ctx, k, "=:"+common.BaseAsset().String()+":bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6:")
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxSwap), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetDestination().String(), Equals, "bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Check(memo.GetSlipLimit().Equal(cosmos.ZeroUint()), Equals, true)

	memo, err = ParseMemoWithMAYANames(ctx, k, "=:"+common.BaseAsset().String()+":bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6::::123:0x2354234523452345:1234444")
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxSwap), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetDestination().String(), Equals, "bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Check(memo.GetSlipLimit().Equal(cosmos.ZeroUint()), Equals, true)
	c.Check(memo.GetDexAggregator(), Equals, "123")
	c.Check(memo.GetDexTargetAddress(), Equals, "0x2354234523452345")
	c.Check(memo.GetDexTargetLimit().Equal(cosmos.NewUint(1234444)), Equals, true)

	// test dex agg limit with scientific notation - long number
	memo, err = ParseMemoWithMAYANames(ctx, k, "=:"+common.BaseAsset().String()+":bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6::::123:0x2354234523452345:1425e18")
	c.Assert(err, IsNil)
	c.Check(memo.GetDexTargetLimit().Equal(cosmos.NewUintFromString("1425000000000000000000")), Equals, true) // noting the large number overflows `cosmos.NewUint`

	memo, err = ParseMemoWithMAYANames(ctx, k, "OUT:MUKVQILIHIAUSEOVAXBFEZAJKYHFJYHRUUYGQJZGFYBYVXCXYNEMUOAIQKFQLLCX")
	c.Assert(err, IsNil)
	c.Check(memo.IsType(TxOutbound), Equals, true, Commentf("%s", memo.GetType()))
	c.Check(memo.IsOutbound(), Equals, true)
	c.Check(memo.IsInbound(), Equals, false)
	c.Check(memo.IsInternal(), Equals, false)

	memo, err = ParseMemoWithMAYANames(ctx, k, "REFUND:MUKVQILIHIAUSEOVAXBFEZAJKYHFJYHRUUYGQJZGFYBYVXCXYNEMUOAIQKFQLLCX")
	c.Assert(err, IsNil)
	c.Check(memo.IsType(TxRefund), Equals, true)
	c.Check(memo.IsOutbound(), Equals, true)

	memo, err = ParseMemoWithMAYANames(ctx, k, "leave:whatever")
	c.Assert(err, NotNil)
	c.Check(memo.IsType(TxLeave), Equals, true)

	addr := types.GetRandomBech32Addr()
	memo, err = ParseMemoWithMAYANames(ctx, k, fmt.Sprintf("leave:%s", addr.String()))
	c.Assert(err, IsNil)
	c.Check(memo.IsType(TxLeave), Equals, true)
	c.Check(memo.GetAccAddress().String(), Equals, addr.String())

	memo, err = ParseMemoWithMAYANames(ctx, k, "yggdrasil+:30")
	c.Assert(err, IsNil)
	c.Check(memo.IsType(TxYggdrasilFund), Equals, true)
	c.Check(memo.IsInbound(), Equals, false)
	c.Check(memo.IsInternal(), Equals, true)
	memo, err = ParseMemoWithMAYANames(ctx, k, "yggdrasil-:30")
	c.Assert(err, IsNil)
	c.Check(memo.IsType(TxYggdrasilReturn), Equals, true)
	c.Check(memo.IsInternal(), Equals, true)
	memo, err = ParseMemoWithMAYANames(ctx, k, "migrate:100")
	c.Assert(err, IsNil)
	c.Check(memo.IsType(TxMigrate), Equals, true)
	c.Check(memo.IsInternal(), Equals, true)

	memo, err = ParseMemoWithMAYANames(ctx, k, "ragnarok:100")
	c.Assert(err, IsNil)
	c.Check(memo.IsType(TxRagnarok), Equals, true)
	c.Check(memo.IsOutbound(), Equals, true)

	memo, err = ParseMemoWithMAYANames(ctx, k, "reserve")
	c.Check(err, IsNil)
	c.Check(memo.IsType(TxReserve), Equals, true)
	c.Check(memo.IsInbound(), Equals, true)
	c.Check(memo.IsInternal(), Equals, false)
	c.Check(memo.IsOutbound(), Equals, false)

	memo, err = ParseMemoWithMAYANames(ctx, k, "noop")
	c.Check(err, IsNil)
	c.Check(memo.IsType(TxNoOp), Equals, true)
	c.Check(memo.IsInbound(), Equals, true)
	c.Check(memo.IsInternal(), Equals, false)
	c.Check(memo.IsOutbound(), Equals, false)

	memo, err = ParseMemoWithMAYANames(ctx, k, "noop:novault")
	c.Check(err, IsNil)
	c.Check(memo.IsType(TxNoOp), Equals, true)
	c.Check(memo.IsInbound(), Equals, true)
	c.Check(memo.IsInternal(), Equals, false)
	c.Check(memo.IsOutbound(), Equals, false)

	addr1 := types.GetRandomBaseAddress()
	addr2 := types.GetRandomBaseAddress()
	memo, err = ParseMemoWithMAYANames(ctx, k, fmt.Sprintf("unbond:::%s:%s", addr1.String(), addr2.String()))
	c.Check(err, IsNil)
	c.Check(memo.IsType(TxUnbond), Equals, true)
	c.Check(memo.GetAsset().String(), Equals, common.EmptyAsset.String())
	c.Check(memo.GetAccAddress().String(), Equals, addr1.String())

	// register mayaname t
	mayaname := types.NewMAYAName("t", 50, []types.MAYANameAlias{{Chain: common.BASEChain, Address: baseAddr}}, common.EmptyAsset, nil, cosmos.ZeroUint(), nil)
	k.SetMAYAName(ctx, mayaname)
	_, err = ParseMemoWithMAYANames(ctx, k, "+:BSC/BNB::t:15")
	c.Assert(err, IsNil)
	// register mayaname t1
	mayaname = types.NewMAYAName("t1", 50, []types.MAYANameAlias{{Chain: common.BASEChain, Address: baseAddr}}, common.EmptyAsset, nil, cosmos.NewUint(0), nil)
	k.SetMAYAName(ctx, mayaname)
	_, err = ParseMemoWithMAYANames(ctx, k, "+:BSC/BNB::t1:15")
	c.Assert(err, IsNil)

	// test multiple affiliates
	ms := "=:e:0x90f2b1ae50e6018230e90a33f98c7844a0ab635a::t/t1/t2:10/20/30"
	_, err = ParseMemoWithMAYANames(ctx, k, ms)
	c.Assert(err, NotNil) // t2 not registered yet
	// register mayaname t2
	mayaname = types.NewMAYAName("t2", 50, []types.MAYANameAlias{{Chain: common.BASEChain, Address: baseAddr}}, common.EmptyAsset, nil, cosmos.NewUint(2), nil)
	k.SetMAYAName(ctx, mayaname)
	memo, err = ParseMemoWithMAYANames(ctx, k, ms)
	c.Assert(err, IsNil)
	c.Check(len(memo.GetAffiliates()), Equals, 3)
	c.Check(len(memo.GetAffiliatesBasisPoints()), Equals, 3)
	c.Check(memo.GetAffiliates()[0], Equals, "t")
	c.Check(memo.GetAffiliatesBasisPoints()[0].Uint64(), Equals, uint64(10))
	c.Check(memo.GetAffiliates()[1], Equals, "t1")
	c.Check(memo.GetAffiliatesBasisPoints()[1].Uint64(), Equals, uint64(20))
	c.Check(memo.GetAffiliates()[2], Equals, "t2")
	c.Check(memo.GetAffiliatesBasisPoints()[2].Uint64(), Equals, uint64(30))

	// mayanames + cacao addrs
	affCacao := types.GetRandomBaseAddress()
	ms = fmt.Sprintf("=:e:0x90f2b1ae50e6018230e90a33f98c7844a0ab635a::t/%s/t2:10/20/30", affCacao.String())
	memo, err = ParseMemoWithMAYANames(ctx, k, ms)
	c.Assert(err, IsNil)
	c.Check(memo.GetAffiliatesBasisPoints()[0].Uint64(), Equals, uint64(10))
	c.Check(memo.GetAffiliates()[1], Equals, affCacao.String())
	c.Check(memo.GetAffiliatesBasisPoints()[1].Uint64(), Equals, uint64(20))
	c.Check(memo.GetAffiliates()[2], Equals, "t2")
	c.Check(memo.GetAffiliatesBasisPoints()[2].Uint64(), Equals, uint64(30))

	// one affiliate bps is defined, it should apply to the first affiliate and any additional address affiliates
	ms = fmt.Sprintf("=:e:0x90f2b1ae50e6018230e90a33f98c7844a0ab635a::t/t1/t2/%s:10", kv1.GetRandomBaseAddress())
	memo, err = ParseMemoWithMAYANames(ctx, k, ms)
	c.Assert(err, IsNil)
	c.Check(memo.GetAffiliatesBasisPoints()[0].Uint64(), Equals, uint64(10))
	c.Check(memo.GetAffiliatesBasisPoints()[1].Uint64(), Equals, uint64(0))
	c.Check(memo.GetAffiliatesBasisPoints()[2].Uint64(), Equals, uint64(2))
	c.Check(memo.GetAffiliatesBasisPoints()[3].Uint64(), Equals, uint64(10))

	// affiliates + bps mismatch
	ms = "=:e:0x90f2b1ae50e6018230e90a33f98c7844a0ab635a::t/t1/t2:10/20"
	_, err = ParseMemoWithMAYANames(ctx, k, ms)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "affiliate mayanames and affiliate fee bps count mismatch"), Equals, true)

	// total affiliate fee too high
	ms = "=:e:0x90f2b1ae50e6018230e90a33f98c7844a0ab635a::t/t1/t2:10000/10000/10000"
	_, err = ParseMemoWithMAYANames(ctx, k, ms)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "total affiliate fee basis points must not exceed"), Equals, true)

	// test streaming swap
	memo, err = ParseMemoWithMAYANames(ctx, k, "=:"+common.BaseAsset().String()+":bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6:1200/10/20")
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxSwap), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetDestination().String(), Equals, "bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Check(memo.GetSlipLimit().Equal(cosmos.NewUint(1200)), Equals, true)
	c.Check(memo.IsInbound(), Equals, true)
	c.Check(memo.IsInternal(), Equals, false)
	c.Check(memo.IsOutbound(), Equals, false)
	swapMemo, ok := memo.(SwapMemo)
	c.Assert(ok, Equals, true)
	c.Check(swapMemo.GetStreamQuantity(), Equals, uint64(20), Commentf("%d", swapMemo.GetStreamQuantity()))
	c.Check(swapMemo.GetStreamInterval(), Equals, uint64(10))
	c.Check(swapMemo.String(), Equals, "=:MAYA.CACAO:bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6:1200/10/20")

	// test streaming swap
	memo, err = ParseMemoWithMAYANames(ctx, k, "=:"+common.ETHAsset.String()+":0xe3c64974c78f5693bd2bc68b3221d58df5c6e877:0/1")
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.ETHAsset.String())
	c.Check(memo.IsType(TxSwap), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetDestination().String(), Equals, "0xe3c64974c78f5693bd2bc68b3221d58df5c6e877")
	c.Check(memo.GetSlipLimit().Equal(cosmos.NewUint(0)), Equals, true)
	c.Check(memo.IsInbound(), Equals, true)
	c.Check(memo.IsInternal(), Equals, false)
	c.Check(memo.IsOutbound(), Equals, false)
	swapMemo, ok = memo.(SwapMemo)
	c.Assert(ok, Equals, true)
	c.Check(swapMemo.GetStreamQuantity(), Equals, uint64(0), Commentf("%d", swapMemo.GetStreamQuantity()))
	c.Check(swapMemo.GetStreamInterval(), Equals, uint64(1))
	c.Check(swapMemo.String(), Equals, "=:ETH.ETH:0xe3c64974c78f5693bd2bc68b3221d58df5c6e877:0/1/0")

	// empty limit, quantity and interval
	memo, err = ParseMemoWithMAYANames(ctx, k, "=:"+common.BaseAsset().String()+":bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6://")
	c.Assert(err, IsNil)
	c.Check(memo.GetSlipLimit().String(), Equals, "0")
	swapMemo, ok = memo.(SwapMemo)
	c.Assert(ok, Equals, true)
	c.Check(swapMemo.GetStreamQuantity(), Equals, uint64(0))
	c.Check(swapMemo.GetStreamInterval(), Equals, uint64(0))

	// unhappy paths
	memo, err = ParseMemoWithMAYANames(ctx, k, "")
	c.Assert(err, NotNil)
	c.Assert(memo.IsEmpty(), Equals, true)
	_, err = ParseMemoWithMAYANames(ctx, k, "bogus")
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "CREATE") // missing symbol
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "c:") // bad symbol
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "-:bnb") // withdraw basis points is optional
	c.Assert(err, IsNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "-:bnb:twenty-two") // bad amount
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "=:bnb:bad_DES:5.6") // bad destination
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, ">:bnb:bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6:five") // bad slip limit
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "!:key:val") // not enough arguments
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "!:bogus:key:value") // bogus admin command type
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "nextpool:whatever")
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "migrate")
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "switch")
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "switch:")
	c.Assert(err, NotNil)

	// register 3 more mayanames
	mayaname = types.NewMAYAName("t3", 50, []types.MAYANameAlias{{Chain: common.BASEChain, Address: baseAddr}}, common.EmptyAsset, nil, cosmos.NewUint(0), nil)
	k.SetMAYAName(ctx, mayaname)
	mayaname = types.NewMAYAName("t4", 50, []types.MAYANameAlias{{Chain: common.BASEChain, Address: baseAddr}}, common.EmptyAsset, nil, cosmos.NewUint(0), nil)
	k.SetMAYAName(ctx, mayaname)
	mayaname = types.NewMAYAName("t5", 50, []types.MAYANameAlias{{Chain: common.BASEChain, Address: baseAddr}}, common.EmptyAsset, nil, cosmos.NewUint(0), nil)
	k.SetMAYAName(ctx, mayaname)
	// try swap with more than 5 affiliates, should fail
	_, err = ParseMemoWithMAYANames(ctx, k, "=:e:0x90f2b1ae50e6018230e90a33f98c7844a0ab635a::t/t1/t2/t3/t4/t5:1/2/3/4/5/6")
	c.Assert(err, NotNil)
}

func (s *MemoSuite) TestParse(c *C) {
	ctx := s.ctx
	k := s.k

	baseAddr := types.GetRandomBaseAddress()
	baseAccAddr, _ := baseAddr.AccAddress()
	name := types.NewMAYAName("hello", 50, []types.MAYANameAlias{{Chain: common.BASEChain, Address: baseAddr}}, common.EmptyAsset, nil, cosmos.ZeroUint(), nil)
	name.Owner = baseAccAddr
	k.SetMAYAName(ctx, name)
	baseAddr2 := types.GetRandomBaseAddress()
	baseAccAddr2, _ := baseAddr2.AccAddress()
	name2 := types.NewMAYAName("hello2", 50, []types.MAYANameAlias{{Chain: common.BASEChain, Address: baseAddr2}}, common.EmptyAsset, nil, cosmos.ZeroUint(), nil)
	name2.Owner = baseAccAddr2
	k.SetMAYAName(ctx, name2)

	// happy paths
	memo, err := ParseMemoWithMAYANames(ctx, k, "d:"+common.BaseAsset().String())
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxDonate), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.String(), Equals, "DONATE:"+common.BaseAsset().String())

	memo, err = ParseMemoWithMAYANames(ctx, k, "ADD:"+common.BaseAsset().String())
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxAdd), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.String(), Equals, "")

	_, err = ParseMemoWithMAYANames(ctx, k, "ADD:BTC.BTC")
	c.Assert(err, IsNil)
	memo, err = ParseMemoWithMAYANames(ctx, k, "ADD:BTC.BTC:bc1qwqdg6squsna38e46795at95yu9atm8azzmyvckulcc7kytlcckxswvvzej")
	c.Assert(err, IsNil)
	c.Check(memo.GetDestination().String(), Equals, "bc1qwqdg6squsna38e46795at95yu9atm8azzmyvckulcc7kytlcckxswvvzej")
	c.Check(memo.IsType(TxAdd), Equals, true, Commentf("MEMO: %+v", memo))

	_, err = ParseMemoWithMAYANames(ctx, k, "ADD:BNB.BNB:tbnb18f55frcvknxvcpx2vvpfedvw4l8eutuhca3lll:tmaya176xrckly4p7efq7fshhcuc2kax3dyxu9hlzwfw:1000")
	c.Assert(err, NotNil) // exceeds MaxAffiliateFeeBasisPoints
	_, err = ParseMemoWithMAYANames(ctx, k, "ADD:BNB.BNB:tbnb18f55frcvknxvcpx2vvpfedvw4l8eutuhca3lll:tmaya176xrckly4p7efq7fshhcuc2kax3dyxu9hlzwfw:100")
	c.Assert(err, IsNil)

	memo, err = ParseMemoWithMAYANames(ctx, k, "WITHDRAW:"+common.BaseAsset().String()+":25")
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxWithdraw), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetAmount().Equal(cosmos.NewUint(25)), Equals, true, Commentf("%d", memo.GetAmount().Uint64()))

	_, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.BaseAsset().String()+":bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6:870000000:hello:1000")
	c.Assert(err, NotNil) // exceeds MaxAffiliateFeeBasisPoints
	memo, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.BaseAsset().String()+":bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6:870000000:hello:100")
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxSwap), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetDestination().String(), Equals, "bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Check(memo.GetSlipLimit().Equal(cosmos.NewUint(870000000)), Equals, true)
	c.Check(memo.GetAffiliates()[0], Equals, "hello")
	mayaName, err := k.GetMAYAName(ctx, memo.GetAffiliates()[0])
	c.Assert(err, IsNil)
	c.Check(mayaName.Owner.Equals(baseAccAddr), Equals, true)
	swapMemo, ok := memo.(SwapMemo)
	c.Check(ok, Equals, true, Commentf("memo type mismatch"))
	c.Check(swapMemo.GetAffiliates()[0], Equals, "hello")
	c.Check(swapMemo.GetAffiliatesBasisPoints()[0].Uint64(), Equals, uint64(100))

	memo, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.BaseAsset().String()+":bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6:870000000:hello")
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxSwap), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetDestination().String(), Equals, "bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Check(memo.GetSlipLimit().Equal(cosmos.NewUint(870000000)), Equals, true)
	c.Check(memo.GetAffiliates()[0], Equals, "hello")
	mayaName, err = k.GetMAYAName(ctx, memo.GetAffiliates()[0])
	c.Assert(err, IsNil)
	c.Check(mayaName.Owner.Equals(baseAccAddr), Equals, true)
	swapMemo, ok = memo.(SwapMemo)
	c.Check(ok, Equals, true, Commentf("memo type mismatch"))
	c.Check(swapMemo.GetAffiliates()[0], Equals, "hello")
	c.Check(swapMemo.GetAffiliatesBasisPoints()[0].Uint64(), Equals, uint64(0))

	name = types.NewMAYAName("hello", 50, []types.MAYANameAlias{{Chain: common.BASEChain, Address: baseAddr}}, common.EmptyAsset, nil, cosmos.NewUint(10), nil)
	name.Owner = baseAccAddr
	k.SetMAYAName(ctx, name)

	_, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.BaseAsset().String()+":bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6:870000000:hello:1000")
	c.Assert(err, NotNil) // exceeds MaxAffiliateFeeBasisPoints
	memo, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.BaseAsset().String()+":bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6:870000000:hello:100")
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxSwap), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetDestination().String(), Equals, "bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Check(memo.GetSlipLimit().Equal(cosmos.NewUint(870000000)), Equals, true)
	c.Check(memo.GetAffiliates()[0], Equals, "hello")
	mayaName, err = k.GetMAYAName(ctx, memo.GetAffiliates()[0])
	c.Assert(err, IsNil)
	c.Check(mayaName.Owner.Equals(baseAccAddr), Equals, true)
	swapMemo, ok = memo.(SwapMemo)
	c.Check(ok, Equals, true, Commentf("memo type mismatch"))
	c.Check(swapMemo.GetAffiliates()[0], Equals, "hello")
	c.Check(swapMemo.GetAffiliatesBasisPoints()[0].Uint64(), Equals, uint64(100))

	memo, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.BaseAsset().String()+":bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6:870000000:hello")
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxSwap), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetDestination().String(), Equals, "bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Check(memo.GetSlipLimit().Equal(cosmos.NewUint(870000000)), Equals, true)
	c.Check(memo.GetAffiliates()[0], Equals, "hello")
	mayaName, err = k.GetMAYAName(ctx, memo.GetAffiliates()[0])
	c.Assert(err, IsNil)
	c.Check(mayaName.Owner.Equals(baseAccAddr), Equals, true)
	swapMemo, ok = memo.(SwapMemo)
	c.Check(ok, Equals, true, Commentf("memo type mismatch"))
	c.Check(swapMemo.GetAffiliates()[0], Equals, "hello")
	c.Check(swapMemo.GetAffiliatesBasisPoints()[0].Uint64(), Equals, uint64(10))

	memo, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.BaseAsset().String()+":bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxSwap), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetDestination().String(), Equals, "bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Check(memo.GetSlipLimit().Uint64(), Equals, uint64(0))

	memo, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.BaseAsset().String()+":bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6:")
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.BaseAsset().String())
	c.Check(memo.IsType(TxSwap), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetDestination().String(), Equals, "bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Check(memo.GetSlipLimit().Uint64(), Equals, uint64(0))

	whiteListAddr := types.GetRandomBech32Addr()
	bondProvider := types.GetRandomBech32Addr()
	memo, err = ParseMemoWithMAYANames(ctx, k, fmt.Sprintf("BOND:%s:1000:%s:%s", common.BNBAsset.String(), whiteListAddr, bondProvider))
	c.Assert(err, IsNil)
	c.Assert(memo.IsType(TxBond), Equals, true)
	c.Assert(memo.GetAsset().String(), Equals, common.BNBAsset.String())
	c.Assert(memo.GetAmount().Equal(cosmos.NewUint(1000)), Equals, true)
	c.Assert(memo.GetAccAddress().String(), Equals, whiteListAddr.String())
	bp, _ := newParser(ctx, k, k.GetVersion(), fmt.Sprintf("BOND:%s:%s:%s:%s", common.BTCAsset.String(), "1000", whiteListAddr.String(), bondProvider.String()))
	mem, err := bp.ParseBondMemo()
	c.Assert(err, IsNil)
	c.Assert(mem.Asset.String(), Equals, common.BTCAsset.String())
	c.Assert(mem.Units.Equal(cosmos.NewUint(1000)), Equals, true)
	c.Assert(mem.NodeAddress.String(), Equals, whiteListAddr.String())
	c.Assert(mem.BondProviderAddress.String(), Equals, bondProvider.String())
	c.Assert(mem.NodeOperatorFee, Equals, int64(-1))
	// Bond as invite
	bp, _ = newParser(ctx, k, k.GetVersion(), fmt.Sprintf("BOND:::%s:%s", whiteListAddr.String(), bondProvider.String()))
	mem, err = bp.ParseBondMemo()
	c.Assert(err, IsNil)
	c.Assert(mem.Asset.String(), Equals, common.EmptyAsset.String())
	c.Assert(mem.Units.Equal(cosmos.ZeroUint()), Equals, true)
	c.Assert(mem.NodeAddress.String(), Equals, whiteListAddr.String())
	c.Assert(mem.BondProviderAddress.String(), Equals, bondProvider.String())
	c.Assert(mem.NodeOperatorFee, Equals, int64(-1))
	bp, _ = newParser(ctx, k, k.GetVersion(), fmt.Sprintf("BOND:::%s:%s:%s", whiteListAddr.String(), bondProvider.String(), "1000"))
	mem, err = bp.ParseBondMemo()
	c.Assert(err, IsNil)
	c.Assert(mem.Asset.String(), Equals, common.EmptyAsset.String())
	c.Assert(mem.Units.Equal(cosmos.NewUint(0)), Equals, true)
	c.Assert(mem.BondProviderAddress.String(), Equals, bondProvider.String())
	c.Assert(mem.NodeOperatorFee, Equals, int64(1000))
	bp, _ = newParser(ctx, k, k.GetVersion(), fmt.Sprintf("BOND:%s:%s:%s:%s:%s", common.ETHAsset.String(), "1000", whiteListAddr.String(), bondProvider.String(), "1000"))
	mem, err = bp.ParseBondMemo()
	c.Assert(err, IsNil)
	c.Assert(mem.BondProviderAddress.String(), Equals, bondProvider.String())
	c.Assert(mem.NodeOperatorFee, Equals, int64(1000))

	memo, err = ParseMemoWithMAYANames(ctx, k, "leave:"+types.GetRandomBech32Addr().String())
	c.Assert(err, IsNil)
	c.Assert(memo.IsType(TxLeave), Equals, true)

	memo, err = ParseMemoWithMAYANames(ctx, k, "unbond:::"+whiteListAddr.String())
	c.Assert(err, IsNil)
	c.Assert(memo.IsType(TxUnbond), Equals, true)
	c.Assert(memo.GetAccAddress().String(), Equals, whiteListAddr.String())
	bp, _ = newParser(ctx, k, k.GetVersion(), fmt.Sprintf("UNBOND:::%s:%s", whiteListAddr.String(), bondProvider.String()))
	unbondMemo, err := bp.ParseUnbondMemo()
	c.Assert(err, IsNil)
	c.Assert(unbondMemo.BondProviderAddress.String(), Equals, bondProvider.String())

	memo, err = ParseMemoWithMAYANames(ctx, k, "migrate:100")
	c.Assert(err, IsNil)
	c.Check(memo.IsType(TxMigrate), Equals, true)
	c.Check(memo.GetBlockHeight(), Equals, int64(100))
	c.Check(memo.String(), Equals, "MIGRATE:100")

	txID := types.GetRandomTxHash()
	memo, err = ParseMemoWithMAYANames(ctx, k, "OUT:"+txID.String())
	c.Check(err, IsNil)
	c.Check(memo.IsOutbound(), Equals, true)
	c.Check(memo.GetTxID(), Equals, txID)
	c.Check(memo.String(), Equals, "OUT:"+txID.String())

	refundMemo := "REFUND:" + txID.String()
	memo, err = ParseMemoWithMAYANames(ctx, k, refundMemo)
	c.Check(err, IsNil)
	c.Check(memo.GetTxID(), Equals, txID)
	c.Check(memo.String(), Equals, refundMemo)

	yggFundMemo := "YGGDRASIL+:100"
	memo, err = ParseMemoWithMAYANames(ctx, k, yggFundMemo)
	c.Check(err, IsNil)
	c.Check(memo.GetBlockHeight(), Equals, int64(100))
	c.Check(memo.String(), Equals, yggFundMemo)

	yggReturnMemo := "YGGDRASIL-:100"
	memo, err = ParseMemoWithMAYANames(ctx, k, yggReturnMemo)
	c.Check(err, IsNil)
	c.Check(memo.GetBlockHeight(), Equals, int64(100))
	c.Check(memo.String(), Equals, yggReturnMemo)

	ragnarokMemo := "RAGNAROK:1024"
	memo, err = ParseMemoWithMAYANames(ctx, k, ragnarokMemo)
	c.Check(err, IsNil)
	c.Check(memo.IsType(TxRagnarok), Equals, true)
	c.Check(memo.GetBlockHeight(), Equals, int64(1024))
	c.Check(memo.String(), Equals, ragnarokMemo)

	mayaNameMemo := "~:xx:MAYA:tmaya1qk8c8sfrmfm0tkncs0zxeutc8v5mx3pjjcq6rv"
	memo, err = ParseMemoWithMAYANames(ctx, k, mayaNameMemo)
	c.Check(err, IsNil)
	c.Check(memo.IsType(TxMAYAName), Equals, true)

	mayaNameMemo = "~:xx:MAYA:tmaya13wrmhnh2qe98rjse30pl7u6jxszjjwl4fd6gwn::::250"
	memo, err = ParseMemoWithMAYANames(ctx, k, mayaNameMemo)
	c.Check(err, IsNil)
	c.Check(memo.IsType(TxMAYAName), Equals, true)

	baseMemo := MemoBase{}
	c.Check(baseMemo.String(), Equals, "")
	c.Check(baseMemo.GetAmount().Uint64(), Equals, cosmos.ZeroUint().Uint64())
	c.Check(baseMemo.GetDestination(), Equals, common.NoAddress)
	c.Check(baseMemo.GetSlipLimit().Uint64(), Equals, cosmos.ZeroUint().Uint64())
	c.Check(baseMemo.GetTxID(), Equals, common.TxID(""))
	c.Check(baseMemo.GetAccAddress().Empty(), Equals, true)
	c.Check(baseMemo.IsEmpty(), Equals, true)
	c.Check(baseMemo.GetBlockHeight(), Equals, int64(0))

	// unhappy paths
	_, err = ParseMemoWithMAYANames(ctx, k, "")
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "bogus")
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "CREATE") // missing symbol
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "CREATE:") // bad symbol
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "withdraw") // not enough parameters
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "withdraw:bnb") // withdraw basis points is optional
	c.Assert(err, IsNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "withdraw:bnb:twenty-two") // bad amount
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "swap") // not enough parameters
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "swap:bnb:PROVIDER-1:5.6") // bad destination
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "swap:bnb:bad_DES:5.6") // bad destination
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "swap:bnb:bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6:five") // bad slip limit
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "admin:key:val") // not enough arguments
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "admin:bogus:key:value") // bogus admin command type
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "migrate:abc")
	c.Assert(err, NotNil)

	_, err = ParseMemoWithMAYANames(ctx, k, "withdraw:A")
	c.Assert(err, IsNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "leave")
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "out") // not enough parameter
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "bond") // not enough parameter
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "refund") // not enough parameter
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "yggdrasil+") // not enough parameter
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "yggdrasil+:A") // invalid block height
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "yggdrasil-") // not enough parameter
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "yggdrasil-:B") // invalid block height
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "ragnarok") // not enough parameter
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "ragnarok:what") // not enough parameter
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "bond:what") // invalid address
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "switch:what") // invalid address
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "whatever") // not support
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "unbond") // not enough parameter
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "add:BTC.BTC:xxxx:yyyy") // mayaname xxxx doesn't exist
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "add:BTC.BTC:hello:yyyy") // mayaname yyyy doesn't exist
	c.Assert(err, NotNil)
	_, err = ParseMemoWithMAYANames(ctx, k, "~:cat:::::::hello/hello2:/") // cannot parse '' as an uint
	c.Assert(err, NotNil)
}

func (s *MemoSuite) TestParseWithdrawPairAddress(c *C) {
	ctx, k := s.ctx, s.k
	memo, err := ParseMemoWithMAYANames(ctx, k, "withdraw:"+common.BNBAsset.String()+":25:"+common.BNBAsset.String()+":tbnb18f55frcvknxvcpx2vvpfedvw4l8eutuhca3lll")
	c.Assert(err, IsNil)
	c.Check(memo.IsType(TxWithdraw), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetAsset().String(), Equals, common.BNBAsset.String())
	c.Check(memo.GetAmount().Equal(cosmos.NewUint(25)), Equals, true, Commentf("%d", memo.GetAmount().Uint64()))

	memo, err = ParseMemoWithMAYANames(ctx, k, "-:"+common.BTCAsset.String()+":9999:"+common.BTCAsset.String()+":bc1qwqdg6squsna38e46795at95yu9atm8azzmyvckulcc7kytlcckxswvvzej")
	c.Assert(err, IsNil)
	c.Check(memo.IsType(TxWithdraw), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetAsset().String(), Equals, common.BTCAsset.String())
	c.Check(memo.GetAmount().Equal(cosmos.NewUint(9999)), Equals, true, Commentf("%d", memo.GetAmount().Uint64()))

	_, err = ParseMemoWithMAYANames(ctx, k, "-:"+common.BTCAsset.String()+":10000:"+common.BTCAsset.String()+":wrongaddress")
	c.Assert(err.Error(), Equals, ""+"MEMO: -:BTC.BTC:10000:BTC.BTC:wrongaddress\n"+"PARSE FAILURE(S): cannot parse 'wrongaddress' as an Address: wrongaddress is not recognizable")
}

func (s *MemoSuite) TestParseMemoWithAbbreviatedAddress(c *C) {
	ctx, k := s.ctx, s.k

	abbreviatedAddr := "69nfm5ejkxymcq8ggf894k4n7y6r7344793493uxth5pg7al5nzxt8"
	expectedAddr, _ := common.NewAddress("account_loc169nfm5ejkxymcq8ggf894k4n7y6r7344793493uxth5pg7al5nzxt8", k.GetVersion())

	memo, err := ParseMemoWithMAYANames(ctx, k, "withdraw:"+common.XRDAsset.String()+":25:"+common.XRDAsset.String()+":"+abbreviatedAddr)
	c.Assert(err, IsNil)
	c.Check(memo.IsType(TxWithdraw), Equals, true, Commentf("MEMO: %+v", memo))
	c.Check(memo.GetAsset().String(), Equals, common.XRDAsset.String())
	c.Check(memo.GetAmount().Equal(cosmos.NewUint(25)), Equals, true, Commentf("%d", memo.GetAmount().Uint64()))
	withdrawMemo, ok := memo.(WithdrawLiquidityMemo)
	c.Assert(ok, Equals, true)
	c.Check(withdrawMemo.GetPairAddress(), Equals, expectedAddr)

	memo, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.XRDAsset.String()+":"+abbreviatedAddr+":870000000")
	c.Assert(err, IsNil)
	c.Check(memo.GetAsset().String(), Equals, common.XRDAsset.String())
	c.Check(memo.GetDestination(), Equals, expectedAddr)
}

func (s *MemoSuite) TestZECRefundAddressValidation(c *C) {
	ctx, k := s.ctx, s.k

	// Test transparent refund address - should work
	transparentAddr := "tmPqRmAf3fPtBBCbHigHbXCt4dP9B9LA5ua"
	memo, err := ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.ZECAsset.String()+":"+transparentAddr+"/"+transparentAddr+":100")
	c.Assert(err, IsNil)
	c.Check(memo.IsType(TxSwap), Equals, true)
	swapMemo, ok := memo.(SwapMemo)
	c.Assert(ok, Equals, true)
	c.Check(swapMemo.Destination.String(), Equals, transparentAddr)
	c.Check(swapMemo.RefundAddress.String(), Equals, transparentAddr)

	// Test unified address with transparent component as refund, without destination address - should work
	unifiedAddr := "uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04"
	_, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.ZECAsset.String()+":/"+unifiedAddr+":100")
	c.Assert(err, IsNil)

	// Test TEX refund address - should succeed
	_, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.ZECAsset.String()+":"+transparentAddr+"/tex1s2rt77ggv6q989lr49rkgzmh5slsksa9khdgte:100")
	c.Assert(err, IsNil)

	// Test TEX as destination and refund address - should succeed
	_, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.ZECAsset.String()+":tex1s2rt77ggv6q989lr49rkgzmh5slsksa9khdgte/tex1s2rt77ggv6q989lr49rkgzmh5slsksa9khdgte:100")
	c.Assert(err, IsNil)
	// Test invalid refund address - should succeed
	_, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.ZECAsset.String()+":"+transparentAddr+"/blabla:100")
	c.Assert(err, IsNil)

	// Test shielded Sapling refund address - should succeed (ignore the unsupported refund)
	saplingAddr := "zregtestsapling18wz9q62v2t872a0dt70xtrfrk06hpa8a8kgej4hs7xsazk86u9er3xlkzkkmc9llx2zvz85l232"
	_, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.ZECAsset.String()+":"+transparentAddr+"/"+saplingAddr+":100")
	c.Assert(err, IsNil)

	// Test unified address with transparent component as refund - should succeed
	_, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.ZECAsset.String()+":"+transparentAddr+"/"+unifiedAddr+":100")
	c.Assert(err, IsNil)

	// Test unified address without transparent component as refund - should succeed (ignore the unsupported refund)
	unifiedAddrNoTransparent := "uregtest1yza8lfdp5l0gfek92x8kjztdg2a385re8kvx80apfwy6ymy77xjx2gwf0f8llgpdmhrk4tvkzw6du9mmz6lvrufaw0r6f66wys5grjq0" // UA with sapling only
	_, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.ZECAsset.String()+":"+transparentAddr+"/"+unifiedAddrNoTransparent+":100")
	c.Assert(err, IsNil)

	// Test transparent destination with no refund address - should work
	memo, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.ZECAsset.String()+":"+transparentAddr+":100")
	c.Assert(err, IsNil)
	c.Check(memo.IsType(TxSwap), Equals, true)

	// Test non-ZEC chain with shielded-looking but invalid address as refund - should succeed (ignore the unsupported refund)
	_, err = ParseMemoWithMAYANames(ctx, k, "SWAP:"+common.BTCAsset.String()+":bc1qpjult34k9spjfym8hss2jrwjgf0xjf40ze0pp8/ztest1234567890:100")
	c.Assert(err, IsNil)
}

func (s *MemoSuite) TestParseTradeTargetMagnitudeBound(c *C) {
	v134 := semver.MustParse("1.134.0")
	// Normal values should parse fine
	result, err := parseTradeTarget("1000000", v134)
	c.Assert(err, IsNil)
	c.Assert(result.Equal(cosmos.NewUint(1000000)), Equals, true)

	// Scientific notation within range
	result, err = parseTradeTarget("1e18", v134)
	c.Assert(err, IsNil)
	c.Assert(result.GT(cosmos.ZeroUint()), Equals, true)

	// Zero
	result, err = parseTradeTarget("0", v134)
	c.Assert(err, IsNil)
	c.Assert(result.IsZero(), Equals, true)

	// Oversized exponent — must be rejected, not allocate hundreds of MB
	_, err = parseTradeTarget("1e300000000", v134)
	c.Assert(err, NotNil)
	c.Assert(err.Error(), Matches, ".*out of range.*")

	_, err = parseTradeTarget("1e999", v134)
	c.Assert(err, NotNil)

	// Just at the boundary (2^256 ~ 1.15e77) — 1e77 should still parse
	result, err = parseTradeTarget("1e77", v134)
	c.Assert(err, IsNil)
	c.Assert(result.GT(cosmos.ZeroUint()), Equals, true)
}

func (s *MemoSuite) TestParseDecimalNumbers(c *C) {
	v135 := semver.MustParse("1.135.0")
	v136 := semver.MustParse("1.136.0")
	maxBps := cosmos.NewUint(10000)
	parts := []string{"", "0100", "010/020", "0x10", "1_0", "0x10/20"}

	// From 1.136.0 memo numbers are base 10.
	p := &parser{version: v136, parts: parts}
	c.Check(p.getUint(1, true, 0).Uint64(), Equals, uint64(100))
	bps := p.getUintArrayBySeparator(2, true, "/", types.EmptyBps, maxBps)
	c.Assert(bps, HasLen, 2)
	c.Check(bps[0].Uint64(), Equals, uint64(10))
	c.Check(bps[1].Uint64(), Equals, uint64(20))
	c.Check(p.Error(), IsNil)
	for _, idx := range []int{3, 4} {
		p = &parser{version: v136, parts: parts}
		p.getUint(idx, true, 0)
		c.Check(p.Error(), ErrorMatches, "(?s).*not a base-10 integer.*", Commentf("%s", parts[idx]))
	}
	p = &parser{version: v136, parts: parts}
	c.Check(p.getUintArrayBySeparator(5, true, "/", types.EmptyBps, maxBps), HasLen, 0)
	c.Check(p.Error(), ErrorMatches, "(?s).*not a base-10 integer.*")

	withdraw := func(version semver.Version, memo string) (Memo, error) {
		wp, err := newParser(s.ctx, s.k, version, memo)
		c.Assert(err, IsNil)
		return wp.parse()
	}
	memo, err := withdraw(v136, "-:BTC.BTC:01000")
	c.Assert(err, IsNil)
	c.Check(memo.GetAmount().Uint64(), Equals, uint64(1000))
	_, err = withdraw(v136, "-:BTC.BTC:0x10")
	c.Check(err, ErrorMatches, "(?s).*not a base-10 integer.*")

	// Earlier versions keep the prefix-selected base, so old blocks replay
	// unchanged.
	p = &parser{version: v135, parts: parts}
	c.Check(p.getUint(1, true, 0).Uint64(), Equals, uint64(64))
	c.Check(p.getUint(3, true, 0).Uint64(), Equals, uint64(16))
	bps = p.getUintArrayBySeparator(2, true, "/", types.EmptyBps, maxBps)
	c.Assert(bps, HasLen, 2)
	c.Check(bps[0].Uint64(), Equals, uint64(8))
	c.Check(bps[1].Uint64(), Equals, uint64(16))
	c.Check(p.Error(), IsNil)

	memo, err = withdraw(v135, "-:BTC.BTC:01000")
	c.Assert(err, IsNil)
	c.Check(memo.GetAmount().Uint64(), Equals, uint64(512))
}

func (s *MemoSuite) TestGetUintWithScientificNotationMagnitudeBound(c *C) {
	v134 := semver.MustParse("1.134.0")
	p := &parser{version: v134, parts: []string{"", "1000000", "1e18", "1e300000000", "1e77", ""}}

	// Normal value
	result := p.getUintWithScientificNotation(1, false, 0)
	c.Assert(result.Equal(cosmos.NewUint(1000000)), Equals, true)

	// Scientific notation within range
	result = p.getUintWithScientificNotation(2, false, 0)
	c.Assert(result.GT(cosmos.ZeroUint()), Equals, true)

	// Oversized exponent — must return default and add error
	p2 := &parser{version: v134, parts: []string{"", "1e300000000"}}
	result = p2.getUintWithScientificNotation(1, true, 0)
	c.Assert(result.IsZero(), Equals, true)
	c.Assert(p2.Error(), NotNil)

	// Boundary value — 1e77 should work
	p3 := &parser{version: v134, parts: []string{"", "1e77"}}
	result = p3.getUintWithScientificNotation(1, false, 0)
	c.Assert(result.GT(cosmos.ZeroUint()), Equals, true)
	c.Assert(p3.Error(), IsNil)

	// Empty string with required=false should return default
	p4 := &parser{version: v134, parts: []string{"", ""}}
	result = p4.getUintWithScientificNotation(1, false, 42)
	c.Assert(result.Equal(cosmos.NewUint(42)), Equals, true)
}

// legacyUintFromBigFloat is the pre-1.134.0 conversion: materialize the integer
// and let cosmos.NewUintFromBigInt panic on overflow.
func legacyUintFromBigFloat(f *big.Float) cosmos.Uint {
	i := new(big.Int)
	f.Int(i)
	return cosmos.NewUintFromBigInt(i)
}

func recoveredPanic(fn func()) (r interface{}) {
	defer func() { r = recover() }()
	fn()
	return nil
}

// Below 1.134.0 an out-of-range value must keep panicking with exactly the
// error the old f.Int + NewUintFromBigInt path raised (consensus parity).
func (s *MemoSuite) TestBigFloatBoundLegacyParity(c *C) {
	v133 := semver.MustParse("1.133.0")
	for _, in := range []string{"1e78", "-1e78", "1e300", "-1e300", "115792089237316195423570985008687907853269984665640564039457584007913129639936"} {
		f, _, err := big.ParseFloat(in, 10, 0, big.ToZero)
		c.Assert(err, IsNil)
		want := recoveredPanic(func() { legacyUintFromBigFloat(f) })
		c.Assert(want, NotNil, Commentf("%s", in))
		got := recoveredPanic(func() { bigFloatExceedsUint(f, v133) })
		c.Check(fmt.Sprint(got), Equals, fmt.Sprint(want), Commentf("%s", in))
		gotTT := recoveredPanic(func() { _, _ = parseTradeTarget(in, v133) })
		c.Check(fmt.Sprint(gotTT), Equals, fmt.Sprint(want), Commentf("%s", in))
		c.Check(bigFloatExceedsUint(f, semver.MustParse("1.134.0")), Equals, true, Commentf("%s", in))
	}
	// in range: no panic, no flag, at either version
	for _, in := range []string{"0", "1e77", "-1", "115792089237316195423570985008687907853269984665640564039457584007913129639935"} {
		f, _, err := big.ParseFloat(in, 10, 0, big.ToZero)
		c.Assert(err, IsNil)
		c.Check(bigFloatExceedsUint(f, v133), Equals, false, Commentf("%s", in))
		c.Check(bigFloatExceedsUint(f, semver.MustParse("1.134.0")), Equals, false, Commentf("%s", in))
	}
}

// End to end through ParseMemoWithMAYANames: 1.133.0 keeps the recovered-panic
// outcome, 1.134.0 returns a parse error on the swap memo.
func (s *MemoSuite) TestBigFloatBoundMemoVersionGate(c *C) {
	addr := "bc1qpjult34k9spjfym8hss2jrwjgf0xjf40ze0pp8"
	kv, ok := s.k.(kv1.KVStore)
	c.Assert(ok, Equals, true)
	for _, memo := range []string{
		"=:" + common.BTCAsset.String() + ":" + addr + ":1e78",
		"=:" + common.BTCAsset.String() + ":" + addr + ":1e78/1/0",
	} {
		k133 := kv.WithVersion(semver.MustParse("1.133.0"))
		m, err := ParseMemoWithMAYANames(s.ctx, k133, memo)
		c.Assert(err, NotNil, Commentf("%s", memo))
		c.Check(err.Error(), Matches, "(?s).*overflow: bit length 260 greater than 256.*", Commentf("%s", memo))
		c.Check(m.IsEmpty(), Equals, true, Commentf("%s", memo))

		k134 := kv.WithVersion(semver.MustParse("1.134.0"))
		m, err = ParseMemoWithMAYANames(s.ctx, k134, memo)
		c.Assert(err, NotNil, Commentf("%s", memo))
		c.Check(err.Error(), Matches, "(?s).*out of range.*", Commentf("%s", memo))
		c.Check(err.Error(), Not(Matches), "(?s).*overflow.*", Commentf("%s", memo))
		if !strings.Contains(memo, "/") { // streaming limit errors out before building the memo
			c.Check(m.IsType(TxSwap), Equals, true, Commentf("%s", memo))
		}
	}
}
