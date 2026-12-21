#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."

usage() {
  cat <<'HELP'
Usage: ./scripts/build-image.sh [IMAGE[:TAG]] [--platform linux/amd64|linux/arm64]
Build a local Adventure image. The default tag is adventure:local.
Set BUILDER_IMAGE or RUNTIME_IMAGE to override the Alpine-based images.
HELP
}

image=adventure:local
platform=''
if [[ $# -gt 0 && $1 != -* ]]; then
  image=$1
  shift
fi
while (( $# )); do
  case "$1" in
    --platform)
      case "${2:-}" in
        linux/amd64|linux/arm64) platform=$2 ;;
        *) usage >&2; exit 2 ;;
      esac
      shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; exit 2 ;;
  esac
done

if ! command -v docker >/dev/null; then
  echo "Docker CLI is required." >&2
  exit 1
fi
# Export only the binary. The final image uses the same runtime Dockerfile as CI.
if [[ ! -f third_party/xlayer-sdk/pqc/go/go.mod ]]; then
  git submodule update --init -- third_party/xlayer-sdk
fi
set --
if [[ -n "$platform" ]]; then
  set -- --platform "$platform"
fi
docker build "$@" --file scripts/Dockerfile.builder \
  --build-arg "BUILDER_IMAGE=${BUILDER_IMAGE:-golang:1.25-alpine}" \
  --output type=local,dest=dist .
docker build "$@" --file .okone-cicd/dockerfile/Dockerfile \
  --build-arg "RUNTIME_IMAGE=${RUNTIME_IMAGE:-alpine:3.23}" --tag "$image" .
