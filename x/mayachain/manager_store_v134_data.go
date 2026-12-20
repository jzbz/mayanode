package mayachain

// Pinned mainnet data for the v134 store migration (migrateStoreV134 in manager_store_chaosnet.go).
// Kept untagged so the mocknet unit tests in manager_store_test.go run against these exact values
// in CI; only the mainnet build applies them.

// v134RetiringVaultDASHDust lists the two mainnet RetiringVaults whose DASH ledger is
// inflated by below-dust InstantSend credits, which has kept churn stuck since the
// churn of 2026-08-13.
//
// Root cause: before 1.132.4 (MR !833) the DASH InstantSend observation path had no
// DustThreshold filter, so an attacker's 1,010-duff InstantSend txs with an empty memo
// were observed and finalised. Each one credited the vault, and the refund attempt
// failed (the coin can't cover the fee), so unrefundableCoinCleanupV123 left the coin in
// the vault with no pool credit. The bifrost DASH signer (getUtxoToSpend) never spends
// third-party UTXOs below DustThreshold (10,000 duffs), so the vault tracks more DASH
// than it can collect.
//
// A MIGRATE always moves the vault's whole tracked balance (amount + MaxGas == ledger),
// so it can never balance:
//
//	vault          ledger     spendable UTXO  credited dust      signer balance
//	…vzh5837n      3,930,504  3,925,454       5 x 1,010 = 5,050  -5,050
//	…7qsxperv      5,895,754  5,889,694       6 x 1,010 = 6,060  -6,060
//
// buildTx fails with "not enough balance to pay customer" before TSS starts, so no keysign
// failure is posted and migrateFunds simply re-queues the MIGRATE every
// FundMigrationInterval. The vault ledger minus the spendable UTXO equals exactly the
// credited dust. Credited dust txs:
//
//	…vzh5837n (XnFowESvShuAVDG8SRkDhDHh8SQAj177s5): a95c6a02, a0b22633, a9dff1c2, e17ce8f0, 705b47c3
//	…7qsxperv (XyNyhN1wH8GfC58u57Ym3q1VbCkGFjqVoz): 8d84f9c3, 7c44a1b5, 359c90f7, 7b486ccb, 2af511fc, e1fdc83e
//
// The pool is deliberately left untouched: the dust was never credited to the pool.
//
// After the deduction the next MIGRATE is issued at the spendable balance (amount =
// spendable - MaxGas), so the signer's change output is exactly zero and the migrate signs
// as a single-input tx. Once the ledger reaches zero the vaults go Inactive. Each address
// keeps 6 and 7 dust UTXOs on-chain (the deducted ones plus one per vault that was never
// credited); Inactive vaults are ignored, so that's harmless.
//
// Recurrence: 1.132.4 applies the DustThreshold filter on both observation paths (block and
// InstantSend), so no new below-dust credits are possible.
var v134RetiringVaultDASHDust = []v134DustDeduction{
	{
		PubKey:         "mayapub1addwnpepqdr9vcuywmd0vz3j0h4envk9gzxpuhheqg3j98pdjldxtt0mwj8vzh5837n",
		ExpectedBefore: 3930504,
		Dust:           5050,
	},
	{
		PubKey:         "mayapub1addwnpepqwlh5jreyq9ycrl22k5yrhevnt2ezwcctxxtq546kkcpjdct97e7qsxperv",
		ExpectedBefore: 5895754,
		Dust:           6060,
	},
}

// v134ActiveVaultDASHDust lists the two mainnet ActiveVaults that carry the same credited
// below-dust InstantSend DASH (same root cause as v134RetiringVaultDASHDust). Normal outbounds
// are unaffected, but at the next churn these vaults retire and their full-sweep MIGRATE would
// fail exactly like today's. Verified on 2026-10-01 with the outbound queue empty: vault ledger
// minus spendable UTXOs equals exactly the credited dust.
//
//	vault       credited dust (txs)                                      deduction
//	…hvpljmch   f2f5fb48, 07fc0399, 082cc53a (XhzxMmaBdEigSCyxKhQxykX5a4eECuCDcj)            3 x 1,010 = 3,030
//	…8225yt4w   2a6e51ec, a7f1693c, ed642d39, 77384ff1 (Xni2cchJh9bDFQsipmy9ANVyrYzna6PWic)  4 x 1,010 = 4,040
//
// These use deductVaultDustCoin: the vault must be Active or Retiring and hold at least the
// dust. ExpectedBefore is unused (active balances move every block).
var v134ActiveVaultDASHDust = []v134DustDeduction{
	{PubKey: "mayapub1addwnpepqdgafgd6gv8x09m9vu6fvqzkj0e0v2wj64ezs7vm5p2w5tmf0t0hvpljmch", Dust: 3030},
	{PubKey: "mayapub1addwnpepq24t2hk53nz9k5rkcs0vaqn5crc08rmznlpmgvsx670wxdd7htw8225yt4w", Dust: 4040},
}
