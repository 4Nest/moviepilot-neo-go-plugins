#!/usr/bin/env python3
"""校验 moviepilot-neo-go-plugins 全部插件 UI 是否严格符合统一 UI 规范及主站 CSS 覆盖。"""

from __future__ import annotations

import argparse
import glob
import os
import re
import sys
from pathlib import Path

FORBIDDEN_PATTERNS = [
    ("废弃变量 var(--accent)", re.compile(r"var\(--accent\)")),
    ("废弃变量 var(--accent-subtle)", re.compile(r"var\(--accent-subtle\)")),
    ("硬编码十六进制色值", re.compile(r"#[0-9a-fA-F]{3,8}\b")),
    ("低于 11px 的非法微字", re.compile(r"\btext-\[(?:8|9|10|10\.5)px\]")),
    ("暗色静态元素禁止 shadow-*", re.compile(r"\bshadow-(?:xs|sm|md|lg|xl|2xl)\b")),
    ("禁止裸 rounded-[5px]", re.compile(r"\brounded-\[5px\]")),
]

# 主仓 web/src/plugin-runtime/hostBridge.ts 自 v1.0.0 起稳定导出的 50 个基础 lucide 图标白名单。
# 严禁在官方插件中无安全回退（|| / ?? / 解构默认值）地直接引用此白名单之外的图标，防止老宿主触发 React #130。
HOST_STABLE_LUCIDE_ICONS: frozenset[str] = frozenset({
    "Activity",
    "AlertTriangle",
    "ArrowLeft",
    "ArrowUpRight",
    "Calendar",
    "Check",
    "CheckCircle2",
    "ChevronDown",
    "ChevronRight",
    "Clock",
    "Cloud",
    "Copy",
    "Download",
    "Edit3",
    "ExternalLink",
    "Eye",
    "File",
    "Film",
    "Filter",
    "FlaskConical",
    "Folder",
    "Globe",
    "HardDrive",
    "Info",
    "KeyRound",
    "Lock",
    "Pause",
    "Play",
    "Plus",
    "Power",
    "Puzzle",
    "RefreshCw",
    "RotateCcw",
    "Save",
    "ScrollText",
    "Search",
    "Settings",
    "Shield",
    "ShieldAlert",
    "ShieldCheck",
    "Sparkles",
    "Trash2",
    "Upload",
    "User",
    "UserPlus",
    "Users",
    "Workflow",
    "X",
    "XCircle",
    "Zap",
})

CLASS_STR_RE = re.compile(r"""className\s*=\s*(?:"([^"]*)"|'([^']*)'|\{`([^`]*)`\})""")
TAILWIND_TOKEN_RE = re.compile(r"^[a-z0-9!:@/_.\[\]()%\-\*]+$")
COMMENT_RE = re.compile(r"//[^\n]*|/\*[\s\S]*?\*/")
LUCIDE_ALIAS_FROM_SDK_RE = re.compile(
    r"""(?:const|let|var)\s*\{[^}]*\blucide\s*:\s*([A-Za-z_$][A-Za-z0-9_$]*)[^}]*\}\s*=\s*sdk\b"""
)
LUCIDE_ASSIGN_ALIAS_RE = re.compile(
    r"""(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*=\s*(?:sdk\??\.)?lucide\b"""
)


def strip_comments_preserve_lines(src: str) -> str:
    """移除 JS/TS 单行与块注释但保留换行数量，确保错误行号精确对齐源码。"""
    return COMMENT_RE.sub(lambda m: "\n" * m.group(0).count("\n"), src)


def split_top_level_commas(body: str) -> list[tuple[str, int]]:
    """按顶层逗号拆分对象解构体，返回 (片段文本, 相对偏移)。"""
    parts: list[tuple[str, int]] = []
    depth = 0
    start = 0
    in_quote: str | None = None
    escaped = False
    for idx, ch in enumerate(body):
        if escaped:
            escaped = False
            continue
        if in_quote:
            if ch == "\\":
                escaped = True
            elif ch == in_quote:
                in_quote = None
            continue
        if ch in ("'", '"', "`"):
            in_quote = ch
        elif ch in "([{":
            depth += 1
        elif ch in ")]}":
            depth = max(0, depth - 1)
        elif ch == "," and depth == 0:
            parts.append((body[start:idx], start))
            start = idx + 1
    parts.append((body[start:], start))
    return parts


def check_lucide_icons(src: str) -> list[str]:
    """静态校验插件从 sdk.lucide / lucide 引用的图标是否均在宿主 50 个基础白名单内（或带 || / ?? / 解构默认值安全回退）。"""
    errs: list[str] = []
    clean = strip_comments_preserve_lines(src)

    lucide_vars = {"lucide"}
    for m in LUCIDE_ALIAS_FROM_SDK_RE.finditer(clean):
        lucide_vars.add(m.group(1))
    for m in LUCIDE_ASSIGN_ALIAS_RE.finditer(clean):
        lucide_vars.add(m.group(1))

    var_alt = "|".join(re.escape(v) for v in sorted(lucide_vars, key=len, reverse=True))
    target_expr = rf"(?:sdk\??\.lucide|\b(?:{var_alt}))"

    # 1. 解构赋值校验：const { Foo, Bar: Baz, Qux = Fallback } = lucide / sdk.lucide
    destructure_re = re.compile(
        rf"""(?:const|let|var)\s*\{{([^}}]*)\}}\s*=\s*{target_expr}(?!\??\.)\b"""
    )
    for m in destructure_re.finditer(clean):
        body = m.group(1)
        body_start = m.start(1)
        for raw_item, rel_off in split_top_level_commas(body):
            item = raw_item.strip()
            if not item or item.startswith("..."):
                continue
            item_match = re.match(
                r"""^([A-Za-z_$][A-Za-z0-9_$]*)(?:\s*:\s*[A-Za-z_$][A-Za-z0-9_$]*)?(?:\s*=\s*([\s\S]+))?$""",
                item,
            )
            if not item_match:
                continue
            icon_name = item_match.group(1)
            default_expr = item_match.group(2)
            if icon_name in HOST_STABLE_LUCIDE_ICONS:
                continue
            if default_expr and default_expr.strip():
                continue
            leading_ws = len(raw_item) - len(raw_item.lstrip())
            line_no = clean[: body_start + rel_off + leading_ws].count("\n") + 1
            errs.append(
                f"L{line_no}: lucide 解构引用了未在宿主 v1.0.0 基础白名单(50个)导出的图标 `{icon_name}`"
                f"（请改用白名单图标，或通过 `const {icon_name}Icon = lucide.{icon_name} || lucide.<白名单图标>` 提供安全回退）"
            )

    # 2. 点访问校验：lucide.Foo / sdk.lucide.Foo / <lucide.Foo />
    dot_re = re.compile(rf"""(?<![A-Za-z0-9_$.]){target_expr}\??\.([A-Za-z_$][A-Za-z0-9_$]*)\b""")
    fallback_chain_next_re = re.compile(r"""^\s*(?:\|\||\?\?)\s*""")
    single_term_re = re.compile(
        rf"""^(?:(?P<lucide_dot>{target_expr}\??\.([A-Za-z_$][A-Za-z0-9_$]*)\b)|(?P<ident>[A-Za-z_$][A-Za-z0-9_$]*\b))"""
    )

    for m in dot_re.finditer(clean):
        icon_name = m.group(1)
        if icon_name in HOST_STABLE_LUCIDE_ICONS:
            continue
        pos = m.end()
        line_no = clean[: m.start()].count("\n") + 1

        # 检查是否紧跟 || 或 ?? 安全回退链，并确认链中存在有效兜底（白名单 lucide 图标或非 lucide 本地组件/函数）
        has_safe_fallback = False
        cursor = pos
        while True:
            op_m = fallback_chain_next_re.match(clean[cursor:])
            if not op_m:
                break
            cursor += op_m.end()
            term_m = single_term_re.match(clean[cursor:])
            if not term_m:
                # 例如内联箭头函数回退 `lucide.Send || (() => null)`，视为有显式回退
                if clean[cursor : cursor + 1] in ("(", "{"):
                    has_safe_fallback = True
                break
            if term_m.group("lucide_dot"):
                fb_icon = term_m.group(2)
                cursor += term_m.end()
                if fb_icon in HOST_STABLE_LUCIDE_ICONS:
                    has_safe_fallback = True
                    break
                # 若仍是未导出 lucide 图标，继续沿后续 || / ?? 链检查
                continue
            else:
                # 回退到一个本地标识符（非 undefined/null）
                ident = term_m.group("ident")
                if ident not in ("undefined", "null", "false"):
                    has_safe_fallback = True
                break

        if not has_safe_fallback:
            errs.append(
                f"L{line_no}: 点访问 `{m.group(0)}` 引用了未在宿主 v1.0.0 基础白名单(50个)导出的图标 `{icon_name}` 且缺少安全 `||` 白名单回退"
            )

    return errs


def extract_static_classes(src: str) -> set[str]:
    out: set[str] = set()
    for m in CLASS_STR_RE.finditer(src):
        raw = m.group(1) or m.group(2) or m.group(3) or ""
        # 去除模板字符串中的 ${...} 动态插值片段，仅校验静态类片段
        cleaned = re.sub(r"\$\{[^}]*\}", " ", raw)
        for tok in cleaned.split():
            tok = tok.strip()
            if not tok or tok.startswith("mp-") or tok in ("group", "peer", "is-selected"):
                continue
            if TAILWIND_TOKEN_RE.match(tok):
                out.add(tok)
    return out


def find_plugin_ui_dir(path: Path) -> Path | None:
    """向上定位包含 src/ 与 dist/ 的插件 ui 目录（兼容 ui/src/components/*.tsx 等嵌套路径）。"""
    for parent in path.parents:
        if parent.name == "ui" and (parent / "package.json").is_file():
            return parent
    return None


def css_contains_class(css_text: str, cls: str) -> bool:
    escaped = re.sub(r"([:/\[\]().,%!@*])", r"\\\1", cls)
    pattern = rf"\.{re.escape(escaped)}(?=[\s{{:,>~+\[])"
    return re.search(pattern, css_text) is not None


def check_plugin_file(path: Path, host_css: str | None) -> list[str]:
    errs: list[str] = []
    txt = path.read_text(encoding="utf-8")

    for label, rx in FORBIDDEN_PATTERNS:
        hits = rx.findall(txt)
        if hits:
            sample = ", ".join(sorted(set(hits))[:4])
            errs.append(f"{label}: {sample}")

    # 入口文件 index.tsx 校验统一主视图导航与分区标题原语
    if path.name == "index.tsx":
        if "SegmentedControl" not in txt:
            errs.append("缺少统一主视图导航原语 SegmentedControl")
        if "SectionHeader" not in txt:
            errs.append("缺少统一分区标题原语 SectionHeader")
    if "TabsList" in txt or "TabsTrigger" in txt:
        errs.append("仍在使用旧版 TabsList/TabsTrigger，请统一替换为 SegmentedControl")
    if "text-[var(--accent-primary)]" in txt:
        errs.append("违反 Separate Text-Accent Rule：文字请使用 text-[var(--accent-text)] 替代 text-[var(--accent-primary)]")

    errs.extend(check_lucide_icons(txt))

    # 校验插件自包含构建产物 ui/dist/style.css（以及 index.mjs 老宿主兜底标记）必须存在且覆盖本插件全部静态 Tailwind 类
    ui_dir = find_plugin_ui_dir(path)
    plugin_css_path = (ui_dir / "dist" / "style.css") if ui_dir else None
    plugin_mjs_path = (ui_dir / "dist" / "index.mjs") if ui_dir else None

    if plugin_css_path is None or not plugin_css_path.is_file():
        errs.append("缺少插件自包含构建产物 ui/dist/style.css（请先执行 npm run build:ui）")
    else:
        plugin_css = plugin_css_path.read_text(encoding="utf-8")
        classes = extract_static_classes(txt)
        missing = [cls for cls in sorted(classes) if not css_contains_class(plugin_css, cls)]
        if missing:
            errs.append(f"以下 Tailwind 类未命中插件自包含 ui/dist/style.css ({len(missing)}): {', '.join(missing[:12])}")
        if path.name == "index.tsx" and plugin_mjs_path is not None and plugin_mjs_path.is_file():
            mjs_text = plugin_mjs_path.read_text(encoding="utf-8")
            if "data-mp-plugin-inline-css" not in mjs_text:
                errs.append("ui/dist/index.mjs 缺少老宿主自包含样式兜底注入标记 (data-mp-plugin-inline-css)")

    if host_css is not None:
        classes = extract_static_classes(txt)
        missing_host = [cls for cls in sorted(classes) if not css_contains_class(host_css, cls)]
        if missing_host:
            errs.append(f"以下 Tailwind 类未命中显式传入的主站 CSS ({len(missing_host)}): {', '.join(missing_host[:12])}")

    return errs


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument(
        "--host-css",
        default="",
        help="主站 web/dist/assets 目录路径，传入时同步校验插件全部静态 Tailwind 类是否被主站 CSS 覆盖",
    )
    args = parser.parse_args()

    repo_root = Path(__file__).resolve().parent.parent
    host_css_content: str | None = None
    if args.host_css:
        css_dir = Path(args.host_css)
        if not css_dir.is_absolute():
            css_dir = (Path.cwd() / css_dir).resolve()
        css_files = sorted(css_dir.glob("*.css"))
        if not css_files:
            print(f"[ERROR] 未在 {css_dir} 找到任何主站 CSS 文件", file=sys.stderr)
            return 2
        host_css_content = "\n".join(p.read_text(encoding="utf-8") for p in css_files)

    plugin_files = sorted(
        Path(p) for p in glob.glob(str(repo_root / "plugins/*/ui/src/**/*.tsx"), recursive=True)
    )
    if not plugin_files:
        print("[ERROR] 未找到任何插件 UI 文件", file=sys.stderr)
        return 2

    total_errs = 0
    for pf in plugin_files:
        rel = pf.relative_to(repo_root)
        errs = check_plugin_file(pf, host_css_content)
        if errs:
            total_errs += len(errs)
            print(f"[FAIL] {rel}")
            for e in errs:
                print(f"  - {e}")
        else:
            print(f"[PASS] {rel}")

    if total_errs > 0:
        print(f"\n共发现 {total_errs} 项 UI 规范违规。")
        return 1
    print(f"\n全部 {len(plugin_files)} 款插件 UI 规范校验通过！")
    return 0


if __name__ == "__main__":
    sys.exit(main())
