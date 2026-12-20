//go:build mocknet
// +build mocknet

package tron

// allowUnlistedTokens lets a mocknet node whitelist the TRC20 deployed at
// mocknet start-up, whose address cannot be in the token list.
const allowUnlistedTokens = true
