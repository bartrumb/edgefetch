module github.com/bartrumb/edgefetch/v2

// One Go dependency (github.com/coder/websocket), with no transitive dependencies.
// Targets go 1.26.0+ so Go 1.25+ container cgroup GOMAXPROCS awareness (containermaxprocs / updatemaxprocs) is enabled.
go 1.26.0

require github.com/coder/websocket v1.8.17

retract (
	v2.8.34 // Accidental benchmark .env file in bench/compare; keys were rotated immediately.
	[v2.9.0, v2.9.1] // Short-lived anti-bot evasion experiment reverted in v2.9.2 as against project policy.
)
