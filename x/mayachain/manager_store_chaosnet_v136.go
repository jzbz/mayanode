//go:build !testnet && !stagenet && !regtest && !mocknet
// +build !testnet,!stagenet,!regtest,!mocknet

package mayachain

import (
	"fmt"
	"strings"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

const (
	thorIncidentRecipient = "thor1h8mws2f67hd4ylxctezpvp9n238l0mer7t239r"
	thorVault3tcm         = "mayapub1addwnpepqtlu5fw4kfy263rvhlxe8gjfqtgymjd0avtscrekcdfyarh8qrgju0n3tcm"
	thorVault8zt8         = "mayapub1addwnpepqg23aru50fek4rkyxzh6dnxesw2fl4jjl3vuz3r6ytqffrv79shjsm28zt8"
	thorIncidentGas       = 2_000_000
)

// Rows identify actual THOR transfers, not retries of the same MAYA action.
// A second receipt already settled the action. An absent first receipt means
// an unpaid refund under hold; neither a vault debit nor a receipt is due.
type thorIncidentRow struct {
	in, first, second    common.TxID
	amount               uint64
	slot, externalHeight int64
	vault                common.PubKey
	to                   common.Address
}

var thorIncidentRows = [...]thorIncidentRow{
	{"A522D197DC270B26783C931B8D016462C04223EEC2AEA0A55B2471B5DFD3FFF4", "", "", 1214407947731, 19305024, 0, "", thorIncidentRecipient},
	{"8749531FD05CAAAA26557FD2F95F665521851C707F19DA47B0BC120442F25A41", "A3F1BF2CE170B6FAB6FBDC6BED5CDEBE484693C0DDD206AB226C8906D15C0F8F", "", 303588308731, 19304676, 28696935, thorVault3tcm, thorIncidentRecipient},
	{"CE06A2D2D2731EFB58EC73093CB2855238EA60B9DFBF6685DACAC4978D8F7310", "2A26627081BC7683CC25A766D0EF397A139F81B08ED9AD16B0C48F6A668C91B4", "", 303581795015, 19305199, 28697493, thorVault8zt8, thorIncidentRecipient},
	{"85BECF24004F4ECBE37A2FE7B108E6D072885EBB2871CE1B69E152279A9AD599", "2C6BD907241F405B6CF8C760CF9850A3620FA7F669FA74BF5CAABE352E035715", "", 303545860392, 19304687, 28696946, thorVault3tcm, thorIncidentRecipient},
	{"7138578991A371D8A490007CE4BBD5D0279BFEE7F473CD6AF52B986471998624", "568E05252E8C1438C451BFB3C306167F2BC841836538C5D692539B1902E9179F", "", 303195493690, 19304792, 28697058, thorVault3tcm, thorIncidentRecipient},
	{"666157C3C351396A42DEEF3F345C256247D1B67CC16EBC4F18E3849CBDA4530E", "A0FC318ADBA4C3D617D25C48729B2309AEDE2BD4B30BD02AC7A950EAB84A59D6", "", 303148881106, 19304801, 28697067, thorVault3tcm, thorIncidentRecipient},
	{"222E267D4324A766067C5577B979C28B7FB46556782B01853105173F1A41AA6B", "12D3CDD04F32818C18AD95F138FCD62152B9784D1603D6ED3ADFD388B3E75E4B", "", 303102286020, 19304810, 28697076, thorVault3tcm, thorIncidentRecipient},
	{"139F042454F653692866E1D46C2E9A318AFF010584C1A39596211553BE5C3BE9", "", "", 303064078283, 19304820, 0, "", thorIncidentRecipient},
	{"073EA88B9727B5F442CDB75E7BE3C347461F492EB9D16D260E4399D2E185F390", "7288B2614F5F4191FF2DE47BCEE2811BBEF92E6BBFAAC6FC0A57908A5A13897B", "", 302959941182, 19305132, 28697415, thorVault3tcm, thorIncidentRecipient},
	{"302666CCAEFD1C36C9B14B5E13335B1F55945F430F2699559F49717F8D86355F", "A8FC1E078B6706186E6E883DFE6D4EF704C6AD3C63498C1E613E7F6BA5D1406C", "", 302815939933, 19305187, 28697469, thorVault3tcm, thorIncidentRecipient},
	{"A00305B179AD955C78E41D3FF68FBD0B8BA4FA86C724217A0EC8D7747B111892", "8A53A7A978FCF641765364013A0E99600E06C3FE25E75CDA6C62EFF7A59DB978", "1C0FDB5A2BCEEA25A0FD209AD3EE098F56D0DD0E5EC239CC5FF9A452C242ADD7", 303809434059, 19304505, 28696757, thorVault3tcm, thorIncidentRecipient},
	{"D4C21A0D89B658EE676C9C89A8B4EDA6CC4F7DB91F7F228CB357868F95C4E472", "A2E7CF6BD92F26030DD3FD48B492D37892BD2A0825769C5457C179DF9C131D95", "B48A156217997061B3BC115320FFA90EE7B77A67D71EBD47EC05E634A5D37AB6", 303775378981, 19304622, 28696879, thorVault3tcm, thorIncidentRecipient},
	{"CBE98B0F9D37EE8334C8E628386C2623A7CBEE59D7DF8422DA74466DD454C8AC", "A548F4070AD3EB7E26364BF86BE6CCEE0528BCEC4F26BC7DC29424B0978A2ACC", "281C80D1250D592901B04D033A32B11885116B74B9F534C60F6BAEBE1996EA55", 303694630749, 19304642, 28696902, thorVault3tcm, thorIncidentRecipient},
	{"5819C8724D142C93661E0CFC9B25EE439987B0B385377B35B05E923DF14D120E", "D2A8322A7CC4943A1D7A5D7DBB1D7A3734360F9B7FE72D0B4179EF6668026564", "85912C8E34E57F545DD8C453BBDBED383712C101637DA646FB119F8C73240BC8", 303664760978, 19304654, 28696913, thorVault3tcm, thorIncidentRecipient},
	{"1E3A1F358F7C04E2922C33ACD3C8DCFB50BBA2582317FFFCB8BBA1A214987B2A", "D0AB01BB936A196AD657219A47F91E9E7FBBA3D259EF03D70FEA29BD8D560C21", "DF032493F7E4ED303CE75B40CCA25315F1F5B56994D7D5D88EF47EE318DDC11A", 303503409703, 19304696, 28696956, thorVault3tcm, thorIncidentRecipient},
	{"B2D90DCED5C0D9FE260C8EDE204BC95A2F4A0681B8FCF9743F886185C710278C", "D3A405E6C5387A89A1371BA6F6A60F6212DDF9EB34BCD82CDA9788AB187F6640", "B320CFE4BC0A01F883702E99F79355BBF5A419BE9507224D92F622183EB1E925", 303237920163, 19304782, 28697047, thorVault3tcm, thorIncidentRecipient},
	{"A8AD9EB1830CD0A95AA6B6102A3DA59FEF5CA0CC00A57025C3C28D71BC6DEF40", "2B7F5AC5207AE8D8DD440585DEB65A751F7249BC669231C9BD8DA87D9A0580D0", "C327DCF7615225E171DD7B685FA7466E24B967B44E82529817CC7ADB9763CF4C", 167101467518, 19304643, 28696908, thorVault8zt8, "thor1cyx8cypnrcgwgnwyc6327qdm7qemlnqyfmpt0t"},
}

func (r thorIncidentRow) memo() string {
	if r.to == thorIncidentRecipient {
		return "REFUND:" + r.in.String()
	}
	return "OUT:" + r.in.String()
}

func (r thorIncidentRow) matches(item TxOutItem) bool {
	return item.InHash.Equals(r.in) && item.Chain.Equals(common.THORChain) && item.ToAddress.Equals(r.to) &&
		strings.EqualFold(item.Memo, r.memo()) && item.Coin.Asset.Equals(common.RUNEAsset) &&
		item.Coin.Amount.Equal(cosmos.NewUint(r.amount)) && (item.CloutSpent == nil || item.CloutSpent.IsZero())
}

// A single cache covers all balances, receipts, links, queue and fee records.
// The store manager advances to version 136 only after this returns successfully.
// Unexpected settlement/recovery is evidence to reconcile, never permission
// to debit again. An activation rehearsal must use the intended mainnet state.
//
// Once the reconciliation has committed, it also removes the BSC.BNB pool that
// predates BSC support: mainnet holds it Staged with 20000000 pending CACAO from
// one LP (checked at 1.134.0), and BCH MAYAName aliases that are not CashAddr
// (migrateStoreV136BCHAliases). Those cleanups only log their failures, so they
// never halt the upgrade.
func migrateStoreV136(ctx cosmos.Context, mgr *Mgrs) error {
	cache, write := ctx.CacheContext()
	if err := reconcileTHORV136(cache, mgr); err != nil {
		return fmt.Errorf("v136 THOR reconciliation: %w", err)
	}
	write()
	ctx.EventManager().EmitEvents(cache.EventManager().Events())
	migrateStoreV136RemoveStaleBSCPoolSafe(ctx, mgr)
	migrateStoreV136BCHAliasesSafe(ctx, mgr)
	ctx.Logger().Info("Completed v136 store migration")
	return nil
}

func migrateStoreV136RemoveStaleBSCPoolSafe(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to remove stale BSC.BNB pool in v136", "error", err)
		}
	}()
	migrateStoreV136RemoveStaleBSCPool(ctx, mgr)
}

func migrateStoreV136BCHAliasesSafe(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to remove invalid BCH MAYAName aliases in v136", "error", err)
		}
	}()
	migrateStoreV136BCHAliases(ctx, mgr)
}

type thorSlotState struct {
	original, pending  TxOutItem
	unsigned, receipts int
}

func reconcileTHORV136(ctx cosmos.Context, mgr *Mgrs) error {
	k := mgr.Keeper()
	byID := make(map[common.TxID]thorIncidentRow, len(thorIncidentRows))
	states := make(map[common.TxID]*thorSlotState, len(thorIncidentRows))
	start := thorIncidentRows[0].slot
	for _, r := range thorIncidentRows {
		byID[r.in] = r
		states[r.in] = &thorSlotState{}
		if r.slot < start {
			start = r.slot
		}
	}
	// Only these historical actions are in scope. Inspect every intervening
	// height (including empty heights): retries need not be on a period multiple.
	// At activation the ten unsigned copies must all be accounted for, even if
	// coalesced into a future block or stranded outside the signing window.
	// Include the release's normal scheduled horizon even after a Mimir
	// decrease. A coalescing period beyond it needs fresh preflight evidence;
	// do not let an arbitrary Mimir determine unbounded activation work.
	future := mgr.GetConstants().GetInt64Value(constants.MaxTxOutOffset) + mgr.GetConstants().GetInt64Value(constants.TxOutDelayMax)
	if k.GetConfigInt64(ctx, constants.RescheduleCoalesceBlocks) > future {
		return fmt.Errorf("reschedule horizon exceeds verified v136 range")
	}
	for height := start; height <= ctx.BlockHeight()+future; height++ {
		out, err := k.GetTxOut(ctx, height)
		if err != nil {
			return err
		}
		changed := false
		for i, item := range out.TxArray {
			r, ok := byID[item.InHash]
			if !ok {
				continue
			}
			if !r.matches(item) {
				return fmt.Errorf("unexpected txout %s at %d", r.in, height)
			}
			st := states[r.in]
			switch {
			case height == r.slot && !r.first.IsEmpty():
				if !st.original.InHash.IsEmpty() || !item.VaultPubKey.Equals(r.vault) || !item.OutHash.Equals(common.BlankTxID) {
					return fmt.Errorf("unexpected historical signing slot %s at %d", r.in, height)
				}
				st.original = item
				out.TxArray[i].OutHash = r.first
			case item.OutHash.IsEmpty():
				st.pending = item
				st.unsigned++
				// This retry did not send the historical payment. Retire the slot
				// without attributing a transfer to its rescheduled vault.
				out.TxArray[i].OutHash = common.BlankTxID
			case item.OutHash.Equals(common.BlankTxID):
				continue
			case !r.second.IsEmpty() && item.OutHash.Equals(r.second):
				st.receipts++
				continue
			default:
				return fmt.Errorf("unexpected settlement %s for %s", item.OutHash, r.in)
			}
			k.RemoveUnrescheduledOutbound(ctx, height, i)
			changed = true
		}
		if changed {
			if err = k.SetTxOut(ctx, out); err != nil {
				return err
			}
		}
	}
	for _, r := range thorIncidentRows {
		st := states[r.in]
		wantOpen, wantReceipts := 1, 0
		if !r.second.IsEmpty() {
			wantOpen, wantReceipts = 0, 1
		}
		if st.unsigned != wantOpen || st.receipts != wantReceipts {
			return fmt.Errorf("ambiguous queue for %s: %d unsigned, %d second receipts", r.in, st.unsigned, st.receipts)
		}
		v, err := k.GetObservedTxInVoter(ctx, r.in)
		if err != nil {
			return err
		}
		if v.Reverted || v.FinalisedHeight == 0 || len(v.Actions) != 1 || !r.matches(v.Actions[0]) || !v.Actions[0].OutHash.IsEmpty() || len(v.OutTxs) != wantReceipts || k.HasSwapQueueItem(ctx, r.in, 0) {
			return fmt.Errorf("unexpected action or recovery for %s", r.in)
		}
		// v.OutTxs is the settlement. Observed links are not checked: every
		// outbound vote adds one before quorum, so a single node can write them,
		// and they carry no accounting.
		if wantReceipts == 1 && (!v.OutTxs[0].ID.Equals(r.second) || !v.IsDone()) {
			return fmt.Errorf("unexpected settlement for %s", r.in)
		}
		if !r.second.IsEmpty() {
			repeat, e := k.GetObservedTxOutVoter(ctx, r.second)
			if e != nil {
				return e
			}
			if repeat.Reverted || repeat.FinalisedHeight <= 0 || repeat.Tx.Status != types.Status_done || !repeat.Tx.Tx.EqualsEx(v.OutTxs[0]) || !repeat.Tx.Tx.ToAddress.Equals(r.to) || !strings.EqualFold(repeat.Tx.Tx.Memo, r.memo()) || !repeat.Tx.Tx.Coins.Contains(v.Actions[0].Coin) {
				return fmt.Errorf("inconsistent second transfer for %s", r.in)
			}
		}
		if r.first.IsEmpty() {
			// BlankTxID on the retained action means signing is retired, not paid.
			// No out-tx or done status is invented. The claim stays on the voter
			// until a later decision pays or clears it.
			v.Actions[0] = st.pending
			v.Actions[0].OutHash = common.BlankTxID
			k.SetObservedTxInVoter(ctx, v)
			continue
		}
		if st.original.InHash.IsEmpty() {
			return fmt.Errorf("missing historical signing slot for %s", r.first)
		}
		receipt, err := k.GetObservedTxOutVoter(ctx, r.first)
		if err != nil {
			return err
		}
		// Votes below quorum only add to receipt.Txs and carry no accounting. Any
		// single active node can add one, so they must not stop the upgrade; the
		// attested receipt below replaces them. A finalised receipt was already
		// accounted for by the outbound handler and stops the migration.
		if receipt.FinalisedHeight != 0 || !receipt.Tx.IsEmpty() || receipt.Reverted {
			return fmt.Errorf("first payout %s already has observation state", r.first)
		}
		vault, err := k.GetVault(ctx, r.vault)
		if err != nil {
			return err
		}
		cost := cosmos.NewUint(r.amount + thorIncidentGas)
		if !vault.IsAsgard() || vault.Status != ActiveVault || vault.GetCoin(common.RUNEAsset).Amount.LT(cost) {
			return fmt.Errorf("paying vault %s cannot cover %s", r.vault, r.first)
		}
		from, err := r.vault.GetAddress(common.THORChain)
		if err != nil {
			return err
		}
		gas := common.Gas{common.NewCoin(common.RUNEAsset, cosmos.NewUint(thorIncidentGas))}
		tx := common.NewTx(r.first, from, r.to, common.NewCoins(st.original.Coin), gas, r.memo())
		vault.SubFunds(common.NewCoins(common.NewCoin(common.RUNEAsset, cost)))
		vault.OutboundTxCount++
		if err = k.SetVault(ctx, vault); err != nil {
			return err
		}
		// The upgrade attests this receipt. There were no original observer votes.
		receipt.Tx = NewObservedTx(tx, r.externalHeight, r.vault, r.externalHeight)
		receipt.FinalisedHeight = ctx.BlockHeight()
		receipt.SetDone()
		// QueryTxVoters uses Txs to distinguish a missing voter. Store the
		// authentic transfer there as well, with its signer list empty.
		receipt.Txs = ObservedTxs{receipt.Tx}
		k.SetObservedTxOutVoter(ctx, receipt)
		k.SetObservedLink(ctx, r.in, r.first)
		if r.second.IsEmpty() {
			v.Actions[0] = st.original
			v.Actions[0].OutHash = r.first
			if !v.AddOutTx(tx, mgr.GetVersion()) || !v.IsDone() {
				return fmt.Errorf("cannot settle %s", r.in)
			}
			k.SetObservedTxInVoter(ctx, v)
			// Same event the outbound handler emits for a matched outbound, so
			// indexers see the refund complete. The seven duplicates match no
			// action and get none there either.
			if err = mgr.EventMgr().EmitEvent(ctx, NewEventOutbound(r.in, tx)); err != nil {
				return err
			}
		}
	}
	// The seven extra principals are a custody loss, visible in network solvency.
	// They are not additional obligations or gas and do not authorize an LP haircut.
	if err := settleTHORIncidentGas(ctx, mgr); err != nil {
		return err
	}
	var duplicate, settled, unpaid uint64
	for _, r := range thorIncidentRows {
		switch {
		case !r.second.IsEmpty():
			duplicate += r.amount
		case !r.first.IsEmpty():
			settled += r.amount
		default:
			unpaid += r.amount
		}
	}
	ctx.EventManager().EmitEvent(cosmos.NewEvent("thor_rune_reconciliation",
		cosmos.NewAttribute("duplicate_principal", cosmos.NewUint(duplicate).String()),
		cosmos.NewAttribute("settled_refund_principal", cosmos.NewUint(settled).String()),
		cosmos.NewAttribute("held_unpaid_principal", cosmos.NewUint(unpaid).String())))
	return nil
}

// GasMgr.BeginBlock resets the in-memory accumulator after store migration.
// Book this historical single-asset gas batch in the same durable accounts as
// ProcessGas, with all errors propagated through the migration cache.
func settleTHORIncidentGas(ctx cosmos.Context, mgr *Mgrs) error {
	k := mgr.Keeper()
	asset := common.RUNEAsset
	count := int64(0)
	for _, r := range thorIncidentRows {
		if !r.first.IsEmpty() {
			count++
		}
	}
	amount := cosmos.NewUint(uint64(count) * thorIncidentGas)
	pool, err := k.GetPool(ctx, asset)
	if err != nil {
		return err
	}
	if err = pool.Valid(); err != nil {
		return err
	}
	if pool.BalanceAsset.LT(amount) || k.RagnarokInProgress(ctx) {
		return fmt.Errorf("unexpected THOR gas pool state")
	}
	cacao := pool.AssetValueInRune(amount)
	if k.GetRuneBalanceOfModule(ctx, ReserveName).LTE(cacao) {
		cacao = cosmos.ZeroUint()
	}
	if !cacao.IsZero() {
		if err = k.SendFromModuleToModule(ctx, ReserveName, AsgardName, common.NewCoins(common.NewCoin(common.BaseNative, cacao))); err != nil {
			return err
		}
		pool.BalanceCacao = pool.BalanceCacao.Add(cacao)
		if err = k.AddToOutboundFeeSpentCacao(ctx, asset, cacao); err != nil {
			return err
		}
	}
	pool.BalanceAsset = pool.BalanceAsset.Sub(amount)
	if err = k.SetPool(ctx, pool); err != nil {
		return err
	}
	event := NewEventGas()
	event.UpsertGasPool(GasPool{Asset: asset, AssetAmt: amount, CacaoAmt: cacao, Count: count})
	return mgr.EventMgr().EmitGasEvent(ctx, event)
}
