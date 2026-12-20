package zec

import (
	"fmt"
)

// Validate reports whether n is a defined Network variant. The generated FFI
// converter writes the raw int32 discriminant without checking that it
// matches a known variant, so an out-of-range value would only fail on the
// Rust side of UniFFI where the panic message crosses the boundary. Callers
// that receive Network from untrusted or dynamically-decoded sources should
// invoke Validate before passing the value into FFI entry points such as
// BuildPtxChecked, ApplySignaturesChecked, or ComputeTxidChecked.
func (n Network) Validate() error {
	switch n {
	case NetworkMain, NetworkTest, NetworkRegtest:
		return nil
	default:
		return fmt.Errorf("invalid Network discriminant: %d", int32(n))
	}
}

// Validate reports whether b is a defined BranchId variant. See
// Network.Validate for the rationale — the same reasoning applies here.
func (b BranchId) Validate() error {
	switch b {
	case BranchIdOverwinter, BranchIdSapling, BranchIdBlossom,
		BranchIdHeartwood, BranchIdCanopy, BranchIdNu5,
		BranchIdNu6, BranchIdNu61, BranchIdNu62, BranchIdNu63:
		return nil
	default:
		return fmt.Errorf("invalid BranchId discriminant: %d", int32(b))
	}
}

// The *Checked wrappers below validate Network / BranchId arguments before
// crossing the UniFFI boundary. They live in this hand-written file so a
// future `make zec-bindings` regeneration (which does `rm -f zec.go` then
// re-emits the file from src/interface.udl) cannot silently drop the
// validation. Every production call site that previously invoked the raw
// generated wrapper should call the *Checked variant instead. See
// Bitol's review on !811 (Least Authority Issue S2 Go follow-up).

// BuildPtxChecked validates network then delegates to BuildPtx.
func BuildPtxChecked(vault []byte, ptx PartialTx, network Network) (PartialTx, error) {
	if err := network.Validate(); err != nil {
		return PartialTx{}, err
	}
	return BuildPtx(vault, ptx, network)
}

// ApplySignaturesChecked validates network then delegates to ApplySignatures.
func ApplySignaturesChecked(vault []byte, ptx PartialTx, signatures [][]byte, network Network) ([]byte, error) {
	if err := network.Validate(); err != nil {
		return nil, err
	}
	return ApplySignatures(vault, ptx, signatures, network)
}

// ComputeTxidChecked validates network then delegates to ComputeTxid.
func ComputeTxidChecked(vault []byte, ptx PartialTx, network Network) (string, error) {
	if err := network.Validate(); err != nil {
		return "", err
	}
	return ComputeTxid(vault, ptx, network)
}

// TryDecryptSaplingMemoChecked validates network then delegates to
// TryDecryptSaplingMemo.
func TryDecryptSaplingMemoChecked(txBytes, ivkBytes []byte, minedHeight uint32, network Network) (*[]byte, error) {
	if err := network.Validate(); err != nil {
		return nil, err
	}
	return TryDecryptSaplingMemo(txBytes, ivkBytes, minedHeight, network)
}

// TryDecryptOrchardMemoChecked validates network then delegates to
// TryDecryptOrchardMemo.
func TryDecryptOrchardMemoChecked(txBytes, ivkBytes []byte, minedHeight uint32, network Network) (*[]byte, error) {
	if err := network.Validate(); err != nil {
		return nil, err
	}
	return TryDecryptOrchardMemo(txBytes, ivkBytes, minedHeight, network)
}

// BuildOrchardWitnessFromBlocksChecked validates both network and
// branchIdAtAnchor before delegating.
func BuildOrchardWitnessFromBlocksChecked(mnemonic string, network Network, diversifier []byte, value uint64, rseed, rho, cmx []byte, blocksTxs [][][]byte, branchIdAtAnchor BranchId, expectedRoot *[]byte) (OrchardWitnessParts, error) {
	if err := network.Validate(); err != nil {
		return OrchardWitnessParts{}, err
	}
	if err := branchIdAtAnchor.Validate(); err != nil {
		return OrchardWitnessParts{}, err
	}
	return BuildOrchardWitnessFromBlocks(mnemonic, network, diversifier, value, rseed, rho, cmx, blocksTxs, branchIdAtAnchor, expectedRoot)
}

// BuildWitnessFromBlocksChecked validates both network and branchIdAtAnchor
// before delegating.
func BuildWitnessFromBlocksChecked(mnemonic string, network Network, diversifier []byte, value uint64, rseed []byte, zip212 bool, blocksTxs [][][]byte, branchIdAtAnchor BranchId, expectedRoot *[]byte) (WitnessParts, error) {
	if err := network.Validate(); err != nil {
		return WitnessParts{}, err
	}
	if err := branchIdAtAnchor.Validate(); err != nil {
		return WitnessParts{}, err
	}
	return BuildWitnessFromBlocks(mnemonic, network, diversifier, value, rseed, zip212, blocksTxs, branchIdAtAnchor, expectedRoot)
}
