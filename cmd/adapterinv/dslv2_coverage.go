package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// dslV2Coverage names the DSL v2 feature(s) that already implement one inventory primitive. `Ops` are Stage 2
// `steps[].op` names and `Fields` are dot-paths of JSON keys in `dsl.Spec` (`[]` marks a slice or map element).
// `TestDSLV2CoverageTableReferencesRealFeatures` checks every entry against the dsl package and the manifest
// validator, so the table cannot claim a feature that does not exist.
type dslV2Coverage struct {
	Ops    []string
	Fields []string
}

// dslV2PrimitiveCoverage lists the classifier primitives (`primitiveDescriptions`) that DSL v2 (`dsl: 2`) already
// expresses. An entry point whose `missingPrimitives` are all in this table only needs migrating to `dsl: 2`; a
// primitive missing from it needs a new DSL feature first.
var dslV2PrimitiveCoverage = map[string]dslV2Coverage{
	"array-dedupe-merge":      {Fields: []string{"emit.sections[].dedupeBy.keyPaths", "emit.sections[].dedupeBy.mergeTextPaths"}},
	"array-filter":            {Fields: []string{"emit.sections[].filter", "collections[].filter"}},
	"array-group-by":          {Ops: []string{"count"}, Fields: []string{"emit.sections[].groupBy.field"}},
	"array-sort":              {Fields: []string{"emit.sections[].sort", "collections[].sort"}},
	"csv-tsv-table":           {Fields: []string{"source.delimited.sep", "source.delimited.columns"}},
	"currency-format":         {Ops: []string{"formatCurrency"}},
	"date-format":             {Ops: []string{"formatDate"}},
	"html-select-all":         {Fields: []string{"source.html.selectAll", "vars[].cssAllText"}},
	"html-table-kv":           {Fields: []string{"source.html.tables", "source.html.dlKv"}},
	"hydration-balanced-json": {Fields: []string{"source.hydration.assignPrefixes", "source.hydration.balancedKey", "source.html.embeddedBalancedKey"}},
	"kv-object-table":         {Fields: []string{"emit.kvTables", "collections[].objectEntries"}},
	"lookup-switch":           {Ops: []string{"lookup", "when"}},
	"multi-shape-dispatch":    {Fields: []string{"variants[].when", "fallback"}},
	"negative-shell-guard":    {Fields: []string{"guard.rejectNegativeShell", "guard.genericTitles", "guard.extraNotFoundSubstrings"}},
	"nested-sections":         {Fields: []string{"emit.sections[].subsectionsArrayPath", "emit.sections[].groupBy"}},
	"number-format":           {Ops: []string{"formatNumber"}},
	"parse-json-in-string":    {Ops: []string{"parseJson", "trimPrefix"}},
	"slug-case-format":        {Ops: []string{"slugToTitle", "case"}},
	"string-split-join":       {Ops: []string{"split", "join"}},
	"unit-bytes-duration":     {Ops: []string{"formatBytes", "formatDuration", "formatUnit"}},
	"xml-feed-namespaces":     {Fields: []string{"source.xml.namespaces", "source.xml.fields"}},
}

// needsCodeDescriptions explains the `needs-code:*` classes, which stay in Go (see `docs/dsl/PRIMITIVES-RFC.md` section 5).
var needsCodeDescriptions = map[string]string{
	"needs-code:binary-or-pdf":                  "Binary formats (PDF, zip/gzip sniffing) decoded in Go",
	"needs-code:complex-graph-or-state-machine": "Recursive tree walks, schema-agnostic auto-renderers, or multi-pass state machines",
	"needs-code:cryptographic-or-checksum":      "Check-digit or checksum math (GTIN/GS1); RFC P8 would cover the GTIN case",
	"needs-code:custom-markup-parser":           "Hand-written line or markup-dialect parsers (security.txt, BBCode, KML)",
	"needs-code:streaming-partial-json":         "Streaming JSON token decoding of bodies larger than the DSL JSON byte cap",
}

// Migration status of a Go entry point, derived from `expressibility` + `dslV2PrimitiveCoverage`.
const (
	migrationNeedsMigration    = "needs-migration"
	migrationNeedsNewPrimitive = "needs-new-primitive"
	migrationNeedsCode         = "needs-code"
)

// classifyMigrationStatus returns an entry point's DSL v2 migration status and the capabilities DSL v2 still lacks
// for it: its `missingPrimitives` that are not in `dslV2PrimitiveCoverage`, plus the `detectDSLV2Gaps` results.
// The status is `needs-migration` when DSL v2 can express it today (including `already-expressible`),
// `needs-new-primitive` when anything is uncovered, and `needs-code` for the `needs-code:*` classes.
func classifyMigrationStatus(expressibility string, missing, v2Gaps []string) (status string, uncovered []string) {
	uncovered = []string{}
	if strings.HasPrefix(expressibility, "needs-code:") {
		return migrationNeedsCode, uncovered
	}
	seen := map[string]bool{}
	for _, p := range append(append([]string{}, missing...), v2Gaps...) {
		if _, ok := dslV2PrimitiveCoverage[p]; !ok && !seen[p] {
			seen[p] = true
			uncovered = append(uncovered, p)
		}
	}
	sort.Strings(uncovered)
	if len(uncovered) > 0 {
		return migrationNeedsNewPrimitive, uncovered
	}
	return migrationNeedsMigration, uncovered
}

// dslV2FeaturesFor lists the DSL v2 ops (`op:<name>`) and spec fields that cover `prims`, sorted and de-duplicated.
func dslV2FeaturesFor(prims []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, p := range prims {
		cov := dslV2PrimitiveCoverage[p]
		for _, op := range cov.Ops {
			if k := "op:" + op; !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
		for _, f := range cov.Fields {
			if !seen[f] {
				seen[f] = true
				out = append(out, f)
			}
		}
	}
	sort.Strings(out)
	return out
}

// BuildDSLV2MigrationReport ranks what still stands between the Go entry points and `dsl: 2`: blockers (primitives
// DSL v2 lacks, then `needs-code:*` classes) and the largest entry points DSL v2 can already express.
func BuildDSLV2MigrationReport(entryPoints []*EntryPoint, limit int) DSLV2MigrationReport {
	type agg struct {
		kind     string
		eps      int
		routes   int
		examples []string
	}
	blockers := map[string]*agg{}
	add := func(key, kind string, ep *EntryPoint) {
		a := blockers[key]
		if a == nil {
			a = &agg{kind: kind}
			blockers[key] = a
		}
		a.eps++
		a.routes += ep.RouteCount
		a.examples = append(a.examples, ep.ID)
	}
	var targets []*EntryPoint
	for _, ep := range entryPoints {
		switch ep.MigrationStatus {
		case migrationNeedsNewPrimitive:
			for _, p := range ep.UncoveredPrimitives {
				add(p, "new-primitive", ep)
			}
		case migrationNeedsCode:
			add(ep.Expressibility, "code", ep)
		case migrationNeedsMigration:
			targets = append(targets, ep)
		}
	}

	keys := make([]string, 0, len(blockers))
	for k := range blockers {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := blockers[keys[i]], blockers[keys[j]]
		if a.kind != b.kind {
			return a.kind == "new-primitive" // missing DSL features rank above irreducible Go
		}
		if a.routes != b.routes {
			return a.routes > b.routes
		}
		if a.eps != b.eps {
			return a.eps > b.eps
		}
		return keys[i] < keys[j]
	})
	rep := DSLV2MigrationReport{
		CoveredPrimitives:    len(dslV2PrimitiveCoverage),
		ClassifierPrimitives: len(primitiveDescriptions),
		TopBlockers:          []MigrationBlockerRank{},
		TopMigrationTargets:  []MigrationTargetRef{},
	}
	for i, k := range keys {
		if i >= limit {
			break
		}
		a := blockers[k]
		sort.Strings(a.examples)
		desc := dslV2GapDescriptions[k]
		if desc == "" {
			desc = primitiveDescriptions[k]
		}
		if desc == "" {
			desc = needsCodeDescriptions[k]
		}
		rep.TopBlockers = append(rep.TopBlockers, MigrationBlockerRank{
			Rank:               i + 1,
			Blocker:            k,
			Kind:               a.kind,
			Description:        desc,
			EntryPoints:        a.eps,
			Routes:             a.routes,
			ExampleEntryPoints: capSlice(a.examples, 4),
		})
	}

	sort.Slice(targets, func(i, j int) bool {
		if targets[i].RouteCount != targets[j].RouteCount {
			return targets[i].RouteCount > targets[j].RouteCount
		}
		if targets[i].AdapterCount != targets[j].AdapterCount {
			return targets[i].AdapterCount > targets[j].AdapterCount
		}
		return targets[i].ID < targets[j].ID
	})
	for i, ep := range targets {
		if i >= limit {
			break
		}
		rep.TopMigrationTargets = append(rep.TopMigrationTargets, MigrationTargetRef{
			Rank:           i + 1,
			EntryPointID:   ep.ID,
			Function:       ep.Function,
			Kind:           ep.Kind,
			Routes:         ep.RouteCount,
			Adapters:       ep.AdapterCount,
			Expressibility: ep.Expressibility,
			DSLV2Features:  dslV2FeaturesFor(ep.MissingPrimitives),
		})
	}
	return rep
}

// renderDSLV2MigrationSection writes the DSL v2 migration status: what DSL v2 already covers, the entry points that
// only need migrating, and the ranked blockers (missing DSL v2 capabilities, then irreducible Go).
func renderDSLV2MigrationSection(b io.Writer, rep *InventoryReport) {
	s := rep.Summary.Expressibility
	m := rep.DSLV2Migration
	io.WriteString(b, "### DSL v2 Migration Status\n\n")
	fmt.Fprintf(b, "> DSL v2 (`dsl: 2`) already implements %d of the %d classifier primitives above (see `cmd/adapterinv/dslv2_coverage.go`). "+
		"An entry point is `needs-migration` when every primitive it needs exists in DSL v2, and `needs-new-primitive` when it needs a capability DSL v2 lacks "+
		"(an uncovered primitive, or a gap from `docs/dsl/PRIMITIVES-RFC.md` detected in its Go code).\n\n", m.CoveredPrimitives, m.ClassifierPrimitives)
	io.WriteString(b, "| Migration Status | Go Entry Points | % of Entry Points | Go-Backed Routes | % of Go-Backed Routes |\n")
	io.WriteString(b, "| --- | ---: | ---: | ---: | ---: |\n")
	total := rep.Summary.DistinctEntryPoints.Total
	goRoutes := rep.Summary.CombinedRoutes.GoBacked
	for _, row := range []struct {
		label     string
		eps, rtes int
	}{
		{"`needs-migration` (expressible in DSL v2 today)", s.NeedsMigrationEntryPoints, s.NeedsMigrationRoutes},
		{"`needs-new-primitive` (DSL v2 lacks a capability)", s.NeedsNewPrimitiveEntryPoints, s.NeedsNewPrimitiveRoutes},
		{"`needs-code` (irreducible procedural Go)", s.NeedsCodeEntryPoints, s.NeedsCodeRoutes},
	} {
		fmt.Fprintf(b, "| %s | %d | %.2f%% | %d | %.2f%% |\n", row.label, row.eps, roundPct(row.eps, total), row.rtes, roundPct(row.rtes, goRoutes))
	}
	io.WriteString(b, "\n#### Top Migration Blockers (by Go-backed routes)\n\n")
	io.WriteString(b, "| Rank | Blocker | Kind | Entry Points | Routes | Description | Examples |\n")
	io.WriteString(b, "| ---: | --- | --- | ---: | ---: | --- | --- |\n")
	for _, r := range m.TopBlockers {
		fmt.Fprintf(b, "| %d | `%s` | %s | %d | %d | %s | %s |\n", r.Rank, r.Blocker, r.Kind, r.EntryPoints, r.Routes,
			escapeMDCell(r.Description), escapeMDCellKeepTicks("`"+strings.Join(r.ExampleEntryPoints, "`, `")+"`"))
	}
	io.WriteString(b, "\n#### Top Migration Targets (expressible in DSL v2 today, by routes)\n\n")
	io.WriteString(b, "| Rank | Entry Point | Function | Kind | Routes | Adapters | DSL v2 Features |\n")
	io.WriteString(b, "| ---: | --- | --- | --- | ---: | ---: | --- |\n")
	for _, r := range m.TopMigrationTargets {
		feats := "-"
		if len(r.DSLV2Features) > 0 {
			feats = "`" + strings.Join(r.DSLV2Features, "`, `") + "`"
		}
		fmt.Fprintf(b, "| %d | `%s` | `%s` | %s | %d | %d | %s |\n", r.Rank, r.EntryPointID, r.Function, r.Kind, r.Routes, r.Adapters, escapeMDCellKeepTicks(feats))
	}
	io.WriteString(b, "\n")
}
