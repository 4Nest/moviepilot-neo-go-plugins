# MoviePilot-Neo-Go 官方插件仓库

本仓库是 [4Nest/moviepilot-neo-go](https://github.com/4Nest/moviepilot-neo-go) 的独立官方插件库与去中心化分发源（Registry），与主程序仓库完全隔离。

## 官方插件源地址

- **索引地址**：`https://raw.githubusercontent.com/4Nest/moviepilot-neo-go-plugins/main/registry.json`
- **Ed25519 签名**：`https://raw.githubusercontent.com/4Nest/moviepilot-neo-go-plugins/main/registry.json.sig`
- **多架构分发包**：GitHub Release [`plugins-dist`](https://github.com/4Nest/moviepilot-neo-go-plugins/releases/tag/plugins-dist)（支持 `linux/amd64`、`linux/arm64`、`linux/arm/v7`、`darwin/arm64`）

## 官方插件列表

| 插件目录 | 插件 ID | 功能简介 |
| --- | --- | --- |
| `plugins/autosignin` | `AutoSignIn` | PT 站点每日自动签到、Cookie 失效告警与登录态保活 |
| `plugins/doubanrankplus` | `DoubanRankPlus` | 豆瓣榜单 Plus 定时同步与智能自动订阅 |
| `plugins/embyusermanager` | `EmbyUserManager` | Emby 用户自助管理、延期审批与通知联动 |
| `plugins/feishuwebhook` | `FeishuWebhook` | 飞书机器人卡片通知、审批回调与事件推送 |
| `plugins/ranksubscribe` | `RankSubscribe` | 多平台榜单自动订阅与媒体库查重熔断 |
| `plugins/seedcleaner` | `SeedCleaner` | 基于云盘/整理状态的安全自动辅种与做种清理 |
| `plugins/smartrename` | `SmartRename` | 规则驱动的智能重命名与模板沙盒推演 |
| `plugins/wechatforward` | `WeChatForward` | 企业微信消息转发与交互指令路由 |

## 本地开发与校验

```bash
# 安装前端构建依赖（仅 Vite + TypeScript，不打包 React）
npm install

# 后端静态检查与竞态测试
make vet && make test-race

# 构建全部插件前端 ESM UI（index.mjs）
make build-ui
```

## 发布新版本插件

在 GitHub Actions 手动触发 **`Publish Official Plugins`**（`.github/workflows/publish-plugins.yml`）：
- 自动编译 UI、交叉打包 4 架构 `.tar.gz` 上传至 `plugins-dist` Release；
- 使用仓库 Secret `PLUGIN_REGISTRY_SIGNING_KEY` 重新签署 `registry.json` 与 `registry.json.sig` 并发起更新 PR。
