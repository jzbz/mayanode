//go:build !testnet && !mocknet
// +build !testnet,!mocknet

package trontokens

import (
	_ "embed"
)

// TRONTokenListRawV136 is the curated TRC20 list of network version 1.136.0
// (mainnet and stagenet): USDT only.
//
//go:embed tron_mainnet_V136.json
var TRONTokenListRawV136 []byte
