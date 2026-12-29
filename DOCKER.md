# Docker

Build locally with `docker build -t proxyctl:local .` or use the native amd64/arm64 builds from GHCR.

## Quick start (Mixed proxy, zero extra privileges)

```sh
docker run -d --name proxyctl --restart unless-stopped \
  -v proxyctl-config:/etc/proxyctl ghcr.io/qichendev/proxyctl:v0.2.0
```

## Container-level transparent proxy (TUN mode)

Start the container with `NET_ADMIN` and `/dev/net/tun` so this container and any container sharing its network (`--network container:proxyctl`) route traffic transparently without setting `http_proxy`:

```sh
docker run -d --name proxyctl --restart unless-stopped \
  --cap-add=NET_ADMIN --device=/dev/net/tun \
  -e PROXYCTL_TUN=1 \
  -v proxyctl-config:/etc/proxyctl ghcr.io/qichendev/proxyctl:v0.2.0
```

Or toggle TUN at runtime without restarting the container:

```sh
docker exec proxyctl proxyctl tun enable
docker exec proxyctl proxyctl tun status
docker exec proxyctl proxyctl tun disable
```

Attach another container transparently (no proxy env vars needed):

```sh
docker run --rm --network container:proxyctl curlimages/curl https://ifconfig.me
```

## Subscriptions, hot-switching & speed testing

Node switching (`node use`) applies **instantly via Clash API** without restarting `sing-box` or the container.
Subscription and node list changes (`sub add/update/remove`, `node import/remove`, `tun enable/disable`) **automatically reload `sing-box` in-place** via `proxyctl serve` — no `docker restart` required.

```bash
# Import a subscription URL
read -rsp 'Subscription URL: ' url; echo
printf '%s\n' "$url" | docker exec -i proxyctl proxyctl sub add - --name airport
unset url

# List, search & test latency
docker exec proxyctl proxyctl node list --filter 美国
docker exec proxyctl proxyctl node test

# Hot-switch by name, number, tag or auto-pick fastest
docker exec proxyctl proxyctl node use '美国01 Hyper'
docker exec proxyctl proxyctl node use --fastest

# Prune unreachable nodes (or during sub update)
docker exec proxyctl proxyctl node prune
docker exec proxyctl proxyctl sub update --prune
```

Optional scheduled background refresh: pass `-e PROXYCTL_SUB_INTERVAL=6h` on `docker run`.

## Manual JSON import (UTF-8 / Chinese & Emoji tags supported)

```sh
printf '%s\n' '{"type":"socks","tag":"🇭🇰 香港节点","server":"proxy.example.com","server_port":1080}' | \
  docker exec -i proxyctl proxyctl node import -
docker exec proxyctl proxyctl node use '香港节点'
```

## Notes

- Container PID 1 is `proxyctl serve` running as UID `10001` (`proxyctl`). Logs stream directly to `docker logs proxyctl`.
- Local mixed listener: `127.0.0.1:7890` (HTTP/SOCKS5). Local Clash API: `127.0.0.1:9090` (protected by an auto-generated random secret in `/etc/proxyctl/config.json`, overridable via `PROXYCTL_API_ADDR`).
- Named volume `/etc/proxyctl` persists `config.json` and `subscriptions.json` (`0600`).
- Use `docker exec -it proxyctl bash` for interactive shell.
