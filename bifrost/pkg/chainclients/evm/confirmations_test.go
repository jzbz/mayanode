package evm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/ethclient"
	. "gopkg.in/check.v1"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
)

type ConfirmationsSuite struct{}

var _ = Suite(&ConfirmationsSuite{})

type fakeFinalizedSource struct {
	height int64
	err    error
	calls  int
	// errs, when set, is answered (one per call) before height/err
	errs []error
}

func (f *fakeFinalizedSource) GetFinalizedHeight() (int64, error) {
	f.calls++
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return -1, err
	}
	return f.height, f.err
}

type fakeRPCError struct {
	code int
	msg  string
}

func (e fakeRPCError) Error() string  { return e.msg }
func (e fakeRPCError) ErrorCode() int { return e.code }

var errTagRejected = fakeRPCError{code: -32602, msg: "invalid block number"}

// fastProbe makes the finalized probe retry without pausing for the test.
func fastProbe() func() {
	backoff := finalizedProbeBackoff
	finalizedProbeBackoff = 0
	return func() { finalizedProbeBackoff = backoff }
}

func deckAt(confirmations int64, heights ...int64) stypes.TxIn {
	txIn := stypes.TxIn{ConfirmationRequired: confirmations}
	for _, h := range heights {
		txIn.TxArray = append(txIn.TxArray, &stypes.TxInItem{BlockHeight: h})
	}
	return txIn
}

// unlistedChain is an EVM chain without a built-in finality rule.
const unlistedChain = common.Chain("NEWEVM")

func (s *ConfirmationsSuite) TestResolvePolicy(c *C) {
	// built-in defaults keep ARB/AVAX instant
	for _, chain := range []common.Chain{common.ARBChain, common.AVAXChain} {
		p, err := resolveConfirmationPolicy(config.BifrostChainConfiguration{ChainID: chain})
		c.Assert(err, IsNil)
		c.Check(p.mode, Equals, finalityInstant)
		c.Check(p.confirmations, Equals, int64(0))
	}

	// a chain without a default is rejected instead of crashing later (was logger.Fatal)
	_, err := resolveConfirmationPolicy(config.BifrostChainConfiguration{ChainID: common.ETHChain})
	c.Assert(err, NotNil)
	_, err = resolveConfirmationPolicy(config.BifrostChainConfiguration{ChainID: unlistedChain})
	c.Assert(err, NotNil)

	// explicit configuration
	p, err := resolveConfirmationPolicy(config.BifrostChainConfiguration{
		ChainID: unlistedChain, Finality: "Finalized", Confirmations: 3,
	})
	c.Assert(err, IsNil)
	c.Check(p, Equals, confirmationPolicy{mode: finalityFinalized, confirmations: 3})
	p, err = resolveConfirmationPolicy(config.BifrostChainConfiguration{
		ChainID: unlistedChain, Finality: "confirmations", Confirmations: 5,
	})
	c.Assert(err, IsNil)
	c.Check(p, Equals, confirmationPolicy{mode: finalityConfirmations, confirmations: 5})

	// invalid combinations
	for _, cfg := range []config.BifrostChainConfiguration{
		{ChainID: common.ARBChain, Finality: "instant", Confirmations: 2},
		{ChainID: common.ARBChain, Finality: "confirmations"},
		{ChainID: common.ARBChain, Finality: "finalized", Confirmations: -1},
		{ChainID: common.ARBChain, Finality: "soon"},
	} {
		_, err = resolveConfirmationPolicy(cfg)
		c.Check(err, NotNil, Commentf("%+v", cfg))
	}
}

// TestBuiltinConfirmationsArePinned: the confirmations of a chain with a built-in
// rule set the voted finalise height, so off mocknet configuration cannot change
// them (a node that did would never match the others' observations).
func (s *ConfirmationsSuite) TestBuiltinConfirmationsArePinned(c *C) {
	overrides := []config.BifrostChainConfiguration{
		{ChainID: common.ARBChain, Finality: "confirmations", Confirmations: 2},
		{ChainID: common.AVAXChain, Finality: "finalized", Confirmations: 1},
	}
	for _, network := range []common.ChainNetwork{common.MainNet, common.StageNet} {
		for _, cfg := range overrides {
			_, err := resolveConfirmationPolicyFor(network, cfg)
			c.Check(err, NotNil, Commentf("%s %+v", network, cfg))
		}
		// the built-in value itself is accepted, implicitly or explicitly
		for _, cfg := range []config.BifrostChainConfiguration{
			{ChainID: common.ARBChain},
			{ChainID: common.ARBChain, Finality: "instant"},
		} {
			p, err := resolveConfirmationPolicyFor(network, cfg)
			c.Assert(err, IsNil, Commentf("%s %+v", network, cfg))
			c.Check(p, Equals, confirmationPolicy{mode: finalityInstant})
		}
		// a chain without a built-in rule keeps its configured value
		p, err := resolveConfirmationPolicyFor(network, config.BifrostChainConfiguration{
			ChainID: unlistedChain, Finality: "confirmations", Confirmations: 5,
		})
		c.Assert(err, IsNil)
		c.Check(p.confirmations, Equals, int64(5))
	}
	// mocknet configures its own value on every node
	for _, cfg := range overrides {
		_, err := resolveConfirmationPolicyFor(common.MockNet, cfg)
		c.Check(err, IsNil, Commentf("%+v", cfg))
	}
}

func (s *ConfirmationsSuite) TestInstant(c *C) {
	t, err := newFinalityTracker(config.BifrostChainConfiguration{ChainID: common.ARBChain}, nil)
	c.Assert(err, IsNil)
	c.Check(t.confirmationsRequired(), Equals, int64(0))
	ready, err := t.ready(deckAt(0, 100), 100)
	c.Assert(err, IsNil)
	c.Check(ready, Equals, true)
}

func (s *ConfirmationsSuite) TestConfirmations(c *C) {
	t, err := newFinalityTracker(config.BifrostChainConfiguration{
		ChainID: common.Chain("BSC"), Finality: "confirmations", Confirmations: 3,
	}, nil)
	c.Assert(err, IsNil)
	c.Check(t.confirmationsRequired(), Equals, int64(3))

	ready, err := t.ready(deckAt(3, 100), 102)
	c.Assert(err, IsNil)
	c.Check(ready, Equals, false)
	ready, err = t.ready(deckAt(3, 100), 103)
	c.Assert(err, IsNil)
	c.Check(ready, Equals, true)

	// reorg re-observations are prepended with lower heights; the highest item decides
	ready, err = t.ready(deckAt(3, 90, 101), 103)
	c.Assert(err, IsNil)
	c.Check(ready, Equals, false)

	// empty and mempool decks need no confirmation
	ready, err = t.ready(stypes.TxIn{}, 0)
	c.Assert(err, IsNil)
	c.Check(ready, Equals, true)
	mempool := deckAt(3, 100)
	mempool.MemPool = true
	ready, err = t.ready(mempool, 100)
	c.Assert(err, IsNil)
	c.Check(ready, Equals, true)
}

func (s *ConfirmationsSuite) TestFinalized(c *C) {
	cfg := config.BifrostChainConfiguration{ChainID: common.Chain("BSC"), Finality: "finalized", Confirmations: 3}
	src := &fakeFinalizedSource{height: 98}
	t, err := newFinalityTracker(cfg, src)
	c.Assert(err, IsNil)
	c.Check(t.policy.mode, Equals, finalityFinalized)
	c.Check(t.confirmationsRequired(), Equals, int64(3))

	// finalized tag below the inbound block: not ready, even with many blocks on top
	ready, err := t.ready(deckAt(3, 100), 200)
	c.Assert(err, IsNil)
	c.Check(ready, Equals, false)

	// the tag reaches the block; the refresh is rate limited, so expire the cache
	src.height = 100
	t.finalizedAt = time.Now().Add(-2 * finalizedHeightRefresh)
	ready, err = t.ready(deckAt(3, 100), 100)
	c.Assert(err, IsNil)
	c.Check(ready, Equals, true)

	// a lagging RPC answer never moves the finalized height backwards
	src.height = 50
	t.finalizedAt = time.Now().Add(-2 * finalizedHeightRefresh)
	ready, err = t.ready(deckAt(3, 100), 100)
	c.Assert(err, IsNil)
	c.Check(ready, Equals, true)

	// rpc failure keeps the observation pending
	src.err = errors.New("timeout")
	t.finalizedAt = time.Now().Add(-2 * finalizedHeightRefresh)
	ready, err = t.ready(deckAt(3, 101), 500)
	c.Assert(err, NotNil)
	c.Check(ready, Equals, false)
}

func (s *ConfirmationsSuite) TestFinalizedProbe(c *C) {
	defer fastProbe()()
	cfg := config.BifrostChainConfiguration{ChainID: common.Chain("BSC"), Finality: "finalized", Confirmations: 3}

	// the node rejects the tag or the method: fall back to N confirmations, at once
	for _, rejected := range []error{errTagRejected, fakeRPCError{code: -32601, msg: "the method eth_getBlockByNumber does not exist"}} {
		src := &fakeFinalizedSource{err: fmt.Errorf("wrapped: %w", rejected)}
		t, err := newFinalityTracker(cfg, src)
		c.Assert(err, IsNil)
		c.Check(t.policy.mode, Equals, finalityConfirmations)
		c.Check(t.fallbackReason, NotNil)
		c.Check(src.calls, Equals, 1)
		ready, err := t.ready(deckAt(3, 100), 103)
		c.Assert(err, IsNil)
		c.Check(ready, Equals, true)
	}

	// a transient JSON-RPC error used to downgrade the rule for the life of the
	// process; it is retried and the tag is used once the node answers
	src := &fakeFinalizedSource{height: 42, errs: []error{
		fakeRPCError{code: -32005, msg: "limit exceeded"},
		fakeRPCError{code: -32000, msg: "header not found"},
	}}
	t, err := newFinalityTracker(cfg, src)
	c.Assert(err, IsNil)
	c.Check(t.policy.mode, Equals, finalityFinalized)
	c.Check(t.fallbackReason, IsNil)
	c.Check(t.finalizedCache, Equals, int64(42))
	c.Check(src.calls, Equals, 3)

	// a persistent transient error or transport failure: refuse to start (the
	// chain loader retries) rather than silently weakening the rule
	for _, transient := range []error{fakeRPCError{code: -32000, msg: "finalized block not found"}, errors.New("connection refused")} {
		src = &fakeFinalizedSource{err: transient}
		_, err = newFinalityTracker(cfg, src)
		c.Assert(err, NotNil, Commentf("%v", transient))
		c.Check(src.calls, Equals, finalizedProbeAttempts)
	}

	// finalized mode without an rpc is a configuration error
	_, err = newFinalityTracker(cfg, nil)
	c.Assert(err, NotNil)
}

// TestFinalizedProbeRPC drives the probe through a real JSON-RPC client so the
// "unsupported tag" classification matches what ethclient returns.
func (s *ConfirmationsSuite) TestFinalizedProbeRPC(c *C) {
	defer fastProbe()()
	supported := true
	transient := false
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		c.Assert(err, IsNil)
		var r struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		c.Assert(json.Unmarshal(body, &r), IsNil)
		c.Assert(r.Method, Equals, "eth_getBlockByNumber")
		c.Assert(strings.Contains(string(r.Params), `"finalized"`), Equals, true)
		if transient {
			_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32005,"message":"limit exceeded"}}`))
			c.Assert(err, IsNil)
			return
		}
		if !supported {
			_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"invalid block number"}}`))
			c.Assert(err, IsNil)
			return
		}
		_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"difficulty":"0x0","extraData":"0x","gasLimit":"0x1","gasUsed":"0x0","hash":"0x78bfef68fccd4507f9f4804ba5c65eb2f928ea45b3383ade88aaa720f1209cba","logsBloom":"0x` + strings.Repeat("00", 256) + `","miner":"0x0000000000000000000000000000000000000000","mixHash":"0x0000000000000000000000000000000000000000000000000000000000000000","nonce":"0x0000000000000000","number":"0x2a","parentHash":"0x8b535592eb3192017a527bbf8e3596da86b3abea51d6257898b2ced9d3a83826","receiptsRoot":"0x56e81f171bcc55a6ff8345e692c0f86e5b48e01b996cadc001622fb5e363b421","sha3Uncles":"0x1dcc4de8dec75d7aab85b567b6ccd41ad312451b948a7413f0a142fd40d49347","stateRoot":"0xdc6ed0a382e50edfedb6bd296892690eb97eb3fc88fd55088d5ea753c48253dc","timestamp":"0x1","transactionsRoot":"0x56e81f171bcc55a6ff8345e692c0f86e5b48e01b996cadc001622fb5e363b421","transactions":[],"uncles":[]}}`))
		c.Assert(err, IsNil)
	}))
	defer server.Close()

	ethClient, err := ethclient.Dial(server.URL)
	c.Assert(err, IsNil)
	rpcClient, err := evm.NewEthRPC(ethClient, time.Second, "BSC")
	c.Assert(err, IsNil)
	cfg := config.BifrostChainConfiguration{ChainID: common.Chain("BSC"), Finality: "finalized", Confirmations: 3}

	t, err := newFinalityTracker(cfg, rpcClient)
	c.Assert(err, IsNil)
	c.Check(t.policy.mode, Equals, finalityFinalized)
	c.Check(t.finalizedCache, Equals, int64(42))

	supported = false
	t, err = newFinalityTracker(cfg, rpcClient)
	c.Assert(err, IsNil)
	c.Check(t.policy.mode, Equals, finalityConfirmations)

	// a rate-limit answer is not "unsupported": no fallback, the client does not start
	transient = true
	_, err = newFinalityTracker(cfg, rpcClient)
	c.Assert(err, NotNil)
	transient = false

	server.Close()
	_, err = newFinalityTracker(cfg, rpcClient)
	c.Assert(err, NotNil)
}

// TestClientConfirmationMethods: the client never terminates the process for a
// missing rule; it holds the observation instead (was logger.Fatal).
func (s *ConfirmationsSuite) TestClientConfirmationMethods(c *C) {
	client := &EVMClient{
		cfg:        config.BifrostChainConfiguration{ChainID: common.Chain("BSC")},
		evmScanner: &EVMScanner{},
	}
	c.Check(client.GetConfirmationCount(deckAt(0, 1)), Equals, int64(0))
	c.Check(client.ConfirmationCountReady(deckAt(0, 1)), Equals, false)

	t, err := newFinalityTracker(config.BifrostChainConfiguration{
		ChainID: common.Chain("BSC"), Finality: "confirmations", Confirmations: 3,
	}, nil)
	c.Assert(err, IsNil)
	client.finality = t
	client.evmScanner.currentBlockHeight.Store(12)
	deck := deckAt(client.GetConfirmationCount(deckAt(0, 10)), 10)
	c.Check(deck.ConfirmationRequired, Equals, int64(3))
	c.Check(client.ConfirmationCountReady(deck), Equals, false)
	client.evmScanner.currentBlockHeight.Store(13)
	c.Check(client.ConfirmationCountReady(deck), Equals, true)
}
