#!/usr/bin/env python3
"""动态发现 plugins/*/manifest.yaml 中的全部官方插件，彻底消除脚本与流水线中的硬编码插件列表。"""

from __future__ import annotations

import argparse
import re
import subprocess
import sys
from pathlib import Path

KEY_VAL_RE = re.compile(r"^(id|binary|icon)\s*:\s*(.*)$")


def parse_yaml_scalar(raw: str) -> str:
    val = raw.strip()
    if not val:
        return ""
    if val[0] in ("'", '"'):
        quote = val[0]
        end = val.find(quote, 1)
        if end > 0:
            return val[1:end].strip()
        return val[1:].strip()
    # 剥离非引号标量后的行内注释
    val = re.split(r"\s+#", val, maxsplit=1)[0].strip()
    if val.lower() in ("null", "~"):
        return ""
    return val


def parse_manifest_fields(manifest_path: Path) -> dict[str, str]:
    out = {"id": "", "binary": "", "icon": ""}
    for line in manifest_path.read_text(encoding="utf-8-sig").splitlines():
        if not line or line[0].isspace() or line.lstrip().startswith("#"):
            continue
        m = KEY_VAL_RE.match(line)
        if not m:
            continue
        key, raw_val = m.group(1), m.group(2)
        if not out[key]:
            out[key] = parse_yaml_scalar(raw_val)
    return out


def discover_all(repo_root: Path) -> list[dict[str, str]]:
    plugins_dir = repo_root / "plugins"
    items: list[dict[str, str]] = []
    if not plugins_dir.is_dir():
        return items
    for entry in sorted(plugins_dir.iterdir(), key=lambda p: p.name):
        if not entry.is_dir():
            continue
        manifest = entry / "manifest.yaml"
        if not manifest.is_file():
            continue
        fields = parse_manifest_fields(manifest)
        if not fields["id"] or not fields["binary"]:
            raise ValueError(f"无效的插件清单 {manifest}: 缺少顶层 id 或 binary 字段")
        items.append(
            {
                "dir": entry.name,
                "id": fields["id"],
                "binary": fields["binary"],
                "icon": fields["icon"],
                "has_ui": "1" if (entry / "ui" / "package.json").is_file() else "0",
            }
        )
    return items


def detect_changed_dirs(repo_root: Path, base_sha: str, head_sha: str, valid_dirs: set[str]) -> list[str]:
    if not base_sha or set(base_sha) == {"0"}:
        return sorted(valid_dirs)
    proc = subprocess.run(
        ["git", "-c", "core.quotepath=false", "diff", "--name-only", "-z", base_sha, head_sha],
        cwd=repo_root,
        capture_output=True,
        check=False,
    )
    if proc.returncode != 0:
        return sorted(valid_dirs)
    changed: set[str] = set()
    for raw_bytes in proc.stdout.split(b"\x00"):
        if not raw_bytes:
            continue
        rel = raw_bytes.decode("utf-8", errors="surrogateescape").replace("\\", "/")
        if not rel.startswith("plugins/"):
            # 若公共 UI 构建底座或 Go 依赖变更，重打全部官方插件
            if rel in ("go.mod", "go.sum", "package.json", "package-lock.json", "scripts/vite.plugin-base.ts"):
                return sorted(valid_dirs)
            continue
        parts = rel.split("/")
        if len(parts) >= 2 and parts[1] in valid_dirs:
            changed.add(parts[1])
    return sorted(changed)


def validate_requested_plugins(raw_input: str, valid_dirs: set[str]) -> list[str]:
    tokens = [tok.strip() for tok in re.split(r"[\s,]+", raw_input.strip()) if tok.strip()]
    if not tokens:
        return sorted(valid_dirs)
    unknown = [tok for tok in tokens if tok not in valid_dirs]
    if unknown:
        raise ValueError(
            f"未知插件目录名: {', '.join(unknown)}（有效值: {', '.join(sorted(valid_dirs))}）"
        )
    seen: set[str] = set()
    ordered: list[str] = []
    for tok in tokens:
        if tok not in seen:
            seen.add(tok)
            ordered.append(tok)
    return ordered


def main() -> int:
    parser = argparse.ArgumentParser(description="Discover official plugins from plugins/*/manifest.yaml")
    parser.add_argument("--format", choices=("dirs", "lines", "tsv", "ui-dirs"), default="dirs")
    parser.add_argument("--changed", nargs=2, metavar=("BASE", "HEAD"), help="仅输出两次提交之间发生变更的插件目录")
    parser.add_argument("--validate-list", default=None, help="校验逗号/空白分隔的插件目录列表并返回规范列表")
    args = parser.parse_args()

    repo_root = Path(__file__).resolve().parent.parent
    try:
        items = discover_all(repo_root)
    except ValueError as exc:
        print(f"[ERROR] {exc}", file=sys.stderr)
        return 1

    valid = {it["dir"] for it in items}
    if args.validate_list is not None:
        try:
            selected = validate_requested_plugins(args.validate_list, valid)
        except ValueError as exc:
            print(f"[ERROR] {exc}", file=sys.stderr)
            return 1
        print(" ".join(selected))
        return 0

    if args.changed:
        changed = set(detect_changed_dirs(repo_root, args.changed[0], args.changed[1], valid))
        items = [it for it in items if it["dir"] in changed]

    if args.format == "ui-dirs":
        print(" ".join(it["dir"] for it in items if it["has_ui"] == "1"))
    elif args.format == "dirs":
        print(" ".join(it["dir"] for it in items))
    elif args.format == "lines":
        for it in items:
            print(it["dir"])
    elif args.format == "tsv":
        for it in items:
            # 空 icon 用 "-" 占位，避免 Bash IFS=$'\t' 折叠连续制表符吞掉 has_ui 列
            icon_col = it["icon"] if it["icon"] else "-"
            print(f"{it['dir']}\t{it['id']}\t{it['binary']}\t{icon_col}\t{it['has_ui']}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
