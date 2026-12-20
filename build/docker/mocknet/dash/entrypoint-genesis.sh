#!/bin/bash

BLOCK_TIME=${BLOCK_TIME:=2}
# BOOTSTRAP_BLOCK_TIME controls how fast we mine during initial startup (sync + masternode
# registration + quorum formation). Once Dash is ready and the master account is funded,
# we switch the background miner loop to BLOCK_TIME for the actual simulation run.
BOOTSTRAP_BLOCK_TIME=${BOOTSTRAP_BLOCK_TIME:=2}
MASTER_ADDR="${DASH_MASTER_ADDR:=yTPDMMXarsNWKC9NDTfHREkTGNqSWE555Y}"

# Load shared Dash mocknet helpers from the mounted `/mocknet` volume so these entrypoint scripts
# and `core.sh` stay in sync and can be edited in this repo.
# Older versions sourced `/scripts/core.sh` (baked into the node-launcher image). That worked,
# but it was harder to change and could drift from the `/mocknet/*` scripts we mount at runtime.
. /mocknet/core.sh

genesisAddress=""
minerpid=""

startminer() {
  interval="$1"
  echo "Starting background miner with block interval=${interval}s"
  while true; do
    dash-cli generatetoaddress 1 "$genesisAddress" &>/dev/null
    sleep "$interval"
  done &
  minerpid="$!"
}

stopminer() {
  if [[ -z ${minerpid} ]]; then
    return
  fi
  kill "${minerpid}" 2>/dev/null || true
  wait "${minerpid}" 2>/dev/null || true
  minerpid=""
}

verifyinstantsendandchainlocks() {
  interval="$1"
  while true; do
    echo "Verifying instantsend and chainlock..."
    hash=$(dash-cli sendtoaddress "$genesisAddress" 10)
    sleep "$interval"
    rawtx=$(dash-cli getrawtransaction "$hash" true)
    echo "--> tx hash: $hash"
    instantlock=$(echo "$rawtx" | jq '.instantlock')
    chainlock=$(echo "$rawtx" | jq '.chainlock')

    if [[ $instantlock == "true" && $chainlock == "true" ]]; then
      echo "--> instantlock OK"
      echo "--> chainlock OK"
      break
    fi

    if [[ $instantlock != "true" ]]; then
      echo "--> instantlock FAILED"
    fi
    if [[ $chainlock != "true" ]]; then
      echo "--> chainlock FAILED"
    fi
  done
}

genesis() {
  printsignerconfig
  echo "BOOTSTRAP_BLOCK_TIME     $BOOTSTRAP_BLOCK_TIME"
  echo "BLOCK_TIME               $BLOCK_TIME"

  writedashdconfig

  # trunk-ignore(shellcheck/SC2154)
  dashd 1>"$logPath" &
  # trunk-ignore(shellcheck/SC2034): Used in core.sh when this process is running
  dashdpid="$!"

  waitforverificationprogresscomplete "$(hostname)"

  echo "Creating default wallet"
  dash-cli createwallet ""

  # Import master address for monitoring
  echo "Importing master address: $MASTER_ADDR"
  dash-cli importaddress "$MASTER_ADDR" "" false

  echo "Creating genesis address for quorum setup"
  genesisAddress=$(dash-cli getnewaddress "")
  echo "--> $genesisAddress"

  # Mine initial blocks to genesis address (so we can spend from it for masternode setup)
  # trunk-ignore(shellcheck/SC2154)
  echo "Generating $initialBlocks initial blocks to genesis address..."
  dash-cli generatetoaddress "$initialBlocks" "$genesisAddress" >/dev/null

  waitforblock "$(hostname)" "$initialBlocks"

  # Mine continuous blocks to genesis address (fast during bootstrap, then switch to BLOCK_TIME).
  startminer "$BOOTSTRAP_BLOCK_TIME"

  waitforblock dash2 "$initialBlocks"
  waitformasternodestatus dash2 READY
  waitformasternodesync dash2

  waitforblock dash3 "$initialBlocks"
  waitformasternodestatus dash3 READY
  waitformasternodesync dash3

  waitforblock dash4 "$initialBlocks"
  waitformasternodestatus dash4 READY
  waitformasternodesync dash4

  waitforblock dash5 "$initialBlocks"
  waitformasternodestatus dash5 READY
  waitformasternodesync dash5

  waitforpeerconnections "$(hostname)" 4

  echo "Activating sporks..."
  dash-cli sporkupdate SPORK_2_INSTANTSEND_ENABLED 0
  dash-cli sporkupdate SPORK_3_INSTANTSEND_BLOCK_FILTERING 0
  dash-cli sporkupdate SPORK_9_SUPERBLOCKS_ENABLED 0
  dash-cli sporkupdate SPORK_17_QUORUM_DKG_ENABLED 0
  dash-cli sporkupdate SPORK_19_CHAINLOCKS_ENABLED 0
  # dash-cli sporkupdate SPORK_21_QUORUM_ALL_CONNECTED 1

  while true; do
    dash-cli generatetoaddress 1 "$genesisAddress" &>/dev/null
    count=$(dash-cli quorum list | jq ".llmq_test | length")
    if [[ $count -ge "2" ]]; then
      break
    fi
    sleep 0.1
  done &

  waitforquorumwithname llmq_test
  printtimetostart

  waitBlocks=8
  waitTime=$((BOOTSTRAP_BLOCK_TIME * waitBlocks))
  echo "Waiting for $waitTime seconds ($waitBlocks blocks)"
  sleep "$waitTime"

  verifyinstantsendandchainlocks "$BOOTSTRAP_BLOCK_TIME"
  sleep 8

  # From this point on we want a longer mempool window for InstantSend testing.
  # Restart the background miner loop with the steady-state BLOCK_TIME.
  stopminer
  startminer "$BLOCK_TIME"

  # Fund master address for simulation tests
  echo "Funding master address for simulation tests: $MASTER_ADDR"
  dash-cli sendtoaddress "$MASTER_ADDR" 50000
  dash-cli generatetoaddress 1 "$genesisAddress"

  # Check master address balance
  sleep 2
  masterBalance=$(dash-cli getreceivedbyaddress "$MASTER_ADDR" 0 2>/dev/null || echo "0")
  echo "Master address balance: $masterBalance DASH"

  echo "Following dashd log from start:"

  tail -f -n +1 "$logPath"
}

genesis &
exitonsigterm
