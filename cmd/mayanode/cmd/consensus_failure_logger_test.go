package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog"
	"github.com/tendermint/tendermint/libs/log"
	. "gopkg.in/check.v1"

	mayalog "gitlab.com/mayachain/mayanode/log"
)

type ConsensusFailureLoggerSuite struct{}

var _ = Suite(&ConsensusFailureLoggerSuite{})

// recordingLogger captures log calls for testing.
type recordingLogger struct {
	log.Logger
	errorCalls []string
}

func newRecordingLogger() *recordingLogger {
	return &recordingLogger{Logger: log.NewNopLogger()}
}

func (r *recordingLogger) Error(msg string, _ ...interface{}) {
	r.errorCalls = append(r.errorCalls, msg)
}

func (r *recordingLogger) With(_ ...interface{}) log.Logger {
	return r
}

// withExitRecorder replaces exitFunc for the duration of fn and returns the
// exit codes it was called with.
func withExitRecorder(fn func()) []int {
	var codes []int
	orig := exitFunc
	exitFunc = func(code int) { codes = append(codes, code) }
	defer func() { exitFunc = orig }()
	fn()
	return codes
}

func (s *ConsensusFailureLoggerSuite) TestNormalErrorsDoNotExit(c *C) {
	inner := newRecordingLogger()
	logger := NewConsensusFailureLogger(inner)

	codes := withExitRecorder(func() {
		logger.Error("some error", "key", "value")
		logger.Error("another error")
	})
	c.Assert(codes, HasLen, 0)
	c.Assert(inner.errorCalls, DeepEquals, []string{"some error", "another error"})
}

func (s *ConsensusFailureLoggerSuite) TestConsensusFailureExits(c *C) {
	inner := newRecordingLogger()
	var logger log.Logger = NewConsensusFailureLogger(inner)
	// the consensus state logger is derived via With()
	logger = logger.With("module", "consensus")

	codes := withExitRecorder(func() {
		logger.Error(consensusFailureMsg, "err", "boom")
	})
	c.Assert(codes, DeepEquals, []int{1})
	// the message is logged before exiting
	c.Assert(inner.errorCalls, DeepEquals, []string{consensusFailureMsg})
}

func (s *ConsensusFailureLoggerSuite) TestWithPreservesWrapper(c *C) {
	logger := NewConsensusFailureLogger(newRecordingLogger())
	_, ok := logger.With("module", "consensus").(ConsensusFailureLogger)
	c.Assert(ok, Equals, true)
}

// TestCallerAttribution ensures wrapping the zerolog-backed logger does not
// shift the caller field away from the actual call site.
func (s *ConsensusFailureLoggerSuite) TestCallerAttribution(c *C) {
	var buf bytes.Buffer
	zl := zerolog.New(&buf).With().CallerWithSkipFrameCount(callerSkipFrameCount).Logger()
	var logger log.Logger = NewConsensusFailureLogger(mayalog.TendermintLogWrapper{Logger: zl})

	logger.Debug("debug line")
	logger.Info("info line")
	logger.Error("error line")
	logger.With("module", "consensus").Info("info line with")
	logger.With("module", "consensus").Error("error line with")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	c.Assert(lines, HasLen, 5)
	for _, line := range lines {
		var entry struct {
			Caller string `json:"caller"`
		}
		c.Assert(json.Unmarshal([]byte(line), &entry), IsNil)
		c.Check(strings.Contains(entry.Caller, "consensus_failure_logger_test.go"), Equals, true,
			Commentf("unexpected caller %q", entry.Caller))
	}
}

// TestConsensusFailureMsgMatchesTendermint verifies that consensusFailureMsg
// matches the string literal used in Tendermint's consensus/state.go. This
// fails if a Tendermint upgrade changes the message, which would otherwise
// silently disable the wrapper.
func (s *ConsensusFailureLoggerSuite) TestConsensusFailureMsgMatchesTendermint(c *C) {
	out, err := exec.Command("go", "list", "-m", "-json", "github.com/tendermint/tendermint").Output()
	c.Assert(err, IsNil)

	var mod struct {
		Dir     string
		Replace *struct{ Dir string }
	}
	c.Assert(json.Unmarshal(out, &mod), IsNil)
	dir := mod.Dir
	if mod.Replace != nil && mod.Replace.Dir != "" {
		dir = mod.Replace.Dir
	}
	c.Assert(dir, Not(Equals), "", Commentf("tendermint module directory is empty, is the module downloaded?"))

	src, err := os.ReadFile(filepath.Join(dir, "consensus", "state.go"))
	c.Assert(err, IsNil)
	needle := `"` + consensusFailureMsg + `"`
	c.Assert(strings.Contains(string(src), needle), Equals, true,
		Commentf("tendermint consensus/state.go no longer contains %s", needle))
}
