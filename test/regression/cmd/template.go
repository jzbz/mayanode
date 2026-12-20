package main

import (
	"crypto/sha256"
	"fmt"
	"sync"
	"text/template"

	"github.com/mr-tron/base58"

	"gitlab.com/mayachain/mayanode/constants"
)

////////////////////////////////////////////////////////////////////////////////////////
// Templates
////////////////////////////////////////////////////////////////////////////////////////

// nativeTxIDs are scoped to the routine and contain the native txids for all sent txs
var (
	nativeTxIDs   = map[int][]string{}
	nativeTxIDsMu = sync.Mutex{}
)

// templates contain all base templates referenced in tests
var templates *template.Template

// funcMap is a map of functions that can be used in all templates and tests
var funcMap = template.FuncMap{
	"observe_txid": func(i int) string {
		return fmt.Sprintf("%064x", i) // padded 64-bit hex string
	},
	"sol_txid": func(i int) string {
		return solTxID(i, false) // 88-character Solana signature
	},
	"sol_txid_86": func(i int) string {
		return solTxID(i, true) // 86-character Solana signature
	},
	"native_txid": func(i int) string {
		// this will get double-rendered
		return fmt.Sprintf("{{ native_txid %d }}", i)
	},
	"version": func() string {
		return constants.Version
	},
	"store_version": func() uint64 {
		return constants.SWVersion.Minor
	},
	"addr_module_mayachain": func() string {
		return ModuleAddrMayachain
	},
	"addr_module_asgard": func() string {
		return ModuleAddrAsgard
	},
	"addr_module_bond": func() string {
		return ModuleAddrBond
	}, "addr_module_transfer": func() string {
		return ModuleAddrTransfer
	},
	"addr_module_reserve": func() string {
		return ModuleAddrReserve
	},
	"addr_module_fee_collector": func() string {
		return ModuleAddrFeeCollector
	},
	"addr_module_cacao_pool": func() string {
		return ModuleAddrCacaoPool
	},
	"addr_module_maya_fund": func() string {
		return ModuleAddrMayaFund
	},
	"addr_module_maya_auto_buyer": func() string {
		return ModuleAddrMayaAutoBuyer
	},
	"addr_module_pol_reserve": func() string {
		return ModuleAddrPOLReserve
	},
	"addr_module_affiliate_collector": func() string {
		return ModuleAddrAffiliateCollector
	},
}

////////////////////////////////////////////////////////////////////////////////////////
// Functions
////////////////////////////////////////////////////////////////////////////////////////

// solTxID returns a deterministic Solana transaction signature: the canonical
// base58 encoding of 64 bytes, case sensitive. The short form starts with two
// zero bytes and encodes to 86 characters, the rare length that a 64-or-88
// length check would drop; the default form encodes to 88 characters.
func solTxID(i int, short bool) string {
	a := sha256.Sum256([]byte(fmt.Sprintf("sol-txid-%d", i)))
	b := sha256.Sum256([]byte(fmt.Sprintf("sol-txid-%d-2", i)))
	sig := append(a[:], b[:]...)
	if short {
		sig[0], sig[1], sig[2] = 0, 0, 5
	} else {
		sig[0] |= 0x80
	}
	return base58.Encode(sig)
}

func init() {
	// register template names for all keys
	for k, v := range templateAddress {
		vv := v // copy
		funcMap[k] = func() string {
			return vv
		}
	}
	for k, v := range templatePubKey {
		vv := v // copy
		funcMap[k] = func() string {
			return vv
		}
	}
	for k, v := range templateConsPubKey {
		vv := v // copy
		funcMap[k] = func() string {
			return vv
		}
	}

	// parse all templates with custom functions
	templates = template.Must(
		template.New("").Funcs(funcMap).ParseGlob("templates/*.yaml"),
	)
}
