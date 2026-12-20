package solana

// SOLAnchorMarginSeconds: the consensus blockhash target is the keysign block
// time minus a margin read from mimir AT the keysign height (default 7 s,
// clamped to [4, 30]). Adapted from THORNode 4282a76fe (public MR !5128),
// with a height-verified mimir read.

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
)

// marginScenario aligns slot 950 with keysign time - 7 s (one slot per
// second), so a margin of m seconds anchors at slot 950 - (m - 7).
func marginScenario() solRPCScenario {
	return solRPCScenario{
		tip:       1000,
		floorSlot: 1,
		alignSlot: 950,
		target:    testConsensusBlockTimeUnix - 7,
	}
}

func marginClient(t *testing.T, sc solRPCScenario) (*SOLClient, *mockBridge) {
	bridge := newMockBridge()
	m := newMockSOLRPC(t, sc)
	return &SOLClient{bridge: bridge, rpcClient: m.client(), logger: log.Logger}, bridge
}

func TestAnchorMarginDefaultIsSevenSeconds(t *testing.T) {
	require.Equal(t, int64(7), solFinalizationMarginSeconds)

	client, bridge := marginClient(t, marginScenario())
	hash, slot, err := derive(client, 100)
	require.NoError(t, err)
	require.Equal(t, int64(950), slot, "unset mimir must anchor at keysign time - 7 s")
	require.Equal(t, mockBlockhashForSlot(950), hash)
	require.Equal(t, []int64{100}, bridge.mimirHeights)
}

// The margin comes from the state at the keysign height, never from latest.
func TestAnchorMarginReadAtKeysignHeight(t *testing.T) {
	client, bridge := marginClient(t, marginScenario())
	bridge.mimir[constants.MimirKeySOLAnchorMarginSeconds] = 20 // latest state: must be ignored
	bridge.setMimirAtHeight(100, constants.MimirKeySOLAnchorMarginSeconds, 10)

	_, slot, err := derive(client, 100)
	require.NoError(t, err)
	require.Equal(t, int64(947), slot, "margin 10 at height 100")

	_, slot, err = derive(client, 101)
	require.NoError(t, err)
	require.Equal(t, int64(950), slot, "unset at height 101: default 7")

	require.Equal(t, []int64{100, 101}, bridge.mimirHeights)
	require.Equal(t, bridge.timestampHeights, bridge.mimirHeights, "margin and block time come from the same height")
}

func TestAnchorMarginClampAndDefault(t *testing.T) {
	for _, tc := range []struct {
		mimir, margin int64
	}{
		{-1, 7},
		{0, 7},
		{-30, 7}, // unset or <= 0: default, not the floor
		{1, 4},
		{3, 4},
		{4, 4}, // floor
		{5, 5},
		{12, 12},
		{30, 30},
		{31, 30},
		{1000, 30}, // cap
	} {
		t.Run(fmt.Sprint(tc.mimir), func(t *testing.T) {
			require.Equal(t, tc.margin, clampAnchorMargin(tc.mimir))
			client, bridge := marginClient(t, marginScenario())
			bridge.setMimirAtHeight(100, constants.MimirKeySOLAnchorMarginSeconds, tc.mimir)
			hash, slot, err := derive(client, 100)
			require.NoError(t, err)
			want := 950 - (tc.margin - 7)
			require.Equal(t, want, slot)
			require.Equal(t, mockBlockhashForSlot(uint64(want)), hash)
		})
	}
}

// Parties with different RPC views and different latest mimir state derive the
// same anchor for the same keysign height.
func TestAnchorMarginSameAnchorOnEveryParty(t *testing.T) {
	views := []solRPCScenario{marginScenario(), marginScenario(), marginScenario()}
	views[1].tip, views[1].floorSlot = 1003, 600
	views[2].tip, views[2].floorSlot = 990, 200
	var anchors []consensusAnchor
	for i, sc := range views {
		client, bridge := marginClient(t, sc)
		bridge.mimir[constants.MimirKeySOLAnchorMarginSeconds] = int64(5 + i*10) // latest state differs per node
		bridge.setMimirAtHeight(100, constants.MimirKeySOLAnchorMarginSeconds, 12)
		a, err := client.consensusBlockHash(100)
		require.NoError(t, err)
		anchors = append(anchors, a)
	}
	require.Equal(t, int64(945), anchors[0].slot)
	for _, a := range anchors[1:] {
		require.Equal(t, anchors[0], a)
	}
}

// historicalMimirServer answers the mimir key query with value v and the given
// query-height header (the REST server echoes the height actually queried).
func historicalMimirServer(t *testing.T, header string, v int64) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != mayaclient.MimirEndpoint+"/key/"+constants.MimirKeySOLAnchorMarginSeconds || r.URL.Query().Get("height") == "" {
			t.Errorf("unexpected mimir query %s", r.URL)
		}
		if header != "" {
			w.Header().Set("X-Mayachain-Query-Height", header)
		}
		_, _ = fmt.Fprint(w, v)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func realBridge(t *testing.T, host string) mayaclient.MayachainBridge {
	b, err := mayaclient.NewMayachainBridge(config.BifrostClientConfiguration{ChainID: "mayachain", ChainHost: host}, &metrics.Metrics{}, nil)
	require.NoError(t, err)
	return b
}

func abstainCount(reason string) float64 {
	return testutil.ToFloat64((&metrics.Metrics{}).GetCounterVec(metrics.SolKeysignAbstain).WithLabelValues(reason))
}

// A response whose query height is not the keysign height (a node or proxy
// that ignored ?height) is an error: the outbound is kept for retry, neither
// signed nor dropped, and the abstain reason is counted.
func TestSignTxKeepsOutboundWhenMarginHeightUnverified(t *testing.T) {
	f := newSignFixture(t)
	f.client.m = &metrics.Metrics{}
	f.bridge.mimirAtHeightSrc = realBridge(t, historicalMimirServer(t, fmt.Sprint(keysignH+50), 10).URL)
	before := abstainCount("anchor_margin_mimir_error")

	signed, _, obs, err := f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.ErrorIs(t, err, errAnchorMarginUnavailable, "an error keeps the outbound (nil error drops it)")
	require.ErrorContains(t, err, "response height")
	require.Nil(t, signed)
	require.Nil(t, obs)
	require.Empty(t, f.km.heights, "nothing signed")
	require.Zero(t, f.m.count("getBlocks"), "no anchor derived without the margin")
	require.Equal(t, before+1, abstainCount("anchor_margin_mimir_error"))

	// Missing header: also kept.
	f.bridge.mimirAtHeightSrc = realBridge(t, historicalMimirServer(t, "", 10).URL)
	_, _, _, err = f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.ErrorIs(t, err, errAnchorMarginUnavailable)
	require.Empty(t, f.km.heights)

	// The retry after the bridge answers for the right height signs with that
	// height's margin (10 s: slot 947).
	f.bridge.mimirAtHeightSrc = realBridge(t, historicalMimirServer(t, fmt.Sprint(keysignH), 10).URL)
	signed, _, _, err = f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.NoError(t, err)
	require.Equal(t, []int64{keysignH}, f.km.heights)
	hash, ok := txBlockhashFromRawTx(signed)
	require.True(t, ok)
	require.Equal(t, mockBlockhashForSlot(947), hash)
}

func TestSignTxKeepsOutboundOnMarginReadError(t *testing.T) {
	f := newSignFixture(t)
	f.client.m = &metrics.Metrics{}
	f.bridge.mimirAtHeightErr = errors.New("height pruned")
	before := abstainCount("anchor_margin_mimir_error")

	signed, _, _, err := f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.ErrorIs(t, err, errAnchorMarginUnavailable)
	require.Nil(t, signed)
	require.Empty(t, f.km.heights)
	require.Equal(t, before+1, abstainCount("anchor_margin_mimir_error"))
	_, cached := f.client.lookupConsensusBlockHash(keysignH)
	require.False(t, cached, "a failed margin read is not memoized")
}
