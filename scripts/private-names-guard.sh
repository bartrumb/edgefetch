#!/usr/bin/env bash
# Private-names guard: fails when a change adds text matching any maintainer-held pattern.
#
# Usage: scripts/private-names-guard.sh <base> <head>
#
# Patterns come from the PRIVATE_NAME_PATTERNS environment variable (CI: the repository secret of the same name):
# one extended regular expression per line, matched case-insensitively. Blank lines and lines starting with `#`
# are ignored. The patterns are never printed, and neither is the matching text: the script reports only
# file:line for added lines, the path for matching file names, and the commit SHA for matching commit messages.
#
# Checked: lines added between merge-base(<base>, <head>) and <head>, the paths of added, changed or renamed files,
# and the messages of the commits in <base>..<head>. With PRIVATE_NAME_PATTERNS unset or empty (fork pull requests
# get no secrets) it prints a notice and exits 0.
set -euo pipefail
set +x

if [ "$#" -ne 2 ]; then
  echo "usage: $0 <base> <head>" >&2
  exit 2
fi
base_ref=$1
head_ref=$2

if [ -z "${PRIVATE_NAME_PATTERNS:-}" ]; then
  echo "::notice::PRIVATE_NAME_PATTERNS is not set (fork pull request or local run); skipping the private-names check."
  exit 0
fi

umask 077
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# Strip CRs, trim, and drop blank and comment lines: an empty pattern would match every line.
printf '%s\n' "$PRIVATE_NAME_PATTERNS" | tr -d '\r' |
  sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' |
  { grep -v -e '^$' -e '^#' || true; } > "$work/patterns"
unset PRIVATE_NAME_PATTERNS
if [ ! -s "$work/patterns" ]; then
  echo "::notice::PRIVATE_NAME_PATTERNS has no patterns; skipping the private-names check."
  exit 0
fi
echo "Checking $(wc -l < "$work/patterns") private-name pattern(s) against ${base_ref}..${head_ref}."

# grep exit status: 0 = match, 1 = no match, anything else = error (for example an invalid pattern). Errors fail the
# check; grep's error text names the problem but not the pattern.
match_lines() { # match_lines <file>: writes the 1-based numbers of matching lines in <file> to $work/nums, never their text
  local rc=0
  grep -n -a -i -E -f "$work/patterns" "$1" > "$work/hits" || rc=$?
  if [ "$rc" -gt 1 ]; then
    echo "::error::grep failed (exit $rc); check that each PRIVATE_NAME_PATTERNS line is a valid extended regex."
    exit 2
  fi
  cut -d: -f1 "$work/hits" > "$work/nums"
}

if [ "$base_ref" = "4b825dc642cb6eb9a060e54bf8d69288fbee4904" ]; then
  from=$base_ref # the empty tree: check everything in <head>
else
  from=$(git merge-base "$base_ref" "$head_ref")
fi
found=0

# 1. Added lines. The awk pass writes each added line's text to `content` and its file:line to `locations`, line for
# line, so a grep hit in `content` maps back to a location without printing the text.
git -c core.quotePath=false diff --no-color --no-ext-diff --no-renames -U0 "$from" "$head_ref" |
  awk -v content="$work/content" -v locations="$work/locations" '
    /^diff --git / { in_hunk = 0; file = ""; next }
    !in_hunk && /^\+\+\+ / { file = substr($0, 5); sub(/^b\//, "", file); next }
    /^@@ / {
      in_hunk = 1
      match($0, /\+[0-9]+/)
      line = substr($0, RSTART + 1, RLENGTH - 1) + 0
      next
    }
    in_hunk && /^\+/ {
      if (file != "/dev/null") { print substr($0, 2) > content; print file ":" line > locations }
      line++
    }
  '
touch "$work/content" "$work/locations"
match_lines "$work/content"
while read -r n; do
  loc=$(sed -n "${n}p" "$work/locations")
  echo "::error file=${loc%:*},line=${loc##*:}::Added line matches a private-name pattern: ${loc}"
  found=1
done < "$work/nums"

# 2. File names (added, changed or renamed paths).
git -c core.quotePath=false diff --name-only --no-renames "$from" "$head_ref" > "$work/paths"
match_lines "$work/paths"
while read -r n; do
  echo "::error::File path matches a private-name pattern: $(sed -n "${n}p" "$work/paths")"
  found=1
done < "$work/nums"

# 3. Commit messages.
if [ "$base_ref" != "4b825dc642cb6eb9a060e54bf8d69288fbee4904" ]; then
  for sha in $(git rev-list "${base_ref}..${head_ref}"); do
    git log -1 --format=%B "$sha" > "$work/message"
    match_lines "$work/message"
    if [ -s "$work/nums" ]; then
      echo "::error::Commit message matches a private-name pattern: ${sha}"
      found=1
    fi
  done
fi

if [ "$found" -ne 0 ]; then
  echo "Private-name matches found (locations above). Remove them, or for commit messages reword the commits."
  exit 1
fi
echo "No private-name matches."
