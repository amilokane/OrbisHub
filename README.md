<div align="center">

<h1>OrbisHub</h1>

<p><strong>轻量、单二进制、控制面与数据面分离的自托管代理节点与订阅管理平台</strong></p>

<p>
  <a href="internal/version/version.go"><img src="https://img.shields.io/badge/version-1.7.2-2563eb?style=flat-square" alt="Version" /></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27+-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go" /></a>
  <a href="web/package.json"><img src="https://img.shields.io/badge/React_19-TypeScript-3178C6?style=flat-square&logo=react&logoColor=white" alt="Frontend" /></a>
  <a href="internal/db"><img src="https://img.shields.io/badge/SQLite-WAL-003B57?style=flat-square&logo=sqlite&logoColor=white" alt="SQLite" /></a>
  <a href=".github/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/amilokane/OrbisHub/ci.yml?branch=main&style=flat-square&label=CI" alt="CI" /></a>
</p>

<p>
  <a href="#核心特性">核心特性</a> •
  <a href="#系统架构">系统架构</a> •
  <a href="#快速部署">快速部署</a> •
  <a href="#协议支持">协议支持</a> •
  <a href="#安全与运维">安全与运维</a> •
  <a href="#本地开发">本地开发</a>
</p>

</div>

---

**OrbisHub** 将 **Hub 控制面**（内嵌 React 控制台、管理 API、ACME 与 SQLite）与 **Node Agent** 整合在单个静态二进制中。Agent 通过 WebSocket 主动反向连接 Hub，节点侧无需暴露管理端口；所有用户代理流量直连节点，不经由 Hub 中转。

## 核心特性

- **双内核与机群编排**：统一管理 `sing-box` 与 `Xray` 双内核，支持入站套装一键部署、Reality SNI 自动优选、Hysteria2 UDP 端口跳跃、L4 端口转发与中继高可用备选出口，以及多节点并发升级/同步/重启/探测。
- **全链路观测与解锁探测**：实时监控在线状态、CPU/内存/磁盘、吞吐速率、多目标 TCP 延迟、ICMP 回程路由，以及节点直连/落地出口 IP 质量、AI/流媒体定时解锁巡检与降级告警。
- **精细分流与家宽 DDNS**：支持出站 IP 策略、自定义 DNS、域名屏蔽、多组解锁分流、一键注册 Cloudflare WARP，以及家宽动态公网 IP 自动 DDNS（Cloudflare / AliDNS / DNSPod / Porkbun / deSEC）。
- **多端订阅与风控计量**：原生渲染 Mihomo / sing-box / Egern / Surge / Loon / URI / Base64 订阅（支持自动地区分组与五端实时模板预览），内置策略预设组、并发 IP 守卫、自助订阅门户（7 天流量图/公告/自助重置链接）、内核 gRPC 逐用户流量计量与月度自动重置。
- **安全治理与自动运维**：内置 TOTP 两步验证、管理员全局会话撤销、可筛选导出的管理审计日志、ACME 自动证书（HTTP-01 / DNS-01）、Argon2id + AES-256-GCM 加密定时备份（本地滚动 / Telegram / WebDAV），以及 Telegram 交互式 Bot（ChatOps）、Webhook 与 Bark 多渠道告警。

## 系统架构

```mermaid
flowchart LR
    Admin["管理员浏览器"] -->|HTTPS| Proxy["Caddy / 反向代理"]
    Client["代理客户端"] -->|HTTPS 订阅| Proxy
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

支持 **零 Docker 裸机（systemd + Caddy）** 与 **Docker（GHCR 预构建镜像）** 双模式，512 MB 内存 VPS 即可运行。将 `hub.example.com` 替换为已解析到本机的域名：

```bash
curl -fsSL https://raw.githubusercontent.com/amilokane/OrbisHub/main/deploy/install.sh \
  | sudo bash -s -- hub.example.com
```

> [!TIP]
> 单机同时作为代理节点、需要把 `443` 端口留给入站时，可指定自定义 HTTPS 端口：
> `curl -fsSL https://raw.githubusercontent.com/amilokane/OrbisHub/main/deploy/install.sh | sudo bash -s -- --mode systemd --https-port 8443 hub.example.com`

安装完成后保存终端输出的初始密码，登录控制台并在 **设置 → 通用** 填写 `hub_public_url`。

<details>
<summary>升级、卸载、镜像加速与手动 Docker Compose</summary>

```bash
# 原地升级（保留数据库、证书与配置）
curl -fsSL https://raw.githubusercontent.com/amilokane/OrbisHub/main/deploy/install.sh \
  | sudo bash -s -- --upgrade

# 卸载服务（保留数据目录/数据卷）
curl -fsSL https://raw.githubusercontent.com/amilokane/OrbisHub/main/deploy/install.sh \
  | sudo bash -s -- --uninstall

# 指定版本或使用 GitHub 加速代理
curl -fsSL https://raw.githubusercontent.com/amilokane/OrbisHub/main/deploy/install.sh \
  | sudo bash -s -- --mode systemd --version v1.4.3 --github-proxy https://ghproxy.example hub.example.com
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

在控制台的 **主机** 页面新建主机：

- **快速创建**：仅填写主机名称即可保存并进入部署（节点地址可留空，待上线后通过「公网地址检测」逐项采用 IPv4/IPv6 或手动补全）。支持标准节点、中转节点、家宽落地、**仅监控**用途，提交携带 `Idempotency-Key` 防止双击/重试重复建机。
- **从模板或已有主机创建**：预览模板快照（源主机删除后仍可用）与目标差异，校验 `source_revision` 并在目标主机重新生成独立节点身份与入站凭据。
- **首次上线自动初始化**：支持仅安装 Agent、自动安装 `sing-box`/`Xray`/双内核、自动应用入站套装或主机模板；计划持久化在 Hub 端，刷新页面、断线重连或 Hub 重启后可继续核验与重试。

启用主机后在部署弹窗按需签发**一次性安装码**（默认有效期 10 分钟，消费后握手窗 15 分钟；兼容长期 Token 置于高级/手动模式）：

```bash
# 方式 A：Linux systemd 一键安装（零 Docker，推荐；含环境检查、阶段上报、60s 就绪核验与失败回退）
curl -fsSLg 'https://hub.example.com/install/agent.sh' \
  | sudo bash -s -- --hub-url 'https://hub.example.com' --enroll-code '<ENROLL_CODE>' --event-token '<EVENT_TOKEN>' --asset-token '<DOWNLOAD_TOKEN>'
```

```bash
# 方式 B · 普通 Docker 一键安装（无需 systemd 与 Compose，保留并复用数据卷）
curl -fsSLg 'https://hub.example.com/install/agent-docker.sh' \
  | sudo bash -s -- --plain --hub-url 'https://hub.example.com' --node-id '<NODE_ID>' --enroll-code '<ENROLL_CODE>' --event-token '<EVENT_TOKEN>'
```

```bash
# 方式 C · Docker + Hysteria2 端口跳跃（需要 systemd 和 Docker Compose v2）
curl -fsSLg 'https://hub.example.com/install/agent-docker.sh' \
  | sudo bash -s -- --managed --hub-url 'https://hub.example.com' --node-id '<NODE_ID>' --enroll-code '<ENROLL_CODE>' --event-token '<EVENT_TOKEN>' --asset-token '<DOWNLOAD_TOKEN>'
```

```bash
# 方式 D · 原始 docker run（高级/兼容模式；也可将 ORBISHUB_ENROLL_CODE 替换为长期 ORBISHUB_NODE_TOKEN）
docker run -d --name orbishub-agent-node-<NODE_ID> --restart unless-stopped \
  --network host --cap-add NET_RAW --cap-add NET_BIND_SERVICE \
  -e ORBISHUB_HOST_NETWORK=1 \
  -e ORBISHUB_HUB_URL=https://hub.example.com \
  -e ORBISHUB_ENROLL_CODE='<ENROLL_CODE>' \
  -e ORBISHUB_NODE_ID='<NODE_ID>' \
  -v orbishub-agent-node-<NODE_ID>-data:/agent-data \
  ghcr.io/amilokane/orbishub-agent:latest
```

> [!NOTE]
> - **受限网络 Hub 资产缓存**：可在 **设置 → 系统更新 → Hub 资产校验缓存** 预取并按官方 SHA-256 校验 `orbishub`、`singbox`、`xray`（`linux/amd64`、`linux/arm64`）。无法直连 GitHub 的 VPS 安装 Agent 或部署内核时将自动优先命中 Hub 已校验缓存；Docker 镜像仍从容器镜像仓库拉取。
> - **同机重装与身份保护**：Agent 注册阶段写入独立候选文件 `agent-identity.candidate.json`，仅在收到 Hub 匹配本次启动标识的 `hello_confirmed` 回执后原子晋升为 `agent-identity.json`，并在首次心跳后写入就绪信号。晋升前失败或过期安装码不会覆盖已确认身份，重装失败自动回退服务与配置；排障可查看 `journalctl -u orbishub-agent -n 80 --no-pager`（systemd）或 `docker logs --tail 80 <container>` / `docker compose logs --tail 80 agent`。

### 3. 托管节点部署、发布门禁与升级回退

- **新建节点与入站套装**：在 **节点管理 → 托管节点** 或 **主机详情 → 入站** 新建单条节点或部署入站套装。系统统一执行协议/传输/安全/内核版本兼容矩阵校验、端口（区分 TCP/UDP 共存、转发保留端口与跳跃范围）预检、证书有效期/私钥/SNI 核验以及连接地址（域名/IPv4/裸 IPv6）规范化。主机缺少目标内核时支持自动补装，离线主机支持显式排队待上线后执行；单条与套装提交均支持 `Idempotency-Key` 幂等重放与逐项失败重试。
- **运行态发布门禁与故障隔离**：所有新建或变更的启用入站默认处于「待发布」，必须经目标内核实际启动、配置哈希 ACK 匹配且后续心跳确认运行后才进入公开订阅、门户与分享 URI。当新入站导致整份内核配置被拒绝时，Hub 自动隔离失败项并立即重推其余健康线路与授权，保障既有用户连接与流量不受影响；用户撤权即时生效。

**从 v1.6.9 升级到 v1.7.2**：

1. 在控制台导出 JSON 备份，并确认数据目录已自动生成升级前快照（`*.before-upgrade-*.sqlite`）。
2. **先升级 Hub**（数据库自动由 Schema 20 迁移至 Schema 22，存量入站会重新核验运行配置后恢复公开）。
3. **再分批升级 Agent**（控制台系统更新 / 机群任务或重新执行安装器；支持旧版 Agent 兼容接入）。
4. **回退步骤**：停止新 Hub，恢复升级前的二进制与 `*.before-upgrade-*.sqlite` 快照后再启动旧 Hub；对升级期间已轮换过身份的节点重新签发安装码或执行重连即可恢复。

<details>
<summary>v1.6.8 及更早节点迁移与常规主机管理说明</summary>

从 v1.6.9 起，主机详情包含 **概览、入站、内核、网络**。Linux Agent 通过心跳上报默认 TCP 拥塞算法。主机列表和详情顶部显示只读标签，离线或缺少采样时隐藏。管理员在 VPS 上维护拥塞算法、队列和缓冲区。使用宿主机网络的 Docker 容器需设置 `ORBISHUB_HOST_NETWORK=1` 才会上报算法。

- **概览 → 延迟质量 → ⋯ → 节点间测速**　选择接收节点和载荷上限，点击「开始测速」才会发送真实流量。两台 Linux 节点需有不同的同协议族公网地址，接收端的临时 TCP 高端口须可达。可重新打开弹窗查看进度或取消任务。协议开销和重传另计。
- **入站 → Hysteria2**　填写跳跃端口范围和间隔。主机规则同步状态适用于同一主机的全部跳跃规则，失败原因和重试时间见概览。端口跳跃需要宿主机服务和 `nftables` 或 `iptables`。systemd 安装器会同时安装非特权 Agent 和宿主机服务，后者还负责托管升级。

**从 v1.6.8 升级时，先升级 Hub，再在节点上运行新版安装器。** 已有 `/etc/orbishub-agent.env` 的 systemd 节点运行以下命令，复用 Hub 地址、节点身份和数据目录。通过旧面板的托管升级路径替换二进制后，仍需执行一次该命令，完成服务名、Socket 和升级触发器交接。迁移备份位于 `/var/lib/orbishub-host/install.*`。

```bash
curl -fsSL https://hub.example.com/install/agent.sh | sudo bash
```

普通 Docker 节点使用原数据卷、节点身份和 Hub 地址更新镜像。已挂载旧 Socket 的容器或独立安装的宿主机服务，先在宿主机运行以下命令。

```bash
curl -fsSL https://hub.example.com/install/agent.sh | sudo bash -s -- --host-only
stat -c %g /run/orbishub-host/control.sock
```

将原容器的旧挂载替换为 `/run/orbishub-host:/run/orbishub-host:ro`，用上方输出的数字设置 `ORBISHUB_HOST_GID`，移除旧的 `ORBISHUB_TUNING_GID`，沿用原 Compose 项目和数据卷重建容器。独立服务使用自定义访问组时，可通过 `/install/host.sh` 的 `--bin` 和 `--group` 指定新版 Linux 可执行文件和原访问组。

</details>

## 协议支持

| 协议 / 传输 | `sing-box` | `Xray` | 说明 |
| --- | :---: | :---: | --- |
| **VLESS**（Reality / Vision / TLS） | ✅ | ✅ | 支持 TCP / WS / gRPC 与自动 SNI 优选 |
| **VMess / Trojan / Shadowsocks 2022** | ✅ | ✅ | 逐用户独立凭据与精准流量计量 |
| **Hysteria2 / TUIC / AnyTLS** | ✅ | — | Hysteria2 支持 Salamander 混淆与多端口跳跃 |
| **XHTTP** | — | ✅ | Xray 专属传输，sing-box 订阅自动跳过 |

> 内核建议：`sing-box >= 1.12`、`Xray >= v24.11`。内核升级自动执行预检与启动观察，失败自动回滚。

## 安全与运维

### v1.4.3 升级说明

- 升级前保留一致的 SQLite 快照、配置与证书。JSON 备份适合迁移配置，导入时会清理部分流量明细和历史日志。先升级 Hub，再升级 Agent。新版 Agent 上报访问日志队列和丢弃量，旧版节点在控制台显示数据不可用。
- 在 Telegram 设置中填写管理员个人数字 ID，多个 ID 用逗号分隔。机器人仅处理已授权用户的私聊指令。原通知 Chat ID 继续用于通知和已勾选的 Telegram 备份。机器人备份遵循已选投递目标，向 Telegram 投递文件需要设置加密口令。
- 原始备份 JSON 最大 64 MiB，加密文件最大 86 MiB。使用反向代理时请检查上传限制并转发备份口令请求头。新版控制台支持中文口令，恢复后按生效的管理路径跳转。
- 四层转发的主备出口须使用兼容的客户端协议、传输、认证和 TLS 参数。单出口沿用原有行为，管理连接断开时仍可转发。配置主备后，托管出口须完成 Agent 握手并保持在线。升级后请在中转页检查已跳过的备用出口和接管状态。月度重置按 UTC 零点执行。

### 日常运维

- **反向代理**：自定义反代需转发 WebSocket Upgrade，并在控制台配置 `hub_public_url`（支持子路径部署）。启用 `ORBISHUB_TRUST_PROXY=true` 时请仅监听 `127.0.0.1:8080` 并配置 `ORBISHUB_TRUSTED_PROXIES`。
- **备份与升级**：升级建议顺序为 **导出 JSON 备份 → 升级 Hub → 批量升级 Agent**；切勿对 Compose 运行 `docker compose down -v`。新版备份格式 `orbishub-backup` 向下兼容历史 `nodahub-backup` 文件。
- **凭据安全**：请在 **设置 → 安全** 开启管理员 TOTP 2FA；`config.yaml`、`orbishub.db` 与导出备份均含敏感凭据，务必限制权限为 `0600`。

<details>
<summary>环境变量参考（优先级：CLI 参数 &gt; 环境变量 &gt; config.yaml &gt; 默认值）</summary>

> 兼容提示：未设置 `ORBISHUB_*` 时会自动回退读取旧版 `NODAHUB_*` 环境变量。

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
go build -o bin/orbishub ./cmd/orbishub
```

前端热更新（Vite 自动代理到 `127.0.0.1:8080`）：`pnpm --dir web dev`

<details>
<summary>校验与测试命令（Linux / macOS &amp; Windows PowerShell）</summary>

```bash
# Linux / macOS
pnpm --dir web check && pnpm --dir web check:locales
CGO_ENABLED=0 GOTOOLCHAIN=local gofmt -l cmd internal deploy
CGO_ENABLED=0 GOTOOLCHAIN=local go vet ./...
CGO_ENABLED=0 GOTOOLCHAIN=local go test -v ./...
```

```powershell
# Windows PowerShell
$env:CGO_ENABLED = '0'; $env:GOTOOLCHAIN = 'local'
gofmt -l cmd internal deploy
go vet ./...
go test -v ./...
go build -o bin/orbishub.exe ./cmd/orbishub
```

</details>
