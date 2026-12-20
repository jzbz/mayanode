package utxo

import (
	"fmt"

	"github.com/gcash/bchd/bchec"
	bchchaincfg "github.com/gcash/bchd/chaincfg"
	bchwire "github.com/gcash/bchd/wire"
	"github.com/gcash/bchutil"
	"github.com/rs/zerolog/log"

	bchtxscript "gitlab.com/mayachain/mayanode/bifrost/txscript/bchd-txscript"
	"gitlab.com/mayachain/mayanode/common"
)

// getChainCfgBCH returns the Bitcoin Cash network parameters.
func (c *Client) getChainCfgBCH() *bchchaincfg.Params {
	switch common.CurrentChainNetwork {
	case common.MockNet:
		return &bchchaincfg.RegressionNetParams
	case common.TestNet:
		return &bchchaincfg.TestNet3Params
	case common.MainNet, common.StageNet:
		return &bchchaincfg.MainNetParams
	default:
		log.Error().Msg("unsupported chain network")
		return nil
	}
}

// bchScript returns the pay-to-address script of a BCH CashAddr.
func (c *Client) bchScript(address string) ([]byte, error) {
	addr, err := bchutil.DecodeAddress(address, c.getChainCfgBCH())
	if err != nil {
		return nil, fmt.Errorf("fail to decode address(%s): %w", address, err)
	}
	return bchtxscript.PayToAddrScript(addr)
}

// signUTXOBCH signs a P2PKH input with SIGHASH_ALL|SIGHASH_FORKID and checks it.
func (c *Client) signUTXOBCH(redeemTx *bchwire.MsgTx, amount int64, sourceScript []byte, idx int) error {
	privKey, _ := bchec.PrivKeyFromBytes(bchec.S256(), c.getPrivKey().Serialize())
	signable := bchtxscript.NewPrivateKeySignable(privKey)
	sig, err := bchtxscript.RawTxInECDSASignature(redeemTx, idx, sourceScript, bchtxscript.SigHashAll, signable, amount)
	if err != nil {
		return fmt.Errorf("fail to sign tx input: %w", err)
	}
	sigscript, err := bchtxscript.NewScriptBuilder().AddData(sig).AddData(signable.GetPubKey().SerializeCompressed()).Script()
	if err != nil {
		return fmt.Errorf("fail to build signature script: %w", err)
	}
	redeemTx.TxIn[idx].SignatureScript = sigscript
	engine, err := bchtxscript.NewEngine(sourceScript, redeemTx, idx, bchtxscript.StandardVerifyFlags, nil, nil, amount)
	if err != nil {
		return fmt.Errorf("fail to create engine: %w", err)
	}
	if err = engine.Execute(); err != nil {
		return fmt.Errorf("fail to execute the script: %w", err)
	}
	return nil
}
