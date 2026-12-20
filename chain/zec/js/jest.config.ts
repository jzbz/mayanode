import type { Config } from "jest";

const config: Config = {
  preset: "ts-jest",
  testEnvironment: "node",
  testTimeout: 60000,
  maxWorkers: 1,
};

export default config;
