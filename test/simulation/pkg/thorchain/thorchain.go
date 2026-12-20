package thorchain

import (
	"context"
	"fmt"
	"time"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/grpc/tmservice"
	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	ctypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	txsigning "github.com/cosmos/cosmos-sdk/types/tx/signing"
	"github.com/cosmos/cosmos-sdk/x/auth/signing"
	atypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	btypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/rs/zerolog/log"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"gitlab.com/mayachain/mayanode/app"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"

	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	mayatypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// Helpers
////////////////////////////////////////////////////////////////////////////////////////

func ctx() context.Context {
	return context.Background()
}

////////////////////////////////////////////////////////////////////////////////////////
// Cosmos
////////////////////////////////////////////////////////////////////////////////////////

type Client struct {
	chain    common.Chain
	grpc     *grpc.ClientConn
	txConfig client.TxConfig

	keys    *ExKeys
	privKey ctypes.PrivKey
	pubKey  common.PubKey
	address common.Address
}

var _ LiteChainClient = &Client{}

func NewConstructor(host string) LiteChainClientConstructor {
	return func(chain common.Chain, keys *ExKeys) (LiteChainClient, error) {
		return NewClient(chain, host, keys)
	}
}

func NewClient(chain common.Chain, host string, keys *ExKeys) (LiteChainClient, error) {
	// extract the private key
	privKey, err := keys.GetPrivateKey()
	if err != nil {
		return nil, fmt.Errorf("fail to get private key: %w", err)
	}

	// derive the public key
	pk, err := cryptocodec.ToTmPubKeyInterface(privKey.PubKey())
	if err != nil {
		return nil, fmt.Errorf("fail to get tm pub key: %w", err)
	}
	pubKey, err := common.NewPubKeyFromCrypto(pk)
	if err != nil {
		return nil, fmt.Errorf("fail to get pub key: %w", err)
	}

	// get pubkey address for the chain
	address, err := pubKey.GetAddress(chain)
	if err != nil {
		return nil, fmt.Errorf("fail to get address from pubkey(%s): %w", pk, err)
	}

	// dial rpc
	grpc, err := grpc.Dial(host, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("fail to dial rpc: %w", err)
	}

	// Create encoding config
	encodingConfig := app.MakeEncodingConfig()

	return &Client{
		chain:    chain,
		grpc:     grpc,
		txConfig: encodingConfig.TxConfig,
		keys:     keys,
		privKey:  privKey,
		pubKey:   pubKey,
		address:  address,
	}, nil
}

func (c *Client) GetAccount(pk *common.PubKey) (*common.Account, error) {
	address := c.address
	if pk != nil {
		var err error
		address, err = pk.GetAddress(c.chain)
		if err != nil {
			return nil, fmt.Errorf("fail to get address from pubkey(%s): %w", pk, err)
		}
	}

	// get balances
	balanceReq := &btypes.QueryAllBalancesRequest{Address: address.String()}
	balances, err := btypes.NewQueryClient(c.grpc).AllBalances(ctx(), balanceReq)
	if err != nil {
		return nil, fmt.Errorf("fail to get account balance: %w", err)
	}

	// only rune is supported
	nativeCoins := make([]common.Coin, 0)
	for _, coin := range balances.Balances {
		if coin.Denom == "rune" {
			amountUint := sdk.NewUintFromBigInt(coin.Amount.BigInt())
			nativeCoins = append(nativeCoins, common.NewCoin(common.RUNEAsset, amountUint))
		}
	}

	// get account sequence
	accountReq := &atypes.QueryAccountRequest{Address: address.String()}
	account, err := atypes.NewQueryClient(c.grpc).Account(ctx(), accountReq)
	if err != nil {
		return nil, fmt.Errorf("fail to get account: %w", err)
	}

	// decode account response
	ba := new(atypes.BaseAccount)
	err = ba.Unmarshal(account.GetAccount().Value)
	if err != nil {
		return nil, fmt.Errorf("fail to unmarshal account: %w", err)
	}

	return &common.Account{
		Sequence:      int64(ba.Sequence),
		AccountNumber: int64(ba.AccountNumber),
		Coins:         nativeCoins,
	}, nil
}

func (c *Client) SignTx(tx SimTx) ([]byte, error) {
	// get account
	account, err := c.GetAccount(nil)
	if err != nil {
		return nil, fmt.Errorf("fail to get account: %w", err)
	}

	// create message
	coins := []sdk.Coin{sdk.NewCoin("rune", sdk.NewIntFromBigInt(tx.Coin.Amount.BigInt()))}
	msg := &btypes.MsgSend{
		FromAddress: c.address.String(),
		ToAddress:   tx.ToAddress.String(),
		Amount:      coins,
	}

	// build transaction
	txBuilder := c.txConfig.NewTxBuilder()
	err = txBuilder.SetMsgs(msg)
	if err != nil {
		return nil, fmt.Errorf("fail to set messages: %w", err)
	}
	txBuilder.SetMemo(tx.Memo)
	txBuilder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin("rune", sdk.NewInt(2000000))))
	txBuilder.SetGasLimit(100_000)

	// configure signing
	sigData := &txsigning.SingleSignatureData{
		SignMode: c.txConfig.SignModeHandler().DefaultMode(),
	}
	cpk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, c.pubKey.String())
	if err != nil {
		return nil, fmt.Errorf("fail to get cosmos pubkey: %w", err)
	}
	sig := txsigning.SignatureV2{
		PubKey:   cpk,
		Data:     sigData,
		Sequence: uint64(account.Sequence),
	}

	// set signature
	err = txBuilder.SetSignatures(sig)
	if err != nil {
		return nil, fmt.Errorf("unable to initial SetSignatures on txBuilder: %w", err)
	}
	signable := txBuilder.GetTx()

	// sign transaction
	modeHandler := c.txConfig.SignModeHandler()
	signingData := signing.SignerData{
		ChainID:       "thorchain",
		AccountNumber: uint64(account.AccountNumber),
		Sequence:      uint64(account.Sequence),
	}
	signBytes, err := modeHandler.GetSignBytes(modeHandler.DefaultMode(), signingData, signable)
	if err != nil {
		return nil, fmt.Errorf("fail to get sign bytes: %w", err)
	}
	sigData.Signature, err = c.privKey.Sign(signBytes)
	if err != nil {
		return nil, fmt.Errorf("fail to sign: %w", err)
	}

	// verify signature
	if !cpk.VerifySignature(signBytes, sigData.Signature) {
		return nil, fmt.Errorf("fail to verify signature")
	}

	// set signatures on tx
	err = txBuilder.SetSignatures(sig)
	if err != nil {
		return nil, fmt.Errorf("fail to set signatures: %w", err)
	}

	// encode tx
	txBytes, err := c.txConfig.TxEncoder()(txBuilder.GetTx())
	if err != nil {
		return nil, fmt.Errorf("fail to encode tx: %w", err)
	}

	return txBytes, nil
}

func (c *Client) BroadcastTx(signed []byte) (string, error) {
	broadcastReq := &txtypes.BroadcastTxRequest{
		TxBytes: signed,
		Mode:    txtypes.BroadcastMode_BROADCAST_MODE_SYNC,
	}
	txService := txtypes.NewServiceClient(c.grpc)
	broadcast, err := txService.BroadcastTx(ctx(), broadcastReq)
	if err != nil {
		return "", fmt.Errorf("fail to broadcast tx: %w", err)
	}
	res := broadcast.TxResponse
	if res.Code != 0 {
		return "", fmt.Errorf("fail to broadcast tx: code %d - %s", res.Code, res.Logs.String())
	}

	// wait for block inclusion
	txReq := &txtypes.GetTxRequest{Hash: broadcast.TxResponse.TxHash}
	for {
		time.Sleep(500 * time.Millisecond)
		response, err := txService.GetTx(ctx(), txReq)
		if err == nil && response.TxResponse != nil {
			break
		}
	}

	return broadcast.TxResponse.TxHash, nil
}

func (c *Client) SignAndBroadcast(msgs ...sdk.Msg) (string, error) {
	// get account details for sequence and account number
	account, err := c.GetAccount(nil)
	if err != nil {
		return "", fmt.Errorf("fail to get account: %w", err)
	}

	// build transaction
	txBuilder := c.txConfig.NewTxBuilder()
	err = txBuilder.SetMsgs(msgs...) // Use the passed-in messages
	if err != nil {
		return "", fmt.Errorf("fail to set messages: %w", err)
	}
	// Adjust fees and gas as needed
	txBuilder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin("rune", sdk.NewInt(2000000))))
	txBuilder.SetGasLimit(200_000)

	// --- The rest of this is your existing signing logic from SignTx ---

	// configure signing
	sigData := &txsigning.SingleSignatureData{
		SignMode: c.txConfig.SignModeHandler().DefaultMode(),
	}
	cpk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, c.pubKey.String())
	if err != nil {
		return "", fmt.Errorf("fail to get cosmos pubkey: %w", err)
	}
	sig := txsigning.SignatureV2{
		PubKey:   cpk,
		Data:     sigData,
		Sequence: uint64(account.Sequence),
	}
	err = txBuilder.SetSignatures(sig)
	if err != nil {
		return "", fmt.Errorf("unable to initial SetSignatures on txBuilder: %w", err)
	}

	// sign transaction
	modeHandler := c.txConfig.SignModeHandler()
	signingData := signing.SignerData{
		ChainID:       "thorchain",
		AccountNumber: uint64(account.AccountNumber),
		Sequence:      uint64(account.Sequence),
	}
	signBytes, err := modeHandler.GetSignBytes(modeHandler.DefaultMode(), signingData, txBuilder.GetTx())
	if err != nil {
		return "", fmt.Errorf("fail to get sign bytes: %w", err)
	}
	sigData.Signature, err = c.privKey.Sign(signBytes)
	if err != nil {
		return "", fmt.Errorf("fail to sign: %w", err)
	}
	err = txBuilder.SetSignatures(sig)
	if err != nil {
		return "", fmt.Errorf("fail to set signatures: %w", err)
	}

	// encode tx
	txBytes, err := c.txConfig.TxEncoder()(txBuilder.GetTx())
	if err != nil {
		return "", fmt.Errorf("fail to encode tx: %w", err)
	}

	// --- This is your existing broadcast logic from BroadcastTx ---
	broadcastReq := &txtypes.BroadcastTxRequest{
		TxBytes: txBytes,
		Mode:    txtypes.BroadcastMode_BROADCAST_MODE_SYNC,
	}
	txService := txtypes.NewServiceClient(c.grpc)

	broadcast, err := txService.BroadcastTx(ctx(), broadcastReq)
	if err != nil {
		return "", fmt.Errorf("fail to broadcast tx: %w", err)
	}
	res := broadcast.TxResponse
	if res.Code != 0 {
		return "", fmt.Errorf("fail to broadcast tx: code %d - %s (RawLog: %s)", res.Code, res.Logs.String(), res.RawLog)
	}

	// wait for block inclusion
	txReq := &txtypes.GetTxRequest{Hash: broadcast.TxResponse.TxHash}
	for {
		time.Sleep(500 * time.Millisecond)
		response, err := txService.GetTx(ctx(), txReq)
		if err == nil && response.TxResponse != nil {
			break
		}
	}

	return broadcast.TxResponse.TxHash, nil
}

////////////////////////////////////////////////////////////////////////////////////////
// GetHeight
////////////////////////////////////////////////////////////////////////////////////////

func (c *Client) GetHeight() (int64, error) {
	tmService := tmservice.NewServiceClient(c.grpc)
	res, err := tmService.GetLatestBlock(ctx(), &tmservice.GetLatestBlockRequest{})
	if err != nil {
		return 0, fmt.Errorf("fail to get latest block: %w", err)
	}
	return res.Block.Header.Height, nil
}

// //////////////////////////////////////////////////////////////////////////////////////
// SetMimir
// //////////////////////////////////////////////////////////////////////////////////////
func (c *Client) SetMimir(key string, value int64) error {
	// The signer address (c.address) must be an admin/node address.
	addrStr := c.address.String()
	hr, bzSigner, err := bech32.DecodeAndConvert(addrStr)
	if err != nil {
		return fmt.Errorf("failed to decode address '%s': %w", addrStr, err)
	}
	expectedPrefix := common.THORChain.AddressPrefix(common.CurrentChainNetwork)
	if hr != expectedPrefix {
		return fmt.Errorf("unexpected thorchain address prefix: %s", hr)
	}
	if len(bzSigner) == 0 {
		return fmt.Errorf("decoded signer address is empty")
	}
	signer := cosmos.AccAddress(bzSigner)
	if signer.Empty() {
		return fmt.Errorf("client address is empty, cannot sign mimir tx")
	}

	// THORChain MsgMimir
	msg := mayatypes.NewMsgMimir(key, value, signer)

	txHash, err := c.SignAndBroadcast(msg)
	if err != nil {
		return fmt.Errorf("failed to set mimir via transaction: %w", err)
	}

	log.Debug().Str("key", key).Int64("value", value).Str("txHash", txHash).Msg("Mimir set transaction broadcasted")
	return nil
}
