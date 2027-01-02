#!/usr/bin/env bash
# Open the release pull request for the next version.
#
#   bash scripts/release-cut.sh <patch|minor|major|X.Y.Z> [--date YYYY-MM-DD] [--no-bench]
#
# Run by the maintainer, in the same OS environment that created the repo's worktrees (see scripts/regen-pr.sh for
# why). Needs Go, Node 22/npm, and `gh` authenticated as the maintainer (bartrumb): a pull request opened with
# GITHUB_TOKEN starts no checks, so CI cannot open this one. docs/RELEASING.md describes the whole release.
#
# Steps: fetch origin/main and the tags; stop if a release/ pull request is already open; add a temporary worktree at
# origin/main; run scripts/generate.sh there and stop if main's generated files are stale (a release pull request may
# not carry generated files: land them first with scripts/regen-pr.sh); work out the next version and create branch
# release/vX.Y.Z (stop if it or tag vX.Y.Z already exists on the remote); `release-version.mjs bump`; copy
# CHANGELOG.md to addon/CHANGELOG.md; build edgefetch from the bumped tree and rerun bench/real-pages.mjs --write so
# bench/REAL-PAGES.md is stamped with the new version; `release-version.mjs check`; commit the changed tracked files
# (signed off) as "chore(release): vX.Y.Z"; push the new branch (never force) and `gh pr create`. The temporary
# worktree, the local branch and the benchmark binary are removed on exit.
#
# --date sets the changelog section's date (default: today, UTC).
# --no-bench skips the benchmark, which reads 22 live pages and needs @mozilla/readability and linkedom (see the top
# of bench/real-pages.mjs). The "Release preflight" check on the pull request then fails until REAL-PAGES.md is
# re-stamped on the branch by hand.
#
# The benchmark exits 3 and writes nothing when a page gets no answer from the site (a transport error: connect, TLS,
# timeout), because that is a failed measurement and not a result. This script then stops before it commits or pushes.
# Fix the cause and run it again, or pass --no-bench. A page the site answered with an HTTP error status or refused in
# robots.txt is a result and does not stop the release.
#
# The script drafts the changelog; it does not review it. Checking every bullet against the code stays with the
# maintainer (AGENTS.md rule 10), as do merging the pull request and tagging (scripts/release-tag.sh).
set -euo pipefail

usage() { sed -n '2,5p' "$0"; }
die() { echo "release-cut: $*" >&2; exit 1; }

spec="" date_arg="" bench=1
while [ $# -gt 0 ]; do
  case "$1" in
    --date)
      [ $# -ge 2 ] || die "--date requires YYYY-MM-DD"
      date_arg="$2"; shift ;;
    --no-bench) bench=0 ;;
    -h|--help) usage; exit 0 ;;
    -*) usage >&2; die "unknown option: $1" ;;
    *)
      [ -z "$spec" ] || die "expected one version argument, got \"$spec\" and \"$1\""
      spec="$1" ;;
  esac
  shift
done
if ! [[ "$spec" =~ ^(patch|minor|major|[0-9]+\.[0-9]+\.[0-9]+)$ ]]; then
  usage >&2
  die "the version argument must be patch, minor, major or X.Y.Z"
fi
if [ -n "$date_arg" ] && ! [[ "$date_arg" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}$ ]]; then die "--date must be YYYY-MM-DD"; fi

for tool in gh git node npm; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool is required"
done
if [ "$bench" = 1 ]; then
  command -v go >/dev/null 2>&1 || die "go is required to build the binary the benchmark runs (or pass --no-bench)"
fi
# bench/real-pages.mjs reads READABILITY_DIR inside node. In Git Bash a bare /tmp path means something else to node
# (C:\tmp) than to the shell, so hand node a path both agree on.
READABILITY_DIR="${READABILITY_DIR:-${TMPDIR:-/tmp}/readability-bench}"
if command -v cygpath >/dev/null 2>&1; then READABILITY_DIR="$(cygpath -m "$READABILITY_DIR")"; fi
export READABILITY_DIR

readability_hint() {
  cat >&2 <<HINT
Install @mozilla/readability and linkedom in ${READABILITY_DIR}, then rerun:
  mkdir -p "${READABILITY_DIR}" && npm --prefix "${READABILITY_DIR}" init -y && npm --prefix "${READABILITY_DIR}" install @mozilla/readability linkedom
Or pass --no-bench and re-stamp bench/REAL-PAGES.md on the release branch yourself.
HINT
}
# bench/real-pages.mjs refuses --write without its Readability baseline. Look for it the way the bench does, before
# the slow steps, instead of finding out after the build.
if [ "$bench" = 1 ] && ! node -e 'const r = require("node:module").createRequire(require("node:path").join(process.env.READABILITY_DIR, "package.json")); r("@mozilla/readability"); r("linkedom");' >/dev/null 2>&1; then
  echo "release-cut: the benchmark's Readability baseline is not installed." >&2
  readability_hint
  exit 1
fi

repo="$(git rev-parse --show-toplevel)"
cd "$repo"

git fetch --quiet --tags origin main
sha="$(git rev-parse --short origin/main)"

open_pr="$(gh pr list --state open --base main --limit 100 --json number,headRefName \
  --jq '[.[] | select(.headRefName | startswith("release/"))][0] | if . then "#\(.number) (\(.headRefName))" else empty end')"
if [ -n "$open_pr" ]; then die "a release pull request is already open: ${open_pr}. Merge or close it first."; fi

wt="$(mktemp -d "${TMPDIR:-/tmp}/edgefetch-release.XXXXXX")"
bindir="$(mktemp -d "${TMPDIR:-/tmp}/edgefetch-release-bin.XXXXXX")"
branch=""
cleanup() {
  cd "$repo"
  rm -rf "$bindir"
  # Never run a global `git worktree prune` here: it unregisters other live worktrees (see scripts/regen-pr.sh).
  if ! git worktree remove --force "$wt" >/dev/null 2>&1; then
    admin="$(git rev-parse --git-path "worktrees/$(basename "$wt")" 2>/dev/null || true)"
    rm -rf "$wt"
    if [ -n "$admin" ] && [ -d "$admin" ]; then rm -rf "$admin"; fi
  fi
  if [ -n "$branch" ]; then git branch -D "$branch" >/dev/null 2>&1 || true; fi
}
trap cleanup EXIT

git worktree add --quiet --detach "$wt" origin/main
cd "$wt"

(cd hub && npm ci --ignore-scripts --no-audit --no-fund --loglevel=error)
bash scripts/generate.sh
specs=() # no mapfile: macOS ships bash 3.2
while IFS= read -r spec_line; do specs+=("$spec_line"); done < <(bash scripts/generate.sh --list)
stale="$(git status --porcelain --untracked-files=all -- "${specs[@]}")"
if [ -n "$stale" ]; then
  echo "$stale" >&2
  die "generated files on origin/main (${sha}) are stale, and a release pull request may not carry them. Run \`bash scripts/regen-pr.sh\`, merge that pull request, then rerun."
fi

versions="$(node --input-type=module -e 'import { currentVersion, nextVersion } from "./scripts/release-version.mjs"; const from = currentVersion(); console.log(from + " " + nextVersion(from, process.argv[1]));' "$spec")"
from="${versions%% *}"
version="${versions##* }"
if ! [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then die "could not work out the next version from \"${versions}\""; fi
tag="v${version}"
new_branch="release/${tag}"
if git ls-remote --exit-code --heads origin "refs/heads/${new_branch}" >/dev/null 2>&1; then
  die "branch ${new_branch} already exists on origin. Delete it, or pick another version."
fi
if git ls-remote --exit-code --tags origin "refs/tags/${tag}" >/dev/null 2>&1; then
  die "tag ${tag} already exists on origin."
fi
if git rev-parse -q --verify "refs/heads/${new_branch}" >/dev/null; then
  die "a local branch ${new_branch} already exists and origin has none. Check it for unpushed work, delete it, then rerun."
fi
git checkout --quiet -b "$new_branch"
branch="$new_branch"

echo "Cutting ${tag} (from ${from}) on origin/main ${sha}."
bump_args=(bump "$spec")
if [ -n "$date_arg" ]; then bump_args+=(--date "$date_arg"); fi
node scripts/release-version.mjs "${bump_args[@]}"
cp CHANGELOG.md addon/CHANGELOG.md

if [ "$bench" = 1 ]; then
  bin="${bindir}/edgefetch$(go env GOEXE)"
  CGO_ENABLED=0 go build -trimpath -o "$bin" ./cmd/edgefetch
  echo "Running bench/real-pages.mjs against 22 live pages (a few minutes)."
  rc=0
  node bench/real-pages.mjs --bin "$bin" --write || rc=$?
  if [ "$rc" = 2 ]; then readability_hint; fi
  if [ "$rc" = 3 ]; then
    die "the benchmark got no answer from the pages listed above (transport errors are not results), so bench/REAL-PAGES.md was not written; nothing was pushed. Fix the cause and rerun, or pass --no-bench and re-stamp the file on the release branch."
  fi
  if [ "$rc" != 0 ]; then die "bench/real-pages.mjs failed (exit ${rc}); nothing was pushed."; fi
  grep -Fq "edgefetch ${version}," bench/REAL-PAGES.md ||
    die "bench/REAL-PAGES.md is not stamped \"edgefetch ${version},\" after the benchmark; nothing was pushed."
else
  echo "warning: --no-bench: bench/REAL-PAGES.md still names ${from}. The \"release-preflight\" check on the pull" >&2
  echo "warning: request will fail until you run \`node bench/real-pages.mjs --bin <edgefetch ${version}> --write\` on" >&2
  echo "warning: ${new_branch} and push the result." >&2
fi

node scripts/release-version.mjs check

git add -u
if [ -n "$(git diff --cached --name-only -- "${specs[@]}")" ]; then
  git diff --cached --name-only -- "${specs[@]}" >&2
  die "the bump changed generated files, which a release pull request may not carry; nothing was pushed."
fi
git diff --cached --stat
git commit -s -q -m "chore(release): ${tag}"
git push --quiet origin "HEAD:refs/heads/${new_branch}"

bench_line="- [ ] \`bench/REAL-PAGES.md\` is stamped \`edgefetch ${version}\` with today's run."
if [ "$bench" = 0 ]; then
  bench_line="- [ ] **Not done yet (--no-bench):** rebuild and run \`node bench/real-pages.mjs --bin <path> --write\` so \`bench/REAL-PAGES.md\` is stamped \`edgefetch ${version}\`."
fi
pr_url="$(gh pr create --base main --head "$new_branch" --title "chore(release): ${tag}" --body "Version bump ${from} -> ${version}, cut from origin/main ${sha} by \`scripts/release-cut.sh\`. The changelog section is a draft.

- [ ] Every bullet of the \`## [${version}]\` section in \`CHANGELOG.md\` is checked against the code and its witness test (AGENTS.md rule 10).
- [ ] After changelog edits: \`cp CHANGELOG.md addon/CHANGELOG.md\`.
${bench_line}
- [ ] Merge when CI and \`release-preflight\` are green.
- [ ] Then run \`bash scripts/release-tag.sh\`.

See \`docs/RELEASING.md\`.")"

echo
echo "Release pull request: ${pr_url}"
echo "To review and edit the changelog on the branch:"
echo "  git fetch origin ${new_branch} && git checkout ${new_branch}"
echo "  # edit CHANGELOG.md, then: cp CHANGELOG.md addon/CHANGELOG.md && git commit -s -am 'docs(changelog): review ${tag}' && git push"
echo "After it merges: bash scripts/release-tag.sh"
