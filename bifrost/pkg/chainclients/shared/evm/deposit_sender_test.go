package evm

import (
	"crypto/ecdsa"
	_ "embed"
	"math/big"
	"strings"

	"github.com/blang/semver"
	"github.com/ethereum/go-ethereum/accounts/abi"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	. "gopkg.in/check.v1"
)

var (
	// ARB mainnet block 519947448: a router deposit made by the smart account
	// 0xbf04...e7e7 in an ERC-4337 UserOperation, bundled by 0x4337...5dd5 in an
	// EIP-7702 (type 4) tx to EntryPoint v0.7
	//go:embed test/deposit_4337_arb_transaction.json
	deposit4337ArbTx []byte
	//go:embed test/deposit_4337_arb_receipt.json
	deposit4337ArbReceipt []byte
)

var (
	arbChainID      = big.NewInt(42161)
	arbRouter       = ecommon.HexToAddress("0x700e97ef07219440487840dc472e7120a7ff11f4")
	arbBundler      = ecommon.HexToAddress("0x4337215b160b4243dae6c0aa16b0e55748155dd5")
	arbSmartAccount = ecommon.HexToAddress("0xbf0401c92ec95a608d0624bcac9218a9f336e7e7")
	arbUSDC         = ecommon.HexToAddress("0xaf88d065e77c8cc2239327c5edb3a432268e5831")
	arbVault        = ecommon.HexToAddress("0x4022ee4e0bef1747cb8c9234e13b157d7fd10f2a")
	otherAccount    = ecommon.HexToAddress("0x000000000000000000000000000000000000a77a")
	unknownToken    = ecommon.HexToAddress("0x000000000000000000000000000000000000dead")
	entryPointV07   = ecommon.HexToAddress("0x0000000071727De22E5E9d8BAf0edAc6f37da032")
	delegateCode    = ecommon.HexToAddress("0xd2e28229f6f2c235e57de2ebc727025a1d0530fb")
	aggregator      = ecommon.HexToAddress("0x1111111111111111111111111111111111111111")
)

type DepositSenderSuite struct {
	userKey, relayerKey *ecdsa.PrivateKey
	user, relayer       ecommon.Address
	signer              etypes.Signer
	abi                 *abi.ABI
	parser              SmartContractLogParser
}

var _ = Suite(&DepositSenderSuite{})

func (s *DepositSenderSuite) SetUpSuite(c *C) {
	var err error
	s.userKey, err = crypto.HexToECDSA("8a1f9a8f95be41cd7ccb6168179afb4504aefe388d1e14474d32c45c72ce7b7a")
	c.Assert(err, IsNil)
	s.relayerKey, err = crypto.HexToECDSA("4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318")
	c.Assert(err, IsNil)
	s.user = crypto.PubkeyToAddress(s.userKey.PublicKey)
	s.relayer = crypto.PubkeyToAddress(s.relayerKey.PublicKey)
	s.signer = etypes.NewPragueSigner(arbChainID)
	s.abi, _, err = GetContractABI(routerContractABI, erc20ContractABI)
	c.Assert(err, IsNil)
	s.parser = NewSmartContractLogParser(
		func(addr *ecommon.Address, _ bool) bool { return isArbRouter(addr) },
		func(token string) (common.Asset, error) {
			switch {
			case strings.EqualFold(token, arbUSDC.String()):
				return common.AUSDCAsset, nil
			case strings.EqualFold(token, NativeTokenAddr):
				return common.AETHAsset, nil
			}
			return common.EmptyAsset, nil
		},
		func(string) int64 { return 6 },
		func(token string, amt *big.Int) cosmos.Uint {
			// MAYAChain units: native ETH has 18 decimals, the tokens here 6
			if strings.EqualFold(token, NativeTokenAddr) {
				return cosmos.NewUintFromBigInt(new(big.Int).Div(amt, big.NewInt(1e10)))
			}
			return cosmos.NewUintFromBigInt(new(big.Int).Mul(amt, big.NewInt(100)))
		},
		s.abi, common.AETHAsset, 0)
}

func isArbRouter(addr *ecommon.Address) bool {
	return addr != nil && *addr == arbRouter
}

// depositLog returns a router Deposit of amount of token to arbVault.
func (s *DepositSenderSuite) depositLog(c *C, token ecommon.Address, amount int64, memo string) *etypes.Log {
	evt, err := s.abi.EventByID(ecommon.HexToHash(depositEvent))
	c.Assert(err, IsNil)
	data, err := evt.Inputs.NonIndexed().Pack(big.NewInt(amount), memo)
	c.Assert(err, IsNil)
	return &etypes.Log{
		Address: arbRouter,
		Topics:  []ecommon.Hash{ecommon.HexToHash(depositEvent), ecommon.BytesToHash(arbVault.Bytes()), ecommon.BytesToHash(token.Bytes())},
		Data:    data,
	}
}

func beforeExecutionLog(entryPoint ecommon.Address) *etypes.Log {
	return &etypes.Log{Address: entryPoint, Topics: []ecommon.Hash{ecommon.HexToHash(beforeExecutionTopic)}}
}

func userOperationLog(entryPoint, sender ecommon.Address, success bool) *etypes.Log {
	data := make([]byte, 128)
	if success {
		data[63] = 1
	}
	return &etypes.Log{
		Address: entryPoint,
		Topics: []ecommon.Hash{
			ecommon.HexToHash(userOperationEventTopic),
			ecommon.HexToHash("0x01"),
			ecommon.BytesToHash(sender.Bytes()),
			{},
		},
		Data: data,
	}
}

// sender runs DepositSender on the deposits the parser credits in logs.
func (s *DepositSenderSuite) sender(tx *etypes.Transaction, logs []*etypes.Log, txFrom ecommon.Address) (ecommon.Address, bool) {
	return DepositSender(tx, logs, s.credited(logs), txFrom, isArbRouter)
}

// credited returns the indexes of the deposits in logs GetTxInItemCredited credits
// with UseDepositSender, or nil if it rejects logs.
func (s *DepositSenderSuite) credited(logs []*etypes.Log) []int {
	p := s.parser
	p.IgnoreDustDeposits()
	_, credited, err := p.GetTxInItemCredited(logs, &types.TxInItem{})
	if err != nil {
		return nil
	}
	return credited
}

func (s *DepositSenderSuite) fixture(c *C) (*etypes.Transaction, *etypes.Receipt) {
	tx := &etypes.Transaction{}
	c.Assert(tx.UnmarshalJSON(deposit4337ArbTx), IsNil)
	receipt := &etypes.Receipt{}
	c.Assert(receipt.UnmarshalJSON(deposit4337ArbReceipt), IsNil)
	return tx, receipt
}

// fixtureMemo returns the memo of the fixture's router deposit.
func (s *DepositSenderSuite) fixtureMemo(c *C, receipt *etypes.Receipt) string {
	credited := s.credited(receipt.Logs)
	c.Assert(credited, HasLen, 1)
	evt, err := s.parser.parseDeposit(*receipt.Logs[credited[0]])
	c.Assert(err, IsNil)
	return evt.Memo
}

func (s *DepositSenderSuite) setCodeTx(c *C, from *ecdsa.PrivateKey, to ecommon.Address, value uint64, auths []etypes.SetCodeAuthorization) *etypes.Transaction {
	tx, err := etypes.SignNewTx(from, s.signer, &etypes.SetCodeTx{
		ChainID:   uint256.MustFromBig(arbChainID),
		Gas:       300000,
		GasTipCap: uint256.NewInt(0),
		GasFeeCap: uint256.NewInt(1e9),
		To:        to,
		Value:     uint256.NewInt(value),
		Data:      []byte{0xde, 0xad, 0xbe, 0xef},
		AuthList:  auths,
	})
	c.Assert(err, IsNil)
	return tx
}

func (s *DepositSenderSuite) dynamicFeeTx(c *C, from *ecdsa.PrivateKey, to ecommon.Address) *etypes.Transaction {
	tx, err := etypes.SignNewTx(from, s.signer, &etypes.DynamicFeeTx{
		ChainID:   arbChainID,
		Gas:       300000,
		GasTipCap: big.NewInt(0),
		GasFeeCap: big.NewInt(1e9),
		To:        &to,
		Data:      []byte{0xde, 0xad, 0xbe, 0xef},
	})
	c.Assert(err, IsNil)
	return tx
}

func (s *DepositSenderSuite) delegation(c *C, key *ecdsa.PrivateKey) etypes.SetCodeAuthorization {
	return s.delegationOn(c, key, arbChainID)
}

func (s *DepositSenderSuite) delegationOn(c *C, key *ecdsa.PrivateKey, chainID *big.Int) etypes.SetCodeAuthorization {
	auth, err := etypes.SignSetCode(key, etypes.SetCodeAuthorization{
		ChainID: *uint256.MustFromBig(chainID),
		Address: delegateCode,
	})
	c.Assert(err, IsNil)
	return auth
}

func (s *DepositSenderSuite) TestGate(c *C) {
	c.Check(UseDepositSender(semver.MustParse("1.135.2")), Equals, false)
	c.Check(UseDepositSender(semver.MustParse("1.135.3")), Equals, true)
	c.Check(UseDepositSender(semver.MustParse("1.136.0")), Equals, true)
}

func (s *DepositSenderSuite) TestCreditedDeposits(c *C) {
	spoofed := s.depositLog(c, arbUSDC, 5, "=:b")
	spoofed.Address = aggregator // not a router
	logs := []*etypes.Log{
		s.depositLog(c, arbUSDC, 0, "=:b"),                                            // zero amount
		s.depositLog(c, unknownToken, 5, "=:b"),                                       // unknown asset
		s.depositLog(c, arbUSDC, 5, "=:b"),                                            // credited
		{Address: arbRouter, Topics: []ecommon.Hash{ecommon.HexToHash(depositEvent)}}, // not parsable
		nil,
		{Address: arbRouter},
		s.depositLog(c, ecommon.HexToAddress(NativeTokenAddr), 1e10, "=:b"), // credited
		spoofed,
		s.depositLog(c, ecommon.HexToAddress(NativeTokenAddr), 1e10-1, "=:b"), // zero in MAYAChain units
	}
	c.Check(s.credited(logs), DeepEquals, []int{2, 6})
}

// With UseDepositSender a dust deposit, zero in MAYAChain units, sets neither the
// memo nor the vault of the observation, as it adds no coin and no sender.
func (s *DepositSenderSuite) TestDustDeposits(c *C) {
	native := ecommon.HexToAddress(NativeTokenAddr)
	funded := s.depositLog(c, arbUSDC, 5, "")
	dust := s.depositLog(c, native, 1e10-1, "=:attacker")
	c.Check(s.credited([]*etypes.Log{funded, dust}), DeepEquals, []int{0})

	parse := func(ignoreDust bool, logs ...*etypes.Log) (*types.TxInItem, error) {
		p := s.parser
		if ignoreDust {
			p.IgnoreDustDeposits()
		}
		item := &types.TxInItem{}
		_, err := p.GetTxInItem(logs, item)
		return item, err
	}

	// the dust deposit fills the memo the funded deposit left empty
	item, err := parse(false, funded, dust)
	c.Assert(err, IsNil)
	c.Check(item.Memo, Equals, "=:attacker")
	c.Check(item.Coins, HasLen, 2)
	item, err = parse(true, funded, dust)
	c.Assert(err, IsNil)
	c.Check(item.Memo, Equals, "")
	c.Check(item.Coins, HasLen, 1)
	c.Check(strings.EqualFold(item.To, arbVault.Hex()), Equals, true)

	// a dust deposit with another memo or vault no longer invalidates the tx
	other := s.depositLog(c, native, 1e10-1, "=:b")
	other.Topics[1] = ecommon.BytesToHash(otherAccount.Bytes())
	for _, d := range []*etypes.Log{s.depositLog(c, native, 1e10-1, "=:attacker"), other} {
		_, err = parse(false, s.depositLog(c, arbUSDC, 5, "=:b"), d)
		c.Check(err, NotNil)
		item, err = parse(true, s.depositLog(c, arbUSDC, 5, "=:b"), d)
		c.Assert(err, IsNil)
		c.Check(item.Memo, Equals, "=:b")
		c.Check(strings.EqualFold(item.To, arbVault.Hex()), Equals, true)
	}
}

func (s *DepositSenderSuite) TestERC4337Bundle(c *C) {
	tx, receipt := s.fixture(c)
	from, err := etypes.NewArbitrumSigner(s.signer).Sender(tx)
	c.Assert(err, IsNil)
	c.Assert(from, Equals, arbBundler)
	c.Assert(s.credited(receipt.Logs), DeepEquals, []int{4})

	sender, ok := s.sender(tx, receipt.Logs, from)
	c.Assert(ok, Equals, true)
	c.Assert(sender, Equals, arbSmartAccount)
}

// Deposits of another UserOperation in the same bundle.
func (s *DepositSenderSuite) TestERC4337OtherUserOperation(c *C) {
	tx, receipt := s.fixture(c)
	memo := s.fixtureMemo(c, receipt)
	withOp := func(deposit *etypes.Log) []*etypes.Log {
		return append(append([]*etypes.Log{}, receipt.Logs...), deposit, userOperationLog(entryPointV07, otherAccount, true))
	}

	// a zero-value deposit to any vault with any memo is not credited, so it is ignored
	sender, ok := s.sender(tx, withOp(s.depositLog(c, arbUSDC, 0, "anything")), arbBundler)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, arbSmartAccount)

	// so is a deposit that is zero in MAYAChain units
	sender, ok = s.sender(tx, withOp(s.depositLog(c, ecommon.HexToAddress(NativeTokenAddr), 1, memo)), arbBundler)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, arbSmartAccount)

	// so is a deposit of an unknown token
	sender, ok = s.sender(tx, withOp(s.depositLog(c, unknownToken, 1, memo)), arbBundler)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, arbSmartAccount)

	// a credited deposit makes the tx ambiguous: nobody is credited
	sender, ok = s.sender(tx, withOp(s.depositLog(c, arbUSDC, 1, memo)), arbBundler)
	c.Check(ok, Equals, false)
	c.Check(sender, Not(Equals), arbBundler)

	// as is a credited deposit made outside any UserOperation
	logs := append(append([]*etypes.Log{}, receipt.Logs...), s.depositLog(c, arbUSDC, 1, memo))
	_, ok = s.sender(tx, logs, arbBundler)
	c.Check(ok, Equals, false)
}

func (s *DepositSenderSuite) TestERC4337Events(c *C) {
	bundle := s.dynamicFeeTx(c, s.relayerKey, entryPointV07)
	deposit := s.depositLog(c, arbUSDC, 5, "=:b")

	// a deposit in the second UserOperation of a bundle
	logs := []*etypes.Log{
		beforeExecutionLog(entryPointV07),
		userOperationLog(entryPointV07, arbSmartAccount, true),
		deposit, userOperationLog(entryPointV07, s.user, true),
	}
	sender, ok := s.sender(bundle, logs, s.relayer)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.user)

	// both deposits made by the same UserOperation
	logs = []*etypes.Log{beforeExecutionLog(entryPointV07), deposit, deposit, userOperationLog(entryPointV07, s.user, true)}
	sender, ok = s.sender(bundle, logs, s.relayer)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.user)

	// deposits made by two different UserOperations
	logs = []*etypes.Log{
		beforeExecutionLog(entryPointV07),
		deposit, userOperationLog(entryPointV07, arbSmartAccount, true),
		deposit, userOperationLog(entryPointV07, s.user, true),
	}
	_, ok = s.sender(bundle, logs, s.relayer)
	c.Check(ok, Equals, false)

	// a UserOperationEvent from a contract other than an EntryPoint is skipped
	logs = []*etypes.Log{
		beforeExecutionLog(entryPointV07),
		deposit, userOperationLog(aggregator, otherAccount, true), userOperationLog(entryPointV07, s.user, true),
	}
	sender, ok = s.sender(bundle, logs, s.relayer)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.user)
	_, ok = s.sender(bundle, []*etypes.Log{deposit, userOperationLog(aggregator, otherAccount, true)}, s.relayer)
	c.Check(ok, Equals, false)

	// a deposit emitted while the EntryPoint validated UserOperations
	logs = []*etypes.Log{deposit, beforeExecutionLog(entryPointV07), userOperationLog(entryPointV07, s.user, true)}
	_, ok = s.sender(bundle, logs, s.relayer)
	c.Check(ok, Equals, false)

	// EntryPoint v0.6 handleAggregatedOps: BeforeExecution, then validation, then each
	// aggregator's UserOperations after a SignatureAggregatorChanged
	aggregatorChanged := &etypes.Log{Address: entryPointV07, Topics: []ecommon.Hash{crypto.Keccak256Hash([]byte("SignatureAggregatorChanged(address)")), {}}}
	logs = []*etypes.Log{
		beforeExecutionLog(entryPointV07),
		deposit, // made while validating the second UserOperation
		aggregatorChanged,
		userOperationLog(entryPointV07, arbSmartAccount, true),
		userOperationLog(entryPointV07, s.user, true),
		aggregatorChanged,
	}
	_, ok = s.sender(bundle, logs, s.relayer)
	c.Check(ok, Equals, false)
	logs = []*etypes.Log{
		beforeExecutionLog(entryPointV07),
		aggregatorChanged,
		deposit, userOperationLog(entryPointV07, s.user, true),
		aggregatorChanged,
	}
	sender, ok = s.sender(bundle, logs, s.relayer)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.user)

	// a deposit followed by a failed UserOperation
	logs = []*etypes.Log{beforeExecutionLog(entryPointV07), deposit, userOperationLog(entryPointV07, s.user, false)}
	_, ok = s.sender(bundle, logs, s.relayer)
	c.Check(ok, Equals, false)

	// a contract calling handleOps is a bundle too
	wrapped := s.dynamicFeeTx(c, s.relayerKey, aggregator)
	logs = []*etypes.Log{beforeExecutionLog(entryPointV07), deposit, userOperationLog(entryPointV07, s.user, true)}
	sender, ok = s.sender(wrapped, logs, s.relayer)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.user)

	// an EntryPoint log other than BeforeExecution, outside handleOps, is not a bundle
	logs = []*etypes.Log{deposit, userOperationLog(entryPointV07, otherAccount, true)}
	sender, ok = s.sender(wrapped, logs, s.user)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.user)
}

func (s *DepositSenderSuite) TestSponsoredEIP7702(c *C) {
	logs := []*etypes.Log{s.depositLog(c, arbUSDC, 5, "=:b")}

	// the relayer sends the user's authorization along with the call
	tx := s.setCodeTx(c, s.relayerKey, s.user, 0, []etypes.SetCodeAuthorization{s.delegation(c, s.userKey)})
	from, err := s.signer.Sender(tx)
	c.Assert(err, IsNil)
	c.Assert(from, Equals, s.relayer)
	sender, ok := s.sender(tx, logs, from)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.user)

	// attaching value does not take the deposit back to the relayer
	tx = s.setCodeTx(c, s.relayerKey, s.user, 1, []etypes.SetCodeAuthorization{s.delegation(c, s.userKey)})
	sender, ok = s.sender(tx, logs, s.relayer)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.user)

	// an authorization for any chain (chain ID 0) counts, one for another chain does not
	tx = s.setCodeTx(c, s.relayerKey, s.user, 0, []etypes.SetCodeAuthorization{s.delegationOn(c, s.userKey, big.NewInt(0))})
	sender, ok = s.sender(tx, logs, s.relayer)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.user)
	tx = s.setCodeTx(c, s.relayerKey, s.user, 0, []etypes.SetCodeAuthorization{s.delegationOn(c, s.userKey, big.NewInt(1))})
	sender, ok = s.sender(tx, logs, s.relayer)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.relayer)

	// an authorization signed by another account than tx.to
	tx = s.setCodeTx(c, s.relayerKey, s.user, 0, []etypes.SetCodeAuthorization{s.delegation(c, s.relayerKey)})
	sender, ok = s.sender(tx, logs, s.relayer)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.relayer)

	// the user delegated in an earlier tx: no authorization, the tx keeps tx.from
	tx = s.dynamicFeeTx(c, s.relayerKey, s.user)
	sender, ok = s.sender(tx, logs, s.relayer)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.relayer)
}

func (s *DepositSenderSuite) TestSelfSentEIP7702(c *C) {
	tx := s.setCodeTx(c, s.userKey, s.user, 0, []etypes.SetCodeAuthorization{s.delegation(c, s.userKey)})
	from, err := s.signer.Sender(tx)
	c.Assert(err, IsNil)
	c.Assert(from, Equals, s.user)
	sender, ok := s.sender(tx, []*etypes.Log{s.depositLog(c, arbUSDC, 5, "=:b")}, from)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.user)
}

func (s *DepositSenderSuite) TestPlainDeposit(c *C) {
	logs := []*etypes.Log{s.depositLog(c, arbUSDC, 5, "=:b")}

	// straight to the router
	sender, ok := s.sender(s.dynamicFeeTx(c, s.userKey, arbRouter), logs, s.user)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.user)

	// through an aggregator or another contract
	sender, ok = s.sender(s.dynamicFeeTx(c, s.userKey, aggregator), logs, s.user)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.user)

	// a contract call without a credited deposit
	sender, ok = s.sender(s.dynamicFeeTx(c, s.userKey, entryPointV07), []*etypes.Log{s.depositLog(c, arbUSDC, 0, "=:b")}, s.user)
	c.Assert(ok, Equals, true)
	c.Check(sender, Equals, s.user)
}
