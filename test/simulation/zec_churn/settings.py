"""Names and paths shared by the isolated local churn verification tools."""

import ipaddress
import os
import re
from pathlib import Path

REPO = Path(__file__).resolve().parents[3]
RUN_ID = os.environ.get("ZEC_CHURN_RUN_ID", "zec-churn-0916")
if not re.fullmatch(r"zec-churn-[a-z0-9-]+", RUN_ID):
    raise ValueError(
        "ZEC_CHURN_RUN_ID must start with zec-churn- and use lowercase letters, digits or hyphens"
    )
STATE = REPO / ".verification/zec-churn" / RUN_ID
PROJECT = "codex-maya-" + RUN_ID
SCENARIO = os.environ.get("ZEC_SCENARIO", "churn")
if SCENARIO not in ("churn", "expiry"):
    raise ValueError("ZEC_SCENARIO must be churn or expiry")
IMAGE = os.environ.get(
    "ZEC_TEST_IMAGE", "registry.gitlab.com/mayachain/mayanode:mocknet"
)
SUBNET = ipaddress.ip_network(os.environ.get("ZEC_CHURN_SUBNET", "10.91.0.0/24"))
if SUBNET.version != 4 or SUBNET.prefixlen != 24:
    raise ValueError("ZEC_CHURN_SUBNET must be a private IPv4 /24")
if not SUBNET.is_private:
    raise ValueError("ZEC_CHURN_SUBNET must be private")
ADDRESS_PREFIX = str(SUBNET.network_address).rsplit(".", 1)[0] + "."
