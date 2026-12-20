package types

var (
	// SystemProgramID is the System program (native SOL transfers).
	SystemProgramID = MustPublicKeyFromString("11111111111111111111111111111111")
	// MemoProgramID is the SPL Memo program v2. Bifrost writes outbound memos
	// with it.
	MemoProgramID = MustPublicKeyFromString("MemoSq4gqABAXKb96qnH8TysNcWxMyWCqXgDLGmfcHr")
	// MemoV1ProgramID is the legacy SPL Memo program v1. Inbound memos may use
	// either version.
	MemoV1ProgramID = MustPublicKeyFromString("Memo1UhkJRfHyvLMcVucJwxXeuD728EqVDDwQDxFMNo")
)

// IsMemoProgram reports whether the base58 program id is Memo v1 or v2.
func IsMemoProgram(programID string) bool {
	return MemoProgramID.EqualsString(programID) || MemoV1ProgramID.EqualsString(programID)
}
