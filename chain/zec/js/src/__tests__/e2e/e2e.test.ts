import {
  Config,
  pkToAddr,
  testnetPrefix,
  sendRawTransaction,
  buildTx,
  signAndFinalize,
  isValidAddr,
  mainnetPrefix,
  getUTXOS,
  getBlockCount,
  waitForTransaction,
  generateBlocks,
} from "../../index";
import { getZcashRpcUrl } from "../../helpers";

const config: Config = {
  server: {
    host: getZcashRpcUrl(),
    user: "mayachain",
    password: "password",
  },
  mainnet: false,
};

// Helper to wait for next block
async function waitForNextBlock(ms: number = 3000): Promise<void> {
  await new Promise((resolve) => setTimeout(resolve, ms));
}

test("get address of pubkey", () => {
  const addr = pkToAddr(
    Buffer.from(
      "02aa7ef4b1958837763303a675dea8f63eaf264494072f086acdbc78d0decb0d0f",
      "hex",
    ),
    Buffer.from(testnetPrefix),
  );
  expect(addr).toBe("tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW");
});

test("tx fee", async () => {
  const utxos = await getUTXOS("tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW", config);
  const tip = await getBlockCount(config);
  const utx = await buildTx(
    tip + 20,
    "tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW",
    "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
    1000000,
    utxos,
    "regtest",
  );
  expect(utx.fee).toBe(15000);
});

test("not enough funds", async () => {
  const utxos = await getUTXOS("tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW", config);
  const tip = await getBlockCount(config);
  await expect(
    buildTx(
      tip + 20,
      "tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW",
      "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
      1000000000000,
      utxos,
      "regtest",
      "MEMO",
    ),
  ).rejects.toThrow("Not enough funds");
});

test("invalid address", () => {
  expect(
    isValidAddr(
      "tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW",
      Buffer.from(testnetPrefix),
    ),
  ).toBeTruthy();
  expect(
    isValidAddr(
      "t1R97mnhVqcE7Yq8p7yL4E29gy8etq9V9pG",
      Buffer.from(testnetPrefix),
    ),
  ).toBeFalsy();
  expect(
    isValidAddr(
      "t1R97mnhVqcE7Yq8p7yL4E29gy8etq9V9pG",
      Buffer.from(mainnetPrefix),
    ),
  ).toBeTruthy();
  expect(
    isValidAddr("tminvalidaddress", Buffer.from(testnetPrefix)),
  ).toBeFalsy();
});

test("invalid t2t tx", async () => {
  // "from" address is from the wrong network (mainnet)
  await expect(
    getUTXOS("t1R97mnhVqcE7Yq8p7yL4E29gy8etq9V9pG", config),
  ).rejects.toThrow();
});

test("create/send t2t tx", async () => {
  try {
    const utxos = await getUTXOS("tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW", config);
    const tip = await getBlockCount(config);
    const utx = await buildTx(
      tip + 20,
      "tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW",
      "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
      1000000,
      utxos,
      "regtest",
    );
    const txb = await signAndFinalize(
      utx.height,
      "458e7fb32f0f0f4b7df08b6eb1e269d59366920f5f800f907e7746b600cf516c",
      utx.inputs,
      utx.outputs,
      "regtest",
    );
    const txid = await sendRawTransaction(txb, config);
    expect(typeof txid).toBe("string");
    // Generate blocks to confirm the transaction
    await generateBlocks(1, config);
    // Wait for transaction to be confirmed
    await waitForTransaction(txid, config);
    // Wait for next block to avoid UTXO conflicts
    await waitForNextBlock();
  } catch (error: any) {
    throw error;
  }
});

test("create/send t2t tx with memo", async () => {
  const utxos = await getUTXOS("tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW", config);
  const tip = await getBlockCount(config);
  const utx = await buildTx(
    tip + 20,
    "tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW",
    "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
    1000000,
    utxos,
    "regtest",
    "swap:cacao:maya1a7gg93dgwlulsrqf6qtage985ujhpu068zllw7",
  );
  const txb = await signAndFinalize(
    utx.height,
    "458e7fb32f0f0f4b7df08b6eb1e269d59366920f5f800f907e7746b600cf516c",
    utx.inputs,
    utx.outputs,
    "regtest",
  );
  const txid = await sendRawTransaction(txb, config);
  expect(typeof txid).toBe("string");
  // Generate blocks to confirm the transaction
  await generateBlocks(1, config);
  // Wait for transaction to be confirmed
  await waitForTransaction(txid, config);
  // Wait for next block to avoid UTXO conflicts
  await waitForNextBlock();
});

test("send tx with memo and insufficient fee", async () => {
  const utxos = await getUTXOS("tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW", config);
  const tip = await getBlockCount(config);

  // Build transaction with memo using the library's fee calculation
  const utx = await buildTx(
    tip + 20,
    "tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW",
    "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
    1000000,
    utxos,
    "regtest",
    "swap:cacao:maya1a7gg93dgwlulsrqf6qtage985ujhpu068zllw7",
  );

  // Verify the fee matches the current getFee implementation for this scenario
  expect(utx.fee).toBe(25000);

  // Manually reduce the change output to simulate insufficient fee
  const modifiedOutputs = [...utx.outputs];
  // Find the change output (first output to our own address)
  const changeIndex = modifiedOutputs.findIndex(
    (o) =>
      o.type === "pkh" && o.address === "tmUzzEDRjvE3QC8RBUFD7DTi5LLL4zAEvKW",
  );
  if (changeIndex >= 0) {
    const changeOutput = modifiedOutputs[changeIndex];
    if (changeOutput.type === "pkh") {
      // Increase change by 25000 sats (reducing fee from 30000 to 5000)
      // This should be below the minimum relay fee
      modifiedOutputs[changeIndex] = {
        type: "pkh",
        address: changeOutput.address,
        amount: changeOutput.amount + 25000,
      };
    }
  }

  // Try to sign and send with insufficient fee
  const txb = await signAndFinalize(
    utx.height,
    "458e7fb32f0f0f4b7df08b6eb1e269d59366920f5f800f907e7746b600cf516c",
    utx.inputs,
    modifiedOutputs,
    "regtest",
  );

  // This should fail due to insufficient fee
  await expect(sendRawTransaction(txb, config)).rejects.toThrow(
    "Unpaid actions is higher than the limit",
  );
});
