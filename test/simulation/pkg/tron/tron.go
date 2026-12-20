// Package tron is the simulation's TRON wallet. It is a test wallet, not a
// vault: the node builds its transactions (/wallet/createtransaction) and the
// wallet checks the txid against raw_data_hex and signs it locally.
package tron

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	ecrypto "github.com/ethereum/go-ethereum/crypto"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

type Client struct {
	chain   common.Chain
	host    string
	http    *http.Client
	privKey *ecdsa.PrivateKey
	address common.Address
}

var _ LiteChainClient = &Client{}

func NewConstructor(host string) LiteChainClientConstructor {
	return func(chain common.Chain, keys *ExKeys) (LiteChainClient, error) {
		return NewClient(chain, host, keys)
	}
}

func NewClient(chain common.Chain, host string, keys *ExKeys) (LiteChainClient, error) {
	priv, err := keys.GetPrivateKey()
	if err != nil {
		return nil, fmt.Errorf("fail to get private key: %w", err)
	}
	pk, err := cryptocodec.ToTmPubKeyInterface(priv.PubKey())
	if err != nil {
		return nil, fmt.Errorf("fail to get tm pub key: %w", err)
	}
	pubKey, err := common.NewPubKeyFromCrypto(pk)
	if err != nil {
		return nil, fmt.Errorf("fail to get pub key: %w", err)
	}
	address, err := pubKey.GetAddress(chain)
	if err != nil {
		return nil, fmt.Errorf("fail to get TRON address: %w", err)
	}
	ecdsaKey, err := evm.GetPrivateKey(priv)
	if err != nil {
		return nil, err
	}
	return &Client{
		chain:   chain,
		host:    strings.TrimRight(host, "/"),
		http:    &http.Client{Timeout: 15 * time.Second},
		privKey: ecdsaKey,
		address: address,
	}, nil
}

func (c *Client) post(path string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	resp, err := c.http.Post(c.host+"/"+path, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: status %d", path, resp.StatusCode)
	}
	return json.Unmarshal(data, out)
}

func (c *Client) GetAccount(pk *common.PubKey) (*common.Account, error) {
	address := c.address
	if pk != nil {
		var err error
		if address, err = pk.GetAddress(c.chain); err != nil {
			return nil, err
		}
	}
	var acct struct {
		Balance int64 `json:"balance"`
	}
	if err := c.post("wallet/getaccount", map[string]any{"address": address.String(), "visible": true}, &acct); err != nil {
		return nil, err
	}
	coin := common.NewCoin(common.TRXAsset, cosmos.NewUint(uint64(acct.Balance)).MulUint64(100))
	return &common.Account{Coins: common.Coins{coin}}, nil
}

func (c *Client) GetHeight() (int64, error) {
	var b struct {
		Header struct {
			RawData struct {
				Number int64 `json:"number"`
			} `json:"raw_data"`
		} `json:"block_header"`
	}
	if err := c.post("wallet/getnowblock", map[string]any{}, &b); err != nil {
		return 0, err
	}
	return b.Header.RawData.Number, nil
}

type signedTx struct {
	TxID       string          `json:"txID"`
	RawData    json.RawMessage `json:"raw_data"`
	RawDataHex string          `json:"raw_data_hex"`
	Signature  []string        `json:"signature"`
	Visible    bool            `json:"visible"`
}

// SignTx signs a TRX transfer with the memo in the transaction data. TRC20
// deposits are not implemented yet.
func (c *Client) SignTx(tx SimTx) ([]byte, error) {
	if !tx.Coin.Asset.Equals(common.TRXAsset) {
		return nil, fmt.Errorf("TRON simulation wallet only sends TRX, not %s", tx.Coin.Asset)
	}
	var built signedTx
	err := c.post("wallet/createtransaction", map[string]any{
		"owner_address": c.address.String(),
		"to_address":    tx.ToAddress.String(),
		"amount":        tx.Coin.Amount.QuoUint64(100).Uint64(),
		"extra_data":    tx.Memo,
		"visible":       true,
	}, &built)
	if err != nil {
		return nil, err
	}
	raw, err := hex.DecodeString(built.RawDataHex)
	if err != nil {
		return nil, err
	}
	id := sha256.Sum256(raw)
	if hex.EncodeToString(id[:]) != built.TxID {
		return nil, fmt.Errorf("txID %s does not match raw_data_hex", built.TxID)
	}
	sig, err := ecrypto.Sign(id[:], c.privKey)
	if err != nil {
		return nil, err
	}
	built.Signature = []string{hex.EncodeToString(sig)}
	built.Visible = true
	return json.Marshal(built)
}

func (c *Client) BroadcastTx(signed []byte) (string, error) {
	var tx map[string]any
	if err := json.Unmarshal(signed, &tx); err != nil {
		return "", err
	}
	var resp struct {
		Result  bool   `json:"result"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := c.post("wallet/broadcasttransaction", tx, &resp); err != nil {
		return "", err
	}
	if !resp.Result && resp.Code != "DUP_TRANSACTION_ERROR" {
		msg, _ := hex.DecodeString(resp.Message)
		return "", fmt.Errorf("broadcast failed: %s %s", resp.Code, msg)
	}
	id, _ := tx["txID"].(string)
	return id, nil
}
