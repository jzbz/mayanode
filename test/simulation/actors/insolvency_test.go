package actors

import (
	"testing"

	"gitlab.com/mayachain/mayanode/common"
	openapi "gitlab.com/mayachain/mayanode/openapi/gen"
	mtypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func TestNewInsolvencyActorLifecycleConfiguration(t *testing.T) {
	standard := newInsolvencyActor(common.ETHChain, false)
	if got, want := standard.solvencyDurationBlocks, int64(5); got != want {
		t.Fatalf("expected %d stable solvency blocks, got %d", want, got)
	}
	if got, want := len(standard.Ops), 8; got != want {
		t.Fatalf("expected %d operations without cadence re-arm, got %d", want, got)
	}

	representative := newInsolvencyActor(common.BTCChain, true)
	if got, want := representative.solvencyDurationBlocks, int64(5); got != want {
		t.Fatalf("expected %d stable solvency blocks, got %d", want, got)
	}
	if got, want := len(representative.Ops), 13; got != want {
		t.Fatalf("expected %d operations with cadence re-arm, got %d", want, got)
	}
}

func TestInsolvencyCadenceRearmCycleRequiresNewerHalt(t *testing.T) {
	actor := &InsolvencyActor{insolvencyCycle: 1}
	if err := actor.recordHaltHeight(100); err != nil {
		t.Fatalf("record first halt: %v", err)
	}
	result := actor.startCadenceRearmCycle(nil)
	if !result.Continue || result.Error != nil {
		t.Fatalf("start second cycle: %+v", result)
	}
	if actor.insolvencyCycle != 2 {
		t.Fatalf("expected cycle 2, got %d", actor.insolvencyCycle)
	}
	if err := actor.recordHaltHeight(100); err == nil {
		t.Fatal("expected reused first halt height to be rejected")
	}
	if err := actor.recordHaltHeight(101); err != nil {
		t.Fatalf("expected newer second halt height to pass: %v", err)
	}
}

func TestInsolvencyCadenceRearmCycleRequiresFirstHalt(t *testing.T) {
	actor := &InsolvencyActor{insolvencyCycle: 1}
	result := actor.startCadenceRearmCycle(nil)
	if result.Error == nil || !result.Finish {
		t.Fatalf("expected missing first halt to fail the scenario: %+v", result)
	}
}

func TestInsolvencyHaltDurationUsesFirstObservedHalt(t *testing.T) {
	actor := &InsolvencyActor{
		firstHaltHeight:          100,
		insolvencyDurationBlocks: 3,
	}

	tests := []struct {
		mayaHeight         int64
		refreshedMimir     int64
		expectedCompletion bool
	}{
		{mayaHeight: 100, refreshedMimir: 100, expectedCompletion: false},
		{mayaHeight: 101, refreshedMimir: 101, expectedCompletion: false},
		{mayaHeight: 102, refreshedMimir: 102, expectedCompletion: false},
		{mayaHeight: 103, refreshedMimir: 103, expectedCompletion: true},
	}

	for _, test := range tests {
		if got := actor.insolvencyHaltDurationElapsed(test.mayaHeight); got != test.expectedCompletion {
			t.Fatalf(
				"maya height %d with refreshed Mimir %d: expected completion %t, got %t",
				test.mayaHeight,
				test.refreshedMimir,
				test.expectedCompletion,
				got,
			)
		}
	}
}

func TestFindActiveVaultForChainUsesInboundVaultNotVaultOrder(t *testing.T) {
	mtypes.SetupConfigForTest()
	retiringCanonical := mtypes.GetRandomPubKey()
	activeCanonical := mtypes.GetRandomPubKey()

	retiring := testOpenAPIVault(retiringCanonical, common.EmptyPubKey, mtypes.VaultStatus_RetiringVault.String(), common.BTCChain)
	active := testOpenAPIVault(activeCanonical, common.EmptyPubKey, mtypes.VaultStatus_ActiveVault.String(), common.BTCChain)

	vault, canonical, err := findActiveVaultForChain([]openapi.Vault{retiring, active}, common.BTCChain, activeCanonical)
	if err != nil {
		t.Fatalf("find active vault: %v", err)
	}
	if !canonical.Equals(activeCanonical) {
		t.Fatalf("expected active canonical pubkey %s, got %s", activeCanonical, canonical)
	}
	if vault.Status != mtypes.VaultStatus_ActiveVault.String() {
		t.Fatalf("expected active vault, got status %s", vault.Status)
	}
}

func TestFindActiveVaultForChainMatchesEd25519Signer(t *testing.T) {
	mtypes.SetupConfigForTest()
	canonical := mtypes.GetRandomPubKey()
	eddsaSigner, err := common.NewRandomPubKeyForChain(common.ADAChain)
	if err != nil {
		t.Fatalf("create ed25519 signer: %v", err)
	}
	vault := testOpenAPIVault(canonical, eddsaSigner, mtypes.VaultStatus_ActiveVault.String(), common.ADAChain)

	selected, selectedCanonical, err := findActiveVaultForChain([]openapi.Vault{vault}, common.ADAChain, canonical)
	if err != nil {
		t.Fatalf("find active ADA vault: %v", err)
	}
	if !selectedCanonical.Equals(canonical) {
		t.Fatalf("expected canonical pubkey %s, got %s", canonical, selectedCanonical)
	}
	signer, err := vaultSigningPubKey(selected, common.ADAChain)
	if err != nil {
		t.Fatalf("get ADA signer: %v", err)
	}
	if !signer.Equals(eddsaSigner) {
		t.Fatalf("expected ed25519 signer %s, got %s", eddsaSigner, signer)
	}
}

func TestFindActiveVaultForChainRequiresMatchingChain(t *testing.T) {
	mtypes.SetupConfigForTest()
	canonical := mtypes.GetRandomPubKey()
	vault := testOpenAPIVault(canonical, common.EmptyPubKey, mtypes.VaultStatus_ActiveVault.String(), common.ETHChain)

	if _, _, err := findActiveVaultForChain([]openapi.Vault{vault}, common.BTCChain, canonical); err == nil {
		t.Fatal("expected an active vault without BTC support to be rejected")
	}
}

func TestVaultSigningPubKeyRejectsMissingEd25519Key(t *testing.T) {
	mtypes.SetupConfigForTest()
	canonical := mtypes.GetRandomPubKey()
	vault := testOpenAPIVault(canonical, common.EmptyPubKey, mtypes.VaultStatus_ActiveVault.String(), common.ADAChain)

	if _, err := vaultSigningPubKey(vault, common.ADAChain); err == nil {
		t.Fatal("expected an active ADA vault without an ed25519 signer to be rejected")
	}
}

func testOpenAPIVault(canonical, eddsaSigner common.PubKey, status string, chain common.Chain) openapi.Vault {
	canonicalString := canonical.String()
	eddsaString := eddsaSigner.String()
	return openapi.Vault{
		PubKey:      &canonicalString,
		PubKeyEddsa: &eddsaString,
		Status:      status,
		Chains:      []string{chain.String()},
	}
}
