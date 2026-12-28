#!/usr/bin/env bash
# Run only on a fresh disposable systemd VM; requires two public, non-latest fixture releases.
set -Eeuo pipefail
[[ ${CI:-} == true && ${GITHUB_ACTIONS:-} == true ]] || { echo 'GitHub Actions VM only' >&2; exit 1; }
[[ $# == 2 && $1 =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ && $2 =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ && $1 != "$2" ]] || exit 1
v1=$1 v2=$2
repo=$(cd "$(dirname "$0")/.." && pwd)
raw="https://raw.githubusercontent.com/$GITHUB_REPOSITORY/$GITHUB_SHA"
tmp=$(mktemp -d)
dropin=/etc/systemd/system/proxyctl.service.d/99-ci-failure.conf
server_pid=
cleanup() {
    if [[ -n $server_pid ]]; then kill "$server_pid" 2>/dev/null || true; fi
    sudo rm -f "$dropin"
    sudo rmdir "$(dirname "$dropin")" 2>/dev/null || true
    sudo systemctl daemon-reload || true
    sudo bash "$repo/uninstall.sh" --purge || true
    rm -rf "$tmp"
}
trap cleanup EXIT
trap 'sudo systemctl status proxyctl.service --no-pager || true; sudo journalctl -u proxyctl.service -n 40 --no-pager || true' ERR
for path in /opt/proxyctl /etc/proxyctl /usr/local/bin/proxyctl /etc/systemd/system/proxyctl.service; do
    sudo test ! -e "$path"
    sudo test ! -L "$path"
done
assert_version(){
    [[ $(readlink /opt/proxyctl/current) == "versions/$1" ]]
    proxyctl version | grep -Fx "proxyctl $1"
}
assert_active(){ sudo systemctl is-active --quiet proxyctl.service; }
assert_inactive(){ ! sudo systemctl is-active --quiet proxyctl.service; }
assert_enabled(){ sudo systemctl is-enabled --quiet proxyctl.service; }
assert_disabled(){ ! sudo systemctl is-enabled --quiet proxyctl.service; }
assert_config(){ [[ $(sudo sha256sum /etc/proxyctl/config.json) == "$config_hash" ]]; }
request(){
    curl --retry 5 --retry-connrefused --max-time 10 --noproxy "" --proxy http://127.0.0.1:7890 -fsS http://127.0.0.1:18791/probe.txt | grep -Fx proxyctl-lifecycle-ok
}
printf 'proxyctl-lifecycle-ok\n' > "$tmp/probe.txt"
python3 -m http.server 18791 --bind 127.0.0.1 --directory "$tmp" >/dev/null 2>&1 &
server_pid=$!

echo '=== 1. Fresh install via exact curl-to-bash entrypoint ==='
curl --retry 5 --retry-all-errors --max-time 60 -fsSL "$raw/install.sh" | sudo bash -s -- --version "$v1"
assert_version "$v1"
if [[ -f $repo/LICENSE ]]; then sudo cmp "$repo/LICENSE" /opt/proxyctl/current/LICENSE; fi
assert_inactive
assert_disabled
sudo test "$(sudo stat -c '%a:%u' /etc/proxyctl/config.json)" = "600:0"
sudo proxyctl config check
# Same version should be idempotent.
curl -fsSL "$raw/install.sh" | sudo bash -s -- --version "$v1"
assert_version "$v1"

echo '=== 2. Real service and managed config ==='
printf '%s\n' '{"tag":"saved-node","type":"socks","server":"127.0.0.1","server_port":1080}' | sudo proxyctl node import -
sudo proxyctl node list --json | python3 -c 'import json,sys; assert any(n["tag"]=="saved-node" for n in json.load(sys.stdin))'
config_hash=$(sudo sha256sum /etc/proxyctl/config.json)
sudo proxyctl start
sudo proxyctl enable
assert_active
assert_enabled
request

echo '=== 3. Upgrade while active (actual release assets and installed CLI) ==='
sudo proxyctl update --version "$v2"
assert_version "$v2"
assert_active
assert_enabled
assert_config
request

echo '=== 4. Rollback while active ==='
sudo proxyctl rollback
assert_version "$v1"
assert_active
assert_enabled
assert_config
request

echo '=== 5. Inject candidate-only startup failure; old version must be restored ==='
# The candidate is genuine and verified. Only the disposable VM's unit gets a
# temporary drop-in; the entrypoint must recover from actual systemd failure.
sudo tee /opt/proxyctl/ci-fail-candidate.sh >/dev/null <<SH
#!/bin/sh
test "\$(readlink /opt/proxyctl/current)" != "versions/$v2"
SH
sudo chmod 0755 /opt/proxyctl/ci-fail-candidate.sh
sudo install -d -m 0755 "$(dirname "$dropin")"
printf '[Service]\nRestart=no\nExecStartPre=/opt/proxyctl/ci-fail-candidate.sh\n' | sudo tee "$dropin" >/dev/null
sudo systemctl daemon-reload
if sudo proxyctl update --version "$v2"; then
    echo 'Expected injected startup failure' >&2
    exit 1
fi
assert_version "$v1"
assert_active
assert_enabled
assert_config
request
sudo rm -f "$dropin" /opt/proxyctl/ci-fail-candidate.sh
sudo rmdir "$(dirname "$dropin")"
sudo systemctl daemon-reload

echo '=== 6. Upgrade while stopped must remain stopped and enabled ==='
sudo proxyctl stop
sudo proxyctl update --version "$v2"
assert_version "$v2"
assert_inactive
assert_enabled
assert_config

echo '=== 7. Independent curl uninstall preserves configuration ==='
curl -fsSL "$raw/uninstall.sh" | sudo bash
sudo test ! -e /opt/proxyctl
sudo test ! -L /usr/local/bin/proxyctl
sudo test ! -e /etc/systemd/system/proxyctl.service
assert_config
assert_inactive
assert_disabled

echo '=== 8. Reinstall retains configuration; CLI purge removes managed data ==='
curl -fsSL "$raw/install.sh" | sudo bash -s -- --version "$v1"
assert_version "$v1"
assert_config
assert_inactive
sudo proxyctl uninstall --purge
sudo test ! -e /opt/proxyctl
sudo test ! -e /etc/proxyctl
sudo test ! -L /usr/local/bin/proxyctl
sudo test ! -e /etc/systemd/system/proxyctl.service

echo '=== 9. Repeat standalone uninstall (idempotence) ==='
curl -fsSL "$raw/uninstall.sh" | sudo bash -s -- --purge
sudo test ! -e /etc/proxyctl
echo 'All release lifecycle checks passed.'
