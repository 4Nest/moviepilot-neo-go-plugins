# MoviePilot Neo 官方插件 UI 统一开发规范

> 本规范与主仓 [`DESIGN.md`](https://github.com/4Nest/moviepilot-neo-go/blob/main/DESIGN.md) 及 [`docs/UI_SPEC.md`](https://github.com/4Nest/moviepilot-neo-go/blob/main/docs/UI_SPEC.md) 保持 100% 一致，所有官方与社区 ESM 插件面板必须遵守。

## 1. 宿主挂载与顶层骨架（5 层统一标准）

宿主 `PluginDetailPage` 已统一渲染返回按钮、插件名 `<h1>`、版本号、信任徽标、运行状态与启停开关、日志入口与更多运维菜单。**插件面板内部严禁重复渲染 `<h1>` 页头**，直接从以下 5 层标准结构开始：

1. **根容器**：统一 `<div className="space-y-4">`。
2. **单行顶部工作条**：左侧唯一 `SegmentedControl` 主视图切换 + 右侧 `≤ 2` 个主操作按钮（常规 `size="sm"`，间距 `gap-2`）。
   - 严禁使用 `Tabs` / `TabsList` 或手写 `<button>` 拼主视图切换条。
3. **可选状态提示条**：异常或前置缺权限/缺配置时展示 `<InlineNote tone="warn|err|info">`，常态隐藏。
4. **KPI 概览条（仅主视图展示）**：`grid grid-cols-2 lg:grid-cols-4 gap-3` + `MetricTile`（若需兼容旧宿主未导出 `MetricTile`，允许在插件内做一行安全回退到同构 `Surface padding="sm"` + `tabular-nums`）。
5. **主内容分区 + 吸底保存守卫**：
   - L2 容器统一 `Surface`（`padding="md"` 或紧凑列表 `padding="none"`）+ `SectionHeader`（标题 `13.5px` + 描述 `12px` + 右侧动作）；
   - L3 内嵌子分区统一 `Well`（`padding="sm"` / `padding="md"`）或 `SettingRow`（开关/操作行，零实线描边套娃）；
   - 多选/单选芯片统一 `ChoiceChip`（`rounded-lg h-8 px-3`，零手写 `<button>` 芯片）；
   - 表格优先 `DataTable` 或符合 `recessed-well` 表头 + `1px --border-subtle` 分隔的紧凑标准表格；
   - 配置类改动统一由底部吸底 `UnsavedChangesBar` 承接「保存配置 / 放弃修改」。

## 2. 硬红线（由 `scripts/check_ui_spec.py` 自动门禁）

- **零废弃变量**：禁止 `var(--accent)`、`var(--accent-subtle)`；统一使用 `--accent-primary`（实底）、`--accent-text`（文字/图标）、`--accent-soft`（柔底）。
- **零硬编码色值**：禁止 `#RGB` / `#RRGGBB` / `rgb(...)` 裸色值（图标 SVG 除外）。
- **零微字**：禁止 `text-[8px]`、`text-[9px]`、`text-[10px]`、`text-[10.5px]`；标签 ≥ `11px`（`.mp-text-ui`），正文与说明 ≥ `12px`（`text-xs`）。
- **零暗色静态投影**：禁止 `shadow-xs` / `shadow-sm` / `shadow-md` / `shadow-lg` / `shadow-xl`。
- **4px 间距与收敛圆角**：
  - 垂直间距优先 `space-y-2` / `space-y-3` / `space-y-4`，网格间距 `gap-2` / `gap-3` / `gap-4`；
  - 圆角严格遵守 `Badge` `rounded-md`、`Button/Input/ChoiceChip` `rounded-lg`、`Well` `rounded-[10px]`、`Surface` `rounded-xl`，禁止裸 `rounded` 或 `rounded-[5px]`。
- **共享主站 CSS 零遗漏**：插件 ESM 共享主站 `web/dist/assets/*.css`，提交前必须运行：
  ```bash
  python3 scripts/check_ui_spec.py --host-css ../moviepilot-neo-go/web/dist/assets
  ```
