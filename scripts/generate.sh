#!/usr/bin/env bash
# Regenerate every committed generated file to a fixed point, or list their pathspecs.
#
#   bash scripts/generate.sh          regenerate (needs Go, and `npm ci` in hub/)
#   bash scripts/generate.sh --list   print the generated pathspecs, one per line
#
# Pull requests do not commit these files. CI regenerates them before it tests a pull request, so adapter pull requests
# stop conflicting with each other on compiled.json and the inventory. Fresh copies reach main only through the
# maintainer's chore/regen-<sha> pull requests (scripts/regen-pr.sh); the "Report stale generated files" workflow warns
# after each push to main when one is due. To drop generated changes from a branch:
#   git fetch origin main && git restore --source=origin/main --staged --worktree -- $(bash scripts/generate.sh --list)
# (restore also removes generated files the branch added, such as a new adapter's README.)
set -euo pipefail

GENERATED_PATHSPECS=(
  'internal/extract/manifests/compiled.json'
  'internal/extract/manifests/compiled.json.gz'
  'internal/websearch/providers/compiled.json'
  'docs/adapters/adapter.schema.json'
  'docs/adapters/INVENTORY.json'
  'docs/adapters/INVENTORY.md'
  ':(glob)internal/extract/adapters/**/README.md'
)

if [ "${1:-}" = "--list" ]; then
  printf '%s\n' "${GENERATED_PATHSPECS[@]}"
  exit 0
fi

cd "$(git rev-parse --show-toplevel)"

state() {
  # Untracked new READMEs count too, so a brand-new adapter's README is generated before the fixed point is declared.
  {
    git status --porcelain --untracked-files=all -- "${GENERATED_PATHSPECS[@]}"
    git diff --no-ext-diff --binary -- "${GENERATED_PATHSPECS[@]}"
  } | sha256sum
}

# READMEs read the inventory and the inventory reads compiled.json, so run the pair until nothing moves.
for pass in 1 2 3 4; do
  before="$(state)"
  (cd hub && node scripts/compile-manifests.mjs && node scripts/compile-search-providers.mjs) >/dev/null
  go run ./cmd/adapterinv >/dev/null
  if [ "$before" = "$(state)" ]; then
    echo "generate: fixed point after pass $pass"
    exit 0
  fi
done
echo "generate: no fixed point after 4 passes" >&2
exit 1
