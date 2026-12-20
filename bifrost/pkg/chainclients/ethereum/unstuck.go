package ethereum

import (
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum"
	ecommon "github.com/ethereum/go-ethereum/common"
	ecore "github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/core/txpool"
	etypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/rs/zerolog"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	sharedevm "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signing"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
)

func (c *Client) unstuck() {
	c.logger.Info().Msg("start ETH chain unstuck process")
	defer c.logger.Info().Msg("stop ETH chain unstuck process")
	defer c.wg.Done()
	for {
		select {
		case <-c.stopchan:
			// time to exit
			return
		case <-time.After(constants.MayachainBlockTime):
			c.unstuckAction()
		}
	}
}

func (c *Client) unstuckAction() {
	// Honour HALTSIGNING / HALTSIGNING<CHAIN> before an unstuck pass: unstuckTx builds
	// and TSS-signs a fresh cancel transaction, bypassing signer/sign.go's halt check.
	if signing.IsSigningHalted(c.bridge, common.ETHChain, c.logger) {
		return
	}

	height, err := c.bridge.GetBlockHeight()
	if err != nil {
		c.logger.Err(err).Msg("fail to get MAYAChain block height")
		return
	}

	// We only attempt unstuck on transactions within the reschedule buffer blocks of the
	// next signing period. This will ensure we do not clear the signer cache and
	// re-attempt signing right before a reschedule, which may assign to a different vault
	// (behavior post https://gitlab.com/thorchain/thornode/-/merge_requests/3266 should
	// not) or adjust gas values for the tx out. This should result in no more than one
	// sign and broadcast per signing period for a given outbound.
	constValues, err := c.bridge.GetConstants()
	if err != nil {
		c.logger.Err(err).Msg("failed to get MAYAChain constants")
		return
	}
	signingPeriod := constValues[constants.SigningTransactionPeriod.String()]
	if signingPeriod <= 0 {
		c.logger.Err(err).Int64("signingPeriod", signingPeriod).Msg("invalid signing period")
		return
	}
	rescheduleBufferBlocks := config.GetBifrost().Signer.RescheduleBufferBlocks
	txWaitBlocks := signingPeriod - rescheduleBufferBlocks

	signedTxItems, err := c.ethScanner.blockMetaAccessor.GetSignedTxItems()
	if err != nil {
		c.logger.Err(err).Msg("fail to get all signed tx items")
		return
	}
	for _, item := range signedTxItems {
		clog := c.logger.With().
			Str("txid", item.Hash).
			Str("vault", item.VaultPubKey).
			Interface("txout", item.TxOutItem).
			Logger()

		// this should not possible , but just skip it
		if item.Height > height {
			clog.Warn().Msg("signed outbound height greater than current mayachain height")
			continue
		}

		if (height - item.Height) < txWaitBlocks {
			// not time yet , continue to wait for this tx to commit
			continue
		}

		// only attempt unstuck during the reschedule buffer of the signing period, until
		// the outbound is a full signing period old: MAYAChain has then rescheduled it
		// (LackSigning, which ignores signing halts), possibly to another vault, so the
		// old tx is cancelled on the first pass. After a signing halt that outlasted the
		// period (the halt check above skipped every buffer window), waiting for the
		// next window left the old tx able to confirm while the new vault pays too. A
		// race remains, as in THORNode: the new vault may broadcast the replacement in
		// the same block the cancel is signed, before the cancel replaces the old tx.
		if item.TxOutItem != nil && height-item.TxOutItem.Height < signingPeriod {
			periodBlock := (height - item.TxOutItem.Height) % signingPeriod
			if signingPeriod-periodBlock > rescheduleBufferBlocks {
				clog.Warn().Msg("waiting for start of reschedule buffer blocks to unstuck")
				continue
			}
		}

		clog.Warn().Msg("attempting unstuck")

		err = c.unstuckTx(clog, item)
		if errors.Is(err, sharedevm.ErrKeepUnstuckPending) {
			clog.Warn().Err(err).Msg("skip unstuck for now")
			continue
		}
		if err != nil {
			clog.Err(err).Msg("failed to unstuck tx")
			// Break on error so that if a keysign fails from members getting out of sync
			// (for multiple cancel transactions)
			// all vault members will together next try to keysign the first item in the list.
			break
		}

		// remove stuck transaction from block meta
		if err = c.ethScanner.blockMetaAccessor.RemoveSignedTxItem(item.Hash); err != nil {
			clog.Err(err).Msg("failed to remove block meta tx item")
		}
	}
}

// unstuckTx is the method used to unstuck ETH address
// when unstuckTx return an err , then the same hash should retry otherwise it can be removed
func (c *Client) unstuckTx(clog zerolog.Logger, item types.SignedTxItem) error {
	ctx, cancel := c.getContext()
	defer cancel()
	tx, pending, err := c.client.TransactionByHash(ctx, ecommon.HexToHash(item.Hash))
	if err != nil {
		if errors.Is(err, ethereum.NotFound) {
			clog.Err(err).Msg("transaction not found on chain")

			// dropped from the mempool or reorged out: clear the signer cache so
			// the outbound can be signed again instead of staying stuck
			c.signerCacheManager.RemoveSigned(item.Hash)

			return nil
		}
		return fmt.Errorf("fail to get transaction by hash: %s, error: %w", item.Hash, err)
	}
	// the transaction is not pending any more
	if !pending {
		clog.Info().Msg("transaction already committed")
		return nil
	}

	pubKey, err := common.NewPubKey(item.VaultPubKey)
	if err != nil {
		return fmt.Errorf("%w: invalid vault public key: %w", sharedevm.ErrKeepUnstuckPending, err)
	}
	intent, err := sharedevm.EVMUnstuckIntent(ctx, c.bridge, item.TxOutItem, c.GetChain(), pubKey)
	if err != nil {
		return err
	}

	address, err := pubKey.GetAddress(common.ETHChain)
	if err != nil {
		return fmt.Errorf("%w: fail to get ETH address: %w", sharedevm.ErrKeepUnstuckPending, err)
	}

	clog = clog.With().Uint64("nonce", tx.Nonce()).Logger()
	clog.Info().Msg("cancel tx with nonce")

	// double the current suggest gas price
	currentGasRate := big.NewInt(1).Mul(c.GetGasPrice(), big.NewInt(2))
	// inflate the originGasPrice by 10% as per ETH chain , the transaction to cancel an existing tx in the mempool
	// need to pay at least 10% more than the original price , otherwise it will not allow it.
	// the error will be "replacement transaction underpriced"
	// this is the way how to get 110% of the original gas price
	originGasPrice := tx.GasPrice()
	inflatedOriginalGasPrice := big.NewInt(1).Div(big.NewInt(1).Mul(tx.GasPrice(), big.NewInt(11)), big.NewInt(10))
	if inflatedOriginalGasPrice.Cmp(currentGasRate) > 0 {
		currentGasRate = big.NewInt(1).Mul(originGasPrice, big.NewInt(2))
	}

	var cancelTx *etypes.Transaction
	if c.cfg.BlockScanner.FixedGasRate == 0 {
		to := ecommon.HexToAddress(address.String())

		// tip cap at configured percentage of max fee
		tipCap := new(big.Int).Mul(currentGasRate, big.NewInt(int64(c.cfg.MaxGasTipPercentage)))
		tipCap.Div(tipCap, big.NewInt(100))

		cancelTx = etypes.NewTx(&etypes.DynamicFeeTx{
			ChainID:   c.chainID,
			Nonce:     tx.Nonce(),
			To:        &to,
			Value:     big.NewInt(0),
			Gas:       c.cfg.BlockScanner.MaxGasLimit,
			GasFeeCap: currentGasRate,
			GasTipCap: tipCap,
		})
	} else {
		cancelTx = etypes.NewTransaction(tx.Nonce(), ecommon.HexToAddress(address.String()), big.NewInt(0), c.cfg.BlockScanner.MaxGasLimit, currentGasRate, nil)
	}

	rawBytes, err := c.kw.Sign(cancelTx, pubKey, intent)
	if err != nil {
		return fmt.Errorf("fail to sign tx for cancelling with nonce: %d, err: %w", tx.Nonce(), err)
	}
	broadcastTx := &etypes.Transaction{}
	if err = broadcastTx.UnmarshalJSON(rawBytes); err != nil {
		return fmt.Errorf("fail to unmarshal tx, err: %w", err)
	}
	ctx, cancel = c.getContext()
	defer cancel()
	if err = c.client.SendTransaction(ctx, broadcastTx); err != nil && err.Error() != txpool.ErrAlreadyKnown.Error() && err.Error() != ecore.ErrNonceTooLow.Error() {
		return fmt.Errorf("fail to broadcast the cancel transaction, hash: %s, err: %w", item.Hash, err)
	}

	clog = clog.With().Stringer("unstuck_txid", broadcastTx.Hash()).Logger()
	clog.Info().Msg("broadcast new tx, old tx cancelled")

	// add cancel transaction to signer cache so scanner removes outbound on confirmation
	toi := item.TxOutItem
	err = c.signerCacheManager.SetSignedWithTTL(toi.CacheHash(), toi.CacheVault(c.GetChain()), broadcastTx.Hash().Hex(), c.cfg.SignerCacheExpiry)
	if err != nil {
		clog.Err(err).Msg("fail to set signed tx, unstuck outbound will not retry")
	}

	return nil
}

// AddSignedTxItem add the transaction to key value store
func (c *Client) AddSignedTxItem(hash string, height int64, vaultPubKey string, toi *stypes.TxOutItem) error {
	return c.ethScanner.blockMetaAccessor.AddSignedTxItem(types.SignedTxItem{
		Hash:        hash,
		Height:      height,
		VaultPubKey: vaultPubKey,
		TxOutItem:   toi,
	})
}
