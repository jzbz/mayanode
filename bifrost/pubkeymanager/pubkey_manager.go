package pubkeymanager

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/constants"
)

// OnNewPubKey is a function that used as a callback , if somehow we need to do additional process when a new pubkey get added
type OnNewPubKey func(pk common.PubKey) error

// PubKeyValidator define the method that can be used to interact with public keys
type PubKeyValidator interface {
	IsValidPoolAddress(addr string, chain common.Chain) (bool, common.ChainPoolInfo)
	HasPubKey(pk common.PubKey) bool
	AddPubKey(pk, eddsaPk common.PubKey, signer bool)
	AddNodePubKey(pk common.PubKey, algo common.SigningAlgo)
	RemovePubKey(pk common.PubKey)
	GetSignPubKeys() common.PubKeys
	GetNodePubKey(algo common.SigningAlgo) common.PubKey
	GetPubKeys() common.PubKeys
	GetAlgoPubKeys(algo common.SigningAlgo) common.PubKeys
	RegisterCallback(callback OnNewPubKey)
	GetContracts(chain common.Chain) []common.Address
	GetContract(chain common.Chain, pk common.PubKey) common.Address
}

// pubKeyInfo is a struct to store pubkey information in memory
// Each entry represents one vault with both its secp256k1 and ed25519 pubkeys grouped together
type pubKeyInfo struct {
	PubKey      common.PubKey                   // Always secp256k1 (vault identifier)
	EddsaPubKey common.PubKey                   // Vault's ed25519 for address derivation (e.g., ADA)
	Contracts   map[common.Chain]common.Address // Smart contract addresses per chain
	Signer      bool                            // Whether local node is a signer
	NodeAccount bool                            // Whether this is the node's pubkey
}

// PubKeyManager manager an always up to date pubkeys , which implement PubKeyValidator interface
type PubKeyManager struct {
	cdc             *codec.LegacyAmino
	bridge          mayaclient.MayachainBridge
	pubkeys         []pubKeyInfo
	nodeEddsaPubKey common.PubKey // Node's ed25519 pubkey (independent of vault's ed25519)
	rwMutex         *sync.RWMutex
	logger          zerolog.Logger
	errCounter      *prometheus.CounterVec
	m               *metrics.Metrics
	stopChan        chan struct{}
	callback        []OnNewPubKey
}

// NewPubKeyManager create a new instance of PubKeyManager
func NewPubKeyManager(bridge mayaclient.MayachainBridge, m *metrics.Metrics) (*PubKeyManager, error) {
	return &PubKeyManager{
		cdc:        mayaclient.MakeLegacyCodec(),
		logger:     log.With().Str("module", "public_key_mgr").Logger(),
		bridge:     bridge,
		errCounter: m.GetCounterVec(metrics.PubKeyManagerError),
		m:          m,
		stopChan:   make(chan struct{}),
		rwMutex:    &sync.RWMutex{},
		callback:   []OnNewPubKey{},
	}, nil
}

// Start to poll pubkeys from thorchain
func (pkm *PubKeyManager) Start() error {
	pubkeys, err := pkm.getPubkeys()
	if err != nil {
		return fmt.Errorf("fail to get pubkeys from thorchain: %w", err)
	}
	for _, pk := range pubkeys {
		pkm.AddPubKey(pk.PubKey, pk.EddsaPubKey, false)
	}

	// get smart contract address from THORNode , and update it's internal
	pkm.updateContractAddresses(pubkeys)
	go pkm.updatePubKeys()
	return nil
}

// Stop pubkey manager
func (pkm *PubKeyManager) Stop() error {
	defer pkm.logger.Info().Msg("pubkey manager stopped")
	close(pkm.stopChan)
	return nil
}

func (pkm *PubKeyManager) updateContractAddresses(pairs []mayaclient.PubKeyContractAddressPair) {
	pkm.rwMutex.Lock()
	defer pkm.rwMutex.Unlock()
	for _, pair := range pairs {
		for idx, item := range pkm.pubkeys {
			if item.PubKey == pair.PubKey {
				pkm.pubkeys[idx].Contracts = pair.Contracts
			}
		}
	}
}

// GetPubKeys return all the public keys managed by this PubKeyManager
func (pkm *PubKeyManager) GetPubKeys() common.PubKeys {
	pkm.rwMutex.RLock()
	defer pkm.rwMutex.RUnlock()
	pubkeys := make(common.PubKeys, len(pkm.pubkeys))
	for i, pk := range pkm.pubkeys {
		pubkeys[i] = pk.PubKey
	}
	return pubkeys
}

// GetAlgoPubKeys returns all pubkeys for the given signing algorithm.
// For secp256k1: returns all PubKey fields (main vault identifiers)
// For ed25519: returns all EddsaPubKey fields that are non-empty
func (pkm *PubKeyManager) GetAlgoPubKeys(algo common.SigningAlgo) common.PubKeys {
	pkm.rwMutex.RLock()
	defer pkm.rwMutex.RUnlock()
	var pubkeys common.PubKeys
	for _, pk := range pkm.pubkeys {
		if algo == common.SigningAlgoSecp256k1 {
			pubkeys = append(pubkeys, pk.PubKey)
		} else if algo == common.SigningAlgoEd25519 && !pk.EddsaPubKey.IsEmpty() {
			pubkeys = append(pubkeys, pk.EddsaPubKey)
		}
	}
	return pubkeys
}

// GetSignPubKeys get all the public keys that local node is a signer
func (pkm *PubKeyManager) GetSignPubKeys() common.PubKeys {
	pkm.rwMutex.RLock()
	defer pkm.rwMutex.RUnlock()
	pubkeys := make(common.PubKeys, 0)
	for _, pk := range pkm.pubkeys {
		if pk.Signer {
			pubkeys = append(pubkeys, pk.PubKey)
		}
	}
	return pubkeys
}

// GetNodePubKey returns the node account pubkey for the given signing algorithm.
// For ed25519: returns the separately stored nodeEddsaPubKey
// For secp256k1: returns the PubKey from the entry marked as NodeAccount
func (pkm *PubKeyManager) GetNodePubKey(algo common.SigningAlgo) common.PubKey {
	pkm.rwMutex.RLock()
	defer pkm.rwMutex.RUnlock()

	if algo == common.SigningAlgoEd25519 {
		return pkm.nodeEddsaPubKey
	}

	// For secp256k1, find the node account entry
	for _, pk := range pkm.pubkeys {
		if pk.NodeAccount {
			return pk.PubKey
		}
	}
	return common.EmptyPubKey
}

// HasPubKey return true if the given public key exist
func (pkm *PubKeyManager) HasPubKey(pk common.PubKey) bool {
	pkm.rwMutex.RLock()
	defer pkm.rwMutex.RUnlock()
	return pkm.hasPubKeyNoLock(pk)
}

// hasPubKeyNoLock internal used only
func (pkm *PubKeyManager) hasPubKeyNoLock(pk common.PubKey) bool {
	for _, pubkey := range pkm.pubkeys {
		if pk.Equals(pubkey.PubKey) {
			return true
		}
	}
	return false
}

// AddPubKey adds a vault's pubkeys to internal storage.
// pk is the main secp256k1 pubkey (vault identifier).
// eddsaPk is the vault's ed25519 pubkey (for ADA address derivation), can be empty.
// signer indicates if local node is a signer for this vault.
func (pkm *PubKeyManager) AddPubKey(pk, eddsaPk common.PubKey, signer bool) {
	pkm.rwMutex.Lock()
	defer pkm.rwMutex.Unlock()

	pkm.logger.Debug().
		Str("pk", pk.String()).
		Str("eddsaPk", eddsaPk.String()).
		Bool("signer", signer).
		Bool("eddsaPk_empty", eddsaPk.IsEmpty()).
		Msg("AddPubKey called")

	// Check if entry already exists (by main pubkey)
	for i, pubkey := range pkm.pubkeys {
		if pk.Equals(pubkey.PubKey) {
			pkm.logger.Debug().
				Str("pk", pk.String()).
				Str("existing_eddsa", pubkey.EddsaPubKey.String()).
				Str("new_eddsa", eddsaPk.String()).
				Bool("new_eddsa_empty", eddsaPk.IsEmpty()).
				Bool("equals_existing", eddsaPk.Equals(pkm.pubkeys[i].EddsaPubKey)).
				Msg("AddPubKey: found existing entry")
			// Update signer flag if true
			if signer {
				pkm.pubkeys[i].Signer = true
			}
			// Update ed25519 pubkey if provided and different
			if !eddsaPk.IsEmpty() && !eddsaPk.Equals(pkm.pubkeys[i].EddsaPubKey) {
				pkm.logger.Info().
					Str("pk", pk.String()).
					Str("new_eddsa", eddsaPk.String()).
					Msg("AddPubKey: updating EddsaPubKey")
				pkm.pubkeys[i].EddsaPubKey = eddsaPk
			}
			return
		}
	}

	// New entry
	pkm.logger.Info().
		Str("pk", pk.String()).
		Str("eddsaPk", eddsaPk.String()).
		Msg("AddPubKey: creating new entry")
	pkm.pubkeys = append(pkm.pubkeys, pubKeyInfo{
		PubKey:      pk,
		EddsaPubKey: eddsaPk,
		Signer:      signer,
		NodeAccount: false,
		Contracts:   map[common.Chain]common.Address{},
	})
	pkm.fireCallback(pk)
}

// AddNodePubKey adds the node's pubkey.
// For ed25519: stores separately in nodeEddsaPubKey (node's ed25519 ≠ vault's ed25519)
// For secp256k1: finds/creates entry and marks as NodeAccount
func (pkm *PubKeyManager) AddNodePubKey(pk common.PubKey, algo common.SigningAlgo) {
	pkm.rwMutex.Lock()
	defer pkm.rwMutex.Unlock()

	// Node's ed25519 is stored separately (not in vault entries)
	if algo == common.SigningAlgoEd25519 {
		pkm.nodeEddsaPubKey = pk
		return
	}

	// For secp256k1, find existing entry and mark as NodeAccount
	for i, pubkey := range pkm.pubkeys {
		if pubkey.PubKey.Equals(pk) {
			pkm.pubkeys[i].Signer = true
			pkm.pubkeys[i].NodeAccount = true
			return
		}
	}

	// Create new entry if not found
	pkm.pubkeys = append(pkm.pubkeys, pubKeyInfo{
		PubKey:      pk,
		Signer:      true,
		NodeAccount: true,
		Contracts:   map[common.Chain]common.Address{},
	})
	pkm.fireCallback(pk)
}

// RemovePubKey remove the given public key from internal storage
func (pkm *PubKeyManager) RemovePubKey(pk common.PubKey) {
	pkm.rwMutex.Lock()
	defer pkm.rwMutex.Unlock()
	pkm.removePubKeyInternal(pk)
}

// removePubKeyInternal is a func to be used internally , and it doesn't lock the access to pkm.pubkeys
// caller need to lock pkm.pubkeys
func (pkm *PubKeyManager) removePubKeyInternal(pk common.PubKey) {
	for i, pubkey := range pkm.pubkeys {
		if pk.Equals(pubkey.PubKey) {
			pkm.pubkeys[i] = pkm.pubkeys[len(pkm.pubkeys)-1] // Copy last element to index i.
			pkm.pubkeys[len(pkm.pubkeys)-1] = pubKeyInfo{}   // Erase last element (write zero value).
			pkm.pubkeys = pkm.pubkeys[:len(pkm.pubkeys)-1]   // Truncate slice.
			break
		}
	}
}

func (pkm *PubKeyManager) fetchPubKeys(prune bool) {
	addressPairs, err := pkm.getPubkeys()
	if err != nil {
		pkm.logger.Error().Err(err).Msg("fail to get pubkeys from BASEChain")
		return
	}
	var pubkeys common.PubKeys
	for _, pk := range addressPairs {
		pkm.AddPubKey(pk.PubKey, pk.EddsaPubKey, false)
		pubkeys = append(pubkeys, pk.PubKey)
	}
	pkm.updateContractAddresses(addressPairs)
	vaults, err := pkm.bridge.GetAsgards()
	if err != nil {
		return
	}

	for _, vault := range vaults {
		if vault.GetMembership().Contains(pkm.GetNodePubKey(common.SigningAlgoSecp256k1)) {
			// Get the vault's ed25519 pubkey from the address pairs if available
			var vaultEddsaPk common.PubKey
			for _, pair := range addressPairs {
				if pair.PubKey.Equals(vault.PubKey) {
					vaultEddsaPk = pair.EddsaPubKey
					break
				}
			}
			pkm.AddPubKey(vault.PubKey, vaultEddsaPk, true)
			pubkeys = append(pubkeys, vault.PubKey)
		}
	}

	if prune {
		pkm.rwMutex.Lock()
		defer pkm.rwMutex.Unlock()
		// prune retired addresses
		for i, pk := range pkm.pubkeys {
			if pk.NodeAccount {
				// never remove our own pubkey
				continue
			}
			if i < (len(pkm.pubkeys) - 2) { // don't delete the more recent (last) pubkeys
				if !pubkeys.Contains(pk.PubKey) {
					pkm.removePubKeyInternal(pk.PubKey)
				}
			}
		}
	}
}

func (pkm *PubKeyManager) updatePubKeys() {
	pkm.logger.Info().Msg("start to update pub keys")
	defer pkm.logger.Info().Msg("stop to update pub keys")
	for i := 1; ; i++ {
		select {
		case <-pkm.stopChan:
			return
		case <-time.After(constants.MayachainBlockTime):
			pkm.fetchPubKeys(i%100 == 0) // only prune every 100 blocks
		}
	}
}

// addressMatches compares a derived pool address with an observed address.
// Solana addresses are base58, which is case sensitive and has no checksum: a
// case variant of a vault address is a different, valid account that the vault
// does not own, so SOL needs an exact match. Other chains keep the historical
// case-insensitive comparison.
func addressMatches(chain common.Chain, poolAddr, addr string) bool {
	if chain.Equals(common.SOLChain) {
		return poolAddr == addr
	}
	return strings.EqualFold(poolAddr, addr)
}

func matchAddress(addr string, chain common.Chain, key common.PubKey, logger zerolog.Logger) (bool, common.ChainPoolInfo) {
	cpi, err := common.NewChainPoolInfo(chain, key)
	if err != nil {
		logger.Debug().Err(err).Str("chain", chain.String()).Str("pubkey", key.String()).Msg("matchAddress: failed to create ChainPoolInfo")
		return false, common.EmptyChainPoolInfo
	}
	if addressMatches(chain, cpi.PoolAddress.String(), addr) {
		return true, cpi
	}
	// Log when address doesn't match to help debug address derivation issues
	logger.Debug().Str("expected", addr).Str("derived", cpi.PoolAddress.String()).Str("chain", chain.String()).Str("pubkey", key.String()).Msg("matchAddress: address mismatch")
	return false, common.EmptyChainPoolInfo
}

// IsValidPoolAddress checks whether the given address is a valid pool address.
// Uses the grouped structure where each entry has both secp256k1 (PubKey) and ed25519 (EddsaPubKey).
// For each vault entry:
//   - First tries to match with the main secp256k1 pubkey
//   - If no match and EddsaPubKey is set, tries to match with ed25519 pubkey
//   - Always returns the main secp256k1 pubkey in ChainPoolInfo for observations
//
// Prioritizes vault entries (non-NodeAccount) over node entries.
func (pkm *PubKeyManager) IsValidPoolAddress(addr string, chain common.Chain) (bool, common.ChainPoolInfo) {
	pkm.rwMutex.RLock()
	defer pkm.rwMutex.RUnlock()

	pkm.logger.Debug().Str("addr", addr).Str("chain", chain.String()).Int("pubkey_count", len(pkm.pubkeys)).Msg("IsValidPoolAddress called")

	// matchVaultEntry tries to match the address against a vault entry's pubkeys.
	// Always return the main secp256k1 pubkey for observations (vault identifier),
	// even when the address matches the ed25519 pubkey for ed25519 chains.
	matchVaultEntry := func(pk pubKeyInfo) (bool, common.ChainPoolInfo) {
		// Try main pubkey (secp256k1) first
		ok, cpi := matchAddress(addr, chain, pk.PubKey, pkm.logger)
		if ok {
			pkm.logger.Debug().Str("pubkey", pk.PubKey.String()).Msg("matched with secp256k1 pubkey")
			return true, cpi
		}

		// Try ed25519 pubkey if available
		if !pk.EddsaPubKey.IsEmpty() {
			ok, cpi = matchAddress(addr, chain, pk.EddsaPubKey, pkm.logger)
			if ok {
				pkm.logger.Debug().
					Str("eddsa_pubkey", pk.EddsaPubKey.String()).
					Str("main_pubkey", pk.PubKey.String()).
					Msg("matched with ed25519 pubkey, returning secp256k1 for observation")
				return true, common.ChainPoolInfo{
					Chain:       chain,
					PubKey:      pk.PubKey, // Always return secp256k1
					PoolAddress: cpi.PoolAddress,
				}
			}
		}

		return false, common.EmptyChainPoolInfo
	}

	// First pass: vault pubkeys (non-NodeAccount)
	for _, pk := range pkm.pubkeys {
		if pk.NodeAccount {
			continue
		}
		pkm.logger.Debug().Str("pubkey", pk.PubKey.String()).Bool("hasEddsa", !pk.EddsaPubKey.IsEmpty()).Msg("checking vault entry")
		if ok, cpi := matchVaultEntry(pk); ok {
			return true, cpi
		}
	}

	// Second pass: node account pubkeys
	for _, pk := range pkm.pubkeys {
		if !pk.NodeAccount {
			continue
		}
		pkm.logger.Debug().Str("pubkey", pk.PubKey.String()).Msg("checking node entry")
		if ok, cpi := matchVaultEntry(pk); ok {
			return true, cpi
		}
	}

	pkm.logger.Debug().Msg("no matching pubkey found")
	return false, common.EmptyChainPoolInfo
}

// getPubkeys from BASEChain
func (pkm *PubKeyManager) getPubkeys() ([]mayaclient.PubKeyContractAddressPair, error) {
	return pkm.bridge.GetPubKeys()
}

// RegisterCallback register a call back that will be fired when a new key get added into the local memory storage
func (pkm *PubKeyManager) RegisterCallback(callback OnNewPubKey) {
	pkm.callback = append(pkm.callback, callback)
}

func (pkm *PubKeyManager) fireCallback(pk common.PubKey) {
	// fire callbacks in parallel and wait for all to complete
	wg := sync.WaitGroup{}
	for _, item := range pkm.callback {
		wg.Add(1)
		go func(item OnNewPubKey) {
			if err := item(pk); err != nil {
				pkm.logger.Err(err).Msg("fail to call callback")
			}
			wg.Done()
		}(item)
	}
	wg.Wait()
}

// GetContracts return all the contracts for the requested chain
func (pkm *PubKeyManager) GetContracts(chain common.Chain) []common.Address {
	pkm.rwMutex.RLock()
	defer pkm.rwMutex.RUnlock()
	var result []common.Address
	for _, pk := range pkm.pubkeys {
		if len(pk.Contracts) == 0 {
			continue
		}
		if addr, ok := pk.Contracts[chain]; ok {
			result = append(result, addr)
		}
	}
	return result
}

// GetContract return the contract address that match the given chain and pubkey
func (pkm *PubKeyManager) GetContract(chain common.Chain, pubKey common.PubKey) common.Address {
	pkm.rwMutex.RLock()
	defer pkm.rwMutex.RUnlock()
	for _, pk := range pkm.pubkeys {
		if !pk.PubKey.Equals(pubKey) {
			continue
		}
		if len(pk.Contracts) == 0 {
			continue
		}
		return pk.Contracts[chain]
	}
	return common.NoAddress
}

// GetPoolAddressForPubKey returns the correct pool address for a given pubkey and chain.
// For ed25519 chains like ADA, uses the vault's EddsaPubKey to derive the address.
// For secp256k1 chains, derives directly from the pubkey.
func (pkm *PubKeyManager) GetPoolAddressForPubKey(pk common.PubKey, chain common.Chain) (common.Address, error) {
	pkm.rwMutex.RLock()
	defer pkm.rwMutex.RUnlock()

	// For secp256k1 chains, just derive directly from the pubkey
	if chain.GetSigningAlgo() == common.SigningAlgoSecp256k1 {
		return pk.GetAddress(chain)
	}

	// For ed25519 chains (like ADA), find the vault entry with this secp256k1 pubkey
	// and use its EddsaPubKey for address derivation
	for _, pubkeyInfo := range pkm.pubkeys {
		if pubkeyInfo.PubKey.Equals(pk) && !pubkeyInfo.EddsaPubKey.IsEmpty() {
			addr, err := pubkeyInfo.EddsaPubKey.GetAddress(chain)
			if err == nil {
				pkm.logger.Debug().
					Str("secp_pubkey", pk.String()).
					Str("eddsa_pubkey", pubkeyInfo.EddsaPubKey.String()).
					Str("derived_addr", addr.String()).
					Str("chain", chain.String()).
					Msg("GetPoolAddressForPubKey: using ed25519 pubkey for address derivation")
				return addr, nil
			}
		}
	}

	// Fall back to deriving from the given pubkey
	pkm.logger.Debug().
		Str("pubkey", pk.String()).
		Str("chain", chain.String()).
		Msg("GetPoolAddressForPubKey: no EddsaPubKey found, using direct derivation")
	return pk.GetAddress(chain)
}
