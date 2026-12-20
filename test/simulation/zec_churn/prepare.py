#!/usr/bin/env python3
"""Prepare an isolated five-identity mocknet from the repository Compose model."""
import copy
import json
import os
import shutil
import subprocess
from pathlib import Path

from settings import ADDRESS_PREFIX, IMAGE, PROJECT, REPO, SCENARIO, STATE, SUBNET

NAMES = ["dog", "cat", "fox", "pig", "frog"]


def main():
    STATE.mkdir(parents=True, exist_ok=True)
    env = dict(
        os.environ,
        COMPOSE_PROJECT_NAME=PROJECT,
        THOR_SIGNER_SEED_PHRASE="cat " * 23 + "crawl",
    )
    cfg = json.loads(
        subprocess.check_output(
            [
                "docker",
                "compose",
                "-f",
                "build/docker/docker-compose.yml",
                "--profile",
                "mocknet-cluster",
                "config",
                "--format",
                "json",
            ],
            cwd=REPO,
            env=env,
        )
    )
    services = cfg["services"]
    services.pop("mayanode-dog")
    services.pop("bifrost-dog")
    for prefix in ["mayanode", "bifrost"]:
        frog = copy.deepcopy(services[prefix + "-pig"])
        frog["environment"]["SIGNER_SEED_PHRASE"] = "frog " * 23 + "flat"
        frog["hostname"] = prefix + "-frog"
        if prefix == "mayanode":
            frog["environment"]["SEED"] = "mayanode-frog"
        else:
            frog["environment"]["CHAIN_API"] = "mayanode-frog:1317"
            frog["environment"]["CHAIN_RPC"] = "mayanode-frog:26657"
        for volume in frog["volumes"]:
            if volume["type"] == "volume":
                volume["source"] = volume["source"].replace("-pig", "-frog")
        services[prefix + "-frog"] = frog
        cfg["volumes"][prefix + "-frog"] = {"name": PROJECT + "_" + prefix + "-frog"}
    scripts = STATE / "scripts"
    shutil.copytree(REPO / "build/scripts", scripts, dirs_exist_ok=True)
    shutil.copy2(Path(__file__).with_name("validator.sh"), scripts / "zec-validator.sh")
    (scripts / "zec-validator.sh").chmod(0o755)
    bifrost_script = scripts / "bifrost.sh"
    readiness = """
if [ -n "$PEER" ]; then
  deadline=$((SECONDS + 900))
  until curl --max-time 5 -sf "http://$PEER:6040/p2pid" >/dev/null; do
    if [ "$SECONDS" -ge "$deadline" ]; then exit 1; fi
    sleep 2
  done
fi
"""
    bifrost_script.write_text(
        bifrost_script.read_text().replace('exec "$@"', readiness + '\nexec "$@"')
    )
    accounts = {}
    for name in NAMES:
        output = subprocess.check_output(
            [str(STATE / "client"), "address", name], env=env
        ).decode()
        accounts[name] = json.loads(output.splitlines()[-1])
    genesis = (scripts / "genesis.sh").read_text()
    marker = "      # local cluster accounts for genesis nodes"
    assert marker in genesis
    funding = "\n".join(
        '      add_account "' + accounts[name]["maya"] + '" cacao 30000000000000'
        for name in NAMES[1:]
    )
    mimirs = [
        {"key": "HALTCHURNING", "value": "1"},
        {"key": "CACAOPoolEnabled", "value": "1"},
        {"key": "DesiredValidatorSet", "value": "4"},
        {"key": "ChurnInterval", "value": "30"},
        {"key": "ChurnRetryInterval", "value": "300" if SCENARIO == "expiry" else "10"},
    ]
    if SCENARIO == "expiry":
        mimirs.append({"key": "StopFundYggdrasil", "value": "1"})
    funding += (
        "\n      jq '.app_state.mayachain.mimirs = "
        + json.dumps(mimirs)
        + "' <~/.mayanode/config/genesis.json >/tmp/genesis.json\n      mv /tmp/genesis.json ~/.mayanode/config/genesis.json\n"
    )
    (scripts / "genesis.sh").write_text(genesis.replace(marker, funding + marker))
    cfg["networks"] = {
        "default": {
            "name": PROJECT + "_default",
            "ipam": {"config": [{"subnet": str(SUBNET)}]},
        }
    }
    for key, service in services.items():
        service["container_name"] = PROJECT + "-" + key
        service.pop("build", None)
        service.pop("profiles", None)
        service["ports"] = []
        service["restart"] = "no"
        for volume in service.get("volumes", []):
            if volume.get("target") == "/docker/scripts":
                volume["source"] = str(scripts)
        if key.startswith(("mayanode", "bifrost")):
            service["image"] = IMAGE
            environment = service["environment"]
            environment.update(GOMAXPROCS="2", BOND="true")
            if SCENARIO == "expiry":
                environment["GOMEMLIMIT"] = "1GiB"
            name = "dog" if key in ("mayanode", "bifrost") else key.split("-")[1]
            index = NAMES.index(name)
            if key.startswith("mayanode"):
                environment["MAYA_TENDERMINT_CONSENSUS_TIMEOUT_COMMIT"] = environment[
                    "THOR_BLOCK_TIME"
                ]
                address = ADDRESS_PREFIX + str(100 + index)
                if key != "mayanode":
                    service["entrypoint"] = ["/docker/scripts/zec-validator.sh"]
                    environment["BIFROST_IP"] = ADDRESS_PREFIX + str(120 + index)
                    environment["SEEDS"] = "mayanode"
            else:
                address = ADDRESS_PREFIX + str(120 + index)
                environment["EXTERNAL_IP"] = address
                environment["ZCASH_HOST"] = "http://host.docker.internal:18243"
                environment["BIFROST_SIGNER_KEYGEN_TIMEOUT"] = "45s"
                environment["BIFROST_SIGNER_KEYSIGN_TIMEOUT"] = "40s"
                environment["BIFROST_SIGNER_RESCHEDULE_BUFFER_BLOCKS"] = (
                    "150" if os.environ.get("ZEC_EARLY_DROP") == "1" else "5"
                )
                service["extra_hosts"] = ["host.docker.internal:host-gateway"]
            service["networks"] = {"default": {"ipv4_address": address}}
    services["mayanode"]["environment"]["EXTERNAL_IP"] = ADDRESS_PREFIX + "120"
    for key, host, target in [
        ("mayanode", 3317, 1317),
        ("mayanode", 36657, 26657),
        ("bifrost", 6042, 6040),
        ("zebra", 18242, 18232),
    ]:
        services[key]["ports"].append(
            {"target": target, "published": str(host), "host_ip": "127.0.0.1"}
        )
    cfg.pop("secrets", None)
    (STATE / "compose.json").write_text(json.dumps(cfg, indent=2) + "\n")
    (STATE / "accounts.json").write_text(json.dumps(accounts, indent=2) + "\n")
    subprocess.run(
        [
            "docker",
            "compose",
            "-p",
            PROJECT,
            "-f",
            str(STATE / "compose.json"),
            "config",
            "-q",
        ],
        check=True,
    )
    print(STATE / "compose.json")


if __name__ == "__main__":
    main()
