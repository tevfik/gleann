#!/usr/bin/env python3
"""Extract the release notes section for a given tag from CHANGELOG.md.

Supports heading styles used across gleann repositories:
  - ## [v1.26.2] — 2026-12-13
  - ## [1.8.3] — 2026-12-13
  - ## v1.4.0 - 2026-12-10
  - ## 1.4.0 (2026-12-10)

Exits with status 0 and writes the extracted Markdown body when a non-empty
section is found; exits with status 1 when the version is absent or empty.
"""

from __future__ import annotations

import argparse
import pathlib
import re
import sys

HEADING_RE = re.compile(
    r"^##\s+\[?(?P<raw>v?[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?)\]?(?:\s|$|—|–|-|:|\()"
)
ANY_H2_RE = re.compile(r"^##\s+")


def extract_section(text: str, tag: str, repo: str = "") -> str | None:
    target_ver = tag[1:] if tag.startswith("v") else tag
    if not target_ver:
        return None

    lines = text.splitlines()
    start_idx: int | None = None
    end_idx: int = len(lines)
    prev_ver: str | None = None

    for idx, line in enumerate(lines):
        if start_idx is None:
            m = HEADING_RE.match(line)
            if not m:
                continue
            raw = m.group("raw")
            ver = raw[1:] if raw.startswith("v") else raw
            if ver == target_ver:
                start_idx = idx + 1
        else:
            if ANY_H2_RE.match(line):
                if end_idx == len(lines):
                    end_idx = idx
                m = HEADING_RE.match(line)
                if m:
                    prev_raw = m.group("raw")
                    prev_ver = prev_raw[1:] if prev_raw.startswith("v") else prev_raw
                    break

    if start_idx is None:
        return None

    body = "\n".join(lines[start_idx:end_idx]).strip()
    if not body:
        return None

    if repo and prev_ver and "Full Changelog" not in body:
        prefix = "v" if tag.startswith("v") else ""
        prev_tag = f"{prefix}{prev_ver}"
        curr_tag = f"{prefix}{target_ver}"
        body = f"{body}\n\n**Full Changelog**: https://github.com/{repo}/compare/{prev_tag}...{curr_tag}"

    return body + "\n"


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("changelog", help="Path to CHANGELOG.md")
    parser.add_argument("tag", help="Release tag or version (e.g. v1.27.0 or 1.27.0)")
    parser.add_argument("--repo", default="", help="GitHub owner/repo for Full Changelog link")
    parser.add_argument("--out", default="", help="Write output to file instead of stdout")
    args = parser.parse_args()

    path = pathlib.Path(args.changelog)
    if not path.is_file():
        return 1

    section = extract_section(path.read_text(encoding="utf-8"), args.tag, repo=args.repo)
    if not section:
        return 1

    if args.out:
        out_path = pathlib.Path(args.out)
        out_path.parent.mkdir(parents=True, exist_ok=True)
        out_path.write_text(section, encoding="utf-8")
    else:
        sys.stdout.write(section)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
