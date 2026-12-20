package types

import (
	"errors"
	"fmt"
)

var (
	// ErrBlockScanInProgress yields after bounded local work; retry the same height
	// without classifying a responsive chain RPC as failed.
	ErrBlockScanInProgress     = fmt.Errorf("block scan has unfinished local work")
	ErrUnavailableBlock        = fmt.Errorf("block is not yet available")
	ErrFailOutputMatchCriteria = fmt.Errorf("fail to get output matching criteria")
	ErrRetryableBlockScan      = fmt.Errorf("block scan has retryable external dependency failure")
)

// IsRetryableBlockScanError reports errors that require retrying the same
// height because an external lookup prevented complete transaction
// classification. The scanner applies a bounded backoff and leaves its cursor
// unchanged so a potentially valid deposit cannot be lost.
func IsRetryableBlockScanError(err error) bool {
	return err != nil && errors.Is(err, ErrRetryableBlockScan)
}
