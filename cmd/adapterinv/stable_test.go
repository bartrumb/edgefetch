package main

import (
	"bytes"
	"strings"
	"testing"
)

func sampleInventoryReport() *InventoryReport {
	return &InventoryReport{
		SchemaVersion: 1,
		Summary: SummaryMetrics{
			TotalAdapters:              2,
			ExtractPackageStats:        PackageCodeStats{Files: 10, Functions: 100, LOC: 5000, Bytes: 150000},
			CatalogPackageStats:        PackageCodeStats{Files: 2, Functions: 20, LOC: 900, Bytes: 30000},
			WaveFilesStats:             WaveCodeStats{ExtractWaveFiles: 1, ExtractWaveLOC: 300, PerFile: []WaveFileStat{{File: "internal/extract/wave1.go", Functions: 3, LOC: 300, Bytes: 9000}}},
			WaveGuardHelperTotalCopies: 2,
			WaveGuardHelperTotalLOC:    40,
			TotalDuplicateClusters:     1,
			TotalRemovableFunctions:    1,
			TotalRemovableLoc:          25,
			FormatterRemovableLoc:      25,
			HelperIslandRemovableLoc:   0,
		},
		WaveGuardRegexDiffs: []WaveGuardRoleDiff{{
			Role: "not-found-title", Kind: "regex", CopyCount: 2, TotalLOC: 4, RemovableLOC: 2,
			DeltaTokensByVariant: []WaveGuardVariantDiff{{
				VariantID:   "v1",
				Count:       2,
				Occurrences: []string{"internal/extract/wave1.go:17 (rxNotFound)", "internal/extract/wave2.go:230 (rxNotFound)"},
			}},
		}},
		DuplicateClusters: []DuplicateCluster{{ClusterID: "ast-exact-01", ClusterKind: "ast-exact", Members: []string{"internal/extract/a.go:10-20 (helperA, 11 LOC)", "b"}, RemovableFunctions: 1, RemovableLOC: 25}},
		ClassifierManualAudit: ClassifierManualAudit{
			Seed: "s", SampleSize: 1, AgreeCount: 1, AccuracyPct: 100,
			Samples: []ClassifierAuditSample{{Index: 1, EntryID: "jsonMode:x", Function: "formatX", File: "internal/extract/x.go", Lines: "10-40"}},
		},
		EntryPoints: []EntryPoint{{
			ID: "jsonMode:x", Mode: "x", Function: "formatX", Kind: "jsonMode", File: "internal/extract/x.go",
			StartLine: 10, EndLine: 40, LOC: 31, ReachableLOC: 55, AdapterCount: 1, RouteCount: 1,
		}},
	}
}

// shiftVolatile simulates an unrelated Go edit: every line span moves and every size metric grows.
func shiftVolatile(rep *InventoryReport) {
	rep.Summary.ExtractPackageStats.LOC += 7
	rep.Summary.ExtractPackageStats.Bytes += 300
	rep.Summary.ExtractPackageStats.Functions++
	rep.Summary.WaveFilesStats.PerFile[0].LOC += 7
	rep.Summary.WaveGuardHelperTotalLOC++
	rep.Summary.TotalRemovableLoc += 3
	rep.Summary.FormatterRemovableLoc += 3
	rep.WaveGuardRegexDiffs[0].TotalLOC++
	rep.WaveGuardRegexDiffs[0].DeltaTokensByVariant[0].Occurrences = []string{"internal/extract/wave1.go:24 (rxNotFound)", "internal/extract/wave2.go:237 (rxNotFound)"}
	rep.DuplicateClusters[0].RemovableLOC += 3
	rep.DuplicateClusters[0].Members = []string{"internal/extract/a.go:14-27 (helperA, 14 LOC)", "b"}
	rep.ClassifierManualAudit.Samples[0].Lines = "17-50"
	ep := &rep.EntryPoints[0]
	ep.StartLine, ep.EndLine, ep.LOC, ep.ReachableLOC = 17, 50, 34, 60
}

func TestStableInventoryViewIgnoresSourcePositionsAndSizes(t *testing.T) {
	a, b := sampleInventoryReport(), sampleInventoryReport()
	shiftVolatile(b)

	jsonA, err := marshalDeterministicJSON(stableInventoryView(a))
	if err != nil {
		t.Fatal(err)
	}
	jsonB, err := marshalDeterministicJSON(stableInventoryView(b))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(jsonA, jsonB) {
		line, detail := firstDiffLine(jsonA, jsonB)
		t.Fatalf("committed INVENTORY.json changed on a line/size-only edit (line %d: %s)", line, detail)
	}
	if md1, md2 := RenderInventoryMarkdown(a), RenderInventoryMarkdown(b); !bytes.Equal(md1, md2) {
		line, detail := firstDiffLine(md1, md2)
		t.Fatalf("committed INVENTORY.md changed on a line/size-only edit (line %d: %s)", line, detail)
	}

	for _, banned := range []string{`"startLine"`, `"endLine"`, `"loc"`, `"reachableLoc"`, `"lines"`, `"removableLoc"`, `"totalLoc"`, `"extractPackageStats"`, `"waveFilesStats"`, `wave1.go:17`} {
		if bytes.Contains(jsonA, []byte(banned)) {
			t.Errorf("committed INVENTORY.json still contains %s", banned)
		}
	}
	if !bytes.Contains(jsonA, []byte(`"internal/extract/a.go (helperA)"`)) {
		t.Errorf("cluster member should keep its file and symbol without the span or LOC:\n%s", jsonA)
	}
	if !bytes.Contains(jsonA, []byte(`"internal/extract/wave1.go (rxNotFound)"`)) {
		t.Errorf("occurrence should keep its file and symbol without the line number:\n%s", jsonA)
	}

	// The full (git-ignored) view keeps every position and metric, and the input report is not modified.
	if a.EntryPoints[0].StartLine != 10 || a.Summary.ExtractPackageStats.LOC != 5000 || !strings.Contains(a.WaveGuardRegexDiffs[0].DeltaTokensByVariant[0].Occurrences[0], ":17") {
		t.Fatal("stableInventoryView modified its input")
	}
	fullA, err := marshalDeterministicJSON(a)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"startLine": 10`, `"endLine": 40`, `"reachableLoc": 55`, `"extractPackageStats"`, `wave1.go:17`, `"lines": "10-40"`} {
		if !bytes.Contains(fullA, []byte(want)) {
			t.Errorf("full INVENTORY.json is missing %s", want)
		}
	}
	fullMD := string(RenderFullInventoryMarkdown(a))
	for _, want := range []string{"`internal/extract/x.go:10-40`", "| 31 (55) |", "Non-Test Go Footprint | 5000 LOC"} {
		if !strings.Contains(fullMD, want) {
			t.Errorf("full INVENTORY.md is missing %q", want)
		}
	}
}

func TestFullInventoryPath(t *testing.T) {
	for in, want := range map[string]string{
		"docs/adapters/INVENTORY.json": "docs/adapters/INVENTORY.full.json",
		"docs/adapters/INVENTORY.md":   "docs/adapters/INVENTORY.full.md",
	} {
		if got := fullInventoryPath(in); got != want {
			t.Errorf("fullInventoryPath(%q) = %q, want %q", in, got, want)
		}
	}
}
