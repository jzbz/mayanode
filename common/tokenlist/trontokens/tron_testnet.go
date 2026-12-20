//go:build testnet || mocknet
// +build testnet mocknet

package trontokens

import (
	_ "embed"
)

// TRONTokenListRawV136 is the TRC20 list of network version 1.136.0 for testnet
// and mocknet builds: Nile USDT. Mocknet deploys its own TRC20 at start-up; its
// address is not known in advance, so bifrost whitelists it from configuration
// (see bifrost/pkg/chainclients/tron).
//
//go:embed tron_testnet_V136.json
var TRONTokenListRawV136 []byte
