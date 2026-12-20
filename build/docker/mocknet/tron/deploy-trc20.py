#!/usr/bin/env python3
"""Deploy the mocknet TRC20 token on the mocknet java-tron node.

A TRON contract address depends on the deployment transaction id, which
depends on the head block, so it cannot be fixed in advance. This script
deploys the token once (6 decimals, supply minted to the deployer, the
mocknet faucet/simulation master), and writes

    TRON_WHITELIST_TOKENS=<address>
    TRON_REFERENCE_ADDRESS=<deployer>

to $OUT for bifrost (mocknet builds accept a configured token that is not in
the token list, with its on-chain metadata).

Standard library only: the transaction is built by the node
(/wallet/deploycontract, acceptable for mocknet tooling) and signed here
(secp256k1, RFC 6979).
"""

import hashlib
import hmac
import json
import os
import sys
import time
import urllib.request

FULL = os.environ.get("TRON_HOST", "http://tron:8090")
SOLID = os.environ.get("TRON_SOLIDITY_HOST", "http://tron:8091")
KEY = int(
    os.environ.get(
        "DEPLOYER_KEY",
        "0E4103112AE8F1B835EF3B6B80FE243EC5896C163E8617D8BD6AB5820779E3A6",
    ),
    16,
)
OUT = os.environ.get("OUT", "/shared/trc20.env")
HERE = os.path.dirname(os.path.abspath(__file__))

# secp256k1
P = 2**256 - 2**32 - 977
N = 0xFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEBAAEDCE6AF48A03BBFD25E8CD0364141
G = (
    0x79BE667EF9DCBBAC55A06295CE870B07029BFCDB2DCE28D959F2815B16F81798,
    0x483ADA7726A3C4655DA4FBFC0E1108A8FD17B448A68554199C47D08FFB10D4B8,
)


def add(a, b):
    if a is None:
        return b
    if b is None:
        return a
    if a[0] == b[0] and (a[1] + b[1]) % P == 0:
        return None
    if a == b:
        m = 3 * a[0] * a[0] * pow(2 * a[1], -1, P) % P
    else:
        m = (b[1] - a[1]) * pow(b[0] - a[0], -1, P) % P
    x = (m * m - a[0] - b[0]) % P
    return (x, (m * (a[0] - x) - a[1]) % P)


def mul(k, pt=G):
    r = None
    while k:
        if k & 1:
            r = add(r, pt)
        pt = add(pt, pt)
        k >>= 1
    return r


def rfc6979(h):
    x = KEY.to_bytes(32, "big")
    v, k = b"\x01" * 32, b"\x00" * 32
    k = hmac.new(k, v + b"\x00" + x + h, hashlib.sha256).digest()
    v = hmac.new(k, v, hashlib.sha256).digest()
    k = hmac.new(k, v + b"\x01" + x + h, hashlib.sha256).digest()
    v = hmac.new(k, v, hashlib.sha256).digest()
    while True:
        v = hmac.new(k, v, hashlib.sha256).digest()
        n = int.from_bytes(v, "big")
        if 1 <= n < N:
            return n
        k = hmac.new(k, v + b"\x00", hashlib.sha256).digest()
        v = hmac.new(k, v, hashlib.sha256).digest()


def sign(h):
    z = int.from_bytes(h, "big")
    k = rfc6979(h)
    rp = mul(k)
    r = rp[0] % N
    s = pow(k, -1, N) * (z + r * KEY) % N
    v = rp[1] & 1
    if s > N // 2:
        s, v = N - s, v ^ 1
    return r.to_bytes(32, "big") + s.to_bytes(32, "big") + bytes([v])


B58 = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"


def b58check(raw):
    data = raw + hashlib.sha256(hashlib.sha256(raw).digest()).digest()[:4]
    n, out = int.from_bytes(data, "big"), ""
    while n:
        n, r = divmod(n, 58)
        out = B58[r] + out
    return "1" * (len(data) - len(data.lstrip(b"\x00"))) + out


def deployer_address():
    # the deployer address is fixed for the mocknet faucet key
    return os.environ.get("DEPLOYER_ADDRESS", "TXhG4Vhrxyu8htL8tBdCmndF66D1jyKgJW")


def post(base, path, body):
    req = urllib.request.Request(
        base + "/" + path,
        data=json.dumps(body).encode(),
        headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(req, timeout=30) as resp:
        return json.loads(resp.read() or b"{}")


def main():
    if os.path.exists(OUT):
        print(open(OUT).read())
        return 0
    owner = deployer_address()
    for _ in range(120):
        try:
            if (
                post(SOLID, "walletsolidity/getnowblock", {})
                .get("block_header", {})
                .get("raw_data", {})
                .get("number", 0)
                >= 5
            ):
                break
        except Exception as err:  # node starting
            print("waiting for tron:", err)
        time.sleep(3)
    with open(os.path.join(HERE, "trc20-bytecode.txt")) as f:
        bytecode = f.read().strip().removeprefix("0x")
    with open(os.path.join(HERE, "trc20-abi.json")) as f:
        abi = json.load(f)
    tx = post(
        FULL,
        "wallet/deploycontract",
        {
            "owner_address": owner,
            "visible": True,
            "name": "MockUSDT",
            "abi": json.dumps(abi),
            "bytecode": bytecode,
            "fee_limit": 1_000_000_000,
            "call_value": 0,
            "consume_user_resource_percent": 100,
            "origin_energy_limit": 10_000_000,
        },
    )
    if "txID" not in tx:
        print("deploycontract failed:", tx)
        return 1
    raw = bytes.fromhex(tx["raw_data_hex"])
    if hashlib.sha256(raw).hexdigest() != tx["txID"]:
        print("txID does not match raw_data_hex")
        return 1
    tx["signature"] = [sign(bytes.fromhex(tx["txID"])).hex()]
    res = post(FULL, "wallet/broadcasttransaction", tx)
    if not res.get("result"):
        print("broadcast failed:", res)
        return 1
    for _ in range(100):
        info = post(
            SOLID, "walletsolidity/gettransactioninfobyid", {"value": tx["txID"]}
        )
        if info.get("contract_address"):
            if info.get("receipt", {}).get("result") != "SUCCESS":
                print("deployment failed:", info)
                return 1
            token = b58check(bytes.fromhex(info["contract_address"]))
            os.makedirs(os.path.dirname(OUT), exist_ok=True)
            with open(OUT + ".tmp", "w") as f:
                f.write(
                    f"TRON_WHITELIST_TOKENS={token}\nTRON_REFERENCE_ADDRESS={owner}\n"
                )
            os.rename(OUT + ".tmp", OUT)
            print("deployed TRC20", token)
            return 0
        time.sleep(3)
    print("deployment not solidified")
    return 1


if __name__ == "__main__":
    sys.exit(main())
