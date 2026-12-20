#!/bin/sh
# Bitcoin Cash Node regtest for mocknet. Upstream image, so the RPC credentials
# (mayachain/password, as the simulation expects) are set here.

SIGNER_NAME="${SIGNER_NAME:=mayachain}"
SIGNER_PASSWD="${SIGNER_PASSWD:=password}"
MASTER_ADDR="${BCH_MASTER_ADDR:=qpxh73huzlhjfzcccr03zkpd9nd3wsasegmrreet72}"
BLOCK_TIME=${BLOCK_TIME:=1}
RPC_PORT=${RPC_PORT:=28443}

bch() {
  bitcoin-cli -regtest -rpcport="$RPC_PORT" -rpcuser="$SIGNER_NAME" -rpcpassword="$SIGNER_PASSWD" "$@"
}

# txindex: bifrost reads the funding tx of any input (getrawtransaction)
bitcoind -regtest -txindex -server -printtoconsole=0 \
  -rpcport="$RPC_PORT" -rpcuser="$SIGNER_NAME" -rpcpassword="$SIGNER_PASSWD" \
  -rpcallowip=0.0.0.0/0 -rpcbind=0.0.0.0 &

# give time to bitcoind to start, then mature the master's coinbase
while true; do
  bch generatetoaddress 101 "bchreg:$MASTER_ADDR" && break
  sleep 5
done
bch importaddress "bchreg:$MASTER_ADDR" "" false

# mine a new block every BLOCK_TIME
block=1
while true; do
  echo "------------------------------ BLOCK: $block ------------------------------"
  bch generatetoaddress 1 "bchreg:$MASTER_ADDR"
  sleep "$BLOCK_TIME"
  block=$((block + 1))
done
