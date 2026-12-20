package utxo

import (
	"fmt"

	"github.com/btcsuite/btcd/btcec"
	btctxscript "gitlab.com/mayachain/mayanode/bifrost/txscript/txscript"

	dashchaincfg "gitlab.com/mayachain/dashd-go/chaincfg"
	dashtxscript "gitlab.com/mayachain/dashd-go/txscript"
	dashwire "gitlab.com/mayachain/dashd-go/wire"

	"github.com/rs/zerolog/log"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/dash"
	"gitlab.com/mayachain/mayanode/common"
)

// Dash chain config helper kept alongside Dash-specific signing.
func (c *Client) getChainCfgDASH() *dashchaincfg.Params {
	switch common.CurrentChainNetwork {
	case common.MockNet:
		return &dashchaincfg.RegressionNetParams
	case common.MainNet:
		return &dashchaincfg.MainNetParams
	case common.StageNet:
		return &dashchaincfg.MainNetParams
	default:
		log.Error().Msg("unsupported chain")
		return nil
	}
}

// signUTXODASH signs a Dash transaction input using Dash's RawTxInSignature helper.
func (c *Client) signUTXODASH(redeemTx *dashwire.MsgTx, amount int64, sourceScript []byte, idx int) error {
	v1PrivateKey, _ := btcec.PrivKeyFromBytes(btcec.S256(), c.getPrivKey().Serialize())
	signable := btctxscript.NewPrivateKeySignable(v1PrivateKey)
	sig, err := dash.RawTxInSignatureUsingSignable(redeemTx, idx, sourceScript, dashtxscript.SigHashAll, signable)
	if err != nil {
		return fmt.Errorf("fail to sign tx input: %w", err)
	}

	pkData := signable.GetPubKey().SerializeCompressed()
	sigscript, err := dashtxscript.NewScriptBuilder().AddData(sig).AddData(pkData).Script()
	if err != nil {
		return fmt.Errorf("fail to build signature script: %w", err)
	}
	redeemTx.TxIn[idx].SignatureScript = sigscript
	flag := dashtxscript.StandardVerifyFlags
	engine, err := dashtxscript.NewEngine(sourceScript, redeemTx, idx, flag, nil, nil, amount)
	if err != nil {
		return fmt.Errorf("fail to create engine: %w", err)
	}
	if err = engine.Execute(); err != nil {
		return fmt.Errorf("fail to execute the script: %w", err)
	}
	return nil
}

// DashRawTransactionInfo captures the subset of raw tx fields needed for InstantSend checks.
type DashRawTransactionInfo struct {
	Confirmations       int64 `json:"confirmations"`
	InstantLock         bool  `json:"instantlock"`
	InstantLockInternal bool  `json:"instantlock_internal"`
}

// DashGetRawTransactionInfo fetches raw transaction info including InstantSend flags.
func (c *Client) DashGetRawTransactionInfo(txid string) (DashRawTransactionInfo, error) {
	if !c.chain.Equals(common.DASHChain) {
		return DashRawTransactionInfo{}, fmt.Errorf("DashGetRawTransactionInfo only valid for DASH chain, got %s", c.chain)
	}

	var result DashRawTransactionInfo
	if err := c.rpc.Call(&result, "getrawtransaction", txid, true); err != nil {
		return DashRawTransactionInfo{}, err
	}

	return result, nil
}
