# proxyctl

A lightweight, CLI-only sing-box proxy manager for Ubuntu servers.

**v0.1.1 (MVP).** Check the [releases page](https://github.com/qichendev/proxyctl/releases) for a published stable release before installing.

[中文说明](README_zh-CN.md) · [Architecture and roadmap](docs/architecture.md)

## Supported platform

- Ubuntu 22.04 and 24.04 with systemd; amd64 and arm64 release targets.
- Required: Bash, curl, ca-certificates, tar, sha256sum, flock, systemctl.
- Mixed HTTP/SOCKS inbound bound to **127.0.0.1:7890**. No TUN, firewall modifications, system proxy or background management daemon.
- sing-box is downloaded separately from its upstream release, not embedded. The version and upstream SHA-256 digests are pinned in the package. No GitHub REST API token or Python runtime is needed to install.

## Install

Review the script before running it as root:

```bash
curl -fsSLo install.sh https://raw.githubusercontent.com/qichendev/proxyctl/main/install.sh
less install.sh
sudo bash install.sh
```

Or use the convenience command:

```bash
curl -fsSL https://raw.githubusercontent.com/qichendev/proxyctl/main/install.sh | sudo bash
```

Use `--version v0.1.1` for a specific published release. Installation shows numbered stages and curl’s live transfer meter (percentage, speed and ETA) in interactive terminals. Redirected output uses plain stage logs; pass `--quiet` to suppress normal messages while retaining errors. Installation verifies SHA-256 checksums, refuses to overwrite unmanaged files, and leaves the service stopped and disabled. A usable installation requires access to GitHub and upstream releases. No subscription URLs or credentials are sent to any conversion service.

## Quick start

Create a private JSON file containing an outbound from a trusted provider (example values only):

```json
{
  "tag": "my-node",
  "type": "socks",
  "server": "proxy.example.com",
  "server_port": 1080
}
```

```bash
sudo proxyctl node import nodes.json
sudo proxyctl node list
sudo proxyctl node use my-node
sudo proxyctl start
proxyctl status
proxyctl exec -- curl https://example.com
```

A single outbound, an array of outbounds or a sing-box document with an `outbounds` array can be imported. Supported node types: SOCKS, HTTP, Shadowsocks, VMess, VLESS, Trojan, Hysteria2, TUIC. Native sing-box outbound fields are passed through; actual validity depends on the pinned core. Tags must be unique ASCII identifiers (1–64 chars, letters/digits/dot/underscore/hyphen, starting with letter/digit). Non-proxy built-in outbounds are ignored. Full provider routing/DNS/inbounds and automatic subscription refresh are not imported.

Use trusted node files only. Protect source files containing credentials. Node list redacts all server and credential fields. The default `direct` node bypasses upstream proxies; explicitly select a proxy before relying on it. If you select direct mode, traffic intentionally goes directly to destinations.

## CLI reference

| Command | Purpose |
| --- | --- |
| `proxyctl`, `proxyctl help` | Show help |
| `sudo proxyctl start/stop/restart` | Manage the service |
| `sudo proxyctl enable/disable` | Manage boot startup independently |
| `proxyctl status [--json]` | Service status (selected node requires sudo) |
| `proxyctl version` | CLI and core versions |
| `sudo proxyctl logs [-f]` | systemd journal |
| `sudo proxyctl config check` | Verify current configuration |
| `sudo proxyctl node import FILE` | Import native outbound JSON; use `-` for stdin |
| `sudo proxyctl node list [--json]` | List redacted nodes |
| `sudo proxyctl node use TAG` | Select a node (or direct) |
| `sudo proxyctl node remove TAG` | Remove an inactive node |
| `proxyctl env [--unset]` | Print shell exports / unsets |
| `proxyctl exec -- COMMAND ...` | Run an application with proxy env |
| `sudo proxyctl update [--version vX.Y.Z] [--quiet]` | Update CLI and pinned core together |
| `sudo proxyctl rollback [--quiet]` | Switch back to previous installed version |
| `sudo proxyctl uninstall [--purge] [--quiet]` | Remove software; optionally remove config |

```bash
eval "$(proxyctl env)"
# Use the proxy from the current shell:
curl https://example.com
eval "$(proxyctl env --unset)"
```

The env commands change only the calling shell when evaluated; unset clears existing proxy environment variables, not restoring older values. Not all applications honor these variables. This is not a system-wide kill switch.

## Update and uninstall

```bash
sudo proxyctl update
sudo proxyctl rollback
sudo proxyctl uninstall
# Or remove managed credentials/config as well:
sudo proxyctl uninstall --purge
```

Upgrade from v0.1.0 using the current bootstrap to see progress immediately (the previously installed v0.1.0 updater still uses its original quiet output):

```bash
curl -fsSL https://raw.githubusercontent.com/qichendev/proxyctl/main/install.sh | sudo bash -s -- --update
```

For automation use `--quiet`, for example `sudo proxyctl update --quiet` or `sudo proxyctl uninstall --purge --quiet`. Errors and exit codes are retained.

The independent recovery scripts are usable even if the CLI binary cannot run:

```bash
curl -fsSL https://raw.githubusercontent.com/qichendev/proxyctl/main/install.sh | sudo bash -s -- --update
curl -fsSL https://raw.githubusercontent.com/qichendev/proxyctl/main/uninstall.sh | sudo bash
curl -fsSL https://raw.githubusercontent.com/qichendev/proxyctl/main/uninstall.sh | sudo bash -s -- --purge
```

Uninstall stops and disables the managed unit before deleting it. It keeps `/etc/proxyctl` by default, including credentials; `--purge` removes it. No unrelated sing-box installation or network rules are touched. System journal history remains subject to systemd retention. Old versions are removed by uninstall, not automatically pruned. Updates preserve configuration and the service's running state; changed unit schemas are refused until a migration path exists. A probe checks the local listener, not remote node reachability.

## Development

Requires Go 1.22+ and Bash.

```bash
make test
make build
make package VERSION=v0.1.0
```

CI builds both CPU targets, runs unit tests and disposable Ubuntu 22.04/24.04 systemd integration tests. The release-lifecycle workflow uses two temporary prereleases, validates actual curl downloads, updates, rollback, forced startup-failure recovery, uninstall/reinstall and purge on both OS versions, and deletes its fixture releases and tags. Merging a new stable VERSION on main publishes that version after release checks; publishing from stable tags is also supported. Existing releases are never replaced. No Go framework dependencies.

## Security and dependencies

The local proxy is unauthenticated and reachable by users on the same host; do not expose it publicly. The systemd unit uses a dynamic unprivileged user and systemd credentials; the configuration is root-readable. Validation and atomic replacement protect routine updates, and running services are restored on failed restart where possible. Checksums protect against corrupt downloads but are not an independent publisher signature; review and trust the release source. No network-wide transparent proxy in v0.1.

sing-box is an independent upstream project (https://github.com/SagerNet/sing-box). Its license applies to its binary. The proxyctl project license is to be selected by the repository owner before release.

## Subscriptions / 订阅 (v0.2.0)

Run in the container as proxyctl or in a root Bash shell on Ubuntu. 在容器内执行，宿主机安装版请用 root。

```bash
read -rsp 'Subscription URL: ' url; echo
printf '%s\n' "$url" | proxyctl sub add - --name airport
unset url
proxyctl sub list
proxyctl node list --filter 美国
proxyctl node use '美国01 Hyper'  # or use the displayed number
proxyctl sub update 1
# proxyctl sub update             # refresh all
# proxyctl node use direct
# proxyctl sub remove 1
```

Restart the Docker container from the host after changes. 容器修改后请在宿主机执行 `docker restart proxyctl`。
Use trusted HTTPS feeds only. URLs are saved in /etc/proxyctl/subscriptions.json (0600).
Supports sing-box outbounds, common Clash proxies and plain/Base64 URI lists (SS, VMess, VLESS, Trojan, HY2, TUIC). Prefer native sing-box for advanced options. Unsupported entries may be skipped. Limits: 4 MiB, 1000 entries per source. Refresh is manual. Names must be unique within a feed. Select a different node before removing the active one.
仅使用可信 HTTPS 订阅。推荐原生 sing-box JSON。高级参数可能无法转换，同源重名只保留一个。手动更新，当前节点消失时拒绝变更。编号可能变化，请以列表为准。
