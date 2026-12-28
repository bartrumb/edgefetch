module github.com/bartrumb/edgefetch/v2

// One Go dependency (github.com/coder/websocket), with no transitive dependencies.
// Targets go 1.26.0+ so Go 1.25+ container cgroup GOMAXPROCS awareness (containermaxprocs / updatemaxprocs) is enabled.
go 1.26.0

require github.com/coder/websocket v1.8.17

retract (
	[v2.8.34, v2.8.39] // Accidental benchmark .env file in bench/compare across v2.8.34..v2.8.39; removed in v2.8.40 and keys rotated/revoked.
	[v2.9.0, v2.9.1] // Short-lived anti-bot evasion experiment reverted in v2.9.2 as against project policy.
)
