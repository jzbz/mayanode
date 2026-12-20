# Mimir Abilities

## Tx Out

`OutboundTransactionFee`: Amount of rune to withhold on all outbound transactions (1e8 notation)
`TokenOutboundMaxGasMultiplier`: Gas headroom (x scheduled MaxGas) a signer may spend on a non-gas-asset outbound such as an ERC20 transfer. Bifrost signs with it and consensus slashes beyond it (default 3)
`AggregatorOutboundMaxGasMultiplier`: Same headroom for aggregator swap-outs (default 10)
`MAXGAS-<CHAIN>`: Absolute cap on the gas an EVM outbound may spend, in 1e8 units of the chain's gas asset; a signer that spends at or above it while the scheduled MaxGas was lower is slashed. Unset uses the built-in cap (ETH, ARB and BSC 50000000 = 0.5 of the gas asset, AVAX 100e8). BSC launches with `MAXGAS-BSC=1000000` (0.01 BNB); a normal BSC outbound costs about 1e-5 BNB
`VaultTokenGasReserve`: Read from 1.136.0. When above `0` (default `0`, off), vault selection for a newly scheduled outbound that does not already name a vault keeps gas for a vault's tokens. Choosing a vault for a gas-asset outbound (for example ETH on ETH or ARB) leaves `VaultTokenGasReserve` x the chain's max gas per non-gas token the vault holds on that chain, so a large gas-asset outbound cannot leave the vault's tokens without gas to send them. In that selection, available balances also subtract every pending outbound on the chain, not only those of the same asset, so a token outbound's gas check counts gas already committed to queued gas-asset outbounds. When no set of vaults can fill an outbound that way, or doing so would split off a part the outbound fee would consume, selection runs exactly as with the Mimir off: no reserve, and only pending outbounds of the same asset subtracted. Outbounds that already name a vault (refunds kept on the observed vault, churn migrations), rescheduled outbounds and Ragnarok outbounds keep their existing selection. `0` turns both off

### Scheduled Outbound

`MaxTxOutOffset`: Max number of blocks a scheduled outbound transaction can be delayed
`MinTxOutVolumeThreshold`: Quantity of outbound value (in 1e8 rune) in a block before its considered "full" and additional value is pushed into the next block
`TxOutDelayMax`: Maximum number of blocks a scheduled transaction can be delayed
`TxOutDelayRate`: Rate of which scheduled transactions are delayed

## Swapping

`HaltTrading`: Pause all trading
`Halt<chain>Trading`: Pause trading on a specific chain
`MaxSwapsPerBlock`: Artificial limit on the number of swaps that a single block with process
`MinSwapsPerBlock`: Process all swaps if the queue is equal to or smaller than this number

### Synths

`MaxSynthPerAssetDepth`: The amount of synths allowed per pool relative to the pool depth
`BurnSynths`: Enable/Disable burning synths
`MintSynths`: Enable/Disable minting synths
`VirtualMultSynths`: The amount of increase the pool depths for calculating swap fees of synths

## LP Management

`PauseLP`: Pauses the ability for LPs to add/remove liquidity
`PauseLP<chain>`: Pauses the ability for LPs to add/remove liquidity, per chain
`MaximumLiquidityCacao`: Max cacao capped on the pools

### Impermanet Loss Protection

`FullImpLossProtectionBlocks`: Number of blocks before an LP gets full imp loss protection
`ILP-DISABLED-<asset>`: Enable/Disable imp loss protection per asset

## Chain Management

`HaltChainGlobal`: Pause all chains (chain clients)
`Halt<chain>Chain`: Pause a specific blockchain via mimir or detected double-spend. It stops bifrost observing the chain, but a churn only checks halts on chains the active vaults already hold, so it does not block the churn that first adds the chain to the vaults. BSC launches with `HaltBSCChain=1` and `HaltBSCTrading=1`, set before the 1.136.0 release ([`chains/bsc.md`](./chains/bsc.md))
`SolvencyHalt<chain>Chain`: Solvency checker auto halts chain. Chain will be auto un-halted once solvency is regained
`NodePauseChainGlobal`: Individual node controlled means to pause all chains
`NodePauseChainBlocks`: Number of block a node operator can pause/resume the chains for
`SkipSignerCache<chain>`: Read by Bifrost only. When positive, a node may re-sign an outbound whose signer-cache entry is older than `bifrost.chains.<chain>.signer_cache_expiry` (default 72h), but only if the chain reports the recorded broadcast as definitively absent; RPC errors and unclear replies keep the entry. Unset or 0 = signed outbounds are never re-signed. From 1.136.0 an operational mimir (`OperationalVotesMin` node votes, or the admin); before, set by admin or a node supermajority. Ported from THORNode !4770
`SOLAnchorMarginSeconds`: Read by Bifrost only (from 1.136.0), at the outbound's keysign height. Seconds the SOL consensus blockhash target steps back from that height's block time; the margin is part of the signed bytes, so every node reads the committed value at the keysign height (a reply that does not prove that height keeps the outbound for retry). Unset or `<= 0` = the compiled default (7 s); other values are clamped to [4, 30]. Not an operational mimir: set by admin or a node supermajority. See [`chains/solana.md`](./chains/solana.md#blockhash-anchor-margin). Adapted from THORNode !5128
`ZECSaplingOutputsDisabled`: From network version 1.135.5. When positive, ZEC outbounds are paid on a transparent receiver only: a unified address is paid on its transparent receiver instead of its Sapling one, and a destination without one (a Sapling address, or a unified address without a transparent receiver) is refused. Swaps, LP adds, MAYAName ZEC aliases, trade-account and LP withdrawals to such a destination are refused or refunded, refunds fall back to a transparent sender (else the treasury), and outbounds queued before the switch that cannot be paid are recovered (reverse swap, MAYAName owner or treasury) once the observed ZEC height is 50 blocks past the switch. Bifrost reads the value at the outbound's MAYA height and also refuses shielded outputs while it is on at the latest height. Admin only and one-way: node votes are refused from 1.135.5, an admin set stores the observed ZEC height and admin-locks the key, and it can then be neither changed nor deleted; a value from before 1.135.5 is ignored. Set it at the mainnet NU8 activation: from NU8, ZIP 219 makes a Sapling output funded from the transparent vault consensus-invalid. Unset or `<= 0` = the receiver order of the network version (Sapling first). See [`chains/zcash.md`](./chains/zcash.md#nu8-sapling-outputs-disabled)

TRON (from 1.136.0) uses the generic keys: `HaltTRONChain`, `SolvencyHaltTRONChain`, `HaltTRONTrading`, `HaltSigningTRON`, `StopSolvencyCheckTRON`. TRON has no `MaxConfirmations-TRON` (bifrost scans irreversible blocks). The TRC20 `fee_limit` cap is bifrost configuration, not a mimir. `SkipSignerCacheTRON` (operational, read by bifrost only) has a TRON-specific meaning: TRON does not use `signer_cache_expiry` (a record expires with its transaction), and signs an outbound again without the mimir when its attempt is proven failed on the solidified chain. The mimir is the escape hatch for an outbound skipped because its expired attempt is in no TRON index (`tron_attempt_unknown`): while it is positive, such an attempt is treated as absent and the outbound is signed again; set it back to 0 once the outbound is signed. This is THORNode develop's rule (with the mimir set, an expired attempt that is not found is signed again), not THORNode !5310's, where the mimir still gates every re-sign but only a proven failure re-signs. See `docs/chains/tron.md` for the launch, USDT-blacklist and signer-cache runbooks.

### Inbound Confirmations (UTXO chains)

`ConfMultiplierBasisPoints-<chain>`: Scales the value one block secures in the confirmation count of BTC, ZEC and BCH inbounds (lower is stricter). For BTC and ZEC, 10000 = the coinbase value (block subsidy plus fees) of the deposit's block per block; for BCH, 10000 = the block subsidy alone per block (fees are left out because the deposit block's miner sets them). Recommended for BCH at launch: `ConfMultiplierBasisPoints-BCH=5000`
`MaxConfirmations-<chain>`: Caps the confirmation count of an inbound. Recommended for BCH at launch: `MaxConfirmations-BCH=72`. BCH inbounds never wait fewer than `bifrost.chains.bch.min_confirmations` blocks (6), whatever the mimirs, and quotes use the same floor

### Solvency Checker

`StopSolvencyCheck`: Enable/Disable Solvency Checker
`StopSolvencyCheck<chain>`: Enable/Disable Solvency Checker, per chain
`PermittedSolvencyGap`: The amount of funds permitted to be "insolvent". This gives the network a little bit of "wiggle room" for margin of error

### Over-Solvency Sweep (v1.133.0+)

`OverSolvencyToTreasuryBps`: Basis points of over-solvent surplus swept to the treasury address per interval. 0 = disabled globally (default). Overridable per-asset via the per-asset key below. Clamped to [0, 10_000]
`OSTBps-<CHAIN>-<SYMBOL>`: Per-asset override for the above. Same [0, 10_000] clamp. Takes precedence over the global constant when set
`OverSolvencyCheckInterval`: Blocks between sweep executions (default 3600 ≈ 6h at 6s/block). 0 disables the sweep. The sweep counts unsigned outbounds over the signing window (back to the last height LackSigning processed) and forward to `MaxTxOutOffset + TxOutDelayMax`, each floored at its constant default; if either is raised above its default and later lowered, pause the sweep until items scheduled under the larger value have left the queue
`OverSolvencyToTreasuryMaxSlipBps`: **Maya-original (no thornode analog).** Deterministic per-swap slip cap for the oversolvency sweep, expressed as basis points of the pool spot output tolerated as slippage. TradeTarget = spotOut × (10000 − MaxSlipBps) / 10000 at enqueue. Default 2000 = up to 20% realized slip accepted. Clamped [0, 10_000]. 10000 = no guard (any output accepted); 0 = strict (any slip rejects). Bitol review !857 2026-09-24
`OverSolvencyMaxPoolDepthBps`: **Maya-original (no thornode analog).** Per-interval per-asset swap-size cap: swapAmount ≤ MaxPoolDepthBps × pool.BalanceAsset / 10000. Default 500 = up to 5% of pool depth per interval. Clamped [0, 10_000]. Combined with the slip cap this bounds worst-case sandwich extraction even for very large surpluses. Bitol review !857 2026-09-24

## Node Management

`MaximumBondInRune`: Sets an upper cap on how much a node can bond
`MinimumBondInCacao`: Sets a lower bound on bond for a node to be considered to be churned in

### Yggdrasil Management

`YggFundLimit`: Funding limit for yggdrasil vaults (percentage)
`YggFundRetry`: Number of blocks to wait before attempting to fund a yggdrasil again
`StopFundYggdrasil`: Enable/Disable yggdrasil funding

## Churning

`AsgardSize`: Defines the number of members to an Asgard vault
`MinSlashPointsForBadValidator`: Min quantity of slash points needed to be considered "bad" and be marked for churn out
`BondLockupPeriod`: Lockout period that a node must wait before being allowed to unbond
`ChurnInterval`: Number of blocks between each churn
`HaltChurning`: Pause churning
`DesiredValidatorSet`: Max number of validators
`FundMigrationInterval`: Number of blocks between attempts to migrate funds between asgard vaults during a migration
`NumberOfNewNodesPerChurn`: Number of targeted additional nodes added to the validator set each churn
`MaxNodeToChurnOutForLowVersion`: Max number of validators to churn out for low version each churn

## Economics

`IncentiveCurve`: The split between nodes and LPs while the balance is optimal
`MaxAvailablePools`: Maximum number of pools allowed on the network. Gas pools are excluded from this
`MinRunePoolDepth`: Minimum number of cacao to be considered to become active
`PoolCycle`: Number of blocks the network will churn the pools (add/remove new available pools)
`StagedPoolCost`: Number of cacao (1e10 notation) that a stage pool is deducted on each pool cycle.
`MinimumPoolLiquidityFee`: Minimum liquidity fee an active pool should accumulate to avoid being demoted, set to 0 to disable demote pool based on liquidity fee
`MaximumLPBondedNodes`: Maximum number of nodes that each lp can bond units to, set to 0 to disable the restriction

### MayaFund Distribution

`MinRuneForMayaFundDist`: Minimum CACAO balance the MayaFund module must hold before any distribution is triggered. The distributable amount is floored to the nearest multiple of this value (1e10 notation). Default: 10000000000 (1 CACAO).
`MayaAutoBuyerPerc`: Percentage of total liquidity fees redirected from the Reserve to the MayaAutoBuyer module each block. Default: 1 (1%).
`MayaFundAsgardAutoBuyerPerc`: Of Asgard's proportional MayaFund CACAO share, the percentage forwarded to MayaAutoBuyer; the remainder stays in Asgard. Default: 50 (50%).

### POL Reserve (v1.136.0+)

Each block, swap liquidity fees are split 75% bond/LPs, 10% MayaFund, 5% CACAOPool, 1% MayaAutoBuyer, 4% Reserve and 5% `pol_reserve`. The `pol_reserve` module adds its CACAO to one pool per block as protocol owned liquidity. It picks the eligible pool with the highest liquidity fees over the last pool cycle relative to its CACAO depth. Deployment is add-only.

`POLReserveSystemIncomeBps`: Basis points of total liquidity fees moved to the `pol_reserve` module each block, taken from the bond/LP share. Capped at 8000. 0 disables the share and returns it to bond/LPs. Default: 500 (5%).
`POLReserveMaxDeployment`: Maximum CACAO (1e10 notation) the `pol_reserve` module adds to one pool per block. 0 disables deployment; the share still accrues in the module. Default: 1000000000000 (100 CACAO).
`POLReserveWhitelist-<CHAIN>-<SYMBOL>`: Set to 1 to make a non-gas pool (for example a stablecoin pool) eligible. Gas asset pools are eligible by default.
`POLReserveBlacklist-<CHAIN>-<SYMBOL>`: Set to 1 to exclude a pool. Overrides the whitelist.

### Affiliate Revenue Share (v1.136.0+)

Swap liquidity fees are attributed to the first affiliate in the swap memo when it is an existing MAYAName with a positive `REVSHARE-<mayaname>` mimir. At the end of the block the Reserve pays that MAYAName its share of the attributed fees. The CACAO goes to the MAYAName's affiliate collector, which swaps it to the preferred asset or releases it like any other affiliate fee. The payout comes off the top: the 75/10/5/1/4/5 split above works on the fees left after it. Internal affiliate fee conversion swaps are not attributed. Each attributed MAYAName emits a `rev_share` event per block.

`REVSHARE-<mayaname>`: Basis points of the attributed liquidity fees paid to the MAYAName. Operational mimir. Capped at 5000 (50%). A value of 0 or higher needs an existing MAYAName; a negative value deletes the key. MAYANames containing `+` cannot be used, because mimir keys allow only letters, digits, `-` and `_`.

## Miscellaneous

`DollarInRune`: Manual override of amount of rune in a dollar. Used for metrics data collection
`MAYANames`: Enable/Disable MAYANames
`TNSRegisterFee`: TNS registration fee of new names
`TNSFeePerBlock`: TNS cost per block to retain ownership of a name
`ArtificialRagnarokBlockHeight`: Triggers a chain shutdown and ragnarok
`NativeTransactionFee`: The cacao fee for a native transaction (gas cost in 1e10 notation)
`ScheduledMigration`: Block height at which the registered scheduled migration body runs, exactly once. Set to `<= 0` (or unset, default `-1`) to disable. Decouples migrations that need to enqueue outbounds from upgrade boundaries — see [`scheduled-migration.md`](./scheduled-migration.md) for the full operator runbook before setting this key.

### Router Upgrading (DO NOT TOUCH!)

#### Old keys (pre 1.94.0)

`MimirRecallFund`: Recalls Chain funds, typically used for router upgrades only
`MimirUpgradeContract`: Upgrades contract, typically used for router upgrades only

#### New keys (1.94.0 and on)

`MimirRecallFund<CHAIN>`: Recalls Chain funds, typically used for router upgrades only
`MimirUpgradeContract<CHAIN>`: Upgrades contract, typically used for router upgrades only. The first router of a new EVM chain (ARB, BSC) is set with this key and an empty old router; it must be set before the churn that adds the chain to a vault, because a vault records its routers when it is created (from 1.136.0 a keygen leaves a router chain without a router out of the new vault). From 1.136.0 the key is deleted without setting a router when the binary has no new router for the chain; a release that adds a router address must gate it on the network version
