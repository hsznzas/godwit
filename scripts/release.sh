#!/bin/sh
# Builds the version in mygo.config.ts for this Mac, signs it for the updater
# and uploads it to a draft GitHub release (docs/adr/0074). Publishing the draft
# offers it to every installed copy.
#
#   scripts/release.sh [path to mygo-update.key]
set -eu
cd "$(dirname "$0")/.."

key=${1:-"$HOME/Library/Application Support/mygo/update-keys/mygo-update.key"}
[ -f "$key" ] || { echo "release: no update key at $key" >&2; exit 1; }
[ "$(uname -sm)" = "Darwin arm64" ] || { echo "release: build on a Mac with Apple silicon" >&2; exit 1; }
[ -z "$(git status --porcelain)" ] || { echo "release: commit or set aside your changes first" >&2; exit 1; }

version=$(sed -n 's/^  version: "\([^"]*\)".*/\1/p' mygo.config.ts)
git fetch --quiet origin main
[ "$(git rev-parse HEAD)" = "$(git rev-parse origin/main)" ] || { echo "release: HEAD is not what origin/main has" >&2; exit 1; }
if state=$(gh release view "v$version" -R hsznzas/godwit --json isDraft --jq .isDraft 2>/dev/null) && [ "$state" = false ]; then
  echo "release: v$version is already published; raise the version" >&2
  exit 1
fi

# The first build has no key: it runs the web build, whose packages' scripts
# would otherwise have the key in their environment.
mise run web:install
mise run native:translate
mise run native:apple-intelligence
mise run native:guard-coreml
mise exec -- go tool mygo build -platform darwin/arm64 -skip-dmg -skip-notarize
MYGO_UPDATER_PRIVATE_KEY=$(cat "$key")
export MYGO_UPDATER_PRIVATE_KEY
mise exec -- go tool mygo build -platform darwin/arm64 -skip-notarize -skip-build-command -upload

echo "Draft v$version is ready. Publish it with:"
echo "  gh release edit v$version -R hsznzas/godwit --draft=false --latest"
