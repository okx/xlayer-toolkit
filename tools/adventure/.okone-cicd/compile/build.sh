#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.."

usage() {
  cat <<'HELP'
Usage: ./.okone-cicd/compile/build.sh [IMAGE[:TAG]] [--platform linux/amd64|linux/arm64]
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
sdk=third_party/xlayer-sdk
if [[ ! -f "$sdk/pqc/go/go.mod" ]]; then
  git submodule update --init -- "$sdk"
fi
if [[ ! -f "$sdk/pqc/go/go.mod" ]]; then
  echo "Missing X Layer PQ SDK submodule at $sdk." >&2
  exit 1
fi

set -- build --tag "$image" --file .okone-cicd/dockerfile/Dockerfile
if [[ -n "$platform" ]]; then
  set -- "$@" --platform "$platform"
fi
if [[ -n "${BUILDER_IMAGE:-}" ]]; then
  set -- "$@" --build-arg "BUILDER_IMAGE=$BUILDER_IMAGE"
fi
if [[ -n "${RUNTIME_IMAGE:-}" ]]; then
  set -- "$@" --build-arg "RUNTIME_IMAGE=$RUNTIME_IMAGE"
fi
docker "$@" .
