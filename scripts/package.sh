#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:-}
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo 'Expected version vX.Y.Z' >&2; exit 1; }
mkdir -p dist
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for arch in amd64 arm64; do
    stage="$tmp/$arch"
    mkdir "$stage"
    CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags="-s -w -X main.version=$version" -o "$stage/proxyctl" ./cmd/proxyctl
    cp install.sh uninstall.sh assets/config.json assets/core-version assets/proxyctl.service "$stage/"
    tar -C "$stage" -czf "dist/proxyctl_linux_$arch.tar.gz" proxyctl install.sh uninstall.sh core-version config.json proxyctl.service
done
(cd dist && sha256sum proxyctl_linux_amd64.tar.gz proxyctl_linux_arm64.tar.gz > checksums.txt)
