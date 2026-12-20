import {
  isValidAddr,
  skToAddr,
  pkToAddr,
  getFee,
  Network,
  type UTXO,
  type Output,
  mainnetPrefix,
  testnetPrefix,
  regtestPrefix,
} from "../../index";

describe("Basic Zcash Library Functions", () => {
  describe("Address Validation", () => {
    test("should validate mainnet addresses", () => {
      // Valid mainnet transparent address (t1...)
      expect(
        isValidAddr(
          "t1QLmq7VDqCBwq9rfVGcANZTQ3ZhNJ5orA2",
          Buffer.from(mainnetPrefix),
        ),
      ).toBe(true);
    });

    test("should validate testnet addresses", () => {
      // Valid testnet transparent address (tm...)
      expect(
        isValidAddr(
          "tmP9jLgTnhDdKdWJCm4BT2t6acGnxqP14yU",
          Buffer.from(testnetPrefix),
        ),
      ).toBe(true);
      expect(
        isValidAddr(
          "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
          Buffer.from(testnetPrefix),
        ),
      ).toBe(true);
    });

    test("should validate regtest addresses", () => {
      // Valid regtest addresses (same format as testnet)
      expect(
        isValidAddr(
          "tmP9jLgTnhDdKdWJCm4BT2t6acGnxqP14yU",
          Buffer.from(testnetPrefix),
        ),
      ).toBe(true);
      expect(
        isValidAddr(
          "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6",
          // regtest prefix and testnet prefix share same address format
          Buffer.from(regtestPrefix),
        ),
      ).toBe(true);
    });

    test("should reject invalid addresses", () => {
      expect(isValidAddr("invalid_address", Buffer.from(testnetPrefix))).toBe(
        false,
      );
      expect(isValidAddr("", Buffer.from(testnetPrefix))).toBe(false);
      expect(isValidAddr("1234567890", Buffer.from(mainnetPrefix))).toBe(false);
    });

    test("should reject wrong network addresses", () => {
      // Mainnet address on testnet should fail
      expect(
        isValidAddr(
          "t1YjP7UnrspUQFmEMfMHfMD3eVGFdJhVMhH",
          Buffer.from(testnetPrefix),
        ),
      ).toBe(false);

      // Testnet address on mainnet should fail
      expect(
        isValidAddr(
          "tmP9jLgTnhDdKdWJCm4BT2t6acGnxqP14yU",
          Buffer.from(mainnetPrefix),
        ),
      ).toBe(false);
    });
  });

  describe("Address Generation", () => {
    test("should generate address from private key", () => {
      // Use a simple hex private key for testing
      const privateKey =
        "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef";
      const privateKeyBuffer = Buffer.from(privateKey, "hex");
      const address = skToAddr(privateKeyBuffer, Buffer.from(testnetPrefix));

      expect(address).toBeDefined();
      expect(typeof address).toBe("string");
      expect(address.startsWith("tm")).toBe(true);
    });

    test("should generate address from public key", () => {
      const publicKey = Buffer.from(
        "03c622fa3be76cd25180d5a61387362181caca77242023be11775134fd37f403f7",
        "hex",
      );
      const address = pkToAddr(publicKey, Buffer.from(testnetPrefix));

      expect(address).toBeDefined();
      expect(typeof address).toBe("string");
      expect(address.startsWith("tm")).toBe(true);
    });
  });

  describe("Fee Calculation", () => {
    test("should calculate fees correctly", () => {
      const mockUTXOs: UTXO[] = [
        {
          address: "t1QLmq7VDqCBwq9rfVGcANZTQ3ZhNJ5orA2",
          txid: "abc123",
          outputIndex: 0,
          satoshis: 1000000, // 0.01 ZEC
        },
      ];

      const mockOutputs: Output[] = [
        {
          type: "pkh",
          address: "tmP9jLgTnhDdKdWJCm4BT2t6acGnxqP14yU",
          amount: 500000,
        },
      ];

      const fee = getFee(mockUTXOs.length, mockOutputs.length);

      expect(typeof fee).toBe("number");
      expect(fee).toBeGreaterThan(0);
      expect(fee).toBeLessThan(100000); // Reasonable fee
    });
  });

  describe("Network enum", () => {
    test("should have correct network values", () => {
      expect(Network.Main).toBe("main");
      expect(Network.Test).toBe("test");
      expect(Network.Regtest).toBe("regtest");
    });
  });
});
