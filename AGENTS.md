# AGENTS.md — MoviePilot-Neo-Go 官方插件仓开发铁律

1. **严格 SDK 边界**：所有插件仅允许依赖 `github.com/4Nest/moviepilot-neo-go/pkg/pluginsdk` 与标准库/安全第三方依赖，严禁耦合主程序内部实现，严禁直连宿主数据库或读取宿主凭据文件；所有宿主交互一律走 UDS `/host/v1/*` 能力桥。
2. **前端 UI 共享规范**：插件 UI（`plugins/<name>/ui/src/`）通过 `window.__MP_PLUGIN_SDK__` 复用宿主 React 与 `sdk.ui` 组件原语，构建产物 `dist/index.mjs` 不内嵌 React 也不独立打包 Tailwind；新增自定义 Tailwind 类前须确认其存在于主站 `web/src/design-system/tokens.css` 安全白名单中，优先使用 `sdk.ui` 原语。
3. **签名密钥不可变红线**：严禁在常规更新中更换官方插件源 Ed25519 私钥（`PLUGIN_REGISTRY_SIGNING_KEY`），确保所有已部署版本主程序均可通过内置公钥验签。
4. **脱敏红线**：代码、单测夹具、配置示例与 PR 文本严禁包含真实 PT/BT 私有站点域名、Passkey、Cookie、Token、真实 Webhook、内网 IP 或个人路径。
5. **全量验证**：提交前必须执行 `make vet && make test-race && make build-ui`。
