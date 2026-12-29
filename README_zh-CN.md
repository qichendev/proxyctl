# proxyctl

面向 Linux 服务器与 Docker 容器的轻量级、纯 CLI `sing-box` 代理管理工具。

## 核心特性

- **容器级即开即用**：Docker 镜像内置 `proxyctl serve` 托管进程，支持 **节点毫秒级热切换**（Clash API）、**改订阅/改配置容器内自动重载（无需 `docker restart`）**，以及可选的 **容器级 TUN 全局透明代理**。
- **订阅与多格式解析**：支持 HTTPS 订阅与原生 sing-box JSON、Clash YAML、明文/Base64 URI（SS / VMess / VLESS / Trojan / Hysteria2 / TUIC），支持可选定时刷新（`PROXYCTL_SUB_INTERVAL`）。
- **中文 / Emoji 节点名**：订阅导入与手动 JSON 导入均支持中文、Emoji 节点名，支持按关键字过滤、编号、名称或后缀选择。
- **测速与无效节点过滤**：静态过滤广告/流量提示条目与非法配置，并支持 `node test` 实时并发测速、`node use --fastest` 自动切最快节点、`node prune` / `sub update --prune` 剔除不可达节点。
- **宿主机支持**：Ubuntu 22.04 / 24.04（amd64 / arm64），systemd 生命周期与一键安装/更新/回滚/卸载。

## Docker 快速上手（推荐）

普通模式（仅本地 `127.0.0.1:7890` HTTP/SOCKS5 代理）：

```bash
docker run -d --name proxyctl --restart unless-stopped \
  -v proxyctl-config:/etc/proxyctl ghcr.io/qichendev/proxyctl:v0.2.0
```

容器级全局透明代理模式（本容器及 `--network container:proxyctl` 共享网络的其他容器无需设代理环境变量即可透明走代理）：

```bash
docker run -d --name proxyctl --restart unless-stopped \
  --cap-add=NET_ADMIN --device=/dev/net/tun \
  -e PROXYCTL_TUN=1 \
  -e PROXYCTL_SUB_INTERVAL=6h \
  -v proxyctl-config:/etc/proxyctl ghcr.io/qichendev/proxyctl:v0.2.0
```

常用命令（均无需重启容器）：

```bash
# 添加订阅
read -rsp 'Subscription URL: ' url; echo
printf '%s\n' "$url" | docker exec -i proxyctl proxyctl sub add - --name airport
unset url

# 查看 / 搜索 / 测速
docker exec proxyctl proxyctl node list --filter 美国
docker exec proxyctl proxyctl node test

# 热切换节点（不断连接，秒级生效）
docker exec proxyctl proxyctl node use '美国01 Hyper'
docker exec proxyctl proxyctl node use --fastest

# 更新订阅并自动剔除不可达节点
docker exec proxyctl proxyctl sub update --prune

# 运行时开关容器透明代理
docker exec proxyctl proxyctl tun enable
docker exec proxyctl proxyctl tun disable

# 查看状态
docker exec proxyctl proxyctl status
```

详见 [DOCKER.md](DOCKER.md)。

## Ubuntu 宿主机安装与使用

```bash
curl -fsSL https://raw.githubusercontent.com/qichendev/proxyctl/main/install.sh | sudo bash
```

```bash
sudo proxyctl node import nodes.json
sudo proxyctl node list
sudo proxyctl node use '🇭🇰 香港节点'
sudo proxyctl start
proxyctl status
proxyctl exec -- curl https://example.com
```

```bash
sudo proxyctl update
sudo proxyctl rollback
sudo proxyctl uninstall
sudo proxyctl uninstall --purge
```

详见 [docs/architecture.md](docs/architecture.md) 与 [README.md](README.md)。
