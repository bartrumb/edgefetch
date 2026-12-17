module github.com/bartrumb/edgefetch/v2

// Two direct Go dependencies: github.com/coder/websocket and github.com/refraction-networking/utls.
// utls is pure Go (CGO_ENABLED=0) and is gated behind the opt-in anti-bot evasion feature
// (internal/tlsfp); it must never be imported by cmd/edgefetch-wasm so the WASM budget is unaffected.
// Targets go 1.26.0+ so Go 1.25+ container cgroup GOMAXPROCS awareness (containermaxprocs / updatemaxprocs) is enabled.
go 1.26.0

require (
	github.com/coder/websocket v1.8.16
	github.com/refraction-networking/utls v1.8.2
)

require (
	github.com/andybalholm/brotli v1.0.6 // indirect
	github.com/klauspost/compress v1.17.4 // indirect
	golang.org/x/crypto v0.36.0 // indirect
	golang.org/x/sys v0.31.0 // indirect
)
