package cosmos

import (
	"context"
	"fmt"
	"time"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/grpc/tmservice"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	ctypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	txsigning "github.com/cosmos/cosmos-sdk/types/tx/signing"
	"github.com/cosmos/cosmos-sdk/x/auth/signing"
	"github.com/cosmos/cosmos-sdk/x/auth/tx"
	atypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	btypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"

	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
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
	denom   string
	chainId string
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

	// setup tx config
	interfaceRegistry := codectypes.NewInterfaceRegistry()
	interfaceRegistry.RegisterImplementations((*sdk.Msg)(nil), &btypes.MsgSend{})
	marshaler := codec.NewProtoCodec(interfaceRegistry)
	signTypes := []txsigning.SignMode{txsigning.SignMode_SIGN_MODE_DIRECT}
	txConfig := tx.NewTxConfig(marshaler, signTypes)

	// configure chain-specific parameters
	var denom, chainId string
	switch chain {
	case common.KUJIChain:
		denom = "ukuji"
		chainId = "harpoon-2"
	case common.THORChain:
		denom = "rune"
		chainId = "thorchain"
	default:
		return nil, fmt.Errorf("unsupported cosmos chain: %s", chain)
	}

	return &Client{
		chain:    chain,
		grpc:     grpc,
		txConfig: txConfig,
		keys:     keys,
		privKey:  privKey,
		pubKey:   pubKey,
		address:  address,
		denom:    denom,
		chainId:  chainId,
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

	// process balances for the configured denom
	nativeCoins := make([]common.Coin, 0)
	for _, coin := range balances.Balances {
		if coin.Denom == c.denom {
			var amount sdk.Int
			var asset common.Asset

			// handle chain-specific conversions
			switch c.chain {
			case common.KUJIChain:
				amount = coin.Amount.Mul(sdk.NewInt(100)) // 1e6 -> 1e8
				asset = common.KUJIAsset
			case common.THORChain:
				amount = coin.Amount // rune is already 1e8
				asset = common.RUNEAsset
			default:
				continue
			}

			amountUint := sdk.NewUintFromBigInt(amount.BigInt())
			nativeCoins = append(nativeCoins, common.NewCoin(asset, amountUint))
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

	// create message with chain-specific amount conversion
	var amount sdk.Int
	switch c.chain {
	case common.KUJIChain:
		amount = sdk.NewIntFromBigInt(tx.Coin.Amount.Quo(sdk.NewUint(100)).BigInt()) // 1e8 -> 1e6
	case common.THORChain:
		amount = sdk.NewIntFromBigInt(tx.Coin.Amount.BigInt()) // rune is already 1e8
	default:
		return nil, fmt.Errorf("unsupported cosmos chain: %s", c.chain)
	}

	coins := []sdk.Coin{sdk.NewCoin(c.denom, amount)}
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
	txBuilder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin(c.denom, sdk.NewInt(2000))))
	txBuilder.SetGasLimit(100_000)

	// configure signing
	sigData := &txsigning.SingleSignatureData{
		SignMode: c.txConfig.SignModeHandler().DefaultMode(),
	}
	cpk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, c.pubKey.String())
	if err != nil {
		return nil, fmt.Errorf("fail to get cosmoos pubkey: %w", err)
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
		ChainID:       c.chainId,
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
