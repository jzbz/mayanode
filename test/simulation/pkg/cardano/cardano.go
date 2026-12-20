package cardano

import (
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/alexdcox/cbor/v2"
	"github.com/rs/zerolog/log"
	tmcrypto "github.com/tendermint/tendermint/crypto/ed25519"
	"gitlab.com/mayachain/cardano-go"
	cardanorpc "gitlab.com/mayachain/cardano-go/rpcclient"
	"gitlab.com/mayachain/mayanode/common"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	"golang.org/x/crypto/blake2b"
)

////////////////////////////////////////////////////////////////////////////////////////
// Constants
////////////////////////////////////////////////////////////////////////////////////////

const (
	MinTransactionFee   = uint64(170_000)
	MinTransactionValue = uint64(1_000_000)
	MaxUTXOsToSpend     = 15
)

////////////////////////////////////////////////////////////////////////////////////////
// Client
////////////////////////////////////////////////////////////////////////////////////////

type Client struct {
	chain      common.Chain
	rpc        cardanorpc.RpcClient
	network    cardano.Network
	keys       *ExKeys
	privKey    ed25519.PrivateKey
	pubKey     common.PubKey
	address    common.Address
	adaAddress cardano.Address
	addrBech32 string
	fees       *cardanorpc.ProtocolOut
}

var _ LiteChainClient = &Client{}

func NewConstructor(host string) LiteChainClientConstructor {
	return func(chain common.Chain, keys *ExKeys) (LiteChainClient, error) {
		return NewClient(chain, host, keys)
	}
}

func NewClient(chain common.Chain, host string, keys *ExKeys) (LiteChainClient, error) {
	// Determine network
	var network cardano.Network
	switch common.CurrentChainNetwork {
	case common.MockNet:
		network = cardano.NetworkPrivateNet
	case common.TestNet:
		network = cardano.NetworkPreProd
	case common.MainNet, common.StageNet:
		network = cardano.NetworkMainNet
	}

	// Create RPC client
	rpc, err := cardanorpc.NewHttpRpcClient(host, network)
	if err != nil {
		return nil, fmt.Errorf("fail to create cardano rpc client: %w", err)
	}

	// Fetch protocol fees
	status, err := rpc.GetStatus()
	if err != nil {
		return nil, fmt.Errorf("fail to get cardano status: %w", err)
	}

	// Get the ed25519 private key for Cardano signing (from proper HD derivation)
	eddsaPrivKey, err := keys.GetPrivateKeyEDDSA()
	if err != nil {
		return nil, fmt.Errorf("fail to get ed25519 private key: %w", err)
	}

	// Convert from cosmos ed25519 key to standard library ed25519 key
	ed25519PrivKey := ed25519.PrivateKey(eddsaPrivKey.Bytes())
	ed25519PubKey, ok := ed25519PrivKey.Public().(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("failed to convert ed25519 public key")
	}

	// Derive Cardano address from Ed25519 public key
	adaAddress, err := cardano.EncodeAddress(ed25519PubKey, network, cardano.AddressTypePayment)
	if err != nil {
		return nil, fmt.Errorf("fail to derive cardano address: %w", err)
	}

	// Create common.PubKey from ed25519 public key for MayaChain identification
	// Use the tendermint PubKey type (which is a byte slice alias)
	ed25519TmPubKey := tmcrypto.PubKey(ed25519PubKey)
	pubKey, err := common.NewPubKeyFromCrypto(ed25519TmPubKey)
	if err != nil {
		return nil, fmt.Errorf("fail to create pubkey from ed25519: %w", err)
	}

	// Use the Cardano address bech32 string as common.Address
	adaAddressStr, err := adaAddress.Bech32String(network)
	if err != nil {
		return nil, fmt.Errorf("fail to encode cardano address to bech32: %w", err)
	}
	address := common.Address(adaAddressStr)

	client := &Client{
		chain:      chain,
		rpc:        rpc,
		network:    network,
		keys:       keys,
		privKey:    ed25519PrivKey,
		pubKey:     pubKey,
		address:    address,
		adaAddress: adaAddress,
		addrBech32: adaAddressStr,
		fees:       status.Protocol,
	}

	return client, nil
}

////////////////////////////////////////////////////////////////////////////////////////
// LiteChainClient Implementation
////////////////////////////////////////////////////////////////////////////////////////

func (c *Client) GetAccount(pk *common.PubKey) (*common.Account, error) {
	// Determine which address to query
	var queryAddress cardano.Address
	if pk == nil || pk.IsEmpty() {
		// Query client's own address
		queryAddress = c.adaAddress
	} else {
		// Derive address from provided pubkey
		addr, err := pk.GetAddress(c.chain)
		if err != nil {
			return nil, fmt.Errorf("fail to get address from pubkey: %w", err)
		}
		decodedAddr, err := cardano.DecodeAddress(addr.String(), c.network)
		if err != nil {
			return nil, fmt.Errorf("fail to decode cardano address: %w", err)
		}
		queryAddress = decodedAddr
	}

	// Query UTXOs for the determined address
	utxos, err := c.rpc.GetUtxosForAddress(&cardanorpc.GetUtxosForAddressIn{
		Address: queryAddress,
	})
	if err != nil {
		// Return zero balance if address not found (new account)
		return &common.Account{
			Sequence:      0,
			AccountNumber: 0,
			Coins:         common.NewCoins(),
			HasMemoFlag:   false,
		}, nil
	}

	// Calculate total ADA balance
	totalLovelace := uint64(0)
	for _, utxo := range utxos {
		totalLovelace += utxo.Amount
	}

	return &common.Account{
		Sequence:      0,
		AccountNumber: 0,
		Coins:         common.NewCoins(fromADAToMayachain(totalLovelace)),
		HasMemoFlag:   false,
	}, nil
}

func (c *Client) SignTx(tx SimTx) ([]byte, error) {
	log.Info().
		Str("from", c.addrBech32).
		Str("to", tx.ToAddress.String()).
		Uint64("amount", tx.Coin.Amount.Uint64()).
		Str("memo", tx.Memo).
		Msg("ADA SignTx called")

	// Query UTXOs to spend
	utxos, err := c.rpc.GetUtxosForAddress(&cardanorpc.GetUtxosForAddressIn{
		Address: c.adaAddress,
	})
	if err != nil {
		log.Error().Err(err).Str("address", c.addrBech32).Msg("ADA GetUtxosForAddress failed")
		return nil, fmt.Errorf("fail to get UTXOs: %w", err)
	}

	// Log UTXO details for debugging
	totalAvailable := uint64(0)
	for i, utxo := range utxos {
		totalAvailable += utxo.Amount
		log.Info().
			Int("index", i).
			Str("txHash", utxo.TxHash).
			Uint64("utxoIndex", utxo.Index).
			Uint64("amount", utxo.Amount).
			Msg("ADA UTXO found")
	}
	log.Info().
		Int("utxo_count", len(utxos)).
		Uint64("total_available", totalAvailable).
		Msg("ADA UTXOs retrieved")

	sendAmount := fromMayachainToADA(tx.Coin)

	// Select UTXOs and build inputs, accounting for fee which grows with each input
	var currentAmount uint64
	var inputs []cardano.TransactionInput
	var fee uint64

	for _, utxo := range utxos {
		if len(inputs) >= MaxUTXOsToSpend {
			break
		}

		currentAmount += utxo.Amount
		inputs = append(inputs, cardano.TransactionInput{
			Txid:  cardano.HexString(utxo.TxHash).Bytes(),
			Index: int64(utxo.Index),
		})

		// Recalculate fee after each input since fee depends on tx size
		fee = c.calculateTxFeeFromSize(tx, len(inputs))
		if currentAmount >= sendAmount+fee {
			break
		}
	}

	if currentAmount < sendAmount+fee {
		log.Error().
			Uint64("have", currentAmount).
			Uint64("need_amount", sendAmount).
			Uint64("need_fee", fee).
			Int("inputs_selected", len(inputs)).
			Msg("ADA insufficient balance")
		return nil, fmt.Errorf("insufficient balance: have %d, need %d (amount) + %d (fee)", currentAmount, sendAmount, fee)
	}

	// Safe to compute now that we've verified currentAmount >= sendAmount + fee
	changeAmount := currentAmount - sendAmount - fee

	// Handle dust change: if change is below minimum UTXO requirement, add it to fee
	// Cardano requires minimum ~1 ADA per UTXO output
	if changeAmount > 0 && changeAmount < MinTransactionValue {
		log.Info().Uint64("change", changeAmount).Uint64("min_utxo", MinTransactionValue).Msg("change below minimum UTXO, adding to fee")
		fee += changeAmount
		changeAmount = 0
	}

	log.Info().
		Uint64("current_amount", currentAmount).
		Uint64("send_amount", sendAmount).
		Uint64("fee", fee).
		Uint64("change_amount", changeAmount).
		Int("num_inputs", len(inputs)).
		Msg("ADA transaction amounts calculated")

	// Decode destination address to raw bytes
	toAddr, err := cardano.DecodeAddress(tx.ToAddress.String(), c.network)
	if err != nil {
		return nil, fmt.Errorf("fail to decode destination address: %w", err)
	}

	// Build tagged inputs (CBOR tag 258 for sets - standard Cardano encoding)
	taggedInputs := cardano.WithCborTag[[]cardano.TransactionInput]{
		Tag:   int64(258),
		Value: inputs,
	}

	// Build outputs: always include destination, only include change if non-zero
	outputs := []cardano.SubtypeOf[cardano.TransactionOutput]{
		{
			Subtype: &cardano.TransactionOutputG{
				Address: toAddr,
				Amount:  sendAmount,
			},
		},
	}
	if changeAmount > 0 {
		outputs = append(outputs, cardano.SubtypeOf[cardano.TransactionOutput]{
			Subtype: &cardano.TransactionOutputG{
				Address: c.adaAddress,
				Amount:  changeAmount,
			},
		})
	}

	// Build transaction submission structure (same pattern as bifrost)
	txSubmission := &cardano.TxSubmission{
		Body: cardano.TxSubmissionBody{
			Inputs:  taggedInputs,
			Outputs: outputs,
			Fee:     fee,
		},
		AlonzoEval: true,
	}

	// Add memo as auxiliary data if present.
	// Uses MAYAChain custom format (key 6676), which is the only format the
	// cardano-go RPC server parses when returning TxResponse.Memo to bifrost.
	if len(tx.Memo) != 0 {
		// MAYAChain custom format: tag-259 { 0: { 0: { 6676: { memo: [...] } } } }
		txSubmission.AuxiliaryData = &cardano.AuxData{
			Value: cardano.KVSlice{
				{K: "Tag", V: uint64(259)},
				{K: "Content", V: cardano.KVSlice{
					{K: 0, V: cardano.KVSlice{
						{K: 0, V: cardano.KVSlice{
							{K: cardano.MayaProtocolAuxKey, V: cardano.KVSlice{
								{K: "memo", V: splitMemo(tx.Memo)},
							}},
						}},
					}},
				}},
			},
		}
		log.Info().Str("memo", tx.Memo).Msg("ADA using MAYAChain custom memo format")

		txSubmission.Body.AuxiliaryDataHash, err = cardano.BlakeHash(txSubmission.AuxiliaryData)
		if err != nil {
			return nil, fmt.Errorf("fail to hash auxiliary data: %w", err)
		}
	}

	// Get transaction hash for signing
	txHash, err := txSubmission.Hash()
	if err != nil {
		return nil, fmt.Errorf("fail to hash transaction: %w", err)
	}

	// Sign with local ed25519 key
	signature := ed25519.Sign(c.privKey, txHash)

	// Verify signature
	pubKey, ok := c.privKey.Public().(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("failed to convert ed25519 public key")
	}
	if !ed25519.Verify(pubKey, txHash, signature) {
		return nil, fmt.Errorf("failed to verify signature")
	}

	// Add witness - vkey witnesses use tag 258 for set encoding (same as inputs)
	txSubmission.Witness = cardano.TxSubmissionWitness{
		Signers: cardano.WithCborTag[[]cardano.TxSigner]{
			Tag: 258, // CBOR tag 258 for set encoding (matching cardano-cli output)
			Value: []cardano.TxSigner{
				{
					Key:       cardano.HexBytes(pubKey),
					Signature: signature,
				},
			},
		},
	}

	// Serialize transaction
	signedTx, err := cbor.Marshal(txSubmission)
	if err != nil {
		return nil, fmt.Errorf("fail to marshal transaction: %w", err)
	}

	log.Info().
		Str("tx_hash", txHash.String()).
		Uint64("fee", fee).
		Int("payload_size", len(signedTx)).
		Msg("ADA transaction signed locally")

	return signedTx, nil
}

func (c *Client) BroadcastTx(payload []byte) (string, error) {
	log.Info().
		Int("payload_size", len(payload)).
		Msg("ADA BroadcastTx called")

	// Extract tx body from CBOR array [Body, Witness, Bool, AuxData] and compute hash
	// We use RawMessage to avoid issues with CBOR tag deserialization
	var txArray []cbor.RawMessage
	if err := cbor.Unmarshal(payload, &txArray); err != nil {
		log.Error().Err(err).Msg("ADA fail to unmarshal transaction array")
		return "", fmt.Errorf("fail to unmarshal transaction array: %w", err)
	}
	if len(txArray) < 1 {
		log.Error().Msg("ADA invalid transaction: empty array")
		return "", fmt.Errorf("invalid transaction: empty array")
	}

	log.Info().Int("array_elements", len(txArray)).Msg("ADA transaction array parsed")

	// Hash the body (first element) to get the transaction hash
	// Use blake2b-256 directly on the CBOR-encoded body bytes
	bodyHash := blake2b.Sum256(txArray[0])
	txHash := hex.EncodeToString(bodyHash[:])

	log.Info().
		Str("tx_hash", txHash).
		Str("tx_hex_prefix", hex.EncodeToString(payload[:min(100, len(payload))])).
		Msg("ADA submitting transaction to node")

	// Submit transaction to Cardano node
	_, err := c.rpc.BroadcastTx(&cardanorpc.BroadcastTxIn{
		TxHex: hex.EncodeToString(payload),
	})
	if err != nil {
		log.Error().Err(err).Str("tx_hash", txHash).Msg("ADA fail to broadcast transaction")
		return "", fmt.Errorf("fail to broadcast transaction: %w", err)
	}

	log.Info().Str("tx_hash", txHash).Msg("ADA transaction broadcast successful")

	// Poll for transaction confirmation (optional, for simulation tests)
	maxWait := time.Now().Add(30 * time.Second)
	for time.Now().Before(maxWait) {
		// Check if transaction appears in mempool or is confirmed
		// For simulation, we can return immediately since the test framework
		// will wait for confirmation separately
		time.Sleep(1 * time.Second)
		break
	}

	return txHash, nil
}

func (c *Client) GetHeight() (int64, error) {
	status, err := c.rpc.GetStatus()
	if err != nil {
		return 0, fmt.Errorf("fail to get status: %w", err)
	}
	return int64(status.Tip.Height), nil
}

////////////////////////////////////////////////////////////////////////////////////////
// Helpers
////////////////////////////////////////////////////////////////////////////////////////

// calculateTxFeeFromSize calculates the transaction fee based on serialized size
// Uses the same formula as bifrost: fee = MinFeeConstant + MinFeeCoefficient * txSize
func (c *Client) calculateTxFeeFromSize(tx SimTx, numInputs int) uint64 {
	// Build a fake transaction to estimate size (same pattern as bifrost)
	var fakeInputs []cardano.TransactionInput
	for i := 0; i < numInputs; i++ {
		fakeInputs = append(fakeInputs, cardano.TransactionInput{
			Txid:  make([]byte, 32),
			Index: 1,
		})
	}

	txSubmission := &cardano.TxSubmission{
		Body: cardano.TxSubmissionBody{
			Inputs: cardano.WithCborTag[[]cardano.TransactionInput]{
				Tag:   int64(258),
				Value: fakeInputs,
			},
			Outputs: []cardano.SubtypeOf[cardano.TransactionOutput]{
				{
					Subtype: &cardano.TransactionOutputG{
						Address: cardano.Address(make([]byte, 57)),
						Amount:  1,
					},
				},
				{
					Subtype: &cardano.TransactionOutputG{
						Address: cardano.Address(make([]byte, 57)),
						Amount:  1,
					},
				},
			},
			Fee: 1,
		},
		AlonzoEval: true,
	}

	if len(tx.Memo) != 0 {
		// Use MAYAChain custom format to match actual tx structure for accurate fee estimation.
		txSubmission.AuxiliaryData = &cardano.AuxData{
			Value: cardano.KVSlice{
				{K: "Tag", V: uint64(259)},
				{K: "Content", V: cardano.KVSlice{
					{K: 0, V: cardano.KVSlice{
						{K: 0, V: cardano.KVSlice{
							{K: cardano.MayaProtocolAuxKey, V: cardano.KVSlice{
								{K: "memo", V: splitMemo(tx.Memo)},
							}},
						}},
					}},
				}},
			},
		}
		txSubmission.Body.AuxiliaryDataHash = make([]byte, 32)
	}

	txSubmission.Witness = cardano.TxSubmissionWitness{
		Signers: cardano.WithCborTag[[]cardano.TxSigner]{
			Tag: 258, // CBOR tag 258 for set encoding
			Value: []cardano.TxSigner{
				{
					Key:       make([]byte, 32),
					Signature: make([]byte, 64),
				},
			},
		},
	}

	signedTx, err := cbor.Marshal(txSubmission)
	if err != nil {
		return MinTransactionFee
	}

	// fee = A + B * size(tx) (Cardano fee formula)
	return c.fees.MinFeeConstant + c.fees.MinFeeCoefficient*uint64(len(signedTx))
}

// splitMemo splits a memo string into 64-byte segments as required by Cardano metadata spec
func splitMemo(memo string) []string {
	const maxSegmentSize = 64
	var segments []string

	for i := 0; i < len(memo); i += maxSegmentSize {
		end := i + maxSegmentSize
		if end > len(memo) {
			end = len(memo)
		}
		segments = append(segments, memo[i:end])
	}

	return segments
}
