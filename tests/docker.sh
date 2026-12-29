#!/usr/bin/env bash
set -euo pipefail
image=${1:?image required}
name=proxyctl-test-$$
volume=$name-config
cleanup() {
    docker logs "$name" || true
    docker rm -f "$name" || true
    docker volume rm "$volume" || true
}
trap cleanup EXIT
docker run -d --name "$name" -v "$volume:/etc/proxyctl" "$image"
docker exec "$name" proxyctl version | grep -Fx "proxyctl $(cat VERSION)"
docker exec "$name" sh -c 'test "$(id -u)" = 10001'
docker exec "$name" sh -ec 'test "$(id -un)" = proxyctl; test "$(id -gn)" = proxyctl; test "$PWD" = "$HOME"; test -w "$HOME"; command -v ping; command -v dig; command -v ip'
docker exec "$name" proxyctl config check
docker exec "$name" proxyctl status --json | jq -e '.runtime=="docker" and .service=="listening"'
if docker exec "$name" proxyctl restart; then exit 1; fi
printf '%s\n' '{"type":"socks","server":"127.0.0.1","server_port":1080,"tag":"example"}' |
    docker exec -i "$name" proxyctl node import -
docker exec "$name" proxyctl node use example
docker exec "$name" proxyctl status --json | jq -e '.node=="example"'
docker exec -u 0 "$name" proxyctl node use direct
docker exec "$name" sh -ec 'test "$(stat -c %u:%g:%a /etc/proxyctl/config.json)" = 10001:10001:600'
docker restart "$name"
docker exec "$name" proxyctl node list | grep example
docker run --rm -d --name "$name-http" --network "container:$name" busybox:1.37 httpd -f -p 18080 -h /etc
trap 'docker rm -f "$name-http" || true; cleanup' EXIT
docker exec "$name" curl -fsS --retry 5 --retry-connrefused --max-time 10 --noproxy '' -x http://127.0.0.1:7890 http://127.0.0.1:18080/hostname

docker rm -f "$name-http"
trap cleanup EXIT
docker rm -f "$name"
docker run -d --name "$name" -v "$volume:/etc/proxyctl" "$image"
docker exec "$name" proxyctl node list | grep example
docker exec "$name" proxyctl node remove example
docker exec "$name" proxyctl config check
