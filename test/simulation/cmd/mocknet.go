package main

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/evm"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/mayanode"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/utxo"
	ttypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// Chain RPCs
////////////////////////////////////////////////////////////////////////////////////////

var chainRPCs = map[common.Chain]string{
	common.ADAChain:  "http://localhost:3631",
	common.ARBChain:  "http://localhost:8547",
	common.BSCChain:  "http://localhost:8548",
	common.BTCChain:  "http://localhost:18443",
	common.BCHChain:  "http://localhost:28443",
	common.DASHChain: "http://localhost:19898",
	common.DCRChain:  envOrDefault("DCR_HOST", "https://localhost:18656"),
	common.ETHChain:  "http://localhost:8545",
	common.SOLChain:  "http://localhost:8899",
	// common.KUJIChain: "localhost:9092", // Removed from simulation tests
	common.THORChain: "localhost:9090",
	common.TRONChain: "http://localhost:8090",
	common.ZECChain:  "http://localhost:18232",
}

////////////////////////////////////////////////////////////////////////////////////////
// Mocknet Mnemonics
////////////////////////////////////////////////////////////////////////////////////////

var (
	mocknetMasterMnemonic = strings.Repeat("master ", 23) + "notice"

	mocknetValidatorMnemonics = [...]string{
		strings.Repeat("dog ", 23) + "fossil",
		// strings.Repeat("cat ", 23) + "crawl",
		// strings.Repeat("fox ", 23) + "filter",
		// strings.Repeat("pig ", 23) + "quick",
	}

	mocknetUserMnemonics = [...]string{
		strings.Repeat("bird ", 23) + "asthma",
		strings.Repeat("deer ", 23) + "diesel",
		strings.Repeat("duck ", 23) + "face",
		strings.Repeat("fish ", 23) + "fade",
		strings.Repeat("frog ", 23) + "flat",
		strings.Repeat("goat ", 23) + "install",
		strings.Repeat("hawk ", 23) + "juice",
		strings.Repeat("lion ", 23) + "misery",
		strings.Repeat("mouse ", 23) + "option",
		strings.Repeat("mule ", 23) + "major",
		strings.Repeat("rabbit ", 23) + "rent",
		strings.Repeat("wolf ", 23) + "victory",
	}
)

////////////////////////////////////////////////////////////////////////////////////////
// Init
////////////////////////////////////////////////////////////////////////////////////////

func InitConfig(parallelism int) *OpConfig {
	if parallelism > len(mocknetUserMnemonics) {
		log.Fatal().Msg("parallelism exceeds number of user accounts")
	}
	log.Info().Msg("initializing mocknet simulation user accounts")

	c := &OpConfig{}
	mu := &sync.Mutex{}
	wg := &sync.WaitGroup{}
	sem := make(chan struct{}, 8)

	// since we reuse the bifrost mayaclient, load endpoints into config package
	os.Setenv("BIFROST_MAYACHAIN_CHAIN_HOST", "localhost:1317")
	os.Setenv("BIFROST_MAYACHAIN_CHAIN_RPC", "localhost:26657")
	config.Init()
	signerPassphrase := os.Getenv("SIGNER_PASSWD")
	if signerPassphrase == "" {
		signerPassphrase = "1passw0rd1"
	}

	// validators
	for _, mnemonic := range mocknetValidatorMnemonics {
		wg.Add(1)
		sem <- struct{}{}
		go func(mnemonic string) {
			a := NewAccountWithEd25519Passphrase(mnemonic, signerPassphrase, liteClientConstructors)
			mu.Lock()
			c.NodeAccounts = append(c.NodeAccounts, a)
			mu.Unlock()

			// halt churning
			_, err := a.SetMimir("HALTCHURNING", 1)
			if err != nil {
				log.Error().Err(err).Msg("failed to set HALTCHURNING mimir")
			}

			// NOTE: We don't post THOR network fees here - bifrost handles this automatically
			// as it scans blocks (every 10 blocks). Posting here causes sequence number races
			// with bifrost's regular network fee submissions.

			<-sem
			wg.Done()
		}(mnemonic)
	}

	// users
	for _, mnemonic := range mocknetUserMnemonics[:parallelism] {
		wg.Add(1)
		sem <- struct{}{}
		go func(mnemonic string) {
			a := NewAccount(mnemonic, liteClientConstructors)
			mu.Lock()
			c.UserAccounts = append(c.UserAccounts, a)
			mu.Unlock()
			<-sem
			wg.Done()
		}(mnemonic)
	}

	// wait for all accounts to be created
	wg.Wait()

	// init Zcash Zec library
	err := zec.InitZec()
	if err != nil {
		log.Fatal().Err(err).Err(err).Msg("failed to init zec lib")
	}

	// fund all user accounts from master
	master := NewAccount(mocknetMasterMnemonic, liteClientConstructors)

	// wait for EVM chains to be funded by genesis script
	for chain := range liteClientConstructors {
		if chain.IsEVM() {
			waitForMasterFunding(master, chain, 2*time.Minute, sdk.ZeroUint())
		}
	}

	// wait for SOL to be funded by the solana-test-validator airdrop (entrypoint.sh)
	waitForMasterFunding(master, common.SOLChain, 5*time.Minute, sdk.ZeroUint())

	// wait for DCR master funding when opt-in SIM_DCR profile is enabled
	if _, ok := liteClientConstructors[common.DCRChain]; ok {
		requiredDCR := sdk.ZeroUint()
		if len(c.UserAccounts) > 0 {
			requiredDCR = sdk.NewUint(uint64(len(c.UserAccounts)) * 200 * common.One)
		}
		waitForMasterFunding(master, common.DCRChain, 5*time.Minute, requiredDCR)
	}

	// wait for DASH to be funded by the Dash genesis script (it happens after quorum setup)
	if len(c.UserAccounts) > 0 {
		requiredDash := sdk.NewUint(uint64(len(c.UserAccounts)) * 200 * common.One)
		waitForMasterFunding(master, common.DASHChain, 10*time.Minute, requiredDash)
	} else {
		waitForMasterFunding(master, common.DASHChain, 10*time.Minute, sdk.ZeroUint())
	}

	// log all configured tokens, their decimals, and master balance
	for chain := range liteClientConstructors {
		account, err := master.ChainClients[chain].GetAccount(nil)
		if err != nil {
			log.Fatal().Stringer("chain", chain).Err(err).Msg("failed to get master account")
		}
		for _, coin := range account.Coins {
			var address common.Address
			address, err = master.GetAddress(chain)
			if err != nil {
				log.Fatal().Err(err).Stringer("chain", chain).Msg("failed getaddress")
			}
			ctxLog := log.Info().
				Stringer("chain", chain).
				Stringer("asset", coin.Asset).
				Stringer("address", address).
				Str("amount", coin.Amount.String())

			// on evm chains, also wait for token to be deployed and log token decimals for debugging
			if chain.IsEVM() && !coin.Asset.IsGasAsset() {
				token, found := evm.Tokens(chain)[coin.Asset]
				if !found {
					log.Fatal().Stringer("asset", coin.Asset).Stringer("chain", chain).Msg("asset not found in token list")
				}
				evmClient, ok := master.ChainClients[chain].(*evm.Client)
				if !ok {
					log.Fatal().Stringer("chain client is not instance of evm %s", chain)
				}

				var isDeployed bool
				deployTimeout := 5 * time.Minute
				deadline := time.Now().Add(deployTimeout)
				for {
					isDeployed, err = evmClient.IsContractDeployed(token.Address)
					if err != nil {
						if time.Now().After(deadline) {
							log.Fatal().Err(err).Msg("failed to check contract deployment before timeout")
						}
						log.Warn().Err(err).Msg("transient error checking contract deployment, retrying...")
						time.Sleep(2 * time.Second)
						continue
					}
					if isDeployed {
						break
					}
					if time.Now().After(deadline) {
						break
					}
					log.Info().
						Str("token", token.Address).
						Stringer("asset", coin.Asset).
						Stringer("chain", chain).
						Msg("contract not deployed ... waiting 2 sec")
					time.Sleep(2 * time.Second)
				}
				if !isDeployed {
					log.Fatal().
						Str("token", token.Address).
						Stringer("asset", coin.Asset).
						Stringer("chain", chain).
						Dur("timeout", deployTimeout).
						Msg("contract not deployed before timeout")
				}

				tokenDecimals, err := evmClient.GetTokenDecimals(token.Address)
				if err != nil {
					log.Fatal().Err(err).Msg("failed to get token decimals")
				}

				// sanity check our configured token decimals
				if tokenDecimals != token.Decimals {
					log.Fatal().
						Int("actual", tokenDecimals).
						Int("configured", token.Decimals).
						Stringer("chain", chain).
						Stringer("asset", coin.Asset).
						Err(err).
						Msg("token decimals mismatch")
				}

				ctxLog = ctxLog.Int("decimals", tokenDecimals)
			}

			// log balance
			ctxLog.Msg("master account balance")
		}
	}

	// master account is also mimir admin
	c.AdminAccount = master

	// fund all user accounts with MAYA (cacao)
	for _, user := range c.UserAccounts {
		fundUserMayaAccount(master, user)
	}

	utxo.MaxUtxosToSpend = 1000 // allow spending many utxos for funding
	// fund user accounts with one goroutine per chain
	wg = &sync.WaitGroup{}
	for _, chain := range common.AllChains {
		var chainSeedAmount cosmos.Uint
		switch chain {
		case common.BTCChain, common.BCHChain:
			chainSeedAmount = sdk.NewUint(200 * common.One)
		case common.ADAChain:
			chainSeedAmount = sdk.NewUint(1000 * common.One)
		case common.SOLChain:
			chainSeedAmount = sdk.NewUint(500 * common.One) // 12 users × 500 = 6000 SOL (airdrop 10000)
		case common.ARBChain, common.ETHChain, common.BSCChain:
			chainSeedAmount = sdk.NewUint(75 * common.One) // 12 users × 75 = 900 ETH (fits in 1000 ETH master balance)
		case common.DASHChain, common.ZECChain:
			chainSeedAmount = sdk.NewUint(200 * common.One)
		case common.THORChain:
			chainSeedAmount = sdk.NewUint(1000 * common.One)
		case common.TRONChain:
			if _, ok := liteClientConstructors[common.TRONChain]; !ok {
				continue
			}
			chainSeedAmount = sdk.NewUint(10000 * common.One)
		case common.DCRChain:
			if _, ok := liteClientConstructors[common.DCRChain]; !ok {
				continue
			}
			chainSeedAmount = sdk.NewUint(200 * common.One)
		default:
			continue // all other chains currently unsupported
		}

		wg.Add(1)
		go func(chain common.Chain, amount sdk.Uint) {
			defer wg.Done()
			fundUserChainAccounts(master, c.UserAccounts, chain, amount)
		}(chain, chainSeedAmount)
	}
	wg.Wait()
	utxo.MaxUtxosToSpend = 20 // back to default

	return c
}

////////////////////////////////////////////////////////////////////////////////////////
// Helpers
////////////////////////////////////////////////////////////////////////////////////////

func envOrDefault(key, fallback string) string {
	if val := strings.TrimSpace(os.Getenv(key)); val != "" {
		return val
	}
	return fallback
}

func waitForMasterFunding(master *Account, chain common.Chain, timeout time.Duration, minAmount sdk.Uint) {
	client, ok := master.ChainClients[chain]
	if !ok {
		log.Warn().Stringer("chain", chain).Msg("no chain client found for chain, skipping funding wait")
		return
	}

	log.Info().Stringer("chain", chain).Msg("waiting for master account to be funded")
	deadline := time.Now().Add(timeout)
	for {
		account, err := client.GetAccount(nil)
		if err == nil {
			for _, coin := range account.Coins {
				if coin.Asset.IsGasAsset() {
					if minAmount.IsZero() && coin.Amount.GT(sdk.ZeroUint()) {
						log.Info().Stringer("chain", chain).Msg("master account funded")
						return
					}
					if !minAmount.IsZero() && coin.Amount.GTE(minAmount) {
						log.Info().
							Stringer("chain", chain).
							Stringer("have", coin.Amount).
							Stringer("need", minAmount).
							Msg("master account funded")
						return
					}
					if !minAmount.IsZero() {
						log.Info().
							Stringer("chain", chain).
							Stringer("have", coin.Amount).
							Stringer("need", minAmount).
							Msg("waiting for master account funding")
					}
				}
			}
		} else {
			log.Debug().Stringer("chain", chain).Err(err).Msg("failed to get master account; retrying")
		}

		if time.Now().After(deadline) {
			log.Fatal().Stringer("chain", chain).Msg("timed out waiting for genesis funding")
		}
		time.Sleep(5 * time.Second)
	}
}

func fundUserChainAccounts(master *Account, users []*Account, chain common.Chain, amount sdk.Uint) {
	// ZEC: zebra mines regtest blocks slowly, so user funding can race ahead of coinbase
	// maturity (100 blocks) and be rejected with "immature transparent coinbase spend",
	// silently leaving users unfunded. Gate funding on the master having enough *mature*
	// coinbase balance to cover every user (plus headroom for fees/change).
	if chain.Equals(common.ZECChain) && len(users) > 0 {
		client, ok := master.ChainClients[chain]
		if !ok {
			log.Fatal().Msg("missing master ZEC client")
		}
		if err := waitForZECWarmup(client.GetHeight, 15*time.Minute, time.Now, time.Sleep); err != nil {
			log.Fatal().Err(err).Msg("failed waiting for ZEC miner warm-up")
		}
		perUser := amount.Add(sdk.NewUint(common.One)) // +1 ZEC headroom per user for fees/change
		required := perUser.MulUint64(uint64(len(users)))
		waitForZECMaturity(master, required, 15*time.Minute)
	}
	for _, user := range users {
		fundUserChainAccount(master, user, chain, amount)
	}
}

// waitForZECMaturity blocks until the ZEC master/faucet has accumulated enough mature
// (spendable) coinbase balance to fund all users. See fundUserChainAccounts for why this
// is needed under zebra's slow regtest mining.
func waitForZECMaturity(master *Account, required sdk.Uint, timeout time.Duration) {
	client, ok := master.ChainClients[common.ZECChain]
	if !ok {
		log.Warn().Msg("no ZEC chain client for master, skipping ZEC maturity wait")
		return
	}
	zecClient, ok := client.(*utxo.Client)
	if !ok {
		log.Warn().Msg("master ZEC client is not a *utxo.Client, skipping ZEC maturity wait")
		return
	}

	log.Info().Stringer("need", required).Msg("waiting for ZEC master mature coinbase balance")
	deadline := time.Now().Add(timeout)
	for {
		mature, err := zecClient.GetMatureZECBalance()
		switch {
		case err != nil:
			log.Debug().Err(err).Msg("failed to get ZEC mature balance; retrying")
		case sdk.NewUint(mature).GTE(required):
			log.Info().Uint64("have", mature).Stringer("need", required).Msg("ZEC master mature coinbase balance ready")
			return
		default:
			log.Info().Uint64("have", mature).Stringer("need", required).Msg("waiting for ZEC coinbase maturity")
		}
		if time.Now().After(deadline) {
			log.Fatal().Stringer("need", required).Msg("timed out waiting for ZEC coinbase maturity")
		}
		time.Sleep(5 * time.Second)
	}
}

func fundUserChainAccount(master, user *Account, chain common.Chain, amount sdk.Uint) {
	// Check if the chain client exists in the map
	client, ok := master.ChainClients[chain]
	if !ok {
		log.Warn().Stringer("chain", chain).Msg("no chain client found for chain, skipping funding")
		return
	}

	// build tx
	addr, err := user.GetAddress(chain)
	if err != nil {
		log.Error().Err(err).Stringer("chain", chain).Msg("failed to get address, skipping funding")
		return
	}

	from, err := master.GetAddress(chain)
	if err != nil {
		log.Error().Err(err).Stringer("chain", chain).Msg("fail to get address for master pubkey")
		return
	}

	tx := SimTx{
		Chain:     chain,
		ToAddress: addr,
		Coin:      common.NewCoin(chain.GetGasAsset(), amount),
		Memo:      fmt.Sprintf("SIMULATION:%s", user.Name()),
	}

	// sign tx (with a small retry loop for DASH while wallet rescan catches up)
	maxAttempts := 1
	if chain.Equals(common.DASHChain) {
		maxAttempts = 5
	}

	var signed []byte
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			time.Sleep(2 * time.Second)
		}

		log.Debug().
			Stringer("chain", chain).
			Stringer("from", from).
			Stringer("to", tx.ToAddress).
			Str("amount", amount.String()).
			Int("attempt", attempt).
			Msg("signing funding transaction")

		signed, err = client.SignTx(tx)
		if err == nil {
			break
		}

		if attempt == maxAttempts {
			if chain.Equals(common.ZECChain) {
				log.Fatal().Err(err).Msg("failed to sign ZEC funding transaction")
			}
			log.Error().Err(err).Stringer("chain", chain).Msgf("failed to sign master tx, skipping funding: %s → %s (%d)", from, tx.ToAddress, tx.Coin.Amount.Uint64())
			return
		}

		log.Warn().
			Err(err).
			Stringer("chain", chain).
			Stringer("from", from).
			Stringer("to", tx.ToAddress).
			Int("attempt", attempt).
			Msg("retrying funding transaction signing")
	}

	// broadcast tx
	log.Debug().
		Stringer("chain", chain).
		Msg("broadcasting funding transaction")

	txid, err := client.BroadcastTx(signed)
	if err != nil {
		if chain.Equals(common.ZECChain) {
			log.Fatal().Err(err).Msg("failed to confirm ZEC funding broadcast")
		}
		log.Error().Err(err).
			Str("account", user.Name()).
			Stringer("chain", chain).
			Stringer("address", addr).
			Stringer("from", from).
			Str("amount", amount.String()).
			Msg("failed to broadcast funding tx, skipping funding")
		return
	}

	amountFloat := float64(amount.Uint64()) / float64(common.One)
	log.Info().
		Str("txid", txid).
		Str("account", user.Name()).
		Stringer("chain", chain).
		Stringer("from", from).
		Stringer("to", addr).
		Str("amount", fmt.Sprintf("%08f", amountFloat)).
		Msg("account funded successfully")
}

func fundUserMayaAccount(master, user *Account) {
	masterMayaAddress, err := master.GetMayaAddress()
	if err != nil {
		log.Fatal().Err(err).Msg("failed to get master maya address")
	}

	// skip seeding user if mayachain account has balance
	userMayaAddress, err := user.GetAddress(common.BASEChain)
	if err != nil {
		log.Fatal().Err(err).Msg("failed to get user maya address")
	}
	coins, _ := mayanode.GetBalances(userMayaAddress)
	if len(coins) > 0 {
		log.Info().Str("account", user.Name()).Msg("user has cacao, skipping seed")
		return
	}

	// seed mayachain account
	userMayaAccAddress, err := user.GetMayaAddress()
	if err != nil {
		log.Fatal().Err(err).Msg("failed to get user maya address")
	}
	seedAmount := sdk.NewInt(1000000 * common.One) // zlyzol: added 3 zeros
	seedAmountFloat := float64(seedAmount.Uint64()) / float64(common.One)
	tx := &ttypes.MsgSend{
		FromAddress: masterMayaAddress,
		ToAddress:   userMayaAccAddress,
		Amount:      sdk.NewCoins(sdk.NewCoin("cacao", seedAmount)),
	}
	mayaTxid, err := master.Mayachain.Broadcast(tx)
	if err != nil {
		log.Fatal().Err(err).Msg("failed to broadcast tx")
	}
	log.Info().
		Stringer("txid", mayaTxid).
		Str("account", user.Name()).
		Stringer("chain", common.BASEChain).
		Stringer("address", userMayaAccAddress).
		Str("amount", fmt.Sprintf("%08f", seedAmountFloat)).
		Msg("account funded")
}
