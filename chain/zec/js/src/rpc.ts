import axios from "axios";
import { JSONRPCClient } from "json-rpc-2.0";

import { isValidAddr, mainnetPrefix, testnetPrefix } from "./addr";
import { Config, UTXO } from "./types";

function makeClient(config: Config): JSONRPCClient {
  const client = new JSONRPCClient(async (jsonRPCRequest) => {
    return axios
      .post(config.server.host, jsonRPCRequest, {
        headers: { "Content-Type": "application/json" },
        auth: {
          username: config.server.user,
          password: config.server.password,
        },
      })
      .then((response) => {
        client.receive(response.data);
      });
  });

  return client;
}

// for testing purposes
export function newClient(config: Config): JSONRPCClient {
  return makeClient(config);
}

export async function getBlockCount(config: Config): Promise<number> {
  const client = makeClient(config);
  const height: number = await client.request("getblockcount", []);
  return height;
}

export async function getUTXOS(from: string, config: Config): Promise<UTXO[]> {
  // Enforce that the address matches the configured network
  const prefix = Buffer.from(config.mainnet ? mainnetPrefix : testnetPrefix);
  if (!isValidAddr(from, prefix)) {
    throw new Error("Invalid address for configured network");
  }

  const client = makeClient(config);
  const utxos: UTXO[] = await client.request("getaddressutxos", [from]);
  return utxos;
}

export async function waitForTransaction(
  txid: string,
  config: Config,
  maxAttempts: number = 30,
): Promise<void> {
  const client = makeClient(config);
  for (let i = 0; i < maxAttempts; i++) {
    try {
      // Use getrawtransaction with verbose mode to check confirmations
      // This works for any transaction, not just wallet transactions
      const tx = await client.request("getrawtransaction", [txid, 1]);
      if (tx && tx.confirmations !== undefined && tx.confirmations > 0) {
        return;
      }
    } catch (e: any) {
      // Transaction might not be in blockchain yet (still in mempool or not found)
      console.error(e);
    }
    await new Promise((resolve) => setTimeout(resolve, 1000));
  }
  throw new Error(
    `Transaction ${txid} not confirmed after ${maxAttempts} attempts`,
  );
}

export async function generateBlocks(
  numBlocks: number,
  config: Config,
): Promise<string[]> {
  const client = makeClient(config);
  if (config.mainnet) {
    throw new Error(
      "generateBlocks is only available in regtest/testnet mode, not on mainnet",
    );
  }
  const blocks: string[] = await client.request("generate", [numBlocks]);
  return blocks;
}

export async function sendRawTransaction(txb: Buffer, config: Config) {
  try {
    // Direct axios call to get better error details
    const response = await axios.post(
      config.server.host,
      {
        jsonrpc: "2.0",
        method: "sendrawtransaction",
        params: [txb.toString("hex")],
        id: 1,
      },
      {
        headers: { "Content-Type": "application/json" },
        auth: {
          username: config.server.user,
          password: config.server.password,
        },
      },
    );

    if (response.data.error) {
      throw new Error(response.data.error.message);
    }

    return response.data.result;
  } catch (error: any) {
    if (error.response?.data?.error) {
      throw new Error(error.response.data.error.message);
    }
    throw error;
  }
}
