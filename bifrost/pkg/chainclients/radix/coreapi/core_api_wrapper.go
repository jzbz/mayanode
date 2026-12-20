package coreapi

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	apiclient "github.com/radixdlt/maya/radix_core_api_client"
	"github.com/radixdlt/maya/radix_core_api_client/models"
	ret "github.com/radixdlt/radix-engine-toolkit-go/v2/radix_engine_toolkit_uniffi"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/radix/decimal"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/radix/types"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

const (
	// Transaction status keywords for aggregation
	txStatusFailure  = "Failure"
	txStatusRejected = "Rejected"
	txStatusFailed   = "Failed"
	txStatusSuccess  = "Success"
	txStatusCommit   = "Committed"
	txStatusPending  = "Pending"
	txStatusUnknown  = "Unknown"
)

type CoreApiWrapper struct {
	coreApiClient      *apiclient.RadixCoreApiClient
	network            types.Network
	httpRequestTimeout time.Duration
}

func NewCoreApiWrapper(coreApiClient *apiclient.RadixCoreApiClient, network types.Network, httpRequestTimeout time.Duration) CoreApiWrapper {
	return CoreApiWrapper{
		coreApiClient:      coreApiClient,
		network:            network,
		httpRequestTimeout: httpRequestTimeout,
	}
}

func (w *CoreApiWrapper) GetNetworkStatus() (models.NetworkStatusResponseable, error) {
	ctx, cancel := w.getContextForApiCalls()
	defer cancel()

	statusRequest := models.NewNetworkStatusRequest()
	statusRequest.SetNetwork(&w.network.LogicalName)
	statusResponse, err := w.coreApiClient.Status().NetworkStatus().Post(ctx, statusRequest, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get network status: %w", err)
	}
	return statusResponse, nil
}

func (w *CoreApiWrapper) GetCurrentEpoch() (int64, error) {
	statusResponse, err := w.GetNetworkStatus()
	if err != nil {
		return 0, err
	}
	return *statusResponse.GetCurrentEpochRound().GetEpoch(), nil
}

func (w *CoreApiWrapper) GetCurrentStateVersion() (int64, error) {
	statusResponse, err := w.GetNetworkStatus()
	if err != nil {
		return 0, err
	}
	return *statusResponse.GetCurrentStateIdentifier().GetStateVersion(), nil
}

func (w *CoreApiWrapper) GetSingleTransactionAtStateVersion(stateVersion int64) (*models.CommittedTransactionable, error) {
	ctx, cancel := w.getContextForApiCalls()
	defer cancel()

	req := models.NewStreamTransactionsRequest()
	req.SetFromStateVersion(&stateVersion)
	limit := int32(1)
	req.SetLimit(&limit)
	req.SetNetwork(&w.network.LogicalName)
	sborFormatOptions := models.SborFormatOptions{}
	t := true
	sborFormatOptions.SetProgrammaticJson(&t)
	req.SetSborFormatOptions(&sborFormatOptions)

	// Set TransactionFormatOptions to ensure we get decompiled instructions and payload.
	// manifest and raw_notarized_transaction must be explicitly enabled so that
	// intent.GetInstructions() and notarizedTxn.GetPayloadHex() are populated.
	txFormatOptions := models.NewTransactionFormatOptions()
	txFormatOptions.SetManifest(&t)
	txFormatOptions.SetRawNotarizedTransaction(&t)
	txFormatOptions.SetMessage(&t)
	req.SetTransactionFormatOptions(txFormatOptions)

	txnsResp, err := w.coreApiClient.Stream().Transactions().Post(ctx, req, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get txns: %w", err)
	}

	if *txnsResp.GetCount() == 0 {
		return nil, nil
	}

	txn := txnsResp.GetTransactions()[0]

	return &txn, nil
}

func (w *CoreApiWrapper) SubmitTransaction(notarizedTransactionBytes []byte) error {
	ctx, cancel := w.getContextForApiCalls()
	defer cancel()

	notarizedTransactionHex := hex.EncodeToString(notarizedTransactionBytes)
	req := models.NewTransactionSubmitRequest()
	req.SetNotarizedTransactionHex(&notarizedTransactionHex)
	req.SetNetwork(&w.network.LogicalName)

	_, err := w.coreApiClient.Transaction().Submit().Post(ctx, req, nil)
	if err != nil {
		return fmt.Errorf("failed to submit txn: %w", err)
	}

	return nil
}

func (w *CoreApiWrapper) MethodPreview(componentAddress string, methodName string, args []string) (models.SborDataable, error) {
	ctx, cancel := w.getContextForApiCalls()
	defer cancel()

	req := models.NewTransactionPreviewRequest()

	currentEpoch, err := w.GetCurrentEpoch()
	if err != nil {
		return nil, fmt.Errorf("failed to get current epoch: %w", err)
	}

	manifest := w.buildManifest(componentAddress, args)
	req.SetManifest(&manifest)

	w.setRequestParameters(req, currentEpoch)

	resp, err := w.coreApiClient.Transaction().Preview().Post(ctx, req, nil)
	if err != nil {
		return nil, fmt.Errorf("method call preview failed: %w", err)
	}

	if *resp.GetReceipt().GetStatus() != models.SUCCEEDED_TRANSACTIONSTATUS {
		errorMsg := resp.GetReceipt().GetErrorMessage()
		if errorMsg != nil {
			if strings.Contains(*errorMsg, "LockFeeInsufficientBalance") {
				return nil, fmt.Errorf("method preview failed with status: %s, the lock fee account is out of funds to simulate the tx fee which is required to get the vault balance", resp.GetReceipt().GetStatus())
			}
			return nil, fmt.Errorf("method preview failed with status: %s, err: %s", resp.GetReceipt().GetStatus(), *resp.GetReceipt().GetErrorMessage())
		}
		return nil, fmt.Errorf("method preview failed with status: %s", resp.GetReceipt().GetStatus())
	}

	outputs := resp.GetReceipt().GetOutput()
	if len(outputs) < 1 {
		return nil, fmt.Errorf("no instruction outputs in preview response")
	}

	// The manifest can include a preliminary lock_fee call which returns an empty tuple.
	// The target method output is always the last instruction output.
	return outputs[len(outputs)-1], nil
}

func (w *CoreApiWrapper) buildManifest(componentAddress string, args []string) string {
	// On localnet/mocknet we rely on free credit in preview (no lock_fee).
	if w.network.LogicalName == "localnet" || w.network.Id == 240 {
		return fmt.Sprintf(`CALL_METHOD 
      Address("%s") 
      "get_vault_balance" 
      Address("%s") 
      Address("%s");`,
			componentAddress,
			args[0],
			args[1],
		)
	}

	// Mainnet/stagenet require a fee payer; use the faucet account to lock a minimal fee.
	const faucetAccount = "account_rdx12y5j239mtr75xh9s2egv3uxtcldvzr8l0wlq4pnh07njs3laqwq7k9"
	return fmt.Sprintf(`CALL_METHOD 
      Address("%s")
      "lock_fee" 
      Decimal("10");
  CALL_METHOD 
      Address("%s") 
      "get_vault_balance" 
      Address("%s") 
      Address("%s");`,
		faucetAccount,
		componentAddress,
		args[0],
		args[1],
	)
}

func (w *CoreApiWrapper) setRequestParameters(req *models.TransactionPreviewRequest, currentEpoch int64) {
	startEpochInclusive := currentEpoch
	endEpochExclusive := currentEpoch + 1
	req.SetStartEpochInclusive(&startEpochInclusive)
	req.SetEndEpochExclusive(&endEpochExclusive)

	tipPercentage := int32(0)
	req.SetTipPercentage(&tipPercentage)
	nonce := int64(0)
	req.SetNonce(&nonce)
	req.SetSignerPublicKeys([]models.PublicKeyable{})

	flags := models.NewPreviewFlags()
	useFreeCredit := w.network.LogicalName == "localnet" || w.network.Id == 240 // only use free credit on localnet/mocknet
	skipEpochCheck := false
	assumeAllSignatureProofs := true
	flags.SetUseFreeCredit(&useFreeCredit)
	flags.SetSkipEpochCheck(&skipEpochCheck)
	flags.SetAssumeAllSignatureProofs(&assumeAllSignatureProofs)
	req.SetFlags(flags)

	req.SetNetwork(&w.network.LogicalName)
}

func (w *CoreApiWrapper) GetAccountBalance(address string, resourceAddress string) (cosmos.Uint, error) {
	ctx, cancel := w.getContextForApiCalls()
	defer cancel()

	// Create request for account state
	req := models.NewStateAccountRequest()
	req.SetNetwork(&w.network.LogicalName)
	req.SetAccountAddress(&address)

	// Query account state
	resp, err := w.coreApiClient.State().Account().Post(ctx, req, nil)
	if err != nil {
		return cosmos.ZeroUint(), fmt.Errorf("failed to get account state: %w", err)
	}

	// Sum the resource across all vaults
	total := cosmos.ZeroUint()
	vaults := resp.GetVaults()
	for _, vault := range vaults {
		resourceAmount := vault.GetResourceAmount()
		if resourceAmount == nil {
			continue
		}

		ra := resourceAmount.GetResourceAddress()
		if ra == nil || *ra != resourceAddress {
			continue
		}

		// Cast to FungibleResourceAmountable to access amount
		fungibleAmount, ok := resourceAmount.(models.FungibleResourceAmountable)
		if !ok {
			// Skip non-fungible resources (e.g., NFTs) in this vault
			continue
		}

		// Parse the amount decimal string
		amountPtr := fungibleAmount.GetAmount()
		if amountPtr == nil {
			continue
		}
		amountStr := *amountPtr
		amountDecimal, err := ret.NewDecimal(amountStr)
		if err != nil {
			return cosmos.ZeroUint(), fmt.Errorf("failed to parse amount decimal: %w", err)
		}

		// Convert to subunits
		amountSubunits, err := decimal.NonNegativeDecimalToUintSubunits(amountDecimal)
		if err != nil {
			return cosmos.ZeroUint(), fmt.Errorf("failed to convert decimal to subunits: %w", err)
		}

		// Convert from Radix subunits (1e18) to Maya subunits (1e8)
		mayaSubunits := decimal.DecimalSubunitsToMayaRoundingDown(amountSubunits)
		total = total.Add(mayaSubunits)
	}

	// Return total balance (zero if resource not found)
	return total, nil
}

func (w *CoreApiWrapper) GetTransactionStatus(intentHash string) (string, error) {
	ctx, cancel := w.getContextForApiCalls()
	defer cancel()

	// Create request for transaction status
	req := models.NewTransactionStatusRequest()
	req.SetNetwork(&w.network.LogicalName)
	req.SetIntentHash(&intentHash)

	// Query transaction status
	resp, err := w.coreApiClient.Transaction().Status().Post(ctx, req, nil)
	if err != nil {
		return "", fmt.Errorf("failed to get transaction status: %w", err)
	}

	// Get the status from known payloads
	// Handle multiple payloads by aggregating their statuses
	knownPayloads := resp.GetKnownPayloads()
	if len(knownPayloads) == 0 {
		return txStatusUnknown, nil
	}

	// Collect all statuses and aggregate them with priority:
	// 1. Any failure/rejection -> return failure immediately
	// 2. Any pending -> return pending immediately
	// 3. All success -> return success
	// 4. Otherwise -> return first non-nil status or "Unknown"
	var (
		hasPending  bool
		hasSuccess  bool
		firstStatus string
	)

	for _, payload := range knownPayloads {
		status := payload.GetStatus()
		if status == nil {
			continue
		}

		statusStr := status.String()
		if firstStatus == "" {
			firstStatus = statusStr
		}

		// Check for failures or rejections - return immediately (highest priority)
		if strings.Contains(statusStr, txStatusFailure) || strings.Contains(statusStr, txStatusRejected) || strings.Contains(statusStr, txStatusFailed) {
			return statusStr, nil
		}
		if strings.Contains(statusStr, txStatusSuccess) || strings.Contains(statusStr, txStatusCommit) {
			hasSuccess = true
			continue
		}

		// Treat other statuses as pending
		hasPending = true
	}

	// Return aggregated status with priority
	if hasPending {
		return txStatusPending, nil
	}
	if hasSuccess {
		return firstStatus, nil
	}
	if firstStatus != "" {
		return firstStatus, nil
	}

	return txStatusUnknown, nil
}

func (w *CoreApiWrapper) getContextForApiCalls() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), w.httpRequestTimeout)
}
