#!/usr/bin/env bash
# Tag the merged release commit on main and push the tag, which starts the release.
#
#   bash scripts/release-tag.sh [--yes] [--skip-preflight-run]
#
# Run by the maintainer after the release pull request (scripts/release-cut.sh) has merged. `v*` tags are admin-only,
# so this cannot run in CI. Needs git and `gh` authenticated as the maintainer. docs/RELEASING.md describes the whole
# release.
#
# It only ever tags the head of origin/main, and only when all of these hold:
#   - that commit's subject starts with "chore(release): vX.Y.Z" or "release: vX.Y.Z", where X.Y.Z is the version in
#     addon/config.yaml at that commit;
#   - tag vX.Y.Z exists neither locally nor on origin;
#   - every workflow the merge started on the commit has finished, and none failed (success, skipped and neutral pass);
#   - the "Release preflight" workflow, started here on main, passes on that same commit, and main has not moved
#     meanwhile (--skip-preflight-run leaves this out, for when the workflow itself is broken or was already run);
#   - you type the tag name when asked (--yes leaves this out; without a terminal and without --yes it stops).
# Then it creates the annotated tag and pushes that one ref, never with --force.
set -euo pipefail

usage() { sed -n '2,5p' "$0"; }
die() { echo "release-tag: $*" >&2; exit 1; }

yes=0 preflight_run=1
while [ $# -gt 0 ]; do
  case "$1" in
    --yes) yes=1 ;;
    --skip-preflight-run) preflight_run=0 ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; die "unknown option: $1" ;;
  esac
  shift
done

for tool in gh git; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool is required"
done

repo="$(git rev-parse --show-toplevel)"
cd "$repo"

git fetch --quiet --tags origin main
sha="$(git rev-parse origin/main)"
subject="$(git log -1 --format=%s "$sha")"

version="$(git show "${sha}:addon/config.yaml" | sed -n 's/^version:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
if ! [[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  die "addon/config.yaml at origin/main (${sha}) has no version: \"X.Y.Z\" line"
fi
tag="v${version}"

# The version must end where the subject's version ends: "v2.9.3" must not accept a "v2.9.36" commit.
subject_re="^(chore\(release\)|release): v${version//./\\.}( .*)?\$"
if ! [[ "$subject" =~ $subject_re ]]; then
  die "the head of origin/main is not the ${tag} release commit: ${sha:0:9} \"${subject}\". Merge the release pull request first; this script tags nothing else."
fi

if git rev-parse -q --verify "refs/tags/${tag}" >/dev/null; then die "tag ${tag} already exists locally"; fi
rc=0
git ls-remote --exit-code --tags origin "refs/tags/${tag}" >/dev/null 2>&1 || rc=$?
case "$rc" in
  0) die "tag ${tag} already exists on origin" ;;
  2) ;; # ls-remote --exit-code: no matching ref
  *) die "could not list tags on origin (git ls-remote exit ${rc})" ;;
esac

# require_checks_passed: the workflows the merge to main started on $sha all finished and none failed. Only push-event
# runs count: scheduled and hand-started workflows also attach to whatever commit heads main, and their result says
# nothing about this commit (and an earlier failed preflight run must not block a rerun).
require_checks_passed() {
  local runs pending failed
  runs="$(gh run list --commit "$sha" --event push --limit 100 --json status,conclusion,workflowName \
    --jq '.[] | [.status, (if (.conclusion // "") == "" then "none" else .conclusion end), .workflowName] | @tsv' | tr -d '\r')"
  if ! printf '%s\n' "$runs" | awk -F '\t' '$3 == "CI" { found = 1 } END { exit !found }'; then
    die "the CI workflow has not started on ${sha:0:9} yet; wait for it, then rerun."
  fi
  pending="$(printf '%s\n' "$runs" | awk -F '\t' '$1 != "completed" { print "  " $3 " (" $1 ")" }')"
  failed="$(printf '%s\n' "$runs" |
    awk -F '\t' '$1 == "completed" && $2 != "success" && $2 != "skipped" && $2 != "neutral" { print "  " $3 " (" $2 ")" }')"
  if [ -n "$failed" ]; then
    printf 'release-tag: workflows that did not pass on %s:\n%s\n' "${sha:0:9}" "$failed" >&2
  fi
  if [ -n "$pending" ]; then
    printf 'release-tag: workflows still running on %s:\n%s\n' "${sha:0:9}" "$pending" >&2
  fi
  if [ -n "$failed" ]; then die "fix the failed workflows (do not rerun a failed job without fixing its cause), then rerun."; fi
  if [ -n "$pending" ]; then die "wait for the workflows to finish, then rerun."; fi
  echo "All $(printf '%s\n' "$runs" | wc -l | tr -d ' ') workflows the merge started on ${sha:0:9} passed."
}
require_checks_passed

workflow="release-preflight.yml"
preflight_run_ids() {
  gh run list --workflow "$workflow" --event workflow_dispatch --commit "$sha" --limit 50 --json databaseId \
    --jq '.[].databaseId' | tr -d '\r'
}
if [ "$preflight_run" = 1 ]; then
  before="$(preflight_run_ids)"
  gh workflow run "$workflow" --ref main
  # `gh workflow run` does not say which run it started. Take the workflow_dispatch run on this commit that was not
  # there before. If main moved between the fetch and the dispatch, no run appears for this commit.
  run_id=""
  for _ in 1 2 3 4 5 6 7 8 9 10 11 12; do
    sleep 5
    run_id="$(preflight_run_ids | grep -v -x -F -e "${before:-none}" | head -n 1 || true)"
    if [ -n "$run_id" ]; then break; fi
  done
  if [ -z "$run_id" ]; then
    die "started ${workflow} on main, but no run appeared for ${sha:0:9} within a minute. main may have moved; rerun."
  fi
  echo "Waiting for Release preflight run ${run_id} on ${sha:0:9}."
  gh run watch "$run_id" --exit-status --interval 15 ||
    die "Release preflight failed on ${sha:0:9}: gh run view ${run_id} --log-failed"
  git fetch --quiet origin main
  if [ "$(git rev-parse origin/main)" != "$sha" ]; then
    die "origin/main moved while the preflight ran; ${sha:0:9} is no longer its head. Nothing was tagged."
  fi
else
  echo "Skipping the Release preflight run (--skip-preflight-run)."
fi

echo
echo "Tag:     ${tag}"
echo "Commit:  ${sha}"
echo "Subject: ${subject}"
if [ "$yes" = 0 ]; then
  # Read from the terminal, not stdin, so piped input cannot confirm a release.
  if ! { exec 3<>/dev/tty; } 2>/dev/null; then
    die "no terminal to confirm on. Rerun in a terminal, or pass --yes."
  fi
  printf 'Pushing this tag publishes the signed release and its images. Type %s to continue: ' "$tag" >&3
  answer=""
  IFS= read -r answer <&3 || true
  exec 3>&-
  if [ "$answer" != "$tag" ]; then die "\"${answer}\" is not ${tag}. Nothing was tagged."; fi
fi

git tag -a "$tag" -m "EdgeFetch ${tag}" "$sha"
if ! git push origin "refs/tags/${tag}"; then
  # Keep local and remote in step: a local-only tag would make the next run stop at "already exists locally".
  git tag -d "$tag" >/dev/null
  die "could not push ${tag}; the local tag was removed. Nothing was released."
fi

cat <<EOF

Pushed ${tag} at ${sha:0:9}. The tag starts:
  - release.yml       GoReleaser archives, signed checksums.txt and release-manifest.json, GHCR images
                      edgefetch-agent:{${version},latest,${version}-lite,lite} and edgefetch:{${version},latest},
                      and the MCP registry entry io.github.bartrumb/edgefetch
  - addon-ghcr.yml    ghcr.io/bartrumb/edgefetch-addon-{amd64,aarch64}:${version}
  - deploy-hub.yml    tests and a dry run only, unless the repository variable DEPLOY_HUB is "true"
Still to do by hand:
  - deploy the hub:   gh workflow run deploy-hub.yml --ref ${tag}
  - sync the site:    in bartrumb/edgefetch-site, once the release is published (docs/RELEASING.md)
The Homebrew tap updates itself within six hours, and worker nodes update themselves.
Watch them:  gh run list --limit 10
The "Verify release" workflow runs when the release workflow finishes and checks what was published.
To run it by hand:  gh workflow run verify-release.yml   (or locally: node scripts/verify-release.mjs --tag ${tag})
EOF
