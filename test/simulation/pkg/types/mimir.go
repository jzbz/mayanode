package types

import (
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain"
)

const setMimirBroadcastAttempts = 5

var setMimirBroadcastDelay = constants.MayachainBlockTime + time.Second

// SetMimir broadcasts an admin Mimir transaction. Sequence retries wait longer
// than MayachainBridge's one-block HTTP cache so the next broadcast can observe
// MAYAChain's current account sequence.
func (a *Account) SetMimir(key string, value int64) (common.TxID, error) {
	accAddr, err := a.GetMayaAddress()
	if err != nil {
		return common.BlankTxID, fmt.Errorf("failed to get Maya address: %w", err)
	}
	mimir := mayachain.NewMsgMimir(key, value, accAddr)

	return setMimirWithSequenceRetry(key, func() (common.TxID, error) {
		return a.Mayachain.Broadcast(mimir)
	}, time.Sleep)
}

func setMimirWithSequenceRetry(
	key string,
	broadcast func() (common.TxID, error),
	wait func(time.Duration),
) (common.TxID, error) {
	var (
		txID    common.TxID
		lastErr error
	)
	for attempt := 1; attempt <= setMimirBroadcastAttempts; attempt++ {
		txID, lastErr = broadcast()
		if lastErr == nil {
			return txID, nil
		}
		if !isAccountSequenceMismatch(lastErr) {
			return txID, lastErr
		}
		if attempt == setMimirBroadcastAttempts {
			break
		}

		log.Warn().
			Err(lastErr).
			Str("mimir", key).
			Int("attempt", attempt).
			Int("max_attempts", setMimirBroadcastAttempts).
			Msg("Mimir sequence mismatch; retrying with refreshed sequence")
		wait(setMimirBroadcastDelay)
	}

	return txID, fmt.Errorf("failed to set %s Mimir after %d attempts: %w", key, setMimirBroadcastAttempts, lastErr)
}

func isAccountSequenceMismatch(err error) bool {
	if err == nil {
		return false
	}

	message := strings.ToLower(err.Error())
	return strings.Contains(message, "account sequence mismatch") ||
		strings.Contains(message, "incorrect account sequence") ||
		strings.Contains(message, "code:32")
}
