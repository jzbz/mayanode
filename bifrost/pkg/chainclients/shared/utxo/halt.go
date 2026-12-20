package utxo

import (
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signing"
	"gitlab.com/mayachain/mayanode/common"
)

// MimirReader is the part of the MAYAChain bridge IsSigningHalted needs.
type MimirReader = signing.HaltChecker

// IsSigningHalted reports whether HALTSIGNING or HALTSIGNING<chain> is set, using
// the check of the outbound signer (signing.CheckSigningHalt): any positive value
// halts now. UTXO consolidation builds its own TxOutItem and never goes through
// that signer, so it has to check the halt itself. The caller decides what an
// error means; consolidation treats it as halted and retries next block.
func IsSigningHalted(bridge MimirReader, chain common.Chain) (bool, error) {
	halted, _, err := signing.CheckSigningHalt(bridge, chain)
	return halted, err
}
