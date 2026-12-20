package cardano

import (
	"errors"
	"testing"

	pkgerrors "github.com/pkg/errors"
	"gitlab.com/mayachain/cardano-go"
	cardanorpc "gitlab.com/mayachain/cardano-go/rpcclient"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
)

// TestVerifyBroadcast covers the signer cache VerifyOnChainFunc: only the
// sidecar's "transaction not found" (as rpcclient returns it, wrapped) is
// absence; "not_yet_indexed" during a backfill and transport errors are ambiguous.
func TestVerifyBroadcast(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want signercache.LookupResult
	}{
		{"indexed", nil, signercache.LookupFound},
		{"not found", pkgerrors.WithStack(&cardano.RpcError{Msg: cardano.ErrTransactionNotFound.Msg}), signercache.LookupNotFound},
		{"not yet indexed", pkgerrors.WithStack(&cardano.RpcError{Msg: cardano.ErrNotYetIndexed.Msg}), signercache.LookupAmbiguous},
		{"rpc failed", pkgerrors.Wrapf(cardano.ErrRpcFailed, "rpc response code 500"), signercache.LookupAmbiguous},
		{"transport", errors.New("connection refused"), signercache.LookupAmbiguous},
	} {
		err := tc.err
		c := &Client{rpc: &mockCardanoRPC{getTransactionFn: func(string) (*cardanorpc.GetTransactionOut, error) {
			if err != nil {
				return nil, err
			}
			return &cardanorpc.GetTransactionOut{}, nil
		}}}
		if got := c.verifyBroadcast("aa"); got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
