#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:-}
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo 'Expected version vX.Y.Z' >&2; exit 1; }
command -v zip >/dev/null || { echo 'Missing required tool: zip' >&2; exit 1; }

mkdir -p dist
rm -f dist/proxyctl_*.tar.gz dist/proxyctl_*.zip dist/checksums.txt
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

core=$(tr -d '[:space:]' < assets/core-version)
[[ $core =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo 'Invalid assets/core-version' >&2; exit 1; }

# Prepare complete core-checksums.txt across linux/darwin/windows.
# Preserves pinned digests from assets/core-checksums.txt and resolves any
# missing upstream platform digests directly from SagerNet/sing-box releases.
core_checksums="$tmp/core-checksums.txt"
cp assets/core-checksums.txt "$core_checksums"
core_files=(
    "sing-box-$core-linux-amd64.tar.gz"
    "sing-box-$core-linux-arm64.tar.gz"
    "sing-box-$core-darwin-amd64.tar.gz"
    "sing-box-$core-darwin-arm64.tar.gz"
    "sing-box-$core-windows-amd64.zip"
    "sing-box-$core-windows-arm64.zip"
)
for cf in "${core_files[@]}"; do
    if ! awk -v f="$cf" '$2==f {found=1} END {exit !found}' "$core_checksums"; then
        echo "Resolving upstream SHA-256 for $cf..." >&2
        curl --retry 3 -fsSL "https://github.com/SagerNet/sing-box/releases/download/v$core/$cf" -o "$tmp/$cf"
        digest=$(sha256sum "$tmp/$cf" | awk '{print $1}')
        printf '%s  %s\n' "$digest" "$cf" >> "$core_checksums"
        rm -f "$tmp/$cf"
    fi
done

artifacts=()

# Linux packages (amd64, arm64) -> .tar.gz
for arch in amd64 arm64; do
    stage="$tmp/linux-$arch"
    mkdir "$stage"
    CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags="-s -w -X main.version=$version" -o "$stage/proxyctl" ./cmd/proxyctl
    cp install.sh uninstall.sh assets/config.json assets/core-version assets/proxyctl.service "$stage/"
    cp "$core_checksums" "$stage/core-checksums.txt"
    members=(proxyctl install.sh uninstall.sh core-version core-checksums.txt config.json proxyctl.service)
    if [[ -f LICENSE ]]; then
        cp LICENSE "$stage/"
        members+=(LICENSE)
    fi
    pkg="proxyctl_linux_$arch.tar.gz"
    tar -C "$stage" -czf "dist/$pkg" "${members[@]}"
    artifacts+=("$pkg")
done

# macOS packages (amd64, arm64) -> .tar.gz
for arch in amd64 arm64; do
    stage="$tmp/darwin-$arch"
    mkdir "$stage"
    CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" go build -trimpath -ldflags="-s -w -X main.version=$version" -o "$stage/proxyctl" ./cmd/proxyctl
    cp install.sh uninstall.sh assets/config.json assets/core-version "$stage/"
    cp "$core_checksums" "$stage/core-checksums.txt"
    members=(proxyctl install.sh uninstall.sh core-version core-checksums.txt config.json)
    if [[ -f LICENSE ]]; then
        cp LICENSE "$stage/"
        members+=(LICENSE)
    fi
    pkg="proxyctl_darwin_$arch.tar.gz"
    tar -C "$stage" -czf "dist/$pkg" "${members[@]}"
    artifacts+=("$pkg")
done

# Windows packages (amd64, arm64) -> .zip
for arch in amd64 arm64; do
    stage="$tmp/windows-$arch"
    mkdir "$stage"
    CGO_ENABLED=0 GOOS=windows GOARCH="$arch" go build -trimpath -ldflags="-s -w -X main.version=$version" -o "$stage/proxyctl.exe" ./cmd/proxyctl
    cp install.ps1 uninstall.ps1 assets/config.json assets/core-version "$stage/"
    cp "$core_checksums" "$stage/core-checksums.txt"
    members=(proxyctl.exe install.ps1 uninstall.ps1 core-version core-checksums.txt config.json)
    if [[ -f LICENSE ]]; then
        cp LICENSE "$stage/"
        members+=(LICENSE)
    fi
    pkg="proxyctl_windows_$arch.zip"
    (cd "$stage" && zip -q "$OLDPWD/dist/$pkg" "${members[@]}")
    artifacts+=("$pkg")
done

(cd dist && sha256sum "${artifacts[@]}" > checksums.txt)
