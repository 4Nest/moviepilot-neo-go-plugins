# 订阅助手（增强版）— Neo Go 原生移植

移植自 MoviePilot v3 插件 **订阅助手（增强版）0.8.2**（作者 InfinityPacer，仓库 `InfinityPacer/MoviePilot-Plugins`）。
本实现是 MoviePilot-Neo 的二进制插件（Go 1.27，`pluginsdk`），不依赖 Python，也不修改 Neo 核心。

## 功能

- **完结守卫**：通过 `subscribe.completion_check` 同步 Hook，按 TMDB 状态/集数、当前目标、站点证据、总集数变化、播出节奏与主程序缺集口径综合判断，支持 `strict / balanced / loose / off`；低置信证据先进入「完成前观察」，到期后消费一次性放行令牌。
- **订阅待定（P）**：管理 `pending_judge`、`guard_veto`、`download_pending` 三种来源；多来源全部解除才恢复启用。
- **订阅暂停（S）**：用户名自动暂停、上映/开播前暂停、播出间隔暂停、外部暂停接管、下载命中恢复与 48 小时防打回、无下载策略（暂停/完成/删除）。
- **下载管理**：下载器快照巡检、进度停滞超时、Tracker 响应关键字、连续手动删除确认、排队宽限、连续超时保护、删种后回退订阅集数并补搜。
- **近期删除指纹**：按 info hash / 标题站点指纹拦截刚删掉的坏种，资源选择与提交阶段双重校验。
- **订阅清理**：下载前按配置清理旧整理记录与源文件，整理拦截阶段清理旧目标文件（默认关闭）。
- **洗版订阅**：完成时按配置创建洗版订阅、分集洗版回填库内已有集、分集转全集、洗版时限与达标标记。
- **自动纠错**：订阅完成时保存完成快照；周期复查 TMDB，发现增集且无现成活跃订阅覆盖时按新增集区间重建订阅。
- **识别增强**：通过 `resource.selection` Hook 按关键词、媒体形态、目标集范围过滤候选；支持 `audit / loose / balanced / strict`、YAML 自定义 actions/empty_pool/keywords、二次 TMDB 识别复核、审计记录与通知限频。
- **站点证据**：读取宿主 `ListSubscribeCandidateEvidence` 缓存，生成 `site_total_ahead / site_complete_total / site_complete_pack / site_conflict` 证据；`subscribe.episodes_refresh` Hook 可在站点证据显示集数更多时用 24 小时租约向上扩展目标总集数。
- **通知与命令**：声明 9 类 `notice_types`，发送结构化通知；支持 `/subscribe_toggle` 命令。

## 工作台

使用 Neo 官方 ESM 插件工作台（`ui.mode: hybrid`）：`ui/src/index.tsx` 通过 `sdk.ui` 复用宿主设计系统原语，提供概览、配置、维护三个主视图；配置按 6 个分组组织全部 69 个配置项，字段元数据由 `/schema` 动作提供，配置读写走 `/config` 与 `/save` 动作路由。
构建产物为 `ui/dist/index.mjs` 与 `ui/dist/style.css`（由官方 CI 构建，不提交到仓库）。
v3 配置可合并后通过插件 `/save` 动作或宿主 `PUT /api/v1/plugin/SubscribeAssistantEnhanced` 写入。

## 状态

状态保存在插件私有数据目录 `state.json`，与 v3 的 `plugindata` 集合对应：
`subscribes / torrents / blocks / releases / snapshots / deletes / volatility / site_evidence / subscription_cleanup_histories`。
可从 v3 迁移按媒体身份索引的 `snapshots` 与按 hash 索引的 `deletes`（按订阅 ID 索引的待定/暂停/波动状态不建议直接迁入）。

## 构建

在插件库根目录执行官方校验流程：

```bash
npm ci
make vet && make test-race
make build-ui && python3 scripts/check_ui_spec.py
```

插件代码位于 `plugins/subscribeassistant`，直接并入官方根 Go 模块；前端位于 `plugins/subscribeassistant/ui`，由根目录 `scripts/vite.plugin-base.ts` 构建。

## 权限

`config:read config:write subscribe:read subscribe:write metadata:read media:recognize downloader:read downloader:write transfer:read transfer:write storage:delete notify:send ui:esm`

## 说明

- 仅对 TMDB 数据源的电影/电视剧订阅生效；音乐等其它类型直接跳过。
- 站点候选证据与 `site_total_probe` 仅使用宿主缓存，不主动请求站点。
- 订阅清理属于破坏性操作，默认范围 `no`。
