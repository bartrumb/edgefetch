# Releasing

A release is three commands, run by the maintainer from a checkout of this repository, and two decisions between them.

```sh
bash scripts/regen-pr.sh            # only when main's generated files are stale; merge the pull request it opens
bash scripts/release-cut.sh patch   # or minor, major, X.Y.Z: opens the pull request "chore(release): vX.Y.Z"
#   review the changelog on the branch, wait for green checks, merge
bash scripts/release-tag.sh         # checks the merged commit, asks for the tag name, pushes vX.Y.Z
```

The scripts need `gh` signed in as the maintainer, plus Go, Node 22 and npm. Run them in the OS environment that
created your worktrees (Git Bash on Windows, not WSL).

## What each command does

**`scripts/regen-pr.sh`** lands compiled manifests, the adapter schema and adapter READMEs on `main`. A release pull
request may not carry generated files, so `release-cut.sh` stops and asks for this first when they are stale. It prints
`fresh` when there is nothing to do.

**`scripts/release-cut.sh <patch|minor|major|X.Y.Z> [--date YYYY-MM-DD] [--no-bench]`** works in a temporary worktree at
`origin/main`, so your checkout is not touched. It:

1. stops if a `release/` pull request is open, if generated files are stale, or if the branch or tag already exists;
2. runs `node scripts/release-version.mjs bump`, which rewrites the version everywhere it appears and drafts the
   changelog section (from `## [Unreleased]` when it has entries, otherwise from commit subjects);
3. builds `edgefetch` from the bumped tree and runs `node bench/real-pages.mjs --write`, so `bench/REAL-PAGES.md`
   carries the new version and today's numbers. The benchmark reads 22 live pages and needs `@mozilla/readability` and
   `linkedom`; the script prints the install command when they are missing. When a page gets no answer from the site
   (a transport error such as a refused connection or a timeout), the benchmark names the pages, exits 3 and writes
   nothing, and the script stops with nothing pushed: fix the cause and run it again. A page the site answered with an
   HTTP error status, or refused in `robots.txt`, is a result and stays in the table. `--no-bench` skips this step, and
   the `release-preflight` check then fails until you re-stamp the file on the branch;
4. runs `node scripts/release-version.mjs check`, commits as `chore(release): vX.Y.Z`, pushes `release/vX.Y.Z` and
   opens the pull request.

**`scripts/release-tag.sh [--yes] [--skip-preflight-run]`** tags the head of `origin/main` and nothing else. It stops
unless that commit is the release commit for the version in `addon/config.yaml`, the tag does not exist yet, and every
workflow the merge started on the commit has finished without a failure. It then starts the "Release preflight" workflow on `main`,
waits for it, confirms `main` has not moved, asks you to type the tag name, and pushes the annotated tag.

## What stays a human decision

- **The changelog.** The script drafts it; it cannot tell whether a bullet is true. Check every bullet of the new
  section against the code and its witness test ([AGENTS.md](../AGENTS.md) rule 10), edit `CHANGELOG.md` on the
  release branch, then `cp CHANGELOG.md addon/CHANGELOG.md` and push.
- **Merging the release pull request.** Merge when CI and `release-preflight` are green. CI cannot open or merge this
  pull request: a pull request opened with `GITHUB_TOKEN` starts no checks.
- **Typing the tag name.** Pushing the tag publishes signed binaries and images, and it
  cannot be taken back cleanly. `v*` tags are admin-only for that reason, so CI does not push them either.

## What the checks cover

PR CI builds 64-bit targets only and skips some jobs by changed path. The "Release preflight" workflow
(`bash scripts/release-preflight.sh --release-only`) runs what CI does not: generated files are fresh, every version
marker agrees, `bench/REAL-PAGES.md` is stamped with the new version and records no transport error as a result, and
the code builds for all ten GoReleaser targets, including 32-bit `linux/arm` and `linux/mipsle`. It runs on every pull request from a `release/` branch and
again, on the exact commit, when `release-tag.sh` starts it. Run without `--release-only`, the same script also runs
the CI gates locally (about 45 minutes).

## What runs after the tag

| Workflow | Result |
|---|---|
| `release.yml` | GoReleaser archives; `checksums.txt` and `release-manifest.json` with Ed25519 signatures; images `ghcr.io/bartrumb/edgefetch-agent:{X.Y.Z,latest,X.Y.Z-lite,lite}` and `ghcr.io/bartrumb/edgefetch:{X.Y.Z,latest}`; the MCP registry entry `io.github.bartrumb/edgefetch` |
| `addon-ghcr.yml` | `ghcr.io/bartrumb/edgefetch-addon-{amd64,aarch64}:X.Y.Z` |
| `deploy-hub.yml` | hub tests, type check and a deploy dry run. It deploys only when the repository variable `DEPLOY_HUB` is `true` |

Two steps stay manual after the tag:

- **Deploy the hub**, once the release is published: `gh workflow run deploy-hub.yml --ref vX.Y.Z`. A hand-started
  run always deploys, then checks the live version.
- **Sync the site.** In a checkout of `bartrumb/edgefetch-site`, with this repository checked out at the tag beside it:
  `EDGEFETCH_REPO=../edgefetch npm run sync:edgefetch && npm run build && npm run check && npm test`, then open and
  merge the pull request `chore(sync): EdgeFetch vX.Y.Z`. The sync downloads the signed WASM and verifies it.

Nothing else needs action: `bartrumb/homebrew-tap` updates `Formula/edgefetch.rb` from a job that runs every six
hours, and worker nodes update themselves. Until the site is synced, "Verify release" reports it as pending, and as
failed four hours after the release.

## Checking the release

```sh
node scripts/verify-release.mjs             # the latest published release
node scripts/verify-release.mjs --tag vX.Y.Z
gh workflow run verify-release.yml          # the same check in CI
```

The "Verify release" workflow runs this when the release workflow finishes, once a day, and on demand. It reads only
public results and prints one line per check:

- **Core checks** must be right as soon as the release workflow is done: the release and its assets, the signatures,
  the tag's commit, the version at the tag, the GHCR images and their floating tags, and the MCP registry entry. A
  wrong one is `FAIL`.
- **Downstream checks** follow later: the add-on images, edgefetch.dev, the Homebrew tap and the worker nodes. Inside
  its grace period a target that is behind shows `wait`; after it, `FAIL`.

`wait` (the summary says `RELEASE PENDING`) means nothing is wrong yet: look again later, or let the daily run do it.
`FAIL` means something needs a person. Find the failing workflow with `gh run list --limit 20`, read its log, fix the
cause, and rerun that workflow; do not rerun a failed job without fixing what broke it.

## Doing a step by hand

If a script fails, each step is an ordinary command.

**Instead of `release-cut.sh`:**

```sh
git fetch origin main --tags && git checkout -b release/vX.Y.Z origin/main
node scripts/release-version.mjs bump X.Y.Z          # then review CHANGELOG.md
cp CHANGELOG.md addon/CHANGELOG.md
make build && node bench/real-pages.mjs --bin ./edgefetch --write
node scripts/release-version.mjs check
git add -u && git commit -s -m "chore(release): vX.Y.Z"
git push origin release/vX.Y.Z
gh pr create --base main --title "chore(release): vX.Y.Z"
```

**Instead of `release-tag.sh`**, after the merge and on the merged commit:

```sh
git fetch origin main --tags && git checkout --detach origin/main
bash scripts/release-preflight.sh --release-only     # or: gh workflow run release-preflight.yml --ref main
gh api "repos/bartrumb/edgefetch/commits/$(git rev-parse HEAD)/check-runs" --jq '.check_runs[] | "\(.conclusion // .status)\t\(.name)"'
git tag -a vX.Y.Z -m "EdgeFetch vX.Y.Z" origin/main
git push origin refs/tags/vX.Y.Z
```

**If a workflow fails after the tag**, find the cause first. When the cause is outside the tagged code (a registry
outage, an expired secret), fix it and rerun that workflow on the tag: `gh run rerun <run id>`. When the tagged code
itself is wrong, fix it on `main` and release the next patch version. Do not move a tag that was already pushed.
