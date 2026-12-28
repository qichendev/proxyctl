#!/usr/bin/env bash
# Run only on a disposable Ubuntu systemd VM (e.g. GitHub-hosted CI).
set -euo pipefail
[[ -n ${CI:-} ]] || { echo 'CI only' >&2; exit 1; }
repo=$(cd "$(dirname "$0")/.." && pwd)
core=$(cat "$repo/assets/core-version")
asset="sing-box-$core-linux-amd64.tar.gz"
tmp=$(mktemp -d)
cleanup(){ sudo bash "$repo/uninstall.sh" --purge || true; rm -rf "$tmp"; }
trap cleanup EXIT
export GH_TOKEN="${GH_TOKEN:?GitHub token needed to verify upstream release digest}"
gh api "repos/SagerNet/sing-box/releases/tags/v$core" > "$tmp/core.json"
digest=$(python3 -c 'import json,sys; print(next(a["digest"] for a in json.load(open(sys.argv[1]))["assets"] if a["name"]==sys.argv[2]))' "$tmp/core.json" "$asset")
[[ $digest =~ ^sha256:[0-9a-f]{64}$ ]]
pinned=$(awk -v file="$asset" '$2==file {print $1}' "$repo/assets/core-checksums.txt")
[[ $digest == "sha256:$pinned" ]]
arm_asset="sing-box-$core-linux-arm64.tar.gz"
arm_digest=$(python3 -c 'import json,sys; print(next(a["digest"] for a in json.load(open(sys.argv[1]))["assets"] if a["name"]==sys.argv[2]))' "$tmp/core.json" "$arm_asset")
[[ $arm_digest == "sha256:$(awk -v file="$arm_asset" '$2==file {print $1}' "$repo/assets/core-checksums.txt")" ]]
curl -fSsL "https://github.com/SagerNet/sing-box/releases/download/v$core/$asset" -o "$tmp/$asset"
printf '%s  %s\n' "${digest#sha256:}" "$tmp/$asset" | sha256sum -c -
tar -xOzf "$tmp/$asset" "sing-box-$core-linux-amd64/sing-box" > "$tmp/sing-box"
chmod +x "$tmp/sing-box"
"$tmp/sing-box" check -c "$repo/assets/config.json"
# Stage exactly the production unit and file layout. Do not fetch an unpublished proxyctl release.
sudo install -d -m 0755 /opt/proxyctl/versions/v0.1.0 /usr/local/bin
sudo install -d -m 0700 /etc/proxyctl
sudo touch /opt/proxyctl/.managed /etc/proxyctl/.managed
sudo install -m 0755 "$repo/dist/proxyctl" "$tmp/sing-box" /opt/proxyctl/versions/v0.1.0/
sudo install -m 0644 "$repo/install.sh" "$repo/uninstall.sh" /opt/proxyctl/versions/v0.1.0/
sudo ln -s versions/v0.1.0 /opt/proxyctl/current
sudo ln -s /opt/proxyctl/current/proxyctl /usr/local/bin/proxyctl
sudo install -m 0600 "$repo/assets/config.json" /etc/proxyctl/config.json
sudo install -m 0644 "$repo/assets/proxyctl.service" /etc/systemd/system/proxyctl.service
sudo systemctl daemon-reload
sudo proxyctl config check
sudo proxyctl start
# A request through the mixed HTTP listener must reach the local test server.
python3 -m http.server 18791 --bind 127.0.0.1 --directory "$tmp" >/dev/null 2>&1 &
server_pid=$!
trap 'kill "$server_pid" 2>/dev/null || true; cleanup' EXIT
curl --retry 4 --retry-connrefused --max-time 10 --noproxy "" --proxy http://127.0.0.1:7890 -fsS http://127.0.0.1:18791/core.json > /dev/null
proxyctl status --json | python3 -c 'import json,sys; assert json.load(sys.stdin)["service"]=="active"'
printf '%s\n' '{"tag":"example","type":"socks","server":"127.0.0.1","server_port":1080}' | sudo proxyctl node import -
sudo proxyctl node list --json | python3 -c 'import json,sys; assert any(n["tag"]=="example" for n in json.load(sys.stdin))'
sudo proxyctl node use example
sudo proxyctl node use direct
sudo proxyctl node remove example
sudo proxyctl stop
sudo proxyctl uninstall
test ! -e /opt/proxyctl
sudo test -f /etc/proxyctl/config.json
sudo bash "$repo/uninstall.sh" --purge
sudo test ! -e /etc/proxyctl
