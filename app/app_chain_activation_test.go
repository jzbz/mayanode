package app

import (
	"testing"

	"github.com/blang/semver"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/tendermint/tendermint/libs/log"
	tmproto "github.com/tendermint/tendermint/proto/tendermint/types"
	dbm "github.com/tendermint/tm-db"

	"gitlab.com/mayachain/mayanode/common"
	mayatypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func newTestApp(t *testing.T, db dbm.DB) *BASEChainApp {
	t.Helper()
	return New("chain-activation-test", log.NewNopLogger(), db, nil, true, map[int64]bool{}, t.TempDir(), 0, MakeEncodingConfig(), false)
}

// A restarted node loads the committed state but runs no BeginBlock until the
// next block. CheckTx and queries served in between must already see the
// network version of that state, or post-launch chains look inactive.
func TestRestartPublishesLoadedNetworkVersion(t *testing.T) {
	mayatypes.SetupConfigForTest()
	activation, ok := common.ChainActivationVersion(common.Chain("BSC"))
	if !ok {
		t.Fatal("BSC has no activation version")
	}
	stale := semver.MustParse("0.0.1")
	db := dbm.NewMemDB()

	// Fresh store: nothing to load, the version is left to InitGenesis.
	common.SetNetworkVersion(stale)
	first := newTestApp(t, db)
	if v, _ := common.NetworkVersion(); !v.Equals(stale) {
		t.Fatalf("fresh store published network version %s", v)
	}

	// Commit a state whose active validators run the activation version.
	ctx := sdk.NewContext(first.CommitMultiStore(), tmproto.Header{Height: 1}, false, log.NewNopLogger())
	na := mayatypes.GetRandomValidatorNode(mayatypes.NodeStatus_Active)
	na.Version = activation.String()
	if err := first.thorchainKeeper.SetNodeAccount(ctx, na); err != nil {
		t.Fatal(err)
	}
	committed := first.CommitMultiStore().Commit()

	// Restart: a new process has not published the version of that state yet.
	common.SetNetworkVersion(stale)
	if common.Chain("BSC").IsActivated() {
		t.Fatal("BSC active before the restart loaded the state")
	}
	restarted := newTestApp(t, db)
	if restarted.LastCommitID().Version != committed.Version {
		t.Fatalf("loaded height %d, want %d", restarted.LastCommitID().Version, committed.Version)
	}
	v, ok := common.NetworkVersion()
	if !ok || !v.Equals(activation) {
		t.Fatalf("network version after restart = %s (set %v), want %s", v, ok, activation)
	}
	if !common.Chain("BSC").IsActivated() {
		t.Fatal("BSC inactive after a restart on an activated network")
	}
}
