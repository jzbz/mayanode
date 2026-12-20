package tron

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/tokenlist"
)

const (
	// metadataRetryMin / metadataRetryMax bound the backoff between two
	// metadata reads of a token that is not verified yet.
	metadataRetryMin = 5 * time.Second
	metadataRetryMax = time.Minute
)

// trc20Token is a whitelisted TRC20 token.
type trc20Token struct {
	Address  string // canonical base58check, case-sensitive
	Raw      []byte // 21 bytes
	Symbol   string
	Decimals int
	Asset    common.Asset
}

type tokenState int

const (
	tokenPending  tokenState = iota // metadata not read yet
	tokenVerified                   // on-chain metadata checked
	tokenDropped                    // on-chain metadata rejected
)

type tokenCandidate struct {
	token    trc20Token // Address and Raw; Symbol, Decimals and Asset once known
	listed   bool       // Symbol, Decimals and Asset come from the token list
	state    tokenState
	failures int
	nextTry  time.Time
}

// whitelist holds the TRC20 tokens this node observes and pays out. It is
// built without any node call; each token's symbol() and decimals() are read
// lazily (verify) with a per-token backoff. Until a token is verified the
// scanner retries blocks with vault-relevant calls to it and the signer does
// not sign it; TRX is not affected.
type whitelist struct {
	meta   tokenMetadata
	now    func() time.Time
	logger zerolog.Logger

	verifyMu sync.Mutex   // one verification pass at a time
	mu       sync.RWMutex // guards the candidates' state
	cands    []*tokenCandidate
}

func (w *whitelist) all() []trc20Token {
	return w.withState(tokenVerified)
}

// pending returns the tokens whose metadata has not been verified yet.
func (w *whitelist) pending() []trc20Token {
	return w.withState(tokenPending)
}

func (w *whitelist) withState(state tokenState) []trc20Token {
	if w == nil {
		return nil
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	var out []trc20Token
	for _, c := range w.cands {
		if c.state == state {
			out = append(out, c.token)
		}
	}
	return out
}

func isTRONTokenAsset(asset common.Asset) bool {
	return asset.Chain.Equals(common.TRONChain) && !asset.IsSyntheticAsset() && !asset.IsTradeAsset()
}

// byAsset maps a MAYAChain asset (TRON.<SYMBOL>-<UPPER(ADDRESS)>) back to the
// case-preserved verified token; the upper-cased symbol is never parsed as an
// address.
func (w *whitelist) byAsset(asset common.Asset) (trc20Token, bool) {
	if !isTRONTokenAsset(asset) {
		return trc20Token{}, false
	}
	for _, t := range w.all() {
		if t.Asset.Symbol.Equals(asset.Symbol) && t.Asset.Ticker.Equals(asset.Ticker) {
			return t, true
		}
	}
	return trc20Token{}, false
}

// pendingAsset returns the address of the unverified token an asset refers
// to (matched on the -<UPPER(ADDRESS)> suffix of its symbol).
func (w *whitelist) pendingAsset(asset common.Asset) (string, bool) {
	if !isTRONTokenAsset(asset) {
		return "", false
	}
	for _, t := range w.pending() {
		if strings.HasSuffix(strings.ToUpper(asset.Symbol.String()), "-"+strings.ToUpper(t.Address)) {
			return t.Address, true
		}
	}
	return "", false
}

// byRaw returns the verified token of a contract address.
func (w *whitelist) byRaw(raw []byte) (trc20Token, bool) {
	for _, t := range w.all() {
		if bytes.Equal(t.Raw, raw) {
			return t, true
		}
	}
	return trc20Token{}, false
}

// pendingRaw reports whether a contract address is a whitelisted token whose
// metadata is not verified yet.
func (w *whitelist) pendingRaw(raw []byte) bool {
	for _, t := range w.pending() {
		if bytes.Equal(t.Raw, raw) {
			return true
		}
	}
	return false
}

// tokenMetadata reads symbol() and decimals() of a contract on chain.
type tokenMetadata func(address string) (symbol string, decimals int, err error)

var tokenSymbolRegex = regexp.MustCompile(`^[A-Za-z0-9]{1,16}$`)

// newWhitelist intersects the configured token addresses with the TRON token
// list (consensus data, identical on every node), without any node call.
// Configuration may only narrow the list. With allowUnlisted (mocknet builds
// only) a configured token that is not in the list is accepted with its
// on-chain metadata, because the mocknet TRC20 is deployed at start-up and its
// address is not known in advance. Entries rejected here are returned for the
// caller to log; the others are pending until verify reads their metadata.
func newWhitelist(configured []string, listed []tokenlist.ERC20Token, allowUnlisted bool, meta tokenMetadata) (*whitelist, []error) {
	byAddr := map[string]tokenlist.ERC20Token{}
	for _, t := range listed {
		byAddr[t.Address] = t
	}
	var dropped []error
	seen := map[string]bool{}
	w := &whitelist{
		meta:   meta,
		now:    time.Now,
		logger: log.Logger.With().Str("module", "tron").Str("component", "trc20_whitelist").Logger(),
	}
	for _, addr := range configured {
		addr = strings.TrimSpace(addr)
		if addr == "" || seen[addr] {
			continue
		}
		seen[addr] = true
		raw, err := common.DecodeTRONAddress(addr)
		if err != nil {
			dropped = append(dropped, fmt.Errorf("whitelist token %q is not a TRON address", addr))
			continue
		}
		c := &tokenCandidate{token: trc20Token{Address: addr, Raw: raw}}
		listedToken, isListed := byAddr[addr]
		switch {
		case isListed:
			t, err := tokenFromMetadata(addr, raw, listedToken.Symbol, listedToken.Decimals)
			if err != nil {
				dropped = append(dropped, err)
				continue
			}
			c.token, c.listed = t, true
		case allowUnlisted:
		default:
			dropped = append(dropped, fmt.Errorf("whitelist token %s is not in the TRON token list: dropped", addr))
			continue
		}
		w.cands = append(w.cands, c)
	}
	sort.Slice(w.cands, func(i, j int) bool { return w.cands[i].token.Address < w.cands[j].token.Address })
	return w, dropped
}

func tokenFromMetadata(addr string, raw []byte, symbol string, decimals int) (trc20Token, error) {
	if !tokenSymbolRegex.MatchString(symbol) || decimals < 0 || decimals > 30 {
		return trc20Token{}, fmt.Errorf("TRC20 %s has unsupported metadata %q/%d: dropped", addr, symbol, decimals)
	}
	t := trc20Token{Address: addr, Raw: raw, Symbol: strings.ToUpper(symbol), Decimals: decimals}
	t.Asset = tokenlist.ERC20Token{Address: addr, Symbol: t.Symbol}.Asset(common.TRONChain)
	if _, err := common.NewAsset(t.Asset.String()); err != nil {
		return trc20Token{}, fmt.Errorf("TRC20 %s gives invalid asset %s: dropped", addr, t.Asset)
	}
	return t, nil
}

// checkMetadata accepts the on-chain metadata of a candidate. A listed token
// whose on-chain decimals or symbol differ from the token list would be
// credited 10^k times wrong: it is dropped.
func (c *tokenCandidate) checkMetadata(symbol string, decimals int) (trc20Token, error) {
	if c.listed {
		if decimals != c.token.Decimals || !strings.EqualFold(symbol, c.token.Symbol) {
			return trc20Token{}, fmt.Errorf("TRC20 %s on chain is %s/%d, token list says %s/%d: dropped",
				c.token.Address, symbol, decimals, c.token.Symbol, c.token.Decimals)
		}
		return c.token, nil
	}
	return tokenFromMetadata(c.token.Address, c.token.Raw, symbol, decimals)
}

// verify reads the metadata of every pending token whose retry time has come
// and returns whether no token is left pending. A failed read keeps the token
// pending and backs off (metadataRetryMin doubling up to metadataRetryMax); a
// mismatch drops it for good. It never touches TRX.
func (w *whitelist) verify() bool {
	if w == nil {
		return true
	}
	w.verifyMu.Lock()
	defer w.verifyMu.Unlock()
	now := w.now()
	var due []*tokenCandidate
	w.mu.RLock()
	for _, c := range w.cands {
		if c.state == tokenPending && !now.Before(c.nextTry) {
			due = append(due, c)
		}
	}
	w.mu.RUnlock()
	for _, c := range due {
		addr := c.token.Address
		symbol, decimals, err := w.meta(addr) // node call, no lock held
		if err != nil {
			w.mu.Lock()
			c.failures++
			backoff := metadataRetryMax
			if c.failures <= 4 {
				backoff = min(metadataRetryMin<<(c.failures-1), metadataRetryMax)
			}
			c.nextTry = now.Add(backoff)
			failures := c.failures
			w.mu.Unlock()
			w.logger.Error().Err(err).Str("token", addr).Int("failures", failures).Dur("retry_in", backoff).
				Msg("fail to read TRC20 metadata: blocks with vault transfers of this token are held and its outbounds are not signed until it is verified")
			continue
		}
		t, err := c.checkMetadata(symbol, decimals)
		w.mu.Lock()
		if err != nil {
			c.state = tokenDropped
		} else {
			c.token, c.state = t, tokenVerified
		}
		w.mu.Unlock()
		if err != nil {
			w.logger.Error().Err(err).Str("token", addr).Msg("TRC20 whitelist entry dropped")
		} else {
			w.logger.Info().Str("token", addr).Str("asset", t.Asset.String()).Int("decimals", t.Decimals).Msg("TRC20 metadata verified")
		}
	}
	return len(w.pending()) == 0
}

// abiDecodeUint8 decodes a uint8 return word.
func abiDecodeUint8(ret []byte) (int, error) {
	if len(ret) != 32 {
		return 0, errors.New("invalid uint return")
	}
	v := new(big.Int).SetBytes(ret)
	if !v.IsInt64() || v.Int64() > 255 {
		return 0, errors.New("uint8 out of range")
	}
	return int(v.Int64()), nil
}

// abiDecodeString decodes a string return value, or a bytes32 one (some
// tokens declare symbol() as bytes32).
func abiDecodeString(ret []byte) (string, error) {
	if len(ret) == 32 {
		return strings.TrimRight(string(ret), "\x00"), nil
	}
	if len(ret) < 64 {
		return "", errors.New("invalid string return")
	}
	off := new(big.Int).SetBytes(ret[:32])
	if !off.IsInt64() || off.Int64() != 32 {
		return "", errors.New("invalid string offset")
	}
	n := new(big.Int).SetBytes(ret[32:64])
	if !n.IsInt64() || n.Int64() > int64(len(ret)-64) || n.Int64() > 64 {
		return "", errors.New("invalid string length")
	}
	return string(ret[64 : 64+n.Int64()]), nil
}

// onChainMetadata reads symbol() and decimals() with constant calls on the
// solidified state.
func onChainMetadata(a *tronAPI) tokenMetadata {
	return func(address string) (string, int, error) {
		call := func(selector string) ([]byte, error) {
			res, err := a.TriggerConstantSolid(address, address, selector, "")
			if err != nil {
				return nil, err
			}
			if res.reverted() || len(res.ConstantResult) != 1 {
				return nil, fmt.Errorf("%s reverted", selector)
			}
			return hex.DecodeString(res.ConstantResult[0])
		}
		ret, err := call("decimals()")
		if err != nil {
			return "", 0, err
		}
		decimals, err := abiDecodeUint8(ret)
		if err != nil {
			return "", 0, err
		}
		ret, err = call("symbol()")
		if err != nil {
			return "", 0, err
		}
		symbol, err := abiDecodeString(ret)
		if err != nil {
			return "", 0, err
		}
		return symbol, decimals, nil
	}
}
