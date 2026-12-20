#!/bin/sh

ETH_BLOCK_TIME="${ETH_BLOCK_TIME:=5}"

geth --ws \
  --ws.addr=0.0.0.0 \
  --ws.api=eth,net,web3,debug,txpool \
  --ws.origins="*" \
  --dev \
  --dev.period "$ETH_BLOCK_TIME" \
  --verbosity 2 \
  --datadir "data" \
  -mine \
  -http \
  --http.addr 0.0.0.0 \
  --http.port 8545 \
  --http.api "eth,net,web3,miner,txpool,debug" \
  --http.corsdomain "*" \
  -nodiscover \
  --http.vhosts="*"
GETH_PID=$!

# wait until RPC is ready
until curl -s http://localhost:8545 >/dev/null 2>&1; do sleep 1; done

while true; do
  current_block=$(geth attach http://localhost:8545 --exec 'eth.blockNumber' 2>/dev/null)
  echo "------------------------------ BLOCK: $current_block ------------------------------"
  geth attach http://localhost:8545 --exec 'miner.start(1); admin.sleepBlocks(1); miner.stop();' >/dev/null 2>&1
  sleep "$ETH_BLOCK_TIME"
done &

wait $GETH_PID
