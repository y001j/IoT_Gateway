#!/usr/bin/env bash
set -euo pipefail
repo=$(cd "$(dirname "$0")/../.." && pwd)
version=${1:?usage: build-release.sh VERSION linux-arm64|linux-armv7|linux-amd64 PRIVATE_KEY [OUTPUT_DIR]}
target=${2:?missing target}
key=${3:?missing signing key}
[[ "$version" =~ ^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$ ]] || { echo "Invalid version" >&2; exit 1; }
case "$target" in
  linux-arm64) arch=arm64 ;;
  linux-armv7) arch=arm ;;
  linux-amd64) arch=amd64 ;;
  *) echo "Unsupported target: $target" >&2; exit 1 ;;
esac
out=${4:-"$repo/bin/industrial"}
mkdir -p "$out"
out=$(cd "$out" && pwd)
key=$(cd "$(dirname "$key")" && pwd)/$(basename "$key")
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

cd "$repo"
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" GOARM=7 go build -trimpath \
  -ldflags "-s -w -X github.com/y001j/IoT_Gateway/v3/internal/core.BuildVersion=$version" -o "$stage/gateway" ./cmd/gateway
(cd web/frontend && npm run build:check -- --outDir "$stage/web" --emptyOutDir)
printf '{"version":"%s","target":"%s"}\n' "$version" "$target" > "$stage/release.json"
bundle="$out/maien-gateway-$version-$target.tar.gz"
tar -czf "$bundle" -C "$stage" release.json gateway web
openssl dgst -sha256 -sign "$key" -out "$bundle.sig" "$bundle"
printf '%s\n' "$bundle" "$bundle.sig"
