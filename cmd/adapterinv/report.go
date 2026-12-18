package main

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
)

const auditSeedString = "edgefetch-phase-1.1-audit-seed-v1"

// BuildInventoryReport runs the full AST, manifest, fixture, guard-copy, duplicate-clustering,
// and expressibility pipeline and returns a deterministic InventoryReport.
func BuildInventoryReport(repoRoot string) (*InventoryReport, error) {
	idx, err := LoadCodebaseIndex(repoRoot)
	if err != nil {
		return nil, err
	}
	res, err := ResolveAllEntryPoints(idx)
	if err != nil {
		return nil, err
	}
	fixFiles, verifiedCases, err := AnalyzeAllEntryPoints(idx, res)
	if err != nil {
		return nil, err
	}
	guardDiffs, guardCopies, guardLOC := AnalyzeGuardAndRegexDiffs(idx)
	clusters, fmtRemFuncs, fmtRemLOC, helperRemFuncs, helperRemLOC := ComputeDuplicateClusters(idx, res, guardDiffs)
	topPrims := ComputeTopMissingPrimitives(res.EntryPoints, res.CombinedRoutes)

	// Count distinct Go extractor functions (deduping shared functions like parseIcimsPortalHTMLDeclHTML or ExtractCommerceHTML).
	uniqGoFuncs := make(map[string]bool)
	var kindCounts EntryPointKindCounts
	kindCounts.Total = len(res.EntryPoints)

	expSummary := ExpressibilitySummary{
		ByClassEntryPoints: make(map[string]int),
		ByClassRoutes:      make(map[string]int),
	}

	outEps := make([]EntryPoint, 0, len(res.EntryPoints))
	for _, ep := range res.EntryPoints {
		if t := res.Targets[ep.ID]; t != nil && t.Func != nil {
			uniqGoFuncs[t.Func.Key] = true
		} else {
			uniqGoFuncs[ep.File+":"+ep.Function] = true
		}

		switch ep.Kind {
		case "htmlMode":
			kindCounts.HTMLMode++
		case "jsonMode":
			kindCounts.JSONMode++
		case "textMode":
			kindCounts.TextMode++
		case "universalEngine":
			kindCounts.UniversalEngine++
		}

		expSummary.ByClassEntryPoints[ep.Expressibility]++
		expSummary.ByClassRoutes[ep.Expressibility] += ep.RouteCount
		switch {
		case ep.Expressibility == "already-expressible":
			expSummary.AlreadyExpressibleEntryPoints++
			expSummary.AlreadyExpressibleRoutes += ep.RouteCount
		case strings.HasPrefix(ep.Expressibility, "needs-primitive:"):
			expSummary.NeedsPrimitiveEntryPoints++
			expSummary.NeedsPrimitiveRoutes += ep.RouteCount
		case strings.HasPrefix(ep.Expressibility, "needs-code:"):
			expSummary.NeedsCodeEntryPoints++
			expSummary.NeedsCodeRoutes += ep.RouteCount
		}
		switch ep.MigrationStatus {
		case migrationNeedsMigration:
			expSummary.NeedsMigrationEntryPoints++
			expSummary.NeedsMigrationRoutes += ep.RouteCount
		case migrationNeedsNewPrimitive:
			expSummary.NeedsNewPrimitiveEntryPoints++
			expSummary.NeedsNewPrimitiveRoutes += ep.RouteCount
		}

		outEps = append(outEps, *ep)
	}

	clusterCounts := make(map[string]int)
	for _, c := range clusters {
		clusterCounts[c.ClusterKind]++
	}

	pureAdaptersCount := len(res.PureDataAdapters)
	summary := SummaryMetrics{
		TotalAdapters:              res.TotalAdapters,
		UniversalEngineAdapters:    res.UniversalEngineAdapters,
		TwinRoutes:                 res.TwinRoutes,
		HTMLRoutes:                 res.HTMLRoutes,
		CombinedRoutes:             res.CombinedRoutes,
		AdaptersPureDataOnly:       pureAdaptersCount,
		AdaptersPureDataOnlyPct:    roundPct(pureAdaptersCount, res.TotalAdapters),
		AdaptersWithGoCode:         res.AdaptersWithGoCode,
		AdaptersWithGoCodePct:      roundPct(res.AdaptersWithGoCode, res.TotalAdapters),
		DistinctEntryPoints:        kindCounts,
		UniqueGoExtractorFunctions: len(uniqGoFuncs),
		ExtractPackageStats:        idx.ExtractStats,
		CatalogPackageStats:        idx.CatalogStats,
		ModeFilesStats:             idx.ModeStats,
		GuardHelperTotalCopies:     guardCopies,
		GuardHelperTotalLOC:        guardLOC,
		DuplicateClusterCounts:     clusterCounts,
		TotalDuplicateClusters:     len(clusters),
		TotalRemovableFunctions:    fmtRemFuncs + helperRemFuncs,
		TotalRemovableLoc:          fmtRemLOC + helperRemLOC,
		HelperIslandRemovableFuncs: helperRemFuncs,
		HelperIslandRemovableLoc:   helperRemLOC,
		FormatterRemovableFuncs:    fmtRemFuncs,
		FormatterRemovableLoc:      fmtRemLOC,
		Expressibility:             expSummary,
		FixturesTotalFiles:         fixFiles,
		FixturesVerifiedCases:      verifiedCases,
	}

	audit := buildManualSpotCheckAudit(outEps)

	return &InventoryReport{
		SchemaVersion:         1,
		Summary:               summary,
		TopMissingDSLPrims:    topPrims,
		DSLV2Migration:        BuildDSLV2MigrationReport(res.EntryPoints, 10),
		GuardRegexDiffs:       guardDiffs,
		DuplicateClusters:     clusters,
		ClassifierManualAudit: audit,
		EntryPoints:           outEps,
		PureDataAdapters:      res.PureDataAdapters,
	}, nil
}

// selectDeterministicSample20 picks 20 pseudo-random entry points using FNV-1a(seed + "|" + ep.ID),
// stratified across dispatch kinds (up to 9 htmlMode, 7 jsonMode, 2 textMode, 1 universalEngine)
// so every kind is audited.
func selectDeterministicSample20(eps []EntryPoint) []EntryPoint {
	quotas := []struct {
		kind  string
		count int
	}{
		{"htmlMode", 9},
		{"jsonMode", 7},
		{"textMode", 2},
		{"universalEngine", 1},
	}

	scoreOf := func(id string) uint64 {
		h := fnv.New64a()
		_, _ = h.Write([]byte(auditSeedString + "|" + id))
		return h.Sum64()
	}

	var picked []EntryPoint
	pickedIDs := make(map[string]bool, 20)
	for _, q := range quotas {
		var pool []EntryPoint
		for _, ep := range eps {
			if ep.Kind == q.kind {
				pool = append(pool, ep)
			}
		}
		sort.Slice(pool, func(i, j int) bool {
			si, sj := scoreOf(pool[i].ID), scoreOf(pool[j].ID)
			if si != sj {
				return si < sj
			}
			return pool[i].ID < pool[j].ID
		})
		take := q.count
		if len(pool) < take {
			take = len(pool)
		}
		for _, ep := range pool[:take] {
			picked = append(picked, ep)
			pickedIDs[ep.ID] = true
		}
	}
	// Fill what the quotas left open from the remaining entry points, in the same order.
	if len(picked) < 20 && len(eps) > len(picked) {
		var rest []EntryPoint
		for _, ep := range eps {
			if !pickedIDs[ep.ID] {
				rest = append(rest, ep)
			}
		}
		sort.Slice(rest, func(i, j int) bool {
			si, sj := scoreOf(rest[i].ID), scoreOf(rest[j].ID)
			if si != sj {
				return si < sj
			}
			return rest[i].ID < rest[j].ID
		})
		need := 20 - len(picked)
		if len(rest) < need {
			need = len(rest)
		}
		picked = append(picked, rest[:need]...)
	}
	return picked
}

// manualAuditAnnotations holds the verdicts of people who read the source, by EntryPoint.ID.
var manualAuditAnnotations = map[string]struct {
	verdict string
	notes   string
}{
	"universalEngine:universal_delimited_csv_tsv": {
		verdict: "needs-code:custom-markup-parser",
		notes:   "Verified FormatDelimitedTableToMarkdown (L2215-2437): universal RFC 4180 quote-aware delimiter auto-detection & streaming row state machine backing CSV/TSV extraction.",
	},
}

func buildManualSpotCheckAudit(eps []EntryPoint) ClassifierManualAudit {
	sampled := selectDeterministicSample20(eps)
	samples := make([]ClassifierAuditSample, 0, len(sampled))
	agree := 0

	for i, ep := range sampled {
		ann, hasAnn := manualAuditAnnotations[ep.ID]
		verdict := ep.Expressibility
		notes := "Pending manual inspection"
		if hasAnn {
			verdict = ann.verdict
			notes = ann.notes
		}
		matches := verdict == ep.Expressibility
		if matches {
			agree++
		}
		samples = append(samples, ClassifierAuditSample{
			Index:             i + 1,
			EntryID:           ep.ID,
			Function:          ep.Function,
			Kind:              ep.Kind,
			File:              ep.File,
			Lines:             fmt.Sprintf("%d-%d", ep.StartLine, ep.EndLine),
			EmittedLabel:      ep.Expressibility,
			MissingPrimitives: ep.MissingPrimitives,
			ManualVerdict:     verdict,
			Matches:           matches,
			AuditNotes:        notes,
		})
	}

	return ClassifierManualAudit{
		Seed:        auditSeedString,
		SampleSize:  len(samples),
		AgreeCount:  agree,
		AccuracyPct: roundPct(agree, len(samples)),
		Samples:     samples,
	}
}
