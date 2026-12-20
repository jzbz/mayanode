//go:build !mocknet
// +build !mocknet

package tron

// allowUnlistedTokens: outside mocknet only tokens of the TRON token list can
// be whitelisted.
const allowUnlistedTokens = false
