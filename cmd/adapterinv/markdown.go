package main

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
)

// RenderInventoryMarkdown produces the deterministic, committed docs/adapters/INVENTORY.md: the stable view without
// source positions or code-size metrics (see stableInventoryView).
// All line endings are normalized to '\n' with zero timestamps or host-specific paths.
func RenderInventoryMarkdown(rep *InventoryReport) []byte {
	return renderInventoryMarkdown(stableInventoryView(rep), false)
}

// RenderFullInventoryMarkdown produces the git-ignored docs/adapters/INVENTORY.full.md, including line spans and
// LOC / byte / function-count metrics.
func RenderFullInventoryMarkdown(rep *InventoryReport) []byte {
	return renderInventoryMarkdown(rep, true)
}

func renderInventoryMarkdown(rep *InventoryReport, full bool) []byte {
	var b bytes.Buffer
	s := rep.Summary

	b.WriteString("# EdgeFetch Adapter & Extractor Inventory\n\n")
	b.WriteString("> **Generated deterministically by `go run ./cmd/adapterinv`** (verified in CI via `go run ./cmd/adapterinv --check`). Do not edit by hand.\n\n")
	if full {
		b.WriteString("> Full local view with source line spans and code-size metrics. Not committed: `docs/adapters/INVENTORY.md` is the checked-in, merge-friendly view.\n\n")
	} else {
		b.WriteString("> Line spans and LOC / byte / function-count metrics are omitted so unrelated Go edits do not churn this file; `go run ./cmd/adapterinv` also writes them to the git-ignored `docs/adapters/INVENTORY.full.{json,md}`.\n\n")
	}

	// 1. Executive Summary
	b.WriteString("## 1. Executive Summary Metrics\n\n")
	b.WriteString("| Metric | Count | Share / Detail |\n")
	b.WriteString("| --- | ---: | --- |\n")
	fmt.Fprintf(&b, "| Total Adapters (`compiled.json`) | %d | %d with `universalEngine: true` (%.2f%%) |\n",
		s.TotalAdapters, s.UniversalEngineAdapters, roundPct(s.UniversalEngineAdapters, s.TotalAdapters))
	fmt.Fprintf(&b, "| Adapters — 100%% Pure-Data Declarative DSL | %d | %.2f%% of adapters |\n",
		s.AdaptersPureDataOnly, s.AdaptersPureDataOnlyPct)
	fmt.Fprintf(&b, "| Adapters — Invoking Go Extractor/Formatter | %d | %.2f%% of adapters |\n",
		s.AdaptersWithGoCode, s.AdaptersWithGoCodePct)
	fmt.Fprintf(&b, "| Twin `routes` — Total | %d | %d pure-data (%.2f%%) · %d Go-backed (%.2f%%) |\n",
		s.TwinRoutes.Total, s.TwinRoutes.PureData, s.TwinRoutes.PureDataPct, s.TwinRoutes.GoBacked, s.TwinRoutes.GoBackedPct)
	fmt.Fprintf(&b, "| Post-Fetch `htmlRoutes` — Total | %d | %d pure-data (%.2f%%) · %d Go-backed (%.2f%%) |\n",
		s.HTMLRoutes.Total, s.HTMLRoutes.PureData, s.HTMLRoutes.PureDataPct, s.HTMLRoutes.GoBacked, s.HTMLRoutes.GoBackedPct)
	fmt.Fprintf(&b, "| **Combined Routes (`routes` + `htmlRoutes`)** | **%d** | **%d pure-data (%.2f%%) · %d Go-backed (%.2f%%)** |\n",
		s.CombinedRoutes.Total, s.CombinedRoutes.PureData, s.CombinedRoutes.PureDataPct, s.CombinedRoutes.GoBacked, s.CombinedRoutes.GoBackedPct)
	fmt.Fprintf(&b, "| Distinct Go Entry Points | %d | `htmlMode`: %d · `jsonMode`: %d · `textMode`: %d · `commerceMode`: %d · `universalEngine`: %d |\n",
		s.DistinctEntryPoints.Total, s.DistinctEntryPoints.HTMLMode, s.DistinctEntryPoints.JSONMode,
		s.DistinctEntryPoints.TextMode, s.DistinctEntryPoints.CommerceMode, s.DistinctEntryPoints.UniversalEngine)
	fmt.Fprintf(&b, "| Unique Go Extractor/Formatter Functions | %d | Deduplicated across multi-mode entry points |\n",
		s.UniqueGoExtractorFunctions)
	if full {
		fmt.Fprintf(&b, "| `internal/extract` Non-Test Go Footprint | %d LOC | %d files · %d functions · %s bytes |\n",
			s.ExtractPackageStats.LOC, s.ExtractPackageStats.Files, s.ExtractPackageStats.Functions, formatCommaInt(s.ExtractPackageStats.Bytes))
		fmt.Fprintf(&b, "| `internal/catalog` Non-Test Go Footprint | %d LOC | %d files · %d functions · %s bytes |\n",
			s.CatalogPackageStats.LOC, s.CatalogPackageStats.Files, s.CatalogPackageStats.Functions, formatCommaInt(s.CatalogPackageStats.Bytes))
		fmt.Fprintf(&b, "| `internal/extract/wave*.go` Footprint | %d LOC | %d files · %d functions · %s bytes |\n",
			s.WaveFilesStats.ExtractWaveLOC, s.WaveFilesStats.ExtractWaveFiles, s.WaveFilesStats.ExtractWaveFunctions, formatCommaInt(s.WaveFilesStats.ExtractWaveBytes))
		fmt.Fprintf(&b, "| `internal/extract/round2_*.go` Footprint | %d LOC | %d files · %d functions · %s bytes |\n",
			s.WaveFilesStats.ExtractRound2LOC, s.WaveFilesStats.ExtractRound2Files, s.WaveFilesStats.ExtractRound2Funcs, formatCommaInt(s.WaveFilesStats.ExtractRound2Bytes))
		fmt.Fprintf(&b, "| `internal/catalog/wave*.go` Footprint | %d LOC | %d files · %d functions · %s bytes |\n",
			s.WaveFilesStats.CatalogWaveLOC, s.WaveFilesStats.CatalogWaveFiles, s.WaveFilesStats.CatalogWaveFunctions, formatCommaInt(s.WaveFilesStats.CatalogWaveBytes))
		fmt.Fprintf(&b, "| `wave*` Guard/Regex Copies Audited | %d | %d total LOC across 15 guard & regex roles |\n",
			s.WaveGuardHelperTotalCopies, s.WaveGuardHelperTotalLOC)
		fmt.Fprintf(&b, "| Duplicate Clusters Detected | %d | %d removable functions · %d removable LOC (AST clones + helper islands) |\n",
			s.TotalDuplicateClusters, s.TotalRemovableFunctions, s.TotalRemovableLoc)
	} else {
		fmt.Fprintf(&b, "| `wave*` Guard/Regex Copies Audited | %d | across 15 guard & regex roles |\n",
			s.WaveGuardHelperTotalCopies)
		fmt.Fprintf(&b, "| Duplicate Clusters Detected | %d | %d removable functions (AST clones + helper islands) |\n",
			s.TotalDuplicateClusters, s.TotalRemovableFunctions)
	}
	fmt.Fprintf(&b, "| Adapter Fixture Files (`hub/test/fixtures/adapters`) | %d | %d positive fixture cases executed & verified |\n\n",
		s.FixturesTotalFiles, s.FixturesVerifiedCases)

	// 2. Expressibility Summary
	b.WriteString("## 2. Expressibility Classification Breakdown\n\n")
	b.WriteString("### High-Level Buckets\n\n")
	b.WriteString("| Bucket | Go Entry Points | % of Entry Points | Go-Backed Routes | % of Go-Backed Routes |\n")
	b.WriteString("| --- | ---: | ---: | ---: | ---: |\n")
	fmt.Fprintf(&b, "| `already-expressible` (DSL v1 today) | %d | %.2f%% | %d | %.2f%% |\n",
		s.Expressibility.AlreadyExpressibleEntryPoints,
		roundPct(s.Expressibility.AlreadyExpressibleEntryPoints, s.DistinctEntryPoints.Total),
		s.Expressibility.AlreadyExpressibleRoutes,
		roundPct(s.Expressibility.AlreadyExpressibleRoutes, s.CombinedRoutes.GoBacked))
	fmt.Fprintf(&b, "| `needs-primitive:*` (DSL v2 unlockable) | %d | %.2f%% | %d | %.2f%% |\n",
		s.Expressibility.NeedsPrimitiveEntryPoints,
		roundPct(s.Expressibility.NeedsPrimitiveEntryPoints, s.DistinctEntryPoints.Total),
		s.Expressibility.NeedsPrimitiveRoutes,
		roundPct(s.Expressibility.NeedsPrimitiveRoutes, s.CombinedRoutes.GoBacked))
	fmt.Fprintf(&b, "| `needs-code:*` (irreducible procedural Go) | %d | %.2f%% | %d | %.2f%% |\n\n",
		s.Expressibility.NeedsCodeEntryPoints,
		roundPct(s.Expressibility.NeedsCodeEntryPoints, s.DistinctEntryPoints.Total),
		s.Expressibility.NeedsCodeRoutes,
		roundPct(s.Expressibility.NeedsCodeRoutes, s.CombinedRoutes.GoBacked))

	b.WriteString("### Detailed Breakdown by Expressibility Class\n\n")
	b.WriteString("| Expressibility Class | Entry Points | Go-Backed Routes |\n")
	b.WriteString("| --- | ---: | ---: |\n")
	expClasses := make([]string, 0, len(s.Expressibility.ByClassEntryPoints))
	for k := range s.Expressibility.ByClassEntryPoints {
		expClasses = append(expClasses, k)
	}
	sort.Slice(expClasses, func(i, j int) bool {
		ci, cj := s.Expressibility.ByClassEntryPoints[expClasses[i]], s.Expressibility.ByClassEntryPoints[expClasses[j]]
		if ci != cj {
			return ci > cj
		}
		return expClasses[i] < expClasses[j]
	})
	for _, cls := range expClasses {
		fmt.Fprintf(&b, "| `%s` | %d | %d |\n",
			cls, s.Expressibility.ByClassEntryPoints[cls], s.Expressibility.ByClassRoutes[cls])
	}
	b.WriteString("\n")
	renderDSLV2MigrationSection(&b, rep)

	// 3. Top 20 Missing Cross-Compatible DSL Primitives
	b.WriteString("## 3. Top 20 Missing Cross-Compatible DSL Primitives & Cumulative Unlock Curve\n\n")
	b.WriteString("> Cumulative columns include the baseline pure-data DSL v1 routes (`" + fmt.Sprintf("%d", s.CombinedRoutes.PureData) + "` routes) plus `already-expressible` Go entry points (`" + fmt.Sprintf("%d", s.Expressibility.AlreadyExpressibleEntryPoints) + "` entry points / `" + fmt.Sprintf("%d", s.Expressibility.AlreadyExpressibleRoutes) + "` routes), then unlock each `needs-primitive:*` entry point once **all** primitives in its `missingPrimitives` set have been added.\n\n")
	b.WriteString("| Rank | Primitive | Formatters Requiring | Routes Requiring | Solo-Unlock Formatters | Solo-Unlock Routes | Cumulative Formatters Unlocked | Cumulative Routes Unlocked | Description |\n")
	b.WriteString("| ---: | --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |\n")
	for _, p := range rep.TopMissingDSLPrims {
		fmt.Fprintf(&b, "| %d | `%s` | %d | %d | %d | %d | %d (%.2f%%) | %d (%.2f%%) | %s |\n",
			p.Rank, p.Primitive, p.FormattersRequiring, p.RoutesRequiring,
			p.SoloUnlockFormatters, p.SoloUnlockRoutes,
			p.CumulativeUnlockedFormatters, p.CumulativeUnlockedFormatterPct,
			p.CumulativeUnlockedRoutes, p.CumulativeUnlockedRoutePct,
			escapeMDCell(p.Description))
	}
	b.WriteString("\n")

	// 4. Phase 1.4 Wave* Guard & Regex Helper Audit
	b.WriteString("## 4. Phase 1.4 `wave*` Guard & Regex Helper Diff Audit\n\n")
	b.WriteString("### Summary by Guard / Regex Role\n\n")
	if full {
		b.WriteString("| Role | Kind | Copies | Distinct Variants | Total LOC | Removable LOC | Common Core Tokens | Adapter-Specific Tokens |\n")
		b.WriteString("| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	} else {
		b.WriteString("| Role | Kind | Copies | Distinct Variants | Common Core Tokens | Adapter-Specific Tokens |\n")
		b.WriteString("| --- | --- | ---: | ---: | ---: | ---: |\n")
	}
	for _, g := range rep.WaveGuardRegexDiffs {
		if full {
			fmt.Fprintf(&b, "| `%s` | `%s` | %d | %d | %d | %d | %d | %d |\n",
				g.Role, g.Kind, g.CopyCount, g.DistinctVariants, g.TotalLOC, g.RemovableLOC,
				len(g.CommonTokens), len(g.AdapterSpecificTokens))
		} else {
			fmt.Fprintf(&b, "| `%s` | `%s` | %d | %d | %d | %d |\n",
				g.Role, g.Kind, g.CopyCount, g.DistinctVariants, len(g.CommonTokens), len(g.AdapterSpecificTokens))
		}
	}
	b.WriteString("\n")

	for _, g := range rep.WaveGuardRegexDiffs {
		if full {
			fmt.Fprintf(&b, "### `%s` (%d copies, %d variants, -%d LOC)\n\n", g.Role, g.CopyCount, g.DistinctVariants, g.RemovableLOC)
		} else {
			fmt.Fprintf(&b, "### `%s` (%d copies, %d variants)\n\n", g.Role, g.CopyCount, g.DistinctVariants)
		}
		fmt.Fprintf(&b, "- **Phase 1.4 Guidance**: %s\n", g.ConsolidationNotes)
		fmt.Fprintf(&b, "- **Proposed Strictest Safe Union**: `%s`\n", strings.ReplaceAll(g.ProposedUnionSpec, "`", "'"))
		if len(g.CommonTokens) > 0 {
			fmt.Fprintf(&b, "- **Common Core Tokens (%d)**: `%s`\n", len(g.CommonTokens), strings.ReplaceAll(strings.Join(capSlice(g.CommonTokens, 20), "`, `"), "\n", " "))
		}
		if len(g.AdapterSpecificTokens) > 0 {
			fmt.Fprintf(&b, "- **Adapter-Specific Tokens to Keep Parameterized (%d)**: `%s`\n",
				len(g.AdapterSpecificTokens), strings.ReplaceAll(strings.Join(capSlice(g.AdapterSpecificTokens, 30), "`, `"), "\n", " "))
		}
		b.WriteString("\n| Variant | Copies | Added vs Common Core | Missing vs Safe Universal Union | Sample Occurrences |\n")
		b.WriteString("| --- | ---: | --- | --- | --- |\n")
		for _, v := range g.DeltaTokensByVariant {
			added := "-"
			if len(v.AddedTokens) > 0 {
				added = "`" + strings.Join(capSlice(v.AddedTokens, 8), "`, `") + "`"
				if len(v.AddedTokens) > 8 {
					added += fmt.Sprintf(" (+%d)", len(v.AddedTokens)-8)
				}
			}
			missing := "-"
			if len(v.MissingCore) > 0 {
				missing = "`" + strings.Join(capSlice(v.MissingCore, 8), "`, `") + "`"
				if len(v.MissingCore) > 8 {
					missing += fmt.Sprintf(" (+%d)", len(v.MissingCore)-8)
				}
			}
			occs := strings.Join(capSlice(v.Occurrences, 3), "<br>")
			if len(v.Occurrences) > 3 {
				occs += fmt.Sprintf("<br>_(+%d more)_", len(v.Occurrences)-3)
			}
			fmt.Fprintf(&b, "| `%s` | %d | %s | %s | %s |\n",
				v.VariantID, v.Count, escapeMDCellKeepTicks(added), escapeMDCellKeepTicks(missing), escapeMDCellKeepTicks(occs))
		}
		b.WriteString("\n")
	}

	// 5. Classifier Manual Spot-Check Audit (20 Random Samples)
	aud := rep.ClassifierManualAudit
	b.WriteString("## 5. Classifier Manual Audit (20 Stratified Seeded Random Samples)\n\n")
	fmt.Fprintf(&b, "- **Deterministic Seed**: `%s`\n", aud.Seed)
	fmt.Fprintf(&b, "- **Manual Source-Code Agreement**: **%d / %d (%.2f%%)**\n\n", aud.AgreeCount, aud.SampleSize, aud.AccuracyPct)
	fileHeader := "File"
	if full {
		fileHeader = "File:Lines"
	}
	b.WriteString("| # | Entry Point | Function | " + fileHeader + " | Emitted Label | Missing Primitives | Manual Verdict | Match | Manual Code Inspection Notes |\n")
	b.WriteString("| ---: | --- | --- | --- | --- | --- | --- | :---: | --- |\n")
	for _, sm := range aud.Samples {
		prims := "-"
		if len(sm.MissingPrimitives) > 0 {
			prims = "`" + strings.Join(sm.MissingPrimitives, "`, `") + "`"
		}
		matchStr := "YES"
		if !sm.Matches {
			matchStr = "NO"
		}
		where := sm.File
		if sm.Lines != "" {
			where += ":" + sm.Lines
		}
		fmt.Fprintf(&b, "| %d | `%s` | `%s` | `%s` | `%s` | %s | `%s` | %s | %s |\n",
			sm.Index, sm.EntryID, sm.Function, where,
			sm.EmittedLabel, prims, sm.ManualVerdict, matchStr, escapeMDCell(sm.AuditNotes))
	}
	b.WriteString("\n")

	// 6. Duplicate Clusters
	b.WriteString("## 6. Duplicate & Behavioral Clusters\n\n")
	b.WriteString("### Cluster Summary by Kind\n\n")
	if full {
		b.WriteString("| Cluster Kind | Clusters | Removable Functions | Removable LOC | Notes |\n")
		b.WriteString("| --- | ---: | ---: | ---: | --- |\n")
	} else {
		b.WriteString("| Cluster Kind | Clusters | Removable Functions | Notes |\n")
		b.WriteString("| --- | ---: | ---: | --- |\n")
	}
	kindMeta := []struct {
		kind string
		note string
	}{
		{"shared-entrypoint", "Single Go entry point already reused across >= 2 adapter manifests"},
		{"ast-exact", "100% identical canonicalized AST SHA-256 structure"},
		{"ast-near", "Near-clone AST token sequences (Levenshtein similarity >= 0.78)"},
		{"duplicate-helper-island", "Duplicated wave* guard, regex, JSON getter, URL, and table helper islands"},
		{"behavioral-family", "Identical (kind, inputKind, outputShape) transformation signature (deduped from removable totals)"},
	}
	for _, km := range kindMeta {
		cnt, rf, rl := 0, 0, 0
		for _, c := range rep.DuplicateClusters {
			if c.ClusterKind == km.kind {
				cnt++
				rf += c.RemovableFunctions
				rl += c.RemovableLOC
			}
		}
		if full {
			fmt.Fprintf(&b, "| `%s` | %d | %d | %d | %s |\n", km.kind, cnt, rf, rl, km.note)
		} else {
			fmt.Fprintf(&b, "| `%s` | %d | %d | %s |\n", km.kind, cnt, rf, km.note)
		}
	}
	netClusters := s.DuplicateClusterCounts["ast-exact"] + s.DuplicateClusterCounts["ast-near"] + s.DuplicateClusterCounts["duplicate-helper-island"]
	if full {
		fmt.Fprintf(&b, "| **Net Deduplicated Removable (`ast-*` + `helper-island`)** | **%d** | **%d** | **%d** | **Formatter clones: -%d funcs / -%d LOC; Helper islands: -%d funcs / -%d LOC** |\n\n",
			netClusters,
			s.TotalRemovableFunctions, s.TotalRemovableLoc,
			s.FormatterRemovableFuncs, s.FormatterRemovableLoc,
			s.HelperIslandRemovableFuncs, s.HelperIslandRemovableLoc)
	} else {
		fmt.Fprintf(&b, "| **Net Deduplicated Removable (`ast-*` + `helper-island`)** | **%d** | **%d** | **Formatter clones: -%d funcs; Helper islands: -%d funcs** |\n\n",
			netClusters, s.TotalRemovableFunctions, s.FormatterRemovableFuncs, s.HelperIslandRemovableFuncs)
	}

	b.WriteString("### All Clusters\n\n")
	if full {
		b.WriteString("| Cluster ID | Kind | Members | Removable Funcs | Removable LOC | Proposed Shared Target | Summary |\n")
		b.WriteString("| --- | --- | ---: | ---: | ---: | --- | --- |\n")
	} else {
		b.WriteString("| Cluster ID | Kind | Members | Removable Funcs | Proposed Shared Target | Summary |\n")
		b.WriteString("| --- | --- | ---: | ---: | --- | --- |\n")
	}
	for _, c := range rep.DuplicateClusters {
		target := fmt.Sprintf("`%s(%s)`", c.ProposedSharedFormatter.Name, strings.Join(c.ProposedSharedFormatter.Params, ", "))
		if full {
			fmt.Fprintf(&b, "| `%s` | `%s` | %d | %d | %d | %s | %s |\n",
				c.ClusterID, c.ClusterKind, len(c.Members), c.RemovableFunctions, c.RemovableLOC, target, escapeMDCell(c.DifferencesSummary))
		} else {
			fmt.Fprintf(&b, "| `%s` | `%s` | %d | %d | %s | %s |\n",
				c.ClusterID, c.ClusterKind, len(c.Members), c.RemovableFunctions, target, escapeMDCell(c.DifferencesSummary))
		}
	}
	b.WriteString("\n")

	// 7. Wave*.go & Round2_*.go File Inventory
	b.WriteString("## 7. `wave*.go` & `round2_*.go` File Footprint\n\n")
	if full {
		b.WriteString("| File | Functions | LOC | Bytes |\n")
		b.WriteString("| --- | ---: | ---: | ---: |\n")
		for _, wf := range s.WaveFilesStats.PerFile {
			fmt.Fprintf(&b, "| `%s` | %d | %d | %s |\n", wf.File, wf.Functions, wf.LOC, formatCommaInt(wf.Bytes))
		}
	} else {
		b.WriteString("Per-file function / LOC / byte counts are in the git-ignored `docs/adapters/INVENTORY.full.md` (run `go run ./cmd/adapterinv`).\n")
	}
	b.WriteString("\n")

	// 8. Pure-Data Adapters
	b.WriteString("## 8. Pure-Data Declarative Adapters (Zero Custom Go Entry Points)\n\n")
	b.WriteString("| Adapter ID | Category | Twin Routes | HTML Routes | Declarative Modes | Universal |\n")
	b.WriteString("| --- | --- | ---: | ---: | --- | :---: |\n")
	for _, pa := range rep.PureDataAdapters {
		uStr := "no"
		if pa.UniversalEngine {
			uStr = "yes"
		}
		fmt.Fprintf(&b, "| `%s` | `%s` | %d | %d | `%s` | %s |\n",
			pa.AdapterID, pa.Category, pa.TwinRoutes, pa.HTMLRoutes, strings.Join(pa.Modes, "`, `"), uStr)
	}
	b.WriteString("\n")

	// 9. Complete Go Entry Points Catalog
	b.WriteString("## 9. Complete Go Entry Points Inventory\n\n")
	if full {
		b.WriteString("| Entry Point ID | Go Function | Location | LOC (Reachable) | Adapters / Routes | Fixtures | Behavioral Shape | Expressibility | Missing Primitives |\n")
		b.WriteString("| --- | --- | --- | ---: | ---: | ---: | --- | --- | --- |\n")
	} else {
		b.WriteString("| Entry Point ID | Go Function | File | Adapters / Routes | Fixtures | Behavioral Shape | Expressibility | Missing Primitives |\n")
		b.WriteString("| --- | --- | --- | ---: | ---: | --- | --- | --- |\n")
	}
	for _, ep := range rep.EntryPoints {
		prims := "-"
		if len(ep.MissingPrimitives) > 0 {
			prims = "`" + strings.Join(ep.MissingPrimitives, "`, `") + "`"
		}
		if full {
			fmt.Fprintf(&b, "| `%s` | `%s` | `%s:%d-%d` | %d (%d) | %d / %d | %d | `%s` | `%s` | %s |\n",
				ep.ID, ep.Function, ep.File, ep.StartLine, ep.EndLine,
				ep.LOC, ep.ReachableLOC, ep.AdapterCount, ep.RouteCount, len(ep.Fixtures),
				ep.BehavioralSig, ep.Expressibility, prims)
		} else {
			fmt.Fprintf(&b, "| `%s` | `%s` | `%s` | %d / %d | %d | `%s` | `%s` | %s |\n",
				ep.ID, ep.Function, ep.File, ep.AdapterCount, ep.RouteCount, len(ep.Fixtures),
				ep.BehavioralSig, ep.Expressibility, prims)
		}
	}

	out := bytes.ReplaceAll(b.Bytes(), []byte("\r\n"), []byte("\n"))
	return out
}

func escapeMDCell(s string) string {
	clean := strings.ReplaceAll(s, "\r", "")
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "|", "\\|")
	return strings.TrimSpace(clean)
}

func escapeMDCellKeepTicks(s string) string {
	// Escape `|` outside backticks or everywhere in table cell so GFM columns never split!
	// Note: in GFM tables, even `|` inside inline code spans splits table cells unless escaped as `\|`!
	clean := strings.ReplaceAll(s, "\r", "")
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "|", "\\|")
	return strings.TrimSpace(clean)
}

func formatCommaInt(n int) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var out strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		out.WriteString(s[:rem])
		if len(s) > rem {
			out.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			out.WriteByte(',')
		}
		out.WriteString(s[i : i+3])
	}
	return out.String()
}
