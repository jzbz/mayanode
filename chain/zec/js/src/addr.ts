import { secp256k1 } from "@noble/curves/secp256k1";
import { ripemd160 } from "@noble/hashes/ripemd160";
import { sha256 } from "@noble/hashes/sha2";
import bs58check from "bs58check";

export const testnetPrefix = [0x1d, 0x25];
export const regtestPrefix = [0x1d, 0x25]; // same as testnet prefix
export const mainnetPrefix = [0x1c, 0xb8];

export function isValidAddr(address: string, prefix: Uint8Array): boolean {
  try {
    const addrb = bs58check.decode(address);
    if (Buffer.from(addrb.slice(0, 2)).compare(Buffer.from(prefix)) != 0)
      throw new Error("Invalid prefix");
    return true;
  } catch {
    return false;
  }
}

export function skToAddr(sk: Uint8Array, prefix: Uint8Array) {
  const pk = secp256k1.getPublicKey(sk, true);
  return pkToAddr(pk, prefix);
}

export function pkToAddr(pk: Uint8Array, prefix: Uint8Array) {
  const hash = sha256(pk);
  const pkh = ripemd160(hash);

  const addrb = Buffer.alloc(22);
  Buffer.from(prefix).copy(addrb);
  Buffer.from(pkh).copy(addrb, 2);
  const addr = bs58check.encode(addrb);

  return addr;
}

export function getPublicKeyFromPrivateKey(privateKey: string): Buffer {
  // Try WIF format first (most common)
  try {
    const decoded = bs58check.decode(privateKey);
    // Skip the version byte and compression flag if present
    const skBytes = decoded.slice(
      1,
      decoded.length === 34 ? -1 : decoded.length,
    );
    return Buffer.from(secp256k1.getPublicKey(skBytes, true));
  } catch {
    // Not WIF, try hex
    if (privateKey.length === 64) {
      try {
        const skBytes = Buffer.from(privateKey, "hex");
        return Buffer.from(secp256k1.getPublicKey(skBytes, true));
      } catch {
        throw new Error(
          "Invalid private key format: expected 64 hex characters",
        );
      }
    }
    throw new Error("Invalid private key format");
  }
}
