<div align="center">

<h1>OrbisHub</h1>

<p><strong>轻量、单二进制、控制面与数据面分离的自托管代理节点与订阅管理平台</strong></p>

<p>
  <a href="internal/version/version.go"><img src="https://img.shields.io/badge/version-1.9.8-111111?style=flat-square" alt="Version" /></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27+-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go" /></a>
  <a href="web/package.json"><img src="https://img.shields.io/badge/React_19-TypeScript-3178C6?style=flat-square&logo=react&logoColor=white" alt="Frontend" /></a>
  <a href="internal/db"><img src="https://img.shields.io/badge/SQLite-WAL-003B57?style=flat-square&logo=sqlite&logoColor=white" alt="SQLite" /></a>
  <a href=".github/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/amilokane/OrbisHub/ci.yml?branch=main&style=flat-square&label=CI" alt="CI" /></a>
</p>

<p>
  <a href="#核心能力">核心能力</a> •
  <a href="#系统架构">系统架构</a> •
  <a href="#快速部署">快速部署</a> •
  <a href="#协议与内核支持">协议与内核支持</a> •
  <a href="#安全与运维">安全与运维</a> •
  <a href="#本地开发">本地开发</a>
</p>

</div>

---

**OrbisHub** 将 **Hub 控制面**（内嵌 React 控制台、管理 API、ACME 与 SQLite）与 **Node Agent** 整合在单个零 CGO 静态二进制中。Agent 通过 WebSocket 主动反向连接 Hub，节点侧无需暴露管理端口；所有代理流量均由客户端直连节点，不经过 Hub 中转。

## 核心能力

- **双内核与托管编排**：统一管理 `sing-box` 与 `Xray` 双内核，支持主机模板快照、入站套装一键部署、Reality SNI 自动优选、Hysteria2 UDP 多端口跳跃、L4 端口转发及主备高可用出口；启用入站均经运行态配置哈希核验后发布，单条配置异常自动隔离而不影响既有连接。
- **全链路观测与解锁巡检**：实时采集节点在线状态、CPU/内存/磁盘、吞吐速率、TCP 拥塞算法、多目标延迟热力图与节点间测速，支持 ICMP 回程路由、直连/落地出口 IP 质量及 AI/流媒体定时解锁巡检与降级告警。
- **精细分流与家宽 DDNS**：支持出站 IP 策略、自定义 DNS、域名屏蔽、多组解锁分流与一键注册 Cloudflare WARP，内置家宽动态公网 IP 自动 DDNS（Cloudflare / AliDNS / DNSPod / Porkbun / deSEC）。
- **用户治理、多端订阅与操作审计**：原生输出 Mihomo / sing-box / Egern / Surge / Loon / URI / Base64 订阅（含自动地区分组与实时预览）；内置用户组策略、内核 gRPC 逐用户流量计量、并发 IP 守卫、自助订阅门户（含 Telegram 绑定与自助重置令牌），以及统一的活动审计与代理访问日志分析（支持风险筛选、连续订阅拉取折叠、出站占比统计与多维聚合反查）。
- **安全治理与自动运维**：内置 TOTP 2FA、全局会话撤销、管理审计日志、ACME 自动证书（HTTP-01 / DNS-01）、Argon2id + AES-256-GCM 加密定时备份（本地滚动 / Telegram / WebDAV）、Hub 资产校验缓存，以及 Telegram ChatOps Bot、Webhook 与 Bark 多渠道告警。

## 系统架构

```mermaid
flowchart LR
    Admin["管理员浏览器"] -->|HTTPS| Proxy["Caddy / 反向代理"]
    Client["代理客户端"] -->|HTTPS 订阅 / 门户| Proxy
    Proxy -->|HTTP / WSS| Hub["OrbisHub Hub<br/>API · SPA · SQLite · ACME"]

    Agent1["节点 A · OrbisHub Agent"] -.->|WSS 反向连接| Proxy
    Agent2["节点 B · OrbisHub Agent"] -.->|WSS 反向连接| Proxy

    Agent1 -->|进程监管 & 流量计量| K1["sing-box / Xray"]
    Agent2 -->|进程监管 & 流量计量| K2["sing-box / Xray"]

    Client ==>|代理流量直连| K1
    Client ==>|代理流量直连| K2
```

## 快速部署

### 1. 一键安装 Hub（Linux，免编译）

支持 **systemd + Caddy 裸机** 与 **Docker（GHCR 预构建镜像）** 双模式，512 MB 内存 VPS 即可运行。将 `hub.example.com` 替换为已解析到本机的域名：

```bash
curl -fsSL https://raw.githubusercontent.com/amilokane/OrbisHub/main/deploy/install.sh \
  | sudo bash -s -- hub.example.com
```

> [!TIP]
> 单机同时作为代理节点、需保留 `443` 端口给入站时，可指定自定义 HTTPS 端口：
> `curl -fsSL https://raw.githubusercontent.com/amilokane/OrbisHub/main/deploy/install.sh | sudo bash -s -- --mode systemd --https-port 8443 hub.example.com`

安装完成后保存终端输出的初始密码，登录控制台并在 **设置 → 通用** 填写 `hub_public_url`。

<details>
<summary>升级、卸载、镜像加速与手动 Docker Compose</summary>

```bash
# 原地升级（保留数据库、证书与配置）
curl -fsSL https://raw.githubusercontent.com/amilokane/OrbisHub/main/deploy/install.sh \
  | sudo bash -s -- --upgrade

# 卸载服务（保留数据目录 / 数据卷）
curl -fsSL https://raw.githubusercontent.com/amilokane/OrbisHub/main/deploy/install.sh \
  | sudo bash -s -- --uninstall

# 指定版本或使用 GitHub 加速代理
curl -fsSL https://raw.githubusercontent.com/amilokane/OrbisHub/main/deploy/install.sh \
  | sudo bash -s -- --mode systemd --version v1.9.8 --github-proxy https://ghproxy.example hub.example.com
```

**手动 Docker Compose 部署（配合已有反代）**：

```bash
git clone https://github.com/amilokane/OrbisHub.git && cd OrbisHub
read -rsp '初始管理员密码 (8-72字节): ' ORBISHUB_ADMIN_PASS; echo
export ORBISHUB_ADMIN_PASS
docker compose -f deploy/docker-compose.hub.yml up -d --build
```

</details>

### 2. 新建主机与安装节点 Agent

在控制台 **主机** 页面新建主机（支持空白创建、模板快照或克隆已有主机，并可配置首次上线自动安装内核与入站套装），随后按需签发**一次性安装码**（默认有效期 10 分钟）执行对应安装命令：

```bash
# 方式 A：Linux systemd 一键安装（零 Docker，推荐；含环境预检、阶段上报与失败自动回退）
curl -fsSLg 'https://hub.example.com/install/agent.sh' \
  | sudo bash -s -- --hub-url 'https://hub.example.com' --enroll-code '<ENROLL_CODE>' --event-token '<EVENT_TOKEN>' --asset-token '<DOWNLOAD_TOKEN>'
```

<details>
<summary>Docker Agent 安装方式（普通模式 / 端口跳跃托管模式 / 原始 docker run）</summary>

```bash
# 方式 B：普通 Docker 一键安装（无需 systemd 与 Compose）
curl -fsSLg 'https://hub.example.com/install/agent-docker.sh' \
  | sudo bash -s -- --plain --hub-url 'https://hub.example.com' --node-id '<NODE_ID>' --enroll-code '<ENROLL_CODE>' --event-token '<EVENT_TOKEN>'

# 方式 C：Docker + Hysteria2 端口跳跃（需要 systemd 与 Docker Compose v2）
curl -fsSLg 'https://hub.example.com/install/agent-docker.sh' \
  | sudo bash -s -- --managed --hub-url 'https://hub.example.com' --node-id '<NODE_ID>' --enroll-code '<ENROLL_CODE>' --event-token '<EVENT_TOKEN>' --asset-token '<DOWNLOAD_TOKEN>'

# 方式 D：原始 docker run（也可将 ORBISHUB_ENROLL_CODE 替换为长期 ORBISHUB_NODE_TOKEN）
docker run -d --name orbishub-agent-node-<NODE_ID> --restart unless-stopped \
  --network host --cap-add NET_RAW --cap-add NET_BIND_SERVICE \
  -e ORBISHUB_HOST_NETWORK=1 \
  -e ORBISHUB_HUB_URL=https://hub.example.com \
  -e ORBISHUB_ENROLL_CODE='<ENROLL_CODE>' \
  -e ORBISHUB_NODE_ID='<NODE_ID>' \
  -v orbishub-agent-node-<NODE_ID>-data:/agent-data \
  ghcr.io/amilokane/orbishub-agent:latest
```

</details>

> [!NOTE]
> - **Hub 资产校验缓存**：可在 **设置 → 系统更新** 预取并按官方 SHA-256 校验 `orbishub`、`singbox`、`xray`（`linux/amd64`、`linux/arm64`），受限网络节点安装 Agent 或部署内核时自动命中 Hub 缓存。
> - **排障日志**：systemd 查看 `journalctl -u orbishub-agent -n 80 --no-pager`；Docker 查看 `docker logs --tail 80 <container>`。
> - **主机告警免打扰**：创建、编辑主机或从主机菜单设置静音。Telegram 管理员可用 `/nodes` 查看 ID，`/mute 3 6h` 静音该主机的离线与恢复、延迟与丢包、DDNS 和解锁告警 6 小时，`/mute 3 all` 永久静音全部主机告警（含配额及到期提醒），`/unmute 3` 恢复通知。静音对 Telegram、Webhook 和 Bark 同时生效，不暂停探测或监控。

## 协议与内核支持

| 协议 / 传输 | `sing-box` | `Xray` | 说明 |
| --- | :---: | :---: | --- |
| **VLESS**（Reality / Vision / TLS） | ✅ | ✅ | 支持 TCP / WS / gRPC 与自动 SNI 优选 |
| **VMess / Trojan / Shadowsocks 2022** | ✅ | ✅ | 逐用户独立凭据与精准流量计量 |
| **Hysteria2 / TUIC / AnyTLS** | ✅ | — | Hysteria2 支持 Salamander 混淆与多端口跳跃 |
| **XHTTP** | — | ✅ | Xray 专属传输，sing-box 订阅自动跳过 |

> 内核建议：`sing-box >= 1.12`、`Xray >= v24.11`。内核升级自动执行预检与启动观察，失败自动回滚。

## 安全与运维

- **反向代理**：自定义反代需透传 WebSocket Upgrade，并在控制台配置 `hub_public_url`（支持子路径挂载）。启用 `ORBISHUB_TRUST_PROXY=true` 时请仅监听 `127.0.0.1:8080` 并配置 `ORBISHUB_TRUSTED_PROXIES`。
- **备份与升级**：升级建议顺序为 **导出备份 → 升级 Hub → 批量升级 Agent**；Compose 场景切勿执行 `docker compose down -v`。
- **凭据安全**：建议在 **设置 → 安全** 开启管理员 TOTP 2FA；`config.yaml`、`orbishub.db` 与导出备份均含敏感凭据，请限制文件权限为 `0600`。

<details>
<summary>环境变量参考（优先级：CLI 参数 &gt; 环境变量 &gt; config.yaml &gt; 默认值）</summary>

| 变量 | 用途 | 默认值 |
| --- | --- | --- |
| `ORBISHUB_DATA_DIR` | Hub / Agent 数据目录 | `./data` / `./agent-data` |
| `ORBISHUB_HOST` / `ORBISHUB_PORT` | Hub 监听地址与端口 | `0.0.0.0` / `8080` |
| `ORBISHUB_ADMIN_USER` / `ORBISHUB_ADMIN_PASS` | 初始管理员账号与密码（8–72 字节） | `admin` / 自动生成 |
| `ORBISHUB_JWT_SECRET` | JWT 密钥（至少 32 字符） | 首次自动写入 `config.yaml` |
| `ORBISHUB_TRUST_PROXY` | 是否信任反代转发头 | `false` |
| `ORBISHUB_TRUSTED_PROXIES` | 可信代理 IP/CIDR 白名单（逗号分隔） | 空 |
| `ORBISHUB_CORS_ORIGINS` | 跨域 Origin 白名单（逗号分隔） | 空（同源） |
| `ORBISHUB_HUB_URL` / `ORBISHUB_NODE_TOKEN` | Agent 连接地址与节点令牌 | Agent 必填 |
| `ORBISHUB_HEARTBEAT_INTERVAL` / `ORBISHUB_TRAFFIC_INTERVAL` | 心跳与流量上报间隔 | `10s` / `10s` |

</details>

## 本地开发

**环境要求**：`Go 1.27+`、`Node.js 24+`、`pnpm`

```bash
pnpm --dir web install --frozen-lockfile
pnpm --dir web build
CGO_ENABLED=0 go build -o bin/orbishub ./cmd/orbishub
```

前端热更新（Vite 自动代理到 `127.0.0.1:8080`）：`pnpm --dir web dev`

<details>
<summary>代码校验与测试命令</summary>

```bash
# Linux / macOS
pnpm --dir web check && pnpm --dir web check:locales
CGO_ENABLED=0 GOTOOLCHAIN=local gofmt -l cmd internal deploy web/embed.go
CGO_ENABLED=0 GOTOOLCHAIN=local go vet ./...
CGO_ENABLED=0 GOTOOLCHAIN=local go test -v ./...
```

```powershell
# Windows PowerShell
$env:CGO_ENABLED = '0'; $env:GOTOOLCHAIN = 'local'
gofmt -l cmd internal deploy web/embed.go
go vet ./...
go test -v ./...
go build -o bin/orbishub.exe ./cmd/orbishub
```

</details>
