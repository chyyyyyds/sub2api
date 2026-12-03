# ToB 本地蓝绿发布方案

本目录是 2026-11-30 在本地准备的发布工具，不代表线上已切换。未经用户明确发版指令，不连接服务器执行部署动作。应用版本固定为 **6.6.6**，构建输入来自当前工作区，包含未提交代码。

## 发布顺序

1. 本地测试并冻结工作区，生成源码归档、逐文件摘要、构建命令。
2. 在用户授权部署后，使用该归档构建带工作区摘要标签的新镜像。
3. `preflight` 检查当前容器、双域名配置、新镜像发布能力、迁移摘要。该阶段不启动业务候选、不切流；会启动一个无网络、只读、无凭证的短命容器读取镜像内迁移摘要。
4. `prepare` 用新名称、另一回环端口启动候选，接入原有应用网络，共用 PostgreSQL、Redis、数据目录与固定密钥；不重启这些依赖，不继承旧应用的 DNS 别名。验证真实数据库/Redis 就绪、小额普通请求、流式请求完整结束。
5. `activate` 同时修改两个 ToB 配置，先 `nginx -t`，再平滑 reload，并从入口容器实际请求两个域名，核对候选实例响应头。旧容器继续运行。
6. 在观察窗口确认新实例正常后，显式执行 `retire`。旧容器入站连接连续三次为零，新版旧容器还必须报告请求数与连接数均为零，才允许停止。然后启用新实例的主动后台任务，持久化活动实例记录。

`activate` 不会自动执行 `retire`，便于在旧容器仍运行时回切。排空超时直接停止操作，保留旧容器运行；SSE、WebSocket 持续多久就保留多久，工具不强杀占用连接。应用退出等待默认 3600 秒，容器停止宽限为 3630 秒，包含原有账单/日志清理的额外时间。

## 两处代码修复

- 启动并发清理不再按进程前缀删除记录，不再扫描并清空共享等待计数。仅按 Redis 服务器时间裁剪已过期槽位，保留其他实例的有效槽位及等待记录。崩溃遗留依赖原有 TTL 回收，普通槽位默认最多保留 15 分钟。
- 停止时使用 `server.shutdown_timeout`，默认 3600 秒，范围 1～86400。监听器跟踪实际连接关闭，SSE、HTTP/2、被劫持的 WebSocket 都纳入排空，避免单独依赖 `http.Server.Shutdown` 漏掉 WebSocket。

## 首次迁移与后台任务

首次旧容器没有发布控制接口、退出只等 5 秒。工具通过旧容器 `/proc/net/tcp`、`tcp6` 读取本地 8080 端口的 ESTABLISHED/CLOSE_WAIT 入站连接，在切流后排空再停旧容器，避免先向旧容器发送停止信号。

候选通过 `SERVER_DEPLOYMENT_STANDBY=true` 暂停定时生成测试、渠道主动检测、国产余额探测、客户端版本同步、定时 OAuth 刷新和视频任务领取；旧实例继续负责这些任务。业务请求、计费写入、必要缓存订阅保持运行，其他已有幂等/分布式锁任务沿用原逻辑。旧实例停止后 `promote` 启用这些主动任务，并写入按唯一实例名隔离的标记，容器重启仍保持转正状态。

若站点启用了额外自定义进程插件，应在首次部署前单独核对插件是否允许两个宿主进程同时运行；本流程不替插件实现分布式选主。

## 本地生成构建包

在仓库根目录运行：

```powershell
python -X utf8 deploy/bluegreen/prepare.py
```

默认输出到 `.codex/bluegreen/packages/<源码摘要前16位>/`：

- `workspace-source.tar.gz`：本次工作区源码与生成的 `Dockerfile.bluegreen`。
- `source-manifest.json`：逐文件 SHA256。
- `build-plan.json`：镜像标签、完整源码摘要和构建参数数组。

归档包含当前工作区改动，排除依赖目录、缓存、产物与私有配置；扫描 backend 中的暂缓功能符号，发现即拒绝打包。不会恢复历史补丁或读取 GitHub。生成包不等于发版，也不会启动 Docker。

## 用户授权后才执行的服务器命令

以下仅记录操作方式，本地准备阶段不执行。先解压该次归档，并按 `build-plan.json` 的参数构建镜像；需要保留原镜像和数据库备份。复制 `config.example.json` 为私有发布配置，填入该次 `source_hash`、`image`、`release_id`；复制 `smoke.example.json` 为私有验收配置，填临时测试 Key 和可用模型。私有文件权限设为 600，目录设为 700，验收会产生两次小额生成请求。

`release_id` 是每次操作独立的发布标识，与源码摘要分开。需要再次发布相同源码或回退到此前包含蓝绿修复的镜像时，使用新的 `release_id`，避免覆盖旧发布状态或复用 Nginx 已缓存的容器名称。

```sh
python3 deploy/bluegreen/release.py --config /private/release.json preflight
python3 deploy/bluegreen/release.py --config /private/release.json prepare
python3 deploy/bluegreen/release.py --config /private/release.json activate
# 保留旧容器观察；确认后再排空退役。
python3 deploy/bluegreen/release.py --config /private/release.json retire
```

正在切换或旧容器尚未停止时，可回切：

```sh
python3 deploy/bluegreen/release.py --config /private/release.json rollback
```

回切恢复两份代理配置、平滑 reload，不停止可能仍承载请求的新容器。新版旧容器会先 `resume` 再回切。旧容器已经退役时，禁止用此命令直接重启旧代码，尤其首发旧代码会误删新实例并发记录；此时应使用包含蓝绿修复的回退镜像重新走候选流程。回滚未撤销数据库变更。

所有变更动作持有本地排他锁，保存私有状态与配置备份。`switching`、`retiring` 阶段因终端断开而中断时，可依据状态继续 `retire` 或在旧实例仍运行时 `rollback`。代理配置、容器 ID、镜像或原 Compose 有外部变化时拒绝继续。

原 Compose 保留用于依赖与基础配置读取；退役的原应用容器保持停止。后续发版须继续使用本目录流程，**不能再对原 `b2b-app` 执行普通 `compose up` 或历史强制重建脚本**，否则可能复活旧容器或绕过排空。活动应用由 `.bluegreen/active.json` 记录，容器自身的 `unless-stopped` 策略负责重启恢复。

## 范围与发布门槛

- 仅支持应用更新。新旧迁移摘要必须与数据库完全相同；有新迁移或历史 checksum 差异时拒绝走快速路径，另行评估兼容变更。
- 历史换行差异单独审查：默认仍拒绝历史 checksum 差异。仅在确认当前旧版本与候选的迁移 SQL、迁移执行器逐文件相同，且差异命中执行器已有的 248/249 两组 CRLF/LF 精确校验值后，才可在私有发布配置的 `reviewed_line_ending_checksums` 数组中列出对应文件名。未知值、新增/缺失迁移仍拒绝；数据库原始记录保持不变，准备后任何迁移元数据变化也会阻止切流。
- 数据库、Redis 和宿主机仍是单点；此工具不覆盖它们的升级或故障。
- Nginx 是共享入口，使用平滑 reload，不重启共享容器、不更改其他站点配置。
- 控制接口只监听容器内 `127.0.0.1:19090`，默认关闭，不注册到业务路由。通过 `docker exec <容器> /app/sub2api --deployment status|drain|resume|promote` 使用。字段及接口有中文注释与 Swagger 标注。
- 不自动清理旧镜像、旧容器或回切后的候选。清理前仍须确认该实例无连接，不使用 `compose down`。

## 本地测试

```powershell
python -X utf8 -m unittest discover -s deploy/bluegreen -p 'test_*.py' -v
# 可选真实 Nginx 演练；使用独立临时目录、回环端口和模拟上游。
python -X utf8 deploy/bluegreen/check_nginx.py --nginx D:/nginx/nginx-1.26.3/nginx-1.26.3/nginx.exe
```

Go 测试在 `backend` 目录使用 Go 1.27.3：

```powershell
go test -mod=readonly -tags=unit -count=1 ./internal/pkg/deployment ./internal/config ./cmd/server
go test -mod=readonly -tags=unit -count=1 -run 'Test(StartupCleanup|LiveLease|Deployment|CleanupStaleProcessSlots|StartSlotCleanupWorker|ChannelMonitorRunner|TokenRefresh)' ./internal/repository ./internal/service
```

真实 Nginx 演练验证双域名切换、旧 SSE 超过 5 秒仍完整结束、新请求持续成功、配置失败保留服务和双域名回切。Docker 编排由本地故障注入模拟，未连接线上；完整 Linux Docker 镜像及生产业务验收仍需在获得发版授权后完成。
