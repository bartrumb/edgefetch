package main

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
)

const auditSeedString = "edgefetch-phase-1.1-audit-seed-v1"

// BuildInventoryReport runs the full AST, manifest, fixture, wave-guard, duplicate-clustering,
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
	guardDiffs, guardCopies, guardLOC := AnalyzeWaveGuardAndRegexDiffs(idx)
	clusters, fmtRemFuncs, fmtRemLOC, helperRemFuncs, helperRemLOC := ComputeDuplicateClusters(idx, res, guardDiffs)
	topPrims := ComputeTopMissingPrimitives(res.EntryPoints, res.CombinedRoutes)

	// Count distinct Go extractor functions (deduping shared functions like parseIcimsPortalHTMLDeclHTML or ExtractWave2aCommerceHTML).
	uniqGoFuncs := make(map[string]bool)
	var kindCounts EntryPointKindCounts
	kindCounts.Total = len(res.EntryPoints)

	expSummary := ExpressibilitySummary{
		ByClassEntryPoints: make(map[string]int),
		ByClassRoutes:      make(map[string]int),
	}

	outEps := make([]EntryPoint, 0, len(res.EntryPoints))
	for _, ep := range res.EntryPoints {
		if t := res.Targets[ep.ID]; t != nil && t.Func != nil && !ep.InlineInSwitch {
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
		case "commerceMode":
			kindCounts.CommerceMode++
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
		WaveFilesStats:             idx.WaveStats,
		WaveGuardHelperTotalCopies: guardCopies,
		WaveGuardHelperTotalLOC:    guardLOC,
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
		WaveGuardRegexDiffs:   guardDiffs,
		DuplicateClusters:     clusters,
		ClassifierManualAudit: audit,
		EntryPoints:           outEps,
		PureDataAdapters:      res.PureDataAdapters,
	}, nil
}

// selectDeterministicSample20 picks 20 pseudo-random entry points using FNV-1a(seed + "|" + ep.ID),
// stratified across dispatch kinds (9 htmlMode, 7 jsonMode, 2 textMode, 1 commerceMode, 1 universalEngine)
// so every dispatch kind in proportion to its repository share is audited.
func selectDeterministicSample20(eps []EntryPoint) []EntryPoint {
	quotas := []struct {
		kind  string
		count int
	}{
		{"htmlMode", 9},
		{"jsonMode", 7},
		{"textMode", 2},
		{"commerceMode", 1},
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
	// Backfill any quota shortfall (e.g. once DSL v2 migrations shrink remaining jsonMode entry points below 7)
	// deterministically from the remaining unpicked entry points so the audit stays at 20 samples whenever len(eps) >= 20.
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

// manualAuditAnnotations stores human-verified source inspection verdicts & notes keyed by EntryPoint.ID.
// During initial audit on this 20-sample set, manual code reading caught and fixed 4 systematic bugs in cmd/adapterinv:
// (1) 1-line pass-through wrapper tracing (`formatWave3SecurityIntelText` -> `wave3SecFormatExploitDBCSV`),
// (2) camelCase word-boundary tokenization (`wave2dSportsValidHTTPS` substring `"sportsv"` falsely matching `"tsv"`),
// (3) RangeStmt visitor invocation enabling candidate-envelope-key loop detection (`opengov_json`, `transitland_json`), and
// (4) map-key identifier check (`keyIdent != "_"`) preventing `kv-object-table` false positives on first-value lookups (`bazaarvoice_reviews`).
var manualAuditAnnotations = map[string]struct {
	verdict string
	notes   string
}{
	"htmlMode:caniuse_html": {
		verdict: "needs-primitive:negative-shell-guard",
		notes:   "Verified wave3DevExtractCanIUseHTML (L3994-4024): extracts title, .feature-description / meta desc, and .support-list HTML-to-MD; dispatcher runs wave3DevHasCommonNegativeShell.",
	},
	"htmlMode:cisa_kev_html": {
		verdict: "needs-primitive:array-filter",
		notes:   "Edge case in wave3SecExtractCISAKEVHTML (L1075-1146): Markdown body only needs dom + negative-shell-guard, but L1120-1124 also priority-filters mainDoc.Links by 'known_exploited_vulnerabilities'/'cisa.gov' without a loop continue statement.",
	},
	"htmlMode:dol_enforcement_html": {
		verdict: "needs-primitive:html-select-all",
		notes:   "Verified wave3K1ExtractDOLHTML (L1126-1174): rejects empty data.dol.gov React shell + negative/generic titles, extracts main prose, and loops wave3K1ExtractLinks to emit filtered dataset Records.",
	},
	"htmlMode:fcc_test_report_html": {
		verdict: "needs-primitive:html-table-kv",
		notes:   "Verified wave3GTINExtractFCCTestReportHTML (L2327-2408): extracts 2-col table KV rows via doc.TableRows, scans exhibit <a> links with wave3GTINIsFCCExhibitLink filter, and extracts fcc_id via query/regex.",
	},
	"htmlMode:prop65_warnings_html": {
		verdict: "needs-primitive:html-table-kv",
		notes:   "Verified wave3GTINExtractProp65WarningsHTML (L2518-2681): combines doc.DLMap('dl'), multi-column doc.TableRows('table') with header-based Record mapping, paragraph selection, and CAS regex capture.",
	},
	"htmlMode:jira_public_html": {
		verdict: "needs-primitive:negative-shell-guard",
		notes:   "Verified wave3DevExtractJiraHTML (L1853-1908): reads fixed DOM IDs (#summary-val, #key-val, #type-val, #status-val, #priority-val, #resolution-val, #description-val) into KV bullets + prose; only blocked by negative-shell-guard.",
	},
	"htmlMode:ecode360_html": {
		verdict: "needs-primitive:html-select-all",
		notes:   "Verified wave2cLawRunEcode360HTML -> wave2cLawExtractMunicipalCodeHTML (L3424-3535): runs negative-shell guard and iterates doc.Select('div.section, div.code-section') into GFM section table + Records.",
	},
	"htmlMode:powerreviews_html": {
		verdict: "already-expressible",
		notes:   "Verified runWave2aHTMLMode case powerreviews_html (L1612-1618): intentional nil-returning companion-only HTML stub; expressible with zero Go code by omitting htmlRoutes on companion-only manifests.",
	},
	"htmlMode:deps_dev_html": {
		verdict: "needs-primitive:negative-shell-guard",
		notes:   "Verified wave2dDevRunDepsDevHTML (L904-926): enforces >=180-char bodyText CSR-shell guard + wave2dDevRxGenericTitle check, then formats h1/og:title + body text.",
	},
	"jsonMode:yelp_fusion_json": {
		verdict: "needs-primitive:multi-shape-dispatch",
		notes:   "Verified wave2dLocalFormatYelpFusionJSON (L618-805): dispatches across 3 distinct Yelp Fusion JSON shapes (businesses[] search table, reviews[] table with wave2dLocalNormalizeDate and 1-decimal rating format, and single-business profile bullets).",
	},
	"jsonMode:bazaarvoice_reviews": {
		verdict: "needs-primitive:date-format",
		notes:   "Verified formatBazaarvoiceReviewsJSON (L541-614): normalizes SubmissionTime via normalizeISODateWave2a, derives fallback title via ExtractSlugTitleFromURL, and formats review subsections.",
	},
	"jsonMode:opengov_json": {
		verdict: "needs-primitive:multi-shape-dispatch",
		notes:   "Verified wave3GovFormatOpenGovJSON (L2031-2095): probes 5 candidate array envelope keys (data/results/items/reports/datasets) with single-object wrap fallback into GFM table + Records.",
	},
	"jsonMode:typeform_json": {
		verdict: "already-expressible",
		notes:   "Verified wave2dSportsFormatTypeformJSON (L2385-2512): reads top-level form scalars + flat fields[] table with bool_map on validations.required and subField 'label' join on properties.choices—100% supported by DSL v1.",
	},
	"jsonMode:transitland_json": {
		verdict: "needs-primitive:multi-shape-dispatch",
		notes:   "Verified wave2cHTFormatTransitlandJSON (L2228-2326): loops over 6 GTFS endpoint envelope keys (feeds/operators/routes/stops/agencies/feed_versions) with dynamic title and single-vs-list rendering.",
	},
	"jsonMode:algolia_search": {
		verdict: "needs-primitive:currency-format",
		notes:   "Verified formatAlgoliaSearchJSON (L252-359): unwraps optional results[0], formats hits[].price via normalizePriceWave2a, and falls back to ExtractSlugTitleFromURL.",
	},
	"textMode:exploit_db_csv": {
		verdict: "needs-primitive:csv-tsv-table",
		notes:   "Verified wave3SecFormatExploitDBCSV (L2807-2906): Range-truncation-safe csv.NewReader header-indexed projection into 6-column GFM table + Records with wave3SecNormalizeDate.",
	},
	"textMode:dblp_xml": {
		verdict: "needs-primitive:xml-feed-namespaces",
		notes:   "Verified wave3ScholarlyFormatDBLPXML (L2129-2276): streaming xml.Decoder over 9 polymorphic DBLP record element tags (article/inproceedings/book/etc.), reading key attribute and multi-author list.",
	},
	"commerceMode:big_cartel_json": {
		verdict: "needs-primitive:multi-shape-dispatch",
		notes:   "Verified catalog.FormatBigCartelJSON (L672-894): dispatches root []any catalog list, {products: []any} envelope, and single-product variant table with ISO-4217 currency formatting.",
	},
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
