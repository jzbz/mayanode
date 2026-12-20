package tron

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"time"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

const (
	// tronTxValidity is expiration - timestamp of every transaction bifrost
	// builds. The timestamp is the MAYAChain block time of the outbound height,
	// so the transaction is valid for the first 20 minutes of the signing period
	// (SigningTransactionPeriod 300 blocks x 5 s = 25 min). It must stay below the
	// reschedule window so a rescheduled outbound never overlaps a still-valid
	// earlier attempt (TestTxValidityBelowRescheduleWindow). The signer checks
	// the live SigningTransactionPeriod against it before signing
	// (checkSigningPeriod).
	tronTxValidity = 20 * time.Minute
	// rescheduleMargin is the reschedule window's allowance for MAYAChain blocks
	// faster than MayachainBlockTime: the window is SigningTransactionPeriod x
	// MayachainBlockTime - rescheduleMargin, and must be >= tronTxValidity.
	rescheduleMargin = 5 * time.Minute

	// refBlockLag and refBlockRounding derive the reference block from the
	// MAYAChain-agreed TRON height H: floor((H - lag) / rounding) * rounding.
	// Every honest node computes the same height; the block is solidified on
	// every node that agreed H (TAPOS accepts the last 65536 blocks).
	refBlockLag      = 20
	refBlockRounding = 10

	// tronMayaDecimals is the precision of TRON amounts on MAYAChain (1e8);
	// TRX itself has 6 decimals (1 TRX = 1e6 sun).
	tronMayaDecimals = 8
	sunToMaya        = 100
)

var trc20TransferSelector = []byte{0xa9, 0x05, 0x9c, 0xbb} // transfer(address,uint256)

// errTokenUnverified: the outbound pays a whitelisted TRC20 whose on-chain
// metadata has not been verified yet; it is not signed until it is.
var errTokenUnverified = errors.New("TRC20 metadata not verified yet")

// payment is everything a TxOutItem determines about the TRON transaction
// that pays it. The builder encodes it; the verifier checks a decoded raw
// transaction against it.
type payment struct {
	Owner    []byte // vault, 21 bytes
	To       []byte // destination, 21 bytes
	Memo     []byte
	IsTRX    bool
	Sun      int64      // TRX amount
	Token    trc20Token // TRC20 only
	Value    *big.Int   // TRC20 amount in token units
	FeeLimit int64      // TRC20 only, sun
	Coin     common.Coin
}

// refBlock is the TAPOS reference of a transaction.
type refBlock struct {
	Height int64
	ID     []byte // 32-byte block id
}

// refBlockHeight derives the reference height from the agreed TRON height.
func refBlockHeight(agreedHeight int64) (int64, error) {
	ref := (agreedHeight - refBlockLag) / refBlockRounding * refBlockRounding
	if agreedHeight <= refBlockLag || ref <= 0 {
		return 0, fmt.Errorf("agreed TRON height %d too low for a reference block", agreedHeight)
	}
	return ref, nil
}

// trc20TransferData is the calldata of transfer(to, value).
func trc20TransferData(to []byte, value *big.Int) ([]byte, error) {
	if len(to) != tronAddressLen || value == nil || value.Sign() <= 0 || value.BitLen() > 256 {
		return nil, errors.New("invalid TRC20 transfer arguments")
	}
	data := make([]byte, 4+64)
	copy(data, trc20TransferSelector)
	copy(data[4+12:4+32], to[1:])
	value.FillBytes(data[4+32:])
	return data, nil
}

// convertDecimals converts amount between precisions. With exact set, a
// conversion that would drop a remainder is an error.
func convertDecimals(amount *big.Int, from, to int, exact bool) (*big.Int, error) {
	if amount == nil || amount.Sign() < 0 || from < 0 || to < 0 || from > 77 || to > 77 {
		return nil, errors.New("invalid decimal conversion")
	}
	out := new(big.Int).Set(amount)
	switch {
	case to > from:
		out.Mul(out, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(to-from)), nil))
	case to < from:
		div := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(from-to)), nil)
		var rem big.Int
		out.QuoRem(out, div, &rem)
		if exact && rem.Sign() != 0 {
			return nil, fmt.Errorf("amount %s not representable with %d decimals", amount, to)
		}
	}
	return out, nil
}

// mayaAmountFromToken converts a TRC20 amount to MAYAChain precision (1e8),
// truncating sub-1e-8 dust. Amounts that do not fit a cosmos.Uint are errors.
func mayaAmountFromToken(value *big.Int, decimals int) (cosmos.Uint, error) {
	amt, err := convertDecimals(value, decimals, tronMayaDecimals, false)
	if err != nil {
		return cosmos.ZeroUint(), err
	}
	if amt.BitLen() > 255 {
		return cosmos.ZeroUint(), errors.New("TRC20 amount out of range")
	}
	return cosmos.NewUintFromBigInt(amt), nil
}

// paymentFromTxOut derives the payment of a TxOutItem. It refuses anything the
// builder cannot pay: not one coin, an empty memo, an invalid destination, a
// TRX amount below one sun (a larger one is rounded down to whole sun), a
// token outside the whitelist or not exactly representable in its decimals, a
// missing MaxGas.
func paymentFromTxOut(item stypes.TxOutItem, owner []byte, wl *whitelist, feeLimitCap int64) (payment, error) {
	if !item.Chain.Equals(common.TRONChain) {
		return payment{}, fmt.Errorf("not a TRON outbound: %s", item.Chain)
	}
	if len(owner) != tronAddressLen {
		return payment{}, errors.New("invalid vault address")
	}
	if len(item.Coins) != 1 || item.Coins[0].IsEmpty() || item.Coins[0].Amount.IsZero() {
		return payment{}, errors.New("TRON outbound must carry exactly one non-zero coin")
	}
	if len(item.Memo) == 0 {
		return payment{}, errors.New("TRON outbound memo is empty")
	}
	if len(item.Memo) > constants.MaxMayaMemoSize {
		return payment{}, fmt.Errorf("TRON outbound memo too long: %d", len(item.Memo))
	}
	to, err := common.DecodeTRONAddress(item.ToAddress.String())
	if err != nil {
		return payment{}, fmt.Errorf("invalid TRON destination %q: %w", item.ToAddress, err)
	}
	coin := item.Coins[0]
	p := payment{Owner: owner, To: to, Memo: []byte(item.Memo)}

	if coin.Asset.Equals(common.TRXAsset) {
		// TRX is paid in whole sun (1e-6 TRX = 100 MAYAChain units): a
		// remainder is rounded down, as THOR does. MAYAChain matches a gas-asset
		// outbound when amount + MaxGas >= observed + gas, so the truncated
		// payment is accepted; refusing it would leave the outbound stuck.
		sun := new(big.Int).Quo(coin.Amount.BigInt(), big.NewInt(sunToMaya))
		if !sun.IsInt64() || sun.Sign() <= 0 {
			return payment{}, fmt.Errorf("TRX amount %s out of range", coin.Amount)
		}
		p.IsTRX = true
		p.Sun = sun.Int64()
		p.Coin = common.NewCoin(common.TRXAsset, cosmos.NewUint(uint64(p.Sun)).MulUint64(sunToMaya))
		p.Coin.Decimals = 6
		return p, nil
	}

	token, ok := wl.byAsset(coin.Asset)
	if !ok {
		if addr, pending := wl.pendingAsset(coin.Asset); pending {
			return payment{}, fmt.Errorf("%w: %s (%s)", errTokenUnverified, addr, coin.Asset)
		}
		return payment{}, fmt.Errorf("asset %s is not a whitelisted TRC20 token", coin.Asset)
	}
	value, err := convertDecimals(coin.Amount.BigInt(), tronMayaDecimals, token.Decimals, true)
	if err != nil {
		return payment{}, err
	}
	if value.Sign() <= 0 || value.BitLen() > 256 {
		return payment{}, fmt.Errorf("TRC20 amount %s out of range", coin.Amount)
	}
	gas := item.MaxGas.ToCoins().GetCoin(common.TRXAsset)
	if gas.IsEmpty() || gas.Amount.IsZero() {
		return payment{}, errors.New("TRC20 outbound without TRX MaxGas")
	}
	// fee_limit caps the energy burn only; bandwidth, the memo fee and account
	// activation are paid on top. MaxGas x1 keeps the total far below the
	// consensus slash ceiling (TokenOutboundMaxGasMultiplier x MaxGas).
	native := common.TRONChain.MayachainToNativeGas(gas.Amount)
	feeLimit := int64(math.MaxInt64)
	if native.BigInt().IsInt64() {
		feeLimit = native.BigInt().Int64()
	}
	if feeLimitCap > 0 && feeLimit > feeLimitCap {
		feeLimit = feeLimitCap
	}
	if feeLimit <= 0 {
		return payment{}, fmt.Errorf("invalid TRC20 fee limit from MaxGas %s", gas.Amount)
	}
	back, err := mayaAmountFromToken(value, token.Decimals)
	if err != nil {
		return payment{}, err
	}
	p.Token = token
	p.Value = value
	p.FeeLimit = feeLimit
	p.Coin = common.NewCoin(token.Asset, back)
	p.Coin.Decimals = int64(token.Decimals)
	return p, nil
}

// buildRaw builds the raw transaction paying p, with the TAPOS reference ref
// and the deterministic timestamp (MAYAChain block time, ms).
func buildRaw(p payment, ref refBlock, timestampMs int64) (rawTx, []byte, error) {
	if ref.Height <= 0 || len(ref.ID) != 32 {
		return rawTx{}, nil, errors.New("invalid reference block")
	}
	if timestampMs <= 0 {
		return rawTx{}, nil, errors.New("invalid timestamp")
	}
	var heightBytes [8]byte
	binary.BigEndian.PutUint64(heightBytes[:], uint64(ref.Height))
	tx := rawTx{
		RefBlockBytes: append([]byte(nil), heightBytes[6:8]...),
		RefBlockHash:  append([]byte(nil), ref.ID[8:16]...),
		Expiration:    timestampMs + tronTxValidity.Milliseconds(),
		Data:          append([]byte(nil), p.Memo...),
		Timestamp:     timestampMs,
	}
	if p.IsTRX {
		tx.ContractType = contractTypeTransfer
		tx.Transfer = &transferContract{Owner: p.Owner, To: p.To, Amount: p.Sun}
	} else {
		data, err := trc20TransferData(p.To, p.Value)
		if err != nil {
			return rawTx{}, nil, err
		}
		tx.ContractType = contractTypeTrigger
		tx.Trigger = &triggerContract{Owner: p.Owner, Contract: p.Token.Raw, Data: data}
		tx.FeeLimit = p.FeeLimit
	}
	raw, err := tx.encode()
	if err != nil {
		return rawTx{}, nil, err
	}
	return tx, raw, nil
}

// verifyRaw checks a decoded raw transaction against the payment of its
// TxOutItem: owner, destination, amount, token contract and calldata, fee
// limit, memo and the validity window. It runs on every freshly built
// transaction and on every checkpoint restore, before anything is signed.
func verifyRaw(tx rawTx, p payment) error {
	if !bytes.Equal(tx.Data, p.Memo) {
		return errors.New("TRON tx memo does not match the outbound")
	}
	if d := tx.Expiration - tx.Timestamp; d <= 0 || d > tronTxValidity.Milliseconds() {
		return fmt.Errorf("TRON tx validity window %d ms out of range", d)
	}
	if p.IsTRX {
		if tx.ContractType != contractTypeTransfer || tx.Transfer == nil || tx.Trigger != nil {
			return errors.New("TRON tx is not a TRX transfer")
		}
		c := tx.Transfer
		if !bytes.Equal(c.Owner, p.Owner) || !bytes.Equal(c.To, p.To) || c.Amount != p.Sun {
			return errors.New("TRON tx transfer does not match the outbound")
		}
		if tx.FeeLimit != 0 {
			return errors.New("TRX transfer must not carry a fee limit")
		}
		return nil
	}
	if tx.ContractType != contractTypeTrigger || tx.Trigger == nil || tx.Transfer != nil {
		return errors.New("TRON tx is not a TRC20 transfer")
	}
	c := tx.Trigger
	data, err := trc20TransferData(p.To, p.Value)
	if err != nil {
		return err
	}
	if !bytes.Equal(c.Owner, p.Owner) || !bytes.Equal(c.Contract, p.Token.Raw) || !bytes.Equal(c.Data, data) {
		return errors.New("TRON tx TRC20 call does not match the outbound")
	}
	if c.CallValue != 0 || c.CallTokenValue != 0 || c.TokenID != 0 {
		return errors.New("TRON tx TRC20 call moves value")
	}
	if tx.FeeLimit != p.FeeLimit {
		return fmt.Errorf("TRON tx fee limit %d, expected %d", tx.FeeLimit, p.FeeLimit)
	}
	return nil
}

// observedPayment is the coin a decoded transaction moves, for the
// self-observation (built from the signed bytes, never from the intent).
func observedPayment(tx rawTx, wl *whitelist) (to string, coin common.Coin, err error) {
	switch {
	case tx.Transfer != nil:
		to, err = common.EncodeTRONAddress(tx.Transfer.To)
		if err != nil {
			return "", common.NoCoin, err
		}
		coin = common.NewCoin(common.TRXAsset, cosmos.NewUint(uint64(tx.Transfer.Amount)).MulUint64(sunToMaya))
		coin.Decimals = 6
		return to, coin, nil
	case tx.Trigger != nil:
		token, ok := wl.byRaw(tx.Trigger.Contract)
		if !ok {
			return "", common.NoCoin, errors.New("TRC20 contract is not whitelisted")
		}
		dest, value, err := decodeTRC20Transfer(tx.Trigger.Data)
		if err != nil {
			return "", common.NoCoin, err
		}
		to, err = common.EncodeTRONAddress(dest)
		if err != nil {
			return "", common.NoCoin, err
		}
		amt, err := mayaAmountFromToken(value, token.Decimals)
		if err != nil {
			return "", common.NoCoin, err
		}
		coin = common.NewCoin(token.Asset, amt)
		coin.Decimals = int64(token.Decimals)
		return to, coin, nil
	}
	return "", common.NoCoin, errors.New("unsupported TRON contract")
}

// decodeTRC20Transfer decodes transfer(address,uint256) calldata as a TRC20
// token (ABI decoder of old solc versions, such as USDT's) executes it: the
// address is the low 20 bytes of the first word and trailing data is ignored.
// It never panics on short or malformed input.
func decodeTRC20Transfer(data []byte) ([]byte, *big.Int, error) {
	if len(data) < 4+64 || !bytes.Equal(data[:4], trc20TransferSelector) {
		return nil, nil, fmt.Errorf("not a TRC20 transfer call: %s", hex.EncodeToString(data[:min(len(data), 4)]))
	}
	to := append([]byte{0x41}, data[4+12:4+32]...)
	value := new(big.Int).SetBytes(data[4+32 : 4+64])
	return to, value, nil
}
