#!/usr/bin/env bash
# Release preflight: run before pushing a `v*` tag, on the exact commit you will tag (Linux, macOS or WSL).
#
#   bash scripts/release-preflight.sh [--release-only] [--quick] [--skip-race] [--skip-hub] [--skip-e2e] [--logs DIR]
#
# PR CI builds 64-bit targets only and caches Go builds, so a tag can still fail after a green PR (v2.8.29: a constant
# overflowed on 32-bit GoReleaser targets; v2.9.2's first release PR: the version bump rewrote a dependency pin). This
# runs the release-only checks plus the CI gates in one place and prints one line per step:
#
#   generated files fresh, version lockstep, release-version.mjs tests, the bench/real-pages.mjs tests, the
#   bench/REAL-PAGES.md version stamp and that it records no transport error as a result,
#   hub budget/adapter/PSL checks and the hostile-input adapter test, telemetry collector test,
#   `go build` for every GoReleaser target (incl. linux/arm v7 and linux/mipsle softfloat) and 32-bit `go vet`,
#   gofmt, go vet, the CI-pinned staticcheck and govulncheck, `go test -race`,
#   hub WASM build, tsc, the hub suite with SDK tests, hub/test/e2e, the full-stack OTLP e2e and test/e2e.test.mjs.
#
# --quick skips the race run, the hub suite and the e2e tiers (about 5 minutes instead of about 45).
# --release-only runs only what PR CI does not run on the same commit: the generated-file, version and release-tooling
# checks (CI skips several of them by changed path) and the build of every GoReleaser target with the 32-bit vet. It
# skips the Go gates, `go test`, and the hub and e2e tiers, which PR CI runs. The "Release preflight" workflow runs
# this mode on release/ pull requests and, started by scripts/release-tag.sh, on the main commit about to be tagged.
# Requires: go (the version in go.mod; GOTOOLCHAIN may fetch it), node 22, npm, git. Chrome is needed for live
# browser tests. Set PREFLIGHT_NODE_REQUIRE to a CommonJS file to preload into node test runs (for example a
# monotonic Date.now shim on WSL, whose clock steps break timing tests). Set PREFLIGHT_EXTRA_CMD to run one more
# command last (for example a deploy dry run); it counts as a step.
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT" || exit 2

quick=0 race=1 hub=1 e2e=1 release_only=0
LOGS="${TMPDIR:-/tmp}/edgefetch-preflight-$(date +%Y%m%d-%H%M%S)"
while [ $# -gt 0 ]; do
  case "$1" in
    --release-only) release_only=1 ;;
    --quick) quick=1; race=0; hub=0; e2e=0 ;;
    --skip-race) race=0 ;;
    --skip-hub) hub=0 ;;
    --skip-e2e) e2e=0 ;;
    --logs)
      if [ $# -lt 2 ]; then echo "--logs requires a directory" >&2; exit 2; fi
      LOGS="$2"; shift ;;
    -h|--help) sed -n '2,24p' "$0"; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
  shift
done
mkdir -p "$LOGS"

export CGO_ENABLED="${CGO_ENABLED:-0}"
# When `go` on PATH is an older release that switches toolchains (GOTOOLCHAIN or go.mod's toolchain line), tools such
# as govulncheck still call that older `go` and misread the standard library. Put the selected toolchain first.
GOROOT_BIN="$(go env GOROOT 2>/dev/null)/bin"
if [ -x "$GOROOT_BIN/go" ]; then export PATH="$GOROOT_BIN:$PATH"; fi
NODE_OPTS="${NODE_OPTIONS:-}"
if [ -n "${PREFLIGHT_NODE_REQUIRE:-}" ]; then NODE_OPTS="$NODE_OPTS --require $PREFLIGHT_NODE_REQUIRE"; fi

failed=()
# step NAME CMD... : runs CMD from the repo root, logs to $LOGS/NAME.log, prints ok/FAIL with the duration.
step() {
  local name="$1"; shift
  local t0=$SECONDS
  if (cd "$ROOT" && "$@") >"$LOGS/$name.log" 2>&1; then
    printf 'ok    %-28s %4ss\n' "$name" $((SECONDS - t0))
  else
    printf 'FAIL  %-28s %4ss  (log: %s)\n' "$name" $((SECONDS - t0)) "$LOGS/$name.log"
    tail -n 15 "$LOGS/$name.log" | sed 's/^/      /'
    failed+=("$name")
  fi
}

ci_pin() { # ci_pin <module path>: the @version CI installs, so local tools match CI rather than whatever is on PATH.
  local mod="$1"
  local pin
  pin="$(grep -F "go install ${mod}@" .github/workflows/ci.yml | sed -n "s#.*go install ${mod}@\\([vV]\\{0,1\\}[0-9][0-9A-Za-z.+-]*\\).*#\\1#p" | head -n 1)"
  if [ -z "$pin" ]; then
    echo "error: could not resolve CI pin for ${mod} from .github/workflows/ci.yml" >&2
    return 1
  fi
  printf '%s\n' "$pin"
}

echo "EdgeFetch release preflight at $(git rev-parse --short HEAD) ($(git describe --tags --always 2>/dev/null)); logs in $LOGS"
if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
  echo "warning: tracked files have uncommitted changes; the result describes the working tree, not a commit"
fi

# --- generated files, versions, release tooling -------------------------------------------------------------------
step npm-ci bash -c 'cd hub && npm ci --ignore-scripts --no-audit --no-fund'
step generated-fresh bash -c 'before=$(git status --porcelain); bash scripts/generate.sh && after=$(git status --porcelain) &&
  if [ "$before" != "$after" ]; then echo "generate.sh changed files; commit them on the release branch:"; diff <(echo "$before") <(echo "$after"); exit 1; fi'
step version-lockstep node scripts/release-version.mjs check
step release-version-test node --test scripts/release-version.test.mjs
step real-pages-test node --test bench/real-pages.test.mjs
step changelog-witness-test node --test scripts/changelog-witness-guard.test.mjs
step changelog-addon-copy cmp CHANGELOG.md addon/CHANGELOG.md
step fallback-roots-check node scripts/update-fallback-roots.mjs --check
step hub-static-checks bash -c 'cd hub && npm run adapter:check && npm run psl:check && npm run wasm:check-budget'
step adapter-hostile-input bash -c 'cd hub && npm run adapter:test'
step telemetry-collector node --test telemetry/test/collector.test.ts
# The published benchmark page names the version it measured; a release that does not rerun it ships the old numbers
# under the new version. The version comes from addon/config.yaml, as in release-version.mjs. A row whose request got
# no answer from the site is a failed measurement: bench/real-pages.mjs refuses to write one, and this catches a file
# that carries one anyway. bench/real-pages.test.mjs pins the cell text grepped for here, and that a row the site
# answered with an HTTP error status or a robots.txt refusal ("no: error (HTTP 500)") does not match it.
step real-pages-stamp bash -c 'set -e
  if grep -F "| no: error |" bench/REAL-PAGES.md; then
    echo "bench/REAL-PAGES.md records the transport errors above as results. Those requests got no answer from the site. Find the cause, then rerun the whole benchmark:"
    echo "node bench/real-pages.mjs --bin <path to edgefetch> --write"
    exit 1
  fi
  version="$(node --input-type=module -e "import { currentVersion } from \"./scripts/release-version.mjs\"; console.log(currentVersion())")"
  if grep -Fq "edgefetch ${version}," bench/REAL-PAGES.md; then echo "bench/REAL-PAGES.md is stamped edgefetch ${version}"; exit 0; fi
  echo "bench/REAL-PAGES.md is not stamped \"edgefetch ${version},\"; its stamp line is:"
  grep -m 1 "^edgefetch " bench/REAL-PAGES.md || echo "(none)"
  echo "Build this commit and rerun the benchmark: node bench/real-pages.mjs --bin <path to edgefetch> --write"
  exit 1'

# --- every GoReleaser target, including the 32-bit ones PR CI never builds --------------------------------------------
for t in linux/amd64 linux/arm64 linux/arm linux/mipsle darwin/amd64 darwin/arm64 windows/amd64 windows/arm64 freebsd/amd64 freebsd/arm64; do
  step "build-${t/\//-}" env GOOS="${t%/*}" GOARCH="${t#*/}" GOARM=7 GOMIPS=softfloat go build -trimpath -o /dev/null ./...
done
# Test files are not part of `go build`; vet compiles them, and they overflow 32-bit ints more often than code does.
step vet-linux-arm env GOOS=linux GOARCH=arm GOARM=7 go vet ./...

if [ "$release_only" = 0 ]; then
# --- Go gates --------------------------------------------------------------------------------------------------------
step gofmt bash -c 'out=$("$(go env GOROOT)/bin/gofmt" -s -l .); [ -z "$out" ] || { echo "$out"; exit 1; }'
step go-vet go vet ./...
TOOLS="$LOGS/bin"
export -f ci_pin
step staticcheck bash -c 'set -e; pin="$(ci_pin honnef.co/go/tools/cmd/staticcheck)"; GOBIN="$1" go install "honnef.co/go/tools/cmd/staticcheck@${pin}"; "$1/staticcheck" ./...' _ "$TOOLS"
step govulncheck bash -c 'set -e; pin="$(ci_pin golang.org/x/vuln/cmd/govulncheck)"; GOBIN="$1" go install "golang.org/x/vuln/cmd/govulncheck@${pin}"; "$1/govulncheck" ./...' _ "$TOOLS"
if [ "$race" = 1 ]; then
  step go-test-race env CGO_ENABLED=1 go test -race -count=1 -timeout 45m ./...
else
  step go-test go test -count=1 -timeout 30m ./...
fi

# --- hub and end-to-end ---------------------------------------------------------------------------------------------
step hub-wasm bash -c 'cd hub && node scripts/build-wasm.mjs'
step hub-tsc bash -c 'cd hub && npx tsc --noEmit'
if [ "$hub" = 1 ]; then
  step hub-suite env NODE_OPTIONS="$NODE_OPTS" bash -c 'cd hub && node scripts/run-tests.mjs --include-sdk'
fi
if [ "$e2e" = 1 ]; then
  step hub-e2e env NODE_OPTIONS="$NODE_OPTS" bash -c 'cd hub && node scripts/run-tests.mjs --e2e-only'
  step fullstack-otel-e2e env NODE_OPTIONS="$NODE_OPTS" node --test --test-force-exit test/fullstack-otel.e2e.mjs
  step e2e env NODE_OPTIONS="$NODE_OPTS" node --test --test-force-exit test/e2e.test.mjs
fi
fi # release_only
if [ -n "${PREFLIGHT_EXTRA_CMD:-}" ]; then step extra bash -c "$PREFLIGHT_EXTRA_CMD"; fi

echo
if [ ${#failed[@]} -eq 0 ]; then
  if [ "$release_only" = 1 ]; then
    echo "PREFLIGHT OK (release-only checks) on $(git rev-parse HEAD): PR CI covers the Go gates, tests, hub and e2e"
  else
    echo "PREFLIGHT OK: safe to tag $(git rev-parse HEAD)"
  fi
  exit 0
fi
echo "PREFLIGHT FAILED (${#failed[@]}): ${failed[*]}"
exit 1
