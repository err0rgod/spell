#!/usr/bin/env bash
# Publish per-tool spellbook packs and the pack manifest to the GitHub release
# for the given tag. The release workflow performs the same steps on every tag
# build; this script is for manual repair or re-publication.
#
# Usage: scripts/publish-packs.sh <tag>
# Environment: GH_TOKEN or gh auth, GITHUB_REPOSITORY. When
# SPELL_PACK_SIGNING_KEY is set (base64 or hex Ed25519 seed), the published
# packs.json is signed with tools/signpacks and packs.json.sig is uploaded too.
set -euo pipefail

TAG="${1:-${GITHUB_REF_NAME:-}}"
if [ -z "$TAG" ]; then
  echo "usage: $0 <tag>" >&2
  exit 2
fi
REPO="${GITHUB_REPOSITORY:-spell-cli/spell}"

cd "$(dirname "$0")/.."

echo "== verifying packs =="
go run ./tools/spellgen -check

shopt -s nullglob
PACKS=(spellbookdata/packs/*.db.gz)
if [ "${#PACKS[@]}" -eq 0 ]; then
  echo "no pack files found under spellbookdata/packs" >&2
  exit 1
fi
if [ ! -f spellbookdata/packs.json ]; then
  echo "spellbookdata/packs.json is missing; run go run ./tools/spellgen" >&2
  exit 1
fi

if ! gh release view "$TAG" --repo "$REPO" >/dev/null 2>&1; then
  gh release create "$TAG" --repo "$REPO" --title "spell $TAG" --generate-notes --verify-tag
fi

echo "== uploading ${#PACKS[@]} packs to release $TAG =="
# Upload packs first, then the manifest last so consumers never see a
# manifest that references files that are not published yet.
gh release upload "$TAG" --repo "$REPO" --clobber "${PACKS[@]}"
gh release upload "$TAG" --repo "$REPO" --clobber "spellbookdata/packs.json"
if [ -n "${SPELL_PACK_SIGNING_KEY:-}" ]; then
  echo "== signing manifest =="
  go run ./tools/signpacks spellbookdata/packs.json
  gh release upload "$TAG" --repo "$REPO" --clobber "spellbookdata/packs.json.sig"
  rm -f spellbookdata/packs.json.sig
  echo "published manifest signature packs.json.sig to release $TAG"
else
  echo "SPELL_PACK_SIGNING_KEY is not set; skipping manifest signature"
fi
echo "published packs and manifest to release $TAG"
