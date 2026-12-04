package extract

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestDSLV2RoutePerfReport prints native per-call latency (p50/p90) and allocations for the positive twin
// fixtures of the adapters named in DSLV2_ROUTE_PERF (comma-separated `category/adapter` dirs). It formats
// through the route the registry resolves, so running it before and after a migration compares legacy Go
// with the dslV2 spec on identical payloads. Skipped unless the env var is set; it asserts nothing.
//
//	DSLV2_ROUTE_PERF=research-health/nsf-awards go test ./internal/extract -run TestDSLV2RoutePerfReport -v
func TestDSLV2RoutePerfReport(t *testing.T) {
	dirs := strings.TrimSpace(os.Getenv("DSLV2_ROUTE_PERF"))
	if dirs == "" {
		t.Skip("set DSLV2_ROUTE_PERF=category/adapter[,...] to report route latency")
	}
	const iters = 3000
	for _, dir := range strings.Split(dirs, ",") {
		dir = strings.TrimSpace(dir)
		files, _ := filepath.Glob(filepath.Join("adapters", dir, "fixtures", "*.json"))
		for _, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var fx struct {
				Mode        string `json:"mode"`
				InputURL    string `json:"inputUrl"`
				MockPayload string `json:"mockPayload"`
			}
			if json.Unmarshal(raw, &fx) != nil || fx.Mode != "twin" || fx.MockPayload == "" {
				continue
			}
			tm, ok := ResolveDeclarativeTwinWithOptions(fx.InputURL, DeclarativeResolveOptions{})
			if !ok {
				continue
			}
			call := func() { _, _ = tm.Format(fx.MockPayload) }
			for i := 0; i < 50; i++ {
				call()
			}
			samples := make([]time.Duration, iters)
			for i := range samples {
				t0 := time.Now()
				call()
				samples[i] = time.Since(t0)
			}
			sort.Slice(samples, func(a, b int) bool { return samples[a] < samples[b] })
			allocs := testing.AllocsPerRun(200, call)
			var m0, m1 runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&m0)
			for i := 0; i < 200; i++ {
				call()
			}
			runtime.ReadMemStats(&m1)
			fmt.Printf("ROUTEPERF %s %s p50=%s p90=%s allocs/op=%.0f B/op=%d\n", dir, filepath.Base(f),
				samples[iters/2], samples[iters*9/10], allocs, (m1.TotalAlloc-m0.TotalAlloc)/200)
		}
	}
}
