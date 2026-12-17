package main

// InventoryReport is the root deterministic JSON structure written to docs/adapters/INVENTORY.json.
type InventoryReport struct {
	SchemaVersion         int                   `json:"schemaVersion"`
	Summary               SummaryMetrics        `json:"summary"`
	TopMissingDSLPrims    []PrimitiveUnlockRank `json:"topMissingPrimitives"`
	DSLV2Migration        DSLV2MigrationReport  `json:"dslV2Migration"`
	WaveGuardRegexDiffs   []WaveGuardRoleDiff   `json:"waveGuardRegexDiffs"`
	DuplicateClusters     []DuplicateCluster    `json:"duplicateClusters"`
	ClassifierManualAudit ClassifierManualAudit `json:"classifierManualAudit"`
	EntryPoints           []EntryPoint          `json:"entryPoints"`
	PureDataAdapters      []PureDataAdapterRef  `json:"pureDataAdapters"`
}

// SummaryMetrics holds repository-wide adapter, route, LOC, duplicate, and expressibility totals.
type SummaryMetrics struct {
	TotalAdapters              int                   `json:"totalAdapters"`
	UniversalEngineAdapters    int                   `json:"universalEngineAdapters"`
	TwinRoutes                 RouteBreakdown        `json:"twinRoutes"`
	HTMLRoutes                 RouteBreakdown        `json:"htmlRoutes"`
	CombinedRoutes             RouteBreakdown        `json:"combinedRoutes"`
	AdaptersPureDataOnly       int                   `json:"adaptersPureDataOnly"`
	AdaptersPureDataOnlyPct    float64               `json:"adaptersPureDataOnlyPct"`
	AdaptersWithGoCode         int                   `json:"adaptersWithGoCode"`
	AdaptersWithGoCodePct      float64               `json:"adaptersWithGoCodePct"`
	DistinctEntryPoints        EntryPointKindCounts  `json:"distinctEntryPoints"`
	UniqueGoExtractorFunctions int                   `json:"uniqueGoExtractorFunctions"`
	ExtractPackageStats        PackageCodeStats      `json:"extractPackageStats,omitzero"`
	CatalogPackageStats        PackageCodeStats      `json:"catalogPackageStats,omitzero"`
	WaveFilesStats             WaveCodeStats         `json:"waveFilesStats,omitzero"`
	WaveGuardHelperTotalCopies int                   `json:"waveGuardHelperTotalCopies"`
	WaveGuardHelperTotalLOC    int                   `json:"waveGuardHelperTotalLoc,omitempty"`
	DuplicateClusterCounts     map[string]int        `json:"duplicateClusterCounts"`
	TotalDuplicateClusters     int                   `json:"totalDuplicateClusters"`
	TotalRemovableFunctions    int                   `json:"totalRemovableFunctions"`
	TotalRemovableLoc          int                   `json:"totalRemovableLoc,omitempty"`
	HelperIslandRemovableFuncs int                   `json:"helperIslandRemovableFunctions"`
	HelperIslandRemovableLoc   int                   `json:"helperIslandRemovableLoc,omitempty"`
	FormatterRemovableFuncs    int                   `json:"formatterRemovableFunctions"`
	FormatterRemovableLoc      int                   `json:"formatterRemovableLoc,omitempty"`
	Expressibility             ExpressibilitySummary `json:"expressibility"`
	FixturesTotalFiles         int                   `json:"fixturesTotalFiles"`
	FixturesVerifiedCases      int                   `json:"fixturesVerifiedCases"`
}

// RouteBreakdown breaks down pure-data DSL routes vs Go-backed routes.
type RouteBreakdown struct {
	Total       int     `json:"total"`
	PureData    int     `json:"pureData"`
	PureDataPct float64 `json:"pureDataPct"`
	GoBacked    int     `json:"goBacked"`
	GoBackedPct float64 `json:"goBackedPct"`
}

// EntryPointKindCounts counts distinct Go entry points per dispatch kind.
type EntryPointKindCounts struct {
	Total           int `json:"total"`
	HTMLMode        int `json:"htmlMode"`
	JSONMode        int `json:"jsonMode"`
	TextMode        int `json:"textMode"`
	CommerceMode    int `json:"commerceMode"`
	UniversalEngine int `json:"universalEngine"`
}

// PackageCodeStats measures non-test Go source footprint in a package.
type PackageCodeStats struct {
	Files     int `json:"files"`
	Functions int `json:"functions"`
	LOC       int `json:"loc"`
	Bytes     int `json:"bytes"`
}

// WaveCodeStats measures wave*.go (plus round2_*.go) adapter code in internal/extract and internal/catalog.
type WaveCodeStats struct {
	ExtractWaveFiles     int            `json:"extractWaveFiles"`
	ExtractWaveFunctions int            `json:"extractWaveFunctions"`
	ExtractWaveLOC       int            `json:"extractWaveLoc"`
	ExtractWaveBytes     int            `json:"extractWaveBytes"`
	ExtractRound2Files   int            `json:"extractRound2Files"`
	ExtractRound2Funcs   int            `json:"extractRound2Functions"`
	ExtractRound2LOC     int            `json:"extractRound2Loc"`
	ExtractRound2Bytes   int            `json:"extractRound2Bytes"`
	CatalogWaveFiles     int            `json:"catalogWaveFiles"`
	CatalogWaveFunctions int            `json:"catalogWaveFunctions"`
	CatalogWaveLOC       int            `json:"catalogWaveLoc"`
	CatalogWaveBytes     int            `json:"catalogWaveBytes"`
	PerFile              []WaveFileStat `json:"perFile"`
}

// WaveFileStat holds per-file metrics for wave*.go and round2_*.go files.
type WaveFileStat struct {
	File      string `json:"file"`
	Functions int    `json:"functions"`
	LOC       int    `json:"loc"`
	Bytes     int    `json:"bytes"`
}

// ExpressibilitySummary aggregates entry points and routes by expressibility classification.
type ExpressibilitySummary struct {
	AlreadyExpressibleEntryPoints int            `json:"alreadyExpressibleEntryPoints"`
	AlreadyExpressibleRoutes      int            `json:"alreadyExpressibleRoutes"`
	NeedsPrimitiveEntryPoints     int            `json:"needsPrimitiveEntryPoints"`
	NeedsPrimitiveRoutes          int            `json:"needsPrimitiveRoutes"`
	NeedsCodeEntryPoints          int            `json:"needsCodeEntryPoints"`
	NeedsCodeRoutes               int            `json:"needsCodeRoutes"`
	ByClassEntryPoints            map[string]int `json:"byClassEntryPoints"`
	ByClassRoutes                 map[string]int `json:"byClassRoutes"`
	NeedsMigrationEntryPoints     int            `json:"needsMigrationEntryPoints"`
	NeedsMigrationRoutes          int            `json:"needsMigrationRoutes"`
	NeedsNewPrimitiveEntryPoints  int            `json:"needsNewPrimitiveEntryPoints"`
	NeedsNewPrimitiveRoutes       int            `json:"needsNewPrimitiveRoutes"`
}

// PrimitiveUnlockRank ranks a missing cross-compatible DSL primitive by individual and cumulative unlock impact.
type PrimitiveUnlockRank struct {
	Rank                           int      `json:"rank"`
	Primitive                      string   `json:"primitive"`
	Description                    string   `json:"description"`
	FormattersRequiring            int      `json:"formattersRequiring"`
	RoutesRequiring                int      `json:"routesRequiring"`
	SoloUnlockFormatters           int      `json:"soloUnlockFormatters"`
	SoloUnlockRoutes               int      `json:"soloUnlockRoutes"`
	CumulativeStep                 int      `json:"cumulativeStep"`
	CumulativeUnlockedFormatters   int      `json:"cumulativeUnlockedFormatters"`
	CumulativeUnlockedFormatterPct float64  `json:"cumulativeUnlockedFormatterPct"`
	CumulativeUnlockedRoutes       int      `json:"cumulativeUnlockedRoutes"`
	CumulativeUnlockedRoutePct     float64  `json:"cumulativeUnlockedRoutePct"`
	ExampleEntryPoints             []string `json:"exampleEntryPoints"`
}

// WaveGuardRoleDiff captures every copy of a wave* regex or guard helper, exact token diffs, and Phase 1.4 union proposal.
type WaveGuardRoleDiff struct {
	Role                  string                 `json:"role"`
	Kind                  string                 `json:"kind"` // "regex" | "guard-func"
	CopyCount             int                    `json:"copyCount"`
	DistinctVariants      int                    `json:"distinctVariants"`
	TotalLOC              int                    `json:"totalLoc,omitempty"`
	RemovableLOC          int                    `json:"removableLoc,omitempty"`
	CommonTokens          []string               `json:"commonTokens"`
	DeltaTokensByVariant  []WaveGuardVariantDiff `json:"variants"`
	AdapterSpecificTokens []string               `json:"adapterSpecificTokens,omitempty"`
	ProposedUnionSpec     string                 `json:"proposedUnionSpec"`
	ConsolidationNotes    string                 `json:"consolidationNotes"`
}

// WaveGuardVariantDiff groups identical copies of a regex pattern or guard helper function and lists their token delta vs common core.
type WaveGuardVariantDiff struct {
	VariantID    string   `json:"variantId"`
	Count        int      `json:"count"`
	PatternOrSig string   `json:"patternOrSignature"`
	AddedTokens  []string `json:"addedTokens,omitempty"`
	MissingCore  []string `json:"missingFromUnion,omitempty"`
	Occurrences  []string `json:"occurrences"`
}

// ClassifierManualAudit records the 20-sample deterministic manual spot-check of classifier accuracy.
type ClassifierManualAudit struct {
	Seed        string                  `json:"seed"`
	SampleSize  int                     `json:"sampleSize"`
	AgreeCount  int                     `json:"agreeCount"`
	AccuracyPct float64                 `json:"accuracyPct"`
	Samples     []ClassifierAuditSample `json:"samples"`
}

// ClassifierAuditSample documents one manually inspected entry point vs cmd/adapterinv's emitted label.
type ClassifierAuditSample struct {
	Index             int      `json:"index"`
	EntryID           string   `json:"entryId"`
	Function          string   `json:"function"`
	Kind              string   `json:"kind"`
	File              string   `json:"file"`
	Lines             string   `json:"lines,omitempty"`
	EmittedLabel      string   `json:"emittedLabel"`
	MissingPrimitives []string `json:"missingPrimitives"`
	ManualVerdict     string   `json:"manualVerdict"`
	Matches           bool     `json:"matches"`
	AuditNotes        string   `json:"auditNotes"`
}

// EntryPoint describes a single Go extractor/formatter entry point referenced by compiled.json or universal dispatch.
type EntryPoint struct {
	ID                string            `json:"id"`
	Mode              string            `json:"mode"`
	Function          string            `json:"function"`
	Name              string            `json:"name"`
	Kind              string            `json:"kind"`
	DispatcherChain   []string          `json:"dispatcherChain,omitempty"`
	InlineInSwitch    bool              `json:"inlineInSwitch,omitempty"`
	NoOpCompanionStub bool              `json:"noOpCompanionStub,omitempty"`
	File              string            `json:"file"`
	StartLine         int               `json:"startLine,omitempty"`
	EndLine           int               `json:"endLine,omitempty"`
	LOC               int               `json:"loc,omitempty"`
	ReachableLOC      int               `json:"reachableLoc,omitempty"`
	ModeHelpers       []string          `json:"modeHelpers,omitempty"`
	DocComment        string            `json:"docComment"`
	HasDocComment     bool              `json:"hasDocComment"`
	AdapterCount      int               `json:"adapterCount"`
	RouteCount        int               `json:"routeCount"`
	Adapters          []EntryAdapterRef `json:"adapters"`
	Calls             []string          `json:"calls"`
	InputsRead        InputsRead        `json:"inputsRead"`
	OutputShape       OutputShape       `json:"outputShape"`
	Fixtures          []FixtureRef      `json:"fixtures"`
	ASTNormalizedHash string            `json:"astNormalizedHash"`
	BehavioralSig     string            `json:"behavioralSignature"`
	Expressibility    string            `json:"expressibility"`
	MissingPrimitives []string          `json:"missingPrimitives"`
	// MigrationStatus is `needs-migration`, `needs-new-primitive`, or `needs-code` against DSL v2 (`dsl: 2`);
	// UncoveredPrimitives lists the capabilities DSL v2 still lacks for this entry point.
	MigrationStatus     string   `json:"migrationStatus"`
	UncoveredPrimitives []string `json:"uncoveredPrimitives"`
}

// EntryAdapterRef links an entry point to a manifest in compiled.json.
type EntryAdapterRef struct {
	AdapterID       string   `json:"adapterId"`
	Category        string   `json:"category"`
	RouteIDs        []string `json:"routeIds"`
	UniversalEngine bool     `json:"universalEngine"`
}

// InputsRead summarizes JSON keys/paths, HTML selectors/tags, JSON-LD types, and hydration markers inspected.
type InputsRead struct {
	JSONPathsOrKeys    []string `json:"jsonPathsOrKeys"`
	CSSSelectorsOrTags []string `json:"cssSelectorsOrTags"`
	JSONLdTypes        []string `json:"jsonLdTypes"`
	HydrationMarkers   []string `json:"hydrationMarkers"`
}

// OutputShape summarizes structural Markdown and metadata fields emitted by an entry point.
type OutputShape struct {
	HasTitle             bool   `json:"hasTitle"`
	HasBullets           bool   `json:"hasBullets"`
	HasTable             bool   `json:"hasTable"`
	HasSections          bool   `json:"hasSections"`
	HasLinks             bool   `json:"hasLinks"`
	HasStructuredRecords bool   `json:"hasStructuredRecords"`
	HasMetadataFields    bool   `json:"hasMetadataFields"`
	FixtureVerified      bool   `json:"fixtureVerified"`
	InputKind            string `json:"inputKind"`
}

// FixtureRef identifies a recorded adapter fixture case exercising an entry point.
type FixtureRef struct {
	File      string `json:"file"`
	AdapterID string `json:"adapterId"`
	CaseIndex int    `json:"caseIndex"`
	CaseName  string `json:"caseName"`
	Mode      string `json:"mode"`
	URL       string `json:"url"`
}

// DuplicateCluster describes a group of shared, structurally cloned, near-cloned, or behaviorally equivalent functions.
type DuplicateCluster struct {
	ClusterID               string                  `json:"clusterId"`
	ClusterKind             string                  `json:"clusterKind"`
	Similarity              float64                 `json:"similarity,omitempty"`
	Members                 []string                `json:"members"`
	AdapterCount            int                     `json:"adapterCount,omitempty"`
	RouteCount              int                     `json:"routeCount,omitempty"`
	RemovableFunctions      int                     `json:"removableFunctions"`
	RemovableLOC            int                     `json:"removableLoc,omitempty"`
	DifferencesSummary      string                  `json:"differencesSummary"`
	ProposedSharedFormatter ProposedSharedFormatter `json:"proposedSharedFormatter"`
}

// ProposedSharedFormatter specifies the target shared DSL template or parameterized helper for a duplicate cluster.
type ProposedSharedFormatter struct {
	Name   string   `json:"name"`
	Params []string `json:"params"`
}

// PureDataAdapterRef summarizes an adapter manifest whose routes are 100% pure-data declarative DSL.
type PureDataAdapterRef struct {
	AdapterID       string   `json:"adapterId"`
	Category        string   `json:"category"`
	TwinRoutes      int      `json:"twinRoutes"`
	HTMLRoutes      int      `json:"htmlRoutes"`
	Modes           []string `json:"modes"`
	UniversalEngine bool     `json:"universalEngine"`
}

// DSLV2MigrationReport ranks what stands between the Go entry points and DSL v2 (`dsl: 2`).
type DSLV2MigrationReport struct {
	CoveredPrimitives    int                    `json:"coveredPrimitives"`
	ClassifierPrimitives int                    `json:"classifierPrimitives"`
	TopBlockers          []MigrationBlockerRank `json:"topBlockers"`
	TopMigrationTargets  []MigrationTargetRef   `json:"topMigrationTargets"`
}

// MigrationBlockerRank is a capability DSL v2 lacks (`new-primitive`) or a `needs-code:*` class (`code`), with the
// Go entry points and routes it keeps out of DSL v2.
type MigrationBlockerRank struct {
	Rank               int      `json:"rank"`
	Blocker            string   `json:"blocker"`
	Kind               string   `json:"kind"`
	Description        string   `json:"description"`
	EntryPoints        int      `json:"entryPoints"`
	Routes             int      `json:"routes"`
	ExampleEntryPoints []string `json:"exampleEntryPoints"`
}

// MigrationTargetRef is a Go entry point DSL v2 can already express, with the DSL v2 features it would use.
type MigrationTargetRef struct {
	Rank           int      `json:"rank"`
	EntryPointID   string   `json:"entryPointId"`
	Function       string   `json:"function"`
	Kind           string   `json:"kind"`
	Routes         int      `json:"routes"`
	Adapters       int      `json:"adapters"`
	Expressibility string   `json:"expressibility"`
	DSLV2Features  []string `json:"dslV2Features"`
}
