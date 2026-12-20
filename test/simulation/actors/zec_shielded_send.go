package actors

import (
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"gitlab.com/mayachain/mayanode/common/cosmos"

	"github.com/btcsuite/btcd/btcjson"

	zecrpc "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	. "gitlab.com/mayachain/mayanode/test/simulation/actors/common"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/mayanode"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// ZECBaseActor
////////////////////////////////////////////////////////////////////////////////////////

type ZECBaseActor struct {
	Actor

	account       *Account
	zecLiteClient LiteChainClient
	zecClient     ZECClient
	zecRpcClient  *zecrpc.ZcashClient

	memoBuilder func() (string, error)
}

////////////////////////////////////////////////////////////////////////////////////////
// ZECShieldedSendActor
////////////////////////////////////////////////////////////////////////////////////////

type ZECShieldedSendActor struct {
	ZECBaseActor

	maxFee         uint64
	zecAddressKind zec.AddressKind
	tDestAddr      common.Address
	uaDestAddr     string // this can't be common.Address because it may be UA inbound without transparent part which we don't support in common.Address
	useLegacyMemo  bool

	fromBalance     cosmos.Uint
	sendAmount      cosmos.Uint
	shieldingTxID   string
	txID            string
	vtx             *btcjson.TxRawResult
	unshieldPayload []byte
}

func NewZECShieldedSendActor(zecAddressKind zec.AddressKind) *Actor {
	a := &ZECShieldedSendActor{
		ZECBaseActor: ZECBaseActor{
			Actor: Actor{
				Name:    fmt.Sprintf("ZEC Shielded Send T->Z->T (Z type: %d)", zecAddressKind),
				Ops:     []Op{},
				Timeout: 3 * time.Minute,
			},
		},
		zecAddressKind: zecAddressKind,
	}

	a.memoBuilder = a.buildDefaultMemo

	// verify parameters
	a.Ops = append(a.Ops, a.checkParams)

	// lock an account with from balance
	a.Ops = append(a.Ops, a.acquireUser)

	// send from transparent to shielded
	a.Ops = append(a.Ops, a.sendToShielded)

	// send swap inbound
	a.Ops = append(a.Ops, a.sendFromShieldedToTransparent)

	// verify the swap within expected range
	a.Ops = append(a.Ops, a.verifyResult)

	return &a.Actor
}

func (a *ZECShieldedSendActor) buildDefaultMemo() (string, error) {
	return "", nil
}

////////////////////////////////////////////////////////////////////////////////////////
// Ops
////////////////////////////////////////////////////////////////////////////////////////

func (a *ZECShieldedSendActor) checkParams(config *OpConfig) OpResult {
	// must be Sapling or Orchard
	if a.zecAddressKind != zec.Sapling && a.zecAddressKind != zec.Orchard {
		return OpResult{
			Error:  errors.New("zecAddressKind must be Sapling or Orchard"),
			Finish: true,
		}
	}

	maxFee, err := zec.CalculateFee(20, 5)
	if err != nil {
		return OpResult{
			Error:  fmt.Errorf("fail to calculate max fee: %w", err),
			Finish: true,
		}
	}
	a.maxFee = maxFee

	return OpResult{
		Continue: true,
	}
}

func (a *ZECShieldedSendActor) acquireUser(config *OpConfig) OpResult {
	for _, user := range config.UserAccounts {
		// skip users already being used
		if !user.Acquire() {
			continue
		}

		cl := a.Log().With().
			Str("user", user.Name()).
			Stringer("kind", a.zecAddressKind).
			Logger()
		a.SetLogger(cl)

		if !a.getZecRpcClient(user) {
			a.Log().Warn().Msg("fail to get ZEC RPC Client")
			user.Release()
			continue
		}

		// set acquired account and amounts in state context
		a.account = user

		a.fromBalance = a.getZecBalance() // transparent balance

		// skip users that don't have enough asset balance
		if a.fromBalance.LT(cosmos.NewUint(10 * a.maxFee)) {
			a.Log().Error().Msg("user has insufficient from balance")
			user.Release()
			continue
		}

		// send half the balance
		a.sendAmount = a.fromBalance.QuoUint64(2)
		a.Log().Debug().Msgf("ZEC amount for T->Sapling->T test set to half the balance: %s", a.sendAmount)

		var err error
		a.tDestAddr, err = user.GetZECAddress(zec.Transparent)
		if err != nil {
			a.Log().Error().Err(err).Msg("fail to get ZEC transparent address")
			user.Release()
			continue
		}

		break
	}

	// continue if we acquired a user
	if a.account != nil {
		a.Log().Info().Msg("acquired user")
		return OpResult{
			Continue: true,
		}
	}

	// remain pending if no user is available
	a.Log().Info().Msg("waiting for user with sufficient balance")
	return OpResult{
		Continue: false,
	}
}

func (a *ZECShieldedSendActor) sendToShielded(config *OpConfig) OpResult {
	if a.shieldingTxID == "" {
		// send from the user's zec transparent address to the shielded address
		amountToShielded := a.sendAmount.AddUint64(a.maxFee * 3)
		shieldedAddr, err := a.account.GetZECAddress(a.zecAddressKind)
		if err != nil {
			a.Log().Error().Err(err).Msg("fail to get ZEC shielded address")
		}

		var memo string
		memo, err = a.memoBuilder()
		// Skip simulation if the final memo would be too long
		if err != nil {
			a.account.Release()
			if isMemoExceedsMaxChainMemoSizeError(err) {
				return OpResult{Finish: true}
			}
			return OpResult{Error: err, Finish: true}
		}

		// create tx out
		tx := SimTx{
			Chain:     common.ZECChain,
			ToAddress: shieldedAddr,
			Coin:      common.NewCoin(common.ZECAsset, amountToShielded),
			Memo:      memo,
		}

		a.shieldingTxID = a.sendTx(tx)
		if a.shieldingTxID == "" {
			return OpResult{
				Continue: false,
			}
		}

		a.Log().Info().Str("txid", a.shieldingTxID).Msg("broadcasted T->Z shield tx")
	}

	// Ensure the shielding tx is MINED (so we have a stable anchor)
	var err error
	a.vtx, err = a.ensureMined(a.shieldingTxID)
	if err != nil {
		a.Log().Error().Err(err).Msg("T->Z ensureMined failed")
		return OpResult{Continue: false}
	}

	amountToShielded := a.sendAmount.AddUint64(a.maxFee * 3)
	a.Log().Debug().Msgf("T balance after sending to Shielded: %s, Expected: [%s]", a.getZecBalance(), a.fromBalance.Sub(amountToShielded))

	return OpResult{
		Continue: true,
	}
}

func (a *ZECShieldedSendActor) sendFromShieldedToTransparent(config *OpConfig) OpResult {
	if a.zecAddressKind == zec.Sapling {
		return a.sendFromSaplingToTransparent(config)
	} else if a.zecAddressKind == zec.Orchard {
		return a.sendFromOrchardToTransparent(config)
	}
	return OpResult{
		Finish: true,
		Error:  errors.New("unknown ZEC address kind"),
	}
}

// uses a.tDestAddr as destination transparent address
func (a *ZECShieldedSendActor) sendFromSaplingToTransparent(config *OpConfig) OpResult {
	if a.unshieldPayload != nil && a.txID == "" {
		return a.broadcastUnshield()
	}
	if a.txID != "" {
		_, err := a.ensureMined(a.txID)
		if err != nil {
			a.Log().Error().Err(err).Msg("Z->T back tx ensureMined failed")
			return OpResult{Continue: false}
		}
		return OpResult{Continue: true}
	}

	// Shielding tx should be already MINED (so we have a stable anchor)
	hdr, err := a.zecRpcClient.GetBlockHeader(a.vtx.BlockHash)
	if err != nil {
		a.Log().Error().Err(err).Msg("T→Z tx GetBlockHeader failed")
		return OpResult{Continue: false}
	}
	anchorHeight := uint32(hdr.Height)

	// raw bytes
	rawHex, err := a.zecRpcClient.GetRawTransaction(a.shieldingTxID)
	if err != nil {
		a.Log().Error().Err(err).Msg("T→Z tx GetRawTransaction failed")
		return OpResult{Continue: false}
	}
	rawBytes, _ := hex.DecodeString(rawHex)

	// 4) Decrypt notes to recover (diversifier, value, rseed, zip212)
	notes, err := zec.DecryptNotesInTx(a.account.GetZECMnemonic(), zec.RegtestNetParams.Net, rawBytes, anchorHeight)
	if err != nil || len(notes) == 0 {
		a.Log().Error().Err(err).Msg("no spendable Sapling note found in shielding tx")
		return OpResult{Continue: false}
	}
	// If multiple outputs, pick the one you sent to yourself (usually len==1 in tests)
	dn := notes[0]

	// 5) Build witness & anchor for that exact note from the chain
	blocks, err := a.fetchBlockTxsUpTo(anchorHeight)
	if err != nil {
		a.Log().Error().Err(err).Msg("fetchBlocksUpTo failed")
		return OpResult{Continue: false}
	}
	root, err := a.zecClient.GetZECFinalSaplingRootAtHeight(anchorHeight)
	if err != nil {
		a.Log().Error().Err(err).Msg("GetZECFinalSaplingRootAtHeight failed")
		return OpResult{
			Error:  fmt.Errorf("GetZECFinalSaplingRootAtHeight(%d): %w", anchorHeight, err),
			Finish: true,
		}
	}
	witnessParts, err := zec.BuildWitnessFromBlocksChecked(
		a.account.GetZECMnemonic(),
		zec.RegtestNetParams.Net,
		dn.Diversifier,
		dn.Value,
		dn.Rseed,
		dn.Zip212,
		blocks,
		zec.BranchIdNu63,
		&root,
	)
	if err != nil {
		a.Log().Error().Err(err).Msg("BuildWitnessFromBlocks failed")
		return OpResult{Continue: false}
	}
	spend := zec.SpendableNote{
		Diversifier: dn.Diversifier,
		Value:       dn.Value,
		Rseed:       dn.Rseed,
		Zip212:      dn.Zip212,
		Witness:     witnessParts.WitnessBytes,
	}

	// 6) Build & sign the Z→T transaction using the appropriate Rust function
	tip, err := a.zecLiteClient.GetHeight()
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to read current ZEC height before proving")
		return OpResult{Continue: false}
	}
	targetHeight, expiryHeight, err := shieldedSendHeights(tip)
	if err != nil {
		return OpResult{Error: err, Finish: true}
	}
	var memo string
	memo, err = a.memoBuilder()
	if err != nil {
		a.account.Release()
		return OpResult{
			Error:  err,
			Finish: true,
		}
	}
	var txb []byte
	if a.uaDestAddr != "" {
		txb, err = zec.SendSaplingShieldedMemoWithExpiryChecked(
			a.account.GetZECMnemonic(),
			zec.RegtestNetParams.Net,
			[]zec.SpendableNote{spend},
			a.tDestAddr.String(),
			a.uaDestAddr,
			witnessParts.AnchorBytes,
			targetHeight,
			memo,
			&expiryHeight,
		)
	} else {
		var memoPtr *string = nil
		if memo != "" {
			memoPtr = &memo
		}
		txb, err = zec.SendFromSaplingToTransparentWithExpiryChecked(
			a.account.GetZECMnemonic(),
			zec.RegtestNetParams.Net,
			[]zec.SpendableNote{spend},
			a.tDestAddr.String(),
			witnessParts.AnchorBytes,
			targetHeight,
			memoPtr,
			&expiryHeight,
		)
	}
	if err != nil {
		if a.uaDestAddr != "" {
			a.Log().Error().Err(err).Stringer("transparent", a.tDestAddr).Str("UA", a.uaDestAddr).Msg("zec.SendSaplingShieldedMemo failed")
		} else {
			a.Log().Error().Err(err).Stringer("transparent", a.tDestAddr).Msg("zec.SendFromSaplingToTransparent failed")
		}
		return OpResult{Continue: false}
	}

	a.unshieldPayload = txb
	return a.broadcastUnshield()
}

// uses a.tDestAddr as destination transparent address
func (a *ZECShieldedSendActor) sendFromOrchardToTransparent(config *OpConfig) OpResult {
	if a.unshieldPayload != nil && a.txID == "" {
		return a.broadcastUnshield()
	}
	if a.txID != "" {
		_, err := a.ensureMined(a.txID)
		if err != nil {
			a.Log().Error().Err(err).Msg("O->T back tx ensureMined failed")
			return OpResult{Continue: false}
		}
		return OpResult{Continue: true}
	}

	// Shielding tx should be already MINED (so we have a stable anchor)
	hdr, err := a.zecRpcClient.GetBlockHeader(a.vtx.BlockHash)
	if err != nil {
		a.Log().Error().Err(err).Msg("T→O tx GetBlockHeader failed")
		return OpResult{Continue: false}
	}
	anchorHeight := uint32(hdr.Height)

	// raw bytes
	rawHex, err := a.zecRpcClient.GetRawTransaction(a.shieldingTxID)
	if err != nil {
		a.Log().Error().Err(err).Msg("T→O tx GetRawTransaction failed")
		return OpResult{Continue: false}
	}
	rawBytes, _ := hex.DecodeString(rawHex)

	// Decrypt Orchard notes to recover (diversifier, value, rseed, rho, cmx, addr_bytes)
	orchardNotes, err := zec.DecryptOrchardNotesInTx(a.account.GetZECMnemonic(), zec.RegtestNetParams.Net, rawBytes, anchorHeight)
	if err != nil || len(orchardNotes) == 0 {
		a.Log().Error().Err(err).Msg("no spendable Orchard note found in shielding tx")
		return OpResult{Continue: false}
	}
	// If multiple outputs, pick the first one (usually len==1 in tests)
	orchardNote := orchardNotes[0]

	// Build a REAL witness & anchor for that exact note from the chain
	blocks, err := a.fetchBlockTxsUpTo(anchorHeight)
	if err != nil {
		a.Log().Error().Err(err).Msg("fetchBlocksUpTo failed")
		return OpResult{Continue: false}
	}

	root, err := a.zecClient.GetZECFinalOrchardRootAtHeight(anchorHeight)
	if err != nil {
		a.Log().Error().Err(err).Msg("GetZECFinalOrchardRootAtHeight failed")
		return OpResult{
			Error:  fmt.Errorf("GetZECFinalOrchardRootAtHeight(%d): %w", anchorHeight, err),
			Finish: true,
		}
	}

	var orchardRootPtr *[]byte
	if len(root) == 32 {
		orchardRoot := root
		orchardRootPtr = &orchardRoot
	}

	witnessParts, err := zec.BuildOrchardWitnessFromBlocksChecked(
		a.account.GetZECMnemonic(),
		zec.RegtestNetParams.Net,
		orchardNote.Diversifier,
		orchardNote.Value,
		orchardNote.Rseed,
		orchardNote.Rho,
		orchardNote.Cmx,
		blocks,
		zec.BranchIdNu63,
		orchardRootPtr,
	)
	if err != nil {
		a.Log().Error().Err(err).Msg("BuildOrchardWitnessFromBlocks failed")
		return OpResult{Continue: false}
	}

	// Create OrchardSpendableNote from the decrypted note and witness
	spend := zec.OrchardSpendableNote{
		Diversifier: orchardNote.Diversifier,
		Value:       orchardNote.Value,
		Rseed:       orchardNote.Rseed,
		Rho:         orchardNote.Rho,
		Witness:     witnessParts.WitnessBytes,
		Cmx:         orchardNote.Cmx,
		AddrBytes:   orchardNote.AddrBytes,
	}

	// Build & sign the O→T transaction using the Orchard Rust function
	tip, err := a.zecLiteClient.GetHeight()
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to read current ZEC height before proving")
		return OpResult{Continue: false}
	}
	targetHeight, expiryHeight, err := shieldedSendHeights(tip)
	if err != nil {
		return OpResult{Error: err, Finish: true}
	}
	var memo string
	memo, err = a.memoBuilder()
	if err != nil {
		a.account.Release()
		return OpResult{
			Error:  err,
			Finish: true,
		}
	}
	var txb []byte
	if a.uaDestAddr != "" {
		txb, err = zec.SendOrchardShieldedMemoWithExpiryChecked(
			a.account.GetZECMnemonic(),
			zec.RegtestNetParams.Net,
			[]zec.OrchardSpendableNote{spend},
			a.tDestAddr.String(),
			a.uaDestAddr,
			witnessParts.AnchorBytes,
			targetHeight,
			memo,
			&expiryHeight,
		)
	} else {
		var memoPtr *string = nil
		if memo != "" {
			memoPtr = &memo
		}
		txb, err = zec.SendFromOrchardToTransparentWithExpiryChecked(
			a.account.GetZECMnemonic(),
			zec.RegtestNetParams.Net,
			[]zec.OrchardSpendableNote{spend},
			a.tDestAddr.String(),
			witnessParts.AnchorBytes,
			targetHeight,
			memoPtr,
			&expiryHeight,
		)
	}
	if err != nil {
		if a.uaDestAddr != "" {
			a.Log().Error().Err(err).Stringer("transparent", a.tDestAddr).Str("UA", a.uaDestAddr).Msg("zec.SendOrchardShieldedMemo failed")
		} else {
			a.Log().Error().Err(err).Stringer("transparent", a.tDestAddr).Msg("zec.SendFromOrchardToTransparent failed")
		}
		return OpResult{Continue: false}
	}

	a.unshieldPayload = txb
	return a.broadcastUnshield()
}

// Retain proof bytes across failed broadcasts: rebuilding may pay twice when
// the original RPC timed out after accepting the transaction.
func (a *ZECShieldedSendActor) broadcastUnshield() OpResult {
	txID, err := a.zecLiteClient.BroadcastTx(a.unshieldPayload)
	if err != nil {
		a.Log().Error().Err(err).Msg("shielded broadcast not confirmed; retaining signed payload")
		return OpResult{Continue: false}
	}
	a.txID = txID
	a.Log().Info().Str("txid", txID).Msg("broadcasted unshield transaction")
	if _, err = a.ensureMined(txID); err != nil {
		a.Log().Error().Err(err).Msg("unshield transaction not mined yet")
		return OpResult{Continue: false}
	}
	return OpResult{Continue: true}
}

func (a *ZECShieldedSendActor) verifyResult(config *OpConfig) OpResult {
	// check received amount
	balance := a.getZecBalance()
	minExpected := a.fromBalance.SubUint64(a.maxFee * 3)
	maxExpected := a.fromBalance
	err := CheckReceivedAmount(balance, minExpected, maxExpected, a.Log())

	// release user
	a.account.Release()

	return OpResult{
		Finish: true,
		Error:  err,
	}
}

////////////////////////////////
// helper functions
////////////////////////////////

func (a *ZECBaseActor) getZecRpcClient(user *Account) bool {
	client, ok := user.ChainClients[common.ZECChain]
	if !ok {
		a.Log().Warn().Msg("account doesn't have ZEC chain client")
		return false
	}
	a.zecLiteClient = client

	// get ZEC specific clients
	a.zecClient, ok = a.zecLiteClient.(ZECClient)
	if !ok {
		a.Log().Warn().Msg("utxo client must be ZECClient")
		return false
	}
	a.zecRpcClient = a.zecClient.GetZECClient()
	return true
}

func (a *ZECBaseActor) getBalance(asset common.Asset) cosmos.Uint {
	if asset.IsBase() {
		userMayaAddress, err := a.account.GetAddress(common.BASEChain)
		if err != nil {
			a.Log().Fatal().Err(err).Msg("failed to get user maya address")
		}
		coins, _ := mayanode.GetBalances(userMayaAddress)
		return coins.GetCoin(asset).Amount
	}
	acct, err := a.account.ChainClients[asset.Chain].GetAccount(nil)
	if err != nil {
		a.Log().Warn().Err(err).Msg("failed to get to account")
		return cosmos.ZeroUint()
	}

	return acct.Coins.GetCoin(asset).Amount
}

func (a *ZECBaseActor) getZecBalance() cosmos.Uint {
	return a.getBalance(common.ZECAsset)
}

func (a *ZECBaseActor) sendTx(tx SimTx) string {
	client := a.zecLiteClient

	// sign transaction
	signed, err := client.SignTx(tx)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to sign tx")
		return ""
	}

	// broadcast transaction
	txid, err := client.BroadcastTx(signed)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to broadcast tx")
		return ""
	}

	return txid
}

func (a *ZECBaseActor) ensureMined(txID string) (*btcjson.TxRawResult, error) {
	var err error
	var vtx *btcjson.TxRawResult
	// Wait up to ~30s: on loaded CI runners a shielded tx can take several
	// mocknet blocks to be selected into a template even though it was
	// accepted into the mempool immediately.
	for range 30 {
		// verbose tx to get its block height (or blockhash -> header.height)
		vtx, err = a.zecRpcClient.GetRawTransactionVerbose(txID)
		if err != nil {
			return nil, fmt.Errorf("tx GetRawTransactionVerbose failed: %w", err)
		}
		// If BlockHash is empty, it’s still in mempool -> wait and refetch
		if vtx.BlockHash != "" {
			break
		}
		time.Sleep(1 * time.Second)
	}
	if vtx.BlockHash == "" {
		return nil, fmt.Errorf("tx not mined within deadline (still in mempool or dropped)")
	}
	return vtx, nil
}

// fetchBlockTxsUpTo returns tx bytes grouped by block for heights [1..height].
func (a *ZECShieldedSendActor) fetchBlockTxsUpTo(height uint32) ([][][]byte, error) {
	blocksTxs := make([][][]byte, 0, height)

	for h := uint32(1); h <= height; h++ {
		// 1) hash at height
		hashStr, err := a.zecRpcClient.GetBlockHash(int64(h))
		if err != nil {
			return nil, fmt.Errorf("GetBlockHash(%d): %w", h, err)
		}

		// 2) verbose block with verbose txs (should include tx hex)
		blk, err := a.zecRpcClient.GetBlockVerboseTx(hashStr)
		if err != nil {
			return nil, fmt.Errorf("GetBlockVerboseTx(%s): %w", hashStr, err)
		}
		if blk == nil {
			return nil, fmt.Errorf("nil block at height %d", h)
		}

		// 3) extract tx hex per tx; fall back to getrawtransaction if hex is missing
		txBytesInBlock := make([][]byte, 0, len(blk.Tx))
		for _, vtx := range blk.Tx { // vtx.Hex, vtx.Txid expected
			var hexStr string
			if vtx.Hex != "" {
				hexStr = vtx.Hex
			} else {
				// rare with verbosity=2, but safe fallback
				rawHex, err := a.zecRpcClient.GetRawTransaction(vtx.Txid)
				if err != nil {
					return nil, fmt.Errorf("getrawtransaction(%s): %w", vtx.Txid, err)
				}
				hexStr = rawHex
			}

			b, err := hex.DecodeString(hexStr)
			if err != nil {
				return nil, fmt.Errorf("decode tx hex @height %d: %w", h, err)
			}
			txBytesInBlock = append(txBytesInBlock, b)
		}

		blocksTxs = append(blocksTxs, txBytesInBlock)
	}

	return blocksTxs, nil
}
