package cmd

import (
	"os"

	"github.com/tendermint/tendermint/libs/log"
)

// consensusFailureMsg is the exact log message emitted by Tendermint's
// receiveRoutine when it recovers from a consensus panic.
const consensusFailureMsg = "CONSENSUS FAILURE!!!"

// callerSkipFrameCount is the zerolog caller skip for the Tendermint logger,
// including the ConsensusFailureLogger wrapper frame.
const callerSkipFrameCount = 4

// exitFunc terminates the process; overridable in tests.
var exitFunc = os.Exit

var _ log.Logger = ConsensusFailureLogger{}

// ConsensusFailureLogger wraps a Tendermint log.Logger and monitors for the
// consensus failure log message. When Tendermint's consensus receiveRoutine
// catches a panic, it logs "CONSENSUS FAILURE!!!" and returns, leaving the
// process alive but unable to participate in consensus. This wrapper detects
// that message and terminates the process so that container orchestration can
// restart the node.
type ConsensusFailureLogger struct {
	log.Logger
}

// NewConsensusFailureLogger returns a logger that exits the process when a
// Tendermint consensus failure is detected.
func NewConsensusFailureLogger(inner log.Logger) ConsensusFailureLogger {
	return ConsensusFailureLogger{Logger: inner}
}

// Debug and Info are defined explicitly (rather than promoted) so every log
// level goes through the same number of frames, keeping caller attribution
// consistent with callerSkipFrameCount.
func (l ConsensusFailureLogger) Debug(msg string, keyvals ...interface{}) {
	l.Logger.Debug(msg, keyvals...)
}

func (l ConsensusFailureLogger) Info(msg string, keyvals ...interface{}) {
	l.Logger.Info(msg, keyvals...)
}

func (l ConsensusFailureLogger) Error(msg string, keyvals ...interface{}) {
	// Always log the message first so operators see the full error.
	l.Logger.Error(msg, keyvals...)

	if msg == consensusFailureMsg {
		// The consensus goroutine is dead. Other goroutines (gRPC, API, P2P)
		// keep the process alive but the node can no longer produce or validate
		// blocks. Exit immediately so the container restarts.
		exitFunc(1)
	}
}

func (l ConsensusFailureLogger) With(keyvals ...interface{}) log.Logger {
	return NewConsensusFailureLogger(l.Logger.With(keyvals...))
}
