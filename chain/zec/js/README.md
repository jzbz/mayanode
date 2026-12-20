# @mayaprotocol/zcash-js

A JavaScript/TypeScript library for interacting with Zcash nodes, designed for Maya Protocol integration.

## Installation

```bash
npm install @mayaprotocol/zcash-js
```

## Features

- Build and sign Zcash transparent transactions
- Support for memo fields in transactions
- UTXO management
- Fee calculation
- TypeScript support
- Works with Zcash mainnet and testnet

## Usage

### Basic Setup

```typescript
import {
  Config,
  buildTx,
  signAndFinalize,
  sendRawTransaction,
  getUTXOS,
} from "@mayaprotocol/zcash-js";

const config: Config = {
  server: {
    host: "http://localhost:8232", // Your Zcash node RPC URL
    user: "your-rpc-user", // RPC username
    password: "your-rpc-password", // RPC password
  },
  mainnet: true, // true for mainnet, false for testnet/regtest
};
```

### Building and Sending a Transaction

```typescript
// Get UTXOs for the source address
const utxos = await getUTXOS("t1SourceAddress...", config);

// Build the transaction (mainnet example). The height selects the consensus
// branch id AND doubles as the tx expiry height, so pass the height the tx is
// expected to be mined at (e.g. current tip + 20 blocks of expiry margin).
const tip = await getBlockCount(config);
const tx = await buildTx(
  tip + 20, // target/expiry height
  "t1SourceAddress...", // from address
  "t1DestinationAddress...", // to address
  1000000, // amount in satoshis
  utxos,
  "mainnet", // "mainnet" | "testnet" | "regtest" — each has its own upgrade schedule
);

// Sign the transaction
const signedTx = await signAndFinalize(
  tx.height,
  "your-private-key-hex", // private key for source address
  tx.inputs,
  tx.outputs,
  "mainnet",
);

// Send the transaction
const txid = await sendRawTransaction(signedTx, config);
console.log("Transaction ID:", txid);
```

### Sending a Transaction with Memo

```typescript
const tx = await buildTx(
  tip + 20, // target/expiry height
  "t1SourceAddress...",
  "t1DestinationAddress...",
  1000000, // amount in satoshis
  utxos,
  "mainnet",
  "swap:cacao:maya1a7gg93dgwlulsrqf6qtage985ujhpu068zllw7", // memo text
);
```

### Address Generation

```typescript
import { pkToAddr, mainnetPrefix, testnetPrefix } from "@mayaprotocol/zcash-js";

// Generate address from public key
const publicKey = Buffer.from(
  "02aa7ef4b1958837763303a675dea8f63eaf264494072f086acdbc78d0decb0d0f",
  "hex",
);
const address = pkToAddr(publicKey, Buffer.from(testnetPrefix));
console.log("Address:", address); // tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW
```

### Address Validation

```typescript
import {
  isValidAddr,
  mainnetPrefix,
  testnetPrefix,
} from "@mayaprotocol/zcash-js";

// Validate testnet address
const isValid = isValidAddr(
  "tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW",
  Buffer.from(testnetPrefix),
);
console.log("Is valid testnet address:", isValid); // true

// Validate mainnet address
const isMainnetValid = isValidAddr(
  "t1R97mnhVqcE7Yq8p7yL4E29gy8etq9V9pG",
  Buffer.from(mainnetPrefix),
);
console.log("Is valid mainnet address:", isMainnetValid); // true
```

## API Reference

### Types

#### Config

```typescript
interface Config {
  server: {
    host: string; // Zcash RPC endpoint URL, e.g. "http://localhost:8232"
    user: string; // RPC username
    password: string; // RPC password
  };
  mainnet: boolean; // true for mainnet, false for testnet/regtest
}
```

#### UTXO

```typescript
interface UTXO {
  address: string; // transparent address that owns this output
  txid: string;
  outputIndex: number; // previously "vout"
  satoshis: number; // amount in zatoshis (previously "value")
}
```

### Functions

- `getUTXOS(address: string, config: Config): Promise<UTXO[]>` - Get unspent transaction outputs for an address
- `buildTx(height: number, from: string, to: string, amount: number, utxos: UTXO[], network: ZcashNetwork, memo?: string): Promise<Tx>` - Build a transaction (`network` is `"mainnet" | "testnet" | "regtest"`; heights below the network's NU6.2 activation are rejected)
- `consensusBranchId(height: number, network: ZcashNetwork): number` - Consensus branch id for the block at `height` on `network` (each network has its own activation schedule)
- `getBlockCount(config: Config): Promise<number>` - Current chain height
- `signAndFinalize(height: number, privateKeyHex: string, inputs: UTXO[], outputs: Output[], network: ZcashNetwork): Promise<Buffer>` - Sign and finalize a transaction
- `sendRawTransaction(txb: Buffer, config: Config): Promise<string>` - Send a signed transaction
- `pkToAddr(publicKey: Buffer, prefix: Buffer): string` - Generate address from public key
- `isValidAddr(address: string, prefix: Buffer): boolean` - Validate an address for a given network prefix
- `waitForTransaction(txid: string, config: Config, maxAttempts?: number): Promise<void>` - Wait for transaction confirmation

## Requirements

- Node.js >= 18
- A running Zcash node with RPC enabled

## License

MIT

## Contributing

Contributions are welcome! Please feel free to submit a Pull Request.

## Support

For issues and feature requests, please use the [GitLab issue tracker](https://gitlab.com/mayachain/chains/zcash/-/issues).
