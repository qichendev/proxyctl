# Docker

Build locally with `docker build -t proxyctl:local .` or use the native amd64/arm64 builds from GHCR. The main workflow updates latest, VERSION and commit tags after both architectures pass. Private packages require docker login ghcr.io.

```sh
docker run -d --name proxyctl --restart unless-stopped \
  -v proxyctl-config:/etc/proxyctl ghcr.io/qichendev/proxyctl:v0.1.1
docker exec -i -u 0 proxyctl proxyctl node import - < nodes.json
docker exec -u 0 proxyctl proxyctl node list
docker exec -u 0 proxyctl proxyctl node use my-node
docker restart proxyctl
docker logs proxyctl
```

容器内 sing-box 以前台进程运行，UID 10001。默认直连，仅监听容器内 127.0.0.1:7890。其他容器可通过 `--network container:proxyctl` 共享网络并显式设置代理。没有向宿主机开放端口。节点管理需要容器内 root，修改后重启容器。请使用命名卷保存配置和凭证。使用 Docker 管理启动、状态、日志和镜像更新，容器中不使用 systemd 或主机安装脚本。

The listener is loopback-only and defaults to direct. Use Docker lifecycle commands instead of systemd, and restart after node changes. Use the named volume for credentials. No privileged mode is required.
