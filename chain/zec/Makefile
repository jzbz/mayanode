# Makefile for building Zcash static libraries for mayanode
# Only supports static library (.a) builds via UniFFI

# Variables
CARGO = cargo
NPM = npm
TARGET = x86_64-unknown-linux-gnu
BUILD_DIR = target/$(TARGET)/release
JS_DIR = js

# Default target - build static libraries for mayanode
.PHONY: all
all: static-lib

# Build static library only (for mayanode integration)
.PHONY: static-lib
static-lib:
	@echo "Building ZEC static library..."
	./build.sh
	@echo "Static library built!"

# JS targets
.PHONY: js-install
js-install:
	@echo "Installing JS dependencies..."
	cd $(JS_DIR) && $(NPM) install

.PHONY: js-build
js-build: js-install
	@echo "Building JS library..."
	cd $(JS_DIR) && $(NPM) run build
	@echo "JS library built!"

.PHONY: js-lint
js-lint: js-install
	@echo "Linting JS..."
	cd $(JS_DIR) && $(NPM) run lint

# Clean build artifacts
.PHONY: clean
clean:
	@echo "Cleaning build artifacts..."
	$(CARGO) clean
	rm -f ../../lib/libzec.a ../../lib/sim/libzec.a
	rm -f ../../lib/libzec.a.source-hash ../../lib/sim/libzec.a.source-hash
	rm -f ../../lib/libzec.a.symbols ../../lib/sim/libzec.a.symbols
	rm -rf $(JS_DIR)/dist $(JS_DIR)/node_modules
	@echo "Clean complete!"

# Check dependencies
.PHONY: check-deps
check-deps:
	@which $(CARGO) >/dev/null 2>&1 || { echo "Error: cargo is not installed"; exit 1; }
	@which $(NPM) >/dev/null 2>&1 || { echo "Error: npm is not installed"; exit 1; }
	@echo "Dependencies checked!"

# Run tests
.PHONY: test
test: test-go test-js-unit

.PHONY: test-go
test-go: static-lib
	@echo "Running Go tests..."
	cd go && ./test.sh

.PHONY: test-js-unit
test-js-unit: js-install
	@echo "Running JS unit tests..."
	cd $(JS_DIR) && $(NPM) run test:unit

.PHONY: test-js-integration
test-js-integration: js-install
	@echo "Running JS integration tests..."
	cd $(JS_DIR) && $(NPM) run test:integration

.PHONY: test-js-e2e
test-js-e2e: js-install
	@cd $(JS_DIR) && bash -lc ' \
		set -euo pipefail; \
		trap "npm run regtest:down || true" EXIT; \
		echo "Starting regtest network..."; \
		npm run regtest:up; \
		echo "Waiting for regtest network to be ready..."; \
		npm run regtest:wait; \
		echo "Running JS e2e tests..."; \
		npm run test:e2e; \
	'

.PHONY: test-js
test-js: test-js-unit test-js-integration

# Ironwood boundary e2e: zebra regtest with NU6.3 activation moved to 150,
# fund an Orchard note pre-activation, spend it into a transparent vault
# address post-activation (ZIP 2006 makes the Orchard pool spend-only).
IRONWOOD_NU6_3_HEIGHT = 150
# Transparent address of the e2e mnemonic ("abandon ... about", account 0):
# regtest mines to it so the test key has spendable coinbase.
IRONWOOD_MINER_ADDR = tmV1zYhR2xisn6VWdCNKHpeD4S7L1U1nPH6
.PHONY: test-e2e-ironwood
test-e2e-ironwood: js-install
	@cd $(JS_DIR) && bash -lc ' \
		set -euo pipefail; \
		export NU6_3_HEIGHT=$(IRONWOOD_NU6_3_HEIGHT); \
		export ZCASH_MASTER_ADDR=$(IRONWOOD_MINER_ADDR); \
		export INIT_BLOCKS=10; \
		trap "npm run regtest:down || true" EXIT; \
		echo "Starting regtest network (NU6.3 at $(IRONWOOD_NU6_3_HEIGHT))..."; \
		npm run regtest:up; \
		npm run regtest:wait; \
		echo "Running Ironwood boundary e2e..."; \
		( cd .. && ZEBRA_INTEGRATION=1 ZEC_REGTEST_NU6_3_HEIGHT=$(IRONWOOD_NU6_3_HEIGHT) \
			$(CARGO) test --release --no-default-features --features "uniffi e2e" \
			test_full_orchard_integration_with_zebrad -- --ignored --nocapture ); \
	'

# NU7 boundary e2e: zebra 7.x regtest with NU7 at NU7_E2E_HEIGHT; signs the
# same vault spend under the branch zebra reports before and after
# activation, and checks a post-NU7 spend signed under NU6.3 is rejected.
NU7_E2E_HEIGHT = 150
NU7_E2E_ZEBRA_TAG ?= 7.0.0-rc.0
.PHONY: test-e2e-nu7
test-e2e-nu7:
	@bash -c ' \
		set -euo pipefail; \
		export ZEBRA_TAG=$(NU7_E2E_ZEBRA_TAG) NU7_HEIGHT=$(NU7_E2E_HEIGHT) INIT_BLOCKS=10; \
		export ZCASH_MASTER_ADDR=$(IRONWOOD_MINER_ADDR); \
		compose="docker compose -f js/docker-compose.yml -p zec-nu7-e2e"; \
		trap "$$compose logs --no-color > nu7-e2e-zebra.log 2>&1 || true; $$compose down -v || true" EXIT; \
		echo "Starting zebra $(NU7_E2E_ZEBRA_TAG) regtest (NU7 at $(NU7_E2E_HEIGHT))..."; \
		$$compose up -d; \
		host=$${ZEBRA_RPC_HOST:-127.0.0.1}; \
		for i in $$(seq 1 180); do \
			if curl -sf -H "Content-Type: application/json" \
				-d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"getblockcount\",\"params\":[]}" \
				http://$$host:18232 | grep -q "\"result\":[1-9]"; then break; fi; \
			sleep 2; \
		done; \
		echo "Running NU7 boundary e2e..."; \
		ZEBRA_INTEGRATION=1 $(CARGO) test --release --no-default-features --features "uniffi e2e" \
			test_nu7_boundary_with_zebrad -- --ignored --nocapture; \
	'

# Help
.PHONY: help
help:
	@echo "Zcash Build Targets"
	@echo "==================="
	@echo ""
	@echo "Main targets:"
	@echo "  all                - Build static libraries for mayanode (default)"
	@echo "  static-lib         - Build static library (.a) for mayanode"
	@echo "  clean              - Remove all build artifacts"
	@echo "  test               - Run Go and JS unit tests"
	@echo "  help               - Show this help message"
	@echo ""
	@echo "JS targets:"
	@echo "  js-install         - Install JS dependencies"
	@echo "  js-build           - Build JS library"
	@echo "  js-lint            - Lint JS code"
	@echo ""
	@echo "Test targets:"
	@echo "  test-go            - Run Go binding tests"
	@echo "  test-js            - Run JS unit + integration tests"
	@echo "  test-js-unit       - Run JS unit tests only"
	@echo "  test-js-integration - Run JS integration tests"
	@echo "  test-js-e2e        - Run JS e2e tests (requires regtest)"
	@echo ""
	@echo "Dependencies:"
	@echo "  check-deps         - Verify cargo and npm are installed"
