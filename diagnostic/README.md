# New API 本地诊断版

这是我们自己的 New API 诊断分支：在本地对照网关两侧的请求与流式响应，定位参数转换、首字延迟和断流。操作和升级看本页；Claude 的项目职责与维护边界见 [CLAUDE.md](CLAUDE.md)。

本仓库是官方 New API 的 GitHub 官方 fork：`upstream` 指向官方仓库，`diagnostic` 分支在官方发布标签上保存我们的诊断改动；当前基线是官方标签 `v1.0.0-rc.52`（提交 `04dfcbb7128982d78b63a2ecb15f6d20c7305f44`；`VERSION` 为空，不能单独证明版本）。仓库根目录就是官方源码，不再有 `source/` 子目录。[compose.yaml](../compose.yaml) 是本地运行配置，不属于上游源码。当前本地运行镜像和 Compose 默认标签都是 `newapi-diagnostic:v1.0.0-rc.52`。完整采集版已在本地运行；验收范围见下文，未部署到香港生产。

## 增加了什么

以 Root 管理员在浏览器登录，在「系统设置 → 运营设置」找 `Upstream SSE Capture`。选择已授权的渠道和 1–40 分钟窗口；同一进程一次只采一个渠道，新会话会替换旧会话。到期或手动停止后，不再继续保存正文，不等于取消正在转发的请求。按请求 ID、渠道 ID 和尝试序号关联，不把同一个请求的重试当成同一次出站。

| 段 | 采集点 | 文件 |
| --- | --- | --- |
| 客户端 → 网关 | 网关保存的入站请求体；勾选请求头开关后另存含鉴权头的入站请求头 | `.inbound.body`、`.inbound.headers.json` |
| 网关 → 上游 | 转换后出站请求可重读的请求体；勾选请求头开关后另存含鉴权头的出站请求头；不是网络抓包 | `.outbound.body`、`.outbound.headers.json` |
| 上游 → 网关 | 网关从上游 `text/event-stream` 响应体实际读取的字节，协议转换前 | `.sse` |
| 网关 → 客户端 | 网关响应写入器接受的正文，协议转换后；不证明客户端收到 | `.downstream` |

同一记录的 `.json` 保存状态和计时，`session.json` 保存会话信息。流式请求以进入上游 SSE 扫描器、命中目标渠道且会话仍有效为前提保存四段文件；已发往上游但返回非 SSE 响应（例如 4xx/5xx 报错、非流式 JSON）或传输失败的请求，会生成 `.http.json` 记录，按同样开关保存入站/出站请求头与请求体，并在收到上游响应时另存 `.response.body`。在发往上游前就被网关本地拦截的请求不会生成出站采集记录。请求体和请求头默认都不保存；只有在明确授权后才分别勾选请求体开关或请求头开关（含鉴权头）。若状态是 `unsupported`、`unavailable`、`stopped` 或 `failed`，不能解释成空请求体或空请求头。响应正文即使在请求体开关关闭时也可能被保存。

勾选逐包采集后，会话目录还会保存 `upstream.pcap` 和 `upstream.tls.keys`。PCAP 只抓目标对端的 TCP，最多 4,096 个包、每包最多 4,096 字节；密钥文件由网关 TLS 客户端在采集期间新建立连接时写入，格式为标准 NSS key log。要读 HTTPS 正文，先在 Wireshark 的 TLS 首选项加载 `.tls.keys` 再打开对应 `.pcap`；没有 Wireshark 时不需要下载 PCAP，直接看 `.capture.jsonl`、SSE 原文或逐事件时间线即可。开始逐包采集时网关会关闭空闲上游连接，让下一条请求重新握手；会话开始前已建立或期间复用的连接没有这次握手的密钥，PCAP 里也不会有对应握手。PCAP 可能包含同一对端的其他流量；密钥能解密该会话中该对端的 TLS 流量，属于敏感数据，只留在本地，不写文档、Git 或外发材料。

每条记录还能下载一份 `.capture.jsonl`：文件按行保存 JSON，直接读取 TLS 之后的应用层明文，不需要 Wireshark 或 PCAP。行类型如下：

- `record`：请求 ID、渠道、尝试序号、状态和全部计时。
- `inbound_headers` / `outbound_headers`：勾选请求头开关后保存请求方法、URL、Host 和全部请求头（含鉴权头）；未开启或没有保存时 `state=unavailable`。
- `inbound_body` / `outbound_body`：`content` 是原样请求体；未开启或没有保存时 `state=unavailable`。
- `response_body`：非 SSE 或上游报错响应（4xx/5xx、非流式 JSON）时保存的上游原始响应正文。
- `upstream_event` / `downstream_event`：`seq`、`offset_us`（相对出站开始）、`kind`（`data`、`control` 或 `partial`）和 `content` 原始事件。
- `state=raw`：只有原始流、没有事件索引；`capture_gap`、`read_failed` 或 `index_failed`：导出时发现记录不完整。

连接、DNS、TLS 和上下行计时都在 `record.timings` 中。该文件与请求头、请求体、SSE 原文一样可能含鉴权凭据、客户提示词、密钥或敏感输出，按本地敏感数据保存，不写文档、Git 或外发材料。

采集管理只允许已登录的 Root 会话和专用请求头，拒绝用访问令牌代替登录会话。开启请求头采集时文件会包含鉴权头，请求体和响应也可能含客户提示词、内嵌密钥或敏感输出。仅在授权渠道和窗口内采集；不要把原文、登录 Cookie、密钥、渠道凭据或数据卷写进文档、Git 或外发材料。浏览器预览每段最多 512 KiB，预览末尾不一定是采集末尾。

## 怎么判读时间线

每次尝试的时间线按累计毫秒从小到大排列。有网关入口计时的记录从「进入网关」算起；缺少入口基准的旧记录从「开始出站」算起，不补造缺失节点。按同一次尝试读：

1. **进网关**：网关入口 → 路由就绪 → 开始出站，判断发给上游前花了多久。
2. **发请求**：开始出站 → 请求写出 → 收到上游响应头。DNS、TCP、TLS 是诊断分项，不要再加到累计时间上。
3. **收流并转发**：分别看上游首事件、首段可见正文，以及下游首次、末次写入。收和发可以交错；首次下行可能只是事件或心跳，不等于首段正文。
4. **结束**：分开看上游扫描结束、网关末次下行写入和处理器退出。末次写入可能早于上游扫描退出；它也不等于客户端收完。

有入口基准时，页面已把「出站 → X」换算为从网关入口累计的时间，不用手动相加。相同毫秒值不代表精确的先后顺序。「各阶段耗时」单独列出 DNS、TCP、TLS 和「写出 → 响应头」等区间差值，不要与累计时间重复相加。

- `gateway_to_route_ready_ms`、`gateway_to_outbound_ms` 和可用时的 `gateway_to_handler_end_ms` 从网关路由中间件入口算起，不包含客户端到网关之前的耗时。
- 出站计时以网关开始跟踪当次上游请求为零点。先看连接是否复用、DNS/TCP/TLS、请求写完、响应头，再看首个被扫描器识别的 SSE 数据和首个受支持协议的可见文本；心跳、思考或工具事件不等于可见正文。字段缺失表示没有观察到，不是零。收到响应头也不等于已收到正文。
- `outbound_to_scanner_end_ms` 是上游扫描结束；`outbound_to_stream_end_ms` 是网关流处理收尾计时。`downstream_first_write_ms`、`downstream_last_write_ms` 从出站起算，指网关写入器观测点，不是客户端首字或收到末字的时刻。定位送达问题仍需对照客户端或代理证据。
- 先看 `state`、`stop_reason`、`failure`、流结束原因和下游写入/落盘状态，再比较文件；`completed` 不是客户端送达证明。`NEWAPI_DIAG_CHANNEL_ID` 可单独按渠道打印 `OUTBOUND_TIMING`；它不是开启文件采集的开关。

## 自定义倍率与渠道优先级覆盖

除出站 SSE 采集外，本分支还提供三项细粒度计费与路由覆盖能力（均仅限 Root 管理员配置，普通管理员和用户自助接口无法读取或修改）：

- **分组 × 模型倍率覆盖**（`group_ratio_setting.group_model_ratio`）：在「系统设置 → 计费设置 → 分组设置 → 特殊倍率规则」中为单个分组配置指定模型或 `*` 通配符倍率；同层内精确模型名优先于通配符。
- **用户 × 分组 × 模型倍率覆盖**（`users.setting.group_model_ratios`，兼容旧字段 `users.setting.model_ratios`）：通过 Root 专用接口 `PUT /api/user/:id/model_ratios` 配置，入口在「用户管理 → 操作 → **专属倍率与渠道** → **专属模型倍率**」标签页。按具体分组或全部分组（`*`）覆盖用户模型倍率，按 5 级优先级生效：`用户 × 分组 × 模型 > 用户 × * × 模型 > 分组 × 模型 > 分组对分组 > 分组基础倍率`（计费支持 `0` 倍率免费模型）。非 Root 及用户自助/登录接口会自动脱敏剥离该字段；已登录用户的最终生效倍率同步展示到 `/pricing`（注：上游模型详情页 `model-details.tsx` 对 `0` 倍率仍显示为 `1x`，未改动上游展示逻辑）。
- **用户 × 分组 × 模型渠道优先级覆盖**（`users.setting.channel_priorities`）：通过 Root 专用接口 `PUT /api/user/:id/channel_priorities` 配置（可选模型/渠道列表由 Root 专用接口 `GET /api/option/group_models` 提供），入口在同一弹窗的「**专属渠道优先级**」标签页。支持有序渠道 ID 列表、严格模式（仅使用列表内渠道，不回退其他渠道）与回退模式（列表渠道均不可用时回退同组其他渠道）。内存缓存与数据库查询两条选路路径行为一致，支持重试时跳过已尝试渠道、覆盖 `auto` 分组内对应具体分组的渠道亲和性，并拒绝将 `auto` 直接作为规则分组键。

## 本地运行与隔离验证

当前验收范围（2026-12-13）：

- **当前运行镜像（`newapi-diagnostic:v1.0.0-rc.52-ratio`，保留旧备份 `newapi-diagnostic:v1.0.0-rc.52`）**：已在本地容器重新编译并切换运行（`127.0.0.1:13001`，`/api/status` 返回 200）；已实测用户专属模型倍率（多用户/多模型隔离）与用户专属渠道优先级（数据库直查模式按序选路），并通过编译容器 1:1 全量后端/前端 CI（含新增回归单测）。
- **SSE 采集验收（`newapi-diagnostic:v1.0.0-rc.52`，2026-12-12）**：已实测同协议 `/v1/messages` 与跨协议 `/v1/chat/completions` → `/v1/messages` 流式请求，核对入站/出站请求头（含鉴权头）、请求体、上下游 SSE 及可读 `.capture.jsonl` 导出。PCAP 解密尚未在当前版本复验。
- **历史功能验收**：时间线页面、TLS 密钥、可读 JSONL 和四段归档在先前本地构建上核对过；旧镜像标签已在清理时删除，当前版本未逐项复验。

以下四段归档验收来自历史构建：

- **隔离模拟流式 Chat Completions**：入站正文、出站正文、上游 SSE、下行 SSE 均与各自对照逐字节一致，下行含终止事件与 `[DONE]`。
- **本地实例实际 Messages 流式请求**：登录后核对四个查看入口、四段文件落盘与上下游 `message_stop`，并看到网关入口和下行写入计时。未与真实客户端接收字节对照，不代表香港 BLB 或生产环境已验收。

Compose 只绑定宿主机 `127.0.0.1:13001`，使用本地诊断镜像；可用 `NEWAPI_DIAG_IMAGE` 指向同一份已核对的新镜像。`data` 卷挂载 `/data`（应用数据），`captures` 卷挂载 `/sse-captures`（采集）。重建容器时保留原卷才保留历史文件；不会恢复正在运行的采集会话。不要删卷或把旧数据卷直接交给候选镜像做升级验证。源码支持 `NEWAPI_DIAG_CAPTURE_DIR`，但当前 Compose 没有传入；如要改路径，须同时传入环境变量并把持久卷挂到新路径。定期检查卷空间，采集时限不是历史文件保留期或容量上限；任何清理先确认备份和范围。

获得验证授权后，先静态核对链接、配置及改动；再在隔离端口、新卷和本地模拟 SSE 上游上，用无敏感内容的合成请求验证：关闭请求体时只有两段响应，开启后用可重读请求验证四段和转换差异；核对尝试序号、首个 SSE 与首段可见文本、停止与缺失字段；下载 `.capture.jsonl`，核对 `record`、请求体、逐事件行、`offset_us` 和缺失状态。另查非 Root／令牌不能读采集、非目标渠道不落盘、非 SSE 不生成四段记录，以及重建容器保留历史档但不恢复会话。模拟通过不等于生产或真实上游通过；真实上游调用与部署另需授权。

## 推到自己的 GitHub

当前远程：

- `origin`：公开官方 fork `https://github.com/Thanatos-Z/newapi-diagnostic.git`（fork 自 `QuantumNous/new-api`）
- `upstream`：官方仓库 `https://github.com/QuantumNous/new-api.git`

`diagnostic` 已推送并跟踪 `origin/diagnostic`，仓库默认分支保持 `main`。以后官方更新仍在 `diagnostic` 上合并，完成后推送 `git push origin diagnostic`；`upstream` 保持官方地址，不向官方仓库推送。

## 检查上游更新

官方发布以 tag 为准。可以打开 [QuantumNous/new-api](https://github.com/QuantumNous/new-api) 点 `Watch` → `Custom` → 勾选 `Releases`；也可以在本地检查：

```sh
git fetch upstream --tags
git tag --sort=-v:refname | head -5
```

`git fetch` 只更新本地的远程记录，不改工作区。看到比当前基线更新的 tag 后，先预览官方改动：

```sh
git log --oneline v1.0.0-rc.52..v1.0.0-rc.53
git diff --stat v1.0.0-rc.52..v1.0.0-rc.53
```

确认后再按下一节把新 tag 合并到 `diagnostic`。日常跟随发布 tag，不直接把 `upstream/main` 覆盖到工作区。

## 上游升级怎么合并

本仓库直接在官方源码上维护诊断分支，不再维护脱离 Git 的 `source/` 快照。当前基线是官方 `v1.0.0-rc.52`，提交 `04dfcbb7128982d78b63a2ecb15f6d20c7305f44`。诊断改动与上游源码的差异，应以 `git diff upstream/main...diagnostic` 或对应发布标签为准。

1. 先确认工作区干净，执行 `git fetch upstream --tags`，取得官方新标签和提交。不要把官方源码直接覆盖到当前分支。
2. 切到 `diagnostic`，合并目标发布标签，例如 `git merge v1.0.0-rc.53`。冲突优先保留上游鉴权、请求生命周期和流处理修复，再补回诊断钩子；不要用旧文件全量覆盖新上游。
3. 逐项复核诊断补丁清单：
   - 管理、权限与路由：`controller/outbound_capture.go`、`controller/relay.go`、`router/api-router.go`、`router/relay-router.go`。
   - 采集与流处理：`relay/common/outbound_capture.go`、`relay/common/outbound_events.go`、`relay/common/outbound_timing.go`、`relay/common/outbound_export.go`、`relay/common/outbound_tcp_linux.go`、`relay/common/outbound_tcp_other.go`、`relay/channel/api_request.go`、`relay/helper/common.go`、`relay/helper/stream_scanner.go`。
   - 上游连接与 TLS 密钥：`service/http_client.go`、`relay/common/outbound_keylog.go`。
   - 自定义倍率与渠道优先级（后端）：`relaykit/dto/user_settings.go`、`setting/ratio_setting/group_ratio.go`、`setting/ratio_setting/matching_test.go`、`model/channel_cache.go`、`model/ability.go`、`service/channel_select.go`、`service/channel_select_auto_groups_test.go`、`service/quota.go`、`service/task_billing.go`、`relay/helper/price.go`、`controller/option.go`、`controller/pricing.go`、`controller/user.go`、`router/api-router.go`、`middleware/access_token_routes.go`。
   - 构建与前端：`Dockerfile` 的 `tcpdump` 安装、`web/src/features/system-settings/types.ts`、`web/src/features/system-settings/operations/`（`outbound-capture-section.tsx`、`section-registry.tsx`）、`web/src/features/system-settings/billing/`（`index.tsx`、`section-registry.tsx`）、`web/src/features/system-settings/models/`（含 `group-model-ratio-editor.tsx` 与分组倍率表单/单测）、`web/src/features/users/`（含 `api.ts`、`types.ts`、`index.tsx`、`components/data-table-row-actions.tsx`、`components/dialogs/user-overrides-dialog.tsx`、`components/user-model-ratios-section.tsx`、`components/user-channel-priorities-section.tsx`、`components/__tests__/user-overrides.test.tsx`）、`web/src/features/pricing/`、`web/src/i18n/locales/` 的对应译文。
4. 合并后的第一步是按 [编译容器使用说明](BUILD_CONTAINER.md) 在容器内验证后端/前端构建与单测，然后重建镜像并记录新标签，例如：
   ```sh
   docker build -t newapi-diagnostic:v1.0.0-rc.53 .
   ```
   然后在隔离端口、新卷和本地模拟 SSE 上游上验证四段归档、时间线、JSONL 导出、密钥文件和停止/缺失状态；真实上游调用与部署另需授权。
5. 切换前保留旧镜像、Compose 与可恢复的数据备份。若有数据迁移，回退可能需要恢复兼容备份，不能只换回镜像；验证、切换、生产部署各自按授权执行。

官方 `README.md`、`AGENTS.md`、`CLAUDE.md`、许可证和署名保持上游原样；诊断使用说明只维护在本目录。
