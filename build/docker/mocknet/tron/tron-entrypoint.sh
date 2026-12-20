#!/bin/bash
# Mocknet java-tron: a single witness (supernode) that also serves the full-node
# (8090, /wallet) and solidity (8091, /walletsolidity) HTTP APIs. The image ships
# the config files in $HOME (registry.gitlab.com/thorchain/devops/node-launcher
# tron-daemon-4.8.1); the genesis witness/faucet is
# TXhG4Vhrxyu8htL8tBdCmndF66D1jyKgJW (simulation master key).
set -euo pipefail

config="$HOME/mocknet-supernode.conf"
# A single local witness: the default participation floor would stall block
# production (LOW_PARTICIPATION).
sed -i 's/minParticipationRate = 15/minParticipationRate = 0/' "$config"
# The fee estimate and the pre-sign dry-run use constant calls; enable the
# energy estimate API as well.
grep -q 'estimateEnergy = true' "$config" ||
  sed -i 's/^vm = {/vm = {\n  estimateEnergy = true/' "$config"
# TVM upgrades active on mainnet but off on a fresh private chain: without them
# solc >= 0.5 code (SHR selector dispatch, the mocknet TRC20) deploys as a
# no-op contract and every call returns nothing.
grep -q 'allowTvmConstantinople' "$config" ||
  sed -i 's/^committee = {/committee = {\n  allowTvmConstantinople = 1\n  allowTvmSolidity059 = 1\n  allowTvmIstanbul = 1\n  allowTvmLondon = 1/' "$config"

exec /usr/bin/java -Xmx"${TRON_HEAP_SIZE:-1536m}" -XX:+HeapDumpOnOutOfMemoryError \
  -jar FullNode.jar -c "$config" --witness
