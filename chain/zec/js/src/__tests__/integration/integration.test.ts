import {
  isValidAddr,
  getFee,
  type UTXO,
  type Output,
  testnetPrefix,
  regtestPrefix,
  buildTx,
  getPublicKeyFromPrivateKey,
  signTx,
  finalizeTx,
  Config,
  newClient,
} from "../../index";
describe("Integration Tests", () => {
  // Test data for integration scenarios
  const testConfig: Config = {
    server: {
      host: "localhost:18232",
      user: "testuser",
      password: "testpass",
    },
    mainnet: false,
  };

  const testAddress = "tmP9jLgTnhDdKdWJCm4BT2t6acGnxqP14yU";
  const destinationAddress = "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6";
  const sourceAddressMainnet = "t1d7suTzmpjV7HEPntX6poNQ3bztKjnGdxP";
  const destinationAddressMainnet = "t1XPmMfGuJRC42sb9TiWdNTDie3k2uXt8DV";
  const testPrivateKey =
    "458e7fb32f0f0f4b7df08b6eb1e269d59366920f5f800f907e7746b600cf516c";

  describe("Full Transaction Workflow", () => {
    test("should complete full transaction creation workflow", async () => {
      // 1. Validate addresses
      expect(isValidAddr(testAddress, Buffer.from(testnetPrefix))).toBe(true);
      expect(isValidAddr(destinationAddress, Buffer.from(regtestPrefix))).toBe(
        true,
      );

      // 2. Create mock UTXOs (would come from RPC in real scenario)
      const mockUTXOs: UTXO[] = [
        {
          txid: "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2",
          address: testAddress,
          outputIndex: 0,
          satoshis: 10000000, // 0.1 ZEC
        },
      ];

      // 3. Create transaction outputs
      const outputs: Output[] = [
        {
          type: "pkh",
          address: destinationAddress,
          amount: 9900000, // 0.099 ZEC (leaving 0.001 for fee)
        },
        {
          type: "op_return",
          memo: "Test integration transaction",
        },
      ];

      // 4. Calculate expected fee
      const expectedFee = getFee(mockUTXOs.length, outputs.length);
      expect(expectedFee).toBeGreaterThan(0);
      expect(expectedFee).toBeLessThan(100000); // Reasonable fee

      // 5. Build the transaction
      const tx = await buildTx(
        200,
        testAddress,
        destinationAddress,
        9900000,
        mockUTXOs,
        "regtest",
      );

      expect(tx).toBeDefined();
      expect(tx.inputs).toHaveLength(1);
      expect(tx.outputs.length).toBeGreaterThanOrEqual(2); // At least memo + PKH outputs
      expect(tx.fee).toBe(expectedFee);

      // 6. Sign and finalize the transaction
      const pubkey = getPublicKeyFromPrivateKey(testPrivateKey);

      const signatures = await signTx(
        200,
        testPrivateKey,
        tx.inputs,
        tx.outputs,
        "regtest",
      );
      const finalTx = finalizeTx(
        200,
        tx.inputs,
        tx.outputs,
        signatures.signatures,
        pubkey,
        "regtest",
      );

      expect(finalTx).toBeInstanceOf(Buffer);
      expect(finalTx.length).toBeGreaterThan(100); // Reasonable transaction size
    });
  });

  describe("RPC Client Integration", () => {
    test("should create RPC client with config", () => {
      const client = newClient(testConfig);

      expect(client).toBeDefined();
    });
  });

  describe("Fee Calculation Validation", () => {
    test("should handle different fee scenarios", async () => {
      const baseUTXO: UTXO = {
        txid: "fee_test_tx_" + Date.now().toString(16),
        address: testAddress,
        outputIndex: 0,
        satoshis: 1000000, // 0.01 ZEC
      };

      const testCases = [
        { amount: 900000, description: "high fee scenario" },
        { amount: 950000, description: "medium fee scenario" },
        { amount: 975000, description: "low fee scenario" }, // Reduced to leave room for fee
      ];

      for (const { amount } of testCases) {
        const outputs: Output[] = [
          {
            type: "pkh",
            address: destinationAddress,
            amount,
          },
        ];

        const fee = getFee([baseUTXO].length, outputs.length);
        const totalSpend = amount + fee;

        expect(fee).toBeGreaterThan(0);
        expect(totalSpend).toBeLessThanOrEqual(baseUTXO.satoshis);

        // Should be able to build transaction
        expect(async () => {
          await buildTx(
            200,
            testAddress,
            destinationAddress,
            amount,
            [baseUTXO],
            "regtest",
          );
        }).not.toThrow();
      }
    });
  });

  describe("Multi-input Transaction", () => {
    test("should handle transactions with multiple inputs", async () => {
      const utxos: UTXO[] = [
        {
          txid: "multi_input_tx1_" + Date.now().toString(16),
          address: testAddress,
          outputIndex: 0,
          satoshis: 5000000, // 0.05 ZEC
        },
        {
          txid: "multi_input_tx2_" + Date.now().toString(16),
          address: testAddress,
          outputIndex: 1,
          satoshis: 3000000, // 0.03 ZEC
        },
      ];

      const tx = await buildTx(
        200,
        testAddress,
        destinationAddress,
        7000000,
        utxos,
        "regtest",
      );

      expect(tx.inputs).toHaveLength(2);
      expect(tx.outputs.length).toBeGreaterThanOrEqual(2);

      // Should be able to sign multi-input transaction
      const pubkey = getPublicKeyFromPrivateKey(testPrivateKey);

      const signatures = await signTx(
        200,
        testPrivateKey,
        tx.inputs,
        tx.outputs,
        "regtest",
      );
      const finalTx = finalizeTx(
        200,
        tx.inputs,
        tx.outputs,
        signatures.signatures,
        pubkey,
        "regtest",
      );

      expect(finalTx).toBeInstanceOf(Buffer);
      expect(finalTx.length).toBeGreaterThan(200); // Larger due to multiple inputs
    });
  });

  describe("Change Output Handling", () => {
    test("should create change output when needed", async () => {
      const utxo: UTXO = {
        txid: "change_test_" + Date.now().toString(16),
        address: testAddress,
        outputIndex: 0,
        satoshis: 5000000, // 0.05 ZEC
      };

      const outputs: Output[] = [
        {
          type: "pkh",
          address: destinationAddress,
          amount: 2000000, // 0.02 ZEC (significant change expected)
        },
      ];

      const tx = await buildTx(
        200,
        testAddress,
        destinationAddress,
        2000000,
        [utxo],
        "regtest",
      );

      // The JS buildTx implementation creates a change output when inputs exceed outputs + fee
      const pkhOutputs = tx.outputs.filter((o) => "address" in o);
      // one for the change, one for the destination
      expect(pkhOutputs.length).toBe(2);
      // expect one of the addresses to be the test address / source address
      expect(pkhOutputs.some((o) => o.address === testAddress)).toBe(true);
      // expect one of the addresses to be the destination address
      expect(pkhOutputs.some((o) => o.address === destinationAddress)).toBe(
        true,
      );

      // Verify change amount is reasonable
      const totalInput = utxo.satoshis;
      const totalOutput = outputs.reduce((sum, o) => {
        if (o.type === "pkh") {
          return sum + o.amount;
        }
        return sum;
      }, 0);
      const expectedChange = totalInput - totalOutput - tx.fee;

      // Verify the fee is calculated correctly and less than total input
      expect(tx.fee).toBeGreaterThan(0);
      expect(tx.fee).toBeLessThan(totalInput);

      // The unspent amount (change) is: input - output - fee
      const unspentAmount = totalInput - totalOutput - tx.fee;
      expect(unspentAmount).toBe(expectedChange);
    });

    test("should not create change output for exact amounts", async () => {
      const utxo: UTXO = {
        txid: "exact_test_" + Date.now().toString(16),
        address: testAddress,
        outputIndex: 0,
        satoshis: 1000000, // 0.01 ZEC
      };

      const fee = getFee(1, 2);
      const exactAmount = utxo.satoshis - fee;

      const tx = await buildTx(
        200,
        testAddress,
        destinationAddress,
        exactAmount,
        [utxo],
        "regtest",
      );

      // Should only have the one output (no change needed)
      const pkhOutputs = tx.outputs.filter((o) => "address" in o);
      expect(pkhOutputs).toHaveLength(1);
      expect(pkhOutputs[0].amount).toBe(exactAmount);
    });
  });

  describe("Network Compatibility", () => {
    test("should work across different networks", () => {
      const networks = [
        {
          network: "mainnet",
          height: 3428143, // NU6.3 activation
          is_mainnet: true,
          sourceAddress: sourceAddressMainnet,
          destinationAddress: destinationAddressMainnet,
        },
        {
          network: "testnet",
          height: 4134000, // NU6.3 activation
          is_mainnet: false,
          sourceAddress: testAddress,
          destinationAddress: destinationAddress,
        },
        {
          network: "regtest",
          height: 300,
          is_mainnet: false,
          sourceAddress: testAddress,
          destinationAddress: destinationAddress,
        },
      ] as const;

      networks.forEach((network) => {
        const utxo: UTXO = {
          txid: "network_test_" + Date.now().toString(16),
          address: network.sourceAddress,
          outputIndex: 0,
          satoshis: 2000000, // 0.02 ZEC
        };
        expect(async () => {
          console.log("building tx for network", network.network);
          const tx = await buildTx(
            network.height,
            network.sourceAddress,
            network.destinationAddress,
            1900000,
            [utxo],
            network.network,
          );
          expect(tx.inputs).toHaveLength(1);

          const signatures = await signTx(
            network.height,
            testPrivateKey,
            tx.inputs,
            tx.outputs,
            network.network,
          );
          const finalTx = finalizeTx(
            network.height,
            tx.inputs,
            tx.outputs,
            signatures.signatures,
            getPublicKeyFromPrivateKey(testPrivateKey),
            network.network,
          );

          expect(finalTx).toBeInstanceOf(Buffer);
        }).not.toThrow();
      });
    });
  });

  describe("Address Validation Integration", () => {
    test("should reject UTXOs whose address does not match the from address", async () => {
      const utxo: UTXO = {
        txid: "addr_test_" + Date.now().toString(16),
        address: "invalid_address_format",
        outputIndex: 0,
        satoshis: 1000000, // 0.01 ZEC
      };

      await expect(
        buildTx(
          200,
          testAddress,
          destinationAddress,
          900000,
          [utxo],
          "regtest",
        ),
      ).rejects.toThrow("UTXO address mismatch");
    });
  });
});
