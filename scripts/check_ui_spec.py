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

CLASS_STR_RE = re.compile(r"""className\s*=\s*(?:"([^"]*)"|'([^']*)'|\{`([^`]*)`\})""")
TAILWIND_TOKEN_RE = re.compile(r"^[a-z0-9!:@/_.\[\]()%\-\*]+$")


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


def check_plugin_file(path: Path, host_css: str | None) -> list[str]:
    errs: list[str] = []
    txt = path.read_text(encoding="utf-8")

    for label, rx in FORBIDDEN_PATTERNS:
        hits = rx.findall(txt)
        if hits:
            sample = ", ".join(sorted(set(hits))[:4])
            errs.append(f"{label}: {sample}")

    if "SegmentedControl" not in txt:
        errs.append("缺少统一主视图导航原语 SegmentedControl")
    if "SectionHeader" not in txt:
        errs.append("缺少统一分区标题原语 SectionHeader")
    if "TabsList" in txt or "TabsTrigger" in txt:
        errs.append("仍在使用旧版 TabsList/TabsTrigger，请统一替换为 SegmentedControl")
    if "text-[var(--accent-primary)]" in txt:
        errs.append("违反 Separate Text-Accent Rule：文字请使用 text-[var(--accent-text)] 替代 text-[var(--accent-primary)]")

    if host_css is not None:
        classes = extract_static_classes(txt)
        missing = []
        for cls in sorted(classes):
            # Tailwind v4 在编译后的 CSS 中会对特殊字符转义（如 : / [ ] ( ) . , %）
            escaped = re.sub(r"([:/\[\]().,%!@*])", r"\\\1", cls)
            if f".{escaped}" not in host_css:
                missing.append(cls)
        if missing:
            errs.append(f"以下 Tailwind 类未命中主站 CSS ({len(missing)}): {', '.join(missing[:12])}")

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

    plugin_files = sorted(Path(p) for p in glob.glob(str(repo_root / "plugins/*/ui/src/index.tsx")))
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
