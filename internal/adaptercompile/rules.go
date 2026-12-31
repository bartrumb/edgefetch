package adaptercompile

import (
	"regexp"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// Go's types say which keys a manifest may have and what kind of value each takes. The tables here add what a type
// cannot say: allowed words, limits, required keys and descriptions. The same tables check manifests and produce
// docs/adapters/adapter.schema.json, so an editor and the compiler agree.

// rule narrows the values of one key.
type rule struct {
	// enum and enumNums list the allowed values.
	enum     []string
	enumNums []int
	// pattern is a regular expression that means the same in Go and in JSON Schema.
	pattern string
	// minLen and maxLen count characters of a text; maxLen 0 sets no limit.
	minLen, maxLen int
	// ranged numbers must lie between least and most; most 0 sets no upper limit.
	ranged      bool
	least, most int
	// minCount and maxCount count list items or map entries; maxCount 0 sets no limit.
	minCount, maxCount int
	// unique lists repeat no item.
	unique bool
	// items applies to each list item or map value, and keys to each map key.
	items, keys *rule
	// variant names the typeRules and fieldRules entry to use in place of the one for the Go type.
	variant string
	// about is the description that editors show.
	about string
	// def puts the schema of this value under $defs with this name.
	def string
	// link replaces the schema of this value by a reference to another part of the schema.
	link string
}

// typeRule describes the objects of one Go type.
type typeRule struct {
	// def is the type's name under $defs. Types without one are written where they are used.
	def string
	// required keys must be present.
	required []string
	// only limits a variant to some of the type's keys.
	only []string
	// about is the description that editors show.
	about string
	// extra holds schema keywords for rules between keys. Manifest checks for them are in manifest.go and in
	// internal/extract, whose messages can say what to do.
	extra string
	// check reports keys that do not go together, for rules that the engine does not need.
	check func(p *problems, path string, o *object)
}

const (
	identifier    = `^[A-Za-z_][A-Za-z0-9_]{0,63}$`
	adapterID     = `^[a-z0-9][a-z0-9_-]{0,63}$`
	usesPattern   = `^(shared|engines|self|legacy)/[a-z0-9][a-z0-9_.-]{0,95}$`
	fieldPath     = `^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*$`
	printableText = `^[ -~]*[!-~][ -~]*$`
)

func words(s string) []string { return strings.Fields(s) }

// compiledPattern compiles each pattern once.
func compiledPattern(p string) *regexp.Regexp {
	if rx, ok := patternCache.Load(p); ok {
		return rx.(*regexp.Regexp)
	}
	rx, _ := patternCache.LoadOrStore(p, regexp.MustCompile(p))
	return rx.(*regexp.Regexp)
}

var patternCache sync.Map

var (
	charsetRule = rule{def: "Charset", enum: words(`alnum alnum_dash arxiv_id at_handle brew_id cpsc_query_term
		cpsc_recall_num cve_id digits doi_rest hex leading_digits_slug model_slug nct_id notion_page_id npm_pkg npm_scope
		openalex_work pkg pmc_id prismic_single_doc_query safe_subpath sanity_single_doc_query slug socrata_4x4
		strapi_content_type strapi_doc_id url_seg`)}
	transformRule = rule{def: "ParamTransform", enum: words(`after_first_dot leading_digits lower notion_uuid pad10_zero
		strip_dashes strip_leading_zeros upper`)}
	authModeRule      = rule{enum: words("html key page-key pub")}
	usesParamsRule    = rule{def: "RouteUsesParams", maxCount: 16, items: &rule{maxLen: 512}}
	twinUsesRule      = rule{def: "TwinRouteUsesRef", pattern: usesPattern}
	pageUsesRule      = rule{def: "HtmlRouteUsesRef", pattern: usesPattern}
	justificationRule = rule{pattern: printableText, minLen: 1, maxLen: 512}
)

// universalEngines are the general page readers that `uses: engines/<name>` can name.
var universalEngines = words(`mediawiki schema-org shopify universal_delimited_csv_tsv universal_gatsby_pagedata_twin
	universal_git_patch universal_hackernews_html universal_icalendar universal_inertia_page_props
	universal_jupyter_notebook universal_llms_txt universal_microdata_product universal_nextjs_rsc_flight
	universal_openapi_spec universal_pdf_text universal_platform_companion_twin universal_rss_atom_feed_xml
	universal_schema_org_jsonld universal_source_code universal_ssr_hydration universal_substack_preload_html
	universal_vcard universal_wordpress_rest_twin universal_youtube_watch_html woocommerce`)

// fieldRules maps a Go type and one of its JSON keys to the rule for that key.
var fieldRules = map[string]map[string]rule{
	"dsl.AutoColumnsExclude": {
		"keys":     {maxCount: dsl.MaxAutoColumnsListEntries, items: &rule{minLen: 1}},
		"prefixes": {maxCount: dsl.MaxAutoColumnsListEntries, items: &rule{minLen: 1}},
	},
	"dsl.AutoColumnsKeySource": {
		"firstN":   {ranged: true, most: dsl.MaxAutoColumnsFirstN},
		"from":     {enum: words("firstRowKeys unionKeysFirstN labels headerRow")},
		"order":    {enum: words("document")},
		"pinFirst": {maxCount: dsl.MaxAutoColumnsListEntries, items: &rule{minLen: 1}},
	},
	"dsl.AutoColumnsRecordsSpec": {
		"col0Key":   {pattern: identifier},
		"keys":      {enum: words("columns row headers headersSnake")},
		"maxChars":  {ranged: true, most: dsl.MaxAutoColumnsChars},
		"maxFields": {ranged: true, most: dsl.MaxAutoColumnsRecordFields},
	},
	"dsl.AutoColumnsSpec": {
		"cellMaxChars":       {ranged: true, most: dsl.MaxAutoColumnsChars},
		"defaultFirstHeader": {maxLen: dsl.MaxAutoColumnsHeaderFallback},
		"emptyValue":         {maxLen: dsl.MaxAutoColumnsHeaderFallback},
		"firstN":             {ranged: true, most: dsl.MaxAutoColumnsFirstN},
		"from":               {enum: words("firstRowKeys unionKeysFirstN labels headerRow")},
		"headerFallback":     {maxLen: dsl.MaxAutoColumnsHeaderFallback},
		"headerMaxChars":     {ranged: true, most: dsl.MaxAutoColumnsChars},
		"labelField":         {maxLen: dsl.MaxAutoColumnsHeaderFallback},
		"labelsPath":         {maxLen: 256},
		"maxCols":            {ranged: true, most: dsl.MaxAutoColumns},
		"order":              {enum: words("document")},
		"pinFirst":           {maxCount: dsl.MaxAutoColumnsListEntries, items: &rule{minLen: 1}},
	},
	"dsl.CollectionJoinSpec": {
		"foreignField":   {minLen: 1, maxLen: 256},
		"fromCollection": {minLen: 1},
		"intoField":      {pattern: identifier},
		"keyField":       {minLen: 1, maxLen: 256},
		"keyPattern":     {maxLen: dsl.MaxRegexPatternBytes},
	},
	"dsl.CollectionPipelineSpec": {
		"arrayPaths": {maxCount: dsl.MaxCollectionArrayPaths, items: &rule{minLen: 1}},
		"concat":     {maxCount: dsl.MaxConcatSources, items: &rule{minLen: 1}},
		"limit":      {ranged: true, most: dsl.MaxCollectionItems},
		"sort":       {def: "DslV2Sort", maxCount: dsl.MaxSortKeys},
		"splitSep":   {maxLen: dsl.MaxScalarSepBytes},
		"unnest":     {maxCount: dsl.MaxUnnestStages},
	},
	"dsl.ConditionSpec": {
		"all":        {maxCount: dsl.MaxConditionLeaves},
		"any":        {maxCount: dsl.MaxConditionLeaves},
		"fieldTypes": {maxCount: dsl.MaxPathTypes, unique: true, items: &rule{enum: words("string number bool array object")}},
		"fields":     {minCount: 1, maxCount: dsl.MaxConditionFields, items: &rule{minLen: 1, maxLen: dsl.MaxConditionFieldBytes}},
		"op":         {enum: words("contains equals exists gt gte in lenEq lenGte lenLte lt lte matches notEquals notIn notPrefix notSuffix prefix prerelease suffix truthy")},
	},
	"dsl.DateFormatSpec": {
		"layouts": {maxCount: dsl.MaxDateLayouts, unique: true, about: "formatDate: ordered layout-table names; only these are tried (excludes inputLayouts and epochUnit).", items: &rule{enum: words("epoch epochSeconds epochMillis aspNetDate rfc3339 rfc1123 rfc822 isoDate isoDateTimeLocal mdy mdyTime yyyymmdd humanDate dayMonthYear")}},
		"max":     {pattern: `^\d{4}-\d{2}-\d{2}(T\d{2}:\d{2}:\d{2}Z)?$`, about: "formatDate: inclusive UTC upper bound."},
		"min":     {pattern: `^\d{4}-\d{2}-\d{2}(T\d{2}:\d{2}:\d{2}Z)?$`, about: "formatDate: inclusive UTC lower bound."},
	},
	"dsl.DelimitedSpec": {
		"comment":           {maxLen: 1},
		"headerCase":        {enum: []string{"", "lower"}},
		"maxBytes":          {ranged: true, most: dsl.MaxDelimitedBytes},
		"maxRows":           {ranged: true, most: dsl.MaxDelimitedRows},
		"minColumns":        {ranged: true, most: dsl.MaxDelimitedCols},
		"minNonEmptyCells":  {ranged: true, most: dsl.MaxDelimitedCols},
		"nullValues":        {maxCount: dsl.MaxDelimitedNullValues, items: &rule{minLen: 1, maxLen: dsl.MaxDelimitedNullValueBytes}},
		"requireAnyHeaders": {maxCount: dsl.MaxLineReaderListEntries, items: &rule{minLen: 1}},
		"requireHeaders":    {maxCount: dsl.MaxLineReaderListEntries, items: &rule{minLen: 1}},
		"skipRows":          {ranged: true, most: dsl.MaxDelimitedSkipRows},
	},
	"dsl.EmitSpec": {
		"recordTypes": {maxCount: 64},
	},
	"dsl.FindArraySpec": {
		"descend":  {maxCount: dsl.MaxFindArrayKeys, items: &rule{minLen: 1}},
		"itemKeys": {minCount: 1, maxCount: dsl.MaxFindArrayKeys, items: &rule{minLen: 1}},
		"keys":     {minCount: 1, maxCount: dsl.MaxFindArrayKeys, items: &rule{minLen: 1}},
		"maxDepth": {ranged: true, most: dsl.MaxFindArrayDepth},
	},
	"dsl.HTMLFragmentSpec": {
		"maxBytes": {ranged: true, most: dsl.MaxHTMLFragmentBytes},
		"path":     {minLen: 1, maxLen: dsl.MaxHTMLFragmentPathLen},
	},
	"dsl.HydrationSourceSpec": {
		"maxBytes": {ranged: true, most: dsl.MaxHydrationBytes},
		"maxDepth": {ranged: true, most: dsl.MaxHydrationDepth},
	},
	"dsl.HTMLParentHeadingSpec": {
		"parentCss": {minLen: 1},
	},
	"dsl.HTMLSelectAllSpec": {
		"labelField": {pattern: identifier},
	},
	"dsl.JSONSourceSpec": {
		"htmlFragments":   {maxCount: dsl.MaxHTMLFragments},
		"parseJsonFields": {maxCount: dsl.MaxParseJSONFields},
		"resolveRefs":     {maxCount: dsl.MaxResolveRefs},
	},
	"dsl.LineBlockSpec": {
		"start": {minLen: 1},
	},
	"dsl.LineReaderSpec": {
		"allowKeys":        {maxCount: dsl.MaxLineReaderAllowKeys, items: &rule{minLen: 1}},
		"blocks":           {enum: []string{"", "blank"}},
		"commentPrefixes":  {maxCount: dsl.MaxLineReaderListEntries, items: &rule{minLen: 1}},
		"keyCase":          {enum: []string{"", "lower"}},
		"maxLineBytes":     {ranged: true, most: dsl.MaxLineReaderLineBytes},
		"maxLines":         {ranged: true, most: dsl.MaxTextLines},
		"newBlockOnRepeat": {maxCount: dsl.MaxLineReaderListEntries, items: &rule{minLen: 1}},
		"set":              {maxCount: dsl.MaxLineReaderFields},
		"skipBlocks":       {maxCount: dsl.MaxLineReaderSkipBlocks},
		"sticky":           {maxCount: dsl.MaxLineReaderFields},
		"stripPrefixes":    {maxCount: dsl.MaxLineReaderListEntries, items: &rule{minLen: 1}},
	},
	"dsl.PagePaginationSpec": {
		"limit":      {ranged: true, most: dsl.MaxCollectionItems},
		"limitVar":   {pattern: identifier},
		"nextUrlVar": {pattern: identifier},
		"pageVar":    {pattern: identifier},
	},
	"dsl.PaginationSpec": {
		"nextCursorVar": {minLen: 1, maxLen: 64},
		"pageSize":      {ranged: true, least: 1, most: dsl.MaxCollectionItems},
		"returnedVar":   {minLen: 1, maxLen: 64},
		"totalVar":      {minLen: 1, maxLen: 64},
		"truncatedVar":  {minLen: 1, maxLen: 64},
	},
	"dsl.ParallelArraysSpec": {
		"maxItems": {ranged: true, most: dsl.MaxCollectionItems},
	},
	"dsl.ParseJSONFieldSpec": {
		"intoField": {pattern: identifier},
		"path":      {minLen: 1, maxLen: 256},
	},
	"dsl.PinFirstSpec": {
		"fromCollection": {minLen: 1},
		"keyField":       {minLen: 1},
	},
	"dsl.RecordTypeSpec": {
		"excludeKeys": {maxCount: dsl.MaxRecordMapExcludeKeys, items: &rule{minLen: 1, maxLen: dsl.MaxRecordObjectKeyBytes}},
		"fields":      {maxCount: dsl.MaxRecordObjectFields, keys: &rule{minLen: 1, maxLen: dsl.MaxRecordObjectKeyBytes}, about: "type objects only: sub-field name -> record type, each read at its path relative to the element."},
		"itemVars":    {maxCount: dsl.MaxEachVars, keys: &rule{pattern: identifier}},
		"keyField":    {minLen: 1, maxLen: dsl.MaxRecordObjectKeyBytes},
		"maxItems":    {ranged: true, most: dsl.MaxRecordArrayItems, about: "type objects only: keep at most this many objects (0 = 256)."},
		"path":        {maxLen: 256},
		"paths":       {minCount: 1, maxCount: dsl.MaxRecordTypePaths, items: &rule{minLen: 1, maxLen: 256}},
		"sep":         {maxLen: dsl.MaxScalarSepBytes},
		"steps":       {maxCount: dsl.MaxRecordTypeSteps, items: &rule{link: "DslV2Var/properties/steps/items"}},
		"template":    {maxLen: 256},
		"type":        {enum: words("string int number bool array objects object map")},
		"unlessField": {minLen: 1, maxLen: dsl.MaxRecordObjectKeyBytes},
		"unwrapField": {pattern: identifier},
		"valuePaths":  {maxCount: dsl.MaxRecordTypePaths, items: &rule{maxLen: 256}},
		"whenVar":     {pattern: identifier},
	},
	"dsl.RegexSplitSpec": {
		"limit":    {ranged: true, least: 1, most: dsl.MaxRegexSplitParts},
		"pattern":  {minLen: 1, maxLen: dsl.MaxRegexPatternBytes},
		"template": {minLen: 1, maxLen: dsl.MaxRegexSplitTemplateBytes},
	},
	"dsl.ResolveRefSpec": {
		"intoField":         {pattern: identifier},
		"poolArrayKeyField": {minLen: 1, maxLen: 128},
		"poolField":         {minLen: 1, maxLen: 256},
		"poolKeyFields":     {minCount: 1, maxCount: dsl.MaxResolveRefKeys, items: &rule{minLen: 1, maxLen: 128}},
		"poolPath":          {minLen: 1, maxLen: 256},
		"refKeyFields":      {minCount: 1, maxCount: dsl.MaxResolveRefKeys, items: &rule{minLen: 1, maxLen: 128}},
		"scopePaths":        {maxCount: dsl.MaxResolveRefPaths, items: &rule{minLen: 1, maxLen: 256}},
		"targetFields":      {minCount: 1, maxCount: dsl.MaxResolveRefPaths, items: &rule{minLen: 1, maxLen: 256}},
		"targetIntoField":   {pattern: identifier},
	},
	"dsl.SectionSpec": {
		"emptyRecordFields": {maxCount: dsl.MaxEmptyRecordFields},
		"limit":             {ranged: true, most: dsl.MaxCollectionItems},
		"limitVar":          {pattern: identifier},
		"listStyle":         {enum: words("bullet ordered none")},
		"recordTypes":       {maxCount: 64},
		"rowNumberVar":      {pattern: identifier},
		"sort":              {def: "DslV2Sort", maxCount: dsl.MaxSortKeys},
		"tableSeparator":    {enum: words("compact compactTrailingSpace")},
	},
	"dsl.SortKeySpec": {
		"dir":           {enum: words("asc desc")},
		"field":         {minLen: 1},
		"order":         {minCount: 1, maxCount: dsl.MaxSortOrderValues, items: &rule{minLen: 1, maxLen: dsl.MaxSortOrderValueLen}},
		"paths":         {minCount: 1, maxCount: dsl.MaxSortKeyPaths, items: &rule{minLen: 1}},
		"pattern":       {minLen: 1, maxLen: dsl.MaxRegexPatternBytes},
		"plainMaxChars": {ranged: true, least: 1, most: dsl.MaxPlainFieldChars},
		"type":          {enum: words("str num date bool version semverCore")},
	},
	"dsl.SourceSpec": {
		"kind": {enum: words("delimited html hydration json text xml")},
	},
	// The shared definitions of a spec have the shape of the spec's own parts.
	"dsl.DefaultsSpec": {
		"collections": {link: "DslV2Spec/properties/collections"},
		"emit":        {link: "DslV2Spec/properties/emit"},
		"guard":       {link: "DslV2Spec/properties/guard"},
		"section":     {link: "DslV2Spec/properties/emit/properties/sections/items"},
		"source":      {link: "DslV2Spec/properties/source"},
		"vars":        {link: "DslV2Spec/properties/vars"},
	},
	"dsl.Spec": {
		"dsl":      {enumNums: []int{2}},
		"variants": {maxCount: dsl.MaxVariants},
	},
	"dsl.StepSpec": {
		"args":       {maxCount: dsl.MaxMathArgs, items: &rule{maxLen: dsl.MaxScalarArgBytes}},
		"decimals":   {ranged: true, most: dsl.MaxMathDecimals},
		"dedupe":     {about: "regex findAll: drop repeated matches (after case)."},
		"fn":         {enum: words("max min add sub mul div round abs")},
		"group":      {ranged: true, most: 9},
		"key":        {minLen: 1, maxLen: dsl.MaxURLQueryKeyLen},
		"maxMatches": {ranged: true, most: dsl.MaxRegexReplacements, about: "regex findAll: raw matches scanned (default 4096)."},
		"mode":       {enum: words("match capture replace findAll query path component get set delete strict truncate editorjs escapeMarkdown richMarkdown textLines encode"), about: "regex: match|capture|replace|findAll. urlEncode/urlDecode: query|path|component. urlQuery: get|set|delete. toInt: strict|truncate. treeText: editorjs. plainField: escapeMarkdown|richMarkdown. resolveUrl: encode."},
		"normalize":  {enum: words("gtin14"), about: "checkDigit: gtin14 left-pads a valid GTIN to 14 digits."},
		"op":         {enum: words("boolMap case checkDigit cleanCompositeTitle coalesce count demoteH1 demoteHeadings formatBytes formatCurrency formatDate formatDuration formatNumber formatUnit htmlToMd join joinNonEmpty lookup math max min parseJson path plainField regex rejectNegativeTitle replaceLiteral resolveUrl sanitizeUntrusted slugToTitle split stripFrontmatter stripLeadingH1 stripTags sum toInt treeText trim trimPrefix trimSuffix truncate urlDecode urlEncode urlQuery urlSlugTitle when")},
		"pattern":    {minLen: 1, maxLen: dsl.MaxRegexPatternBytes, about: "regex: RE2 pattern (no lookaround or backreferences)."},
		"scheme":     {enum: words("gtin isbn10 isbn13 issn luhn"), about: "checkDigit: identifier checksum scheme."},
		"type":       {enum: words("str num date version semverCore"), about: "max/min: element order (str|num|date|version|semverCore; default str)."},
		"valuesVar":  {pattern: identifier},
	},
	"dsl.TextSourceSpec": {
		"mode": {enum: words("plain yaml_frontmatter_card code_or_markdown_by_path lines keyValue")},
	},
	"dsl.TreeWalkSpec": {
		"childrenKey":     {maxLen: 64},
		"maxDepth":        {ranged: true, most: dsl.MaxTreeWalkDepth},
		"maxNodes":        {ranged: true, most: dsl.MaxCollectionItems},
		"orderKey":        {maxLen: 64},
		"requireKey":      {maxLen: 64},
		"rootPaths":       {maxCount: dsl.MaxTreeWalkRootPaths, items: &rule{minLen: 1, maxLen: 256}},
		"skipKeyPrefixes": {maxCount: dsl.MaxTreeWalkSkipPrefixes, items: &rule{minLen: 1, maxLen: 32}},
		"skipKeys":        {maxCount: dsl.MaxTreeWalkSkipKeys, items: &rule{minLen: 1, maxLen: 64}},
	},
	"dsl.TupleRowsSpec": {
		"columnsPath":           {maxLen: 256},
		"defaultFirstHeader":    {maxLen: 64},
		"defaultHeaderFallback": {maxLen: 64},
		"emptyHeaderFallback":   {maxLen: 64},
		"headerMaxChars":        {ranged: true, most: dsl.MaxAutoColumnsChars},
		"intoField":             {pattern: identifier},
		"maxCols":               {ranged: true, most: dsl.MaxAutoColumns},
		"minLength":             {ranged: true, most: dsl.MaxAutoColumns},
		"tupleField":            {maxLen: 256},
	},
	"dsl.UnnestSpec": {
		"childPath":    {minLen: 1},
		"parentFields": {maxCount: dsl.MaxUnnestParentFields, items: &rule{minLen: 1}},
	},
	"dsl.VarSpec": {
		"lenOf": {minLen: 1, maxLen: 256},
		"steps": {maxCount: dsl.MaxPipelineSteps},
	},
	"dsl.XMLFeedSpec": {
		"maxItems": {ranged: true, most: dsl.MaxXMLItems},
	},
	"dsl.XMLTreeAncestorFieldSpec": {
		"field": {minLen: 1},
		"tag":   {minLen: 1},
	},
	"dsl.XMLTreeSelectSpec": {
		"ancestorFields": {maxCount: dsl.MaxXMLTreeAncestorFields},
		"maxItems":       {ranged: true, most: dsl.MaxXMLItems},
		"tags":           {minCount: 1, maxCount: dsl.MaxXMLTreeNames},
	},
	"dsl.XMLTreeSpec": {
		"alwaysArray": {maxCount: dsl.MaxXMLTreeNames},
		"maxAttrs":    {ranged: true, most: dsl.MaxXMLTreeAttrs},
		"maxBytes":    {ranged: true, most: dsl.MaxXMLTreeBytes},
		"maxDepth":    {ranged: true, most: dsl.MaxXMLTreeDepth},
		"maxNodes":    {ranged: true, most: dsl.MaxXMLTreeNodes},
		"mixedText":   {items: &rule{maxLen: dsl.MaxXMLTreeSepLen}},
	},
	"extract.DeclarativeAdapterManifest": {
		"auth_mode":          authModeRule,
		"category":           {enum: words("commerce-social developer finance genai jobs public-records research-health"), about: "Adapter category directory."},
		"description":        {minLen: 10, about: "Concise summary of what structured data this adapter extracts."},
		"domains":            {minCount: 1, about: "Exact public hostnames or allowlisted platform wildcards claimed by this adapter.", items: &rule{minLen: 1}},
		"dsl":                {enumNums: []int{1, 2}, about: "Adapter DSL version (`1` legacy default, `2` bounded 3-stage DSL v2)."},
		"exampleUrls":        {minCount: 1, about: "Representative public https:// URLs exercised by adapter:test.", items: &rule{pattern: "^https://"}},
		"id":                 {pattern: adapterID, about: "Unique lowercase kebab-case adapter identifier."},
		"justification":      {pattern: printableText, minLen: 1, maxLen: 512, about: "Required justification for non-legacy Go formatters (`self/...`, `shared/...`, `engines/...`)."},
		"max_cache_ttl_ms":   {ranged: true, most: 604800000},
		"max_concurrent":     {ranged: true, most: 100},
		"min_interval_ms":    {ranged: true, most: 604800000},
		"name":               {minLen: 2, about: "Human-readable site or platform title."},
		"params":             usesParamsRule,
		"user_agent_profile": {minLen: 1, maxLen: 128},
		"uses":               twinUsesRule,
	},
	"extract.DeclarativeCatalogConfig": {
		"maxImagesPerProduct":   {ranged: true, least: 1},
		"maxVariantsPerProduct": {ranged: true, least: 1},
		"pageCap":               {ranged: true, least: 1},
		"pauseMs":               {ranged: true},
		"perPage":               {ranged: true, least: 1},
		"platform":              {enum: words("shopify woocommerce")},
	},
	"extract.DeclarativeDerivedParamSpec": {
		"transform": transformRule,
	},
	"extract.DeclarativeHTMLRouteSpec": {
		"id":            {pattern: adapterID},
		"justification": justificationRule,
		"mode":          {enum: words("dom dsl_v2 embedded_json markdown_clean xml_items_table")},
		"params":        usesParamsRule,
		"uses":          pageUsesRule,
	},
	"extract.DeclarativeMatchSpec": {
		"allSegmentsCharset": charsetRule,
		"maxSegments":        {ranged: true},
		"minSegments":        {ranged: true},
	},
	"extract.DeclarativeParamSegment": {
		"charset":   charsetRule,
		"maxLen":    {ranged: true, least: 1},
		"minLen":    {ranged: true},
		"transform": transformRule,
	},
	"extract.DeclarativeQueryParamSpec": {
		"charset":   charsetRule,
		"maxLen":    {ranged: true, least: 1},
		"minLen":    {ranged: true},
		"transform": transformRule,
	},
	"forwarded query parameter": {
		"charset":   charsetRule,
		"maxLen":    {ranged: true, least: 1},
		"minLen":    {ranged: true},
		"name":      {pattern: "^[A-Za-z0-9_-]{1,64}$"},
		"transform": transformRule,
	},
	"extract.DeclarativeRouteSpec": {
		"justification": justificationRule,
		"params":        usesParamsRule,
		"uses":          twinUsesRule,
	},
	"extract.DeclarativeScanSegmentSpec": {
		"charset":   charsetRule,
		"maxLen":    {ranged: true, least: 1},
		"minLen":    {ranged: true},
		"transform": transformRule,
	},
	"extract.DeclarativeSplitSegmentSpec": {
		"leftMinSegs": {ranged: true},
	},
	"extract.DeclarativeTwinCompanionSpec": {
		"accept":   {pattern: printableText, maxLen: 128},
		"maxBytes": {ranged: true, least: 4096, most: 1048576},
	},
	"extract.DeclarativeTwinSpec": {
		"accept":             {minLen: 1},
		"auth_mode":          authModeRule,
		"contentType":        {minLen: 1, maxLen: 128},
		"fetchUrl":           {minLen: 1},
		"forwardQueryParams": {items: &rule{variant: "forwarded query parameter"}},
		"headers":            {maxCount: 8},
		"id":                 {pattern: adapterID},
		"kind":               {enum: words("json text")},
		"maxBytes":           {ranged: true, least: 16384, most: 4194304},
		"method":             {enum: words("GET POST")},
		"notFoundText":       {minLen: 1, maxLen: 128},
		"requestBody":        {maxLen: 16384},
	},
	"extract.DeclarativeVarSpec": {
		"format": {enum: words(`array_len array_len_comma bool_map bytes_human date_parts demote_h1
			epoch_ms_date epoch_sec_date fiscal_mmdd gitlab_blob_html html_to_md int_comma inverted_abstract jats_abstract
			nested_sub_values object_keys plain_text pubchem_toc se_markdown strip_leading_h1 strip_tags trim usd_compact
			usd_per_million_tokens`)},
	},

	"websearch.Spec": {
		"id":     {pattern: `^[a-z][a-z0-9-]{1,31}$`},
		"name":   {minLen: 1},
		"secret": {pattern: `^[A-Z][A-Z0-9_]{2,63}_(?:API_KEY|API_TOKEN)$`},
	},
	"websearch.AuthSpec": {"header": {pattern: `^[a-z][a-z0-9-]{1,63}$`}},
	"websearch.RequestSpec": {
		"method":                 {enum: words("GET POST")},
		"url":                    {pattern: `^(?:https://|\{var\.[A-Za-z]+\})`},
		"timeoutMs":              {ranged: true, most: 60_000},
		"minGapMs":               {ranged: true, most: 60_000},
		"params":                 {minCount: 1},
		"retryWithoutOptionalOn": {items: &rule{ranged: true, least: 400, most: 499}},
		"timeRange":              {keys: &rule{enum: words("day week month year")}, items: &rule{minLen: 1}},
		"vars":                   {keys: &rule{pattern: `^[a-z][A-Za-z]{1,31}$`}},
		"binding":                {pattern: `^AI\.[a-z]+$`},
	},
	"websearch.QueryRules": {"maxWords": {ranged: true, least: 1}, "maxChars": {ranged: true, least: 1}},
	"websearch.ParamSpec":  {"name": {pattern: identifier}},
	"websearch.CountSpec": {
		"min": {ranged: true, least: 1, most: 100},
		"max": {ranged: true, least: 1, most: 100},
	},
	"websearch.VarSpec": {"enum": {items: &rule{minLen: 1}}},
	"websearch.ResponseSpec": {
		"lists":               {minCount: 1},
		"maxItemsPerCount":    {ranged: true, least: 1},
		"retryAfterBodyField": {pattern: fieldPath},
		"htmlFallback":        {enum: words("searxng searxng-images")},
	},
	"websearch.ListSpec": {
		"path":            {minCount: 1, pattern: fieldPath, items: &rule{pattern: fieldPath}},
		"url":             {pattern: fieldPath},
		"title":           {pattern: fieldPath},
		"snippet":         {pattern: fieldPath},
		"extraSnippets":   {pattern: fieldPath},
		"dates":           {items: &rule{pattern: fieldPath}},
		"snippetMaxChars": {ranged: true, least: 50},
		"imageUrl":        {pattern: fieldPath},
		"thumbnailUrl":    {pattern: fieldPath},
		"imageWidth":      {pattern: fieldPath},
		"imageHeight":     {pattern: fieldPath},
		"resolution":      {pattern: fieldPath},
		"imageFormat":     {pattern: fieldPath},
		"source":          {pattern: fieldPath},
	},
	"websearch.Capabilities": {
		"domainFilter": {enum: words("native site none")},
		"freshness":    {enum: words("high normal low")},
	},
}

// typeRules describes the objects of each Go type.
var typeRules = map[string]typeRule{
	"extract.DeclarativeAdapterManifest": {required: words("id name category description domains exampleUrls")},
	"extract.DeclarativeCatalogConfig":   {def: "CatalogSpec", required: words("platform")},
	"extract.DeclarativeMatchSpec":       {def: "MatchSpec"},
	"extract.DeclarativeTwinSpec":        {def: "TwinSpec", required: words("fetchUrl kind accept")},
	"extract.DeclarativeRouteSpec":       {def: "RouteSpec", required: words("match twin"), extra: routeKeysTogether},
	"extract.DeclarativeHTMLRouteSpec":   {def: "HtmlRouteSpec", extra: htmlRouteKeysTogether},
	"extract.DeclarativeExtractSpec":     {def: "ExtractSpecV1"},
	"extract.DeclarativeVarSpec":         {def: "VarSpecV1"},
	"extract.DeclarativeBulletSpec":      {def: "BulletSpec", required: words("template")},

	"extract.DeclarativeDerivedParamSpec":  {required: words("fromParam transform")},
	"extract.DeclarativeHostMapSpec":       {required: words("param")},
	"extract.DeclarativeHostSubdomainSpec": {required: words("suffix param")},
	"extract.DeclarativeParamSegment":      {required: words("param")},
	"extract.DeclarativePathOverrideSpec":  {required: words("matchPaths newPath")},
	"extract.DeclarativeQueryParamSpec":    {required: words("param")},
	"extract.DeclarativeScanSegmentSpec":   {required: words("param")},
	"extract.DeclarativeSplitSegmentSpec":  {required: words("delimiter leftParam")},
	"extract.DeclarativeTwinCompanionSpec": {required: words("fetchUrl intoField")},
	"forwarded query parameter": {
		required: words("name"),
		only:     words("name charset allowValues minLen maxLen transform"),
	},

	"dsl.Spec": {def: "DslV2Spec"},
	"dsl.DefaultsSpec": {about: "shared definitions merged into every branch (variants[].extract, fallback, own body). " +
		"Branch keys win; collections/vars/recordFields/recordTypes/itemVars merge by entry; lists are replaced."},
	"dsl.AutoColumnsSpec": {def: "DslV2AutoColumns", required: words("from")},
	"dsl.BulletSpec":      {def: "DslV2BulletSpec", required: words("template")},
	"dsl.ConditionSpec": {def: "DslV2Condition",
		extra: `{"anyOf": [{"required": ["op"]}, {"required": ["all"]}, {"required": ["any"]}]}`,
		check: checkConditionGroup},
	"dsl.FilterSpec":     {def: "DslV2Filter"},
	"dsl.RecordTypeSpec": {def: "DslV2RecordType"},
	"dsl.VarSpec":        {def: "DslV2Var"},

	"dsl.AutoColumnsKeySource": {required: words("from")},
	"dsl.CollectionJoinSpec":   {required: words("fromCollection keyField foreignField intoField")},
	"dsl.FindArraySpec":        {required: words("keys itemKeys")},
	"dsl.HTMLFragmentSpec":     {required: words("path")},
	"dsl.LineBlockSpec":        {required: words("start")},
	"dsl.LinePrefixField":      {required: words("prefix field")},
	"dsl.ParseJSONFieldSpec":   {required: words("path intoField")},
	"dsl.RegexSplitSpec": {required: words("template pattern limit"),
		about: "split an expanded template on an RE2 separator into the element list of `each`."},
	"dsl.ResolveRefSpec":           {required: words("targetFields refKeyFields")},
	"dsl.StepSpec":                 {required: words("op"), check: checkStep},
	"dsl.UnnestSpec":               {required: words("childPath")},
	"dsl.VariantSpec":              {required: words("when extract")},
	"dsl.XMLTreeAncestorFieldSpec": {required: words("tag field")},
	"dsl.XMLTreeSelectSpec":        {required: words("tags")},

	"websearch.Spec":         {required: words("id name request response cost capabilities")},
	"websearch.AuthSpec":     {required: words("header")},
	"websearch.RequestSpec":  {required: words("method url timeoutMs minGapMs params")},
	"websearch.ParamSpec":    {required: words("name value")},
	"websearch.CountSpec":    {required: words("min max")},
	"websearch.ResponseSpec": {required: words("lists")},
	"websearch.ListSpec":     {required: words("path url")},
	"websearch.CostSpec":     {required: words("usdPerRequest basis")},
	"websearch.Capabilities": {required: words("domainFilter timeRange freshness")},
}
