#!/usr/bin/env python3
"""Write THIRD_PARTY_NOTICES.txt: the licences of what a release contains.

Usage:
  scripts/third_party_notices.py <file>   write it (needs `npm ci` in ui/)
  scripts/third_party_notices.py --check  only see that every Go module of the
                                          release has a licence file

release.yml writes the file for each release; it is not kept in the repository.
"""

import json
import os
import pathlib
import re
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
# The build tags and systems of .github/workflows/release.yml.
BUILDS = [("linux", "eif,treesitter"), ("darwin", "eif,treesitter"), ("windows", ""), ("linux", "")]
LICENCE = re.compile(r"^(licen[sc]e|copying|notice)([.-].*)?$", re.I)
# Parts that neither go.mod nor package-lock.json knows, with the holder and terms of their licence files.
BUNDLED = [
    ("llama.cpp", "https://github.com/ggml-org/llama.cpp", "MIT", "Copyright (c) 2023-2026 The ggml authors"),
    ("Kuzu", "https://github.com/kuzudb/kuzu", "MIT", "Copyright (c) 2022-2025 Kùzu Inc."),
]
MIT = """Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE."""


def go_modules():
    mods = {}
    runs = [(ROOT, "./cmd/gleann", goos, tags) for goos, tags in BUILDS]
    runs.append((ROOT / "tools/kuzu-memory-export", ".", "linux", ""))  # a module of its own
    for cwd, package, goos, tags in runs:
        out = subprocess.run(
            ["go", "list", "-e", "-deps", "-tags", tags, "-f",
             "{{with .Module}}{{if and (not .Main) .Dir}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}",
             package],
            cwd=cwd, check=True, capture_output=True, text=True,
            env={**os.environ, "GOOS": goos, "GOARCH": "amd64", "CGO_ENABLED": "1"}).stdout
        for line in filter(None, out.splitlines()):
            path, version, directory = line.split("\t")
            if path.startswith("github.com/tevfik/gleann/"):
                continue
            mods[path] = (version, directory)
    return mods


def ui_packages():
    lock = json.loads((ROOT / "ui/package-lock.json").read_text())
    return {path.split("node_modules/")[-1]: (p["version"], ROOT / "ui" / path, p.get("license", ""))
            for path, p in lock["packages"].items()
            if path and not (p.get("dev") or p.get("optional") or p.get("devOptional") or p.get("peer"))}


def texts(directory):
    d = pathlib.Path(directory)
    files = sorted(f for f in d.iterdir() if f.is_file() and LICENCE.match(f.name)) if d.is_dir() else []
    return "\n\n".join(f.read_text(errors="replace").strip() for f in files)


def go_licences():
    found = {}
    for name, (version, directory) in go_modules().items():
        found[f"{name} {version}"] = texts(directory)
        if not found[f"{name} {version}"]:
            sys.exit(f"error: no licence file in {name} ({directory})")
    return found


def write(out):
    groups = {}  # licence text -> the parts under it
    for name, text in go_licences().items():
        groups.setdefault(text, []).append(name)
    for name, (version, directory, spdx) in ui_packages().items():
        if not directory.is_dir():
            sys.exit(f"error: {directory} is missing; run `npm ci` in ui/ first")
        text = texts(directory) or f"Licence: {spdx} (the package holds no licence file)"
        groups.setdefault(text, []).append(f"{name} {version} (web UI)")
    for name, url, spdx, holder in BUNDLED:
        groups.setdefault(f"{spdx} License\n\n{holder}\n\n{MIT}", []).append(f"{name} ({url})")
    line = "=" * 78
    parts = ["Third-party software in the gleann release files\n\n"
             "Written by scripts/third_party_notices.py. gleann itself is under the MIT License (LICENSE)."]
    for text, names in sorted(groups.items(), key=lambda g: sorted(g[1])[0].lower()):
        text = "\n".join(l.rstrip() for l in text.splitlines())
        parts.append(line + "\n" + "\n".join(sorted(names, key=str.lower)) + "\n" + "-" * 78 + "\n" + text)
    pathlib.Path(out).write_text("\n\n".join(parts) + "\n")
    print(f"{out}: {sum(map(len, groups.values()))} parts, {len(groups)} licence texts")


if len(sys.argv) != 2:
    sys.exit(__doc__)
if sys.argv[1] == "--check":
    print(f"{len(go_licences())} Go modules, each with a licence file")
else:
    write(sys.argv[1])
