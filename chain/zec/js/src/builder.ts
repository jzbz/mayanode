import { secp256k1 } from "@noble/curves/secp256k1";
import blake2b from "blake2b-wasm";
import { min, sumBy } from "lodash";

import { isValidAddr, mainnetPrefix, testnetPrefix } from "./addr";
import { addressToScript, memoToScript, writeSigScript } from "./script";
import { Output, Tx, UTXO } from "./types";
import { writeCompactInt } from "./writer";

const PKH_OUTPUT_SIZE = 34;
const MARGINAL_FEE = 5000;
const GRACE_ACTIONS = 2;

// Consensus branch IDs — the v5 tx header and every ZIP-244 BLAKE2b
// personalization commit to the branch id of the block that mines the tx.
const NU6_2_BRANCH_ID = 0x5437f330;
const NU6_3_BRANCH_ID = 0x37a5165b; // Ironwood, ZIP 258

// Which Zcash network the height belongs to. Mainnet, public testnet and
// regtest each have their own activation schedule, so a bare height is
// ambiguous — e.g. testnet 4,100,000 is NU6.2 while the same height on
// mainnet is already NU6.3.
export type ZcashNetwork = "mainnet" | "testnet" | "regtest";

// Activation heights per network. Regtest activates every upgrade in the
// first blocks (see chain/zec/src/network.rs REGTEST: NU6.2 at 5, NU6.3 at 6).
const NU_ACTIVATION_HEIGHTS: Record<
  ZcashNetwork,
  { nu6_2: number; nu6_3: number }
> = {
  mainnet: { nu6_2: 3364600, nu6_3: 3428143 },
  testnet: { nu6_2: 4052000, nu6_3: 4134000 },
  regtest: { nu6_2: 5, nu6_3: 6 },
};

// Branch id for the block at `height` on `network`. Heights below the
// network's NU6.2 activation are rejected: they belong to older branches this
// library has never supported, and silently returning a newer branch id would
// produce transactions that cannot be mined there.
export function consensusBranchId(
  height: number,
  network: ZcashNetwork,
): number {
  const activation = NU_ACTIVATION_HEIGHTS[network];
  if (activation === undefined) {
    throw new Error(`Unknown Zcash network: ${network}`);
  }
  if (height >= activation.nu6_3) return NU6_3_BRANCH_ID;
  if (height >= activation.nu6_2) return NU6_2_BRANCH_ID;
  throw new Error(
    `Height ${height} is below the ${network} NU6.2 activation height ${activation.nu6_2}: unsupported consensus branch`,
  );
}

function calculateFee(inCount: number, outCount: number): number {
  const logicalActions = inCount + outCount;
  return MARGINAL_FEE * Math.max(GRACE_ACTIONS, logicalActions);
}

export function getFee(
  inCount: number,
  outCount: number,
  memo?: string,
): number {
  if (memo && memo.length > 0) {
    const memoLenWithOverhead = memo.length + 2;
    const memoOutputSlots = Math.floor(
      (memoLenWithOverhead + PKH_OUTPUT_SIZE - 1) / PKH_OUTPUT_SIZE,
    );
    outCount += memoOutputSlots;
  }

  return calculateFee(inCount, outCount);
}

function selectUTXOS(utxos: UTXO[], amount: number, memo?: string): UTXO[] {
  let currentFee = 0;
  const selected = [];
  let remaining = amount;

  for (const utxo of utxos) {
    if (remaining == 0) break;

    selected.push(utxo);
    const fee = getFee(selected.length, 2, memo);
    const deltaFee = fee - currentFee;
    currentFee = fee;
    remaining += deltaFee;

    const used = min([utxo.satoshis, remaining])!;
    remaining -= used;
  }

  return selected;
}

export async function buildTx(
  height: number,
  from: string,
  to: string,
  amount: number,
  utxos: UTXO[],
  network: ZcashNetwork,
  memo?: string,
): Promise<Tx> {
  if (!Number.isInteger(amount) || amount <= 0) {
    throw new Error("Amount must be a positive integer (satoshis)");
  }

  // validate the target height maps to a supported consensus branch up front
  consensusBranchId(height, network);

  const prefixb = network === "mainnet" ? mainnetPrefix : testnetPrefix;
  const prefix = Buffer.from(prefixb);
  if (!isValidAddr(from, prefix)) throw new Error('Invalid "from" address');
  if (!isValidAddr(to, prefix)) throw new Error('Invalid "to" address');
  if (amount > 1e14) throw new Error("Amount too large");
  if (memo && memo.length > 80) throw new Error("Memo too long");

  for (const utxo of utxos) {
    if (!Number.isInteger(utxo.satoshis) || utxo.satoshis <= 0) {
      throw new Error("UTXO satoshis must be a positive integer");
    }
    if (!Number.isInteger(utxo.outputIndex) || utxo.outputIndex < 0) {
      throw new Error("UTXO outputIndex must be a non-negative integer");
    }
    if (utxo.address !== from) {
      throw new Error(
        `UTXO address mismatch for ${utxo.txid}:${utxo.outputIndex}`,
      );
    }
  }

  const inputs = selectUTXOS(utxos, amount, memo);
  const fee = getFee(inputs.length, 2, memo);
  const change = sumBy(inputs, (u) => u.satoshis) - amount - fee;
  if (change < 0) throw new Error("Not enough funds");

  let outputs: Output[] = [];
  outputs.push({
    type: "pkh",
    address: from,
    amount: change,
  });
  outputs.push({
    type: "pkh",
    address: to,
    amount: amount,
  });
  if (memo) {
    outputs.push({
      type: "op_return",
      memo: memo,
    });
  }

  // keep that outputs that have an amount greater than 0 if not amount then keep it
  outputs = outputs.filter((o) => {
    if ("amount" in o) {
      return o.amount > 0;
    }
    return true;
  });

  return {
    height: height,
    inputs: inputs,
    outputs: outputs,
    fee: fee,
  };
}

export async function signTx(
  height: number,
  skb: string,
  utxos: UTXO[],
  outputs: Output[],
  network: ZcashNetwork,
) {
  await blake2b.ready();
  const sk = new Uint8Array(Buffer.from(skb, "hex"));
  const pk = secp256k1.getPublicKey(sk, true);

  // ============ HEADER HASH ============
  let buf = Buffer.alloc(20);
  buf.writeUInt32LE(0x80000005, 0);
  buf.writeUInt32LE(0x26a7270a, 4);
  buf.writeUInt32LE(consensusBranchId(height, network), 8);
  buf.writeUInt32LE(0x00000000, 12);
  buf.writeUInt32LE(height, 16);

  let h = blake2b(
    32,
    undefined,
    undefined,
    new TextEncoder().encode("ZTxIdHeadersHash"),
  );
  h.update(buf);
  const headerHash = h.digest("hex");

  // ============ PREVOUT HASH ============
  buf = Buffer.alloc(36 * utxos.length);
  for (const [i, utxo] of utxos.entries()) {
    const txid = Buffer.from(utxo.txid, "hex");
    txid.reverse();
    txid.copy(buf, 36 * i);
    buf.writeUInt32LE(utxo.outputIndex, 36 * i + 32);
  }
  h = blake2b(
    32,
    undefined,
    undefined,
    new TextEncoder().encode("ZTxIdPrevoutHash"),
  );
  h.update(buf);
  const prevoutputsHash = h.digest("hex");

  // ============ SEQ HASH ============
  buf = Buffer.alloc(4 * utxos.length);
  for (const [i] of utxos.entries()) {
    buf.writeInt32LE(-1, 4 * i);
  }
  h = blake2b(
    32,
    undefined,
    undefined,
    new TextEncoder().encode("ZTxIdSequencHash"),
  );
  h.update(buf);
  const sequencesHash = h.digest("hex");

  // ============ OUTPUT HASH ============
  let outputsBufferSize = 0;
  for (const output of outputs) {
    if (output.type === "pkh") outputsBufferSize += 34;
    else if (output.type === "op_return")
      outputsBufferSize += 8 + memoToScript(output.memo).length;
  }
  buf = Buffer.alloc(outputsBufferSize);

  let offset = 0;
  for (const out of outputs) {
    switch (out.type) {
      case "pkh": {
        buf.writeBigUInt64LE(BigInt(out.amount), offset);
        offset += 8;
        addressToScript(out.address).copy(buf, offset);
        offset += 26;
        break;
      }

      case "op_return": {
        offset += 8;
        const script = memoToScript(out.memo);
        script.copy(buf, offset);
        offset += script.length;
        break;
      }
    }
  }

  h = blake2b(
    32,
    undefined,
    undefined,
    new TextEncoder().encode("ZTxIdOutputsHash"),
  );
  h.update(buf.subarray(0, offset));
  const outputsHash = h.digest("hex");

  // ============ AMOUNTS HASH ============
  buf = Buffer.alloc(8 * utxos.length);
  for (const [i, utxo] of utxos.entries()) {
    buf.writeBigUInt64LE(BigInt(utxo.satoshis), 8 * i);
  }
  h = blake2b(
    32,
    undefined,
    undefined,
    new TextEncoder().encode("ZTxTrAmountsHash"),
  );
  h.update(buf);
  const amountsHash = h.digest("hex");

  // ============ SCRIPTS HASH ============
  buf = Buffer.alloc(26 * utxos.length);
  for (const [i, utxo] of utxos.entries()) {
    addressToScript(utxo.address).copy(buf, 26 * i);
  }
  h = blake2b(
    32,
    undefined,
    undefined,
    new TextEncoder().encode("ZTxTrScriptsHash"),
  );
  h.update(buf);
  const scriptsHash = h.digest("hex");

  // ============ SIGN EACH UTXO ============
  const signatures: Uint8Array[] = [];

  for (const utxo of utxos) {
    buf = Buffer.alloc(32 + 4 + 8 + 26 + 4);
    offset = 0;

    const txid = Buffer.from(utxo.txid, "hex");
    txid.reverse();
    txid.copy(buf, offset);
    offset += 32;

    buf.writeUInt32LE(utxo.outputIndex, offset);
    offset += 4;
    buf.writeBigUInt64LE(BigInt(utxo.satoshis), offset);
    offset += 8;

    const script = addressToScript(utxo.address);
    script.copy(buf, offset);
    offset += 26;

    buf.writeInt32LE(-1, offset); // sequence

    h = blake2b(
      32,
      undefined,
      undefined,
      new TextEncoder().encode("Zcash___TxInHash"),
    );
    h.update(buf);
    const txInHash = h.digest("hex");

    buf = Buffer.alloc(1 + 32 * 6);
    offset = 1;
    buf[0] = 1;

    for (const hash of [
      prevoutputsHash,
      amountsHash,
      scriptsHash,
      sequencesHash,
      outputsHash,
      txInHash,
    ]) {
      Buffer.from(hash, "hex").copy(buf, offset);
      offset += 32;
    }

    h = blake2b(
      32,
      undefined,
      undefined,
      new TextEncoder().encode("ZTxIdTranspaHash"),
    );
    h.update(buf);
    const transparentHash = h.digest("hex");

    buf = Buffer.alloc(32 * 4);
    offset = 0;
    Buffer.from(headerHash, "hex").copy(buf, offset);
    offset += 32;
    Buffer.from(transparentHash, "hex").copy(buf, offset);
    offset += 32;
    Buffer.from(
      "6f2fc8f98feafd94e74a0df4bed74391ee0b5a69945e4ced8ca8a095206f00ae",
      "hex",
    ).copy(buf, offset);
    offset += 32;
    Buffer.from(
      "9fbe4ed13b0c08e671c11a3407d84e1117cd45028a2eee1b9feae78b48a6e2c1",
      "hex",
    ).copy(buf, offset);

    const personal = Buffer.alloc(16);
    Buffer.from("ZcashTxHash_").copy(personal);
    personal.writeUInt32LE(consensusBranchId(height, network), 12);

    h = blake2b(32, undefined, undefined, personal);
    h.update(buf);
    const sigHash = h.digest();

    const sig = await secp256k1.sign(sigHash, sk, {
      lowS: true,
      prehash: false,
    });
    signatures.push(sig.toDERRawBytes());
  }

  return { signatures, pk };
}

export function finalizeTx(
  height: number,
  utxos: UTXO[],
  outputs: Output[],
  signatures: Uint8Array[],
  pk: Uint8Array,
  network: ZcashNetwork,
): Buffer {
  let bufSize = 20; // header
  bufSize += writeCompactInt(utxos.length).length;
  for (let i = 0; i < utxos.length; i++) {
    const ss = writeSigScript(signatures[i], pk);
    bufSize += 32 + 4 + writeCompactInt(ss.length).length + ss.length + 4;
  }
  bufSize += writeCompactInt(outputs.length).length;
  for (const out of outputs) {
    if (out.type === "pkh") {
      bufSize += 8 + 26;
    } else {
      bufSize += 8 + memoToScript(out.memo).length;
    }
  }
  bufSize += 3;

  const buf = Buffer.alloc(bufSize);
  let offset = 0;

  // Header
  buf.writeUInt32LE(0x80000005, offset);
  offset += 4;
  buf.writeUInt32LE(0x26a7270a, offset);
  offset += 4;
  buf.writeUInt32LE(consensusBranchId(height, network), offset);
  offset += 4;
  buf.writeUInt32LE(0x00000000, offset);
  offset += 4;
  buf.writeUInt32LE(height, offset);
  offset += 4;

  // Inputs
  const txinc = writeCompactInt(utxos.length);
  txinc.copy(buf, offset);
  offset += txinc.length;

  for (let i = 0; i < utxos.length; i++) {
    const utxo = utxos[i];

    const txid = Buffer.from(utxo.txid, "hex");
    txid.reverse().copy(buf, offset);
    offset += 32;

    buf.writeUInt32LE(utxo.outputIndex, offset);
    offset += 4;

    const ss = writeSigScript(signatures[i], pk);
    const ssl = writeCompactInt(ss.length);

    ssl.copy(buf, offset);
    offset += ssl.length;
    ss.copy(buf, offset);
    offset += ss.length;

    buf.writeInt32LE(-1, offset);
    offset += 4;
  }

  // Outputs
  const outc = writeCompactInt(outputs.length);
  outc.copy(buf, offset);
  offset += outc.length;

  for (const out of outputs) {
    if (out.type === "pkh") {
      buf.writeBigInt64LE(BigInt(out.amount), offset);
      offset += 8;

      const script = addressToScript(out.address);
      script.copy(buf, offset);
      offset += script.length;
    } else {
      offset += 8;
      const script = memoToScript(out.memo);
      script.copy(buf, offset);
      offset += script.length;
    }
  }

  offset += 3; // terminator flags

  return buf.subarray(0, offset);
}

export async function signAndFinalize(
  height: number,
  skb: string,
  utxos: UTXO[],
  outputs: Output[],
  network: ZcashNetwork,
): Promise<Buffer> {
  const { signatures, pk } = await signTx(height, skb, utxos, outputs, network);
  return finalizeTx(height, utxos, outputs, signatures, pk, network);
}
