#!/usr/bin/env python3
"""Exercise real ZEC TSS signing through validator churn or unconfirmed expiry."""
import base64
import json
import os
import subprocess
import time
import urllib.request
from decimal import Decimal

from settings import PROJECT, SCENARIO, STATE

API = "http://127.0.0.1:3317"
RPC = "http://127.0.0.1:36657"
ZEC = "http://127.0.0.1:18242"
GATE = "http://127.0.0.1:18243"
ENV = dict(
    os.environ,
    BIFROST_MAYACHAIN_CHAIN_HOST="localhost:3317",
    BIFROST_MAYACHAIN_CHAIN_RPC="localhost:36657",
    ZEC_RPC=ZEC,
)
COMPOSE = ["docker", "compose", "-p", PROJECT, "-f", str(STATE / "compose.json")]
NAMES = ["dog", "cat", "fox", "pig"]
RESULT = {"scenario": SCENARIO}
SIGNERS = ["bifrost", "bifrost-cat", "bifrost-fox", "bifrost-pig"]


def get(url, data=None):
    req = urllib.request.Request(
        url,
        data=json.dumps(data).encode() if data else None,
        headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(req, timeout=15) as response:
        return json.load(response)


def zrpc(method, params=None):
    response = get(
        ZEC, {"jsonrpc": "2.0", "id": 1, "method": method, "params": params or []}
    )
    if response.get("error"):
        raise RuntimeError(response["error"])
    return response["result"]


def save(name, value):
    (STATE / (name + ".json")).write_text(json.dumps(value, indent=2) + "\n")
    return value


def log(message):
    print(time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), message, flush=True)


def wait(label, predicate, timeout=900):
    log("waiting: " + label)
    deadline = time.monotonic() + timeout
    last_error = None
    while time.monotonic() < deadline:
        try:
            result = predicate()
            if result:
                log("ready: " + label)
                return result
        except Exception as exc:
            last_error = str(exc)
        time.sleep(3)
    raise RuntimeError("timeout: " + label + "; last error: " + str(last_error))


def client(*args):
    result = subprocess.run(
        [str(STATE / "client"), *map(str, args)],
        env=ENV,
        capture_output=True,
        text=True,
        timeout=180,
    )
    with (STATE / "client.log").open("a") as stream:
        stream.write(" ".join(map(str, args)) + "\n" + result.stdout + result.stderr)
    if result.returncode:
        raise RuntimeError(result.stderr[-2000:])
    return json.loads(result.stdout.splitlines()[-1])


def confirmed(txid):
    try:
        response = get(RPC + "/tx?hash=0x" + txid)["result"]
    except (KeyError, urllib.error.HTTPError):
        return False
    if response["tx_result"]["code"] != 0:
        raise RuntimeError("transaction rejected: " + json.dumps(response))
    return response


def set_mimir(key, value):
    current = get(API + "/mayachain/mimir").get(key.upper())
    if current == value:
        return
    for name in ["dog"]:
        txid = None
        for _ in range(15):
            try:
                txid = client("mimir", name, key, value)["txid"]
                break
            except RuntimeError:
                time.sleep(2)
        if txid is None:
            raise RuntimeError("could not broadcast " + key + " vote from " + name)
        wait("confirmed " + key + " vote from " + name, lambda: confirmed(txid), 90)
    wait(
        "effective " + key,
        lambda: get(API + "/mayachain/mimir").get(key.upper()) == value,
        90,
    )


def nodes():
    return get(API + "/mayachain/nodes")


def active_nodes(count):
    current = nodes()
    return current if sum(n["status"] == "Active" for n in current) == count else False


def vaults():
    return get(API + "/mayachain/vaults/asgard")


def active_vault(count):
    matching = [
        v
        for v in vaults()
        if v["status"] == "ActiveVault" and len(v["membership"]) == count
    ]
    return matching[0] if len(matching) == 1 else False


def bifrost_ready(service):
    response = subprocess.run(
        [
            "docker",
            "exec",
            PROJECT + "-mayanode",
            "curl",
            "--max-time",
            "3",
            "-sf",
            "http://" + service + ":6040/p2pid",
        ],
        capture_output=True,
        text=True,
    )
    return response.returncode == 0 and bool(response.stdout.strip())


def pause_miner():
    subprocess.run(
        ["docker", "kill", "--signal", "STOP", PROJECT + "-zebra"], check=True
    )
    for _ in range(10):
        height = zrpc("getblockcount")
        time.sleep(2)
        if zrpc("getblockcount") == height:
            if zrpc("getblockchaininfo")["blocks"] != height:
                raise RuntimeError("Zebra RPC did not remain live at stable height")
            return height
    raise RuntimeError("Docker STOP did not pause the miner")


def resume_miner():
    subprocess.run(
        ["docker", "kill", "--signal", "CONT", PROJECT + "-zebra"], check=True
    )


def signer_records(service, reservations=False):
    container = PROJECT + "-" + service
    snapshot = STATE / (service + "-signer-snapshot-" + str(time.time_ns()))
    subprocess.run(["docker", "pause", container], check=True, capture_output=True)
    try:
        subprocess.run(
            [
                "docker",
                "cp",
                container
                + (
                    ":/var/data/bifrost/observer/ZEC"
                    if reservations
                    else ":/var/data/bifrost/signer_db"
                ),
                str(snapshot),
            ],
            check=True,
            capture_output=True,
        )
    finally:
        subprocess.run(
            ["docker", "unpause", container], check=True, capture_output=True
        )
    return json.loads(
        subprocess.check_output(
            [
                str(STATE / "client"),
                "reservations" if reservations else "checkpoint",
                str(snapshot),
            ]
        )
    )


def maya_height():
    return int(get(RPC + "/status")["result"]["sync_info"]["latest_block_height"])


def expiry_scenario(raw, expiry, checkpoints, swap, recipient):
    original_id = client("txid", raw)["txid"]
    original_height = checkpoints[0]["records"][0]["Height"]
    RESULT.update(original_txid=original_id, original_maya_height=original_height)
    save("original-keysign", get(API + "/mayachain/keysign/" + str(original_height)))
    early_drop = os.environ.get("ZEC_EARLY_DROP") == "1"
    RESULT["early_queue_drop_restart"] = early_drop
    if early_drop:
        wait(
            "generic signer cutoff reached with ZEC still mineable",
            lambda: maya_height() > original_height + 160,
            480,
        )
        dropped = {service: signer_records(service) for service in SIGNERS}
        if any(
            row["TxOutItem"]["in_hash"].lower() == swap.lower()
            for rows in dropped.values()
            for row in rows
        ):
            raise RuntimeError("original queue item survived the generic cutoff")
        save("early-dropped-signer-records", dropped)
        before = {service: signer_records(service, True) for service in SIGNERS}
        holders = [
            service
            for service, rows in before.items()
            if any(row.get("transaction_id") == original_id for row in rows)
        ]
        if not holders or zrpc("getblockcount") >= expiry:
            raise RuntimeError("missing durable reservation before expiry/restart")
        save("reservations-before-restart", before)
        # Keep bootstrap peers available: the fixture's standby startup waits
        # for the seed node's readiness endpoint.
        for service in SIGNERS:
            subprocess.run(COMPOSE + ["restart", service], check=True)
            wait(
                service + " restarted",
                lambda service=service: bifrost_ready(service),
                120,
            )
        after = {service: signer_records(service, True) for service in holders}
        if any(
            not any(row.get("transaction_id") == original_id for row in rows)
            for rows in after.values()
        ):
            raise RuntimeError("restart lost the original transaction reservation")
        save("reservations-after-restart", after)
        RESULT["restart_maya_height"] = maya_height()
    resume_miner()
    wait(
        "original expiry plus ten-block margin passed without broadcasting",
        lambda: zrpc("getblockcount") >= expiry + 10,
        180,
    )
    expired_tip = pause_miner()
    RESULT["expired_zec_tip"] = expired_tip

    # Require the expiry path itself, not deletion by the generic MAYA-age cutoff.
    def retired():
        evidence = {}
        for holder in checkpoints:
            service = holder["service"]
            lines = subprocess.check_output(
                ["docker", "logs", PROJECT + "-" + service], stderr=subprocess.STDOUT
            ).decode()
            matching = [
                line
                for line in lines.splitlines()
                if "retiring expired transaction; awaiting MAYAChain rescheduling"
                in line
                and swap.lower() in line.lower()
            ]
            if not matching and not early_drop:
                return False
            evidence[service] = matching
        records = {service: signer_records(service) for service in SIGNERS}
        if any(
            row["Height"] == original_height
            and row["TxOutItem"]["in_hash"].lower() == swap.lower()
            for rows in records.values()
            for row in rows
        ):
            return False
        reservations = {service: signer_records(service, True) for service in SIGNERS}
        if any(
            row.get("transaction_id") == original_id
            for rows in reservations.values()
            for row in rows
        ):
            return False
        save("retired-reservations", reservations)
        save("retirement-logs", evidence)
        save("retired-signer-records", records)
        return True

    wait("original attempt retired from signer storage", retired, 120)
    RESULT["retirement_maya_height"] = maya_height()
    if not early_drop and RESULT["retirement_maya_height"] >= original_height + 300 - 5:
        raise RuntimeError("retirement reached the generic queue-drop cutoff")
    pending = save("expired-unpaid-tx", get(API + "/mayachain/tx/details/" + swap))
    if pending.get("out_txs") or zrpc("getaddressutxos", [{"addresses": [recipient]}]):
        raise RuntimeError("original payment was observed or paid before replacement")
    lookup = save(
        "expired-original-lookup",
        get(
            ZEC,
            {
                "jsonrpc": "2.0",
                "id": 1,
                "method": "getrawtransaction",
                "params": [original_id, 1],
            },
        ),
    )
    if not lookup.get("error") or lookup["error"].get("code") != -5:
        raise RuntimeError("original transaction absence was not established")
    rejected = save(
        "expired-original-rejection",
        get(
            ZEC,
            {
                "jsonrpc": "2.0",
                "id": 1,
                "method": "sendrawtransaction",
                "params": [raw],
            },
        ),
    )
    if (
        not rejected.get("error")
        or "expir" not in json.dumps(rejected["error"]).lower()
    ):
        raise RuntimeError("Zebra did not reject the original specifically for expiry")

    # Mining remains paused while MAYA naturally reschedules and TSS signs again.
    def replacement_payload():
        candidates = [
            (digest, value)
            for digest, value in get(GATE)["payloads"].items()
            if value["raw"] != raw
        ]
        if len(candidates) > 1:
            raise RuntimeError("more than one replacement payload was captured")
        return candidates[0] if candidates else False

    digest, replacement = wait(
        "MAYA rescheduled and signed a replacement", replacement_payload, 2400
    )
    replacement_raw = replacement["raw"]
    replacement_id = client("txid", replacement_raw)["txid"]
    replacement_expiry = int.from_bytes(bytes.fromhex(replacement_raw)[16:20], "little")
    if (
        replacement_id == original_id
        or not expired_tip < replacement_expiry <= expired_tip + 35
    ):
        raise RuntimeError(
            "replacement did not receive a fresh identity and live expiry"
        )
    records = {service: signer_records(service) for service in SIGNERS}
    save("replacement-signer-records", records)
    matching = [
        row
        for rows in records.values()
        for row in rows
        if base64.b64decode(row.get("SignedTx") or "").hex() == replacement_raw
    ]
    if not matching:
        raise RuntimeError("replacement signed bytes were not persisted")
    replacement_height = matching[0]["Height"]
    for row in matching:
        checkpoint = json.loads(base64.b64decode(row["Checkpoint"]))
        if (
            row["Height"] != replacement_height
            or replacement_height < original_height + 300
            or row["TxOutItem"]["in_hash"].lower() != swap.lower()
            or row["TxOutItem"]["to"] != recipient
            or checkpoint["Height"] <= expiry - 35 + 1
        ):
            raise RuntimeError(
                "replacement does not belong to a fresh scheduled attempt"
            )
    scheduled = save(
        "replacement-keysign",
        get(API + "/mayachain/keysign/" + str(replacement_height)),
    )
    replaced = save(
        "rescheduled-original-keysign",
        get(API + "/mayachain/keysign/" + str(original_height)),
    )
    for response, is_original in [(scheduled, False), (replaced, True)]:
        items = [
            tx
            for tx in response["keysign"]["tx_array"]
            if tx["in_hash"].lower() == swap.lower()
        ]
        if len(items) != 1 or bool(items[0].get("out_hash")) != is_original:
            raise RuntimeError("MAYA did not replace the original outbound schedule")
    RESULT.update(
        replacement_txid=replacement_id,
        replacement_expiry_height=replacement_expiry,
        replacement_maya_height=replacement_height,
    )
    get(GATE + "/gate", {"closed": False})
    wait(
        "Bifrost broadcast the replacement",
        lambda: any(
            entry["digest"] == digest
            and entry["reply"].get("result") == replacement_id
            and not entry["reply"].get("error")
            for entry in get(GATE)["forwards"]
        ),
        120,
    )
    resume_miner()
    wait(
        "replacement confirmed",
        lambda: zrpc("getrawtransaction", [replacement_id, 1]).get("confirmations", 0)
        > 0,
        120,
    )
    wait(
        "MAYA observed the replacement",
        lambda: any(
            tx.get("id", "").lower() == replacement_id.lower()
            for tx in get(API + "/mayachain/tx/details/" + swap).get("out_txs", [])
        ),
        300,
    )
    end_height = maya_height() + 600
    wait("two further rescheduling periods", lambda: maya_height() >= end_height, 4200)
    payments = save(
        "recipient-utxos", zrpc("getaddressutxos", [{"addresses": [recipient]}])
    )
    final = save("final-tx", get(API + "/mayachain/tx/details/" + swap))
    outbounds = [tx for tx in final.get("out_txs", []) if tx.get("chain") == "ZEC"]
    queue = save("final-outbound-queue", get(API + "/mayachain/queue/outbound"))
    if (
        {p["txid"].lower() for p in payments} != {replacement_id.lower()}
        or len(outbounds) != 1
        or outbounds[0]["id"].lower() != replacement_id.lower()
        or outbounds[0]["to_address"] != recipient
        or any(tx["in_hash"].lower() == swap.lower() for tx in queue)
    ):
        raise RuntimeError("replacement was not paid and reconciled exactly once")
    paid = sum(int(p["satoshis"]) for p in payments)
    observed = sum(
        int(c["amount"]) for c in outbounds[0]["coins"] if c["asset"] == "ZEC.ZEC"
    )
    if paid <= 0 or paid != observed:
        raise RuntimeError("recipient amount does not match MAYA's observed payment")
    if not active_nodes(4) or active_vault(4)["pub_key"] != RESULT["initial_vault"]:
        raise RuntimeError("validator set or vault changed during expiry scenario")
    save("confirmed-replacement", zrpc("getrawtransaction", [replacement_id, 1]))
    save("final-gate", get(GATE))
    save("final-nodes", nodes())
    RESULT.update(passed=True, recipient_zatoshi=paid, final_maya_height=maya_height())
    save("result", RESULT)
    log(
        "PASS: unconfirmed expiry, local retirement, MAYA rescheduling and exactly one replacement payment"
    )


def main():
    wait(
        "four registered nodes",
        lambda: len(nodes()) == 4
        and all(n["preflight_status"]["code"] == 0 for n in nodes()),
    )
    save("registered-nodes", nodes())
    for service in ["bifrost", "bifrost-cat", "bifrost-fox", "bifrost-pig"]:
        wait(service + " TSS ready", lambda service=service: bifrost_ready(service))
    wait("Zebra warm-up", lambda: zrpc("getblockcount") >= 1000)
    set_mimir("HALTCHURNING", 0)
    wait("four active validators", lambda: active_nodes(4), 1200)
    initial = wait("four-member TSS vault", lambda: active_vault(4), 300)
    set_mimir("HALTCHURNING", 1)
    wait(
        "initial retirement complete",
        lambda: not get(API + "/mayachain/network")["vaults_migrating"],
        900,
    )
    save("initial-nodes", nodes())
    save("initial-vaults", vaults())
    RESULT["initial_vault"] = initial["pub_key"]
    version = save("network-version", get(API + "/mayachain/version"))
    if tuple(map(int, version["current"].split("."))) < (1, 133, 0):
        raise RuntimeError("deterministic ZEC signing is not activated")

    # Fund through normal dual-liquidity messages from the public mocknet master.
    addresses = client("address", "master")
    inbound = next(
        a for a in get(API + "/mayachain/inbound_addresses") if a["chain"] == "ZEC"
    )
    maya_lp = client(
        "deposit", "master", 100000000000000, "+:ZEC.ZEC:" + addresses["zec"]
    )["txid"]
    wait("native liquidity transaction", lambda: confirmed(maya_lp), 90)
    zec_lp = client(
        "zec",
        "master",
        10000000000,
        inbound["address"],
        "+:ZEC.ZEC:" + addresses["maya"],
    )["txid"]
    RESULT["liquidity_transactions"] = [maya_lp, zec_lp]
    wait(
        "liquidity inbound recognized",
        lambda: get(API + "/mayachain/tx/details/" + zec_lp).get("finalised_height", 0)
        > 0,
    )
    lp_details = save("liquidity-inbound", get(API + "/mayachain/tx/details/" + zec_lp))
    received = sum(
        int(coin["amount"])
        for coin in lp_details["tx"]["tx"]["coins"]
        if coin["asset"] == "ZEC.ZEC"
    )
    if received != 10000000000:
        raise RuntimeError("liquidity inbound differs from submitted 100 ZEC")
    receipt = save("liquidity-receipt", zrpc("getrawtransaction", [zec_lp, 1]))
    inputs = sum(
        Decimal(
            str(
                zrpc("getrawtransaction", [vin["txid"], 1])["vout"][vin["vout"]][
                    "value"
                ]
            )
        )
        for vin in receipt["vin"]
    )
    outputs = sum(Decimal(str(output["value"])) for output in receipt["vout"])

    def accounted_pool():
        pool = get(API + "/mayachain/pool/ZEC.ZEC")
        utxos = zrpc("getaddressutxos", [{"addresses": [inbound["address"]]}])
        custody = sum(int(output["satoshis"]) for output in utxos)
        return (
            pool["status"] == "Available"
            and 0 < int(pool["balance_asset"]) == custody <= received
        )

    wait("ZEC pool matches confirmed custody", accounted_pool)
    pool = save("pool-before", get(API + "/mayachain/pool/ZEC.ZEC"))
    save(
        "liquidity-accounting",
        {
            "received_zatoshi": received,
            "funding_fee_zatoshi": int((inputs - outputs) * 100000000),
            "pool_balance_zatoshi": int(pool["balance_asset"]),
            "pool_gas_deduction_zatoshi": received - int(pool["balance_asset"]),
        },
    )

    if SCENARIO == "churn":
        # Prepare the fifth participant before holding a payment; it remains standby.
        subprocess.run(
            COMPOSE + ["up", "-d", "--no-build", "mayanode-frog", "bifrost-frog"],
            check=True,
        )
        wait(
            "fifth validator registered",
            lambda: len(nodes()) == 5
            and all(n["preflight_status"]["code"] == 0 for n in nodes()),
            900,
        )
        wait("fifth TSS ready", lambda: bifrost_ready("bifrost-frog"), 900)
        set_mimir("DESIREDVALIDATORSET", 5)

    set_mimir("SIGNINGTRANSACTIONPERIOD", 300 if SCENARIO == "expiry" else 30)
    # Stop just the container's shell miner. Zebra's child RPC process stays live.
    frozen_height = pause_miner()

    RESULT["held_zec_height"] = frozen_height
    get(GATE + "/gate", {"closed": True})
    recipient = client("address", "bird")["zec"]
    RESULT["recipient"] = recipient
    swap = client("deposit", "master", 10000000000, "=:ZEC.ZEC:" + recipient)["txid"]
    RESULT["swap_transaction"] = swap
    wait("swap transaction", lambda: confirmed(swap), 90)
    held = wait("signed outbound captured", lambda: get(GATE)["payloads"], 300)
    if SCENARIO == "expiry" and len(held) != 1:
        raise RuntimeError("expected only the user payment behind the broadcast gate")
    save("pending-payloads", held)
    save("pending-vaults", vaults())
    save("pending-nodes", nodes())
    save("pending-tx", get(API + "/mayachain/tx/details/" + swap))
    raw = next(iter(held.values()))["raw"]
    expiry = int.from_bytes(bytes.fromhex(raw)[16:20], "little")
    RESULT["original_expiry_height"] = expiry
    if not frozen_height < expiry <= frozen_height + 35:
        raise RuntimeError(
            "captured transaction does not have expected live MAYA expiry"
        )
    checkpoints = []
    for service in ["bifrost", "bifrost-cat", "bifrost-fox", "bifrost-pig"]:
        records = signer_records(service)
        matching = [
            r for r in records if base64.b64decode(r.get("SignedTx") or "").hex() == raw
        ]
        if matching:
            if not matching[0].get("Checkpoint"):
                raise RuntimeError("signed outbound has no durable checkpoint")
            checkpoints.append({"service": service, "records": matching})
    if not checkpoints:
        raise RuntimeError(
            "no signer durably retained the captured original transaction"
        )
    save("pending-checkpoints", checkpoints)
    if SCENARIO == "expiry":
        for holder in checkpoints:
            for row in holder["records"]:
                tx = row["TxOutItem"]
                if (
                    tx["in_hash"].lower() != swap.lower()
                    or tx["to"] != recipient
                    or tx["vault_pubkey"] != initial["pub_key"]
                ):
                    raise RuntimeError(
                        "captured transaction is not the requested Asgard payment"
                    )
        expiry_scenario(raw, expiry, checkpoints, swap, recipient)
        return
    set_mimir("HALTCHURNING", 0)
    wait("five active validators during held outbound", lambda: active_nodes(5), 1200)
    replacement = wait(
        "five-member replacement TSS vault", lambda: active_vault(5), 300
    )
    if replacement["pub_key"] == initial["pub_key"]:
        raise RuntimeError("vault public key did not change")
    RESULT["replacement_vault"] = replacement["pub_key"]
    save("churned-nodes", nodes())
    save("churned-vaults", vaults())
    if zrpc("getblockcount") != frozen_height:
        raise RuntimeError("miner did not remain paused during churn")
    if not any(
        v["pub_key"] == initial["pub_key"] and v["status"] == "RetiringVault"
        for v in vaults()
    ):
        raise RuntimeError(
            "old vault is not retiring while original outbound is pending"
        )
    # Release the very same signed bytes; retain the original expiry and txid.
    get(GATE + "/gate", {"closed": False})
    original_digest = next(iter(held))

    def original_replayed():
        for forwarded in get(GATE)["forwards"]:
            if forwarded["digest"] == original_digest and not forwarded["reply"].get(
                "error"
            ):
                return forwarded["reply"]["result"]
        return False

    original_txid = wait(
        "Bifrost replayed original signed bytes", original_replayed, 300
    )
    RESULT["original_txid"] = original_txid
    subprocess.run(
        ["docker", "kill", "--signal", "CONT", PROJECT + "-zebra"], check=True
    )
    wait(
        "original transaction confirmed",
        lambda: zrpc("getrawtransaction", [original_txid, 1]).get("confirmations", 0)
        > 0,
        120,
    )
    set_mimir("HALTCHURNING", 1)
    wait(
        "retiring vault drained",
        lambda: not get(API + "/mayachain/network")["vaults_migrating"],
        900,
    )
    # Wait past the original expiry and two signer retry periods; no second payment may appear.
    wait("past original expiry", lambda: zrpc("getblockcount") > expiry + 5, 180)
    wait(
        "MAYA reconciled original outbound",
        lambda: any(
            tx.get("id", "").lower() == original_txid.lower()
            and tx.get("to_address") == recipient
            for tx in get(API + "/mayachain/tx/details/" + swap).get("out_txs", [])
        ),
        300,
    )
    retry_height = (
        int(get(RPC + "/status")["result"]["sync_info"]["latest_block_height"]) + 60
    )
    wait(
        "two core signer reschedule periods",
        lambda: int(get(RPC + "/status")["result"]["sync_info"]["latest_block_height"])
        >= retry_height,
        600,
    )
    payments = zrpc("getaddressutxos", [{"addresses": [recipient]}])
    transactions = {p["txid"] for p in payments}
    if transactions != {original_txid}:
        raise RuntimeError(
            "expected exactly one recipient payment: " + json.dumps(payments)
        )
    final = zrpc("getrawtransaction", [original_txid, 1])
    save("confirmed-original", final)
    save("recipient-utxos", payments)
    save("final-vaults", vaults())
    save("final-nodes", nodes())
    final_tx = save("final-tx", get(API + "/mayachain/tx/details/" + swap))
    outbounds = [tx for tx in final_tx.get("out_txs", []) if tx.get("chain") == "ZEC"]
    if (
        len(outbounds) != 1
        or outbounds[0].get("id", "").lower() != original_txid.lower()
        or outbounds[0].get("to_address") != recipient
    ):
        raise RuntimeError("MAYA did not account for exactly the original outbound")
    retired = save("retired-vault", get(API + "/mayachain/vault/" + initial["pub_key"]))
    if retired["status"] != "InactiveVault" or any(
        int(c["amount"]) for c in retired.get("coins", []) if c["asset"] == "ZEC.ZEC"
    ):
        raise RuntimeError("retired vault still has active ZEC liability")
    RESULT["passed"] = True
    save("result", RESULT)
    log(
        "PASS: original ZEC payment confirmed once across actual four-to-five validator churn"
    )


if __name__ == "__main__":
    try:
        main()
    except Exception as error:
        RESULT.update(passed=False, error=str(error))
        save("result", RESULT)
        raise
    finally:
        # Restore only our local fault controls. Keep containers and evidence for inspection.
        try:
            get(GATE + "/gate", {"closed": False})
        except Exception:
            pass
        subprocess.run(
            ["docker", "kill", "--signal", "CONT", PROJECT + "-zebra"],
            check=False,
        )
