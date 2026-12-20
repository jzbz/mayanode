#!/bin/bash
set -euo pipefail

echo "--- ZEC Static Library / JS Build ---"

# --- Configuration ---
ROOT_LIB=$(realpath ../../lib)
JS_DIR="js"
VARIANT="${1:-all}" # prod, sim, all, or js
BINDGEN_DONE=0
UNIFFI_BINDGEN_GO_INSTALL_CMD="cargo install uniffi-bindgen-go --git https://github.com/NordSecurity/uniffi-bindgen-go --tag v0.2.0+v0.25.0"

print_usage() {
  echo "Usage: $0 [variant]"
  echo ""
  echo "Variants:"
  echo "  prod   Build production library (uniffi features only)"
  echo "  sim    Build simulation library (uniffi + shielded features)"
  echo "  all    Build both prod and sim (default)"
  echo "  js     Build JavaScript/TypeScript library only"
  echo ""
  echo "Output:"
  echo "  prod -> lib/libzec.a"
  echo "  sim  -> lib/sim/libzec.a"
  echo "  js   -> chain/zec/js/dist"
}

# --- Helper: Check for uniffi-bindgen-go ---
check_uniffi_bindgen() {
  if ! command -v uniffi-bindgen-go &>/dev/null; then
    if [[ -d "$HOME/.cargo/bin" && ":$PATH:" != *":$HOME/.cargo/bin:"* ]]; then
      export PATH="$HOME/.cargo/bin:$PATH"
    fi
    if ! command -v uniffi-bindgen-go &>/dev/null; then
      echo "ERROR: uniffi-bindgen-go not found." >&2
      echo "       Install with: ${UNIFFI_BINDGEN_GO_INSTALL_CMD}" >&2
      exit 1
    fi
  fi
}

# --- Helper: Generate Go bindings ---
generate_go_bindings() {
  if [ "${BINDGEN_DONE}" -eq 1 ]; then
    return
  fi
  check_uniffi_bindgen
  mkdir -p go/zec
  echo "INFO: Cleaning previous Go bindings..."
  rm -f go/zec/zec.go go/zec/*.c go/zec/*.h
  echo "INFO: Generating Go bindings..."
  if ! uniffi-bindgen-go "src/interface.udl" --out-dir go; then
    echo "ERROR: uniffi-bindgen-go failed." >&2
    exit 1
  fi
  if [ ! -f "go/zec/zec.go" ]; then
    echo "ERROR: Go binding generation failed." >&2
    exit 1
  fi
  echo "INFO: Go bindings generated successfully."
  BINDGEN_DONE=1
}

# --- Build function ---
build_variant() {
  local FEATURES="$1"
  local OUTPUT_DIR="$2"
  local VARIANT_NAME="$3"

  echo ""
  echo "=== Building ${VARIANT_NAME} variant (features: ${FEATURES}) ==="

  # Force static library output
  export RUSTFLAGS="-C prefer-dynamic=no"

  # Build the library
  echo "INFO: Building Rust static library..."
  if ! cargo build --release --no-default-features --features "${FEATURES}"; then
    echo "ERROR: Rust build failed for ${VARIANT_NAME}." >&2
    exit 1
  fi

  # Check for static library
  if [ ! -f "target/release/libzec.a" ]; then
    echo "ERROR: Static library 'target/release/libzec.a' not found." >&2
    exit 1
  fi

  # Copy to output directory
  mkdir -p "${OUTPUT_DIR}"
  echo "INFO: Copying to ${OUTPUT_DIR}/libzec.a"
  cp "target/release/libzec.a" "${OUTPUT_DIR}/libzec.a"

  # Generate source hash (for verification that library matches source).
  # Cargo.toml and Cargo.lock are included so a dependency change without a
  # rebuild is caught too.
  echo "INFO: Generating source hash..."
  {
    find src -name "*.rs" -type f | sort
    echo Cargo.toml
    echo Cargo.lock
  } | xargs sha256sum | sha256sum | cut -d' ' -f1 >"${OUTPUT_DIR}/libzec.a.source-hash"

  # Extract FFI symbols (for verification of exposed functions)
  echo "INFO: Extracting FFI symbols..."
  nm "${OUTPUT_DIR}/libzec.a" 2>/dev/null | grep " T " | grep -E "^[0-9a-f]+ T (uniffi_zec|ffi_zec)" |
    awk '{print $3}' | sort >"${OUTPUT_DIR}/libzec.a.symbols"

  echo "INFO: ${VARIANT_NAME} build complete ($(du -h "${OUTPUT_DIR}/libzec.a" | cut -f1))"
}

# --- Build JavaScript/TypeScript library ---
build_js() {
  echo ""
  echo "=== Building JavaScript/TypeScript Library ==="

  # Check for Node.js
  echo "INFO: Checking for Node.js..."
  if ! command -v node &>/dev/null; then
    echo "ERROR: Node.js is not installed or not in PATH." >&2
    echo "       Please install Node.js (https://nodejs.org/)" >&2
    exit 1
  fi
  echo "INFO: Found Node.js $(node --version)."

  # Check for npm
  echo "INFO: Checking for npm..."
  if ! command -v npm &>/dev/null; then
    echo "ERROR: npm is not installed or not in PATH." >&2
    echo "       npm usually comes with Node.js." >&2
    exit 1
  fi
  echo "INFO: Found npm $(npm --version)."

  # Navigate to js directory
  if [ ! -d "${JS_DIR}" ]; then
    echo "ERROR: JS directory '${JS_DIR}' not found." >&2
    exit 1
  fi

  cd "${JS_DIR}"

  # Install dependencies if needed
  if [ ! -d "node_modules" ] || [ "package.json" -nt "node_modules" ]; then
    echo "INFO: Installing npm dependencies..."
    if ! npm install; then
      echo "ERROR: npm install failed." >&2
      exit 1
    fi
  else
    echo "INFO: Dependencies already installed, skipping npm install."
  fi

  # Build the JS library
  echo "INFO: Building JavaScript/TypeScript library..."
  if ! npm run build; then
    echo "ERROR: JavaScript build failed." >&2
    exit 1
  fi

  # Verify build output
  if [ ! -d "dist" ] || [ -z "$(ls -A dist 2>/dev/null)" ]; then
    echo "ERROR: Build output directory 'dist' is empty or missing." >&2
    exit 1
  fi

  echo "INFO: JavaScript/TypeScript library built successfully (js/dist/)."

  cd ..
}

# --- Parse arguments ---
case "${VARIANT}" in
-h | --help | help)
  print_usage
  exit 0
  ;;
js)
  build_js
  ;;
prod)
  check_uniffi_bindgen
  build_variant "uniffi" "${ROOT_LIB}" "production"
  generate_go_bindings
  ;;
sim)
  check_uniffi_bindgen
  build_variant "uniffi shielded" "${ROOT_LIB}/sim" "simulation"
  generate_go_bindings
  ;;
all)
  check_uniffi_bindgen
  build_variant "uniffi" "${ROOT_LIB}" "production"
  build_variant "uniffi shielded" "${ROOT_LIB}/sim" "simulation"
  generate_go_bindings
  ;;
*)
  echo "ERROR: Unknown variant '${VARIANT}'" >&2
  print_usage
  exit 1
  ;;
esac

echo ""
echo "=== ZEC Static Library Build Complete ==="
