#!/bin/sh
set -e
# Resolve library path quietly and run tests without shell xtrace noise
ROOT_LIB=$(realpath ../../../lib)
RADIX_LIB="${ROOT_LIB}/libradix_engine_toolkit_uniffi.a"

# Prefer sim variant if present; otherwise use ROOT_LIB (prod)
if [ -d "${ROOT_LIB}/sim" ]; then
  LIB_DIR="${ROOT_LIB}/sim"
else
  LIB_DIR="${ROOT_LIB}"
fi

if [ ! -f "${LIB_DIR}/libzec.a" ]; then
  echo "ERROR: Missing ZEC static library at ${LIB_DIR}/libzec.a" >&2
  exit 1
fi
if [ ! -f "${RADIX_LIB}" ]; then
  echo "ERROR: Missing Radix static library at ${RADIX_LIB}" >&2
  exit 1
fi

if [ "$(uname)" = "Darwin" ]; then
  CGO_LDFLAGS="-Wl,-no_warn_duplicate_libraries -Wl,-w ${LIB_DIR}/libzec.a ${RADIX_LIB}" \
    go test -v -tags mocknet -count=1 ./zec/...
else
  CGO_LDFLAGS="-static-libgcc -static-libstdc++ -Wl,--allow-multiple-definition ${LIB_DIR}/libzec.a ${RADIX_LIB} -lm -ldl -lpthread" \
    go test -v -tags mocknet -count=1 ./zec/...
fi
