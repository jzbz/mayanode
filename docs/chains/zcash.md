---
title: Maya Protocol / Zcash
weight: 500
hidden: true
---

This document serves both as an introduction to the integration
project of Zcash/ZEC into Maya Protocol (MP) and a technical feasibility
study. In the first, we describe the architecture of MP and the workflows
for deposit/withdraw and swap.

Next, we'll discuss how to add ZEC as a new chain which will allow
the creation of the liquidity pool ZEC.

We aim to have transparent & shielded ZEC available both as a
source and a destination of a swap.

We'll use Bitcoin as a starting point since ZEC data model and
implementation are closely related (
at least for the transparent addresses).

We'll also discuss how shielded ZEC can be added.

The Zcash implementation is now part of the main repository.

## Overview of Maya Protocol

### DEX

MP is a Decentralized Exchange. The main use case is to
exchange one crypto currency for another. There are multiple
cryptos supported, among which we have Bitcoin, Ethereum, etc.

The goal of the project is to add Zcash, i.e. ZEC, so that
any user can exchange (swap) ZEC for any currency
that MP supports (or vice-versa).

Traditionally, one would have to use the services of an
exchange like Binance. But these exchanges require KYC
and hold your funds. They are
called centralized exchanges (CEX).

### CEX

Users of a CEX place buy or sell orders on the platform.
The platform continuously attempts to match buy and sell
orders on their price. When it happens, a trade is made
and currency is exchanged between the participants.

### Liquidity Pools

A DEX such as MP does not work with orders. Instead
they use a mechanism based on liquidity pools.

Every trading pool, for example ZEC, is associated
with two assets. Let's say ZEC and BTC.
This allows a user to swap ZEC for BTC.

{{% notice note %}}
The assets are not merged between pairs. BTC in
the ZEC pool is not the same as BTC in the ETH pool.
{{% /notice %}}

Liquidity providers can contribute funds into any of the pools
by sending to the vault. To indicate their intent, a memo
must be attached to the transaction.

In the smoke tests, this action is shown as

```bash
PROVIDER-1 => VAULT ADD:ZEC.ZEC:PROVIDER-1 2.50000000 ZEC.ZEC
```

This adds 2.5 ZEC from the user "PROVIDER-1" into the pool ZEC.

```bash
PROVIDER-1 => VAULT ADD:ZEC.ZEC:PROVIDER-1 1,000.00000000 MAYA.CACAO
```

This add 1000 CACAO to the ZEC pool.

{{% notice note %}}
The pool is named as `<chain>.<asset>`. For Zcash that
has a single asset, we use `ZEC.ZEC` for simplicity.
It could be `ZCASH.ZEC` too.
{{% /notice %}}

### Swaps

To make a swap, a user sends one type of currency
to the vault and receives the other type of currency
in exchange. The system determines dynamically the exchange
rate based on the amount (= depth) in each of currency
of the swap for the given pool.

We denote a swap as

```bash
USER-1 => VAULT SWAP:MAYA.CACAO:USER-1 1.00000000 ZEC.ZEC
```

User 1 sent 1 ZEC to the MP vault and wants to receive
CACAO in return.

### Memos

As you can see, in addition to the sender/receiver/amount
of the transaction, the memo plays an important role
in specifying the purpose.

{{% notice note %}}
In a real memo, the aliases such as "USER-1" is replaced
by an address.
{{% /notice %}}

## Components

Now let's move to the components of MP that makes this
possible in a _decentralized_ and _permission-less_ way.

Like every decentralized crypto project, there are
many nodes, i.e. computers that run the same set of software.
The nodes maintain a common state that varies between project
but is always eventually persisted in a blockchain.

For Bitcoin, the state is the amount of BTC associated with
addresses (or output scripts). Users make transactions
that (if correct) modify the state by moving funds from one
address to another.

In MP, the common state is the amount in the pools
which should track the funds deposited and swapped.
(And also information to track the liquidity providers)

A transaction would add/remove liquidity, or swap assets.
Consensus is reached when enough (67%) of the validating
nodes agree on the transaction.

### Maya blockchain

The MP blockchain is the persistent ledger of every state
change in the MP pools. For example, if someone swaps
by doing

```bash
USER-1 => VAULT SWAP:MAYA.CACAO:USER-1 1.00000000 ZEC.ZEC
```

It will be written in the MP blockchain. Therefore swaps
are not _encrypted_.

{{% notice info %}}
Currently, only transparent Zcash addresses are fully supported. While the codebase includes some initial support for shielded addresses (sapling and orchard), additional work is required to fully enable shielded transactions in production.
{{% /notice %}}

The MP blockchain uses the Tendermint blockchain engine.

{{% notice info %}}
Tendermint employs a Byzantine Fault Tolerance algorithm, which allows
the network to reach consensus even if some of the nodes (less than 33%)
act maliciously or are faulty.
{{% /notice %}}

### Asguard Vault

The vault is where the pools keep the funds. Vaults
use threshold signatures for spending and therefore
their public address is a combination of the signing
entities. They rotate frequently. The system will
automatically migrate funds from one vault to the next.

It is important that users sent funds to the current
vault or their funds will be lost.

A vault is an address. It is not a process or a node.
There is a single public key that is then encoded
in various chains.

In other words, the vault address for Bitcoin and
Zcash have the same public key and public key hash.

{{% notice note %}}
Currently, the currencies use the same elliptic curve
(secp256k1) and the same signing algorithm (ECDSA).

This is a requirement that Zcash fulfills for transparent addresses.
{{% /notice %}}

### MayaNode

Mayanode is the client to the MP blockchain. It is where
the logic for protocol is implemented. Each node runs
the mayanode software. It exposes a REST interface
and is a client to the MP blockchain.

Mayanode is chain agnostic and operates on the grounds
that all currencies work essentially the same way, i.e.
when you exchange 1 ZEC for BTC, it does not matter
what ZEC and BTC are. The only important factors
are the pool depth (and other pool state).

Therefore in the Mayanode code, there is no chain
specific code. There is just the list of chain codes
that the MP supports

#### Adding ZEC

{{% notice note %}}
ZEC must be added to the list of supported chains
in `support_chains_xxxnet_vxxx.go`)
{{% /notice %}}

### Bifrost

Bifrost is a program that runs along with the mayanode
and interfaces with the crypto currency blockchains
like BTC, ETH, etc.

It has chain client code that communicates with the
chain nodes.

For example, in the case of Zcash, we would have

{{< mermaid >}}
sequenceDiagram
zebrad ->> zcash_client: observe zcash network
zcash_client ->> bifrost: wallet, tx parsing
bifrost ->> mayanode: pool event
{{< /mermaid >}}

{{% notice info %}}
The `zcash_client` is a program that bridges
the fullnode Zebra node (`zebrad`) with bifrost.
{{% /notice %}}

There are several functionalities that were
not included in Zcash nodes that `bitcoind` has.
They are going to be emulated by the `zcash_client`.

Moreover, the RPC that the bifrost chain client
uses are bitcoin specific and don't work with
shielded addresses.

{{% notice note %}}
There is a single instance of the bifrost
serving all the chains. It is written
in Go.
{{% /notice %}}

## Adding ZEC II

The chainclient code is in `pkg/chainclients`

- `loadchains`
- `client`
- `key_sign_wrapper`
- `signer`
- `tss_signable`

```go
type ChainClient interface {
	SignTx(tx stypes.TxOutItem, height int64) ([]byte, []byte, error)
	BroadcastTx(_ stypes.TxOutItem, _ []byte) (string, error)
	GetHeight() (int64, error)
	GetAddress(poolPubKey common.PubKey) string
	GetAccount(poolPubKey common.PubKey, height *big.Int) (common.Account, error)
	GetAccountByAddress(address string, height *big.Int) (common.Account, error)
	GetChain() common.Chain
	OnObservedTxIn(txIn types.TxInItem, blockHeight int64)
	Start(globalTxsQueue chan stypes.TxIn, globalErrataQueue chan stypes.ErrataBlock)
	GetConfig() config.BifrostChainConfiguration
	GetConfirmationCount(txIn stypes.TxIn) int64
	ConfirmationCountReady(txIn stypes.TxIn) bool
	IsBlockScannerHealthy() bool
	Stop()
}
```

and the BlockScanner interface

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

### Zcash Client Implementation

The Zcash client implementation follows the Bitcoin pattern but with key differences to accommodate Zcash's unique features. The implementation is structured as:

- **ZcashClient**: Implements the UTXOClient interface for interacting with zebrad
- **Rust Library**: Core Zcash functions are implemented in Rust and exposed to Go via UniFFI bindings

The client handles these primary responsibilities:

1. **Block and Transaction Observation**: Similar to Bitcoin (GetHeight, FetchTxs, etc.)
2. **Address Management**: Handling of Zcash transparent addresses
3. **Transaction Signing**: Working with Maya Protocol's TSS system

Signing transactions is more complex than normal because MP uses threshold signatures (TSS), as discussed later.

### Current Implementation: Transparent ZEC

The current implementation fully supports transparent Zcash transactions. Transparent ZEC operations function similarly to Bitcoin with the following key differences:

- Zcash uses legacy transparent addresses (Base58 format) rather than segwit addresses
- Transaction fee calculation follows ZIP-317 specifications rather than Bitcoin's fee rate model
- Transaction signature hashing uses Zcash-specific algorithms defined in ZIP-244

The Zcash client in Maya Protocol handles these differences transparently, allowing users to swap ZEC with other supported cryptocurrencies through transparent addresses without complications.

### Future Work: Shielded ZEC

While the codebase contains initial infrastructure for shielded transactions, full support for shielded addresses (Sapling and Orchard) requires additional development before being enabled in production. The main challenges with shielded transactions include:

- **Anonymous Senders**: Shielded transactions hide sender information, making error recovery more difficult. For instance, funds sent to the vault without a memo would be unrecoverable.

{{% notice note %}}
This cannot be prevented at the Zcash protocol level.
Anyone can send funds to any address as long as the
transaction is valid. It just happens that in this case
the funds would end up in the MP vault. However
wallets are expected to follow the MP protocol and include
a return address in the memo or always use transparent
funds.
{{% /notice %}}

- **Encrypted Outputs**: Shielded transactions encrypt output information, requiring observer nodes to decrypt outputs to verify transaction completion.

The current implementation includes the groundwork for these features, including:

- Output Viewing Key (OVK) generation from vault public keys
- Function shells for building and verifying shielded components
- Transaction structure handling for both transparent and shielded components

{{% notice note %}}
The OVK is derived using BLAKE-2b hash of the vault pubkey with the personalization string "Zcash_Maya_OVK\_\_".
{{% /notice %}}

### NU6.3 "Ironwood"

NU6.3 ("Ironwood", ZIP 258) activates on mainnet at block 3,428,143
(~2026-07-28) with consensus branch ID `0x37A5165B`. Because the
ZIP-244 signature hash commits to the branch ID, every transaction
signed from activation onwards must use the new branch ID — a signer
on an older library stack produces consensus-invalid signatures.
Zebra 6.0.0 was the first release with NU6.3 support. `zcashd` reached
end of life at block 3,417,100.

Changes relevant to the Maya integration:

- **Branch ID / sighash**: selected by height via
  `BranchId::for_height` in `chain/zec/src/tx.rs`; zcash-js mirrors
  this with `consensusBranchId(height, network)` in
  `chain/zec/js/src/builder.ts` (mainnet, testnet and regtest each
  have their own activation schedule). The build height is the block
  the tx will be _mined_ at — the Bifrost signer passes chain tip + 1
  (`buildPtx` in `bifrost/pkg/chainclients/zcash/signer.go`), since at
  the activation boundary a tx built for the tip's branch could never
  be mined in the next block.
- **ZIP 2006 — the Orchard pool becomes spend-only**: outputs to
  foreign Orchard receivers are consensus-invalid after activation.
  Both the transaction builder (`build_unauthorized_tx` in
  `chain/zec/src/tx.rs`) and outbound normalization
  (`normalize_address_for_outbound_v130` in `chain/zec/src/addr.rs`)
  use the same receiver order on BOTH sides of the activation:
  Sapling, then transparent, with Orchard only as a last resort while
  such outputs are still allowed. The state machine
  (`common/address.go`) and the signer must agree on this order — and
  it must not change across the boundary — or outbound matching
  breaks and nodes get slashed. Because the order is part of
  consensus, normalization is version-gated on the active network
  version: below 1.131.0 every validator keeps the historical
  orchard-first order (`normalize_address_for_outbound_v127`), and
  the whole fleet flips to Sapling-first together at the coordinated
  1.131.0 network-version change (never per-binary during a rolling
  upgrade, which would split the app hash). Orchard-only unified
  addresses are unpayable after activation and are rejected by
  address validation from network version 1.131.0
  (`validate_address_v130` in `chain/zec/src/addr.rs`).
- **ZIP 229 — v6 transaction format**: v6 becomes the suggested
  version for NU6.3, but v5 remains consensus-valid; the builders pin
  v5 (`propose_version(TxVersion::V5)`) as the conservative choice.
- **Orchard circuit**: NU6.3 bundles use the `PostNu6_3` circuit;
  the prover is selected per bundle version via
  `orchard_prover(circuit_version)` in `chain/zec/src/config.rs`.

Regtest activates NU6.3 at height 6 (see
[Docker & Deployment](#docker--deployment)).

The Ironwood activation boundary itself is covered by a dedicated e2e
(`make test-e2e-ironwood` in `chain/zec`): it starts a regtest zebra
with NU6.3 moved to height 150 (`NU6_3_HEIGHT` in
`js/regtest-setup.sh`, mirrored to the Rust params via the e2e-only
`ZEC_REGTEST_NU6_3_HEIGHT` env var), funds an Orchard note before
activation and spends it into a transparent vault address after it —
the path mainnet users exercise when unshielding pre-Ironwood Orchard
notes into vaults once the pool is spend-only.

### NU8: Sapling outputs disabled

NU8 has consensus branch ID `0x42E13092`. It activates on testnet at
4,726,000 and on mainnet at 3,685,000
([ZIP 280](https://zips.z.cash/zip-0280)). Bifrost takes the branch from
its zebra node, so nothing in MAYA changes at the height itself, but
every validator must run a zebra release that carries the mainnet NU8
height.

[ZIP 219](https://zips.z.cash/zip-0219) adds a rule that affects MAYA:
"from NU8 activation, every transaction's Sapling value balance must be
nonnegative", regardless of transaction version. A Sapling output funded
from transparent inputs is therefore invalid.
[ZIP 2006](https://zips.z.cash/zip-2006) (NU6.3) already made the same
true for Orchard outputs. MAYA vaults hold transparent funds, so after
NU8 MAYA can pay only transparent receivers. Before NU8 a unified address
is paid on its Sapling receiver (see NU6.3 above), and a `zs…` address on
Sapling. Such an outbound would be signed after NU8, rejected by the
network, and rescheduled forever.

The admin mimir `ZECSaplingOutputsDisabled` (network version 1.135.5 and
later) switches MAYA to transparent-only payments.

- **Admin only, one-way.** Node votes for it are refused from 1.135.5. When
  admin sets a positive value, MAYA stores the ZEC height it has observed
  instead, and admin-locks the key. The set is refused while MAYA has no
  observed ZEC height; admin retries once ZEC is observed again. From then
  on it can be neither changed nor deleted. Only a value set this way
  counts, so a value voted or set before 1.135.5 is ignored.
- **Read heights.** The state machine reads it at the current block.
  Bifrost reads it at the outbound's MAYA height, like the network
  version, so every TSS party builds the same transaction. Bifrost applies
  the same rule as the state machine: a positive value counts only with the
  admin lock, which it reads at the same height
  (`/mayachain/mimir/admin_lock/{key}`).

With the mimir positive:

- A unified address is paid on its transparent receiver.
  `zec.NormalizeAddressForTransparentOutbound` (`chain/zec/go/zec`) selects
  it with the decoder of the network version's address rules. The memo of
  such an outbound is held to the 80-byte OP_RETURN.
- **Matching.** From 1.135.5 the state machine matches an observed outbound
  on the destination's transparent receiver, whatever the mimir says at
  that block. It still matches the receiver selected before the switch, so
  an attempt signed just before the switch still resolves its outbound.
  Vault selection skips a vault whose own address is that transparent
  receiver.
- **Refusals.** A destination without a transparent receiver (a `zs…`
  address, or a unified address with only shielded receivers) is refused:
  - swaps to it are refunded;
  - LP adds with it as the ZEC asset address or the affiliate address are
    refunded;
  - LP and trade-account withdrawals to it fail (an LP can still withdraw
    to CACAO);
  - MAYAName ZEC aliases with it are refused;
  - quotes reject it, as a destination or as a ZEC refund address;
  - a pool ragnarok withdraws such an LP to CACAO.
- **Refunds.** A ZEC refund is paid only on a transparent receiver. A
  refund address without one falls back to the sender, like an invalid
  refund address. When the sender has none either (a shielded deposit), the
  coins are swapped to CACAO for the treasury, and the refund event records
  it for a manual payout. While trading is halted, the swap waits in the
  swap queue, still counted as owed, and runs once trading resumes.
- **Bifrost** never builds a Sapling or Orchard output:
  - it refuses (error, retried) a destination without a transparent
    receiver;
  - it refuses any transaction with a shielded output, fresh or from a
    checkpoint, while the mimir is on at the outbound's height or at the
    latest MAYA height it sees;
  - under the NU8 branch it refuses such a transaction whatever the mimir
    says, so no keysign is spent on a transaction the network would
    reject.
- **Outbounds queued before the switch.**
  - One whose destination has a transparent receiver is rescheduled and
    paid there.
  - A user-facing outbound or refund that cannot be paid any more (no
    transparent receiver, or a memo longer than 80 bytes) is recovered by
    LackSigning once two conditions hold:
    - the ZEC height MAYA observes is 50 blocks past the height recorded
      at the switch (about 21 minutes at 25 s blocks): 35 for the signer's
      expiry delta, 10 for its retirement margin and 5 spare. By then every
      attempt signed for it before the switch has expired, so recovery
      cannot pay twice;
    - neither the ZEC chain, ZEC trading nor global trading is halted.
  - Until then it is rescheduled, also when `MaxOutboundAttempts` is
    reached. Recovery takes the `MaxOutboundAttempts` path:
    - a swap outbound becomes a reverse swap to the original sender;
    - a MAYAName preferred-asset payout is swapped back to CACAO for the
      MAYAName owner;
    - anything else is swapped to CACAO for the treasury, for a manual
      payout.
  - The recovery swap is validated before it is queued. If it would be
    refused, the outbound is rescheduled and retried later.
  - No recovery while an outbound that may be its payout is completed or
    observed: one on the ZEC chain, of the same asset, to its destination
    or that destination's transparent receiver, or one whose observation
    cannot be read. The outbound is then left owed, as with any
    `MaxOutboundAttempts` recovery. Other outbounds of the same inbound
    (a paid affiliate fee, a partial refund) do not hold it back. When
    several outbounds of the inbound pay the same destination (a payout
    split across vaults), it is held back only if as many of them are
    completed or observed.
  - A ZEC recovery swap queued while trading is halted waits in the swap
    queue until trading resumes.
  - A Ragnarok outbound is never recovered; it stays queued, and Bifrost
    does not sign it.

Rollout (ZEC blocks are 25 s since NU7; mainnet heights in brackets):

1. Release `v1.135.5` (or later) on every validator. Upgrade zebra on
   every node to the zebra release that carries the mainnet NU8 height,
   before that height. Do not run a testnet-only release on mainnet.
2. Before the height, drain the ZEC outbound queue
   (`/mayachain/queue/outbound`) of Sapling destinations, so few outbounds
   need recovery.
3. About 400 ZEC blocks (under 3 hours) before the height [3,684,600], set
   `HALTSIGNINGZEC=1`. Every attempt already signed is then mined or
   expired (expiry delta 35, retirement margin 10) before NU8 rejects its
   branch. While the halt is on, Bifrost drops queued items, and they
   return when MAYA reschedules them.
4. About 300 ZEC blocks before the height [3,684,700], set
   `HaltZECChain=1` and `HaltZECTrading=1`, so no ZEC observation is
   credited across the activation. Inbounds sent while the chain is halted
   are observed after it is lifted.
5. Once NU8 is active and the chain has settled (about 100 blocks
   [3,685,100]), check that the signers run 1.135.5 with a zebra node that
   reports NU8 active. Then, in this order:

   1. Set `HaltZECChain=0`. Wait until the agreed ZEC reference
      (`/mayachain/lastblock`) is at or above the activation height.
   2. Set `ZECSaplingOutputsDisabled=1` (admin). It needs network version
      `1.135.5` or later (`/mayachain/version`); below it the value does
      nothing. It cannot be undone, so do not set it earlier. Recovery
      waits 50 ZEC blocks after it.
   3. Set `HALTSIGNINGZEC=0`.
   4. Set `HaltZECTrading=0`.

   Lift a halt with `0`, not `-1`, so it stays admin-locked.

6. Follow the recovery swaps and any treasury payouts for outbounds and
   refunds that could not be paid.

### TSS

As stated before, signing transactions from the vault
require the participation of multiple signers. They
are clients to the MP blockchain and only sign transactions
that have verified.

They have a share of the secret key and if 2/3 of them
provide a valid signature, the signatures can be combined
to form a valid transaction. At no point can anyone
reconstruct the vault secret key.

The TSS algorithm is implemented in the `tss-lib`, so
we don't need to change that since Zcash also uses
ECDSA on the same EC.

However, we have to provide the SIGHASH, i.e.
the message to be signed.

Zcash transactions use a different algorithm
than Bitcoin for calculating the sighash.

The current MP code (in Bifrost), the transaction
is formed by selecting inputs from UTXOs and outputs
from the swap definition. Then the library BTCD
builds the unsigned transaction and derives the sighash.

That is to say, the logic that resides in `bitcoind`
to build transactions from the wallet cannot be used
because `bitcoind` does not support threshold signatures.
It only supports multisigs.

As a result, this is performed by the chain client
in `signer.go`

With Zcash, the algorithm for SIGHASH is completely
different than Bitcoin.

It is documented in
[ZIP-225](https://zips.z.cash/zip-0225)
and [ZIP-244](https://zips.z.cash/zip-0244)

Therefore, the transaction definition will be sent to
the `zcash-client` which will return the sighash
and the transaction parts.

It also responsible for the generation of the zero
knowledge proofs.

### BTCD

BTCSuite is the go library used by btcd,
btcd is an alternative full node bitcoin implementation written in Go.

{{% notice note %}}
There are no golang library for the low level
protocol components of zcash. The code is written
in Rust only.
{{% /notice %}}

This is another reason for the `zcash-client` bridge.

## Smoke Tests

The smoke tests use python versions of the chain client
and a simulator for the mayachain.

We need to add `zcash.py` to the chain clients,
define the account aliases, add Zcash to the
smoke tests script and to the test transactions.

## Docker & Deployment

Zebra releases regularly, so node operators should keep their zebrad
binaries current. All environments — mocknet, the e2e harnesses in
`chain/zec/{go,js}`, and production — run upstream `zfnd/zebra`
directly (no Maya fork). Production images come from the node-launcher
Helm chart (`mayachain/devops/node-launcher` → `zebra-daemon/values.yaml`).
Mocknet, simulation, and the ZEC Go and JS regtest harnesses default to
Zebra 6.4.2 for ZIP 2009 fee relay.

Since `chain/zec/src/network.rs` hardcodes regtest NU6.3 activation
at height 6 and zcash-js selects the branch id by height and network
(`chain/zec/js/src/builder.ts`), the regtest configs must actually
activate NU6.1 and NU6.2 before NU6.3 — not skip them. Zebra enforces
ZIP-271 at the NU6.1 activation block: the coinbase must pay a declared
`lockbox_disbursements` entry funded from the NU6 deferred pool. The
configs in `build/docker/mocknet/zec/start-zebra.sh`,
`chain/zec/js/regtest-setup.sh`, and `chain/zec/go/docker-regtest-setup.sh`
therefore add a short NU6 funding stream with a `Deferred` recipient
(block 3 only, 12/100 numerator) and a matching lockbox disbursement
at block 4, then activate NU6.2 at block 5 and NU6.3 at block 6. See
the comments in those files.

Cookie auth is disabled in the regtest/mocknet setup so bifrost can
authenticate via basic auth.

This is similar to the deployment of other chains
such as LTC, DOGE, etc.

The difference is the addition of the `zcash-client`
but that could be made part of the `zcash` docker image.
