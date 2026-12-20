#!/bin/sh
# BNB Smart Chain mock: an upstream geth dev node on a custom genesis with chain id
# 1397, so its signatures are never valid on the ETH (1337) or ARB (412346) mocks.
# geth --dev reuses an initialised datadir when its genesis is merged at block 0
# (terminalTotalDifficulty 0, difficulty 0). The genesis pre-funds the evm-tool admin
# and the simulation master; it is geth's developer genesis (system contract
# predeploys, Cancun and Prague active) with the chain id changed.
set -e

BSC_BLOCK_TIME="${BSC_BLOCK_TIME:=1}"
DATADIR=/root/bsc

if [ ! -d "$DATADIR/geth/chaindata" ]; then
  geth init --datadir "$DATADIR" /mocknet/genesis.json
fi

exec geth \
  --dev \
  --dev.period "$BSC_BLOCK_TIME" \
  --datadir "$DATADIR" \
  --verbosity 2 \
  --nodiscover \
  --http \
  --http.addr 0.0.0.0 \
  --http.port 8545 \
  --http.api "eth,net,web3,txpool,debug" \
  --http.corsdomain "*" \
  --http.vhosts "*"
