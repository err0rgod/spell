#!/usr/bin/env bash
# Publish per-tool spellbook packs and the pack manifest to the GitHub release
# for the given tag. The release workflow calls this as part of a tag build.
#
# Usage: scripts/publish-packs.sh <tag>
# Environment: GH_TOKEN or gh auth, GITHUB_REPOSITORY.
set -euo pipefail

TAG="${1:-${GITHUB_REF_NAME:-}}"
if [ -z "$TAG" ]; then
  echo "usage: $0 <tag>" >&2
  exit 2
fi
REPO="${GITHUB_REPOSITORY:-err0rgod/spell}"

cd "$(dirname "$0")/.."

echo "== verifying packs =="
go run ./tools/spellgen -check

echo "== collecting assets =="
ASSETS="spellbookdata/packs.json"
for f in spellbookdata/packs/*.db.gz; do
  ASSETS="$ASSETS $f"
done
echo "$ASSETS"

# Ensure the release exists, creating it if this is the first upload.
if ! gh release view "$TAG" --repo "$REPO" >/dev/null 2>&1; then
  gh release create "$TAG" --repo "$REPO" --title "spell $TAG" --generate-notes --verify-tag
fi

echo "== uploading packs to release $TAG =="
# Upload packs first, then the manifest last so consumers never see a
# manifest that references files that are not published yet.
PACK_ASSETS=""
for f in spellbookdata/packs/*.db.gz; do
  PACK_ASSETS="$PACK_ASSETS $f"
done
gh release upload "$TAG" --repo "$REPO" --clobber $PACK_ASSETS
gh release upload "$TAG" --repo "$REPO" --clobber spellbookdata/packs.json
echo "published packs and manifest to release $TAG"
