#!/usr/bin/env bash
# check-glibc-floor.sh FLOOR FILE_OR_DIR...
#
# Fails when an ELF file (or any ELF file under a directory) references a glibc
# symbol version newer than FLOOR (for example 2.35). Used by the release
# workflow so a Linux asset built on a too-new runner image never gets published.
# Statically linked files reference no GLIBC_ version and always pass.
set -euo pipefail

if [ "$#" -lt 2 ]; then
  echo "usage: $0 FLOOR FILE_OR_DIR..." >&2
  exit 2
fi
floor="$1"
shift
if ! [[ "$floor" =~ ^[0-9]+\.[0-9]+$ ]]; then
  echo "invalid floor '$floor' (want e.g. 2.35)" >&2
  exit 2
fi

files=()
for p in "$@"; do
  if [ -d "$p" ]; then
    while IFS= read -r f; do files+=("$f"); done < <(find "$p" -type f)
  elif [ -f "$p" ]; then
    files+=("$p")
  else
    echo "no such file or directory: $p" >&2
    exit 2
  fi
done

fail=0
checked=0
for f in "${files[@]}"; do
  # Only ELF files; skip headers, tarballs, scripts.
  if [ "$(head -c 4 "$f" | od -An -c | tr -d ' ')" != '177ELF' ]; then
    continue
  fi
  checked=$((checked + 1))
  # objdump -T lists dynamic symbols with their version; keep GLIBC_x.y only.
  max=$(objdump -T "$f" 2>/dev/null | grep -oE 'GLIBC_[0-9]+\.[0-9]+(\.[0-9]+)?' | sed 's/^GLIBC_//' | sort -V | tail -n 1 || true)
  if [ -z "$max" ]; then
    echo "ok   $f: no GLIBC version needs"
    continue
  fi
  highest=$(printf '%s\n%s\n' "$floor" "$max" | sort -V | tail -n 1)
  if [ "$highest" != "$floor" ]; then
    echo "::error::$f needs GLIBC_$max, above the floor GLIBC_$floor"
    objdump -T "$f" | grep -E "GLIBC_$max" | head -n 5 >&2 || true
    fail=1
  else
    echo "ok   $f: needs GLIBC_$max (floor $floor)"
  fi
done

if [ "$checked" -eq 0 ]; then
  echo "::error::no ELF files found to check in: $*"
  exit 1
fi
exit "$fail"
