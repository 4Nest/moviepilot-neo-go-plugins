# AGENTS.md — MoviePilot-Neo-Go 官方插件仓开发铁律

1. **严格 SDK 边界与能力降级**：所有插件仅允许依赖 `github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk` 与标准库/安全第三方依赖，严禁耦合主程序内部实现，严禁直连宿主数据库或读取宿主凭据文件；所有宿主交互一律走 UDS `/host/v1/*` 能力桥。使用宿主新增可选能力时，优先通过 `InitRequest.HasHostFeature` / `HostClient.HasHostFeature` 运行时探测并优雅降级，避免为单个增强特性一刀切抬高 `min_core_version`。
2. **前端 UI 自包含规范**：插件 UI（`plugins/<name>/ui/`）统一复用根目录 `scripts/vite.plugin-base.ts`，通过 `window.__MP_PLUGIN_SDK__` 复用宿主 React 单例与 `sdk.ui` 原语，并**自动编译输出零 preflight、分层隔离的自包含 `dist/style.css`（同时自带老宿主内联样式兜底）**；需要宿主 50 个基础图标之外的 Lucide 图标时，可直接 `import { Icon } from 'lucide-react'` 按需 tree-shake 打包，不再依赖主站 `tokens.css` 白名单或发版主程序。
3. **动态插件发现与独立发版**：所有构建与发布脚本自动扫描 `plugins/*/manifest.yaml`，新增官方插件**无需**在主仓追加白名单、也**无需**手工改脚本硬编码列表；改动合入 `main` 后由 `Publish Official Plugins` 自动增量打包、上传 `plugins-dist` 并签署更新 `registry.json(.sig)`，日常插件更新不再需要回主仓提同步 PR。
4. **签名密钥不可变红线**：严禁在常规更新中更换官方插件源 Ed25519 私钥（`PLUGIN_REGISTRY_SIGNING_KEY`），确保所有已部署版本主程序均可通过内置公钥验签。
5. **脱敏红线**：代码、单测夹具、配置示例与 PR 文本严禁包含真实 PT/BT 私有站点域名、Passkey、Cookie、Token、真实 Webhook、内网 IP 或个人路径。
6. **全量验证**：提交前必须执行 `make vet && make test-race && make build-ui && python3 scripts/check_ui_spec.py`。
