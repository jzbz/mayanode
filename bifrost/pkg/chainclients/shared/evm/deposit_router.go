package evm

import (
	"fmt"
	"strings"

	ecommon "github.com/ethereum/go-ethereum/common"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
)

// VaultRouterLookup is the slice of the pubkey manager the router-origin check needs.
type VaultRouterLookup interface {
	IsValidPoolAddress(addr string, chain common.Chain) (bool, common.ChainPoolInfo)
	GetContract(chain common.Chain, pk common.PubKey) common.Address
}

// CheckDepositRouter rejects an ERC-20 deposit credited to a vault through a router
// that is not that vault's router. ERC-20 deposits sit in the emitting router as the
// vault's allowance, which the vault cannot spend from its own router, so observing
// them would credit an inbound the vault cannot pay out (e.g. an old router after a
// router upgrade, targeting the current vault). depositRouters are the routers whose
// ERC-20 Deposit events the parser credited (GetTxInItemDeposits): the log
// emitter, not tx.To(), because aggregators forward deposits to the router
// internally. Each is checked, since the parser sums deposits from several routers
// into one item. Deposit events the parser ignores are not checked, so an ignored
// event from another router cannot reject a valid deposit.
//
// Native coin (ETH, ARB, AVAX) deposits are not checked: every MAYA router sends
// msg.value straight to the vault before emitting Deposit, so the coins are in the
// vault whichever known router took them, and dropping the observation would leave
// them neither credited nor refunded. THORChain drops cross-router native deposits
// too; MAYA credits them because the funds are spendable by the vault.
//
// Vault-initiated transactions (migrations, router upgrades) legitimately cross
// routers and are not checked. A vault without a router on this chain has nothing
// to compare against and is not checked either.
func CheckDepositRouter(chain common.Chain, item *stypes.TxInItem, depositRouters []ecommon.Address, vaults VaultRouterLookup) error {
	if item == nil || item.To == "" {
		return nil
	}
	if senderIsVault, _ := vaults.IsValidPoolAddress(item.Sender, chain); senderIsVault {
		return nil
	}
	ok, cpi := vaults.IsValidPoolAddress(item.To, chain)
	if !ok {
		return nil
	}
	expected := vaults.GetContract(chain, cpi.PubKey)
	if expected.IsEmpty() {
		return nil
	}
	for _, router := range depositRouters {
		if !strings.EqualFold(router.String(), expected.String()) {
			return fmt.Errorf("deposit to vault %s emitted by router %s, vault router is %s", item.To, router, expected)
		}
	}
	return nil
}
