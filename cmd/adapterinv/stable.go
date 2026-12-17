package main

import "regexp"

// The committed docs/adapters/INVENTORY.{json,md} hold only facts that change when adapters, routes, fixtures or
// classifications change. Source positions and code-size metrics (line spans, LOC, bytes, function counts) change on
// every unrelated Go edit and used to make two independent branches conflict on the inventory, so they live only in
// the generated, git-ignored docs/adapters/INVENTORY.full.{json,md}.

var (
	goFileLineRe = regexp.MustCompile(`(\.go):\d+(?:-\d+)?`)
	locSuffixRe  = regexp.MustCompile(`, -?\d+ LOC\)`)
	locParenRe   = regexp.MustCompile(` \(\d+ LOC\)`)
)

// stripSourcePosition turns "file.go:12-40 (fn, 29 LOC)" into "file.go (fn)" and "8 helpers (560 LOC): ..." into
// "8 helpers: ...".
func stripSourcePosition(s string) string {
	s = goFileLineRe.ReplaceAllString(s, "$1")
	s = locSuffixRe.ReplaceAllString(s, ")")
	return locParenRe.ReplaceAllString(s, "")
}

// stableInventoryView returns a copy of rep with every source position and code-size metric cleared. rep is not
// modified.
func stableInventoryView(rep *InventoryReport) *InventoryReport {
	out := *rep

	s := rep.Summary
	s.ExtractPackageStats = PackageCodeStats{}
	s.CatalogPackageStats = PackageCodeStats{}
	s.WaveFilesStats = WaveCodeStats{}
	s.WaveGuardHelperTotalLOC = 0
	s.TotalRemovableLoc = 0
	s.HelperIslandRemovableLoc = 0
	s.FormatterRemovableLoc = 0
	out.Summary = s

	out.EntryPoints = make([]EntryPoint, len(rep.EntryPoints))
	for i, ep := range rep.EntryPoints {
		ep.StartLine, ep.EndLine, ep.LOC, ep.ReachableLOC = 0, 0, 0, 0
		out.EntryPoints[i] = ep
	}

	out.WaveGuardRegexDiffs = make([]WaveGuardRoleDiff, len(rep.WaveGuardRegexDiffs))
	for i, g := range rep.WaveGuardRegexDiffs {
		g.TotalLOC, g.RemovableLOC = 0, 0
		variants := make([]WaveGuardVariantDiff, len(g.DeltaTokensByVariant))
		for j, v := range g.DeltaTokensByVariant {
			occs := make([]string, len(v.Occurrences))
			for k, o := range v.Occurrences {
				occs[k] = stripSourcePosition(o)
			}
			v.Occurrences = occs
			variants[j] = v
		}
		g.DeltaTokensByVariant = variants
		out.WaveGuardRegexDiffs[i] = g
	}

	out.DuplicateClusters = make([]DuplicateCluster, len(rep.DuplicateClusters))
	for i, c := range rep.DuplicateClusters {
		c.RemovableLOC = 0
		members := make([]string, len(c.Members))
		for k, m := range c.Members {
			members[k] = stripSourcePosition(m)
		}
		c.Members = members
		c.DifferencesSummary = stripSourcePosition(c.DifferencesSummary)
		out.DuplicateClusters[i] = c
	}

	audit := rep.ClassifierManualAudit
	audit.Samples = make([]ClassifierAuditSample, len(rep.ClassifierManualAudit.Samples))
	for i, sm := range rep.ClassifierManualAudit.Samples {
		sm.Lines = ""
		audit.Samples[i] = sm
	}
	out.ClassifierManualAudit = audit

	return &out
}
