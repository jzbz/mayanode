import { consensusBranchId } from "../../index";

const NU6_2_BRANCH_ID = 0x5437f330;
const NU6_3_BRANCH_ID = 0x37a5165b; // Ironwood, ZIP 258

describe("consensusBranchId", () => {
  describe("mainnet activation boundaries", () => {
    test("NU6.3 activates at 3,428,143", () => {
      expect(consensusBranchId(3428142, "mainnet")).toBe(NU6_2_BRANCH_ID);
      expect(consensusBranchId(3428143, "mainnet")).toBe(NU6_3_BRANCH_ID);
    });

    test("NU6.2 activates at 3,364,600", () => {
      expect(consensusBranchId(3364600, "mainnet")).toBe(NU6_2_BRANCH_ID);
      expect(() => consensusBranchId(3364599, "mainnet")).toThrow(
        /below the mainnet NU6.2 activation/,
      );
    });
  });

  describe("testnet activation boundaries", () => {
    test("NU6.3 activates at 4,134,000", () => {
      expect(consensusBranchId(4133999, "testnet")).toBe(NU6_2_BRANCH_ID);
      expect(consensusBranchId(4134000, "testnet")).toBe(NU6_3_BRANCH_ID);
    });

    test("a height that is NU6.3 on mainnet can still be NU6.2 on testnet", () => {
      // Regression for the mainnet-only schedule: testnet 4,100,000 is above
      // mainnet's NU6.3 height but below testnet's, so it must stay NU6.2.
      expect(consensusBranchId(4100000, "testnet")).toBe(NU6_2_BRANCH_ID);
      expect(consensusBranchId(4100000, "mainnet")).toBe(NU6_3_BRANCH_ID);
    });

    test("NU6.2 activates at 4,052,000", () => {
      expect(consensusBranchId(4052000, "testnet")).toBe(NU6_2_BRANCH_ID);
      expect(() => consensusBranchId(4051999, "testnet")).toThrow(
        /below the testnet NU6.2 activation/,
      );
    });
  });

  describe("regtest activation boundaries", () => {
    test("NU6.2 at 5, NU6.3 at 6 (chain/zec/src/network.rs REGTEST)", () => {
      expect(consensusBranchId(5, "regtest")).toBe(NU6_2_BRANCH_ID);
      expect(consensusBranchId(6, "regtest")).toBe(NU6_3_BRANCH_ID);
      expect(consensusBranchId(200, "regtest")).toBe(NU6_3_BRANCH_ID);
      expect(() => consensusBranchId(4, "regtest")).toThrow(
        /below the regtest NU6.2 activation/,
      );
    });
  });
});
