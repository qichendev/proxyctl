FROM golang:1.25-bookworm AS build
WORKDIR /src
COPY go.mod go.sum VERSION ./
COPY cmd ./cmd
COPY internal ./internal
COPY assets ./assets
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X github.com/qichendev/proxyctl/internal/manager.Runtime=docker -X main.version=$(cat VERSION)" -o /out/proxyctl ./cmd/proxyctl
RUN set -eu; arch=$(go env GOARCH); core=$(cat assets/core-version); \
    pkg="sing-box-$core-linux-$arch.tar.gz"; \
    curl --retry 3 -fsSL "https://github.com/SagerNet/sing-box/releases/download/v$core/$pkg" -o "$pkg"; \
    awk -v f="$pkg" '$2==f' assets/core-checksums.txt | sha256sum -c -; \
    tar -xOzf "$pkg" "${pkg%.tar.gz}/sing-box" > /out/sing-box; chmod 755 /out/sing-box; \
    mkdir -p /out/rules; \
    curl --retry 3 -fsSL "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-cn.srs" -o /out/rules/geosite-cn.srs; \
    curl --retry 3 -fsSL "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-cn.srs" -o /out/rules/geoip-cn.srs

FROM ubuntu:24.04
LABEL org.opencontainers.image.source="https://github.com/qichendev/proxyctl"
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl iputils-ping iproute2 dnsutils util-linux libcap2-bin sudo \
    && groupadd -g 10001 proxyctl && useradd -m -u 10001 -g proxyctl -G sudo -s /bin/bash proxyctl \
    && echo 'proxyctl ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/proxyctl \
    && chmod 0440 /etc/sudoers.d/proxyctl \
    && rm -rf /var/lib/apt/lists/* && mkdir -p /etc/proxyctl \
    && chown 10001:10001 /etc/proxyctl && chmod 700 /etc/proxyctl
COPY --from=build /out/proxyctl /out/sing-box /opt/proxyctl/current/
COPY --from=build --chown=10001:10001 /out/rules/ /etc/proxyctl/rules/
RUN cp /opt/proxyctl/current/sing-box /opt/proxyctl/current/sing-box-tun \
    && chmod 755 /opt/proxyctl/current/sing-box-tun \
    && setcap cap_net_admin+ep /opt/proxyctl/current/sing-box-tun
COPY --chmod=0755 docker/proxyctl /usr/local/bin/proxyctl
RUN ln -s /opt/proxyctl/current/sing-box /usr/local/bin/sing-box
COPY --chown=10001:10001 --chmod=0600 assets/config.json /etc/proxyctl/config.json
ENV HOME=/home/proxyctl
WORKDIR /home/proxyctl
USER 10001:10001
RUN proxyctl version && sing-box check -c /etc/proxyctl/config.json
CMD ["proxyctl","serve"]
