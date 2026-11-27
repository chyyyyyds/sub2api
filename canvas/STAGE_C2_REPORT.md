# Sub2API KOKO Video — Stage C2 实施与验证报告

本次在现有 Sub2API 中连续完成视频 Provider、持久任务、计费、下载、V5 Vue、管理员账号与初始化、标准使用记录集成。版本固定 **6.6.6**，没有修改 New API 项目，没有提交或推送 GitHub。

用户确认 **1 美元 = 1 人民币**，因此本次新关联视频模型初始美元基价为 **$8/个**。原有正式价格优先复用，原用户分组倍率不变。正式创建总开关和新分组创建开关均默认关闭；未发送任何真实 KOKO `POST /videos`。

## 1. Go Provider 与授权

- KOKO 是原 OpenAI APIKey Account 的显式 `koko_video` 能力，凭据由原账号管理保存；Base URL 为完整 HTTPS `/openapi/v1`。KOKO 能力与聊天、图片等能力独占，避免同账号被普通网关错误调度。
- 实现只读模型、账号、创建、查询；用户只见本地 `vtsk_…` 编号，不见上游凭据、上游任务 ID、请求密文或签名地址。
- `POST /v1/videos`、`GET /v1/videos`、`GET /v1/videos/{id}`、`GET/HEAD /v1/videos/{id}/content` 共用原用户、API Key、分组和白名单认证。只有明确 KOKO 模型和本地编号进入新分支；原 Grok Video、Seedance Ark 路由保持原分支。
- Key 余额耗尽或过期后只读历史仍可访问；禁用 Key、无效身份、IP 限制及跨用户/Key 访问继续拒绝。JWT 历史仅限本人，可查看已撤销 Key 的原任务元信息。
- 入参/响应 DTO 含中文字段说明和路由 Swagger 注释，独立规范见 [OpenAPI](../backend/docs/koko-video.openapi.yaml)。

## 2. 本次实时能力

真实调用范围仅 `GET /models` 与 `GET /account`。账号返回 active、155 points；下列为本轮只读快照，实时状态以管理员刷新结果为准：

| 模型 | 秒数 | 分辨率 | 上游预计积分 | 图 / 音频上限 | 提示词限制 |
|---|---|---|---|---|---|
| minimax-h3-933 | 15 | 1K | 20 | 9 / 不支持 | 10000 |
| oo-sd25-1080p | 30 | 1080p | 40 | 9 / 3 | 8000 |
| mm-h3-768-stable | 15、30 | 768p | 20、40 | 9 / 3 | 12000 |
| pp-sd25-stable | 30 | 720p、1080p | 65 | 10 / 不支持 | 0，按上游不限处理 |
| dp-sd20 | 5、15 | 720p | 25、25 | 9 / 不支持 | 8000 |

上述五个模型本次均启用且不维护，`oo-sd25-1080p` 已与 C1 时的维护状态不同。均返回比例 `9:16 / 1:1 / 3:4 / 4:3 / 16:9`。

实时响应仍缺少可靠的生成模式、参考图必需规则和成片绝对到期合同。实现不按旧插件猜测；缺字段时禁止创建，管理员可逐模型保存有来源依据的合同以补全缺失项，实时字段优先。参考音频只按 supported 字段开放。上游积分独立保存，绝不换算成美元消费。

## 3. PostgreSQL 与六张表

沿用原 Ent、SQL 仓储、迁移执行器，新增：

| 表 | 用途 |
|---|---|
| video_provider_models | 实时目录、能力快照、上游身份证据 |
| video_tasks | 原归属、请求密文、状态、上游绑定、租约与价格快照 |
| video_financial_reservations | 钱包或原订阅资金预留与唯一终态 |
| video_quota_reservations | Key、窗口、订阅、平台及账号预留 / 已结账本 |
| video_billing_events | 稳定幂等的捕获、释放和缓存恢复事件 |
| video_task_events | 追加状态记录与管理员核对依据 |

迁移 `248` 建表及索引、归属复合外键、不变量和终态保护；`249` 添加默认 false 的组开关及原账号绑定保护；`250` 向现有 `usage_logs` 添加 nullable 视频关联、价格快照、媒体类型和按任务唯一索引。旧使用记录不回填；无破坏性 down。首次测试发布应用过的 248/249 CRLF 指纹由现有严格兼容白名单接受，工作区 SQL 已统一为 LF；仅接受这两份 SQL 的精确已知换行版本，不改数据库历史指纹、不放宽任意内容改动。新增迁移设置 5 秒锁等待，锁不可用时失败退出。

Ent 与 Wire 已在甲骨文受控 Go 容器真实生成并同步回工作区。

## 4. Worker 与恢复

- 请求事务只冻结并保存本地任务；后台每 5 秒扫描，PostgreSQL `SKIP LOCKED` 与 lease epoch 防止多实例重复认领、旧响应覆盖。
- HTTP 操作总生命周期 60 秒，短于 90 秒租约；生成总时长没有一小时失败阈值。模拟时钟验证超过两小时仍可核对。
- 首次提交前若能证明尚未发送收费请求，预检失败可安全释放；已经尝试发送则按不确定受理处理。首次租约可提交一次；超时、无 ID、语义不明 401/403/429/500 等保留冻结并进入待核对，不换账号、不无限重发收费 POST。已有上游 ID 时只读原任务。
- 原账号禁用只阻止新建，不阻止原任务查询。仍有在途任务或可下载历史时禁止删除或替换原凭据。当前采用保守绑定保护，尚未提供在途同身份凭据轮换。
- 按上游身份使用既有 Redis 的原子一秒预算，跨账号、Worker、下载取址及管理员刷新共享；Redis 故障不放行上游请求。资金和任务真相保存在 PostgreSQL，不依赖 Redis TTL。
- 结算事件失败后保留原事件，5 分钟重试；20 次进入财务 REVIEW。管理员恢复接口只恢复原事件或核对已有原上游任务。

## 5. 价格、冻结、额度与退款

- 原 Group 定价优先，再读原 Channel；请求、渠道映射、上游模型计价源按原配置解析，不使用 LiteLLM、上游 points 或默认猜价。参数档支持时长、分辨率和已核实模式的组合标签。
- SQL NUMERIC 与 decimal 字符串计算基价 × 原生效分组倍率；账户统计倍率也保存快照。锁内重读配置与身份，防止并发改价或改组污染原任务。
- T1 同事务写任务、价格快照、钱包冻结或原订阅预留，以及 Key 总量/5h/1d/7d、订阅、user×platform 和账号额度预留。
- 成功同事务捕获原冻结、累计原额度、写 dedup 和唯一标准 UsageLog、终结财务及追加审计；不再次扣钱包。
- 失败只释放原预留一次，不写最终消费日志。待核对、生成中与账务处理中仍显示 HELD，不伪装为消费。
- 冻结提交后立即失效共享余额/额度和认证快照缓存，持久 CACHE_HOLD 事件负责故障补偿，避免等待上游查询时读取冻结前余额。
- 平台视频已结部分使用持久 CONSUMED 账本叠加原旧业务统计，避免原 dirty flusher 的绝对值写回覆盖视频额度。原聊天/图片的窗口计算常量保持原语义。

## 6. 下载与有效期

每次下载重新用原账号查询原任务取得 URL，再流式中继；不保存完整 MP4，不自动写 IndexedDB/R2。支持 HEAD、Range、If-Range、200/206/416。

仅允许已核实 HTTPS 主机族，逐跳检查重定向和公网地址，直接连接已校验 IP，阻断私网、元数据、Tailscale 及 DNS 重绑定；最多 5 跳。每一跳新建无鉴权请求，不转发 Bearer、Cookie、Referer。保留内容响应头白名单并拒绝 JSON/HTML 伪视频。

只相信上游明确的绝对文件期限；缺失时显示“视频由上游临时保存，具体到期时间暂未提供，请及时下载”。到期禁止下载；取址或 CDN 错误不会触发新视频生成或收费。Mock 使用 32 字节内存协议夹具验证下载语义，该夹具不代表真实可播放成片。

## 7. V5 视频与后台管理

V5 Vue 动态展示模型时长、比例、分辨率、模式及支持的参考素材；正式报价和能力满足前按钮禁用。任务中心持久历史来自服务器，支持分页、筛选、详情、原 Key 下载、冻结/结算/退款/待核对与未知期限。没有虚假进度百分比。浏览器刷新、关闭、换 Key 不改变原任务归属。仅持久化极小幂等恢复标记，密钥驻留内存。

旧 React Canvas 视频源码保留且不启用；原聊天与图片工作台继续使用原实现，构建时同时保留现有 Canvas 资源。

管理员账号管理中的专用 KOKO 入口支持：安全新增/编辑凭据、上游状态/积分、实时启用/维护/停用目录、绑定组、只读连通性、合同补全和任务财务审计；现有 Channel 定价面板继续编辑视频按次与参数价。

“一键初始化”在原 Group/Channel/Account 架构中以事务锁幂等补齐关联，已有配置复用，维护或停用模型不开放；多个现有候选组时要求明确选择而不随机改绑。新增组状态 disabled、创建开关 false。重复初始化保留管理员改价和原倍率。

## 8. 标准使用记录

成功捕获写原 `usage_logs`，包含用户与平台 Key、Group/Channel/Account、请求和上游模型、`media_type=video`、`billing_mode=video`、`video_count=1`、秒数/分辨率、价格快照、分组倍率、实际费用、本地任务关联和创建到完成耗时。

管理员沿用计费模式“视频”筛选和原费用展示，并可从记录打开任务财务详情；用户沿用自己的使用记录查看视频费用。管理员详情展示预留、实际结算、退款及事件状态；用户价格快照不含账号统计成本。失败或未终结冻结仅在任务和财务审计中查看。

## 9. 自动化与实际 Mock 验证

- 前端全量：392 文件、3213 用例通过。随后管理员任务链接修复新增 3 个角色/旧记录回归，并对受影响视频组件及使用表测试：3 文件、41 用例通过；最终前端类型检查、i18n 检查和生产构建通过。
- Go：受影响 service、repository、handler、middleware、routes 五个包的 KOKO/Video/Grok/Seedance/Image/Chat 相关回归。最终日志与退出码见证据文件。
- 隔离 PostgreSQL：11 个主场景连续运行两轮，覆盖 20 并发幂等、两小时任务、成功捕获、退款、越权、租约围栏、unknown、目录变化、初始化默认关闭与保留改价、迁移重放、资金事务故障恢复、Key/账号/平台/订阅额度及旧 flusher 交错。
- 另验证迁移 LF/CRLF 精确指纹兼容、任意内容修改拒绝；该检查随隔离测试连续运行两轮。
- 重跑曾发现两个故障测试使用固定上游 ID，与上轮夹具碰撞；已改为唯一 ID 并隔离历史未完夹具。第一次较低内存编译也曾 OOM，最终以受控 GC 和内存限制完成。失败尝试没有计作通过。
- 真实 Go HTTP + 隔离 PG/Redis：两次初始化关联相同；成功任务 $8 CAPTURED、失败任务 $8 RELEASED；该测试用户余额 100→92、冻结 0，仅一条标准 UsageLog。已禁用的原 Account 仍完成核对。HEAD/GET/Range/307、跨 Key 404、JWT 本人历史和重复查询不增扣费均通过。
- 冻结缓存专项：预置旧余额缓存，创建任务冻结全部 $8 后立即拒绝聊天请求（403）；随后视频失败完整退回 $8，冻结归零，标准 UsageLog 为 0。
- 额外浏览器恢复用户：通过 UI 创建后关闭浏览器；双 Worker 重启时任务为 RUNNING，恢复后 COMPLETED/CAPTURED、submit_attempts=1、lease_epoch=2、UsageLog=1、余额 20→12、冻结 0。再次刷新仍恢复，文件期限显示未知。
- 独立 Chrome 使用与发布相同的静态构建产物，业务 API 真实访问甲骨文隔离 Go/PG 服务；静态文件就地读取以避免 SSH 大文件加载超时，没有伪造 API 返回。390/768/1280/1920 宽度无横向溢出或页面脚本错误。仅关闭本次创建的测试浏览器上下文。

Mock 专用代码只编入 `kokomock` 标签镜像，拒绝真实域名/真实凭据；正式构建不包含 Mock transport。所有容器和构建均在甲骨文完成，未使用本地 Docker。

## 10. 真实与 Mock 边界

真实已验证的部分：只读账号/目录、安全 ARM64 构建及本报告部署证据。没有真实收费视频任务，没有真实生成、真实积分扣/退账单或真实成片播放结论。

Mock 已验证的部分：完整后台 API、数据库、Worker、资金、标准使用记录、Vue UI 和下载协议。Mock 假账号和假任务使用独立数据库 `koko_mock_ui`，不写入站点实际用户或消费历史。

## 11. 部署与迁移状态

首次发布因环境变量数组顺序保护检查触发自动回滚，旧镜像恢复健康；核对后确认变量值、数据卷和网络完全一致，后续改为比较有效配置值。三条新增加法迁移已保留，没有删除任何数据。最终发布状态如下。

- 站点：https://sub2api.chyyds.com；实际容器 `sub2api-v11-prod-app`。
- 已发布 ARM64 镜像 `sub2api-v11-prod:koko-c2-release-v666`，版本 **6.6.6**，健康 healthy，公网健康 HTTP 200。
- 镜像 ID：`sha256:e9034f1fee1ed2ea08d4cb1434c982a25794153a5f726e48ae0c248bf2e63d50`；实际运行二进制与发布文件摘要一致：`a0c6fbe1411a5db9faefe693b3bfa186867c64d74af75cdb7053637ee1f3d331`。
- 248、249、250 均已应用，迁移记录共 301 条；原 298 条历史指纹不变，两份新迁移的已知换行差异按精确兼容规则接受。未执行删表、回填旧消费或破坏性降级。
- 登录、聊天、图片、视频、账号、分组、渠道、管理员/用户使用记录和 Canvas 共 10 个路由冒烟通过，**445 个 JS/CSS 资源逐项摘要一致**。
- 仅替换 app 镜像；有效环境变量、数据卷、网络不变，其他容器未重启。
- 真实只读配置已完成：**Account #13 → Group #7 → Channel #10**；上游 active、155 points，5 个启用模型均配置 `billing_mode=video`、每个 $8。
- 新分组状态 **disabled**、倍率 1、视频创建开关 **false**，全局创建开关 **false**。两次初始化相同，原分组倍率不变。
- 最终实际库：用户 29；账号 12→13；原使用记录仍为 193；真实视频任务 **0**，KOKO 标准消费日志 **0**。Mock 用户和任务位于隔离库。


## 12. 创建开关与剩余开放条件

正式新建保持关闭：模型模式/必需素材合同尚未核实，且没有真实收费测试授权。售价已按用户确认配置为每个模型初始 $8/个，既有倍率不变。只有补齐真实模型合同并按用户授权完成小额真实生成与账单核验后，才可开启总开关与组开关。未要求额外阶段验收。

## 13. 回滚

甲骨文备份目录 `/home/ubuntu/sub2api-koko-c2/rollback` 保存原镜像归档、原 Compose、私有容器配置、迁移校验和及数据库自定义格式备份（含部署前新备份）。回滚镜像 `sub2api-v11-prod:koko-c2-rollback-20261028`。

应用回滚仅将 `/home/ubuntu/sub2api-v11-prod/compose.yaml` 的 app 镜像恢复为备份版本，并执行 `docker compose -f /home/ubuntu/sub2api-v11-prod/compose.yaml up -d --no-deps app`，核验健康。新表、新字段和新增历史保留，不执行删表或破坏性降级。数据库备份只用于明确的灾难恢复，不覆盖运行中的新业务记录。

## 14. 实际界面与文件清单

以下截图均来自运行中的真实界面，前两张为现有站点的真实账号与配置，后两张为甲骨文隔离 Mock 服务；没有伪造 API 返回。

1. 管理员真实 KOKO Account #13，状态、155 points 和实时模型。

![1. 管理员真实 KOKO Account #13，状态、155 points 和实时模型。](D:/workspace/code/sub2api/canvas/artifacts/stage-c2/01-real-koko-account.png)

2. 实际一键初始化结果：Group #7、Channel #10、5 个模型、$8/个，创建关闭。

![2. 实际一键初始化结果：Group #7、Channel #10、5 个模型、$8/个，创建关闭。](D:/workspace/code/sub2api/canvas/artifacts/stage-c2/02-real-koko-initialization.png)

3. 标准使用记录中的 Mock 视频成功消费，每条 $8；两个不同测试用户各一条，失败未写消费。

![3. 标准使用记录中的 Mock 视频成功消费，每条 $8；两个不同测试用户各一条，失败未写消费。](D:/workspace/code/sub2api/canvas/artifacts/stage-c2/03-mock-success-usage.png)

4. Mock 失败任务的实际财务记录：预留 $8、结算 $0、已退款，RELEASE 已应用。

![4. Mock 失败任务的实际财务记录：预留 $8、结算 $0、已退款，RELEASE 已应用。](D:/workspace/code/sub2api/canvas/artifacts/stage-c2/04-mock-failed-refund.png)

其他证据：[成功结算详情](D:/workspace/code/sub2api/canvas/artifacts/stage-c2/03b-mock-success-settlement.png)、[用户使用记录](D:/workspace/code/sub2api/canvas/artifacts/stage-c2/05-user-video-usage.png)、[用户任务中心](D:/workspace/code/sub2api/canvas/artifacts/stage-c2/06-user-task-center.png)、[重启恢复](D:/workspace/code/sub2api/canvas/artifacts/stage-c2/08-recovery-after-workers-restart.png)、[期限未知详情](D:/workspace/code/sub2api/canvas/artifacts/stage-c2/09-recovery-detail-unknown-expiry.png)、[手机版](D:/workspace/code/sub2api/canvas/artifacts/stage-c2/video-390.png)。


完整变更文件见 [STAGE_C2_FILES.txt](STAGE_C2_FILES.txt)。生成文件主要位于 `backend/ent/` 与 `backend/cmd/server/wire_gen.go`；业务实现、测试、迁移、Swagger 和 Vue 文件逐一列在清单中。

脱敏机器证据见 [stage-c2/evidence.json](artifacts/stage-c2/evidence.json)。真实管理员 JWT、上游 API Key、服务器私有配置及备份内容均未写入报告、前端或 Git 文件。

交付校验：所有变更文本均为 UTF-8 无 BOM，新迁移为 LF；Git whitespace 检查通过，未发现完整真实上游 Key。临时真实管理员会话文件和本次 SSH 转发已清理；隔离第二 Worker 已停止，测试记录保留。
