package solana

// Ported from THORNode c3d15b5dd sol_consensus_history_test.go and
// sol_consensus_cache_test.go (deterministic keysign blockhash, 04ee64994 and
// 405a3c9b1), adapted to the anchor that also carries the block height.

import (
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
)

func newConsensusCacheClient(t *testing.T, sc solRPCScenario) (*SOLClient, *mockSOLRPC) {
	m := newMockSOLRPC(t, sc)
	return &SOLClient{bridge: newMockBridge(), rpcClient: m.client(), logger: log.Logger}, m
}

func derive(c *SOLClient, height int64) (string, int64, error) {
	a, err := c.consensusBlockHash(height)
	if err == nil && a.hash != "" && a.blockHeight != uint64(a.slot) {
		panic("mock block height must equal the slot")
	}
	return a.hash, a.slot, err
}

func cached(c *SOLClient, height int64) (string, int64, error) {
	a, err := c.cachedConsensusBlockHash(height)
	return a.hash, a.slot, err
}

func (m *mockSOLRPC) setFailAll(v bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failAll = v
}

func (m *mockSOLRPC) getBlockConfig() map[string]interface{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastGetBlockCf
}

var getSlotArrivals atomic.Int32

// gateGetSlot blocks every getSlot until the returned channel is closed and
// counts the callers that reached it.
func (m *mockSOLRPC) gateGetSlot() chan struct{} {
	gate := make(chan struct{})
	getSlotArrivals.Store(0)
	m.on("getSlot", func([]json.RawMessage) string {
		getSlotArrivals.Add(1)
		<-gate
		return ""
	})
	return gate
}

func (m *mockSOLRPC) arrivalCount() int32 { return getSlotArrivals.Load() }

// strandedHistoryScenario models an RPC whose retained finalized history begins AFTER
// the consensus target: the tip is well past target, but every block it can still serve
// is newer than it. This is the mocknet validator's pruned ledger, and any non-archival
// provider on mainnet. Its 201 retained blocks (1000..1200) all postdate the target, so
// they PROVE the anchor is more than MAX_PROCESSING_AGE blocks old.
func strandedHistoryScenario(target int64) solRPCScenario {
	return solRPCScenario{tip: 1200, floorSlot: 1000, alignSlot: 950, target: target}
}

// shallowHistoryScenario is the same stranded shape with a SHALLOW retained history:
// the target is still unreachable, but only 101 blocks (1100..1200) sit above it —
// fewer than MAX_PROCESSING_AGE — so expiry is NOT proven and the outbound must be
// retained for retry rather than dropped.
func shallowHistoryScenario(target int64) solRPCScenario {
	return solRPCScenario{tip: 1200, floorSlot: 1100, alignSlot: 950, target: target}
}

// slowClusterScenario is shallowHistoryScenario under a 3s/slot cluster slowdown: the
// 250 slots between target and tip span 750s of WALL CLOCK, many times Solana's nominal
// ~60s blockhash liveness, while only 101 blocks separate the anchor from the tip. A
// wall-clock or height-age budget reads this as long dead; the block count — the unit
// Solana actually uses — says expiry is unproven.
func slowClusterScenario(target int64) solRPCScenario {
	sc := shallowHistoryScenario(target)
	sc.blockTime = func(slot uint64) (int64, bool) {
		if !sc.hasBlock(slot) {
			return 0, false
		}
		return target + (int64(slot)-sc.alignSlot)*3, true
	}
	return sc
}

// nullOldestScenario is strandedHistoryScenario whose OLDEST retained slot answers
// getBlockTime with null. The listing is still 201 blocks deep, but an unordered oldest
// slot cannot be placed after target, so those blocks are not known to postdate the
// anchor: the count alone is never the proof.
func nullOldestScenario(target int64) solRPCScenario {
	sc := strandedHistoryScenario(target)
	sc.blockTime = func(slot uint64) (int64, bool) {
		if slot == sc.floorSlot || !sc.hasBlock(slot) {
			return 0, false
		}
		return sc.blockTimeOf(slot), true
	}
	return sc
}

// retainedHistoryScenario is the same node once the blocks around target are available
// again. S* is slot 950.
func retainedHistoryScenario(target int64) solRPCScenario {
	return solRPCScenario{tip: 1200, floorSlot: 1, alignSlot: 950, target: target}
}

// skippedRunScenario models a long run of SKIPPED slots sitting between the finalized
// tip and the consensus target, inside history the node still RETAINS. getBlocks over
// any window that lands inside the run returns the same oldest slot (the first one
// above the gap) no matter how wide the window is — the exact shape pruning produces —
// yet the blocks around target are still there and the search MUST reach them.
//
// tip 1840, no blocks in 951..1800, target at slot 950: lookbacks of 400 (startI 1440)
// and 800 (startI 1040) both land inside the gap and both report oldest == 1801; only
// a lookback of 1600 (startI 240) reaches slot 950.
func skippedRunScenario(target int64) solRPCScenario {
	return solRPCScenario{
		tip:       1840,
		floorSlot: 1,
		skipFrom:  951,
		skipTo:    1800,
		alignSlot: 950,
		target:    target,
	}
}

// TestConsensusBlockHashCrossesSkippedSlotRun is the other half of the history-floor
// stop: an unreachable-looking window must only end the search when the RPC CONFIRMS it
// has nothing older. Two successive windows returning the same oldest slot is not that
// proof — a skipped-slot run reads identically — so the search keeps galloping and
// finds the target that was available all along.
func TestConsensusBlockHashCrossesSkippedSlotRun(t *testing.T) {
	target := testConsensusBlockTimeUnix - solFinalizationMarginSeconds
	client, m := newConsensusCacheClient(t, skippedRunScenario(target))

	hash, slot, err := derive(client, 100)
	require.NoError(t, err)
	require.Equal(t, int64(950), slot, "must gallop past the skipped run to S*")
	require.Equal(t, mockBlockhashForSlot(950), hash)

	// It had to widen past the two windows that both bottomed out at slot 1801.
	require.GreaterOrEqual(t, m.count("getBlocks"), 3)
}

// TestConsensusBlockHashSkippedRunAgreesWithGaplessNode pins the determinism invariant
// across the new stop condition: a node whose RPC happens to serve the skipped run as a
// plain gap must still pick the SAME slot and hash as one with an unbroken listing.
func TestConsensusBlockHashSkippedRunAgreesWithGaplessNode(t *testing.T) {
	target := testConsensusBlockTimeUnix - solFinalizationMarginSeconds

	skipped, _ := newConsensusCacheClient(t, skippedRunScenario(target))
	gapless, _ := newConsensusCacheClient(t, solRPCScenario{tip: 1840, floorSlot: 1, alignSlot: 950, target: target})

	skippedHash, skippedSlot, err := derive(skipped, 100)
	require.NoError(t, err)

	gaplessHash, gaplessSlot, err := derive(gapless, 100)
	require.NoError(t, err)

	require.Equal(t, gaplessSlot, skippedSlot)
	require.Equal(t, gaplessHash, skippedHash)
}

// keysignHeight is the consensus keysign height these tests derive from; the mock
// bridge reports the same block time for every height.
const keysignHeight = int64(838)

// TestConsensusBlockHashStopsAtHistoryFloor pins the search-cost half of the fix: when
// the window already reaches the oldest slot the RPC retains — as getFirstAvailableBlock
// reports it — no wider window can return anything older, so the search stops there
// instead of climbing the whole 400 -> 6400 lookback ladder on every retry pass.
func TestConsensusBlockHashStopsAtHistoryFloor(t *testing.T) {
	target := testConsensusBlockTimeUnix - solFinalizationMarginSeconds
	client, m := newConsensusCacheClient(t, shallowHistoryScenario(target))

	hash, slot, err := derive(client, 100)
	require.NoError(t, err)
	require.Empty(t, hash)
	require.Zero(t, slot)
	require.LessOrEqual(t, m.count("getBlocks"), 2)
	// The floor is a property of the node, not of the window: ask once, not per rung.
	require.LessOrEqual(t, m.count("getFirstAvailableBlock"), 1)
}

// TestConsensusBlockHashSearchesOnWhenHistoryFloorUnknown covers the degraded provider:
// if getFirstAvailableBlock cannot be answered, pruning is UNPROVEN, so the search must
// fall back to the full bounded gallop rather than treat the failure as a floor.
func TestConsensusBlockHashSearchesOnWhenHistoryFloorUnknown(t *testing.T) {
	target := testConsensusBlockTimeUnix - solFinalizationMarginSeconds
	sc := skippedRunScenario(target)
	sc.noHistoryFloor = true
	client, m := newConsensusCacheClient(t, sc)

	hash, slot, err := derive(client, 100)
	require.NoError(t, err)
	require.Equal(t, int64(950), slot)
	require.Equal(t, mockBlockhashForSlot(950), hash)
	require.GreaterOrEqual(t, m.count("getBlocks"), 3)
}

// TestConsensusBlockHashDropsOnlyOnProvenBlockExpiry is the recovery half, and the
// reason the verdict is denominated in BLOCKS. All three views below give up on the
// search; what separates a drop from a retry is whether the finalized listing PROVES
// more than solMaxProcessingAgeBlocks blocks were produced after the anchor.
func TestConsensusBlockHashDropsOnlyOnProvenBlockExpiry(t *testing.T) {
	target := testConsensusBlockTimeUnix - solFinalizationMarginSeconds

	for _, tc := range []struct {
		name      string
		scenario  solRPCScenario
		wantDrop  bool
		wantWhy   string
		wantCount int
	}{
		{
			name:      "201 blocks above target proves expiry",
			scenario:  strandedHistoryScenario(target),
			wantDrop:  true,
			wantWhy:   "the anchor is provably past MAX_PROCESSING_AGE",
			wantCount: 201,
		},
		{
			name:     "101 blocks above target proves nothing",
			scenario: shallowHistoryScenario(target),
			wantWhy:  "fewer than MAX_PROCESSING_AGE blocks, so the hash may still be live",
		},
		{
			// The case a 2-minute wall-clock budget got wrong: minutes have passed,
			// but the cluster has not produced enough blocks to expire the anchor.
			name:     "slow cluster is not expiry",
			scenario: slowClusterScenario(target),
			wantWhy:  "a slowdown stretches blocks over wall clock, it does not age them",
		},
		{
			// 201 blocks again, but an unordered oldest slot cannot place them after
			// the anchor, so the count proves nothing.
			name:     "deep listing with an unordered oldest slot proves nothing",
			scenario: nullOldestScenario(target),
			wantWhy:  "a null oldest block time leaves the listing unordered against target",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newConsensusCacheClient(t, tc.scenario)

			hash, slot, err := derive(client, keysignHeight)
			require.Empty(t, hash)
			require.Zero(t, slot)
			if !tc.wantDrop {
				require.NoError(t, err, tc.wantWhy)
				return
			}
			require.ErrorIs(t, err, errAnchorExpired, tc.wantWhy)
		})
	}
}

// TestConsensusBlockHashIgnoresKeysignHeightAge pins the unit itself. How far behind
// the THORChain tip a keysign height sits is not evidence about Solana's blockhash
// queue: a height thousands of blocks old still derives its hash, and the derivation
// never reads the tip at all. The authority on whether that hash can still land is
// SignTx's IsBlockhashValid gate against the processed bank.
func TestConsensusBlockHashIgnoresKeysignHeightAge(t *testing.T) {
	target := testConsensusBlockTimeUnix - solFinalizationMarginSeconds
	client, _ := newConsensusCacheClient(t, retainedHistoryScenario(target))
	bridge := newMockBridge()
	bridge.thorHeight = keysignHeight + 1_000_000
	client.bridge = bridge

	hash, slot, err := derive(client, keysignHeight)
	require.NoError(t, err)
	require.Equal(t, int64(950), slot)
	require.Equal(t, mockBlockhashForSlot(950), hash)
	require.Zero(t, bridge.blockHeightCalls, "the THORChain tip must not enter the derivation")
}

// TestConsensusBlockHashDeterministicAcrossHistoryFloors is the invariant this fix must
// not weaken: two signers whose RPCs retain DIFFERENT amounts of history still derive
// the same blockhash, as long as both windows bracket the target.
func TestConsensusBlockHashDeterministicAcrossHistoryFloors(t *testing.T) {
	target := testConsensusBlockTimeUnix - solFinalizationMarginSeconds

	archival, _ := newConsensusCacheClient(t, retainedHistoryScenario(target))
	pruned, _ := newConsensusCacheClient(t, solRPCScenario{tip: 1190, floorSlot: 900, alignSlot: 950, target: target})

	archivalHash, archivalSlot, err := derive(archival, 100)
	require.NoError(t, err)

	prunedHash, prunedSlot, err := derive(pruned, 100)
	require.NoError(t, err)

	require.Equal(t, archivalHash, prunedHash)
	require.Equal(t, archivalSlot, prunedSlot)
}

func tiedConsensusBlockTimes(target, alignSlot int64) func(uint64) (int64, bool) {
	return func(slot uint64) (int64, bool) {
		delta := int64(slot) - alignSlot
		seconds := delta / 3
		if delta < 0 && delta%3 != 0 {
			seconds-- // floor division for slots before alignSlot
		}
		return target + seconds, true
	}
}

// TestConsensusBlockHashAcrossRPCViews protects the signer determinism invariant:
// RPC nodes can expose different finalized tips and history windows, but every view
// that brackets the consensus target must choose the same rightmost slot and hash.
// Views that cannot prove that bracket must abstain or return an error, never guess.
func TestConsensusBlockHashAcrossRPCViews(t *testing.T) {
	target := testConsensusBlockTimeUnix - solFinalizationMarginSeconds
	tiedAt950 := tiedConsensusBlockTimes(target, 950)
	tiedAt100 := tiedConsensusBlockTimes(target, 100)

	tests := []struct {
		name      string
		scenario  solRPCScenario
		wantSlot  int64 // zero means the node should abstain
		wantErr   bool
		wantErrIs error // when set, the specific sentinel the caller branches on
	}{
		// A node finalized far past the target must still select the global
		// rightmost slot at the target, not a slot relative to its local tip.
		{
			name:     "far-ahead node",
			scenario: solRPCScenario{tip: 1000, floorSlot: 1, target: target, blockTime: tiedAt950},
			wantSlot: 952,
		},
		// The smallest valid upper witness, one slot past the selected timestamp
		// group, must produce the same result as the far-ahead node.
		{
			name:     "tip at successor of selected slot",
			scenario: solRPCScenario{tip: 953, floorSlot: 1, target: target, blockTime: tiedAt950},
			wantSlot: 952,
		},
		// Pruned history is sufficient when its floor still supplies a lower
		// witness at or before the target.
		{
			name:     "snapshot history starts shortly before target",
			scenario: solRPCScenario{tip: 5000, floorSlot: 940, target: target, blockTime: tiedAt950},
			wantSlot: 952,
		},
		// A newest timestamp equal to the target is not a strict upper witness,
		// so the node must abstain instead of choosing from an incomplete view.
		{
			name:     "not finalized past target",
			scenario: solRPCScenario{tip: 952, floorSlot: 1, target: target, blockTime: tiedAt950},
		},
		// When the target is outside the initial window, the widening search must
		// still find the rightmost slot sharing the target timestamp.
		{
			name:     "gallops beyond initial lookback",
			scenario: solRPCScenario{tip: 1000, floorSlot: 0, target: target, blockTime: tiedAt100},
			wantSlot: 102,
		},
		// A snapshot whose retained history begins after the target cannot provide a
		// lower witness. The 1001 finalized blocks it DOES serve all postdate the
		// target, which is more than MAX_PROCESSING_AGE, so the anchor is provably
		// dead and the caller is told to reschedule rather than keep retrying.
		{
			name:      "snapshot history starts after target",
			scenario:  solRPCScenario{tip: 10000, floorSlot: 9000, target: target, blockTime: tiedAt950},
			wantErr:   true,
			wantErrIs: errAnchorExpired,
		},
		// Same verdict when the search runs out of lookback rather than history: the
		// capped window still proves thousands of blocks postdate the target.
		{
			name: "target is beyond maximum lookback",
			scenario: solRPCScenario{
				tip:       10000,
				floorSlot: 1,
				target:    target,
				blockTime: tiedConsensusBlockTimes(target, 1000),
			},
			wantErr:   true,
			wantErrIs: errAnchorExpired,
		},
		// ... but only when the block count proves it. A cluster producing blocks
		// slowly can leave the target unreachable with FEWER than MAX_PROCESSING_AGE
		// blocks above it, and then expiry is unproven: abstain and retry, never drop.
		{
			name:     "unreachable target with too few blocks to prove expiry",
			scenario: solRPCScenario{tip: 10000, floorSlot: 9950, target: target, blockTime: tiedAt950},
		},
		// A null timestamp at the newest slot removes the upper witness, so the
		// node must abstain until its RPC can provide a usable finalized view.
		{
			name: "null newest block time abstains",
			scenario: solRPCScenario{
				tip:       1000,
				floorSlot: 1,
				target:    target,
				blockTime: func(slot uint64) (int64, bool) {
					if slot == 1000 {
						return 0, false
					}
					return tiedAt950(slot)
				},
			},
		},
		// A null timestamp inside an otherwise bracketed finalized range prevents
		// deterministic ordering, so the search must return an error for retry.
		{
			name: "null interior block time errors",
			scenario: solRPCScenario{
				tip:       1000,
				floorSlot: 1,
				target:    target,
				blockTime: func(slot uint64) (int64, bool) {
					if slot == 800 { // first midpoint of [600, 1000]
						return 0, false
					}
					return tiedAt950(slot)
				},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, _ := newConsensusCacheClient(t, tt.scenario)
			hash, slot, err := derive(client, 100)

			if tt.wantErr {
				require.Error(t, err)
				if tt.wantErrIs != nil {
					require.ErrorIs(t, err, tt.wantErrIs)
				}
				require.Empty(t, hash)
				return
			}

			require.NoError(t, err)
			if tt.wantSlot == 0 {
				require.Empty(t, hash)
				require.Zero(t, slot)
				return
			}

			require.Equal(t, tt.wantSlot, slot)
			require.Equal(t, mockBlockhashForSlot(uint64(tt.wantSlot)), hash)
		})
	}
}

func waitUntil(cond func() bool, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return cond()
}

// A successful height -> (blockhash, slot) derivation is immutable (CometBFT
// timestamp + finalized SOL slots never change), so a second lookup for the same
// height must be served from memory with ZERO RPC traffic.
func TestCachedConsensusBlockHashDerivesOnceForAHeight(t *testing.T) {
	client, m := newConsensusCacheClient(t, happyConsensusScenario())

	hash, slot, err := cached(client, 100)
	require.NoError(t, err)
	require.Equal(t, mockBlockhashForSlot(950), hash)
	require.Equal(t, int64(950), slot)
	firstSlots, firstTimes, firstBlocks := m.count("getSlot"), m.count("getBlockTime"), m.count("getBlock")
	require.Equal(t, 1, firstSlots)
	require.Equal(t, 1, firstBlocks)
	require.Greater(t, firstTimes, 0)

	hash2, slot2, err := cached(client, 100)
	require.NoError(t, err)
	require.Equal(t, hash, hash2)
	require.Equal(t, slot, slot2)
	require.Equal(t, firstSlots, m.count("getSlot"), "cache hit must not call getSlot")
	require.Equal(t, firstTimes, m.count("getBlockTime"), "cache hit must not probe getBlockTime")
	require.Equal(t, firstBlocks, m.count("getBlock"), "cache hit must not fetch getBlock")

	// A different height is a different key and derives afresh.
	_, _, err = cached(client, 101)
	require.NoError(t, err)
	require.Equal(t, 2, m.count("getSlot"))
}

// The derivation reads exactly one field of the chosen block. On mainnet a full
// getBlock is megabytes of transaction JSON, spent inside the ~60s blockhash
// liveness budget and then discarded, so the sign path must request only the
// blockhash: no transaction list, no rewards, finalized commitment.
func TestConsensusBlockHashFetchesBlockhashWithoutTransactions(t *testing.T) {
	client, m := newConsensusCacheClient(t, happyConsensusScenario())

	hash, _, err := cached(client, 100)
	require.NoError(t, err)
	require.Equal(t, mockBlockhashForSlot(950), hash)
	require.Equal(t, 1, m.count("getBlock"))

	cfg := m.getBlockConfig()
	require.NotNil(t, cfg)
	require.Equal(t, "none", cfg["transactionDetails"])
	require.Equal(t, false, cfg["rewards"])
	require.Equal(t, "finalized", cfg["commitment"])
}

// The empty-hash abstention ("not finalized past target yet") is node-local and
// time-varying: it must never be remembered, or a transient "wait" becomes a
// permanent skip for that height.
func TestCachedConsensusBlockHashDoesNotCacheAbstention(t *testing.T) {
	behind := happyConsensusScenario()
	behind.tip = 940 // newest finalized blockTime <= target -> abstain
	client, m := newConsensusCacheClient(t, behind)

	hash, _, err := cached(client, 100)
	require.NoError(t, err)
	require.Equal(t, "", hash)
	require.Equal(t, 1, m.count("getSlot"))

	// The node catches up: the SAME height must now derive and return the hash.
	m.setScenario(happyConsensusScenario())
	hash, slot, err := cached(client, 100)
	require.NoError(t, err)
	require.Equal(t, mockBlockhashForSlot(950), hash)
	require.Equal(t, int64(950), slot)
	require.Equal(t, 2, m.count("getSlot"), "abstention must not be served from cache")
}

// RPC errors are transient and must not poison the cache.
func TestCachedConsensusBlockHashDoesNotCacheErrors(t *testing.T) {
	client, m := newConsensusCacheClient(t, happyConsensusScenario())
	m.setFailAll(true)

	_, _, err := cached(client, 100)
	require.Error(t, err)

	m.setFailAll(false)
	hash, _, err := cached(client, 100)
	require.NoError(t, err)
	require.Equal(t, mockBlockhashForSlot(950), hash)
	require.Equal(t, 2, m.count("getSlot"), "error must not be served from cache")
}

// Concurrent callers for the same height (a second vault's outbound, or the
// keep-alive goroutine) must share ONE in-flight derivation rather than each
// walking the RPC search. getSlot is gated so every caller has time to arrive:
// without coalescing all of them block inside getSlot; with it only the leader.
func TestCachedConsensusBlockHashCoalescesConcurrentLookups(t *testing.T) {
	client, m := newConsensusCacheClient(t, happyConsensusScenario())
	gate := m.gateGetSlot()

	const callers = 8
	results := make(chan string, callers)
	for i := 0; i < callers; i++ {
		go func() {
			hash, _, err := cached(client, 100)
			if err != nil {
				results <- "err: " + err.Error()
				return
			}
			results <- hash
		}()
	}
	// Either every caller reached the RPC (no coalescing) or only the leader did
	// and the rest are parked on it; either way, release after a grace period.
	_ = waitUntil(func() bool { return m.arrivalCount() >= callers }, 300*time.Millisecond)
	close(gate)

	for i := 0; i < callers; i++ {
		require.Equal(t, mockBlockhashForSlot(950), <-results)
	}
	require.Equal(t, int32(1), m.arrivalCount(), "only one caller may reach the RPC")
	require.Equal(t, 1, m.count("getSlot"))
	require.Equal(t, 1, m.count("getBlock"))
}

// The cache must be bounded: heights only ever move forward, so entries older
// than the retention window behind the newest stored height are dropped.
func TestConsensusBlockHashCacheIsBounded(t *testing.T) {
	client := &SOLClient{}
	const extra = int64(50)
	newest := solConsensusCacheWindow + extra
	for h := int64(1); h <= newest; h++ {
		client.storeConsensusBlockHash(h, consensusAnchor{hash: mockBlockhashForSlot(uint64(h)), slot: h})
	}

	client.consensusHashMu.Lock()
	size := len(client.consensusHashes)
	client.consensusHashMu.Unlock()
	require.LessOrEqual(t, size, int(solConsensusCacheWindow)+1)

	_, ok := client.lookupConsensusBlockHash(1)
	require.False(t, ok, "oldest height must be evicted")
	e, ok := client.lookupConsensusBlockHash(newest)
	require.True(t, ok, "newest height must be retained")
	require.Equal(t, mockBlockhashForSlot(uint64(newest)), e.hash)
	require.Equal(t, newest, e.slot)
}
