#!/usr/bin/env bash
# Lists Go functions that no shipped program can reach, and fails if there are any.
# A function counts as unused only when it is unreachable in every build: the WebAssembly engine, and the commands on
# Linux, Windows and macOS. Functions that only tests call count as unused too.
set -euo pipefail
cd "$(dirname "$0")/.."
work=$(mktemp -d)
wasm=cmd/edgefetch-wasm
roots=$wasm/zz_wasmexport_roots.go
trap 'rm -rf "$work" "$roots"' EXIT

GOBIN="$work/bin" go install golang.org/x/tools/cmd/deadcode@v0.54.0

# deadcode starts from main and init and does not know about go:wasmexport, so an extra file refers to every
# exported function while this script runs.
{
  echo 'package main'
  echo 'var _ = []any{'
  grep -h -A1 '^//go:wasmexport' "$wasm"/*.go | sed -n 's/^func \([A-Za-z0-9_]*\)(.*/\t\1,/p'
  echo '}'
} > "$roots"

format='{{range .Funcs}}{{if not .Generated}}{{.Position.File}}: {{.Name}}{{"\n"}}{{end}}{{end}}'
unused() { # GOOS GOARCH package
  GOOS=$1 GOARCH=$2 "$work/bin/deadcode" -f "$format" "$3" | sed '/^$/d' | sort -u
}
# Files that a build does not contain are absent from its list, so compare only what each build could have reported.
files() { # GOOS GOARCH package
  GOOS=$1 GOARCH=$2 go list -deps -f '{{$d := .Dir}}{{if .Module}}{{range .GoFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}{{end}}' "$3" |
    sed -n "s#^$PWD/##p" | sort -u
}
unused wasip1 wasm "./$wasm" > "$work/wasip1"
files wasip1 wasm "./$wasm" > "$work/files.wasip1"
for os in linux windows darwin; do
  unused "$os" amd64 ./cmd/... > "$work/$os"
  files "$os" amd64 ./cmd/... > "$work/files.$os"
done

sort -u "$work"/{wasip1,linux,windows,darwin} | while IFS= read -r entry; do
  for os in wasip1 linux windows darwin; do
    if grep -qxF "${entry%%: *}" "$work/files.$os" && ! grep -qxF "$entry" "$work/$os"; then continue 2; fi
  done
  echo "$entry"
done > "$work/found"

# Kept on purpose. The tests of several packages connect a renderer to their own browser server. The WebAssembly build needs a random
# source to compile. The proxy's methods keep its password out of logs: fmt and slog call them by interface.
grep -vxF "internal/browser/renderer.go: NewRemoteRenderer
internal/catalog/store_rand_wasip1.go: fillCatalogRandomBytes
internal/catalog/store_rand_wasip1.go: wasiRandomGet
internal/socks5/proxy.go: Proxy.GoString
internal/socks5/proxy.go: Proxy.LogValue
internal/socks5/proxy.go: Proxy.String" "$work/found" > "$work/unused" || true

if [ -s "$work/unused" ]; then
  echo "Unused Go functions. Delete them, or move them into a _test.go file if only tests need them:"
  cat "$work/unused"
  exit 1
fi
echo "No unused Go functions."
