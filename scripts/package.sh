#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:-}
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo 'Expected version vX.Y.Z' >&2; exit 1; }
command -v zip >/dev/null || { echo 'Missing required tool: zip' >&2; exit 1; }
command -v unzip >/dev/null || { echo 'Missing required tool: unzip' >&2; exit 1; }

mkdir -p dist
rm -f dist/proxyctl_*.tar.gz dist/proxyctl_*.zip dist/checksums.txt
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

core=$(tr -d '[:space:]' < assets/core-version)
[[ $core =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo 'Invalid assets/core-version' >&2; exit 1; }

core_checksums="$tmp/core-checksums.txt"
cp assets/core-checksums.txt "$core_checksums"

cat > "$tmp/THIRD_PARTY_NOTICES.txt" <<EOF
This release archive bundles the upstream sing-box binary (v$core) for convenience.
Upstream project: https://github.com/SagerNet/sing-box
License: GNU General Public License v3.0 (see SING-BOX-LICENSE).
EOF

fetch_core() {
    local os=$1 arch=$2 ext=$3
    local cf="sing-box-$core-$os-$arch.$ext"
    local archive="$tmp/$cf"
    echo "Fetching upstream $cf..." >&2
    curl --retry 3 -fsSL "https://github.com/SagerNet/sing-box/releases/download/v$core/$cf" -o "$archive"
    local expected
    expected=$(awk -v f="$cf" '$2==f {print $1}' "$core_checksums")
    if [[ -n $expected ]]; then
        printf '%s  %s\n' "$expected" "$archive" | sha256sum -c --status - || {
            echo "Upstream SHA-256 mismatch for $cf" >&2
            exit 1
        }
    else
        local digest
        digest=$(sha256sum "$archive" | awk '{print $1}')
        printf '%s  %s\n' "$digest" "$cf" >> "$core_checksums"
    fi
}

# Pre-download and verify all 6 upstream sing-box archives so complete core-checksums.txt
# is included in every release package alongside the bundled sing-box binary.
fetch_core linux amd64 tar.gz
fetch_core linux arm64 tar.gz
fetch_core darwin amd64 tar.gz
fetch_core darwin arm64 tar.gz
fetch_core windows amd64 zip
fetch_core windows arm64 zip

# Fetch latest upstream sing-box rule-sets (geosite-cn & geoip-cn) for offline rule mode.
echo "Fetching upstream geosite-cn.srs and geoip-cn.srs..." >&2
curl --retry 3 -fsSL "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-cn.srs" -o "$tmp/geosite-cn.srs"
curl --retry 3 -fsSL "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-cn.srs" -o "$tmp/geoip-cn.srs"
[[ "$(head -c 3 "$tmp/geosite-cn.srs")" == "SRS" ]] || { echo 'Invalid geosite-cn.srs header' >&2; exit 1; }
[[ "$(head -c 3 "$tmp/geoip-cn.srs")" == "SRS" ]] || { echo 'Invalid geoip-cn.srs header' >&2; exit 1; }

artifacts=()

# Linux packages (amd64, arm64) -> .tar.gz (bundled with sing-box & CN rule-sets)
for arch in amd64 arm64; do
    stage="$tmp/linux-$arch"
    mkdir "$stage"
    CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags="-s -w -X main.version=$version" -o "$stage/proxyctl" ./cmd/proxyctl
    cf="sing-box-$core-linux-$arch.tar.gz"
    tar -xOzf "$tmp/$cf" "sing-box-$core-linux-$arch/sing-box" > "$stage/sing-box"
    chmod 0755 "$stage/sing-box"
    cp install.sh uninstall.sh assets/config.json assets/core-version assets/proxyctl.service "$tmp/THIRD_PARTY_NOTICES.txt" "$tmp/geosite-cn.srs" "$tmp/geoip-cn.srs" "$stage/"
    cp "$core_checksums" "$stage/core-checksums.txt"
    members=(proxyctl sing-box install.sh uninstall.sh core-version core-checksums.txt config.json proxyctl.service THIRD_PARTY_NOTICES.txt geosite-cn.srs geoip-cn.srs)
    if tar -tzf "$tmp/$cf" "sing-box-$core-linux-$arch/LICENSE" >/dev/null 2>&1; then
        tar -xOzf "$tmp/$cf" "sing-box-$core-linux-$arch/LICENSE" > "$stage/SING-BOX-LICENSE"
        members+=(SING-BOX-LICENSE)
    fi
    if [[ -f LICENSE ]]; then
        cp LICENSE "$stage/"
        members+=(LICENSE)
    fi
    pkg="proxyctl_linux_$arch.tar.gz"
    tar -C "$stage" -czf "dist/$pkg" "${members[@]}"
    artifacts+=("$pkg")
done

# macOS packages (amd64, arm64) -> .tar.gz (bundled with sing-box & CN rule-sets)
for arch in amd64 arm64; do
    stage="$tmp/darwin-$arch"
    mkdir "$stage"
    CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" go build -trimpath -ldflags="-s -w -X main.version=$version" -o "$stage/proxyctl" ./cmd/proxyctl
    cf="sing-box-$core-darwin-$arch.tar.gz"
    tar -xOzf "$tmp/$cf" "sing-box-$core-darwin-$arch/sing-box" > "$stage/sing-box"
    chmod 0755 "$stage/sing-box"
    cp install.sh uninstall.sh assets/config.json assets/core-version "$tmp/THIRD_PARTY_NOTICES.txt" "$tmp/geosite-cn.srs" "$tmp/geoip-cn.srs" "$stage/"
    cp "$core_checksums" "$stage/core-checksums.txt"
    members=(proxyctl sing-box install.sh uninstall.sh core-version core-checksums.txt config.json THIRD_PARTY_NOTICES.txt geosite-cn.srs geoip-cn.srs)
    if tar -tzf "$tmp/$cf" "sing-box-$core-darwin-$arch/LICENSE" >/dev/null 2>&1; then
        tar -xOzf "$tmp/$cf" "sing-box-$core-darwin-$arch/LICENSE" > "$stage/SING-BOX-LICENSE"
        members+=(SING-BOX-LICENSE)
    fi
    if [[ -f LICENSE ]]; then
        cp LICENSE "$stage/"
        members+=(LICENSE)
    fi
    pkg="proxyctl_darwin_$arch.tar.gz"
    tar -C "$stage" -czf "dist/$pkg" "${members[@]}"
    artifacts+=("$pkg")
done

# Windows packages (amd64, arm64) -> .zip (bundled with sing-box.exe & CN rule-sets)
for arch in amd64 arm64; do
    stage="$tmp/windows-$arch"
    mkdir "$stage"
    CGO_ENABLED=0 GOOS=windows GOARCH="$arch" go build -trimpath -ldflags="-s -w -X main.version=$version" -o "$stage/proxyctl.exe" ./cmd/proxyctl
    cf="sing-box-$core-windows-$arch.zip"
    unzip -p "$tmp/$cf" "sing-box-$core-windows-$arch/sing-box.exe" > "$stage/sing-box.exe"
    cp install.ps1 uninstall.ps1 assets/config.json assets/core-version "$tmp/THIRD_PARTY_NOTICES.txt" "$tmp/geosite-cn.srs" "$tmp/geoip-cn.srs" "$stage/"
    cp "$core_checksums" "$stage/core-checksums.txt"
    members=(proxyctl.exe sing-box.exe install.ps1 uninstall.ps1 core-version core-checksums.txt config.json THIRD_PARTY_NOTICES.txt geosite-cn.srs geoip-cn.srs)
    if unzip -l "$tmp/$cf" "sing-box-$core-windows-$arch/LICENSE" >/dev/null 2>&1; then
        unzip -p "$tmp/$cf" "sing-box-$core-windows-$arch/LICENSE" > "$stage/SING-BOX-LICENSE"
        members+=(SING-BOX-LICENSE)
    fi
    if [[ -f LICENSE ]]; then
        cp LICENSE "$stage/"
        members+=(LICENSE)
    fi
    pkg="proxyctl_windows_$arch.zip"
    (cd "$stage" && zip -q "$OLDPWD/dist/$pkg" "${members[@]}")
    artifacts+=("$pkg")
done

(cd dist && sha256sum "${artifacts[@]}" > checksums.txt)
