import {
  buildTx,
  getFee,
  type UTXO,
  type Output,
  getPublicKeyFromPrivateKey,
  signAndFinalize,
  signTx,
} from "../../index";

describe("Transaction Building and Signing", () => {
  const mockUTXOs: UTXO[] = [
    {
      address: "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN",
      txid: "abcd1234567890abcd1234567890abcd1234567890abcd1234567890abcd1234",
      outputIndex: 0,
      satoshis: 1000000, // 0.01 ZEC in zatoshis
    },
    {
      address: "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN",
      txid: "efgh5678901234efgh5678901234efgh5678901234efgh5678901234efgh5678",
      outputIndex: 1,
      satoshis: 2000000, // 0.02 ZEC
    },
  ];

  const mockOutputs: Output[] = [
    {
      type: "pkh",
      address: "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN",
      amount: 480000,
    },
    {
      type: "pkh",
      address: "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
      amount: 2500000, // 0.025 ZEC
    },
  ];

  const mockOutputsWithMemo: Output[] = [
    {
      type: "pkh",
      address: "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN",
      amount: 470000,
    },
    {
      type: "pkh",
      address: "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
      amount: 2000000,
    },
    {
      type: "op_return",
      memo: "Test transaction memo",
    },
  ];

  describe("Fee Calculation", () => {
    test("should calculate fees correctly", () => {
      const fee = getFee(mockUTXOs.length, mockOutputs.length);

      expect(typeof fee).toBe("number");
      expect(fee).toBeGreaterThan(0);
      expect(fee).toBeLessThan(100000); // Reasonable fee
    });

    test("should calculate higher fees for more complex transactions", () => {
      const simpleFee = getFee(0, 0);
      const complexFee = getFee(mockUTXOs.length, mockOutputsWithMemo.length);

      expect(complexFee).toBeGreaterThanOrEqual(simpleFee);
    });
  });

  describe("Transaction Building", () => {
    test("should build transaction successfully", async () => {
      const tx = await buildTx(
        10,
        "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN",
        "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
        2500000,
        mockUTXOs,
        "regtest",
      );

      expect(tx).toBeDefined();
      expect(tx.inputs.length).toBe(mockUTXOs.length);
      expect(tx.outputs.length).toBe(mockOutputs.length); // No change in legacy buildTx
      expect(tx.fee).toBeGreaterThan(0);
    });

    test("should include memo outputs", async () => {
      const tx = await buildTx(
        10,
        "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN",
        "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
        2000000,
        mockUTXOs,
        "regtest",
        "Test transaction memo",
      );

      expect(tx).toBeDefined();
      expect(tx.outputs.length).toBe(mockOutputsWithMemo.length);

      const memoOutput = tx.outputs.find((o) => "memo" in o);
      expect(memoOutput).toBeDefined();
    });

    test("should reject insufficient funds", async () => {
      const fromAddress = "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6";
      // Use UTXOs that belong to the fromAddress so we hit the insufficient funds path
      const utxosForFrom: UTXO[] = mockUTXOs.map((u) => ({
        ...u,
        address: fromAddress,
      }));

      await expect(
        buildTx(
          10,
          fromAddress,
          "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN",
          10000000,
          utxosForFrom,
          "regtest",
        ),
      ).rejects.toThrow("Not enough funds");
    });

    test("should reject empty inputs", async () => {
      await expect(
        buildTx(
          10,
          "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
          "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN",
          10000000,
          [],
          "regtest",
        ),
      ).rejects.toThrow();
    });
  });

  describe("Transaction Signing", () => {
    test("should sign and finalize transaction", async () => {
      const tx = await buildTx(
        10,
        "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN",
        "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
        2500000,
        mockUTXOs,
        "regtest",
      );

      // Valid testnet/regtest private key
      const skb =
        "458e7fb32f0f0f4b7df08b6eb1e269d59366920f5f800f907e7746b600cf516c";

      const finalTx = await signAndFinalize(
        10,
        skb,
        mockUTXOs,
        tx.outputs,
        "regtest",
      );

      expect(finalTx).toBeInstanceOf(Buffer);
      expect(finalTx.length).toBeGreaterThan(100); // Reasonable transaction size
    });

    test("should produce different signatures for different transactions", async () => {
      const tx1 = await buildTx(
        10,
        "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN",
        "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
        2500000,
        mockUTXOs,
        "regtest",
      );
      const tx2 = await buildTx(
        10,
        "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN",
        "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
        2500000,
        mockUTXOs,
        "regtest",
        "Test transaction memo",
      );

      // Sign both transactions
      const signatures1 = await signTx(
        10,
        "458e7fb32f0f0f4b7df08b6eb1e269d59366920f5f800f907e7746b600cf516c",
        mockUTXOs,
        tx1.outputs,
        "regtest",
      );
      const signatures2 = await signTx(
        10,
        "458e7fb32f0f0f4b7df08b6eb1e269d59366920f5f800f907e7746b600cf516c",
        mockUTXOs,
        tx2.outputs,
        "regtest",
      );

      // Verify length of signatures
      expect(signatures1.signatures.length).toBe(mockUTXOs.length);
      expect(signatures2.signatures.length).toBe(mockUTXOs.length);

      // Verify the signatures do not match
      expect(signatures1.signatures).not.toEqual(signatures2.signatures);
    });

    test("should reject invalid private key", () => {
      // Try to get public key from invalid private key - this should throw
      expect(() => getPublicKeyFromPrivateKey("invalid_key")).toThrow(
        "Invalid private key format",
      );
    });
  });
});
