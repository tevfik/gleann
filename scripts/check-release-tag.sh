#!/usr/bin/env bash
# Refuse a release tag that was put on the wrong commit: the tagged commit must
# be on the main branch and CHANGELOG.md must have a section for the version.
#
# Usage: scripts/check-release-tag.sh <tag> [main-ref]
#   main-ref  default: origin/main (needs a checkout with full history)
set -euo pipefail

if [ $# -lt 1 ] || [ -z "$1" ]; then
  echo "usage: $0 <tag> [main-ref]" >&2
  exit 2
fi
tag=$1 main=${2:-origin/main}
here=$(cd "$(dirname "$0")" && pwd)

if [[ ! "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "error: $tag is not a version tag (vX.Y.Z)" >&2
  exit 1
fi
commit=$(git rev-parse --verify --quiet "refs/tags/$tag^{commit}") || {
  echo "error: tag $tag does not exist in this checkout" >&2
  exit 1
}
git rev-parse --verify --quiet "$main^{commit}" >/dev/null || {
  echo "error: $main does not exist in this checkout" >&2
  exit 1
}
if ! git merge-base --is-ancestor "$commit" "$main"; then
  echo "error: $tag ($commit) is not on $main; merge the commit first, then tag it" >&2
  exit 1
fi
changelog=$(mktemp)
trap 'rm -f "$changelog"' EXIT
git show "$commit:CHANGELOG.md" > "$changelog"
if ! python3 "$here/extract_changelog.py" "$changelog" "$tag" >/dev/null; then
  echo "error: CHANGELOG.md has no section for $tag at the tagged commit" >&2
  exit 1
fi
echo "$tag ($commit) is on $main and has a CHANGELOG section"
