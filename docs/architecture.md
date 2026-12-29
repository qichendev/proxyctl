# Architecture and roadmap

## Ownership and permissions

- Bash bootstrap downloads versioned CLI artifacts and pinned sing-box from GitHub. All network downloads use HTTPS and require SHA-256 verification; upstream asset digests are pinned in assets/core-checksums.txt and independently compared against the authenticated upstream GitHub release API during CI. Installation uses the public latest-release redirect rather than the rate-limited JSON API.
- Go standard-library CLI controls configuration and systemd. The CLI exits after work; no custom server/daemon. Mutation commands require root; status/env/exec work for normal users. Command arguments are passed to exec without interpolating shell strings.
- sing-box is an external process under a systemd dynamic user, with configuration passed as a credential. The only managed inbound is mixed TCP on IPv4 loopback, port 7890. Direct is explicit; no TUN and no host firewall or DNS changes.
- Scope only covers managed directories; marker files prevent overwriting unmanaged installations. All mutation operations share a nonblocking file lock under /run/proxyctl.
- Nodes are held in a native sing-box JSON file (not YAML in v0.1). On mutation, normalize managed inbounds/route, stage private file, sing-box check, atomically rename, and restart only if running. On restart failure, attempt to restore the previous file and restart the old configuration.
- Version changes update an atomic symlink; candidate core validates existing configuration; previous version retained for a rollback. Service unit changes are refused in v0.1. Local readiness is not remote health. An interruption such as power loss is not a fully durable multi-file transaction; recovery uninstall is independent.

## Files

```text
/usr/local/bin/proxyctl -> /opt/proxyctl/current/proxyctl
/opt/proxyctl/.managed
/opt/proxyctl/current -> versions/vX.Y.Z
/opt/proxyctl/previous -> versions/vX.Y.Z
/opt/proxyctl/versions/vX.Y.Z/{proxyctl,sing-box,install.sh,uninstall.sh,core-version,core-checksums.txt}
/etc/proxyctl/.managed
/etc/proxyctl/config.json (0600, root-owned)
/etc/systemd/system/proxyctl.service
/run/proxyctl/operation.lock
```

Ordinary uninstall retains /etc/proxyctl; purge deletes it. Neither operation removes other packages or system logs. Proxyctl does not install system-wide dependencies automatically.

## Milestones

- v0.1: installation, version updates/rollback/removal, systemd lifecycle, Mixed listener, native JSON node import and selection, shell env and command execution, CI/release workflow.
- v0.2: local subscription parsing (URI, Base64, Clash YAML, sing-box JSON), stable node IDs, updates that preserve last-known-good state, redaction and bounded fetching, delay tests.
- v0.3: rule routing and DNS policy; optional TUN only after SSH-safe guard, conflict detection and independent timed rollback are tested.
- v0.4: scheduled subscription refresh, richer health diagnostics, independent compatible core versions, stronger signed release provenance and migration tests.
- v1.0: Ubuntu 22.04/24.04 amd64/arm64 integration coverage, clean install/update/rollback/purge verification, documentation, release review.

No TUI or interactive menu. Bare proxyctl prints help. Avoid compiled external CLI/UI framework dependencies until required.

## Lifecycle command output (v0.1.1)

The installer, update, rollback and uninstall scripts report numbered phases on stderr and include a failure phase on errors without exposing configuration credentials. Actual curl transfer statistics are enabled when stderr is a terminal, while redirected output uses plain newline-delimited stages. The `--quiet` option suppresses normal messages and retains errors and non-zero exit codes. Runtime operations and file ownership rules are unchanged.

## Release gate

- Run unit tests, Go vet, both architecture builds and a real disposable Ubuntu systemd smoke test.
- The release-lifecycle workflow publishes two unique non-latest fixture releases, exercises the actual curl installer and lifecycle commands on Ubuntu 22.04 and 24.04 hosted runners, injects a candidate-only systemd startup failure, verifies real terminal and redirected progress output plus quiet mode, checks upgrades from v0.1.0, and deletes its temporary releases/tags.
- The stable release workflow publishes the new VERSION from main (or a stable tag) after integration checks, then tests the default public curl/latest path for main releases.
- Confirm release asset SHA-256 availability and core version compatibility. Choose a project license. Do not merge a new VERSION until CI and the release-lifecycle workflow succeed.
