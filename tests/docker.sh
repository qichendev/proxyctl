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

printf '%s\n' '{"outbounds":[{"type":"selector","tag":"skip"},{"type":"socks","tag":"剩余流量","server":"example.org","server_port":123},{"type":"socks","tag":"🇺🇸 美国01 Hyper","server":"example.org","server_port":1080}]}' |
    docker exec -i "$name-http" sh -c 'cat >/etc/feed'
printf '%s\n' 'http://127.0.0.1:18080/feed?token=private-test' | docker exec -i "$name" proxyctl sub add - --name demo
docker exec "$name" proxyctl sub list | grep -Fx '1 demo 1'
docker exec "$name" proxyctl node list --filter 美国 --json | jq -e 'length==1 and .[0].number==2'
docker exec "$name" proxyctl node use '美国01 Hyper'
docker exec "$name" proxyctl sub update
docker exec "$name" proxyctl node list --json | jq -e '.[2].selected'
docker exec "$name" sh -ec 'test "$(stat -c %a /etc/proxyctl/subscriptions.json)" = 600'
before=$(docker exec "$name" sha256sum /etc/proxyctl/config.json /etc/proxyctl/subscriptions.json)
docker exec "$name-http" sh -c 'echo invalid >/etc/feed'
if docker exec "$name" proxyctl sub update 1; then exit 1; fi
if docker exec "$name" proxyctl sub remove 1; then exit 1; fi
test "$before" = "$(docker exec "$name" sha256sum /etc/proxyctl/config.json /etc/proxyctl/subscriptions.json)"
docker exec "$name" proxyctl node use direct
docker exec "$name" proxyctl sub remove 1
docker rm -f "$name-http"
trap cleanup EXIT
docker rm -f "$name"
docker run -d --name "$name" -v "$volume:/etc/proxyctl" "$image"
docker exec "$name" proxyctl node list | grep example
docker exec "$name" proxyctl node remove example
docker exec "$name" proxyctl config check
