# proxyctl

面向 Linux、macOS、Windows 与 Docker 容器的轻量级、纯 CLI `sing-box` 代理管理工具。

## 核心特性

- **跨平台原生运行（默认普通用户权限）**：
  - **macOS / Windows（amd64 / arm64）**：默认全程以**普通用户权限**安装与运行（免 `sudo` / 免 UAC），提供本地 `127.0.0.1:7890` HTTP/SOCKS5 代理、单进程 `proxyctl exec`、用户级开机自启；仅在开启 `proxyctl tun enable` 全局透明代理时**按需申请管理员权限**，`tun disable` / `stop` 自动退回普通用户态（无需再次提权）。
  - **Ubuntu 22.04 / 24.04（amd64 / arm64）**：`systemd` 生命周期与一键安装/更新/回滚/卸载。
- **容器级即开即用**：Docker 镜像内置 `proxyctl serve` 托管进程，支持 **节点毫秒级热切换**（Clash API）、**改订阅/改配置容器内自动重载（无需 `docker restart`）**，以及可选的 **容器级 TUN 全局透明代理**。
- **智能规则模式与自定义覆盖（免提权可用）**：内置离线 `geosite-cn` / `geoip-cn` 规则集与 DNS 分流（国内直连、海外走代理），支持 `proxyctl mode rule|global|direct` 一键切换，并通过前置自定义规则（域名 / 后缀 / 关键字 / IP / 进程名）随时覆盖或修复上游误判，支持 `proxyctl rule update` 同步最新上游规则。
- **订阅与多格式解析**：支持 HTTPS 订阅与原生 sing-box JSON、Clash YAML、明文/Base64 URI（SS / VMess / VLESS / Trojan / Hysteria2 / TUIC），支持可选定时刷新（`PROXYCTL_SUB_INTERVAL`）。
- **中文 / Emoji 节点名**：订阅导入与手动 JSON 导入均支持中文、Emoji 节点名，支持按关键字过滤、编号、名称或后缀选择。
- **测速与无效节点过滤**：静态过滤广告/流量提示条目与非法配置，并支持 `node test` 实时并发测速、`node use --fastest` 自动切最快节点、`node prune` / `sub update --prune` 剔除不可达节点。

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

## macOS 原生安装与使用（默认免 sudo）

```bash
# 默认安装（直连 GitHub；若直连超时将自动切换多组公共镜像 + SHA-256 校验，包内已集成 sing-box）
curl -fsSL https://raw.githubusercontent.com/qichendev/proxyctl/main/install.sh | bash

# 中国大陆推荐（首步脚本也走加速源，后续自动多镜像容错 + SHA-256 校验）
curl -fsSL https://gh-proxy.com/https://raw.githubusercontent.com/qichendev/proxyctl/main/install.sh | bash
```

> 也支持手动指定或关闭镜像：`--mirror auto`（默认）/ `--mirror direct`（仅直连 GitHub）/ `--mirror https://...`（或环境变量 `PROXYCTL_GH_MIRROR`）。

```bash
# 全程普通用户权限，无需 sudo
proxyctl sub add 'https://example.com/sub' --name airport
proxyctl node list
proxyctl start
proxyctl node list --test --sort delay   # 实时测速并按延时排序（保留编号 #）
proxyctl node use --fastest
proxyctl status

# 仅代理单个命令或当前终端
proxyctl exec -- curl https://ifconfig.me
eval "$(proxyctl env)"

# 登录自启（用户级 LaunchAgent，免 sudo）
proxyctl enable

# 启动即默认规则模式（国内直连 + 海外代理 + DNS 分流，普通/TUN 模式均生效）
proxyctl start
# 如需全局代理（全部流量走代理），一条命令启动/热切换：
proxyctl start global
# 切回规则模式：
proxyctl start rule

# 自定义覆盖规则（优先级高于上游 CN 规则）
proxyctl rule add direct suffix company.internal --note 公司内网
proxyctl rule add proxy domain api.example.com --note 强制走代理覆盖上游
proxyctl rule add block suffix doubleclick.net
proxyctl rule list
proxyctl rule update

# 按需开启 TUN 透明代理（仅此步会通过 sudo 申请提权）
proxyctl tun enable
# 关闭 TUN 并自动退回普通用户权限（免 sudo）
proxyctl tun disable

# 更新 / 回滚 / 卸载（均免 sudo）
proxyctl update
proxyctl rollback
proxyctl uninstall --purge
```

## Windows 原生安装与使用（默认免 UAC）

在 PowerShell 中运行（普通用户即可，无需“以管理员身份运行”；安装包已内置 `sing-box.exe` 并支持直连超时自动切换多镜像 + SHA-256 校验）：

```powershell
# 默认安装
irm https://raw.githubusercontent.com/qichendev/proxyctl/main/install.ps1 | iex

# 中国大陆推荐
irm https://gh-proxy.com/https://raw.githubusercontent.com/qichendev/proxyctl/main/install.ps1 | iex
```

```powershell
# 全程普通用户权限，无需管理员
proxyctl sub add 'https://example.com/sub' --name airport
proxyctl node list
proxyctl start
proxyctl node list --test --sort delay   # 实时测速并按延时排序（保留编号 #）
proxyctl node use --fastest
proxyctl status

# 仅代理单个命令或当前 PowerShell 会话
proxyctl exec -- curl.exe https://ifconfig.me
proxyctl env | Invoke-Expression

# 登录自启（当前用户注册表，免 UAC）
proxyctl enable

# 按需开启 TUN 透明代理（仅此步会触发 UAC 提权）
proxyctl tun enable
# 关闭 TUN 并自动退回普通用户权限（免 UAC）
proxyctl tun disable

# 更新 / 回滚 / 卸载（均免 UAC）
proxyctl update
proxyctl rollback
proxyctl uninstall --purge
```

## Ubuntu 宿主机安装与使用

```bash
# 默认安装（直连超时自动切换多镜像 + SHA-256 校验，包内已集成 sing-box）
curl -fsSL https://raw.githubusercontent.com/qichendev/proxyctl/main/install.sh | sudo bash

# 中国大陆推荐
curl -fsSL https://gh-proxy.com/https://raw.githubusercontent.com/qichendev/proxyctl/main/install.sh | sudo bash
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
