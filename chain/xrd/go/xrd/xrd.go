package xrd

import (
	_ "github.com/radixdlt/radix-engine-toolkit-go/v2/radix_engine_toolkit_uniffi"
)

// Import the Radix engine toolkit to ensure the library is linked
func init() {
	// Force the import to be used
	_ = struct{}{}
}
