package tron

import (
	"bytes"
	"crypto/ecdsa"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/blang/semver"
	ecrypto "github.com/ethereum/go-ethereum/crypto"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	sharedtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/types"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	tssMessages "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	ttypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func fundVault(f *fakeTron, vault testKey, sun int64) {
	f.set(func(f *fakeTron) {
		f.accounts[vault.addr] = `{"address":"` + vault.addr + `","balance":` + big.NewInt(sun).String() + `}`
	})
}

func decodeSigned(t *testing.T, signed []byte) ([]byte, rawTx, []byte) {
	t.Helper()
	raw, tx, sig, err := decodeSignedTx(signed)
	if err != nil {
		t.Fatal(err)
	}
	return raw, tx, sig
}

func TestSignTRXOutbound(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	c := newTestClient(t, srv, bridge, vault, nil)
	item := trxOutbound(vault, user.addr)

	signed, cp, obs, err := c.SignTx(item, item.Height)
	if err != nil || signed == nil || cp != nil {
		t.Fatalf("sign: %v", err)
	}
	raw, tx, sig := decodeSigned(t, signed)
	ref, _ := refBlockHeight(bridge.agreed)
	var hb [8]byte
	binary.BigEndian.PutUint64(hb[:], uint64(ref))
	id, _ := hex.DecodeString(blockID(ref))
	switch {
	case tx.Transfer == nil || !bytes.Equal(tx.Transfer.Owner, vault.raw) || !bytes.Equal(tx.Transfer.To, user.raw):
		t.Fatal("wrong parties")
	case tx.Transfer.Amount != 25_000_000:
		t.Fatalf("amount %d sun", tx.Transfer.Amount)
	case string(tx.Data) != item.Memo || tx.FeeLimit != 0:
		t.Fatal("memo / fee limit")
	case tx.Timestamp != bridge.blockTime.UnixMilli() || tx.Expiration != tx.Timestamp+tronTxValidity.Milliseconds():
		t.Fatal("timestamp / expiration not derived from the MAYAChain block time")
	case !bytes.Equal(tx.RefBlockBytes, hb[6:8]) || !bytes.Equal(tx.RefBlockHash, id[8:16]):
		t.Fatal("reference block not taken from the agreed height")
	}
	pub, err := ecrypto.SigToPub(txID(raw), sig)
	if err != nil || !bytes.Equal(ecrypto.PubkeyToAddress(*pub).Bytes(), vault.raw[1:]) {
		t.Fatal("signature does not recover to the vault")
	}
	if obs == nil || obs.Tx != hex.EncodeToString(txID(raw)) || obs.To != user.addr || obs.Sender != vault.addr ||
		!obs.Coins[0].Amount.Equal(cosmos.NewUint(25*common.One)) || obs.Memo != item.Memo || obs.BlockHeight != srv.headNum {
		t.Fatalf("bad self-observation %+v", obs)
	}

	got, err := c.BroadcastTx(item, signed)
	if err != nil || got != hex.EncodeToString(txID(raw)) {
		t.Fatalf("broadcast: %s %v", got, err)
	}
	if len(srv.broadcastTxs) != 1 || srv.broadcastTxs[0] != hex.EncodeToString(signed) {
		t.Fatal("broadcasthex did not carry the signed bytes")
	}
	expiry, err := c.signerCache.GetSignedExpiry(item.CacheHash())
	if err != nil || expiry == nil || int64(*expiry) != (tx.Expiration+999)/1000 {
		t.Fatalf("expiry not recorded: %v", err)
	}
	// the same outbound is not signed again while its transaction can land
	signed, _, _, err = c.SignTx(item, item.Height)
	if err != nil || signed != nil {
		t.Fatalf("re-signed a live attempt: %v", err)
	}
}

func TestSignUSDTOutbound(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	fundVault(srv, vault, 1_000_000_000)
	var dryRunOwner string
	srv.set(func(f *fakeTron) {
		base := f.constant
		f.constant = func(req map[string]any) string {
			if req["function_selector"] == "transfer(address,uint256)" {
				dryRunOwner, _ = req["owner_address"].(string)
			}
			return base(req)
		}
	})
	c := newTestClient(t, srv, bridge, vault, nil)
	item := usdtOutbound(vault, user.addr)

	signed, _, obs, err := c.SignTx(item, item.Height)
	if err != nil || signed == nil {
		t.Fatalf("sign: %v", err)
	}
	_, tx, _ := decodeSigned(t, signed)
	usdtRaw, _ := common.DecodeTRONAddress(usdtAddr)
	want, _ := trc20TransferData(user.raw, big.NewInt(1_234_500))
	switch {
	case tx.Trigger == nil || !bytes.Equal(tx.Trigger.Owner, vault.raw) || !bytes.Equal(tx.Trigger.Contract, usdtRaw):
		t.Fatal("wrong call")
	case !bytes.Equal(tx.Trigger.Data, want):
		t.Fatal("wrong calldata")
	case tx.FeeLimit != 30_000_000: // MaxGas 30 TRX x1, in sun
		t.Fatalf("fee limit %d", tx.FeeLimit)
	case dryRunOwner != vault.addr:
		t.Fatal("no dry-run from the vault")
	}
	if !obs.Coins[0].Asset.Equals(usdtAsset()) || !obs.Coins[0].Amount.Equal(cosmos.NewUint(123_450_000)) {
		t.Fatalf("bad observation coin %s", obs.Coins[0])
	}
}

// TestSignDeterministicAcrossNodes: nodes with different scanner state, heads
// and clocks build identical bytes for the same outbound; a node without the
// reference block errors instead of signing something else.
func TestSignDeterministicAcrossNodes(t *testing.T) {
	vault, user := newTestKey(t), newTestKey(t)
	bridge := newFakeBridge()
	var outs [][]byte
	for i, head := range []int64{2000, 2600} {
		srv := newFakeTron(t)
		srv.set(func(f *fakeTron) { f.headNum = head; f.headTs += int64(i) * 45_000 })
		prime(srv, bridge)
		fundVault(srv, vault, 1_000_000_000)
		c := newTestClient(t, srv, bridge, vault, nil)
		for _, item := range []stypes.TxOutItem{trxOutbound(vault, user.addr), usdtOutbound(vault, user.addr)} {
			signed, _, _, err := c.SignTx(item, item.Height)
			if err != nil || signed == nil {
				t.Fatalf("node %d: %v", i, err)
			}
			outs = append(outs, signed)
		}
	}
	if !bytes.Equal(outs[0], outs[2]) || !bytes.Equal(outs[1], outs[3]) {
		t.Fatal("nodes built different transactions")
	}

	lagging := newFakeTron(t) // reference block not solidified on this node
	c := newTestClient(t, lagging, bridge, vault, nil)
	item := trxOutbound(vault, user.addr)
	signed, _, _, err := c.SignTx(item, item.Height)
	if err == nil || signed != nil {
		t.Fatal("lagging node signed")
	}
	bridge.agreedErr = errors.New("no history")
	signed, _, _, err = c.SignTx(item, item.Height)
	if err == nil || signed != nil {
		t.Fatal("signed without an agreed height")
	}
}

// TestSignLocksPerVault: a node waiting in one vault's keysign can still sign
// for another vault (no client-wide lock across TSS); two signings of the
// same vault never run at the same time.
func TestSignLocksPerVault(t *testing.T) {
	srv, bridge, user := newFakeTron(t), newFakeBridge(), newTestKey(t)
	prime(srv, bridge)
	vaultA, vaultB := newTestKey(t), newTestKey(t)
	keys := map[string]*ecdsa.PrivateKey{vaultA.pub.String(): vaultA.priv, vaultB.pub.String(): vaultB.priv}
	inA := make(chan struct{}, 2)
	releaseA := make(chan struct{})
	ftss := &fakeTSS{sign: func(msg []byte, pk string, _ int64) ([]byte, []byte, error) {
		if pk == vaultA.pub.String() {
			inA <- struct{}{}
			select {
			case <-releaseA:
			case <-time.After(10 * time.Second):
				return nil, nil, errors.New("vault A keysign timed out")
			}
		}
		sig, err := ecrypto.Sign(msg, keys[pk])
		return sig[:64], sig[64:], err
	}}
	c := newTestClient(t, srv, bridge, vaultA, ftss)

	type result struct {
		signed []byte
		err    error
	}
	sign := func(item stypes.TxOutItem) chan result {
		ch := make(chan result, 1)
		go func() {
			s, _, _, err := c.SignTx(item, item.Height)
			ch <- result{s, err}
		}()
		return ch
	}
	itemA1 := trxOutbound(vaultA, user.addr)
	itemA2 := itemA1
	itemA2.Memo = "OUT:" + strings.ToUpper(txid(78))
	itemA2.InHash = common.TxID(strings.ToUpper(txid(78)))

	a1 := sign(itemA1)
	<-inA // vault A is in its keysign
	a2 := sign(itemA2)
	itemB := trxOutbound(vaultB, user.addr) // another outbound: the same one on two vaults is a conflict
	itemB.Memo = "OUT:" + strings.ToUpper(txid(79))
	itemB.InHash = common.TxID(strings.ToUpper(txid(79)))
	select {
	case r := <-sign(itemB):
		if r.err != nil || r.signed == nil {
			t.Fatalf("vault B: %v", r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("vault B's signing waited for vault A's keysign")
	}
	select {
	case <-inA:
		t.Fatal("two keysigns of the same vault at the same time")
	case <-time.After(200 * time.Millisecond):
	}
	close(releaseA)
	for i, ch := range []chan result{a1, a2} {
		if r := <-ch; r.err != nil || r.signed == nil {
			t.Fatalf("vault A signing %d: %v", i+1, r.err)
		}
	}
}

// TestSignTRXRoundsDownToWholeSun: a TRX amount that is not a whole number of
// sun is paid rounded down (MAYAChain accepts the truncated amount for a gas
// asset) instead of being refused on every attempt; the built bytes and the
// checkpoint are verified against the rounded amount.
func TestSignTRXRoundsDownToWholeSun(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	ftss := &fakeTSS{sign: func(msg []byte, _ string, _ int64) ([]byte, []byte, error) {
		return nil, nil, tss.NewKeysignError(ttypes.Blame{Round: tssMessages.KEYSIGN9, BlameNodes: []ttypes.Node{{Pubkey: "x"}}})
	}}
	c := newTestClient(t, srv, bridge, vault, ftss)
	item := trxOutbound(vault, user.addr)
	item.Coins[0].Amount = cosmos.NewUint(25*common.One + sunToMaya - 1)

	p, err := paymentFromTxOut(item, vault.raw, c.whitelist, c.feeLimitCap)
	if err != nil || p.Sun != 25_000_000 || !p.Coin.Amount.Equal(cosmos.NewUint(25*common.One)) {
		t.Fatalf("payment %+v %v", p, err)
	}
	// the first attempt fails in TSS and leaves a checkpoint of the rounded tx
	_, cp, _, err := c.SignTx(item, item.Height)
	if err == nil || len(cp) == 0 {
		t.Fatalf("expected a terminal keysign failure with a checkpoint: %v", err)
	}
	ftss.sign = func(msg []byte, _ string, _ int64) ([]byte, []byte, error) {
		sig, signErr := ecrypto.Sign(msg, vault.priv)
		return sig[:64], sig[64:], signErr
	}
	retry := item
	retry.Checkpoint = cp
	signed, _, obs, err := c.SignTx(retry, retry.Height)
	if err != nil || signed == nil {
		t.Fatalf("not signed: %v", err)
	}
	_, tx, _ := decodeSigned(t, signed)
	if tx.Transfer == nil || tx.Transfer.Amount != 25_000_000 {
		t.Fatalf("paid %+v", tx.Transfer)
	}
	if obs == nil || !obs.Coins[0].Amount.Equal(cosmos.NewUint(25*common.One)) {
		t.Fatalf("self-observation %+v", obs)
	}
}

func TestSignRefusesInvalidOutbounds(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	fundVault(srv, vault, 1_000_000_000)
	c := newTestClient(t, srv, bridge, vault, nil)
	cases := map[string]func(*stypes.TxOutItem){
		"TRX below one sun": func(i *stypes.TxOutItem) { i.Coins[0].Amount = cosmos.NewUint(sunToMaya - 1) },
		"empty memo":        func(i *stypes.TxOutItem) { i.Memo = "" },
		"bad checksum":      func(i *stypes.TxOutItem) { i.ToAddress = common.Address(usdtAddr[:33] + "u") },
		"case variant": func(i *stypes.TxOutItem) {
			i.ToAddress = common.Address(strings.ToLower(user.addr[:5]) + user.addr[5:])
		},
		"hex destination": func(i *stypes.TxOutItem) { i.ToAddress = common.Address(hex.EncodeToString(user.raw)) },
		"two coins":       func(i *stypes.TxOutItem) { i.Coins = append(i.Coins, i.Coins[0]) },
		"unlisted token": func(i *stypes.TxOutItem) {
			i.Coins[0].Asset = common.Asset{Chain: common.TRONChain, Ticker: "USDC", Symbol: "USDC-TEKXITEHNZSMSE2XQRBJ4W32JEJIHUQIQR"}
		},
		"USDT below token precision": func(i *stypes.TxOutItem) {
			*i = usdtOutbound(vault, user.addr)
			i.Coins[0].Amount = cosmos.NewUint(123_450_001)
		},
		"USDT without MaxGas": func(i *stypes.TxOutItem) {
			*i = usdtOutbound(vault, user.addr)
			i.MaxGas = nil
		},
		"other chain": func(i *stypes.TxOutItem) { i.Chain = common.ETHChain },
	}
	for name, mutate := range cases {
		item := trxOutbound(vault, user.addr)
		mutate(&item)
		signed, _, _, err := c.SignTx(item, item.Height)
		if err == nil || signed != nil {
			t.Errorf("%s: signed", name)
		}
	}
	if len(srv.broadcastTxs) != 0 {
		t.Fatal("broadcast happened")
	}
}

func TestFeeLimit(t *testing.T) {
	vault, user := newTestKey(t), newTestKey(t)
	wl := testWhitelist(t)
	for _, tc := range []struct {
		maxGas uint64
		cap    int64
		want   int64
	}{
		{30 * common.One, defaultFeeLimitCapSun, 30_000_000},
		{500 * common.One, defaultFeeLimitCapSun, 200_000_000},
		{500 * common.One, 50_000_000, 50_000_000},
		{12_345_678, 0, 123_456},
	} {
		item := usdtOutbound(vault, user.addr)
		item.MaxGas = common.Gas{common.NewCoin(common.TRXAsset, cosmos.NewUint(tc.maxGas))}
		p, err := paymentFromTxOut(item, vault.raw, wl, tc.cap)
		if err != nil || p.FeeLimit != tc.want {
			t.Errorf("MaxGas %d cap %d: fee limit %d, want %d (%v)", tc.maxGas, tc.cap, p.FeeLimit, tc.want, err)
		}
	}
	item := usdtOutbound(vault, user.addr)
	item.MaxGas = common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))}
	if _, err := paymentFromTxOut(item, vault.raw, wl, 0); err == nil {
		t.Error("MaxGas in another asset accepted")
	}
}

// TestVerifyRawRejectsTampering: any field of the signed bytes that differs
// from the outbound is refused before keysign.
func TestVerifyRawRejectsTampering(t *testing.T) {
	vault, user, attacker := newTestKey(t), newTestKey(t), newTestKey(t)
	wl := testWhitelist(t)
	ref := refBlock{Height: 1930, ID: bytes.Repeat([]byte{9}, 32)}
	trx, _ := paymentFromTxOut(trxOutbound(vault, user.addr), vault.raw, wl, defaultFeeLimitCapSun)
	usdt, _ := paymentFromTxOut(usdtOutbound(vault, user.addr), vault.raw, wl, defaultFeeLimitCapSun)
	trxTx, _, err := buildRaw(trx, ref, 1_700_000_000_000)
	if err != nil || verifyRaw(trxTx, trx) != nil {
		t.Fatal(err)
	}
	usdtTx, _, err := buildRaw(usdt, ref, 1_700_000_000_000)
	if err != nil || verifyRaw(usdtTx, usdt) != nil {
		t.Fatal(err)
	}
	approve, _ := trc20TransferData(attacker.raw, new(big.Int).Lsh(big.NewInt(1), 255))
	copy(approve, []byte{0x09, 0x5e, 0xa7, 0xb3}) // approve(address,uint256)
	otherToken := append([]byte{0x41}, bytes.Repeat([]byte{3}, 20)...)

	cases := map[string]struct {
		p      payment
		tx     rawTx
		mutate func(tx *rawTx)
	}{
		"TRX recipient":       {trx, trxTx, func(tx *rawTx) { tx.Transfer.To = attacker.raw }},
		"TRX amount":          {trx, trxTx, func(tx *rawTx) { tx.Transfer.Amount++ }},
		"TRX owner":           {trx, trxTx, func(tx *rawTx) { tx.Transfer.Owner = attacker.raw }},
		"TRX fee limit":       {trx, trxTx, func(tx *rawTx) { tx.FeeLimit = 1 }},
		"memo":                {trx, trxTx, func(tx *rawTx) { tx.Data = []byte("OUT:OTHER") }},
		"validity window":     {trx, trxTx, func(tx *rawTx) { tx.Expiration += 3_600_000 }},
		"TRX as a trigger":    {trx, usdtTx, func(*rawTx) {}},
		"TRC20 as TRX":        {usdt, trxTx, func(*rawTx) {}},
		"TRC20 recipient":     {usdt, usdtTx, func(tx *rawTx) { tx.Trigger.Data, _ = trc20TransferData(attacker.raw, usdt.Value) }},
		"TRC20 amount":        {usdt, usdtTx, func(tx *rawTx) { tx.Trigger.Data, _ = trc20TransferData(user.raw, big.NewInt(1_234_501)) }},
		"TRC20 approve":       {usdt, usdtTx, func(tx *rawTx) { tx.Trigger.Data = approve }},
		"TRC20 contract":      {usdt, usdtTx, func(tx *rawTx) { tx.Trigger.Contract = otherToken }},
		"TRC20 fee limit":     {usdt, usdtTx, func(tx *rawTx) { tx.FeeLimit = usdt.FeeLimit * 3 }},
		"TRC20 extra TRX":     {usdt, usdtTx, func(tx *rawTx) { tx.Trigger.CallValue = 1 }},
		"TRC20 TRC10 token":   {usdt, usdtTx, func(tx *rawTx) { tx.Trigger.CallTokenValue, tx.Trigger.TokenID = 10, 1000001 }},
		"TRC20 trailing data": {usdt, usdtTx, func(tx *rawTx) { tx.Trigger.Data = append(append([]byte{}, tx.Trigger.Data...), 0) }},
	}
	for name, tc := range cases {
		tx := tc.tx
		if tx.Transfer != nil {
			c := *tx.Transfer
			tx.Transfer = &c
		}
		if tx.Trigger != nil {
			c := *tx.Trigger
			tx.Trigger = &c
		}
		tc.mutate(&tx)
		if err := verifyRaw(tx, tc.p); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPreSignChecks(t *testing.T) {
	vault, user := newTestKey(t), newTestKey(t)
	for name, setup := range map[string]func(f *fakeTron){
		"dry-run reverts": func(f *fakeTron) {
			f.constant = func(map[string]any) string {
				return `{"result":{"result":true},"energy_used":30000,"constant_result":[""],"transaction":{"ret":[{"ret":"FAILED"}]}}`
			}
		},
		"node refuses the call": func(f *fakeTron) {
			f.constant = func(map[string]any) string {
				return `{"result":{"result":false,"code":"CONTRACT_VALIDATE_ERROR"}}`
			}
		},
		"transfer returns false": func(f *fakeTron) {
			f.constant = func(map[string]any) string {
				return `{"result":{"result":true},"energy_used":30000,"constant_result":["0000000000000000000000000000000000000000000000000000000000000000"]}`
			}
		},
		"energy above fee limit": func(f *fakeTron) {
			f.constant = func(map[string]any) string {
				return `{"result":{"result":true},"energy_used":300001,"constant_result":["0000000000000000000000000000000000000000000000000000000000000001"]}`
			}
		},
		"vault TRX below fee limit": func(f *fakeTron) {
			f.accounts[vault.addr] = `{"balance":29999999}`
		},
	} {
		srv, bridge := newFakeTron(t), newFakeBridge()
		prime(srv, bridge)
		fundVault(srv, vault, 1_000_000_000)
		srv.set(setup)
		c := newTestClient(t, srv, bridge, vault, nil)
		item := usdtOutbound(vault, user.addr)
		signed, _, _, err := c.SignTx(item, item.Height)
		if err != nil || signed != nil {
			t.Errorf("%s: signed=%t err=%v", name, signed != nil, err)
		}
	}

	// TRX to a contract account
	srv, bridge := newFakeTron(t), newFakeBridge()
	prime(srv, bridge)
	srv.set(func(f *fakeTron) { f.accounts[user.addr] = `{"type":"Contract"}` })
	c := newTestClient(t, srv, bridge, vault, nil)
	item := trxOutbound(vault, user.addr)
	if signed, _, _, err := c.SignTx(item, item.Height); err != nil || signed != nil {
		t.Errorf("TRX to contract: signed=%t err=%v", signed != nil, err)
	}
	// RPC failure is an error (retry), not a silent skip
	srv.set(func(f *fakeTron) { f.fail["walletsolidity/getaccount"] = true })
	if _, _, _, err := c.SignTx(item, item.Height); err == nil {
		t.Error("RPC failure swallowed")
	}
}

func TestSignWindowAndActivation(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	c := newTestClient(t, srv, bridge, vault, nil)
	item := trxOutbound(vault, user.addr)

	// the MAYAChain block time is so old the transaction would expire within 2 min
	bridge.blockTime = time.UnixMilli(srv.headTs - tronTxValidity.Milliseconds() + 60_000)
	if signed, _, _, err := c.SignTx(item, item.Height); err != nil || signed != nil {
		t.Fatalf("signed an expiring window: %v", err)
	}

	bridge.blockTime = time.UnixMilli(srv.headTs)
	bridge.version = semver.MustParse("1.135.0")
	before := srv.callCount("walletsolidity/getnowblock")
	if signed, _, _, err := c.SignTx(item, item.Height); err != nil || signed != nil {
		t.Fatal("signed before activation")
	}
	if srv.callCount("walletsolidity/getnowblock") != before {
		t.Fatal("touched the node before activation")
	}
}

// TestTxValidityBelowRescheduleWindow: a rescheduled outbound (after
// SigningTransactionPeriod blocks) never overlaps a still-valid attempt.
func TestTxValidityBelowRescheduleWindow(t *testing.T) {
	period := constants.GetConstantValues(semver.MustParse("1.136.0")).GetInt64Value(constants.SigningTransactionPeriod)
	window := time.Duration(period)*constants.MayachainBlockTime - rescheduleMargin
	if tronTxValidity > window || tronTxValidity <= presignMargin+expiryMargin {
		t.Fatalf("validity %s, reschedule window %s", tronTxValidity, window)
	}
}

// TestSigningPeriodGuard: the signer refuses to sign while the live
// SigningTransactionPeriod (mimir, else the constant) leaves a reschedule
// window shorter than the TRON tx validity, and when the period cannot be
// read. It never changes the signed bytes.
func TestSigningPeriodGuard(t *testing.T) {
	// smallest period whose window covers the validity
	minPeriod := int64((tronTxValidity + rescheduleMargin + constants.MayachainBlockTime - 1) / constants.MayachainBlockTime)
	for name, tc := range map[string]struct {
		mimir    map[string]int64
		mimirErr error
		constErr error
		sign     bool
	}{
		"default constant":          {sign: true},
		"mimir unset":               {mimir: map[string]int64{"OtherMimir": 1}, sign: true},
		"mimir at the bound":        {mimir: map[string]int64{"SigningTransactionPeriod": minPeriod}, sign: true},
		"mimir below the bound":     {mimir: map[string]int64{"SigningTransactionPeriod": minPeriod - 1}},
		"mimir lowered":             {mimir: map[string]int64{"SigningTransactionPeriod": 120}},
		"mimir zero":                {mimir: map[string]int64{"SigningTransactionPeriod": 0}},
		"mimir query fails":         {mimirErr: errors.New("mayanode unreachable")},
		"constants query fails":     {constErr: errors.New("mayanode unreachable")},
		"mimir set, constants down": {mimir: map[string]int64{"SigningTransactionPeriod": 300}, constErr: errors.New("mayanode unreachable"), sign: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
			prime(srv, bridge)
			c := newTestClient(t, srv, bridge, vault, nil)
			item := trxOutbound(vault, user.addr)
			want, _, _, err := c.SignTx(item, item.Height)
			if err != nil || want == nil {
				t.Fatalf("sign with the default period: %v", err)
			}
			c = newTestClient(t, srv, bridge, vault, nil)
			bridge.mimir, bridge.mimirErr, bridge.constErr = tc.mimir, tc.mimirErr, tc.constErr
			signed, checkpoint, _, err := c.SignTx(item, item.Height)
			if !tc.sign {
				if err == nil || signed != nil || checkpoint != nil {
					t.Fatalf("signed with a period that may overlap the tx validity: %v", err)
				}
				if c.signerCache.HasSigned(item.CacheHash()) {
					t.Fatal("refused outbound recorded as signed")
				}
				return
			}
			if err != nil || !bytes.Equal(signed, want) {
				t.Fatalf("not signed, or other bytes: %v", err)
			}
		})
	}
}

func TestCheckpointRestore(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	fundVault(srv, vault, 1_000_000_000)
	terminal := true
	ftss := &fakeTSS{sign: func(msg []byte, _ string, _ int64) ([]byte, []byte, error) {
		if terminal {
			return nil, nil, tss.NewKeysignError(ttypes.Blame{Round: tssMessages.KEYSIGN9, BlameNodes: []ttypes.Node{{Pubkey: "x"}}})
		}
		sig, err := ecrypto.Sign(msg, vault.priv)
		return sig[:64], sig[64:], err
	}}
	c := newTestClient(t, srv, bridge, vault, ftss)
	item := usdtOutbound(vault, user.addr)

	signed, cp, _, err := c.SignTx(item, item.Height)
	if err == nil || signed != nil || len(cp) == 0 || bridge.keysignFail != 1 {
		t.Fatalf("terminal failure: cp=%d err=%v", len(cp), err)
	}
	if len(ftss.heights) != 1 || ftss.heights[0] != item.Height {
		t.Fatal("keysign not pinned to the outbound height")
	}
	firstRaw, _ := decodeCheckpoint(cp, item)

	// consensus inputs move on; the retry still signs exactly the checkpoint
	terminal = false
	bridge.agreed += 500
	bridge.blockTime = bridge.blockTime.Add(time.Minute)
	retry := item
	retry.Checkpoint = cp
	signed, _, _, err = c.SignTx(retry, retry.Height)
	if err != nil || signed == nil {
		t.Fatalf("retry: %v", err)
	}
	raw, _, _ := decodeSigned(t, signed)
	if !bytes.Equal(raw, firstRaw) {
		t.Fatal("retry did not sign the checkpointed bytes")
	}
	if got, _ := c.signerCache.GetTransactionHash(retry.CacheHash()); got != hex.EncodeToString(txID(raw)) {
		t.Fatalf("signed attempt not recorded: %q", got)
	}
	// the checks below are about the checkpoint, not the recorded attempt
	c.signerCache.RemoveSignedByCacheHash(retry.CacheHash())

	// a checkpoint whose bytes were changed, or that belongs to another
	// outbound, is never signed
	tampered := strings.Replace(string(cp), hex.EncodeToString(firstRaw[len(firstRaw)-4:]), "00000000", 1)
	other := usdtOutbound(vault, newTestKey(t).addr)
	for name, tc := range map[string]stypes.TxOutItem{
		"tampered raw":   func() stypes.TxOutItem { i := retry; i.Checkpoint = []byte(tampered); return i }(),
		"other outbound": func() stypes.TxOutItem { i := other; i.Checkpoint = cp; return i }(),
		"garbage":        func() stypes.TxOutItem { i := retry; i.Checkpoint = []byte(`{"version":1}x`); return i }(),
		"unknown field": func() stypes.TxOutItem {
			i := retry
			i.Checkpoint = []byte(strings.Replace(string(cp), "{", `{"x":1,`, 1))
			return i
		}(),
	} {
		if got, _, _, tcErr := c.SignTx(tc, tc.Height); tcErr == nil || got != nil {
			t.Errorf("%s: signed", name)
		}
	}
	// an expired checkpoint retires the attempt
	srv.set(func(f *fakeTron) { f.headTs += 2 * tronTxValidity.Milliseconds() })
	if _, _, _, err = c.SignTx(retry, retry.Height); !errors.Is(err, sharedtypes.ErrTxExpired) {
		t.Fatalf("expired checkpoint: %v", err)
	}
}

func TestTSSNotSelectedAndWrongKey(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	other := newTestKey(t)
	var mode string
	c := newTestClient(t, srv, bridge, vault, &fakeTSS{sign: func(msg []byte, _ string, _ int64) ([]byte, []byte, error) {
		if mode == "not selected" {
			return nil, nil, nil
		}
		sig, err := ecrypto.Sign(msg, other.priv)
		return sig[:64], sig[64:], err
	}})
	item := trxOutbound(vault, user.addr)
	mode = "not selected"
	if signed, _, _, err := c.SignTx(item, item.Height); err != nil || signed != nil {
		t.Fatal("not-selected node produced a signature or an error")
	}
	mode = "wrong key"
	if signed, _, _, err := c.SignTx(item, item.Height); err == nil || signed != nil {
		t.Fatal("signature of another key accepted")
	}
}

func TestBroadcastAndExpiryLifecycle(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	c := newTestClient(t, srv, bridge, vault, nil)
	item := trxOutbound(vault, user.addr)
	signed, _, _, err := c.SignTx(item, item.Height)
	if err != nil {
		t.Fatal(err)
	}
	raw, tx, _ := decodeSigned(t, signed)
	id := hex.EncodeToString(txID(raw))

	srv.set(func(f *fakeTron) {
		f.broadcast = func(string) string { return `{"result":false,"code":"SIGERROR","message":"6261642073696720"}` }
	})
	if _, err = c.BroadcastTx(item, signed); err == nil {
		t.Fatal("rejected broadcast reported as success")
	}
	if got, _ := c.signerCache.GetTransactionHash(item.CacheHash()); got != id {
		t.Fatalf("attempt recorded at signing lost on a failed broadcast: %q", got)
	}
	srv.set(func(f *fakeTron) {
		f.broadcast = func(string) string { return `{"result":false,"code":"DUP_TRANSACTION_ERROR"}` }
	})
	if got, dupErr := c.BroadcastTx(item, signed); dupErr != nil || got != id {
		t.Fatalf("duplicate: %v", dupErr)
	}
	if _, err = c.BroadcastTx(item, []byte{1, 2, 3}); err == nil {
		t.Fatal("garbage broadcast")
	}

	// the attempt expired and no index holds it: the broadcast retires it, but
	// "not found" does not prove it did not pay, so the rescheduled outbound
	// stays signed until the escape hatch is set
	srv.set(func(f *fakeTron) { f.headTs = tx.Expiration + expiryMargin.Milliseconds() + 1 })
	if _, err = c.BroadcastTx(item, signed); !errors.Is(err, sharedtypes.ErrTxExpired) {
		t.Fatalf("expired: %v", err)
	}
	if got, _ := c.signerCache.GetTransactionHash(item.CacheHash()); got != id {
		t.Fatalf("expired attempt no longer recorded: %q", got)
	}
	bridge.blockTime = time.UnixMilli(srv.headTs)
	rescheduled := item
	rescheduled.Height = 1300
	unknown := signerErrors("tron_attempt_unknown")
	if s, _, _, signErr := c.SignTx(rescheduled, rescheduled.Height); signErr != nil || s != nil {
		t.Fatalf("an attempt no index holds was signed again or blocks the vault: %v", signErr)
	}
	if signerErrors("tron_attempt_unknown") != unknown+1 {
		t.Fatal("an attempt no index holds was not reported")
	}
	bridge.setMimir(skipSignerCacheTRON, 1)
	again, _, _, err := c.SignTx(rescheduled, rescheduled.Height)
	if err != nil || again == nil || bytes.Equal(again, signed) {
		t.Fatalf("rescheduled outbound not re-signed under the escape hatch: %v", err)
	}

	// even under the escape hatch, not while the old transaction is on chain,
	// or its state is unknown
	_, err = c.BroadcastTx(item, again)
	if err != nil {
		t.Fatal(err)
	}
	newRaw, newTx, _ := decodeSigned(t, again)
	srv.set(func(f *fakeTron) {
		f.headTs = newTx.Expiration + expiryMargin.Milliseconds() + 2000
		f.onChain[hex.EncodeToString(txID(newRaw))] = true
	})
	if s, _, _, err := c.SignTx(rescheduled, rescheduled.Height); err != nil || s != nil {
		t.Fatal("re-signed an attempt that landed")
	}
	srv.set(func(f *fakeTron) { f.fail["walletsolidity/gettransactionbyid"] = true })
	if s, _, _, err := c.SignTx(rescheduled, rescheduled.Height); err == nil || s != nil {
		t.Fatal("re-signed without knowing whether the attempt landed")
	}
}

// TestFailedAttemptMayBeSignedAgain: an attempt that landed but failed (a
// revert, OUT_OF_ENERGY) paid nothing, so once it has expired the outbound may
// be signed again. One that paid, or whose outcome cannot be read, may not:
// a TRC20 attempt fails only when both its result and its receipt name a
// failure; a missing, empty, unknown or disagreeing result keeps it signed.
func TestFailedAttemptMayBeSignedAgain(t *testing.T) {
	usdtRaw, _ := common.DecodeTRONAddress(usdtAddr)
	for name, tc := range map[string]struct {
		ret, receipt string // no receipt when both receipt and receiptBody are empty
		receiptBody  string // full receipt answer, %[1]q is the txid
		failReceipt  bool
		resign       bool
		wantErr      bool
	}{
		"out of energy":           {ret: "OUT_OF_ENERGY", receipt: "OUT_OF_ENERGY", resign: true},
		"reverted":                {ret: "REVERT", receipt: "REVERT", resign: true},
		"transfer failed":         {ret: "TRANSFER_FAILED", receipt: "TRANSFER_FAILED", resign: true},
		"paid":                    {ret: "SUCCESS", receipt: "SUCCESS"},
		"receipt unreadable":      {ret: "SUCCESS", failReceipt: true, wantErr: true},
		"no result":               {ret: "", wantErr: true},
		"receipt reverted":        {ret: "SUCCESS", receipt: "REVERT", wantErr: true},
		"receipt succeeded":       {ret: "REVERT", receipt: "SUCCESS", wantErr: true},
		"reverted, no receipt":    {ret: "REVERT", wantErr: true},
		"reverted, empty receipt": {ret: "REVERT", receiptBody: `{"id":%[1]q,"fee":1000000,"blockNumber":2001,"result":"FAILED","receipt":{}}`, wantErr: true},
		"empty receipt":           {ret: "SUCCESS", receiptBody: `{"id":%[1]q,"fee":1000000,"blockNumber":2001,"receipt":{}}`, wantErr: true},
		"no receipt object":       {ret: "SUCCESS", receiptBody: `{"id":%[1]q,"fee":1000000,"blockNumber":2001}`, wantErr: true},
		"empty receipt result":    {ret: "SUCCESS", receiptBody: `{"id":%[1]q,"fee":1000000,"blockNumber":2001,"receipt":{"result":""}}`, wantErr: true},
		"unknown receipt result":  {ret: "SUCCESS", receipt: "SOMETHING_NEW", wantErr: true},
		"unknown result":          {ret: "SOMETHING_NEW", receipt: "SOMETHING_NEW", wantErr: true},
		"default result":          {ret: "DEFAULT", receipt: "DEFAULT", wantErr: true},
		"unclassified VM failure": {ret: "UNKNOWN", receipt: "UNKNOWN", wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
			prime(srv, bridge)
			fundVault(srv, vault, 1_000_000_000)
			c := newTestClient(t, srv, bridge, vault, nil)
			item := usdtOutbound(vault, user.addr)
			signed, _, _, err := c.SignTx(item, item.Height)
			if err != nil || signed == nil {
				t.Fatalf("sign: %v", err)
			}
			if _, err = c.BroadcastTx(item, signed); err != nil {
				t.Fatal(err)
			}
			raw, tx, _ := decodeSigned(t, signed)
			id := hex.EncodeToString(txID(raw))
			srv.set(func(f *fakeTron) {
				f.headTs = tx.Expiration + expiryMargin.Milliseconds() + 1
				f.onChainTx[id] = triggerTxJSON(id, h(vault.raw), h(usdtRaw), h(tx.Trigger.Data), item.Memo, tc.ret, 0)
				switch {
				case tc.receiptBody != "":
					f.receipts[id] = fmt.Sprintf(tc.receiptBody, id)
				case tc.receipt != "":
					f.receipts[id] = receiptJSON(id, 2001, 1_000_000, tc.receipt)
				}
				f.fail["walletsolidity/gettransactioninfobyid"] = tc.failReceipt
			})
			bridge.blockTime = time.UnixMilli(srv.headTs)
			rescheduled := item
			rescheduled.Height = 1300
			again, _, _, err := c.SignTx(rescheduled, rescheduled.Height)
			switch {
			case tc.wantErr:
				if err == nil || again != nil {
					t.Fatalf("signed again without knowing the outcome: %v", err)
				}
				if !c.signerCache.HasSigned(item.CacheHash()) {
					t.Fatal("cache cleared without a definitive failure")
				}
			case tc.resign:
				if err != nil || again == nil || bytes.Equal(again, signed) {
					t.Fatalf("failed attempt not re-signed: %v", err)
				}
			default:
				if err != nil || again != nil {
					t.Fatalf("re-signed an attempt that paid: %v", err)
				}
			}
		})
	}
}

// TestFailedTRXAttemptMayBeSignedAgain: a TRX transfer has no receipt to
// check; its result alone decides, and an unknown one keeps it signed.
func TestFailedTRXAttemptMayBeSignedAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		ret     string
		resign  bool
		wantErr bool
	}{
		"paid":           {ret: "SUCCESS"},
		"failed":         {ret: "REVERT", resign: true},
		"no result":      {ret: "", wantErr: true},
		"unknown result": {ret: "DEFAULT", wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
			prime(srv, bridge)
			c := newTestClient(t, srv, bridge, vault, nil)
			item := trxOutbound(vault, user.addr)
			signed, _, _, err := c.SignTx(item, item.Height)
			if err != nil || signed == nil {
				t.Fatalf("sign: %v", err)
			}
			if _, err = c.BroadcastTx(item, signed); err != nil {
				t.Fatal(err)
			}
			raw, tx, _ := decodeSigned(t, signed)
			id := hex.EncodeToString(txID(raw))
			srv.set(func(f *fakeTron) {
				f.headTs = tx.Expiration + expiryMargin.Milliseconds() + 1
				f.onChainTx[id] = trxTxJSON(id, h(vault.raw), h(user.raw), 25_000_000, item.Memo, tc.ret)
			})
			bridge.blockTime = time.UnixMilli(srv.headTs)
			rescheduled := item
			rescheduled.Height = 1300
			again, _, _, err := c.SignTx(rescheduled, rescheduled.Height)
			switch {
			case tc.wantErr:
				if err == nil || again != nil {
					t.Fatalf("signed again without knowing the outcome: %v", err)
				}
			case tc.resign:
				if err != nil || again == nil || bytes.Equal(again, signed) {
					t.Fatalf("failed attempt not re-signed: %v", err)
				}
			default:
				if err != nil || again != nil {
					t.Fatalf("re-signed an attempt that paid: %v", err)
				}
			}
			if n := srv.callCount("walletsolidity/gettransactioninfobyid"); n != 0 {
				t.Fatalf("TRX attempt asked for a receipt %d times", n)
			}
		})
	}
}

// TestObservedPaymentIsNotPaidAgain: the nodes of vault B record a payment of
// vault A they observe, so an outbound moved to B after A paid it is not paid
// twice. A failed attempt of A is not recorded: B may still pay the outbound.
func TestObservedPaymentIsNotPaidAgain(t *testing.T) {
	srv, bridge := newFakeTron(t), newFakeBridge()
	vaultA, vaultB, user := newTestKey(t), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	fundVault(srv, vaultA, 1_000_000_000)
	fundVault(srv, vaultB, 1_000_000_000)
	a := newTestClient(t, srv, bridge, vaultA, nil)
	item := trxOutbound(vaultA, user.addr)
	signed, _, _, err := a.SignTx(item, item.Height)
	if err != nil || signed == nil {
		t.Fatalf("sign: %v", err)
	}
	raw, _, _ := decodeSigned(t, signed)
	id := hex.EncodeToString(txID(raw))
	srv.set(func(f *fakeTron) {
		f.blocks[2001] = blockJSON(2001, f.headTs, trxTxJSON(id, h(vaultA.raw), h(user.raw), 25_000_000, item.Memo, "SUCCESS"))
		f.receipts[id] = receiptJSON(id, 2001, 0, "")
	})

	newB := func() *Client {
		b := newTestClient(t, srv, bridge, vaultB, nil)
		pkm, ok := b.scanner.pubkeyMgr.(*fakePubKeyMgr)
		if !ok {
			t.Fatal("unexpected pubkey manager")
		}
		pkm.vaults[vaultA.addr] = vaultA.pub
		return b
	}
	b := newB()
	txIn, err := b.scanner.FetchTxs(2001, 2001)
	if err != nil || len(txIn.TxArray) != 1 {
		t.Fatalf("scan: %v", err)
	}
	paid := *txIn.TxArray[0]
	paid.ObservedVaultPubKey = vaultA.pub
	moved := item
	moved.VaultPubKey = vaultB.pub

	failed := paid
	failed.Memo, failed.Coins = failedOutboundMemo(id), oneUnitTRX()
	b.OnObservedTxIn(failed, 2001)
	if s, _, _, signErr := b.SignTx(moved, moved.Height); signErr != nil || s == nil {
		t.Fatalf("a failed attempt blocked the moved outbound: %v", signErr)
	}

	b = newB()
	b.OnObservedTxIn(paid, 2001)
	if s, _, _, signErr := b.SignTx(moved, moved.Height); signErr != nil || s != nil {
		t.Fatalf("paid the moved outbound again: %v", signErr)
	}
}

// TestPaymentObservedDuringAttemptCheck: while the signer checks an expired
// failed attempt X, the observer records a payment Y of the same outbound.
// The cache no longer names X, so recovery stops and the outbound is not
// signed again.
func TestPaymentObservedDuringAttemptCheck(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	c := newTestClient(t, srv, bridge, vault, nil)
	item := trxOutbound(vault, user.addr)
	signed, _, _, err := c.SignTx(item, item.Height)
	if err != nil || signed == nil {
		t.Fatalf("sign: %v", err)
	}
	if _, err = c.BroadcastTx(item, signed); err != nil {
		t.Fatal(err)
	}
	raw, tx, _ := decodeSigned(t, signed)
	attemptX := hex.EncodeToString(txID(raw))
	paymentY := txid(88)
	observedY := stypes.TxInItem{
		Tx: paymentY, Sender: vault.addr, To: item.ToAddress.String(), Coins: item.Coins,
		Memo: item.Memo, ObservedVaultPubKey: vault.pub,
	}
	srv.set(func(f *fakeTron) {
		f.headTs = tx.Expiration + expiryMargin.Milliseconds() + 1
		f.onChainTx[attemptX] = trxTxJSON(attemptX, h(vault.raw), h(user.raw), 25_000_000, item.Memo, "REVERT")
		f.onCall = func(path, value string) {
			if path == "walletsolidity/gettransactionbyid" && value == attemptX {
				c.OnObservedTxIn(observedY, 2001)
			}
		}
	})
	bridge.blockTime = time.UnixMilli(srv.headTs)
	rescheduled := item
	rescheduled.Height = 1300
	again, _, _, err := c.SignTx(rescheduled, rescheduled.Height)
	if err != nil || again != nil {
		t.Fatalf("signed again after payment %s was observed: %v", paymentY, err)
	}
	if got, _ := c.signerCache.GetTransactionHash(item.CacheHash()); got != paymentY || !c.signerCache.HasSigned(item.CacheHash()) {
		t.Fatalf("cache lost the observed payment: %q", got)
	}
}

// TestBandwidthEstimates: the fee estimate covers the bandwidth of the
// transactions bifrost signs (raw + signature + java-tron's 64-byte result
// reservation), with outbound memos up to 80 bytes.
func TestBandwidthEstimates(t *testing.T) {
	vault, user := newTestKey(t), newTestKey(t)
	wl := testWhitelist(t)
	ref := refBlock{Height: 1 << 40, ID: bytes.Repeat([]byte{0xff}, 32)}
	for _, tc := range []struct {
		item  stypes.TxOutItem
		limit int
	}{
		{trxOutbound(vault, user.addr), bandwidthTRXBytes},
		{usdtOutbound(vault, user.addr), bandwidthTRC20Bytes},
	} {
		tc.item.Memo = strings.Repeat("M", 80)
		tc.item.Coins[0].Amount = cosmos.NewUint(1 << 62 / 100 * 100)
		tc.item.MaxGas = common.Gas{common.NewCoin(common.TRXAsset, cosmos.NewUint(1<<62))}
		p, err := paymentFromTxOut(tc.item, vault.raw, wl, 1<<62)
		if err != nil {
			t.Fatal(err)
		}
		_, raw, err := buildRaw(p, ref, 1<<45)
		if err != nil {
			t.Fatal(err)
		}
		signed, _ := encodeSignedTx(raw, make([]byte, 65))
		if used := len(signed) + 64; used > tc.limit {
			t.Errorf("bandwidth %d > estimate %d", used, tc.limit)
		}
	}
}

func TestGetAccountByAddress(t *testing.T) {
	srv, bridge, vault := newFakeTron(t), newFakeBridge(), newTestKey(t)
	c := newTestClient(t, srv, bridge, vault, nil)
	fundVault(srv, vault, 12_345_678)
	srv.set(func(f *fakeTron) {
		f.constant = func(req map[string]any) string {
			if req["function_selector"] != "balanceOf(address)" || req["owner_address"] != vault.addr {
				return `{"result":{"result":false}}`
			}
			return `{"result":{"result":true},"constant_result":["00000000000000000000000000000000000000000000000000000000000f4241"]}`
		}
	})
	acct, err := c.GetAccountByAddress(vault.addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !acct.Coins.GetCoin(common.TRXAsset).Amount.Equal(cosmos.NewUint(1_234_567_800)) ||
		!acct.Coins.GetCoin(usdtAsset()).Amount.Equal(cosmos.NewUint(100_000_100)) {
		t.Fatalf("balances %s", acct.Coins)
	}
	// a failed balance lookup is an error, never a zero balance
	srv.set(func(f *fakeTron) { f.constant = func(map[string]any) string { return `{"result":{"result":false}}` } })
	if _, err = c.GetAccountByAddress(vault.addr, nil); err == nil {
		t.Fatal("failed balanceOf returned a balance")
	}
	srv.set(func(f *fakeTron) { f.fail["walletsolidity/getaccount"] = true })
	if _, err = c.GetAccountByAddress(vault.addr, nil); err == nil {
		t.Fatal("failed getaccount returned a balance")
	}
	if _, err = c.GetAccountByAddress("TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6u", nil); err == nil {
		t.Fatal("bad address accepted")
	}
}

// TestFailedAttemptAsksTheSecondary: when the primary does not settle an
// expired attempt, the secondary API (if configured) is asked at once. Only a
// definitive failure re-signs; a definitive success keeps the attempt signed
// without error; any other secondary answer is today's error. The secondary's
// receipt must be this transaction in a block the primary holds it in. A
// definitive primary answer never asks the secondary.
func TestFailedAttemptAsksTheSecondary(t *testing.T) {
	usdtRaw, _ := common.DecodeTRONAddress(usdtAddr)
	const (
		resign  = "resign"
		keep    = "keep"    // stays signed, no error (it paid)
		stuck   = "stuck"   // stays signed, error
		primary = "primary" // decided by the primary alone
	)
	for name, tc := range map[string]struct {
		trx          bool
		noSecondary  bool
		primaryRet   string
		primaryRcpt  string // primary receipt.result, "" = empty receipt
		secondaryRet string
		secondaryRc  string // secondary receipt answer, %[1]q is the txid, %[2]d the height
		noSecTx      bool
		failPath     string
		otherBlock   bool // the primary's block at the secondary's height does not hold the tx
		want         string
	}{
		"secondary failed":           {primaryRet: "SUCCESS", secondaryRet: "REVERT", secondaryRc: `{"id":%[1]q,"fee":1000000,"blockNumber":%[2]d,"result":"FAILED","receipt":{"result":"REVERT"}}`, want: resign},
		"secondary paid":             {primaryRet: "SUCCESS", secondaryRet: "SUCCESS", secondaryRc: `{"id":%[1]q,"fee":1000000,"blockNumber":%[2]d,"receipt":{"result":"SUCCESS"}}`, want: keep},
		"secondary unclassified":     {primaryRet: "UNKNOWN", primaryRcpt: "UNKNOWN", secondaryRet: "UNKNOWN", secondaryRc: `{"id":%[1]q,"fee":1000000,"blockNumber":%[2]d,"result":"FAILED","receipt":{"result":"UNKNOWN"}}`, want: stuck},
		"secondary empty receipt":    {primaryRet: "REVERT", secondaryRet: "REVERT", secondaryRc: `{"id":%[1]q,"fee":1000000,"blockNumber":%[2]d,"result":"FAILED","receipt":{}}`, want: stuck},
		"secondary tx error":         {primaryRet: "SUCCESS", secondaryRet: "REVERT", secondaryRc: `{"id":%[1]q,"fee":1000000,"blockNumber":%[2]d,"result":"FAILED","receipt":{"result":"REVERT"}}`, failPath: "walletsolidity/gettransactionbyid", want: stuck},
		"secondary receipt error":    {primaryRet: "SUCCESS", secondaryRet: "REVERT", secondaryRc: `{"id":%[1]q,"fee":1000000,"blockNumber":%[2]d,"result":"FAILED","receipt":{"result":"REVERT"}}`, failPath: "walletsolidity/gettransactioninfobyid", want: stuck},
		"secondary tx missing":       {primaryRet: "SUCCESS", noSecTx: true, secondaryRc: `{"id":%[1]q,"fee":1000000,"blockNumber":%[2]d,"result":"FAILED","receipt":{"result":"REVERT"}}`, want: stuck},
		"secondary receipt other tx": {primaryRet: "SUCCESS", secondaryRet: "REVERT", secondaryRc: `{"id":"` + txid(9) + `","fee":1000000,"blockNumber":%[2]d,"result":"FAILED","receipt":{"result":"REVERT"}}`, want: stuck},
		"secondary height not held":  {primaryRet: "SUCCESS", secondaryRet: "REVERT", secondaryRc: `{"id":%[1]q,"fee":1000000,"blockNumber":%[2]d,"result":"FAILED","receipt":{"result":"REVERT"}}`, otherBlock: true, want: stuck},
		"no secondary":               {noSecondary: true, primaryRet: "SUCCESS", want: stuck},
		"TRX, secondary failed":      {trx: true, primaryRet: "", secondaryRet: "REVERT", secondaryRc: `{"id":%[1]q,"fee":0,"blockNumber":%[2]d}`, want: resign},
		"TRX, secondary paid":        {trx: true, primaryRet: "DEFAULT", secondaryRet: "SUCCESS", secondaryRc: `{"id":%[1]q,"fee":0,"blockNumber":%[2]d}`, want: keep},
		"TRX, secondary unknown":     {trx: true, primaryRet: "", secondaryRet: "DEFAULT", secondaryRc: `{"id":%[1]q,"fee":0,"blockNumber":%[2]d}`, want: stuck},
		"primary failed decides":     {primaryRet: "REVERT", primaryRcpt: "REVERT", secondaryRet: "SUCCESS", secondaryRc: `{"id":%[1]q,"fee":1000000,"blockNumber":%[2]d,"receipt":{"result":"SUCCESS"}}`, want: primary},
		"primary paid decides":       {primaryRet: "SUCCESS", primaryRcpt: "SUCCESS", secondaryRet: "REVERT", secondaryRc: `{"id":%[1]q,"fee":1000000,"blockNumber":%[2]d,"result":"FAILED","receipt":{"result":"REVERT"}}`, want: primary},
	} {
		t.Run(name, func(t *testing.T) {
			srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
			prime(srv, bridge)
			fundVault(srv, vault, 1_000_000_000)
			c := newTestClient(t, srv, bridge, vault, nil)
			item := usdtOutbound(vault, user.addr)
			if tc.trx {
				item = trxOutbound(vault, user.addr)
			}
			signed, _, _, err := c.SignTx(item, item.Height)
			if err != nil || signed == nil {
				t.Fatalf("sign: %v", err)
			}
			if _, err = c.BroadcastTx(item, signed); err != nil {
				t.Fatal(err)
			}
			raw, tx, _ := decodeSigned(t, signed)
			id := hex.EncodeToString(txID(raw))
			const height = 2001
			txJSON := func(ret string) string {
				if tc.trx {
					return trxTxJSON(id, h(vault.raw), h(user.raw), 25_000_000, item.Memo, ret)
				}
				return triggerTxJSON(id, h(vault.raw), h(usdtRaw), h(tx.Trigger.Data), item.Memo, ret, 0)
			}
			srv.set(func(f *fakeTron) {
				f.headTs = tx.Expiration + expiryMargin.Milliseconds() + 1
				f.onChainTx[id] = txJSON(tc.primaryRet)
				f.receipts[id] = receiptJSON(id, height, 1_000_000, tc.primaryRcpt)
				held := txJSON(tc.primaryRet)
				if tc.otherBlock {
					held = strings.Replace(held, id, txid(9), 1)
				}
				f.blocks[height] = blockJSON(height, f.headTs-60_000, held)
			})
			sec := newFakeTron(t)
			sec.set(func(f *fakeTron) {
				if !tc.noSecTx {
					f.onChainTx[id] = txJSON(tc.secondaryRet)
				}
				if tc.secondaryRc != "" {
					f.receipts[id] = fmt.Sprintf(tc.secondaryRc, id, height)
				}
				if tc.failPath != "" {
					f.fail[tc.failPath] = true
				}
			})
			if !tc.noSecondary {
				c.scanner.setSecondary(sec.URL)
			}
			bridge.blockTime = time.UnixMilli(srv.headTs)
			rescheduled := item
			rescheduled.Height = 1300
			again, _, _, err := c.SignTx(rescheduled, rescheduled.Height)
			asked := sec.callCount("walletsolidity/gettransactionbyid")
			switch tc.want {
			case resign:
				if err != nil || again == nil || bytes.Equal(again, signed) {
					t.Fatalf("failed attempt not re-signed: %v", err)
				}
			case keep:
				if err != nil || again != nil {
					t.Fatalf("re-signed an attempt that paid: %v", err)
				}
				if !c.signerCache.HasSigned(item.CacheHash()) {
					t.Fatal("cache cleared for an attempt that paid")
				}
			case stuck:
				if err == nil || again != nil {
					t.Fatalf("signed again without knowing the outcome: %v", err)
				}
				if !c.signerCache.HasSigned(item.CacheHash()) {
					t.Fatal("cache cleared without a definitive failure")
				}
				if !tc.noSecondary && asked == 0 && tc.failPath == "" {
					t.Fatal("secondary not asked")
				}
			case primary:
				if asked != 0 {
					t.Fatal("secondary asked although the primary settled the attempt")
				}
				if tc.primaryRcpt == "REVERT" && (err != nil || again == nil) {
					t.Fatalf("primary failure not re-signed: %v", err)
				}
				if tc.primaryRcpt == "SUCCESS" && (err != nil || again != nil) {
					t.Fatalf("primary payment re-signed: %v", err)
				}
			}
		})
	}
}

// expireAndReschedule moves the solidified head past the expiry of the
// attempt in signed and returns the rescheduled outbound.
func expireAndReschedule(t *testing.T, srv *fakeTron, bridge *fakeBridge, item stypes.TxOutItem, signed []byte) stypes.TxOutItem {
	t.Helper()
	_, tx, _ := decodeSigned(t, signed)
	srv.set(func(f *fakeTron) { f.headTs = tx.Expiration + expiryMargin.Milliseconds() + 1 })
	bridge.blockTime = time.UnixMilli(srv.headTs)
	rescheduled := item
	rescheduled.Height = 1300
	return rescheduled
}

// TestOwnObservedPaymentIsNotSignedAgain: this node's scanner observed its
// own attempt T paid. When the outbound is rescheduled after T expired and the
// primary's index answers "not found" for T (a lagging, load-balanced
// backend), T is not signed again: the observed payment is recorded without
// expiry, and a broadcast retried after the observation keeps that record.
func TestOwnObservedPaymentIsNotSignedAgain(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	fundVault(srv, vault, 1_000_000_000)
	c := newTestClient(t, srv, bridge, vault, nil)
	item := trxOutbound(vault, user.addr)
	signed, _, _, err := c.SignTx(item, item.Height)
	if err != nil || signed == nil {
		t.Fatalf("sign: %v", err)
	}
	if _, err = c.BroadcastTx(item, signed); err != nil {
		t.Fatal(err)
	}
	raw, _, _ := decodeSigned(t, signed)
	id := hex.EncodeToString(txID(raw))
	srv.set(func(f *fakeTron) {
		f.blocks[2001] = blockJSON(2001, f.headTs, trxTxJSON(id, h(vault.raw), h(user.raw), 25_000_000, item.Memo, "SUCCESS"))
		f.receipts[id] = receiptJSON(id, 2001, 0, "") // gettransactionbyid still answers {}
	})
	txIn, err := c.scanner.FetchTxs(2001, 2001)
	if err != nil || len(txIn.TxArray) != 1 {
		t.Fatalf("scan: %v", err)
	}
	paid := *txIn.TxArray[0]
	paid.ObservedVaultPubKey = vault.pub
	c.OnObservedTxIn(paid, 2001)
	if _, err = c.BroadcastTx(item, signed); err != nil { // a retried broadcast
		t.Fatal(err)
	}
	if exp, _ := c.signerCache.GetSignedExpiry(item.CacheHash()); exp == nil || *exp != 0 {
		t.Errorf("observed payment not recorded without expiry: %v", exp)
	}

	rescheduled := expireAndReschedule(t, srv, bridge, item, signed)
	again, _, _, err := c.SignTx(rescheduled, rescheduled.Height)
	if err != nil || again != nil {
		t.Fatalf("signed again an outbound this node observed paid: %v", err)
	}
	if got, _ := c.signerCache.GetTransactionHash(item.CacheHash()); got != id || !c.signerCache.HasSigned(item.CacheHash()) {
		t.Fatalf("cache lost the observed payment: %q", got)
	}
	if n := srv.callCount("walletsolidity/gettransactionbyid"); n != 0 {
		t.Fatalf("an observed payment was looked up %d times", n)
	}
}

// TestOwnAttemptObservedDuringAttemptCheck: the observer records this node's
// own attempt T as paid while the signer looks T up (the scanner was behind)
// and the primary answers "not found". The attempt is not cleared, even under
// the escape hatch.
func TestOwnAttemptObservedDuringAttemptCheck(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	c := newTestClient(t, srv, bridge, vault, nil)
	item := trxOutbound(vault, user.addr)
	signed, _, _, err := c.SignTx(item, item.Height)
	if err != nil || signed == nil {
		t.Fatalf("sign: %v", err)
	}
	if _, err = c.BroadcastTx(item, signed); err != nil {
		t.Fatal(err)
	}
	raw, _, _ := decodeSigned(t, signed)
	id := hex.EncodeToString(txID(raw))
	observed := stypes.TxInItem{
		Tx: id, Sender: vault.addr, To: item.ToAddress.String(), Coins: item.Coins,
		Memo: item.Memo, ObservedVaultPubKey: vault.pub,
	}
	rescheduled := expireAndReschedule(t, srv, bridge, item, signed)
	bridge.setMimir(skipSignerCacheTRON, 1)
	srv.set(func(f *fakeTron) {
		f.onCall = func(path, value string) {
			if path == "walletsolidity/gettransactionbyid" && value == id {
				c.OnObservedTxIn(observed, 2001)
			}
		}
	})
	again, _, _, err := c.SignTx(rescheduled, rescheduled.Height)
	if err != nil || again != nil {
		t.Fatalf("signed again after the attempt was observed paid: %v", err)
	}
	if got, _ := c.signerCache.GetTransactionHash(item.CacheHash()); got != id || !c.signerCache.HasSigned(item.CacheHash()) {
		t.Fatalf("cache lost the observed payment: %q", got)
	}
}

// TestAbsentAttemptAsksTheSecondary: when the primary has no expired attempt,
// the secondary API (if configured) is asked before signing again. An error
// keeps the outbound signed; an attempt the secondary holds is classified as
// the primary's block at the secondary's receipt height holds it (only a
// definitive failure signs again; a block that does not hold it keeps it
// signed). "Absent" on both, or on the primary with no secondary, is unknown:
// it stays signed unless SkipSignerCacheTRON is set, which changes nothing
// else.
func TestAbsentAttemptAsksTheSecondary(t *testing.T) {
	usdtRaw, _ := common.DecodeTRONAddress(usdtAddr)
	const (
		resign  = "resign"
		keep    = "keep"    // stays signed, no error (it paid)
		unknown = "unknown" // stays signed, skipped with tron_attempt_unknown, no error
		stuck   = "stuck"   // stays signed, error (a lookup failed)
	)
	const height = 2001
	for name, tc := range map[string]struct {
		usdt        bool
		noSecondary bool
		secTx       bool   // the secondary holds the attempt
		ret         string // result, the same on the secondary and in the primary's block
		noBlock     bool   // the primary's block at the receipt height does not hold it
		badReceipt  bool   // the secondary's receipt names another tx
		failPath    string // on the secondary
		hatch       bool   // SkipSignerCacheTRON set
		want        string
	}{
		"both absent":                {want: unknown},
		"no secondary":               {noSecondary: true, want: unknown},
		"both absent, hatch":         {hatch: true, want: resign},
		"no secondary, hatch":        {noSecondary: true, hatch: true, want: resign},
		"secondary paid, hatch":      {secTx: true, ret: "SUCCESS", hatch: true, want: keep},
		"secondary tx error, hatch":  {failPath: "walletsolidity/gettransactionbyid", hatch: true, want: stuck},
		"secondary paid":             {secTx: true, ret: "SUCCESS", want: keep},
		"secondary failed":           {secTx: true, ret: "REVERT", want: resign},
		"secondary, block not held":  {secTx: true, ret: "REVERT", noBlock: true, want: stuck},
		"secondary tx error":         {failPath: "walletsolidity/gettransactionbyid", want: stuck},
		"secondary receipt error":    {secTx: true, ret: "SUCCESS", failPath: "walletsolidity/gettransactioninfobyid", want: stuck},
		"secondary receipt other tx": {secTx: true, ret: "REVERT", badReceipt: true, want: stuck},
		"TRC20, secondary paid":      {usdt: true, secTx: true, ret: "SUCCESS", want: keep},
		"TRC20, secondary failed":    {usdt: true, secTx: true, ret: "REVERT", want: resign},
	} {
		t.Run(name, func(t *testing.T) {
			srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
			prime(srv, bridge)
			fundVault(srv, vault, 1_000_000_000)
			c := newTestClient(t, srv, bridge, vault, nil)
			item := trxOutbound(vault, user.addr)
			if tc.usdt {
				item = usdtOutbound(vault, user.addr)
			}
			signed, _, _, err := c.SignTx(item, item.Height)
			if err != nil || signed == nil {
				t.Fatalf("sign: %v", err)
			}
			if _, err = c.BroadcastTx(item, signed); err != nil {
				t.Fatal(err)
			}
			raw, tx, _ := decodeSigned(t, signed)
			id := hex.EncodeToString(txID(raw))
			txJSON := trxTxJSON(id, h(vault.raw), h(user.raw), 25_000_000, item.Memo, tc.ret)
			receipt := receiptJSON(id, height, 0, "")
			if tc.usdt {
				txJSON = triggerTxJSON(id, h(vault.raw), h(usdtRaw), h(tx.Trigger.Data), item.Memo, tc.ret, 0)
				receipt = receiptJSON(id, height, 1_000_000, tc.ret)
			}
			if tc.badReceipt {
				receipt = receiptJSON(txid(9), height, 0, "")
			}
			rescheduled := expireAndReschedule(t, srv, bridge, item, signed)
			srv.set(func(f *fakeTron) { // the primary's index has no attempt
				if tc.secTx && !tc.noBlock {
					f.blocks[height] = blockJSON(height, f.headTs-60_000, txJSON)
				}
			})
			sec := newFakeTron(t)
			sec.set(func(f *fakeTron) {
				if tc.secTx {
					f.onChainTx[id] = txJSON
					f.receipts[id] = receipt
				}
				if tc.failPath != "" {
					f.fail[tc.failPath] = true
				}
			})
			if !tc.noSecondary {
				c.scanner.setSecondary(sec.URL)
			}
			if tc.hatch {
				bridge.setMimir(skipSignerCacheTRON, 1)
			}
			unknownBefore := signerErrors("tron_attempt_unknown")
			again, _, _, err := c.SignTx(rescheduled, rescheduled.Height)
			if reported := signerErrors("tron_attempt_unknown") > unknownBefore; reported != (tc.want == unknown) {
				t.Errorf("tron_attempt_unknown reported %t", reported)
			}
			if !tc.noSecondary && sec.callCount("walletsolidity/gettransactionbyid") == 0 {
				t.Error("secondary not asked")
			}
			switch tc.want {
			case resign:
				if err != nil || again == nil || bytes.Equal(again, signed) {
					t.Fatalf("absent or failed attempt not re-signed: %v", err)
				}
			case keep:
				if err != nil || again != nil {
					t.Fatalf("re-signed an attempt the secondary holds paid: %v", err)
				}
				if !c.signerCache.HasSigned(item.CacheHash()) {
					t.Fatal("cache cleared for an attempt that paid")
				}
			case unknown:
				if err != nil || again != nil {
					t.Fatalf("an attempt no index holds was signed again or blocks the vault: %v", err)
				}
				if got, _ := c.signerCache.GetTransactionHash(item.CacheHash()); got != id {
					t.Fatalf("cache lost the unknown attempt: %q", got)
				}
			case stuck:
				if err == nil || again != nil {
					t.Fatalf("signed again without the secondary confirming the attempt is absent: %v", err)
				}
				if !c.signerCache.HasSigned(item.CacheHash()) {
					t.Fatal("cache cleared without the secondary confirming the attempt is absent")
				}
			}
		})
	}
}

// TestPaidAttemptMissingFromTheIndexIsNotSignedAgain: attempt T paid in
// solidified block 2001 and the primary's block holds it, but its transaction
// index still answers "not found" (a lagging, load-balanced backend), and
// this node's scanner has not reached block 2001, so it has not observed the
// payment. After T expired, the rescheduled outbound must not be signed
// again, with no secondary or with a secondary that lags too (THORNode !5310:
// an empty lookup is unknown).
func TestPaidAttemptMissingFromTheIndexIsNotSignedAgain(t *testing.T) {
	for name, withSecondary := range map[string]bool{"no secondary": false, "lagging secondary": true} {
		t.Run(name, func(t *testing.T) {
			srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
			prime(srv, bridge)
			fundVault(srv, vault, 1_000_000_000)
			c := newTestClient(t, srv, bridge, vault, nil)
			item := trxOutbound(vault, user.addr)
			signed, _, _, err := c.SignTx(item, item.Height)
			if err != nil || signed == nil {
				t.Fatalf("sign: %v", err)
			}
			if _, err = c.BroadcastTx(item, signed); err != nil {
				t.Fatal(err)
			}
			raw, _, _ := decodeSigned(t, signed)
			id := hex.EncodeToString(txID(raw))
			srv.set(func(f *fakeTron) {
				f.blocks[2001] = blockJSON(2001, f.headTs, trxTxJSON(id, h(vault.raw), h(user.raw), 25_000_000, item.Memo, "SUCCESS"))
				f.receipts[id] = receiptJSON(id, 2001, 0, "")
			})
			if withSecondary {
				c.scanner.setSecondary(newFakeTron(t).URL) // has not indexed T either
			}
			rescheduled := expireAndReschedule(t, srv, bridge, item, signed)
			unknown := signerErrors("tron_attempt_unknown")
			again, _, _, err := c.SignTx(rescheduled, rescheduled.Height)
			if again != nil {
				t.Fatalf("paid attempt %s missing from the index was signed again", id)
			}
			if err != nil {
				t.Fatalf("an attempt no index holds blocks the vault: %v", err)
			}
			if signerErrors("tron_attempt_unknown") != unknown+1 {
				t.Fatal("an attempt no index holds was not reported")
			}
			if got, _ := c.signerCache.GetTransactionHash(item.CacheHash()); got != id || !c.signerCache.HasSigned(item.CacheHash()) {
				t.Fatalf("cache lost the attempt: %q", got)
			}
			// the scanner catches up later and records the payment for good: the
			// outbound is no longer looked up or reported, and stays unsigned
			txIn, err := c.scanner.FetchTxs(2001, 2001)
			if err != nil || len(txIn.TxArray) != 1 || txIn.TxArray[0].Tx != id {
				t.Fatalf("scan: %v", err)
			}
			paid := *txIn.TxArray[0]
			paid.ObservedVaultPubKey = vault.pub
			c.OnObservedTxIn(paid, 2001)
			if exp, _ := c.signerCache.GetSignedExpiry(item.CacheHash()); exp == nil || *exp != 0 {
				t.Fatalf("observed payment not recorded without expiry: %v", exp)
			}
			lookups, reported := srv.callCount("walletsolidity/gettransactionbyid"), signerErrors("tron_attempt_unknown")
			if again, _, _, err = c.SignTx(rescheduled, rescheduled.Height); err != nil || again != nil {
				t.Fatalf("signed again after the payment was observed: %v", err)
			}
			if srv.callCount("walletsolidity/gettransactionbyid") != lookups || signerErrors("tron_attempt_unknown") != reported {
				t.Fatal("an observed payment was still looked up or reported as unknown")
			}
			if got, _ := c.signerCache.GetTransactionHash(item.CacheHash()); got != id {
				t.Fatalf("cache lost the observed payment: %q", got)
			}
		})
	}
}

// TestUnknownAttemptDoesNotHoldTheVault: the signer retries an outbound whose
// SignTx fails, first, before every later outbound of the same vault (one
// item per vault and chain at a time, the failed one stays first). An
// expired attempt no index holds must therefore be skipped, not returned as
// an error: otherwise the vault's later outbounds would never be signed.
func TestUnknownAttemptDoesNotHoldTheVault(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	c := newTestClient(t, srv, bridge, vault, nil)
	held := trxOutbound(vault, user.addr)
	signed, _, _, err := c.SignTx(held, held.Height)
	if err != nil || signed == nil {
		t.Fatalf("sign: %v", err)
	}
	if _, err = c.BroadcastTx(held, signed); err != nil {
		t.Fatal(err)
	}
	rescheduled := expireAndReschedule(t, srv, bridge, held, signed)
	later := trxOutbound(vault, user.addr)
	later.InHash = common.TxID(strings.ToUpper(txid(78)))
	later.Memo = "OUT:" + later.InHash.String()
	later.Height = rescheduled.Height

	// the vault's lane, as the signer runs it: the first outbound whose SignTx
	// fails is retried next round, before the ones behind it
	queue := []stypes.TxOutItem{rescheduled, later}
	var laterSigned []byte
	for round := 0; round < 3 && len(queue) > 0; round++ {
		out, _, _, signErr := c.SignTx(queue[0], queue[0].Height)
		if signErr != nil {
			continue
		}
		if queue[0].CacheHash() == later.CacheHash() {
			laterSigned = out
		}
		queue = queue[1:]
	}
	if laterSigned == nil {
		t.Fatal("an unknown attempt held the vault: its later outbound was never signed")
	}
	raw, _, _ := decodeSigned(t, signed)
	if got, _ := c.signerCache.GetTransactionHash(held.CacheHash()); got != hex.EncodeToString(txID(raw)) {
		t.Fatalf("the unknown attempt is no longer recorded: %q", got)
	}
}

// TestUnknownAttemptEscapeHatch: an expired attempt that never landed is in
// no index. It stays signed until SkipSignerCacheTRON is positive; a value of
// zero, an unset key or a mimir that cannot be read keeps it signed. The
// hatch does not release an attempt that has not expired.
func TestUnknownAttemptEscapeHatch(t *testing.T) {
	for name, tc := range map[string]struct {
		value  int64 // -1: unset
		err    error
		resign bool
	}{
		"unset":      {value: -1},
		"zero":       {value: 0},
		"unreadable": {value: 1, err: errors.New("mayanode unreachable")},
		"set":        {value: 1, resign: true},
		"set to 100": {value: 100, resign: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
			prime(srv, bridge)
			c := newTestClient(t, srv, bridge, vault, nil)
			item := trxOutbound(vault, user.addr)
			signed, _, _, err := c.SignTx(item, item.Height)
			if err != nil || signed == nil {
				t.Fatalf("sign: %v", err)
			}
			if _, err = c.BroadcastTx(item, signed); err != nil {
				t.Fatal(err)
			}
			if tc.value >= 0 {
				bridge.setMimir(skipSignerCacheTRON, tc.value)
			}
			if tc.err != nil {
				bridge.mimirKeyErr = map[string]error{skipSignerCacheTRON: tc.err}
			}
			if s, _, _, signErr := c.SignTx(item, item.Height); signErr != nil || s != nil {
				t.Fatalf("the hatch released an attempt that can still land: %v", signErr)
			}
			rescheduled := expireAndReschedule(t, srv, bridge, item, signed)
			unknown := signerErrors("tron_attempt_unknown")
			again, _, _, err := c.SignTx(rescheduled, rescheduled.Height)
			if !tc.resign {
				if err != nil || again != nil {
					t.Fatalf("attempt in no index signed again without the escape hatch, or blocks the vault: %v", err)
				}
				if signerErrors("tron_attempt_unknown") != unknown+1 {
					t.Fatal("an attempt no index holds was not reported")
				}
				if !c.signerCache.HasSigned(item.CacheHash()) {
					t.Fatal("cache cleared without the escape hatch")
				}
				return
			}
			if err != nil || again == nil || bytes.Equal(again, signed) {
				t.Fatalf("not signed again under the escape hatch: %v", err)
			}
		})
	}
}

// TestBroadcastRetryOutcomes: signed bytes the signer retries skip SignTx, so
// BroadcastTx checks them (THORNode !5310). An expired attempt in no index is
// recorded before it is retired; one that failed on chain, or a duplicate
// that failed on chain, is retired without a record. An attempt accepted
// while another one of the outbound is recorded replaces it only when the
// recorded one failed on chain; otherwise the recorded one is kept without
// expiry and the conflict is reported.
func TestBroadcastRetryOutcomes(t *testing.T) {
	const other = 77 // txid of another recorded attempt
	for name, tc := range map[string]struct {
		expired     bool
		dup         bool
		ret         string // result of this attempt on chain, "" when in no index
		recorded    bool   // another attempt is recorded
		recordedRet string // its result on chain, "" when in no index
		wantErr     error  // nil: accepted
		anyErr      bool
		wantTx      string // "self", "other" or "" (no record)
		wantForever bool   // recorded without expiry
	}{
		"expired, in no index":        {expired: true, wantErr: sharedtypes.ErrTxExpired, wantTx: "self"},
		"expired, failed on chain":    {expired: true, ret: "REVERT", wantErr: sharedtypes.ErrTxExpired},
		"expired, paid":               {expired: true, ret: "SUCCESS", wantTx: "self"},
		"duplicate, failed on chain":  {dup: true, ret: "REVERT", wantErr: sharedtypes.ErrTxExpired},
		"duplicate, not solidified":   {dup: true, wantTx: "self"},
		"duplicate, paid":             {dup: true, ret: "SUCCESS", wantTx: "self"},
		"another attempt recorded":    {recorded: true, anyErr: true, wantTx: "other", wantForever: true},
		"another attempt paid":        {recorded: true, recordedRet: "SUCCESS", anyErr: true, wantTx: "other", wantForever: true},
		"another attempt failed":      {recorded: true, recordedRet: "REVERT", wantTx: "self"},
		"expired, another recorded":   {expired: true, recorded: true, anyErr: true, wantTx: "other", wantForever: true},
		"expired, another one failed": {expired: true, recorded: true, recordedRet: "REVERT", wantErr: sharedtypes.ErrTxExpired, wantTx: "self"},
	} {
		t.Run(name, func(t *testing.T) {
			srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
			prime(srv, bridge)
			c := newTestClient(t, srv, bridge, vault, nil)
			item := trxOutbound(vault, user.addr)
			signed, _, _, err := c.SignTx(item, item.Height)
			if err != nil || signed == nil {
				t.Fatalf("sign: %v", err)
			}
			raw, tx, _ := decodeSigned(t, signed)
			id := hex.EncodeToString(txID(raw))
			hash := item.CacheHash()
			if tc.recorded {
				if err = c.signerCache.SetSignedWithExpiry(hash, item.CacheVault(common.TRONChain), txid(other), uint32(tx.Expiration/1000)); err != nil {
					t.Fatal(err)
				}
			}
			srv.set(func(f *fakeTron) {
				if tc.expired {
					f.headTs = tx.Expiration + expiryMargin.Milliseconds() + 1
				}
				if tc.dup {
					f.broadcast = func(string) string { return `{"result":false,"code":"DUP_TRANSACTION_ERROR"}` }
				}
				if tc.ret != "" {
					f.onChainTx[id] = trxTxJSON(id, h(vault.raw), h(user.raw), 25_000_000, item.Memo, tc.ret)
				}
				if tc.recordedRet != "" {
					f.onChainTx[txid(other)] = trxTxJSON(txid(other), h(vault.raw), h(user.raw), 25_000_000, item.Memo, tc.recordedRet)
				}
			})
			got, err := c.BroadcastTx(item, signed)
			switch {
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) || got != "" {
					t.Fatalf("got %q, %v; want %v", got, err, tc.wantErr)
				}
			case tc.anyErr:
				if err == nil || errors.Is(err, sharedtypes.ErrTxExpired) {
					t.Fatalf("conflicting attempt accepted silently: %q, %v", got, err)
				}
				if n := srv.callCount("wallet/broadcasthex"); n != 0 {
					t.Fatalf("conflicting attempt broadcast %d times", n)
				}
			default:
				if err != nil || got != id {
					t.Fatalf("got %q, %v", got, err)
				}
			}
			recorded, _ := c.signerCache.GetTransactionHash(hash)
			switch tc.wantTx {
			case "":
				if c.signerCache.HasSigned(hash) {
					t.Fatalf("attempt that paid nothing recorded: %q", recorded)
				}
				return
			case "self":
				if recorded != id {
					t.Fatalf("recorded %q, want this attempt", recorded)
				}
			case "other":
				if recorded != txid(other) {
					t.Fatalf("recorded %q, want the other attempt", recorded)
				}
			}
			exp, _ := c.signerCache.GetSignedExpiry(hash)
			if exp == nil || (*exp == 0) != tc.wantForever {
				t.Fatalf("expiry %v, want without expiry %t", exp, tc.wantForever)
			}
		})
	}
}

// TestAttemptRecordedWhenTheSignerDropsItsBytes: the shared signer stores the
// signed bytes of a failed broadcast and retries them, but gives up on them
// SigningTransactionPeriod - reschedule_buffer_blocks (config/default.yaml)
// blocks after the outbound height, before the attempt expires, so BroadcastTx
// never sees the attempt expire. Meanwhile another node of the keysign
// broadcast the same bytes and they paid, while this node's index lags and
// its scanner has not observed the payment. The attempt must still be known
// when MAYAChain reschedules the outbound: it is recorded when it is signed.
func TestAttemptRecordedWhenTheSignerDropsItsBytes(t *testing.T) {
	const rescheduleBufferBlocks = 150 // config/default.yaml bifrost.signer.reschedule_buffer_blocks
	period := constants.GetConstantValues(newFakeBridge().version).GetInt64Value(constants.SigningTransactionPeriod)
	if kept := time.Duration(period-rescheduleBufferBlocks) * constants.MayachainBlockTime; kept >= tronTxValidity {
		t.Fatalf("premise: the signer keeps signed bytes for %s, not less than the TRON validity %s", kept, tronTxValidity)
	}
	for name, failPath := range map[string]string{
		"broadcast fails":       "wallet/broadcasthex",
		"solidified head fails": "walletsolidity/getnowblock",
	} {
		t.Run(name, func(t *testing.T) {
			srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
			prime(srv, bridge)
			c := newTestClient(t, srv, bridge, vault, nil)
			item := trxOutbound(vault, user.addr)
			signed, _, _, err := c.SignTx(item, item.Height)
			if err != nil || signed == nil {
				t.Fatalf("sign: %v", err)
			}
			raw, _, _ := decodeSigned(t, signed)
			id := hex.EncodeToString(txID(raw))

			// the signer's broadcast retries, until it gives up on the bytes
			srv.set(func(f *fakeTron) { f.fail[failPath] = true })
			for retry := 0; retry < 3; retry++ {
				if _, err = c.BroadcastTx(item, signed); err == nil || errors.Is(err, sharedtypes.ErrTxExpired) {
					t.Fatalf("retry %d: %v", retry, err)
				}
			}
			// another node's broadcast of the same bytes paid in block 2001; the
			// primary's index does not hold it yet
			srv.set(func(f *fakeTron) {
				delete(f.fail, failPath)
				f.blocks[2001] = blockJSON(2001, f.headTs, trxTxJSON(id, h(vault.raw), h(user.raw), 25_000_000, item.Memo, "SUCCESS"))
			})
			rescheduled := expireAndReschedule(t, srv, bridge, item, signed)
			again, _, _, err := c.SignTx(rescheduled, rescheduled.Height)
			if again != nil {
				t.Fatalf("an attempt the signer dropped before its expiry was signed again: %v", err)
			}
			if got, _ := c.signerCache.GetTransactionHash(item.CacheHash()); got != id {
				t.Fatalf("attempt not recorded: %q", got)
			}
		})
	}
}

// TestPaymentObservedAfterTheHatchClearedTheAttempt: under the escape hatch an
// expired attempt A in no index is cleared and the outbound is signed again
// (B). If the scanner then observes A paid, B must not leave this node:
// neither from SignTx, when the payment is recorded while B is being signed,
// nor from BroadcastTx, when it is recorded before B is broadcast.
func TestPaymentObservedAfterTheHatchClearedTheAttempt(t *testing.T) {
	for _, when := range []string{"while signing", "before broadcast"} {
		t.Run(when, func(t *testing.T) {
			srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
			prime(srv, bridge)
			c := newTestClient(t, srv, bridge, vault, nil)
			item := trxOutbound(vault, user.addr)
			signed, _, _, err := c.SignTx(item, item.Height)
			if err != nil || signed == nil {
				t.Fatalf("sign: %v", err)
			}
			if _, err = c.BroadcastTx(item, signed); err != nil {
				t.Fatal(err)
			}
			raw, _, _ := decodeSigned(t, signed)
			paidID := hex.EncodeToString(txID(raw))
			observed := stypes.TxInItem{
				Tx: paidID, Sender: vault.addr, To: item.ToAddress.String(), Coins: item.Coins,
				Memo: item.Memo, ObservedVaultPubKey: vault.pub,
			}
			rescheduled := expireAndReschedule(t, srv, bridge, item, signed)
			bridge.setMimir(skipSignerCacheTRON, 1)
			if when == "while signing" {
				srv.set(func(f *fakeTron) {
					f.onCall = func(path, _ string) {
						if path == "walletsolidity/getaccount" { // pre-sign checks, after the attempt was cleared
							c.OnObservedTxIn(observed, 2001)
						}
					}
				})
			}
			again, _, _, err := c.SignTx(rescheduled, rescheduled.Height)
			if when == "while signing" {
				if err != nil || again != nil {
					t.Fatalf("a new attempt was released after the payment was observed: %v", err)
				}
			} else {
				if err != nil || again == nil {
					t.Fatalf("not signed again under the escape hatch: %v", err)
				}
				c.OnObservedTxIn(observed, 2001)
				broadcasts := srv.callCount("wallet/broadcasthex")
				got, broadcastErr := c.BroadcastTx(rescheduled, again)
				if !errors.Is(broadcastErr, sharedtypes.ErrTxExpired) || got != "" {
					t.Fatalf("new attempt not retired: %q, %v", got, broadcastErr)
				}
				if srv.callCount("wallet/broadcasthex") != broadcasts {
					t.Fatal("a new attempt was broadcast after the payment was observed")
				}
			}
			if got, _ := c.signerCache.GetTransactionHash(item.CacheHash()); got != paidID {
				t.Fatalf("cache lost the observed payment: %q", got)
			}
			if exp, _ := c.signerCache.GetSignedExpiry(item.CacheHash()); exp == nil || *exp != 0 {
				t.Fatalf("observed payment not kept without expiry: %v", exp)
			}
		})
	}
}

// TestObserverNotHeldByTheRecordedAttemptLookup: recordSigned looks up the
// recorded attempt of the outbound (here one that failed on chain) without
// holding cacheMu, so the observer can record a payment meanwhile. The
// payment is then kept and the new attempt is not broadcast.
func TestObserverNotHeldByTheRecordedAttemptLookup(t *testing.T) {
	const failedAttempt = 77
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	c := newTestClient(t, srv, bridge, vault, nil)
	item := trxOutbound(vault, user.addr)
	signed, _, _, err := c.SignTx(item, item.Height)
	if err != nil || signed == nil {
		t.Fatalf("sign: %v", err)
	}
	_, tx, _ := decodeSigned(t, signed)
	hash := item.CacheHash()
	if err = c.signerCache.SetSignedWithExpiry(hash, item.CacheVault(common.TRONChain), txid(failedAttempt), uint32(tx.Expiration/1000)); err != nil {
		t.Fatal(err)
	}
	paidBy := txid(88)
	observed := stypes.TxInItem{
		Tx: paidBy, Sender: vault.addr, To: item.ToAddress.String(), Coins: item.Coins,
		Memo: item.Memo, ObservedVaultPubKey: vault.pub,
	}
	recordedDuringLookup := false
	srv.set(func(f *fakeTron) {
		f.onChainTx[txid(failedAttempt)] = trxTxJSON(txid(failedAttempt), h(vault.raw), h(user.raw), 25_000_000, item.Memo, "REVERT")
		f.onCall = func(path, value string) {
			if path != "walletsolidity/gettransactionbyid" || value != txid(failedAttempt) || recordedDuringLookup {
				return
			}
			done := make(chan struct{})
			go func() {
				c.OnObservedTxIn(observed, 2001)
				close(done)
			}()
			select {
			case <-done:
				recordedDuringLookup = true
			case <-time.After(time.Second):
			}
		}
	})
	got, err := c.BroadcastTx(item, signed)
	if !recordedDuringLookup {
		t.Fatal("the observer waited for the lookup of the recorded attempt")
	}
	if !errors.Is(err, sharedtypes.ErrTxExpired) || got != "" {
		t.Fatalf("new attempt not retired after the payment was recorded: %q, %v", got, err)
	}
	if n := srv.callCount("wallet/broadcasthex"); n != 0 {
		t.Fatalf("broadcast %d times after the payment was recorded", n)
	}
	if recorded, _ := c.signerCache.GetTransactionHash(hash); recorded != paidBy {
		t.Fatalf("recorded %q, want the observed payment", recorded)
	}
	if exp, _ := c.signerCache.GetSignedExpiry(hash); exp == nil || *exp != 0 {
		t.Fatalf("observed payment not kept without expiry: %v", exp)
	}
}

// TestTerminalKeysignFailureRecordsTheAttempt: a keysign that fails in its
// terminal round may have left a full signature with other parties, so the
// attempt is recorded. A new attempt for the outbound (no checkpoint, as after
// a reschedule) is not signed while it can land; the checkpoint retry of the
// recorded attempt still is.
func TestTerminalKeysignFailureRecordsTheAttempt(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	ftss := &fakeTSS{sign: func(msg []byte, _ string, _ int64) ([]byte, []byte, error) {
		return nil, nil, tss.NewKeysignError(ttypes.Blame{Round: tssMessages.KEYSIGN9, BlameNodes: []ttypes.Node{{Pubkey: "x"}}})
	}}
	c := newTestClient(t, srv, bridge, vault, ftss)
	item := trxOutbound(vault, user.addr)

	_, cp, _, err := c.SignTx(item, item.Height)
	if err == nil || len(cp) == 0 {
		t.Fatalf("expected a terminal keysign failure with a checkpoint: %v", err)
	}
	raw, err := decodeCheckpoint(cp, item)
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := c.signerCache.GetTransactionHash(item.CacheHash())
	if err != nil || recorded != hex.EncodeToString(txID(raw)) {
		t.Fatalf("attempt not recorded at the terminal failure: %q %v", recorded, err)
	}

	ftss.sign = func(msg []byte, _ string, _ int64) ([]byte, []byte, error) {
		sig, signErr := ecrypto.Sign(msg, vault.priv)
		return sig[:64], sig[64:], signErr
	}
	// a new attempt while the recorded one can land: not signed
	signed, _, _, err := c.SignTx(item, item.Height)
	if err != nil || signed != nil {
		t.Fatalf("a second attempt was signed while the first can land: %v", err)
	}
	// the checkpoint retry signs the recorded attempt itself
	retry := item
	retry.Checkpoint = cp
	signed, _, _, err = c.SignTx(retry, retry.Height)
	if err != nil || signed == nil {
		t.Fatalf("checkpoint retry not signed: %v", err)
	}
	if signedRaw, _, _ := decodeSigned(t, signed); hex.EncodeToString(txID(signedRaw)) != recorded {
		t.Fatalf("retry signed another attempt")
	}
}
