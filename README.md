# MoviePilot-Neo-Go 官方插件仓库

本仓库是 [4Nest/moviepilot-neo-go](https://github.com/4Nest/moviepilot-neo-go) 的独立官方插件库与去中心化分发源（Registry），与主程序仓库完全解耦、独立发版。

## 官方插件源地址

- **索引地址**：`https://raw.githubusercontent.com/4Nest/moviepilot-neo-go-plugins/main/registry.json`
- **Ed25519 签名**：`https://raw.githubusercontent.com/4Nest/moviepilot-neo-go-plugins/main/registry.json.sig`
- **多架构分发包**：GitHub Release [`plugins-dist`](https://github.com/4Nest/moviepilot-neo-go-plugins/releases/tag/plugins-dist)（支持 `linux/amd64`、`linux/arm64`、`linux/arm/v7`、`darwin/arm64`）

## 官方插件列表（动态扫描 `plugins/*/manifest.yaml`）

| 插件目录 | 插件 ID | 功能简介 |
| --- | --- | --- |
| `plugins/autosignin` | `AutoSignIn` | PT 站点每日自动签到、Cookie/API Key 失效告警与登录态保活 |
| `plugins/brushflow` | `BrushFlow` | 多站点独立刷流任务：按站点浏览最新种子，按促销/体积/做种/发布时间筛选并自动加种；支持站点分享率控制、H&R 保护、动态体积删种、运行诊断与通知 |
| `plugins/curetmdbanime` | `CureTMDbAnime` | 番剧多季拆分与季集映射修正（内置轻量 TMDB 分季代理 + 6 级级联引擎） |
| `plugins/doubanrankplus` | `DoubanRankPlus` | 豆瓣榜单 Plus 定时同步与智能自动订阅 |
| `plugins/doubansync` | `DoubanSync` | 填写豆瓣用户 ID，自动抓取豆瓣「想看」并识别后添加到 Neo 订阅；支持 Cron、同步天数、历史去重、媒体库/订阅查重、运行诊断与通知 |
| `plugins/embyusermanager` | `EmbyUserManager` | Emby 用户自助管理、延期审批与通知联动 |
| `plugins/feishuwebhook` | `FeishuWebhook` | 飞书机器人卡片通知、审批回调与事件推送 |
| `plugins/mediacovergenerator` | `MediaCoverGenerator` | Emby/Jellyfin 媒体库 16 款动态（GIF/Animated WebP）与静态海报封面自动生成、智能选图与排版工坊 |
| `plugins/ranksubscribe` | `RankSubscribe` | 多平台榜单自动订阅与媒体库查重熔断 |
| `plugins/seedcleaner` | `SeedCleaner` | 基于云盘/整理状态的安全自动辅种与做种清理 |
| `plugins/smartrename` | `SmartRename` | 规则驱动的智能重命名与模板沙盒推演 |
| `plugins/subscribeassistant` | `SubscribeAssistantEnhanced` | 订阅全生命周期守护：完结守卫、待定/暂停、下载监控、洗版/纠错、识别增强与 ESM 工作台 |
| `plugins/wechatforward` | `WeChatForward` | 企业微信消息转发与交互指令路由 |

## 本地开发与校验

```bash
# 安装前端构建依赖（Vite + TypeScript + Tailwind v4 + Lucide 按需打包，React 复用宿主单例）
npm install

# 查看自动发现的插件清单
make list

# 后端静态检查与竞态测试
make vet && make test-race

# 构建全部插件自包含前端 ESM UI（输出 index.mjs + style.css）并校验规范
make build-ui && python3 scripts/check_ui_spec.py
```

## 发布新版本插件（合入即自动增量发布）

- **自动发布**：向 `main` 合入涉及 `plugins/**` 的 PR 后，**`Publish Official Plugins`**（`.github/workflows/publish-plugins.yml`）会自动识别发生变更的插件目录，使用主仓轻量 `cmd/mp-plugin-pack` 工具交叉打包 4 架构 `.tar.gz` 上传至 `plugins-dist` Release，校验签名私钥并自动签署更新 `registry.json` 与 `registry.json.sig`（无需再回主仓同步或重发主程序镜像）；
- **手动发布**：也可在 GitHub Actions 手动触发 `Publish Official Plugins`（留空 `plugins` 即发布全部自动发现的官方插件）。
