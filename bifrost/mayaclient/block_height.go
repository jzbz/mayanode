package mayaclient

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common"
	openapi "gitlab.com/mayachain/mayanode/openapi/gen"
)

// GetLastObservedInHeight returns the lastobservedin value for the chain past in
func (b *mayachainBridge) GetLastObservedInHeight(chain common.Chain) (int64, error) {
	lastblock, err := b.getLastBlock(chain)
	if err != nil {
		return 0, fmt.Errorf("failed to GetLastObservedInHeight: %w", err)
	}
	for _, item := range lastblock {
		if item.Chain == chain.String() {
			return item.LastObservedIn, nil
		}
	}
	return 0, fmt.Errorf("fail to GetLastObservedInHeight,chain(%s)", chain)
}

// GetLastSignedOutHeight returns the lastsignedout value for mayachain
func (b *mayachainBridge) GetLastSignedOutHeight(chain common.Chain) (int64, error) {
	lastblock, err := b.getLastBlock(chain)
	if err != nil {
		return 0, fmt.Errorf("failed to GetLastSignedOutHeight: %w", err)
	}
	for _, item := range lastblock {
		if item.Chain == chain.String() {
			return item.LastSignedOut, nil
		}
	}
	return 0, fmt.Errorf("fail to GetLastSignedOutHeight,chain(%s)", chain)
}

// GetBlockHeight returns the current height for mayachain blocks
func (b *mayachainBridge) GetBlockHeight() (int64, error) {
	latestBlocks, err := b.getLastBlock(common.EmptyChain)
	if err != nil {
		return 0, fmt.Errorf("failed to GetMayachainHeight: %w", err)
	}
	for _, item := range latestBlocks {
		return item.Mayachain, nil
	}
	return 0, fmt.Errorf("failed to GetMayachainHeight")
}

// getLastBlock calls the /lastblock/{chain} endpoint and Unmarshal's into the QueryResLastBlockHeights type
func (b *mayachainBridge) getLastBlock(chain common.Chain) ([]openapi.LastBlock, error) {
	return b.getLastBlockWithPath(chain, b.getWithPath)
}

func (b *mayachainBridge) getLastBlockWithPath(chain common.Chain, get func(string) ([]byte, int, error)) ([]openapi.LastBlock, error) {
	path := LastBlockEndpoint
	if !chain.IsEmpty() {
		path = fmt.Sprintf("%s/%s", path, chain.String())
	}
	buf, _, err := get(path)
	if err != nil {
		return nil, fmt.Errorf("failed to get lastblock: %w", err)
	}
	var lastBlock []openapi.LastBlock
	if err := json.Unmarshal(buf, &lastBlock); err != nil {
		return nil, fmt.Errorf("failed to unmarshal last block: %w", err)
	}
	return lastBlock, nil
}

// GetLastObservedInHeightAtHeight reads agreed external-chain state from one
// committed MAYAChain block. Missing history or an ignored height query must
// never fall back to latest state, because this height is a signing input.
func (b *mayachainBridge) GetLastObservedInHeightAtHeight(chain common.Chain, mayachainHeight int64) (int64, error) {
	if chain.IsEmpty() || mayachainHeight <= 0 {
		return 0, fmt.Errorf("invalid historical lastblock query: chain %s, height %d", chain, mayachainHeight)
	}
	lastblock, err := b.getLastBlockWithPath(chain, func(path string) ([]byte, int, error) {
		endpoint, err := url.Parse(b.getMayaChainURL(strings.TrimPrefix(path, "/")))
		if err != nil {
			return nil, 0, err
		}
		query := endpoint.Query()
		query.Set("height", strconv.FormatInt(mayachainHeight, 10))
		endpoint.RawQuery = query.Encode()
		return b.getUncached(endpoint.String())
	})
	if err != nil {
		return 0, fmt.Errorf("get last observed %s height at MAYAChain height %d: %w", chain, mayachainHeight, err)
	}
	for _, item := range lastblock {
		if item.Chain != chain.String() {
			continue
		}
		// The REST X-Mayachain-Height header describes latest state; only the
		// response body's Mayachain field identifies the queried state.
		if item.Mayachain != mayachainHeight || item.LastObservedIn <= 0 {
			return 0, fmt.Errorf("invalid lastblock response for %s at MAYAChain height %d: height %d, last observed %d", chain, mayachainHeight, item.Mayachain, item.LastObservedIn)
		}
		return item.LastObservedIn, nil
	}
	return 0, fmt.Errorf("missing lastblock response for %s at MAYAChain height %d", chain, mayachainHeight)
}

// GetMayachainVersionAtHeight pins signing policy to the outbound's committed
// MAYA height, even while nodes' latest-version caches straddle activation.
// The query-height header comes from the actual ABCI response, not the request
// or the latest-state X-Mayachain-Height header.
func (b *mayachainBridge) GetMayachainVersionAtHeight(height int64) (semver.Version, error) {
	if height <= 0 {
		return semver.Version{}, fmt.Errorf("invalid historical version height: %d", height)
	}
	endpoint, err := url.Parse(b.getMayaChainURL(strings.TrimPrefix(ChainVersionEndpoint, "/")))
	if err != nil {
		return semver.Version{}, err
	}
	query := endpoint.Query()
	query.Set("height", strconv.FormatInt(height, 10))
	endpoint.RawQuery = query.Encode()
	body, _, headers, err := b.getUncachedWithHeaders(endpoint.String())
	if err != nil {
		return semver.Version{}, fmt.Errorf("get MAYA version at height %d: %w", height, err)
	}
	queryHeight, err := strconv.ParseInt(headers.Get("X-Mayachain-Query-Height"), 10, 64)
	if err != nil || queryHeight != height {
		return semver.Version{}, fmt.Errorf("invalid historical version response height: requested %d, received %q", height, headers.Get("X-Mayachain-Query-Height"))
	}
	var response openapi.VersionResponse
	if err = json.Unmarshal(body, &response); err != nil {
		return semver.Version{}, fmt.Errorf("decode MAYA version at height %d: %w", height, err)
	}
	version, err := semver.Parse(response.Current)
	if err != nil {
		return semver.Version{}, fmt.Errorf("invalid MAYA version at height %d: %w", height, err)
	}
	return version, nil
}

// GetMimirAtHeight reads a mimir value from the state committed at height, for
// values that feed signed bytes: every party reading the same height gets the
// same value whatever its latest state. The response's query-height header
// must equal the requested height; a node or proxy that ignored ?height would
// otherwise answer latest state and the parties would sign different bytes.
// An unset mimir reads as -1, as GetMimir.
func (b *mayachainBridge) GetMimirAtHeight(key string, height int64) (int64, error) {
	if key == "" || height <= 0 {
		return 0, fmt.Errorf("invalid historical mimir query: key %q, height %d", key, height)
	}
	endpoint, err := url.Parse(b.getMayaChainURL(strings.TrimPrefix(MimirEndpoint+"/key/"+key, "/")))
	if err != nil {
		return 0, err
	}
	query := endpoint.Query()
	query.Set("height", strconv.FormatInt(height, 10))
	endpoint.RawQuery = query.Encode()
	body, _, headers, err := b.getUncachedWithHeaders(endpoint.String())
	if err != nil {
		return 0, fmt.Errorf("get mimir %s at height %d: %w", key, height, err)
	}
	queryHeight, err := strconv.ParseInt(headers.Get("X-Mayachain-Query-Height"), 10, 64)
	if err != nil || queryHeight != height {
		return 0, fmt.Errorf("invalid historical mimir %s response height: requested %d, received %q", key, height, headers.Get("X-Mayachain-Query-Height"))
	}
	var value *int64
	if err = json.Unmarshal(body, &value); err != nil {
		return 0, fmt.Errorf("decode mimir %s at height %d: %w", key, height, err)
	}
	if value == nil {
		return 0, fmt.Errorf("empty mimir %s at height %d", key, height)
	}
	return *value, nil
}

// GetAdminMimirLockAtHeight reports whether the mimir value of key was set by
// admin under a lock in the state committed at height. The state machine
// honours some keys (ZECSaplingOutputsDisabled) only with the lock, so the
// signer has to read it too. As GetMimirAtHeight, the response's query-height
// header must equal the requested height.
func (b *mayachainBridge) GetAdminMimirLockAtHeight(key string, height int64) (bool, error) {
	if key == "" || height <= 0 {
		return false, fmt.Errorf("invalid historical mimir admin lock query: key %q, height %d", key, height)
	}
	endpoint, err := url.Parse(b.getMayaChainURL(strings.TrimPrefix(MimirEndpoint+"/admin_lock/"+key, "/")))
	if err != nil {
		return false, err
	}
	query := endpoint.Query()
	query.Set("height", strconv.FormatInt(height, 10))
	endpoint.RawQuery = query.Encode()
	body, _, headers, err := b.getUncachedWithHeaders(endpoint.String())
	if err != nil {
		return false, fmt.Errorf("get mimir admin lock %s at height %d: %w", key, height, err)
	}
	queryHeight, err := strconv.ParseInt(headers.Get("X-Mayachain-Query-Height"), 10, 64)
	if err != nil || queryHeight != height {
		return false, fmt.Errorf("invalid historical mimir admin lock %s response height: requested %d, received %q", key, height, headers.Get("X-Mayachain-Query-Height"))
	}
	var locked *bool
	if err = json.Unmarshal(body, &locked); err != nil {
		return false, fmt.Errorf("decode mimir admin lock %s at height %d: %w", key, height, err)
	}
	if locked == nil {
		return false, fmt.Errorf("empty mimir admin lock %s at height %d", key, height)
	}
	return *locked, nil
}
