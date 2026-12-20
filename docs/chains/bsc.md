---
title: Maya Protocol / BNB Smart Chain
weight: 500
hidden: true
---

BSC is added in 1.136.0. Its chain ticker is `BSC` and its gas asset is `BSC.BNB`
(`common.BNBBEP20Asset`). It is a different chain from the legacy Binance Beacon
chain `BNB` / `BNB.BNB`, which stays in the code unchanged. Do not map the ticker
"BNB" to BSC.

BSC runs on the generic EVM client (`bifrost/pkg/chainclients/evm`), the same one
ARB and AVAX use, and on MAYAChain's router model (MAYAChain_Router 4.1): the
router holds tokens and tracks an allowance per vault.

## Parameters

| Item            | Value                                                                                                                               |
| --------------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| Activation      | network version 1.136.0 (`common/chain_activation.go`)                                                                              |
| Gas units       | `centigwei` (1e7 wei), `gas_price_resolution` 5 (0.05 gwei)                                                                         |
| Dust threshold  | 10_000 (0.0001 BNB); bifrost ignores smaller native inbounds not sent by a vault                                                    |
| Block time      | 450 ms                                                                                                                              |
| Finality        | `finalized` tag (BEP-126 fast finality); 3 confirmations if the RPC does not serve the tag                                          |
| Chain id        | 56, pinned (`expected_chain_id`); bifrost refuses to start on another id                                                            |
| Receipts        | `eth_getBlockReceipts`, one call per block                                                                                          |
| Token whitelist | Binance-Peg USDT `0x55d398326f99059fF775485246999027B3197955`, USDC `0x8AC76a51cc950d9822D68b83fE1Ad97B32Cd580d` (both 18 decimals) |
| Aggregators     | none                                                                                                                                |
| Short codes     | none                                                                                                                                |
| Max gas         | `MaxBSCGas` 0.5 BNB; launch with `MAXGAS-BSC=1000000` (0.01 BNB)                                                                    |
| LP bonding      | BSC pools are not bondable in 1.136.0                                                                                               |
| Yggdrasil       | not supported (Yggdrasil funding is stopped on mainnet)                                                                             |

## Activation

Until the network version reaches 1.136.0 every chain predicate in `common`
answers for BSC as for a chain the binary does not know: BSC is not an EVM chain,
has no gas asset, and a vault has no BSC address. A BSC observation therefore fails
`ValidateBasic` with code 6 on old and new binaries alike. Bifrost does not scan,
observe, post fees or join a keygen for BSC before 1.136.0, even when enabled.

From 1.136.0:

- BSC is in the genesis chain list (`SUPPORT_CHAINS_VCURRENT`), the router chains,
  and the token list used for asset matching.
- A keygen leaves BSC out of the new vault while BSC has no chain contract (router),
  so no vault holds BSC without a router.
- `migrateStoreV136` removes the BSC.BNB pool that mainnet created before BSC was
  supported (Staged, zero balances, 0.002 CACAO pending from one LP) and refunds the
  pending CACAO to the LP.

## Launch runbook

1. Before the 1.136.0 release is published and before any operator enables BSC,
   set `HaltBSCChain=1` and `HaltBSCTrading=1` and verify both on
   `/mayachain/mimir`; neither is set by default. `HaltBSCChain` is what stops
   bifrost observing BSC (the halt check in `bifrost/blockscanner/blockscanner.go`),
   so deposits sent before the router and the churn are not observed and refunded
   from vaults that cannot sign for BSC yet. It does not block the first BSC churn:
   a churn checks halts only on chains the active vaults already hold
   (`manager_validator_current.go`). Once the vaults hold BSC, it blocks later
   churns until the chain is unhalted (step 9).
2. All validators upgrade; the network version reaches 1.136.0. Bifrost keeps BSC
   idle until then even if `BSC_DISABLED=false`.
3. Verify that `HaltBSCChain=1` and `HaltBSCTrading=1` are still set; keep them until
   the pool is seeded. Clear any stale `HALTBSCCHAINAGG` (before 1.136.0 bifrost
   reported THORChain's BSC halts under that key; mainnet still has it set).
   Verify that `/mayachain/pool/BSC.BNB` no longer returns the stale pool and that
   its LP received the pending CACAO (the upgrade block has a `pending_liquidity`
   withdraw event and a `pool` event with status Suspended). If the pool is still
   there, the nodes logged `fail to remove stale BSC.BNB pool` with the reason;
   keep BSC halted and remove it in the store migration of the router release
   (step 5), which can call `removeStalePendingPoolV136` again.
4. Confirm `StopFundYggdrasil` is set.
5. Deploy MAYAChain_Router 4.1 (`chain/ethereum/contracts/MAYAChain_Router.sol`; the
   hardhat project there has a `bsc` network) and verify it on BscScan. Put its address in `bscNewRouter`
   (`x/mayachain/router_upgrade_info.go`) in a release that gates it on the network
   version: `getChainOldAndNewRouters` returns it only when the version is at least
   that release, so nodes on the previous binary and on the new one write the same
   chain contract. Once the network reaches that version, set
   `MimirUpgradeContractBSC=1` and check `chain_contracts`. From 1.136.0 a
   `MimirUpgradeContractBSC` set while `bscNewRouter` is empty is deleted without
   setting a router; set it again after the router release.
6. Set `MAXGAS-BSC=1000000`.
7. Node operators enable BSC (`BSC_DISABLED=false`, `BSC_HOST`, chain id 56).
8. Churn: the new vaults include BSC with the router.
9. Unhalt the chain (`HaltBSCChain=0`) and trading (`HaltBSCTrading=0`), then seed
   the pool. While trading is halted the seeding add-liquidity is rejected, and its
   BNB stays in the vault without a refund: a refund needs CACAO in the pool.

## User-facing notes

- Smart-contract wallets and relayed senders (account abstraction, EIP-7702
  delegations) must put a refund address in the memo; otherwise refunds go to the
  transaction signer.
- Router 4.1 sends BNB with `send` (2300 gas). If the recipient is a contract that
  cannot receive it, the router returns the BNB to the vault and still emits
  `TransferOut`, so the outbound counts as done. Do not swap to contracts.
- Native inbounds below 0.0001 BNB are ignored.

## Mocknet

The `binance-smart` service runs upstream geth (`ethereum/client-go:v1.16.3`, pinned
by digest) in dev mode on a custom genesis with chain id 1397, distinct from the ETH
(1337) and ARB (412346) mocks so a signature for one mock is never valid on another.
`build/scripts/evm/evm-tool.py --chain BSC` deploys the test token and the router
(`maya-router-bytecode.txt`, compiled from `chain/ethereum/contracts/MAYAChain_Router.sol`
with solc 0.8.13, 2000 optimizer runs). Mocknet bifrost uses 2 confirmations instead
of the `finalized` tag, because geth dev mode finalizes about 32 blocks behind.

## Follow-ups

- Router upgrade that calls the recipient with gas and reverts on failure.
- node-launcher chart (daemon disabled by default) and Midgard support.
