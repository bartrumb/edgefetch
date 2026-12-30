#!/usr/bin/env bash
# Release preflight: run before pushing a `v*` tag, on the exact commit you will tag (Linux, macOS or WSL).
#
#   bash scripts/release-preflight.sh [--quick] [--skip-race] [--skip-hub] [--skip-e2e] [--logs DIR]
#
# PR CI builds 64-bit targets only and caches Go builds, so a tag can still fail after a green PR (v2.8.29: a constant
# overflowed on 32-bit GoReleaser targets; v2.9.2's first release PR: the version bump rewrote a dependency pin). This
# runs the release-only checks plus the CI gates in one place and prints one line per step:
#
#   generated files fresh, version lockstep, release-version.mjs tests,
#   hub budget/adapter/PSL checks and the hostile-input adapter test, telemetry collector test,
#   `go build` for every GoReleaser target (incl. linux/arm v7 and linux/mipsle softfloat) and 32-bit `go vet`,
#   gofmt, go vet, the CI-pinned staticcheck and govulncheck, `go test -race`,
#   hub WASM build, tsc, the hub suite with SDK tests, hub/test/e2e, the full-stack OTLP e2e and test/e2e.test.mjs.
#
# --quick skips the race run, the hub suite and the e2e tiers (about 5 minutes instead of about 45).
# Requires: go (the version in go.mod; GOTOOLCHAIN may fetch it), node 22, npm, git. Chrome is needed for live
# browser tests. Set PREFLIGHT_NODE_REQUIRE to a CommonJS file to preload into node test runs (for example a
# monotonic Date.now shim on WSL, whose clock steps break timing tests). Set PREFLIGHT_EXTRA_CMD to run one more
# command last (for example a deploy dry run); it counts as a step.
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT" || exit 2

quick=0 race=1 hub=1 e2e=1
LOGS="${TMPDIR:-/tmp}/edgefetch-preflight-$(date +%Y%m%d-%H%M%S)"
while [ $# -gt 0 ]; do
  case "$1" in
    --quick) quick=1; race=0; hub=0; e2e=0 ;;
    --skip-race) race=0 ;;
    --skip-hub) hub=0 ;;
    --skip-e2e) e2e=0 ;;
    --logs)
      if [ $# -lt 2 ]; then echo "--logs requires a directory" >&2; exit 2; fi
      LOGS="$2"; shift ;;
    -h|--help) sed -n '2,20p' "$0"; exit 0 ;;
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
step changelog-witness-test node --test scripts/changelog-witness-guard.test.mjs
step changelog-addon-copy cmp CHANGELOG.md addon/CHANGELOG.md
step fallback-roots-check node scripts/update-fallback-roots.mjs --check
step hub-static-checks bash -c 'cd hub && npm run adapter:check && npm run psl:check && npm run wasm:check-budget'
step adapter-hostile-input bash -c 'cd hub && npm run adapter:test'
step telemetry-collector node --test telemetry/test/collector.test.ts

# --- every GoReleaser target, including the 32-bit ones PR CI never builds --------------------------------------------
for t in linux/amd64 linux/arm64 linux/arm linux/mipsle darwin/amd64 darwin/arm64 windows/amd64 windows/arm64 freebsd/amd64 freebsd/arm64; do
  step "build-${t/\//-}" env GOOS="${t%/*}" GOARCH="${t#*/}" GOARM=7 GOMIPS=softfloat go build -trimpath -o /dev/null ./...
done
# Test files are not part of `go build`; vet compiles them, and they overflow 32-bit ints more often than code does.
step vet-linux-arm env GOOS=linux GOARCH=arm GOARM=7 go vet ./...

# --- Go gates --------------------------------------------------------------------------------------------------------
step gofmt bash -c 'out=$("$(go env GOROOT)/bin/gofmt" -s -l .); [ -z "$out" ] || { echo "$out"; exit 1; }'
step go-vet go vet ./...
TOOLS="$LOGS/bin"
step staticcheck bash -c 'pin="$(grep -F "go install honnef.co/go/tools/cmd/staticcheck@" .github/workflows/ci.yml | sed -n "s#.*go install honnef.co/go/tools/cmd/staticcheck@\([vV]\{0,1\}[0-9][0-9A-Za-z.+-]*\).*#\1#p" | head -n 1)" && [ -n "$pin" ] && GOBIN="'"$TOOLS"'" go install "honnef.co/go/tools/cmd/staticcheck@${pin}" && "'"$TOOLS"'/staticcheck" ./...'
step govulncheck bash -c 'pin="$(grep -F "go install golang.org/x/vuln/cmd/govulncheck@" .github/workflows/ci.yml | sed -n "s#.*go install golang.org/x/vuln/cmd/govulncheck@\([vV]\{0,1\}[0-9][0-9A-Za-z.+-]*\).*#\1#p" | head -n 1)" && [ -n "$pin" ] && GOBIN="'"$TOOLS"'" go install "golang.org/x/vuln/cmd/govulncheck@${pin}" && "'"$TOOLS"'/govulncheck" ./...'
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
if [ -n "${PREFLIGHT_EXTRA_CMD:-}" ]; then step extra bash -c "$PREFLIGHT_EXTRA_CMD"; fi

echo
if [ ${#failed[@]} -eq 0 ]; then
  echo "PREFLIGHT OK: safe to tag $(git rev-parse HEAD)"
  exit 0
fi
echo "PREFLIGHT FAILED (${#failed[@]}): ${failed[*]}"
exit 1
