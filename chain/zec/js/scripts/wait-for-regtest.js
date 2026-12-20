#!/usr/bin/env node

/**
 * Wait for Zcash regtest node to be ready
 *
 * This script checks if the regtest node is ready by:
 * 1. Verifying the Docker container is running
 * 2. Polling the RPC endpoint until it responds
 * 3. Optionally checking logs for "Regtest setup complete!"
 */

const { execSync } = require("child_process");

const axios = require("axios");
const CONTAINER_NAME = "zebra-regtest-e2e";
const RPC_HOST = process.env.ZCASHD_HOST || "localhost";
const RPC_PORT = process.env.ZCASHD_PORT || 18232;
const RPC_USER = "mayachain";
const RPC_PASSWORD = "password";
const MAX_ATTEMPTS = 60; // 60 seconds max
const POLL_INTERVAL = 1000; // 1 second

function checkContainerRunning() {
  try {
    const result = execSync(
      `docker ps --filter "name=${CONTAINER_NAME}" --format "{{.Names}}"`,
      { encoding: "utf-8", stdio: "pipe" },
    );
    return result.trim() === CONTAINER_NAME;
  } catch (error) {
    console.error("Error checking container running:", error);
    return false;
  }
}

function checkLogsForCompletion() {
  try {
    const logs = execSync(`docker logs ${CONTAINER_NAME} 2>&1 | tail -20`, {
      encoding: "utf-8",
      stdio: "pipe",
    });
    return logs.includes("Regtest setup complete!");
  } catch (error) {
    console.error("Error checking logs for completion:", error);
    return false;
  }
}

async function checkRPCReady() {
  try {
    const response = await axios.post(
      `http://${RPC_HOST}:${RPC_PORT}`,
      {
        jsonrpc: "2.0",
        method: "getnetworkinfo",
        params: [],
        id: 1,
      },
      {
        headers: { "Content-Type": "application/json" },
        auth: {
          username: RPC_USER,
          password: RPC_PASSWORD,
        },
        timeout: 2000,
      },
    );

    if (response.data.error) {
      console.error("Error checking RPC ready:", response.data.error);
      return false;
    }

    return response.data.result !== undefined;
  } catch (error) {
    console.error("Error checking RPC ready:", error);
    return false;
  }
}

async function waitForRegtest() {
  console.log("Waiting for Zcash regtest node to be ready...");

  // First check if container is running
  if (!checkContainerRunning()) {
    console.error(`Error: Container ${CONTAINER_NAME} is not running`);
    process.exit(1);
  }

  console.log(`✓ Container ${CONTAINER_NAME} is running`);

  // Poll RPC endpoint
  for (let i = 0; i < MAX_ATTEMPTS; i++) {
    const rpcReady = await checkRPCReady();

    if (rpcReady) {
      // Double-check that setup is complete by checking logs
      const setupComplete = checkLogsForCompletion();

      if (setupComplete) {
        console.log("✓ RPC endpoint is responding");
        console.log("✓ Regtest setup is complete");
        console.log("✓ Regtest node is ready to use!");
        process.exit(0);
      } else if (i < MAX_ATTEMPTS - 1) {
        // RPC is up but setup might still be running
        process.stdout.write(".");
        await new Promise((resolve) => setTimeout(resolve, POLL_INTERVAL));
        continue;
      }
    }

    if (i < MAX_ATTEMPTS - 1) {
      process.stdout.write(".");
      await new Promise((resolve) => setTimeout(resolve, POLL_INTERVAL));
    }
  }

  console.error("\n✗ Timeout: Regtest node did not become ready in time");
  console.error("Check logs with: npm run regtest:logs");
  process.exit(1);
}

waitForRegtest().catch((error) => {
  console.error("Error:", error.message);
  process.exit(1);
});
