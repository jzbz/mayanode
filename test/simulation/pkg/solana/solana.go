// Package solana is the simulation LiteChainClient for Solana: native SOL
// System transfers with one Memo instruction, signed with stdlib ed25519.
package solana

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/mr-tron/base58"
	"github.com/rs/zerolog/log"
	tmcrypto "github.com/tendermint/tendermint/crypto/ed25519"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// Constants
////////////////////////////////////////////////////////////////////////////////////////

const (
	systemProgramID = "11111111111111111111111111111111"
	memoProgramID   = "MemoSq4gqABAXKb96qnH8TysNcWxMyWCqXgDLGmfcHr"

	// lamportsPerUnit converts MAYAChain units (1e8) to lamports (1e9).
	lamportsPerUnit = 10

	rpcTimeout   = 15 * time.Second
	maxRPCBody   = 4 << 20
	finalizedCmt = "finalized"
)

////////////////////////////////////////////////////////////////////////////////////////
// Client
////////////////////////////////////////////////////////////////////////////////////////

type Client struct {
	chain   common.Chain
	host    string
	http    *http.Client
	privKey ed25519.PrivateKey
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
	eddsaPrivKey, err := keys.GetPrivateKeyEDDSA()
	if err != nil {
		return nil, fmt.Errorf("fail to get ed25519 private key: %w", err)
	}
	privKey := ed25519.PrivateKey(eddsaPrivKey.Bytes())
	if len(privKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("unexpected ed25519 private key length %d", len(privKey))
	}
	pub, ok := privKey.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("failed to convert ed25519 public key")
	}
	pubKey, err := common.NewPubKeyFromCrypto(tmcrypto.PubKey(pub))
	if err != nil {
		return nil, fmt.Errorf("fail to create pubkey from ed25519: %w", err)
	}
	return &Client{
		chain:   chain,
		host:    host,
		http:    &http.Client{Timeout: rpcTimeout},
		privKey: privKey,
		pubKey:  pubKey,
		address: common.Address(base58.Encode(pub)),
	}, nil
}

// Address returns the client's SOL address.
func (c *Client) Address() common.Address { return c.address }

////////////////////////////////////////////////////////////////////////////////////////
// LiteChainClient Implementation
////////////////////////////////////////////////////////////////////////////////////////

func (c *Client) GetAccount(pk *common.PubKey) (*common.Account, error) {
	addr := c.address
	if pk != nil && !pk.IsEmpty() {
		var err error
		addr, err = pk.GetAddress(c.chain)
		if err != nil {
			return nil, fmt.Errorf("fail to get address from pubkey: %w", err)
		}
	}
	var res struct {
		Value uint64 `json:"value"`
	}
	if err := c.call("getBalance", []any{addr.String(), map[string]string{"commitment": finalizedCmt}}, &res); err != nil {
		return nil, fmt.Errorf("fail to get balance: %w", err)
	}
	return &common.Account{
		Coins: common.NewCoins(common.NewCoin(common.SOLAsset, cosmos.NewUint(res.Value/lamportsPerUnit))),
	}, nil
}

func (c *Client) SignTx(tx SimTx) ([]byte, error) {
	if !tx.Coin.Asset.Equals(common.SOLAsset) {
		return nil, fmt.Errorf("only SOL.SOL is supported, got %s", tx.Coin.Asset)
	}
	var bh struct {
		Value struct {
			Blockhash string `json:"blockhash"`
		} `json:"value"`
	}
	if err := c.call("getLatestBlockhash", []any{map[string]string{"commitment": finalizedCmt}}, &bh); err != nil {
		return nil, fmt.Errorf("fail to get latest blockhash: %w", err)
	}
	lamports := tx.Coin.Amount.Uint64() * lamportsPerUnit
	msg, err := BuildTransferMessage(c.address.String(), tx.ToAddress.String(), lamports, tx.Memo, bh.Value.Blockhash)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(c.privKey, msg)
	signed := append(append([]byte{1}, sig...), msg...)
	log.Debug().Str("to", tx.ToAddress.String()).Uint64("lamports", lamports).Str("memo", tx.Memo).Msg("SOL tx signed")
	return signed, nil
}

func (c *Client) BroadcastTx(payload []byte) (string, error) {
	var sig string
	params := []any{base64.StdEncoding.EncodeToString(payload), map[string]any{
		"encoding":            "base64",
		"preflightCommitment": "confirmed",
	}}
	if err := c.call("sendTransaction", params, &sig); err != nil {
		return "", fmt.Errorf("fail to send transaction: %w", err)
	}
	// wait for the transaction to finalize, which is what bifrost observes
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		var st struct {
			Value []*struct {
				ConfirmationStatus string `json:"confirmationStatus"`
				Err                any    `json:"err"`
			} `json:"value"`
		}
		err := c.call("getSignatureStatuses", []any{[]string{sig}, map[string]bool{"searchTransactionHistory": true}}, &st)
		if err == nil && len(st.Value) == 1 && st.Value[0] != nil {
			if st.Value[0].Err != nil {
				return sig, fmt.Errorf("transaction %s failed: %v", sig, st.Value[0].Err)
			}
			if st.Value[0].ConfirmationStatus == finalizedCmt {
				return sig, nil
			}
		}
		time.Sleep(time.Second)
	}
	return sig, fmt.Errorf("transaction %s not finalized in time", sig)
}

func (c *Client) GetHeight() (int64, error) {
	var slot uint64
	if err := c.call("getSlot", []any{map[string]string{"commitment": finalizedCmt}}, &slot); err != nil {
		return 0, err
	}
	return int64(slot), nil
}

////////////////////////////////////////////////////////////////////////////////////////
// Transaction encoding (legacy message)
////////////////////////////////////////////////////////////////////////////////////////

// BuildTransferMessage serializes a legacy message with one System transfer
// from -> to of lamports and, if memo is not empty, one Memo v2 instruction.
func BuildTransferMessage(from, to string, lamports uint64, memo, blockhash string) ([]byte, error) {
	keys := make([][]byte, 0, 4)
	for _, k := range []string{from, to, systemProgramID, memoProgramID} {
		b, err := base58.Decode(k)
		if err != nil || len(b) != 32 {
			return nil, fmt.Errorf("invalid account %q", k)
		}
		keys = append(keys, b)
	}
	hash, err := base58.Decode(blockhash)
	if err != nil || len(hash) != 32 {
		return nil, fmt.Errorf("invalid blockhash %q", blockhash)
	}
	if from == to {
		return nil, errors.New("self transfer not supported")
	}
	numKeys := 3
	if memo != "" {
		numKeys = 4
	}

	var buf bytes.Buffer
	// header: 1 signer (writable), 0 read-only signed, read-only unsigned programs
	buf.Write([]byte{1, 0, byte(numKeys - 2)})
	writeShortVec(&buf, numKeys)
	for _, k := range keys[:numKeys] {
		buf.Write(k)
	}
	buf.Write(hash)

	numIx := 1
	if memo != "" {
		numIx = 2
	}
	writeShortVec(&buf, numIx)
	// System transfer: discriminator u32 LE 2, lamports u64 LE
	data := make([]byte, 12)
	binary.LittleEndian.PutUint32(data[0:4], 2)
	binary.LittleEndian.PutUint64(data[4:12], lamports)
	buf.WriteByte(2) // program id index (system)
	writeShortVec(&buf, 2)
	buf.Write([]byte{0, 1})
	writeShortVec(&buf, len(data))
	buf.Write(data)
	if memo != "" {
		buf.WriteByte(3) // program id index (memo)
		writeShortVec(&buf, 0)
		writeShortVec(&buf, len(memo))
		buf.WriteString(memo)
	}
	return buf.Bytes(), nil
}

func writeShortVec(buf *bytes.Buffer, n int) {
	for {
		b := byte(n & 0x7f)
		n >>= 7
		if n == 0 {
			buf.WriteByte(b)
			return
		}
		buf.WriteByte(b | 0x80)
	}
}

////////////////////////////////////////////////////////////////////////////////////////
// JSON-RPC
////////////////////////////////////////////////////////////////////////////////////////

func (c *Client) call(method string, params []any, result any) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return err
	}
	resp, err := c.http.Post(c.host, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRPCBody))
	if err != nil {
		return err
	}
	var out struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return fmt.Errorf("fail to decode %s response: %w", method, err)
	}
	if out.Error != nil {
		return fmt.Errorf("%s: rpc error %d: %s", method, out.Error.Code, out.Error.Message)
	}
	if len(out.Result) == 0 || string(out.Result) == "null" {
		return fmt.Errorf("%s: empty result", method)
	}
	return json.Unmarshal(out.Result, result)
}
