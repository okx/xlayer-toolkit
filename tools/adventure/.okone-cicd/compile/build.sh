#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.."

# Walle runs this script without arguments. Keep explicit local image builds
# available to callers that already supply a tag or --platform.
if (( $# )); then
  exec bash scripts/build-image.sh "$@"
fi

sdk=third_party/xlayer-sdk
if [[ ! -f "$sdk/pqc/go/go.mod" ]]; then
  git submodule update --init -- "$sdk"
fi
if [[ ! -f "$sdk/pqc/go/go.mod" ]]; then
  echo "Missing X Layer PQ SDK submodule at $sdk." >&2
  exit 1
fi

# go-ethereum needs CGO with the pinned btcec version. Link statically so
# a glibc build host can produce an executable for the Alpine runtime.
mkdir -p dist
CGO_ENABLED=1 GOOS=linux go build -mod=readonly -trimpath -tags netgo,osusergo \
  -ldflags="-s -w -linkmode=external -extldflags=-static" -o dist/adventure .
