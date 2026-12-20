package evm

import (
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	memo "gitlab.com/mayachain/mayanode/x/mayachain/memo"
)

const (
	NativeTokenAddr         = "0x0000000000000000000000000000000000000000"
	depositEvent            = "0xef519b7eb82aaf6ac376a6df2d793843ebfd593de5f1a0601d3cc6ab49ebb395"
	transferOutEvent        = "0xa9cd03aa3c1b4515114539cd53d22085129d495cb9e9f9af77864526240f1bf7"
	transferAllowanceEvent  = "0x05b90458f953d3fcb2d7fb25616a2fddeca749d0c47cc5c9832d0266b5346eea"
	vaultTransferEvent      = "0x281daef48d91e5cd3d32db0784f6af69cd8d8d2e8c612a3568dca51ded51e08f"
	transferOutAndCallEvent = "0x8e5841bcd195b858d53b38bcf91b38d47f3bc800469b6812d35451ab619c6f6c"
)

type (
	contractAddressValidator func(addr *ecommon.Address, includeWhitelist bool) bool
	assetResolver            func(token string) (common.Asset, error)
	tokenDecimalResolver     func(token string) int64
	amountConverter          func(token string, amt *big.Int) cosmos.Uint
)

type SmartContractLogParser struct {
	addressValidator contractAddressValidator
	assetResolver    assetResolver
	decimalResolver  tokenDecimalResolver
	amtConverter     amountConverter
	logger           zerolog.Logger
	vaultABI         *abi.ABI
	nativeAsset      common.Asset
	maxLogs          int64
	// ignoreDust makes GetTxInItem skip router deposits whose amount is zero in
	// MAYAChain units (see IgnoreDustDeposits).
	ignoreDust bool
}

func NewSmartContractLogParser(validator contractAddressValidator,
	resolver assetResolver,
	decimalResolver tokenDecimalResolver,
	amtConverter amountConverter,
	vaultABI *abi.ABI,
	nativeAsset common.Asset,
	maxLogs int64,
) SmartContractLogParser {
	return SmartContractLogParser{
		addressValidator: validator,
		assetResolver:    resolver,
		decimalResolver:  decimalResolver,
		vaultABI:         vaultABI,
		amtConverter:     amtConverter,
		logger:           log.Logger.With().Str("module", "SmartContractLogParser").Logger(),
		nativeAsset:      nativeAsset,
		maxLogs:          maxLogs,
	}
}

// vaultDepositEvent represent a vault deposit
type vaultDepositEvent struct {
	To     ecommon.Address
	Asset  ecommon.Address
	Amount *big.Int
	Memo   string
}

func (scp *SmartContractLogParser) parseDeposit(log etypes.Log) (vaultDepositEvent, error) {
	const DepositEventName = "Deposit"
	event := vaultDepositEvent{}
	if err := scp.unpackVaultLog(&event, DepositEventName, log); err != nil {
		return event, fmt.Errorf("fail to unpack event: %w", err)
	}
	return event, nil
}

// RouterCoin represent the coins transfer between vault
type RouterCoin struct {
	Asset  ecommon.Address
	Amount *big.Int
}

type routerVaultTransfer struct {
	OldVault ecommon.Address
	NewVault ecommon.Address
	Coins    []RouterCoin
	Memo     string
}

func (scp *SmartContractLogParser) parseVaultTransfer(log etypes.Log) (routerVaultTransfer, error) {
	const vaultTransferEventName = "VaultTransfer"
	event := routerVaultTransfer{}
	if err := scp.unpackVaultLog(&event, vaultTransferEventName, log); err != nil {
		return event, fmt.Errorf("fail to unpack event: %w", err)
	}
	return event, nil
}

func (scp *SmartContractLogParser) unpackVaultLog(out interface{}, event string, log etypes.Log) error {
	if len(log.Topics) == 0 {
		return errors.New("topics field in event log is empty")
	}
	if log.Topics[0] != scp.vaultABI.Events[event].ID {
		return errors.New("event signature mismatch")
	}
	if len(log.Data) > 0 {
		if err := scp.vaultABI.UnpackIntoInterface(out, event, log.Data); err != nil {
			return fmt.Errorf("fail to parse event: %w", err)
		}
	}
	var indexed abi.Arguments
	for _, arg := range scp.vaultABI.Events[event].Inputs {
		if arg.Indexed {
			indexed = append(indexed, arg)
		}
	}
	return abi.ParseTopics(out, indexed, log.Topics[1:])
}

type vaultTransferOutEvent struct {
	Vault  ecommon.Address
	To     ecommon.Address
	Asset  ecommon.Address
	Amount *big.Int
	Memo   string
}

func (scp *SmartContractLogParser) parseTransferOut(log etypes.Log) (vaultTransferOutEvent, error) {
	const TransferOutEventName = "TransferOut"
	event := vaultTransferOutEvent{}
	if err := scp.unpackVaultLog(&event, TransferOutEventName, log); err != nil {
		return event, fmt.Errorf("fail to parse transfer out event")
	}
	return event, nil
}

type vaultTransferAllowanceEvent struct {
	OldVault ecommon.Address
	NewVault ecommon.Address
	Asset    ecommon.Address
	Amount   *big.Int
	Memo     string
}

func (scp *SmartContractLogParser) parseTransferAllowanceEvent(log etypes.Log) (vaultTransferAllowanceEvent, error) {
	const TransferAllowanceEventName = "TransferAllowance"
	event := vaultTransferAllowanceEvent{}
	if err := scp.unpackVaultLog(&event, TransferAllowanceEventName, log); err != nil {
		return event, fmt.Errorf("fail to parse transfer allowance event")
	}
	return event, nil
}

// THORChainRouterTransferOutAndCall represents a TransferOutAndCall event raised by the THORChainRouter contract.
type THORChainRouterTransferOutAndCall struct {
	Vault        ecommon.Address
	Target       ecommon.Address
	Amount       *big.Int
	FinalAsset   ecommon.Address
	To           ecommon.Address
	AmountOutMin *big.Int
	Memo         string
}

// parseTransferOutAndCall is a log parse operation binding the contract event 0xbda904e26adea40cc083dc36e80fde1641dfdd8b9a035c44022a43e713f73d36.
func (scp *SmartContractLogParser) parseTransferOutAndCall(log etypes.Log) (*THORChainRouterTransferOutAndCall, error) {
	const TransferOutAndCallEventName = "TransferOutAndCall"
	event := new(THORChainRouterTransferOutAndCall)
	if err := scp.unpackVaultLog(event, TransferOutAndCallEventName, log); err != nil {
		return nil, err
	}
	return event, nil
}

// IgnoreDustDeposits makes GetTxInItem skip a router deposit whose amount is zero in
// MAYAChain units, so it sets neither the memo nor the vault of the observation. Such
// a deposit adds no coin and is not credited (see GetTxInItemCredited), so another
// account's dust deposit must not choose the memo either. It is set only when
// UseDepositSender, so every node parses a tx the same way.
func (scp *SmartContractLogParser) IgnoreDustDeposits() {
	scp.ignoreDust = true
}

// GetTxInItem fills txInItem from the router events in logs and reports whether it is
// a vault transfer.
func (scp *SmartContractLogParser) GetTxInItem(logs []*etypes.Log, txInItem *types.TxInItem) (bool, error) {
	isVaultTransfer, _, _, err := scp.GetTxInItemDeposits(logs, txInItem)
	return isVaultTransfer, err
}

// GetTxInItemCredited is GetTxInItem, and also returns the indexes in logs of the
// router Deposit events whose coins txInItem holds: emitted by a router, parsable, of
// a known asset, with an amount that is not zero in MAYAChain units.
func (scp *SmartContractLogParser) GetTxInItemCredited(logs []*etypes.Log, txInItem *types.TxInItem) (bool, []int, error) {
	isVaultTransfer, credited, _, err := scp.GetTxInItemDeposits(logs, txInItem)
	return isVaultTransfer, credited, err
}

// GetTxInItemDeposits is GetTxInItemCredited that also returns the distinct routers
// whose ERC-20 Deposit events contribute coins to txInItem, for the router check. A
// Deposit event the parser skips (zero amount, unparsable, unsupported asset) is not
// among them, nor is one whose coins a later router event replaced, so a check on
// these routers follows exactly what is credited. Unlike the credited indexes, a
// deposit whose amount converts to zero still names its router, and the routers
// credited before a transferOut of an unknown asset that stops parsing are kept.
// Native coin deposits are credited without recording their router: every MAYA
// router forwards msg.value straight to the vault, so the coins are in the vault
// whichever router emitted the event (see CheckDepositRouter).
func (scp *SmartContractLogParser) GetTxInItemDeposits(logs []*etypes.Log, txInItem *types.TxInItem) (bool, []int, []ecommon.Address, error) {
	if len(logs) == 0 {
		scp.logger.Warn().Msg("tx logs are empty - router contract may not be deployed")
		return false, nil, nil, nil
	} else if int(scp.maxLogs) > 0 && len(logs) > int(scp.maxLogs) {
		scp.logger.Info().Msgf("tx logs are too many, ignore")
		return false, nil, nil, nil
	}
	isVaultTransfer := false
	var credited []int
	var depositRouters []ecommon.Address
	creditDeposit := func(router ecommon.Address) {
		for _, r := range depositRouters {
			if r == router {
				return
			}
		}
		depositRouters = append(depositRouters, router)
	}
	for i, item := range logs {
		// only events produced by THORChain router is processed
		if item == nil || len(item.Topics) == 0 || !scp.addressValidator(&item.Address, false) {
			continue
		}
		earlyExit := false
		switch item.Topics[0].String() {
		case depositEvent:
			// router contract , deposit function has re-entrance protection
			depositEvt, err := scp.parseDeposit(*item)
			if err != nil {
				scp.logger.Err(err).Msg("fail to parse deposit event")
				continue
			}
			if len(depositEvt.Amount.Bits()) == 0 {
				scp.logger.Info().Msg("deposit amount is 0, ignore")
				continue
			}
			asset, assetErr := scp.assetResolver(depositEvt.Asset.String())
			amount := cosmos.ZeroUint()
			if assetErr == nil && !asset.IsEmpty() {
				amount = scp.amtConverter(depositEvt.Asset.String(), depositEvt.Amount)
				if scp.ignoreDust && amount.IsZero() {
					scp.logger.Info().Msg("deposit amount is 0 in MAYAChain units, ignore")
					continue
				}
			}
			if len(txInItem.To) > 0 && !strings.EqualFold(txInItem.To, depositEvt.To.String()) {
				return false, nil, nil, fmt.Errorf("multiple events in the same transaction, have different to addresses , ignore")
			}
			if len(txInItem.Memo) > 0 && !strings.EqualFold(txInItem.Memo, depositEvt.Memo) {
				return false, nil, nil, fmt.Errorf("multiple events in the same transaction , have different memo , ignore")
			}
			if assetErr != nil {
				scp.logger.Err(assetErr).Str("token address", depositEvt.Asset.String()).Msg("failed to get asset from token address")
				continue
			}
			if asset.IsEmpty() {
				continue
			}
			txInItem.To = depositEvt.To.String()
			txInItem.Memo = depositEvt.Memo
			decimals := scp.decimalResolver(depositEvt.Asset.String())
			txInItem.Coins = append(txInItem.Coins, common.NewCoin(asset, amount).WithDecimals(decimals))
			if !amount.IsZero() {
				credited = append(credited, i)
			}
			if !IsNative(depositEvt.Asset.String()) {
				// ERC-20 stays in the emitting router as the vault's allowance
				creditDeposit(item.Address)
			}
			isVaultTransfer = false
		case transferOutEvent:
			// it is not legal to have multiple transferOut event , transferOut event should be final
			transferOutEvt, err := scp.parseTransferOut(*item)
			if err != nil {
				scp.logger.Err(err).Msg("fail to parse transfer out event")
				continue
			}
			m, err := memo.ParseMemo(common.LatestVersion, transferOutEvt.Memo)
			if err != nil {
				scp.logger.Err(err).Str("memo", transferOutEvt.Memo).Msg("failed to parse transferOutEvent memo")
				continue
			}
			if !m.IsOutbound() && !m.IsType(memo.TxMigrate) && !m.IsType(memo.TxYggdrasilFund) {
				scp.logger.Error().Str("memo", transferOutEvt.Memo).Msg("incorrect memo for transferOutEvent")
				continue
			}
			asset, err := scp.assetResolver(transferOutEvt.Asset.String())
			if err != nil {
				return false, nil, nil, fmt.Errorf("fail to get asset from token address: %w", err)
			}
			if asset.IsEmpty() {
				// deposits credited before this event stay in txInItem
				return false, nil, depositRouters, nil
			}
			txInItem.To = transferOutEvt.To.String()
			txInItem.Memo = transferOutEvt.Memo
			decimals := scp.decimalResolver(transferOutEvt.Asset.String())
			credited = nil
			depositRouters = nil
			txInItem.Coins = common.NewCoins(
				common.NewCoin(asset, scp.amtConverter(transferOutEvt.Asset.String(), transferOutEvt.Amount)).WithDecimals(decimals),
			)
			earlyExit = true
			isVaultTransfer = false
		case transferAllowanceEvent:
			// there is no circumstance , router will emit multiple transferAllowance event
			// if that does happen , it means something dodgy happened
			transferAllowanceEvt, err := scp.parseTransferAllowanceEvent(*item)
			if err != nil {
				scp.logger.Err(err).Msg("fail to parse transfer allowance event")
				continue
			}
			if len(transferAllowanceEvt.Amount.Bits()) == 0 {
				scp.logger.Error().Msg("transfer allowance event with amount 0, ignore")
				continue
			}
			if len(txInItem.Sender) > 0 && !strings.EqualFold(txInItem.Sender, transferAllowanceEvt.OldVault.String()) {
				scp.logger.Error().Msg("transfer allowance event , vault address is not the same as sender, ignore")
				continue
			}
			if len(txInItem.To) > 0 && !strings.EqualFold(txInItem.To, transferAllowanceEvt.NewVault.String()) {
				scp.logger.Error().Msg("multiple transfer allowance events , have different to addresses , ignore")
				continue
			}
			if len(txInItem.Memo) > 0 && !strings.EqualFold(txInItem.Memo, transferAllowanceEvt.Memo) {
				scp.logger.Error().Msg("multiple events in the same transaction , have different memo , ignore")
				continue
			}
			m, err := memo.ParseMemo(common.LatestVersion, transferAllowanceEvt.Memo)
			if err != nil {
				scp.logger.Err(err).Str("memo", transferAllowanceEvt.Memo).Msg("failed to parse transferAllowanceEvt memo")
				continue
			}
			if !(m.IsType(memo.TxMigrate) || m.IsType(memo.TxYggdrasilFund)) {
				scp.logger.Error().Str("memo", transferAllowanceEvt.Memo).Msg("incorrect memo for transferAllowanceEvt")
				continue
			}
			asset, err := scp.assetResolver(transferAllowanceEvt.Asset.String())
			if err != nil {
				scp.logger.Err(err).Str("address", transferAllowanceEvt.Asset.String()).Msg("fail to get asset from token address")
				continue
			}
			if asset.IsEmpty() {
				continue
			}
			txInItem.To = transferAllowanceEvt.NewVault.String()
			txInItem.Memo = transferAllowanceEvt.Memo
			decimals := scp.decimalResolver(transferAllowanceEvt.Asset.String())
			credited = nil
			depositRouters = nil
			txInItem.Coins = common.NewCoins(
				common.NewCoin(asset, scp.amtConverter(transferAllowanceEvt.Asset.String(), transferAllowanceEvt.Amount)).WithDecimals(decimals),
			)
			isVaultTransfer = false
		case vaultTransferEvent:
			transferEvent, err := scp.parseVaultTransfer(*item)
			if err != nil {
				scp.logger.Err(err).Msg("fail to parse vault transfer event")
				continue
			}
			if len(txInItem.Sender) > 0 && !strings.EqualFold(txInItem.Sender, transferEvent.OldVault.String()) {
				scp.logger.Error().Msg("vault transfer event , vault address is not the same as sender, ignore")
				continue
			}
			if len(txInItem.To) > 0 && !strings.EqualFold(txInItem.To, transferEvent.NewVault.String()) {
				scp.logger.Error().Msg("multiple vaultTransfer events , have different to addresses , ignore")
				continue
			}
			if len(txInItem.Memo) > 0 && !strings.EqualFold(txInItem.Memo, transferEvent.Memo) {
				scp.logger.Error().Msg("multiple events in the same transaction , have different memo , ignore")
				continue
			}
			m, err := memo.ParseMemo(common.LatestVersion, transferEvent.Memo)
			if err != nil {
				scp.logger.Err(err).Str("memo", transferEvent.Memo).Msg("failed to parse vaultTransferEvent memo")
				continue
			}
			if !m.IsType(memo.TxYggdrasilReturn) {
				scp.logger.Error().Str("memo", transferEvent.Memo).Msg("memo is not yggdrasil return memo")
				continue
			}
			txInItem.To = transferEvent.NewVault.String()
			txInItem.Memo = transferEvent.Memo
			var totalCoins common.Coins
			for _, item := range transferEvent.Coins {
				asset, err := scp.assetResolver(item.Asset.String())
				if err != nil {
					scp.logger.Err(err).Msg("fail to get asset from token address")
					continue
				}
				if asset.IsEmpty() {
					continue
				}
				decimals := scp.decimalResolver(item.Asset.String())
				totalCoins = append(totalCoins, common.NewCoin(asset, scp.amtConverter(item.Asset.String(), item.Amount)).WithDecimals(decimals))
			}
			credited = nil
			depositRouters = nil
			txInItem.Coins = totalCoins
			isVaultTransfer = true
		case transferOutAndCallEvent:
			transferOutAndCall, err := scp.parseTransferOutAndCall(*item)
			if err != nil {
				scp.logger.Err(err).Msg("fail to parse transferOutAndCall event")
				continue
			}
			scp.logger.Info().Msgf("transferOutAndCall: %+v", transferOutAndCall)
			m, err := memo.ParseMemo(common.LatestVersion, transferOutAndCall.Memo)
			if err != nil {
				scp.logger.Err(err).Msgf("fail to parse memo: %s", transferOutAndCall.Memo)
				continue
			}
			if !m.IsType(memo.TxOutbound) {
				scp.logger.Error().Msgf("%s is not an outbound memo", transferOutAndCall.Memo)
				continue
			}
			decimals := scp.decimalResolver(NativeTokenAddr)
			credited = nil
			depositRouters = nil
			txInItem.Coins = common.Coins{
				common.NewCoin(scp.nativeAsset, scp.amtConverter(NativeTokenAddr, transferOutAndCall.Amount)).WithDecimals(decimals),
			}
			aggregatorAddr, err := common.NewAddress(transferOutAndCall.Target.String(), common.LatestVersion)
			if err != nil {
				scp.logger.Err(err).Str("aggregator_address", transferOutAndCall.Target.String()).Msg("fail to parse aggregator address")
				continue
			}
			aggregatorTargetAddr, err := common.NewAddress(transferOutAndCall.FinalAsset.String(), common.LatestVersion)
			if err != nil {
				scp.logger.Err(err).Str("final_asset", transferOutAndCall.FinalAsset.String()).Msg("fail to parse aggregator target address")
				continue
			}

			txInItem.To = transferOutAndCall.To.String()
			txInItem.Memo = transferOutAndCall.Memo
			txInItem.Sender = transferOutAndCall.Vault.String()
			txInItem.Aggregator = aggregatorAddr.String()
			txInItem.AggregatorTarget = aggregatorTargetAddr.String()
			if transferOutAndCall.AmountOutMin != nil {
				limit := cosmos.NewUintFromBigInt(transferOutAndCall.AmountOutMin)
				if !limit.IsZero() {
					txInItem.AggregatorTargetLimit = &limit
				}
			}
		}
		if earlyExit {
			break
		}
	}
	return isVaultTransfer, credited, depositRouters, nil
}
