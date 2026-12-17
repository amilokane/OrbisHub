# OrbisHub v1.4.3 全量更新计划

以 **v1.4.2** 为基线，18 项主任务和 8 项补充事项统一纳入 **v1.4.3**。Hub、Agent 和嵌入式控制台共用同一版本。

**2026-12-17 更新**　26 项涉及的源码、控制台及文档改动已合入当前工作目录，前端生产构建已通过。复选框表示对应条目的验收结果，未勾选条目的剩余检查见下表。带“补”的编号沿用审查记录。

## 本次验收记录

| 编号 | 已落地内容和本机结果 | 仍需执行的验收 |
| --- | --- | --- |
| 01、补05 | 按锁安装、生产构建、Biome 检查 147 个文件、中英文键一致性均通过，已生成 `web/dist/index.html`。Node 调用项目语言检测与请求代码，中文、英文、回退、记忆选择、旧令牌 401 和当前令牌 401 均符合预期。 | 发布构建中复查嵌入资源和登录跳转。 |
| 02、13、16 | SQLite 验证空组、成员计数、按组查询、批量活动记录及节点配置投影。策略组默认保留个人额度和重置日。IP 策略按批读取，同节点双内核复用授权数据。 | `TestPolicyGroupsCRUDAndApply`、表单确认与取消、并发下的端到端时延和锁占用。 |
| 03、补04 | 私聊发送者和个人数字 ID 双重校验，取消授权后复核。用户名区分大小写并保留内部空格。备份审计记录投递目标。 | `TestTelegramPrivateAdminAndExactName`、`TestTelegramBotCommands` 和 `TestEncryptedBackupAndScheduledDelivery`。 |
| 04、05、补08 | Node 使用 Argon2id 和 AES-256-GCM 对样本加解密，调用控制台预览与上传代码。通过旧版 v5 预览、Unicode 与旧请求头、明文拒收及 64 位数原文件上传检查。SQLite 另验证超出 JS 安全整数范围的策略组 ID 和删除关联。 | `TestBackupFileLimits`、`TestLegacyBackupAndPolicyGroupRoundTrip`、`TestBackupRoundTrip`、`TestBookBatchOnceAcrossRestore`，以及反向代理上传和真实文件恢复。 |
| 14、15 | 实际表单规则接受 667 个汉字、1,999 个汉字加一个 emoji，拒绝 2,001 个码点。路径模拟覆盖前缀切换、根路径、直连和代理剥离前缀。 | `TestBackupUnicodeAndMountChange`、`TestWebMountServesConsoleAndSubscription` 和浏览器实际恢复。 |
| 07、08、补07 | 统一主备选择、校验兼容性并保留用户授权过滤。SQLite 验证禁用后撤销规则、启用后重新生效。单出口沿用原行为，托管主备以 Agent 握手和在线状态判定可用性。 | `TestPortForwardRelayFailoverAndProbe`、`TestDetourRejectsUnavailableExit`，双内核实机监听与现有客户端切换。 |
| 09、补06 | 端口跳跃记录防火墙类型，兼容旧记录。拒绝或超时后间隔 5 秒、20 秒重试，仍失败时由心跳在 5 分钟后复查。内核及端口跳跃的同步结果在节点概览展示。 | `TestReconnectClearsStalePortHopping`、`TestPortHopValidationAndEngine`、`TestPortHopJournalFailureRestoresCommittedRules`、`TestHeartbeatRetriesFailedRevocation` 和 Linux 防火墙实测。 |
| 18 | SQLite 触发器令第 2 条入站写入失败，同节点全部回滚。移除触发器后重试成功，ID 和端口各自唯一。 | `TestCreateInboundsRollsBackWholeNode`、`TestFleetBlueprintFailureIsLocalToNode` 及在线节点下发次数。 |
| 06、17 | 依访问发生时间合并窗口内 IP，SQLite 验证批量读取和重复停用只写一次。新增分内核队列、丢弃量和旧 Agent 缺报提示。 | `TestConcurrentIPGuardAndUnsuspend`、`TestAccessLogOverflowMetrics`、双内核并发及断线补报。 |
| 10、补03 | 耗尽审计随记账事务提交，定时任务处理到期和解除停用。启动、UTC 零点和恢复后补检重置。SQLite 验证耗尽记录插入和相同到期时间的重复扫描去重。 | `TestBookTrafficBatchAggregationAndCrossingOnce`、`TestMonthEndAndNewAccountReset`、`TestDelayedBatchAcrossMonthlyReset` 和并发重启场景。 |
| 11 | Agent 正常退出前采样，等采集和定时写入结束后再持久化余量。 | `TestFinalPollBeforeOutboxFlush`、`TestClientShutdownPersistsUnsentTraffic`、`TestTrafficOutboxReplaysAfterRestart` 及真实内核 SIGTERM、升级和确认丢失测试。 |
| 12 | 实际 TanStack Query 分页逻辑在新增 5 条并刷新后返回 105 个连续且唯一的 ID，覆盖 51 至 55。模拟筛选响应逆序、历史页暂停轮询和窗口聚焦设置通过。 | `TestAccessLogCursorSkipsAggregateAndDashboardAlerts` 和浏览器窗口切换、异常恢复。 |
| 补01、补02 | 默认版本、README 徽章和示例统一为 1.4.3，已核对安装脚本参数、CI 产物命名和升级说明。 | 本机二进制、Agent 上报版本、发布标签及产物校验。 |

**性能样本**　同一份内存 SQLite 数据包含 2,000 名用户、20,000 条订阅日志，目标组 20 人。每种查询预热 5 次、计时 40 次。原全量用户及订阅统计查询 P95 为 8.138 ms，组内查询为 0.047 ms。查询计划分别命中 `idx_users_policy_group`、`idx_sub_pull_user_time` 和 `idx_sub_pull_time`。数据范围为本机 Node SQLite 单条 SQL，HTTP 请求和生产负载仍需单独测量。

**备份边界**　48、50、64 MiB 样本加密后分别为 67,109,032、69,905,232、89,478,652 字节，预览及解密比对通过。64 MiB 明文通过，明文超 64 MiB 一字节和外层超 86 MiB 一字节均被预览拒绝。Node 样本进程峰值约 840 MiB。Hub 和反向代理内存峰值待实测。

**后端环境**　本机缺少 `go` 与 `gofmt`，按项目要求设置了 `CGO_ENABLED=0` 和 `GOTOOLCHAIN=local`。原生格式检查、vet、Go 测试及二进制构建均在命令查找时中止。独立的 WebAssembly 格式检查覆盖 240 个 Go 文件，修改文件的语法、导入和本地调用抽查通过。所有 Go 用例均待在已安装 Go 1.27 或更高版本的环境执行。Linux 双内核、混合版本、回退和发布核验仍待完成。

## 更新范围

| 范围 | 任务 | 验收条件 |
| --- | --- | --- |
| 一　恢复构建和基础操作 | 01、02、13、补05 | 干净环境可构建，策略组能查看和应用，旧请求不会清除新会话 |
| 二　管理权限和备份恢复 | 03、04、05、14、15、补04、补08 | 管理指令按身份授权，新旧备份可在隔离环境完成往返验证 |
| 三　节点配置和中转 | 07、08、09、18、补06、补07 | 入口、转发、订阅及实际监听一致，断线或配置失败可恢复 |
| 四　计量和用户状态 | 06、10、11、补03 | 离线补报、重启、月度重置和配额处理通过受控测试 |
| 五　日志和性能 | 12、16、17 | 分页连续，日志丢弃可见，关键查询有同条件优化前后数据 |
| 六　统一发布 | 补01、补02、全量回归 | 核对版本和产物，完成混合版本联调及回退演练 |

## 一　构建、策略组和登录状态

- [x] **01　修复前端构建及格式检查**

  按锁定依赖的类型声明将语言检测器调用改为两个参数，清理包装函数的多余形参，修正 `HostNetworkTab.tsx`、`TelegramSettingsTab.tsx` 和 `UserLogsTab.tsx` 的格式。用锁文件重装后执行格式、语言包及正式构建检查，验证中文、英文、无匹配语言回退和刷新后的已选语言。[语言检测](../web/src/i18n.ts) · [CI 工作流](../.github/workflows/ci.yml)

- [ ] **02　恢复策略组列表及用户表单**

  为联表查询中每个策略组字段加上 `pg.` 前缀，保留单表和备份查询使用的列定义。补测 `GET /api/policy-groups` 在空库、空组、多个组和多成员下均返回 200，成员数准确，用户表单可以选择策略组。扩展 `TestPolicyGroupsCRUDAndApply`。[查询](../internal/db/policy_groups.go) · [接口测试](../internal/hub/phase234_test.go)

- [ ] **13　明确同步策略组的覆盖范围**

  依赖 02。确认框展示组名、成员数、拟覆盖的流量额度和重置日。默认只同步策略，勾选后提交 `include_quota: true`。验证取消操作零写入、空组禁用、默认保留个人额度和重置日、勾选后同步两项。成功后按接口返回值展示实际更新人数并刷新用户列表。[策略组界面](../web/src/features/users/PolicyGroupsTab.tsx) · [应用接口](../internal/hub/policy_groups.go)

- [x] **补05　避免延迟到达的 401 清除新令牌**

  响应返回时比较请求使用的令牌与当前令牌，只有仍对应当前会话的 401 才清理登录状态。模拟撤销其他会话后先收到新令牌、再收到旧请求的 401，当前页面应继续可用。当前令牌失效时仍正常跳转登录。[请求封装](../web/src/api.ts) · [安全设置](../web/src/features/settings/SecuritySettingsTab.tsx)

## 二　Telegram 权限和备份恢复

- [ ] **03　区分通知接收方与管理指令发送者**

  增加管理员 Telegram 用户 ID 配置，读取发送者身份及会话类型。管理指令默认仅允许已授权账号私聊执行，回复发回授权会话。旧配置只有群组 ID 时，群组继续接收通知，控制台提示补配管理员。配置更新后重新校验待处理指令的权限。

  备份只投递到显式选择的目标，Telegram 文件投递要求配置加密口令。旧计划缺少口令时显示该目标失败原因，其他已配置目标分别记录结果。记录操作者、目标、操作和结果，隐藏令牌及口令。通过模拟 Telegram 更新入口验证普通成员、缺少身份、已撤权和已授权四种情况，检查实际写库与文件投递次数。[指令处理](../internal/hub/tg_bot.go) · [配置模型](../internal/model/telegram.go) · [控制台](../web/src/features/settings/TelegramSettingsTab.tsx)

- [ ] **补04　按完整用户名准确执行 Telegram 操作**

  解析命令后完整的用户名参数，按数据库的大小写规则精确匹配，写入前复核用户身份。用 `Alice`、`alice` 和带空格用户名验证查询和重置，只有指定账户发生变化，找不到时返回明确提示。[命令参数](../internal/hub/tg_bot.go) · [用户表](../internal/db/schema.sql)

- [ ] **04　统一加密前后文件的大小限制**

  保留原始 JSON 的 64 MiB 上限。按 AES-GCM 标签、Base64 和外层 JSON 计算允许的最大文件大小，当前格式采用 86 MiB。导出时校验最终文件，前端预览和 Hub 读取请求时执行相同的文件上限，解密后再校验 64 MiB。无 `Content-Length` 时同样限制实际读取量。验证大文件时记录内存峰值及反向代理上传限制。[备份接口](../internal/hub/backup.go) · [加密格式](../internal/crypto/backup_crypto.go) · [文件预览](../web/src/features/settings/BackupSettingsTab.tsx)

- [ ] **05　支持中文及其他 Unicode 备份口令**

  新控制台将口令按 UTF-8 编码并用 Base64 放入专用请求头，Hub 解码后沿用现有密钥派生规则。更新 CORS 允许头并兼容旧版 `X-Backup-Passphrase`。新控制台通过设置响应确认 Hub 支持新请求头，旧 Hub 仅使用其支持的口令传输方式。编码错误、请求头冲突或对端无法支持时明确报错，防止用户要求加密却收到明文。验证手动导出、定时备份与浏览器恢复互通。[前端 API](../web/src/api.ts) · [CORS](../internal/hub/server.go) · [备份接口](../internal/hub/backup.go)

- [ ] **14　统一公告长度校验**

  前端表单、输入计数、设置 API 及备份恢复统一按 Unicode 码点计算，最多 2,000 个。处理浏览器 `maxLength` 对部分 emoji 计为两个 UTF-16 单元的差异。验证 667 个汉字、2,000 个混合码点可保存并恢复，2,001 个会在前后端得到一致提示。[通用设置](../web/src/features/settings/GeneralSettingsTab.tsx) · [设置接口](../internal/hub/nodes.go) · [恢复校验](../internal/hub/backup.go)

- [ ] **15　恢复后正确切换控制台路径**

  恢复成功响应在 `status` 和 `counts` 之外返回生效的 `hub_public_url`。明文和加密恢复都复用 `followPublicMount`，先判断跳转再刷新查询。验证从 `/admin/` 切换到 `/panel/`、回到根路径、直连管理地址以及反向代理剥离前缀的情况，保持当前访问来源，后续 API 请求成功。[恢复页面](../web/src/features/settings/BackupSettingsTab.tsx) · [前端路径](../web/src/appPath.ts) · [Hub 挂载](../internal/hub/web_mount.go)

- [ ] **补08　完成备份恢复边界测试**

  在独立测试库执行下表，组合覆盖手动下载、本地定时快照、模拟 WebDAV 和 Telegram 投递。扩展现有 [备份往返测试](../internal/hub/backup_test.go)、[加密和定时投递测试](../internal/hub/phase234_test.go) 及 [挂载路径测试](../internal/hub/web_mount_test.go)。

| 输入 | 验收结果 |
| --- | --- |
| 旧版 `nodahub-backup`、当前明文及旧版加密文件 | 能恢复配置、策略组、64 位 ID、流量计数和已确认批次序号 |
| 48、50、64 MiB 的合法 JSON 加密后上传 | 文件均能通过预览并恢复。48 MiB 用例覆盖原来刚超过 64 MiB 的边界 |
| 明文超 64 MiB 一字节、加密外层超限、损坏文件或错误口令 | 返回可区分的错误，原数据库、节点连接和访问路径保持有效 |
| 中文、emoji、ASCII 口令，旧客户端与新 Hub | 正确口令可恢复，错误口令失败。选择加密时实际下载文件为加密格式 |
| 加密恢复同时修改挂载路径 | 浏览器落在生效路径，用户列表和设置可重新加载 |

## 三　中转、节点同步和批量部署

- [ ] **08　禁用入站时撤销关联端口转发**

  运行规则查询同时检查入口入站和中转启用状态，端口占用校验与运行配置使用一致规则。覆盖禁用、重新启用和删除，检查双内核预览、实际监听与订阅输出。若禁用期间端口被占用，重新启用应报告冲突。[规则查询](../internal/db/relays.go) · [配置渲染](../internal/hub/inbounds.go)

- [ ] **07　统一四层转发的主备出口选择**

  在 08 的入口过滤基础上，让 `port_forward` 的运行配置、探测和订阅使用同一有效出口。订阅仍按用户授权生成个人凭据。保存时校验主备协议、传输、TLS / Reality 及认证参数能否兼容已下载配置。旧规则存在不兼容备选时标明原因并跳过该备选，保留可用主出口。主备都不可用时停止发布失效条目并展示状态。[出口选择和探测](../internal/hub/relays.go) · [Hub 订阅入口](../internal/hub/sub.go) · [订阅渲染](../internal/sub/sub.go)

- [ ] **补07　验证真正的主备接管和恢复**

  扩展 `TestPortForwardRelayFailoverAndProbe`，配置真实的主备引用。依次模拟主用正常、主用离线、备用接管、主用恢复、全部不可用，逐步比对运行目标、实际探测目标、订阅参数和已有客户端连接结果。另测权限受限用户、禁用出口及不兼容备选，复核其他中转模式。[现有测试](../internal/hub/phase234_test.go) · [中转边界测试](../internal/hub/relay_safety_test.go)

- [ ] **09　重连后清除失效的端口跳跃规则**

  对支持调优且管理过端口跳跃的节点，同步成功读取的空规则集，区分读取失败和确实为空。检查 ACK 类型及 `OK`，失败后有限退避重试并绑定当前节点会话。验证离线删除最后一条规则、重连、调优服务重启、ACK 失败后重试。核对持久化规则和 Linux 实际防火墙状态，仅清理 OrbisHub 管理的规则。[重连](../internal/hub/ws.go) · [同步](../internal/hub/tuning.go) · [调优服务](../internal/tuning/engine.go)

- [ ] **18　一个节点的一次蓝图部署使用一个事务**

  先完成端口分配、证书及内核校验，保留按策略跳过的项目。对该节点所有计划写入的入站统一提交，提交成功后再同步内核和端口跳跃规则。模拟第 2 条写入失败，验证该节点新增数为零、无同步下发、其他节点已提交结果有效。重试后检查入站数量和端口唯一性。[蓝图部署](../internal/hub/blueprints.go) · [入站存储](../internal/db/inbounds.go) · [回归测试](../internal/hub/fleet_blueprints_test.go)

- [ ] **补06　让自动同步失败在控制台可见**

  复用已有配置哈希和同步状态，分别展示内核配置与端口跳跃的最近尝试时间、结果、脱敏原因和重试状态。验证离线、超时、Agent 拒绝和恢复成功。旧连接迟到的响应不能覆盖新会话状态，重试成功后清除过期错误。[自动校正](../internal/hub/config_reconcile.go) · [内核预览](../internal/hub/inbounds.go) · [节点概览](../web/src/features/hosts/HostOverviewTab.tsx)

## 四　计量、配额和在线 IP

- [ ] **06　按访问发生时间统计在线 IP**

  使用 `OccurredAt` 更新最近访问时间，按 Hub 当前时间淘汰五分钟窗口外的记录。乱序事件取较新时间，未来时间限制到接收时刻，缺失时间兼容旧 Agent。历史日志仍可查询。验证限制为 1 时，十分钟前的 IP A 与当前 IP B 一起补报不会误封，窗口内两个有效 IP 能按策略告警或临时停用。[日志接收](../internal/hub/user_logs.go) · [在线 IP 处理](../internal/hub/ip_guard.go)

- [ ] **10　防止重复处理同一次配额耗尽**

  流量入账事务仅在跨越额度时写入耗尽记录，提交成功后按节点和内核合并踢出与同步操作。定时扫描只处理到期和解除临时停用。重启时依据已存状态校正运行配置，保留失败后的补偿机会。模拟同一批次重送、定时扫描并发、Hub 重启和恢复后再次耗尽。每次真正跨越额度只生成一条耗尽记录，每个目标只执行一次成功的停用操作。[流量处理](../internal/hub/traffic.go) · [调度](../internal/hub/scheduler.go) · [入账](../internal/db/traffic.go)

- [ ] **补03　月度重置对齐 UTC 日期边界**

  启动时和恢复后的维护周期补检，随后在 UTC 每日零点按现有重置日规则执行，失败后一分钟重试。沿用月末折算、关闭重置和已入账新周期流量的处理。模拟无新上报、2 月及闰年、31 日、重启跨日、延迟批次和刚创建账户，确认到期用户及节点能恢复且只重置一次。[重置算法](../internal/db/traffic_reset.go) · [调度测试](../internal/hub/scheduler_test.go)

- [ ] **11　保证 Agent 正常退出时结算已采集流量**

  先用可控采集器复现最后一次落盘后仍有增量写入的时序。退出时停止接收新任务，在内核仍可读时完成末次采样，等待采集退出，再将剩余计数写入本地队列，最后关闭数据库。设置有界等待，未获确认的批次留给下一次连接重发。

  覆盖 SIGTERM、自动升级、断网重启和提交后确认丢失。以已知增量核对 Hub 已记账和 Agent 待确认数据，重放后每一批只计一次，待确认队列清空。对磁盘写入失败验证错误可见。[进程入口](../cmd/orbishub/main.go) · [Agent 生命周期](../internal/agent/agent.go) · [内核监管](../internal/agent/supervisor.go) · [持久化队列](../internal/agent/outbox.go)

## 五　访问日志和性能

- [ ] **12　修复访问日志分页断层**

  用统一的游标分页状态管理 `before_id`。浏览历史页时保留完整快照并提示新增记录，刷新时从头更新已加载范围。加载 100 至 1 后新增 101 至 105，刷新并加载完整范围，核对 105 个 ID 各出现一次，重点检查 51 至 55。再测切换筛选条件、请求乱序和窗口重新聚焦。[访问日志界面](../web/src/features/users/UserLogsTab.tsx)

- [ ] **16　降低用户查询和全局写锁开销**

  策略组更新只读取组内成员，IP 处理批量读取所需策略，定时告警只查配额与到期字段，配置生成复用同轮有效用户数据。保留用户管理页的订阅统计。检查已有 `idx_users_policy_group`、`idx_sub_pull_user_time` 和 `idx_sub_pull_time` 的实际命中情况，用查询计划决定索引调整。[已有索引](../internal/db/db.go) · [用户查询](../internal/db/users.go) · [配置授权](../internal/db/inbounds.go) · [定时告警](../internal/hub/notifications.go)

- [ ] **17　减少在线 IP 锁内工作并暴露日志丢弃量**

  在 06 的时间语义下，按用户和来源 IP 合并同批记录，每个用户清理一次，按需排序。Agent 给每个内核记录待发送聚合项和超限丢弃量，通过可选心跳字段上报。旧 Agent 缺少字段时显示数据不可用。用空队列注入 501 个不同聚合键验证当前 500 项边界，另测同键重复命中、双内核并发和重连。[采集](../internal/agent/access_log.go) · [心跳](../internal/protocol/protocol.go) · [IP 统计](../internal/hub/ip_guard.go)

### 性能验收方法

建议用同一台机器、同一份数据库副本、相同并发度，在优化前后分别预热并重复采样，记录 P95（95% 的请求可在此时间内完成）。记录数据规模和实际结果，避免用单次耗时判断改进。

| 场景 | 比较指标 | 验收依据 |
| --- | --- | --- |
| 固定组内人数，增加组外用户及订阅日志 | SQL 查询计划、读取行数、锁持有时间、P95 耗时 | 更新前后的成员查询按组过滤，后台路径移除无关的订阅统计 |
| 固定用户数，增加同批重复访问记录 | 策略查询次数、锁内清理次数、P95 耗时 | 查询按批执行，清理次数随涉及用户数变化，在线 IP 结果正确 |
| 同一节点生成双内核配置 | 用户读取次数、峰值内存、生成耗时 | 同轮复用有效数据，授权结果和两种内核配置符合预期 |
| 超过访问日志缓冲上限再恢复正常 | 缓冲占用、丢弃计数、恢复耗时 | 超限可见，缓冲有界，后续日志可继续上报 |

## 六　统一验收与发布

- [ ] **补01　更新 README 版本徽章。** [默认版本](../internal/version/version.go) 已从 `1.4.2` 递增一次至 `1.4.3`。重新编译后核对 [README](../README.md) 徽章、设置页和 Agent 上报版本。
- [ ] **补02　更新 README 安装示例。** 指定版本示例使用 `v1.4.3`，核对 [安装脚本](../deploy/install.sh) 的参数、发布标签及二进制下载名。补充 Telegram 管理员配置、备份大小及恢复路径变化的升级说明。

### 构建与回归命令

在仓库根目录使用 PowerShell，按顺序执行。使用本机已安装且满足 [go.mod](../go.mod) 的 Go 版本。确认 `web/dist/index.html` 已生成再进入 Go 检查，格式检查应无输出，所有命令应成功。

~~~powershell
pnpm --dir web install --frozen-lockfile
pnpm --dir web check
pnpm --dir web check:locales
pnpm --dir web build

$env:CGO_ENABLED = '0'
$env:GOTOOLCHAIN = 'local'
gofmt -l cmd internal deploy web/embed.go
go vet ./...
go test -v ./...
go build -o bin/orbishub.exe ./cmd/orbishub
~~~

### 发布前检查

1. **复核任务。** 上述 26 个复选框均有验收结果，新增文案中英文齐全。检查测试输出中的跳过项。Linux 测试机配置 `ORBISHUB_TEST_SINGBOX` 和 `ORBISHUB_TEST_XRAY` 指向实际内核，运行 [真实内核计量测试](../internal/agent/kernel_integration_test.go) 和 [重启重放测试](../internal/agent/metering_integration_test.go)，记录内核版本。
2. **验证兼容。** 用全新库和 1.4.2 数据库副本分别启动。验证新 Hub 搭配旧 Agent、双端新版和回退组合的握手、心跳、指令、流量确认。验证设置局部更新、版本只读、节点令牌重置及订阅路径。回退组合若无法互通，记录需要成对回退的版本。
3. **核对产物。** 发布前验证 Windows 单二进制、Linux amd64 / arm64 试构建和控制台资源嵌入。发布标签 `v1.4.3` 触发 CI 后、部署前核对注入版本、正式二进制、SHA256 校验文件及 Hub / Agent 镜像。[发布流程](../.github/workflows/ci.yml)

### 升级顺序和回退

1. **保留恢复点。** 升级前保留旧二进制或镜像摘要、配置、证书、Agent 数据目录和队列，并创建包含已提交 WAL 数据的一致性 SQLite 快照。在隔离环境核验快照及加密配置备份可读。当前 JSON 恢复会清空部分流量和日志历史，完整回退以一致性快照为准。[备份表范围](../internal/db/backup.go)
2. **升级验证。** 先升级 Hub，验证登录、策略组、备份和旧 Agent 上报。选取覆盖 sing-box 与 Xray 的少量节点升级，完成一次断线重连、主备切换、规则清空和流量补报后再扩展到其他节点。
3. **出现异常时停止扩大范围。** 若出现错误授权、备份恢复失败、重复计费、误封或配置持续不同步，保留现场数据库及待确认队列。优先回退受影响组件。若旧程序与当前数据不兼容，先暂停写入，对齐快照后的变更与流量确认序号，再恢复匹配的程序、配置和数据库。重新核对登录、节点连接、订阅、计量及未确认批次。
