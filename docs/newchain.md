# How to add a new chain

On a high level, this is how MAYAChain interact with external chains

![images/newchain.png](images/newchain.png)

For those chains that using cosmos sdk, and has IBC enabled, should be able to integrate with MAYAChain using IBC, at the moment, IBC is not enabled on MAYAChain yet.

In order to add a new chain to MAYAChain, there are a few changes you will need to make.

- MAYANode changes
- Bifrost changes
- Node launcher changes
- xchainjs changes

Note: At the moment, MAYAChain only support ECDSA keys, ED25519 will be supported in the near future.

## MAYANode changes

There are some changes need to be made in MAYANode, detail as following

| file                                         | func                                                                       | logic                                                                                                                                                       |
| -------------------------------------------- | -------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| common/address.go                            | func NewAddress(address string) (Address, error)                           | Add logic to parse an address                                                                                                                               |
| common/chain.go                              | func (c Chain) GetGasAsset() Asset                                         | Return gas asset for the chain                                                                                                                              |
| common/chain.go                              | define a chain variable at the top                                         | like https://gitlab.com/mayachain/mayanode/-/blob/develop/common/chain.go#L22                                                                               |
| common/gas.go                                | func UpdateGasPrice(tx Tx, asset Asset, units []cosmos.Uint) []cosmos.Uint | add logic in regards to how to update gas                                                                                                                   |
| common/asset.go                              | define an asset                                                            | like https://gitlab.com/mayachain/mayanode/-/blob/develop/common/asset.go#L22                                                                               |
| common/pubkey.go                             | func (pubKey PubKey) GetAddress(chain Chain) (Address, error)              | add logic to get address from a public key. Required: observed txs on a chain with no derivation are dropped (x/mayachain/observed_vault_address_filter.go) |
| build/docker/components/newchain.yml         |                                                                            | docker composer file to run the chain client , run it in regtest mode , so as the client will be used for mocknet test                                      |
| build/docker/components/validator.yml        |                                                                            | Update the files according to run chain client in docker composer, used it for test purpose                                                                 |
| build/docker/components/validator.linux.yml  |                                                                            |                                                                                                                                                             |
| build/docker/components/standalone.base.yml  |                                                                            |                                                                                                                                                             |
| build/docker/components/standalone.linux.yml |                                                                            |                                                                                                                                                             |

## Chain activation

MAYAChain upgrades by rolling binaries (the network version is the lowest version of the active validators), so
for a while old and new binaries process the same blocks. Versioned code (handlers, memo parsing,
`NewAddress(addr, version)`, `ValidateBasicVersioned(version)`) already runs per network version, so every binary
executes the same code for it. The risk is in unversioned code: the `common.Chain` predicates (`GetGasAsset`,
`IsEVM`, `PubKey.GetAddress`, `NewTxID`, ...), the no-argument `msg.ValidateBasic()` entry point and loops over
`common.AllChains`. There a new `case <Chain>:` is live at every network version, so a new binary must behave
exactly like an old one for the new chain until the network version reaches the chain's activation version.

Anyone can reach that code: a user memo that names the chain, dust sent to the vault's address on the new chain, or
one upgraded bifrost posting an observation is enough. The difference appears inside `DeliverTx`, so the app hash
differs at that height and consensus splits, not only sync: with at least 1/3 of the voting power on old binaries
the chain halts, and with more than 2/3 on new binaries the validators still on old binaries fork off. A replay of
old blocks by a new binary is the second failure mode (see "Never remove an entry" below).

### 1. Add the chain to the activation table

Add the chain to `chainActivationVersions` in [common/chain_activation.go](../common/chain_activation.go) with the
version that activates it (the release that adds the chain). Never remove an entry: replaying from genesis needs it
for every block before the activation.

- `Mgrs.BeginBlock` publishes the network version every block (`common.SetNetworkVersion`), before any tx runs.
  `app.New` also publishes the version of the loaded state at startup, so CheckTx and queries served after a
  restart, before the first new block, do not see an activated chain as inactive.
- Only the mayanode app enforces the table (`common.EnableChainActivation` in `app.New`). Bifrost, the CLI, tools
  and unit tests of other packages never enable it, so for them every chain is active.
- `Chain.IsActivated()` is `true` when enforcement is off or the chain is not in the table, `false` when enforcement
  is on and no version has been published yet (fail closed: InitChain, `mayanode export`), and otherwise
  `network version >= activation version`.

### 2. Guard every new case in unversioned code

Every new `case <Chain>:` in an unversioned `common` predicate is reached only when `c.IsActivated()`; while the
chain is inactive the predicate returns exactly what it returns for an unknown chain (`Chain("ZZZ")`): the `default`
branch, or "not a member" for list functions, which filter inactive chains out. This covers at least:

- `common/chain.go`: `GetEVMChains`, `GetUTXOChains`, `GetSigningAlgo`, `GetGasAsset`, `GetGasUnits`,
  `GetGasAssetDecimal`, `DustThreshold`, `AddressPrefix`, `MaxMemoLength`, `ApproximateBlockMilliseconds`, `IsEVM`;
- `common/asset.go`: `ShortCode`;
- `common/pubkey.go`: `GetAddress`, which must return `NoAddress, nil` **before** reading its cache;
- `common/tx.go`: `NewTxID`.

Unversioned `x/mayachain` code with explicit cases for the new chain must also check `IsActivated()`, or move into
code gated on the activation version. Versioned functions (`NewAddressV136`, `IsChainV136`, ...) are already safe.
`common.AllChains` is a plain list: consensus code that iterates it must skip chains that are not activated (see
`migrateLegacy1e8TransactionFeeRate`), so a replay of an old block computes what the old binary computed.

Required tests, per chain:

- with enforcement on at the version before activation, every predicate above returns for the new chain what it
  returns for `Chain("ZZZ")`;
- `MsgObservedTxIn` and `MsgObservedTxOut` for the chain fail `ValidateBasic` with `ErrUnknownRequest` (code 6)
  before activation and pass at the activation version;
- a regression suite that pins the genesis node versions below the activation version, asserts the old behaviour,
  then raises the versions with `tx-version` and asserts the new one.

Tests that enable enforcement change process-wide state: reset it when the test ends.

### 3. Bifrost

Bifrost compares MAYAChain's `/mayachain/version` with `common.ChainActivationVersion` and fails closed when it
cannot read the version. Until the chain is activated, the shared block scanner does not scan it (blocks or
mempool) and keeps its scan position, the observer holds its observations and drops its errata, no exinfo
(solvency) reports are sent, `PostNetworkFee` refuses it, and keygen leaves it out of the vault's chain list.
A keygen vote cannot be corrected, so when the version cannot be read keygen retries the lookup for up to five
minutes and then sends no vote, instead of leaving the chain out. Errata are saved in the observer's LevelDB and
retried every MAYAChain block (also after a restart) until the MAYAChain tx carrying this node's vote is committed,
the lookup says the chain is inactive, or MAYANode says they no longer apply (this node is not active, or the tx is
already reverted). A vote is sent again only when its tx failed in its block or is still in no block 10 MAYAChain
blocks after the broadcast, at most 3 times; then the errata is dropped with an error log.
A chain client with its own scanner (not `bifrost/blockscanner`) must call `mayaclient.IsChainActivated` before
scanning or posting anything. Ship the chain's default bifrost configuration with `disabled: true`.

### EVM chains

An EVM chain on the generic client (`bifrost/pkg/chainclients/evm`, see BSC in [chains/bsc.md](chains/bsc.md))
also needs: its chain id per network in `shared/evm/chain_id.go` (every mocknet id distinct) and
`expected_chain_id` in the default config; a `finality` rule in the default config; the chain in
`getRouterChains` for the activation version, with its router set by `MimirUpgradeContract<CHAIN>` before the
churn that adds it (from 1.136.0 a keygen leaves a router chain without a chain contract out of the vault); a
versioned token list (empty below the activation version); and a mocknet node with its own chain id.

### 4. Launch runbook

1. Before any image containing the chain is published, admin-set the mimir `Halt<CHAIN>Chain=1`. Bifrost already
   pauses scanning on it.
2. Node-launcher ships the new daemon disabled (`BIFROST_CHAINS_<CHAIN>_DISABLED=true`) until `/mayachain/version`
   reports `current` at or above the activation version.
3. After activation, a churn creates vaults that include the chain (keygen supermajority). Then unhalt the chain,
   then trading.

At the upgrade height (the first block where the network version is the new release, 1.136.0 for this stack) the
store migration runs, so old binaries must stop there. A node still on 1.135.x exits at that height (exit code 10).
Do not let it auto-restart on that binary: binaries before 1.136.0 load the network version only after the store
migration in the first block after a start, so an old binary restarted at that height applies the block without
stopping and diverges from the network. Upgrade it first, then start it. A previous-release node that
already applied the upgrade height must run `mayanode rollback` (one height) or resync before it starts on the new
binary.

## Node launcher changes

Node launcher is the repository used to launch MAYAChain node, [https://gitlab.com/mayachain/devops/node-launcher.git](https://gitlab.com/mayachain/devops/node-launcher.git)

1. Create a new folder under the root folder, like "newchain-daemon"
2. Add new helm chart to run the chain client daemon
3. Make sure the autoscaling capabilities are still enough on the max nodes configuration.

## Bifrost changes

Bifrost is a key component in MAYAChain, it is a bridge between MAYAChain and external chains

1. First, create a new folder under bifrost\pkg\chainclients
1. Implement interface `ChainClient` interface, refer to [here](../bifrost/pkg/chainclients/chainclient.go)

```go
// ChainClient is the interface that wraps basic chain client methods
//
// SignTx       signs transactions
// BroadcastTx  broadcast transactions on the chain associated with the client
// GetChain     get chain
// GetHeight    get chain height
// GetAddress   gets address for public key pool in chain
// GetAccount   gets account from mayaclient in cain
// GetConfig    gets the chain configuration
// GetConfirmationCount given a tx in , return the number of blocks it need to wait for confirmation
// ConfirmationCountRead given a tx in , return true/false to indicate whether the tx in is ready to be confirmed
// IsBlockScannerHealthy return true means the blockscanner is healthy ,false otherwise
// Start
// Stop
type ChainClient interface {
 SignTx(tx stypes.TxOutItem, height int64) ([]byte, error)
 BroadcastTx(_ stypes.TxOutItem, _ []byte) (string, error)
 GetHeight() (int64, error)
 GetAddress(poolPubKey common.PubKey) string
 GetAccount(poolPubKey common.PubKey) (common.Account, error)
 GetAccountByAddress(address string) (common.Account, error)
 GetChain() common.Chain
 Start(globalTxsQueue chan stypes.TxIn, globalErrataQueue chan stypes.ErrataBlock)
 GetConfig() config.ChainConfiguration
 GetConfirmationCount(txIn stypes.TxIn) int64
 ConfirmationCountReady(txIn stypes.TxIn) bool
 IsBlockScannerHealthy() bool
 Stop()
}
```

1. implement interface [BlockScannerFetcher](../bifrost/blockscanner/blockscanner.go) in the chain client you implement

```go

// BlockScannerFetcher define the methods a block scanner need to implement
type BlockScannerFetcher interface {
    // FetchMemPool scan the mempool
    FetchMemPool(height int64) (types.TxIn, error)
    // FetchTxs scan block with the given height
    FetchTxs(height int64) (types.TxIn, error)
    // GetHeight return current block height
    GetHeight() (int64, error)
}

```

1. update bifrost/pkg/chainclients/loadchains.go to initialise new chain client

This is a sample PR to add Kujira support, in MAYANode & bifrost

[https://gitlab.com/mayachain/mayanode/-/merge_requests/130](https://gitlab.com/mayachain/mayanode/-/merge_requests/130)
