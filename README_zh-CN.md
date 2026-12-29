# proxyctl

面向 Linux 服务器的轻量级、纯 CLI sing-box 代理管理工具。

**v0.1.1 MVP。** 安装前请确认 [Releases](https://github.com/qichendev/proxyctl/releases) 已发布正式版本。

## 特性

- Ubuntu 22.04 / 24.04，amd64 / arm64。
- Go 管理程序 + Bash 生命周期脚本 + 独立 sing-box 进程 + systemd。
- curl 安装、更新、回滚、卸载；普通卸载保留配置，`--purge` 彻底删除管理数据。
- Mixed HTTP/SOCKS5 监听 `127.0.0.1:7890`，不改系统路由、防火墙或桌面代理设置。
- 导入原生 sing-box JSON 出站节点，CLI 切换、删除及查看；导入不包含 DNS、路由、入站规则。
- 无 TUI、Web 面板、额外守护进程或数据库。

## 安装

推荐先下载审阅再执行：

```bash
curl -fsSLo install.sh https://raw.githubusercontent.com/qichendev/proxyctl/main/install.sh
less install.sh
sudo bash install.sh
```

或使用一键脚本：

```bash
curl -fsSL https://raw.githubusercontent.com/qichendev/proxyctl/main/install.sh | sudo bash
```

安装会显示分阶段进度；交互式终端显示 curl 实时下载百分比、速度和剩余时间，重定向输出为普通文本。支持 `--quiet` 隐藏常规提示但保留错误。安装使用固定的上游 SHA-256 校验值，无需 GitHub API Token。安装默认不启动服务，也不设置开机自启，需显式操作。依赖 Bash、curl、CA 证书、tar、sha256sum、flock、systemd。

## 使用

```bash
sudo proxyctl node import nodes.json
sudo proxyctl node list
sudo proxyctl node use my-node
sudo proxyctl start
proxyctl status
proxyctl exec -- curl https://example.com
```

示例 `nodes.json`（请使用真实且可信的节点参数）：

```json
{"type":"socks","tag":"my-node","server":"proxy.example.com","server_port":1080}
```

可导入原生 sing-box 单节点、出站数组或含 outbounds 的 JSON。支持 SOCKS、HTTP、Shadowsocks、VMess、VLESS、Trojan、Hysteria2、TUIC，具体字段以固定版本 sing-box 校验为准。tag 当前必须是唯一 ASCII 标识符。默认 direct 为直连，依赖代理前必须明确选中节点。

```bash
sudo proxyctl enable
sudo proxyctl logs -f
sudo proxyctl config check
proxyctl status --json

eval "$(proxyctl env)"
# 仅修改当前 shell，且仅对支持代理环境变量的应用生效。
eval "$(proxyctl env --unset)"
```

## 生命周期

```bash
sudo proxyctl update
sudo proxyctl rollback
sudo proxyctl uninstall
sudo proxyctl uninstall --purge
```

从 v0.1.0 更新时，使用最新的安装脚本即可立即看到进度（旧 CLI 内置更新脚本仍使用旧版输出方式）：

```bash
curl -fsSL https://raw.githubusercontent.com/qichendev/proxyctl/main/install.sh | sudo bash -s -- --update
```

自动化可使用 `sudo proxyctl update --quiet` 或 `sudo proxyctl uninstall --purge --quiet`。

CLI 损坏时：

```bash
curl -fsSL https://raw.githubusercontent.com/qichendev/proxyctl/main/uninstall.sh | sudo bash
```

普通卸载保留 `/etc/proxyctl/config.json` 中的节点及凭证，彻底卸载才删除；不会清理系统日志或其他软件文件。更新会校验候选内核、保留当前是否运行的状态，运行检查失败时尝试恢复旧版本。该检查仅验证本地服务，并不验证远端节点可达性。

## 开发状态

当前阶段为基础生命周期和手动节点管理，自动订阅、实时延迟测试、规则分流和 TUN 尚未实现。CI 会在 Ubuntu 22.04/24.04 上测试实际 curl 安装、更新、回滚、故障恢复、卸载与清除配置；临时测试 Release 会在验证后删除。详见 [架构和路线图](docs/architecture.md)。

本地混合端口默认无认证，服务器上的其他本地用户也可能使用，不能直接暴露给公网。配置文件和源节点文件可能含凭证，应妥善保护。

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
