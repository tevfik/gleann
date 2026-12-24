#!/usr/bin/env bash
# Check that a directory holds exactly the files a release must have, then
# write their SHA-256 sums to SHA256SUMS in it. A missing, unexpected or empty
# file is an error, so an incomplete release is never published.
#
# Usage: scripts/release-checksums.sh core|full <version> <directory>
#   core  the files built on Linux; the release is published with these
#   full  core plus the files built on macOS, which are added later
#
# The lists below must follow the build matrices of .github/workflows/release.yml
# (TestReleaseFileListMatchesWorkflow).
set -euo pipefail

if [ $# -ne 3 ] || { [ "$1" != core ] && [ "$1" != full ]; }; then
  echo "usage: $0 core|full <version> <directory>" >&2
  exit 2
fi
set_name=$1 v=$2 dir=$3

expected=(
  "THIRD_PARTY_NOTICES.txt"
  "gleann-$v-linux-amd64.tar.gz"
  "gleann-$v-linux-arm64.tar.gz"
  "gleann-$v-darwin-amd64.tar.gz"
  "gleann-$v-darwin-arm64.tar.gz"
  "gleann-$v-windows-amd64.zip"
  "gleann-$v-windows-arm64.zip"
  "gleann-eif-$v-linux-amd64.tar.gz"
  "gleann-eif-$v-linux-arm64.tar.gz"
  "kuzu-memory-export-$v-linux-amd64.tar.gz"
  "kuzu-memory-export-$v-linux-arm64.tar.gz"
)
if [ "$set_name" = full ]; then
  expected+=(
    "gleann-eif-$v-darwin-arm64.tar.gz"
    "kuzu-memory-export-$v-darwin-arm64.tar.gz"
  )
fi

cd "$dir"
rm -f SHA256SUMS

bad=0
for f in "${expected[@]}"; do
  if [ ! -f "$f" ]; then
    echo "error: missing release file: $f" >&2
    bad=1
  elif [ ! -s "$f" ]; then
    echo "error: empty release file: $f" >&2
    bad=1
  fi
done
for f in *; do
  [ -e "$f" ] || continue
  case " ${expected[*]} " in
    *" $f "*) ;;
    *) echo "error: unexpected release file: $f" >&2; bad=1 ;;
  esac
done
[ "$bad" -eq 0 ] || exit 1

if command -v sha256sum >/dev/null 2>&1; then
  sha256sum "${expected[@]}" > SHA256SUMS
else
  shasum -a 256 "${expected[@]}" > SHA256SUMS
fi
echo "SHA256SUMS written for ${#expected[@]} files ($set_name)"
