#!/usr/bin/env bash
# Fail a pull request that changes generated files (the pathspecs in scripts/generate.sh --list).
#   bash scripts/generated-guard.sh <base-sha> <head-sha>
#
# A generated file passes if the head's copy matches the merge base (untouched) or the base tip (a copy of main's
# current file, which merges cleanly). Anything else would conflict with the next adapter change on main.
set -euo pipefail
base="$1"
head="$2"
mapfile -t specs < <(bash "$(dirname "$0")/generate.sh" --list)
mb="$(git merge-base "$base" "$head")"

blob() { git rev-parse --verify --quiet "$1:$2" || echo absent; }

bad=()
while IFS= read -r f; do
  [ -n "$f" ] || continue
  if [ "$(blob "$head" "$f")" != "$(blob "$base" "$f")" ]; then
    bad+=("$f")
  fi
done < <(git diff --name-only "$mb" "$head" -- "${specs[@]}")

if [ "${#bad[@]}" -gt 0 ]; then
  echo "::error::This pull request changes generated files. CI regenerates them, and a bot commits them to main after merge."
  echo "Drop them from the branch:"
  echo "  git fetch origin main && git restore --source=origin/main --staged --worktree -- \$(bash scripts/generate.sh --list) && git commit -s -m 'chore: drop generated files'"
  echo "Changed generated files:"
  printf '  %s\n' "${bad[@]}"
  exit 1
fi
echo "No generated files changed."
