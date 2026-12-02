//go:build race

package dsl

// Under ThreadSanitizer (`-race`, often paired with `-coverprofile` on shared 2-vCPU CI VMs),
// Go's `encoding/json` map/string allocations incur ~40-60x shadow-memory instrumentation overhead.
const (
	dslRaceEnabled  = true
	dslRaceBudgetMs = 2000
)
