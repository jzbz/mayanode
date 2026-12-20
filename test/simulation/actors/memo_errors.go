package actors

import (
	"errors"
	"fmt"
)

var errMemoExceedsMaxChainMemoSize = errors.New("memo exceeds max chain memo size")

func newMemoExceedsMaxChainMemoSizeError(maxMemoLen int, memo string) error {
	return fmt.Errorf("%w %d memo: %s", errMemoExceedsMaxChainMemoSize, maxMemoLen, memo)
}

func isMemoExceedsMaxChainMemoSizeError(err error) bool {
	return errors.Is(err, errMemoExceedsMaxChainMemoSize)
}
