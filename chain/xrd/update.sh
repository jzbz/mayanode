#!/bin/bash
# Radix Engine Toolkit Update Script
# Updates the Radix toolkit to a new version, builds static library, and generates Go bindings
#
# Usage: ./update.sh [VERSION]
#   VERSION defaults to v2.0.1 if not specified
#
# Prerequisites:
#   - Rust toolchain (cargo)
#   - uniffi-bindgen-go: cargo install uniffi-bindgen-go --git https://github.com/NordSecurity/uniffi-bindgen-go --tag v0.7.0+v0.31.0

set -euo pipefail

VERSION="${1:-v2.0.1}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
LIB_DIR="$REPO_ROOT/lib"
BINDINGS_DIR="$SCRIPT_DIR/radix-engine-toolkit-go/radix_engine_toolkit_uniffi"
TMP_DIR=$(mktemp -d)
UNIFFI_BINDGEN_GO_INSTALL_CMD="cargo install uniffi-bindgen-go --git https://github.com/NordSecurity/uniffi-bindgen-go --tag v0.7.0+v0.31.0"

cleanup() { rm -rf "$TMP_DIR"; }
trap cleanup EXIT

echo "=== Radix Engine Toolkit Update Script ==="
echo "Version: $VERSION"
echo "Output: $LIB_DIR/libradix_engine_toolkit_uniffi.a"
echo ""

# Validate version format (e.g. v2.0.1)
if [[ ! $VERSION =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "ERROR: Invalid version format '$VERSION'. Expected vMAJOR.MINOR.PATCH (e.g. v2.0.1)." >&2
  exit 1
fi

# Check prerequisites
if ! command -v cargo &>/dev/null; then
  echo "ERROR: cargo not found. Please install Rust toolchain."
  exit 1
fi

if ! command -v uniffi-bindgen-go &>/dev/null; then
  echo "ERROR: uniffi-bindgen-go not found."
  echo "Install with: $UNIFFI_BINDGEN_GO_INSTALL_CMD"
  exit 1
fi

# 1. Clone upstream Rust source
echo "[1/5] Cloning radix-engine-toolkit $VERSION..."
if ! git clone --depth 1 --branch "$VERSION" \
  https://github.com/radixdlt/radix-engine-toolkit.git \
  "$TMP_DIR/radix-engine-toolkit"; then
  echo "ERROR: Failed to clone radix-engine-toolkit with tag '$VERSION'." >&2
  echo "ERROR: Verify the tag exists and the version format is correct." >&2
  exit 1
fi

# 2. Patch Cargo.toml to add staticlib crate type
echo "[2/5] Patching Cargo.toml for static library..."
CARGO_TOML="$TMP_DIR/radix-engine-toolkit/crates/radix-engine-toolkit-uniffi/Cargo.toml"
if grep -q 'crate-type = \["cdylib"\]' "$CARGO_TOML"; then
  sed -i 's/crate-type = \["cdylib"\]/crate-type = ["cdylib", "staticlib"]/' "$CARGO_TOML"
elif ! grep -q 'staticlib' "$CARGO_TOML"; then
  # Add staticlib if not present
  sed -i '/\[lib\]/a crate-type = ["cdylib", "staticlib"]' "$CARGO_TOML"
fi
echo "   Patched: $CARGO_TOML"

# 3. Build static library
echo "[3/5] Building static library (this may take a few minutes)..."
cd "$TMP_DIR/radix-engine-toolkit"
RUSTFLAGS="-C prefer-dynamic=no" cargo build --release -p radix-engine-toolkit-uniffi

mkdir -p "$LIB_DIR"
cp target/release/libradix_engine_toolkit_uniffi.a "$LIB_DIR/"
echo "   Built: $LIB_DIR/libradix_engine_toolkit_uniffi.a ($(du -h "$LIB_DIR/libradix_engine_toolkit_uniffi.a" | cut -f1))"

# 4. Generate Go bindings
echo "[4/5] Generating Go bindings with uniffi-bindgen-go..."
UDL_FILE="$TMP_DIR/radix-engine-toolkit/crates/radix-engine-toolkit-uniffi/src/radix_engine_toolkit_uniffi.udl"

mkdir -p "$BINDINGS_DIR"
if [ ! -f "$UDL_FILE" ]; then
  echo "ERROR: UDL file not found at $UDL_FILE" >&2
  exit 1
fi
uniffi-bindgen-go "$UDL_FILE" --out-dir "$SCRIPT_DIR/radix-engine-toolkit-go/"

# 5. Finalize generated bindings
echo "[5/5] Finalizing generated Go bindings..."

GO_FILE="$BINDINGS_DIR/radix_engine_toolkit_uniffi.go"
if [ ! -f "$GO_FILE" ]; then
  echo "ERROR: Go bindings not found at $GO_FILE. uniffi-bindgen-go may have failed." >&2
  exit 1
fi

echo "   No post-generation compatibility patches required for uniffi-bindgen-go v0.7.0+v0.31.0"

# Optional: verify bindings compile
if [ "${VERIFY_BINDINGS:-0}" = "1" ]; then
  if ! command -v go &>/dev/null; then
    echo "ERROR: go not found; cannot verify bindings." >&2
    exit 1
  fi
  echo "INFO: Verifying Go bindings compile..."
  (cd "$SCRIPT_DIR/radix-engine-toolkit-go" && go build ./...) || {
    echo "ERROR: Go bindings failed to compile." >&2
    exit 1
  }
fi

echo ""
echo "=== Update Complete ==="
echo ""
echo "Next steps:"
echo "  1. cd $REPO_ROOT"
echo "  2. make build   # Verify compilation"
echo "  3. make test    # Run tests"
echo "  4. git add -A && git commit -m 'Update Radix toolkit to $VERSION'"
