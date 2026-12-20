#!/bin/bash
# Radix Engine Toolkit - Static Library Builder
#
# This script rebuilds ONLY the static library from upstream source.
# It does NOT regenerate Go bindings.
#
# Use this for:
#   - Rebuilding the library with different Rust flags
#   - Quick rebuilds when bindings haven't changed
#
# For full updates (new version + new Go bindings), use:
#   ./update.sh [VERSION]
#
set -euo pipefail

echo "--- Starting Radix Static Library Build Process ---"

# --- Configuration ---
ROOT_LIB=$(realpath ../../lib)
TEMP_DIR="/tmp/radix-engine-toolkit"

# Create temporary directory
rm -rf "$TEMP_DIR"
mkdir -p "$TEMP_DIR"
cd "$TEMP_DIR"

echo "INFO: Cloning radix-engine-toolkit repository (v2.0.1)..."
# v2.0.1 matches Go bindings v2.1.1
# Use --filter=blob:none to reduce clone size from ~2GB to ~200MB
git clone --depth 1 --branch v2.0.1 --filter=blob:none https://github.com/radixdlt/radix-engine-toolkit.git
cd radix-engine-toolkit

echo "INFO: Building Rust static library..."
cd crates/radix-engine-toolkit-uniffi

# Patch Cargo.toml to add staticlib to crate-type (upstream only has cdylib)
echo "INFO: Patching Cargo.toml to include staticlib..."
if ! grep -q 'crate-type = \["cdylib"\]' Cargo.toml; then
  echo 'ERROR: Expected crate-type = ["cdylib"] not found in Cargo.toml; refusing to continue.' >&2
  echo "ERROR: Please verify upstream Cargo.toml layout before building." >&2
  exit 1
fi
sed -i 's/crate-type = \["cdylib"\]/crate-type = ["staticlib", "cdylib"]/' Cargo.toml
if ! grep -q 'crate-type.*staticlib' Cargo.toml; then
  echo "ERROR: Failed to add staticlib to crate-type in Cargo.toml; refusing to continue." >&2
  exit 1
fi
echo "INFO: Cargo.toml patched successfully"

# Set flags for static library
export RUSTFLAGS="-C prefer-dynamic=no"
# Use stable toolchain to avoid nightly compatibility issues
export RUSTUP_TOOLCHAIN=stable

# Build static library
if ! cargo build --release; then
  echo "ERROR: Rust build failed." >&2
  exit 1
fi

# Look for uniffi output - workspace target is at repo root (../../target from crates/radix-engine-toolkit-uniffi)
WORKSPACE_TARGET="../../target/release/libradix_engine_toolkit_uniffi.a"
if [ -f "$WORKSPACE_TARGET" ]; then
  echo "INFO: Copying static library to ${ROOT_LIB}"
  cp "$WORKSPACE_TARGET" "${ROOT_LIB}/"
else
  echo "ERROR: Could not find static library at $WORKSPACE_TARGET" >&2
  echo "DEBUG: Searching for .a files in target directory..."
  find ../../target -name "*.a" -type f 2>/dev/null | head -10 || echo "No .a files found"
  exit 1
fi

echo "INFO: Static library copied to ${ROOT_LIB}/libradix_engine_toolkit_uniffi.a"

# Generate source hash (for verification that library matches source)
echo "INFO: Generating source hash..."
cd ../.. # Back to repo root
find crates -name "*.rs" -type f | sort | xargs sha256sum | sha256sum | cut -d' ' -f1 >"${ROOT_LIB}/libradix_engine_toolkit_uniffi.a.source-hash"
# Also record the version used
echo "v2.0.1" >"${ROOT_LIB}/libradix_engine_toolkit_uniffi.a.version"

# Extract FFI symbols (for verification of exposed functions)
echo "INFO: Extracting FFI symbols..."
nm "${ROOT_LIB}/libradix_engine_toolkit_uniffi.a" 2>/dev/null | grep " T " |
  grep -E "^[0-9a-f]+ T (uniffi_radix_engine_toolkit|ffi_radix_engine_toolkit)" |
  awk '{print $3}' | sort >"${ROOT_LIB}/libradix_engine_toolkit_uniffi.a.symbols"

# Cleanup
cd /
rm -rf "$TEMP_DIR"

echo "=== Radix Static Library Build Complete ==="
exit 0
