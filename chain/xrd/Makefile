# Makefile for Radix Engine Toolkit bindings
# Supports: Go (via UniFFI)

# Variables
LIB_DIR = ../../lib
VERSION ?= v2.0.1

.PHONY: all go static-lib update clean help

# Default target - build static library only
all: static-lib

# Build static library only (no binding regeneration)
static-lib:
	@echo "Building Radix static library..."
	./build.sh

# Build Go bindings (alias for update)
go: update

# Full update: fetch upstream, build lib, generate+patch Go bindings
update:
	@echo "Updating Radix Engine Toolkit to $(VERSION)..."
	./update.sh $(VERSION)

# Clean build artifacts
clean:
	@echo "Cleaning Radix build artifacts..."
	rm -f $(LIB_DIR)/libradix_engine_toolkit_uniffi.a
	@echo "Clean complete!"

# Help
help:
	@echo "Radix Engine Toolkit - Build Targets:"
	@echo ""
	@echo "  all         - Build static library only (default)"
	@echo "  static-lib  - Build static library only"
	@echo "  go          - Full update with Go bindings (alias for update)"
	@echo "  update      - Full update: fetch upstream, build lib, generate bindings"
	@echo "  clean       - Remove built artifacts"
	@echo "  help        - Show this help message"
	@echo ""
	@echo "Examples:"
	@echo "  make                    # Build static library"
	@echo "  make update VERSION=v2.1.0  # Update to specific version"
