package solana

import (
	"encoding/json"
	"testing"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/solana/rpc"
)

// FuzzTxBlockhashFromRawTx: parsing signed bytes never panics.
func FuzzTxBlockhashFromRawTx(f *testing.F) {
	f.Add([]byte{})
	f.Add(append([]byte{1}, make([]byte, 200)...))
	f.Fuzz(func(t *testing.T, raw []byte) {
		_, _ = txBlockhashFromRawTx(raw)
		_, _ = txSigFromRawTx(raw)
	})
}

// FuzzGetTxInItem: any getTransaction result decodes into an observation or
// nil, never a panic.
func FuzzGetTxInItem(f *testing.F) {
	f.Add(`{"slot":1,"meta":{"err":null,"fee":5000},"transaction":{"signatures":["` + tTxSig + `"],"message":{"accountKeys":["` + tSender + `","` + tVault + `","` + tSystemProgram + `"],"instructions":[{"programIdIndex":2,"accounts":[0,1],"data":"` + transferData(1_000_000_000) + `"}]}}}`)
	// a vault-signed transaction with balances (canonical and vault spend paths)
	f.Add(`{"slot":1,"meta":{"err":null,"fee":5000,"preBalances":[10000000000,0,1],"postBalances":[8999995000,1000000000,1],"innerInstructions":[]},"transaction":{"signatures":["` + tTxSig + `"],"message":{"header":{"numRequiredSignatures":1,"numReadonlySignedAccounts":0,"numReadonlyUnsignedAccounts":1},"accountKeys":["` + tVault + `","` + tSender + `","` + tSystemProgram + `"],"instructions":[{"programIdIndex":2,"accounts":[0,1],"data":"` + transferData(1_000_000_000) + `"}]}}}`)
	f.Add(`{"meta":{"loadedAddresses":{"writable":[1,null],"readonly":[{}]}},"transaction":{"signatures":["x"],"message":{"instructions":[{"programIdIndex":-5,"accounts":[-1,99999]}]}}}`)
	s := newItemScanner()
	f.Fuzz(func(t *testing.T, js string) {
		var tx rpc.TransactionResult
		if json.Unmarshal([]byte(js), &tx) != nil {
			return
		}
		_ = s.getTxInItem(&tx, 1, vaults(tVault))
	})
}
