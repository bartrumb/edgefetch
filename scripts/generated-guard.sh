#!/usr/bin/env bash
# Fail a pull request that changes generated files (the pathspecs in scripts/generate.sh --list).
#   bash scripts/generated-guard.sh <base-sha> <head-sha>
#
# A generated file passes if the head's copy matches the merge base (untouched) or the base tip (a copy of main's
# current file, which merges cleanly). Anything else would conflict with the next adapter change on main.
#
# Exception: the maintainer's regen pull requests (scripts/regen-pr.sh), whose head branch starts with chore/regen- and
# whose author is bartrumb, exist to change generated files. CI passes both through the environment (PR_HEAD_REF,
# PR_AUTHOR); the go job's freshness step then proves such a branch commits exactly the regenerated output.
set -euo pipefail
base="$1"
head="$2"

if [[ "${PR_HEAD_REF:-}" == chore/regen-* ]] && [ "${PR_AUTHOR:-}" = "bartrumb" ]; then
  echo "Regen pull request (${PR_HEAD_REF} by ${PR_AUTHOR}): generated-file changes allowed."
  exit 0
fi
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
  echo "::error::This pull request changes generated files. CI regenerates them, and the maintainer lands them on main through a chore/regen- pull request (scripts/regen-pr.sh)."
  echo "Drop them from the branch:"
  echo "  git fetch origin main && git restore --source=origin/main --staged --worktree -- \$(bash scripts/generate.sh --list) && git commit -s -m 'chore: drop generated files'"
  echo "Changed generated files:"
  printf '  %s\n' "${bad[@]}"
  exit 1
fi
echo "No generated files changed."
