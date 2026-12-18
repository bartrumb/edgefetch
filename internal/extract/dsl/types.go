package dsl

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Hard resource ceilings enforced across all Stage 1 readers, Stage 2 operators, and Stage 3 emitters.
const (
	MaxJSONBytes         = 4 << 20   // 4 MiB manifest ceiling for `maxBytes` fields (runtime cap: MaxJSONSourceBytes)
	MaxJSONDepth         = 32        // Max nesting depth for JSON source payloads
	MaxHTMLBytes         = 2 << 20   // 2 MiB max HTML source payload
	MaxSelectAllItems    = 500       // Max elements returned by HTML selectAll
	MaxTableRows         = 500       // Max rows extracted from HTML <table> or <dl>
	MaxTableCols         = 32        // Max columns per row in HTML <table>
	MaxHydrationBytes    = 512 << 10 // 512 KiB max SSR hydration JSON slice
	MaxHydrationDepth    = 24        // Max brace/bracket depth in SSR hydration JSON
	MaxXMLItems          = 1000      // Max items extracted by xmlFeed
	MaxDelimitedBytes    = 2 << 20   // 2 MiB max CSV/TSV input
	MaxDelimitedRows     = 2000      // Max data rows kept from CSV/TSV (= MaxCollectionItems, PRIMITIVES-RFC P11)
	MaxDelimitedCols     = 64        // Max columns per CSV/TSV row
	MaxVariants          = 8         // Max multi-shape dispatch branches
	MaxParseJSONBytes    = 256 << 10 // 256 KiB max embedded JSON string for parseJson
	MaxParseJSONDepth    = 16        // Max nesting depth for parseJson
	MaxParseJSONKeys     = 4096      // Max object keys decoded by parseJson
	MaxParseJSONFields   = 4         // Max entries in `source.json.parseJsonFields`
	MaxPipelineSteps     = 16        // Max chained Stage 2 steps per variable
	MaxScalarOutputBytes = 64 << 10  // 64 KiB max scalar string output per variable
	MaxLookupEntries     = 256       // Max entries in a lookup table
	MaxCollectionItems   = 2000      // Max items processed by Stage 2 collection operators
	MaxGroups            = 50        // Max distinct groups emitted by groupBy
	MaxEmittedLinks      = 2000      // Max deduplicated public HTTPS links emitted

	// P6 collection sources:
	MaxCollectionArrayPaths = 8  // Max candidate paths in `arrayPaths`
	MaxUnnestStages         = 2  // Max `unnest` stages per collection
	MaxUnnestParentFields   = 16 // Max `parentFields` per `unnest` stage
	MaxConcatSources        = 8  // Max collections appended by `concat`
	MaxEmptyRecordFields    = 32 // Max keys in a section's `emptyRecordFields`
)

// Version2 identifies Cross-Compatible Bounded Adapter DSL v2 specs.
const Version2 = 2

// HTMLToMarkdownFunc converts an HTML fragment into GFM Markdown and extracted href URLs.
type HTMLToMarkdownFunc func(htmlFragment, baseURL string) (markdown string, links []string)

// SanitizerHooks allows `package extract` to wire its canonical metadata, Markdown, and public-HTTPS URL
// validators while `internal/extract/dsl` ALWAYS runs its own fail-closed standalone sanitizer guarantees.
type SanitizerHooks struct {
	// SanitizeMeta cleans single-line metadata fields (Title, Description, Author, PublishedTime).
	SanitizeMeta func(s string) string
	// SanitizeMarkdown cleans emitted Markdown outside fenced code blocks.
	SanitizeMarkdown func(md string) string
	// ConvertMarkdownHTML converts raw HTML embedded in a Markdown document body (`yaml_frontmatter_card` and the
	// Markdown paths of `code_or_markdown_by_path`) to Markdown, leaving code untouched. It runs before
	// SanitizeMarkdown, which still escapes whatever HTML is left. Nil leaves the body as is.
	ConvertMarkdownHTML func(md string) string
	// IsSafePublicHTTPSURL validates candidate URLs for `Links[]` and public feed URL checks.
	IsSafePublicHTTPSURL func(rawURL string) bool
	// SanitizeUntrustedMarkdown is the full scraped-Markdown sanitizer used by the P17 `sanitizeUntrusted` step,
	// whatever the route's own Markdown sanitizer is. Nil falls back to escaping raw HTML outside code fences.
	SanitizeUntrustedMarkdown func(md string) string
	// SanitizePlainField is the single-line Schema.org plain-field sanitizer used by the P29 `plainField` step
	// (tags stripped, entities decoded, invisible characters dropped, whitespace collapsed, unsafe Markdown links
	// neutralized, capped at maxChars). Nil falls back to the DSL's own stripTags + collapse + cap.
	SanitizePlainField func(s string, maxChars int) string
	// SanitizeRichField is the multi-line Schema.org text sanitizer behind `plainField` `mode: richMarkdown`: HTML
	// becomes Markdown, line breaks stay, and raw HTML and unsafe links are neutralized. Nil falls back to `plainField`.
	SanitizeRichField func(s, baseURL string, maxChars int) string
	// ResolveEncodedHTTPSURL is the Schema.org URL resolver behind `resolveUrl` `mode: encode`: it returns an absolute
	// public https URL with spaces, parentheses and brackets percent-encoded, or "". Nil falls back to `resolveUrl`.
	ResolveEncodedHTTPSURL func(raw, baseURL string) string
}

// Input provides the fetched payload, URL context, and route parameters to Execute.
type Input struct {
	// Body is the raw response payload (JSON, HTML, XML, CSV/TSV, or plain text).
	Body string
	// URL is the canonical request / page URL.
	URL string
	// FetchURL is the resolved twin fetch URL when different from URL (bound as `{twinFetchUrl}` when non-empty).
	FetchURL string
	// Params holds validated URL/query parameters captured by route matching (plus host, etc.).
	Params map[string]string
	// CurrentMarkdown optionally supplies pre-computed generic HTML-to-Markdown output (or GetCurrentMarkdown lazily).
	CurrentMarkdown string
	// GetCurrentMarkdown lazily computes CurrentMarkdown only if a preset or delta block requests it.
	GetCurrentMarkdown func() string
}

// ExecuteOptions configures optional host callbacks for Execute.
type ExecuteOptions struct {
	// PageScreened skips the checks that LazySpec.RejectsPage has already run on this spec, body and URL.
	PageScreened bool

	HTMLToMarkdown HTMLToMarkdownFunc
	// HTMLToMarkdownNoImages backs the P29 `htmlToMd` `noImages` step option. Nil falls back to HTMLToMarkdown.
	HTMLToMarkdownNoImages HTMLToMarkdownFunc
	// JSLiteralToJSON backs `jsObjects` `jsLiteral`: it returns the JavaScript object literal at the start of src as
	// strict JSON. Nil leaves such a locator on the strict JSON reader.
	JSLiteralToJSON func(src string) (string, bool)
	// RescueReactSuspense backs `source.html.reactSuspense`: it returns the page with its streamed React Suspense slots
	// in place. Nil leaves the page as it is.
	RescueReactSuspense func(rawHTML string) string
	// ExtractMainDocument backs `source.html.cleanPreset: "html_document"` with full main-content HTML-to-Markdown
	// extraction (Title, Description, Author, PublishedTime, Markdown, Links). Nil falls back to HTMLToMarkdown.
	ExtractMainDocument func(rawHTML, baseURL string) *Document
	// ExtractMainMarkdownNoImages backs `mainContentMd`: the whole page through main-content extraction (menus, sidebars
	// and footers removed), images dropped. Nil falls back to converting <main>, <article> or <body>.
	ExtractMainMarkdownNoImages HTMLToMarkdownFunc
	Sanitizer                   *SanitizerHooks

	// eachLeft / eachDepth carry the P4 `each` budget into nested element scopes. They are
	// unexported, so callers cannot set them; nil means "start a fresh per-var budget".
	eachLeft  *int
	eachDepth int
}

// Document is the unconditionally sanitized Stage 3 output of Execute.
type Document struct {
	Title         string           `json:"title"`
	Description   string           `json:"description,omitempty"`
	Author        string           `json:"author,omitempty"`
	PublishedTime string           `json:"publishedTime,omitempty"`
	Markdown      string           `json:"markdown"`
	Links         []string         `json:"links,omitempty"`
	Records       []map[string]any `json:"records,omitempty"`
	ReplaceLinks  bool             `json:"-"`
	Total         *int             `json:"total,omitempty"`
	Returned      *int             `json:"returned,omitempty"`
	Truncated     *bool            `json:"truncated,omitempty"`
	NextCursor    string           `json:"nextCursor,omitempty"`
	Pagination    *PagePagination  `json:"pagination,omitempty"`
}

// PagePagination holds the structured page-level paging summary emitted when `emit.pagination.pageInfo` is set.
type PagePagination struct {
	Page     int    `json:"page"`
	Returned int    `json:"returned"`
	Limit    int    `json:"limit,omitempty"`
	HasMore  bool   `json:"hasMore"`
	NextURL  string `json:"nextUrl,omitempty"`
}

// Spec defines a complete `dsl: 2` extraction specification across Stages 1, 2, and 3.
type Spec struct {
	DSL int `json:"dsl,omitempty"`

	// Defaults holds shared definitions every branch of this spec inherits (PRIMITIVES-RFC P10).
	// It is merged into the branches by Spec.UnmarshalJSON and is always nil on a decoded spec.
	Defaults *DefaultsSpec `json:"defaults,omitempty"`

	// Guard runs prefilter probes and negative HTML/JSON shell checks before or right after Stage 1 parsing.
	Guard *GuardSpec `json:"guard,omitempty"`

	// Variants evaluates up to 8 ordered shape predicates (`multi-shape-dispatch`) and dispatches to the first matching branch.
	Variants []VariantSpec `json:"variants,omitempty"`

	// Source selects and configures the Stage 1 bounded reader.
	Source SourceSpec `json:"source"`

	// Collections defines optional named Stage 2 collection pipelines producing `[]map[string]any` (or scalar `count`/`sum`)
	// into the root data map for Stage 2 vars and Stage 3 sections.
	Collections map[string]CollectionPipelineSpec `json:"collections,omitempty"`

	// Vars defines named Stage 2 scalar/value variables evaluated lazily with cycle protection.
	Vars map[string]VarSpec `json:"vars,omitempty"`

	// Emit configures the Stage 3 Markdown, Record, Link, and Pagination emitter.
	Emit EmitSpec `json:"emit"`

	// Fallback defines an optional fallback Spec if `FindInArray` or primary guards do not match.
	Fallback *Spec `json:"fallback,omitempty"`
}

// ── Stage 1: Source Readers & Multi-Shape Dispatch ──────────────────────────────────────────────

// VariantSpec pairs a ShapePredicate with the Spec branch to run when it matches.
type VariantSpec struct {
	When ShapePredicate `json:"when"`
	Spec Spec           `json:"extract"`
}

// ShapePredicate tests payload or URL shape in O(1) / linear bounded time (`multi-shape-dispatch`).
type ShapePredicate struct {
	HasPath             string   `json:"hasPath,omitempty"`
	HasAnyPath          []string `json:"hasAnyPath,omitempty"`
	NonEmptyObjectPaths []string `json:"nonEmptyObjectPaths,omitempty"`
	PathEquals          *PathEq  `json:"pathEquals,omitempty"`
	IsArray             string   `json:"isArray,omitempty"`        // "" checks root, non-empty checks dot-path
	CheckRootArray      bool     `json:"checkRootArray,omitempty"` // true when IsArray == "" should test root array
	NonEmptyArray       string   `json:"nonEmptyArray,omitempty"`
	JSONLdType          string   `json:"jsonLdType,omitempty"`
	CSSExists           string   `json:"cssExists,omitempty"`
	ProbeContains       []string `json:"probeContains,omitempty"` // case-insensitive match within 64 KiB prefix
	URLPathPrefix       string   `json:"urlPathPrefix,omitempty"`
	URLContains         string   `json:"urlContains,omitempty"`
	ParamEquals         *PathEq  `json:"paramEquals,omitempty"`
	// Condition is a structured predicate on the parsed JSON root (PRIMITIVES-RFC P3); ANDed with the fields above.
	Condition *ConditionSpec `json:"condition,omitempty"`
}

// PathEq pairs a path or key with an expected string value.
type PathEq struct {
	Path  string `json:"path"`
	Value string `json:"value"`
}

// SourceSpec configures Stage 1 bounded source reading.
type SourceSpec struct {
	// Kind is one of: "json", "html", "hydration", "xml", "delimited", "text".
	Kind string `json:"kind"`

	JSON      *JSONSourceSpec      `json:"json,omitempty"`
	HTML      *HTMLSourceSpec      `json:"html,omitempty"`
	Hydration *HydrationSourceSpec `json:"hydration,omitempty"`
	XML       *XMLFeedSpec         `json:"xml,omitempty"`
	Delimited *DelimitedSpec       `json:"delimited,omitempty"`
	Text      *TextSourceSpec      `json:"text,omitempty"`
}

// JSONSourceSpec configures Stage 1 bounded JSON reading (`<= 4 MiB`).
type JSONSourceSpec struct {
	// EmbeddedFrom extracts JSON from an HTML wrapper before decoding: "" (raw JSON), "inertia_data_page", "script_id", or "data_attr".
	EmbeddedFrom            string              `json:"embeddedFrom,omitempty"`
	ScriptID                string              `json:"scriptId,omitempty"`
	DataAttr                string              `json:"dataAttr,omitempty"`
	WrapRootArrayAs         string              `json:"wrapRootArrayAs,omitempty"`
	UnwrapFirstArrayElement bool                `json:"unwrapFirstArrayElement,omitempty"`
	RootPath                string              `json:"rootPath,omitempty"`
	FindInArray             *FindInArraySpec    `json:"findInArray,omitempty"`
	ParallelArrays          *ParallelArraysSpec `json:"parallelArrays,omitempty"`
	IntoField               string              `json:"intoField,omitempty"` // target field for top-level ParallelArrays
	// HTMLFragments runs the HTML source's bounded selectors (`selectAll`, `tables`, `dlKv`) over HTML markup
	// stored in a JSON string field, and writes each named result into the root object (html_fragments.go).
	HTMLFragments []HTMLFragmentSpec `json:"htmlFragments,omitempty"`
	// ParseJSONFields decodes bounded JSON strings (`<= MaxParseJSONBytes`, depth `<= MaxParseJSONDepth`, keys `<= MaxParseJSONKeys`)
	// at each `path` on the Stage 1 root object and writes the decoded value into `intoField` (`<= MaxParseJSONFields`).
	ParseJSONFields []ParseJSONFieldSpec `json:"parseJsonFields,omitempty"`
	// ResolveRefs hydrates foreign-key references against a Stage 1 object pool (JSON:API `included[]` or sibling arrays).
	ResolveRefs []ResolveRefSpec `json:"resolveRefs,omitempty"`
}

// ParseJSONFieldSpec decodes one JSON-in-string field at Path on the Stage 1 root object into IntoField.
type ParseJSONFieldSpec struct {
	Path      string `json:"path"`
	IntoField string `json:"intoField"`
}

// HTMLFragmentSpec selects from an HTML fragment held in the JSON string at Path: the reverse of `embeddedFrom`,
// which pulls JSON out of HTML. Each `selectAll` / `tables` / `dlKv` entry behaves exactly as under
// `source.html` and is written into the root object under its own name, so sections read it with `arrayPath`
// and vars with `paths`. ValidateHTMLFragments holds the bounds.
type HTMLFragmentSpec struct {
	Path      string                       `json:"path"`
	MaxBytes  int                          `json:"maxBytes,omitempty"` // fragment bytes parsed; default DefaultHTMLFragmentBytes
	SelectAll map[string]HTMLSelectAllSpec `json:"selectAll,omitempty"`
	Tables    map[string]HTMLTableSpec     `json:"tables,omitempty"`
	DLKv      map[string]HTMLDLKvSpec      `json:"dlKv,omitempty"`
}

// FindInArraySpec locates a single object inside an array to serve as the active root object.
type FindInArraySpec struct {
	ArrayPath        string   `json:"arrayPath"`
	MatchField       string   `json:"matchField,omitempty"`
	MatchFields      []string `json:"matchFields,omitempty"`
	EndsWithField    string   `json:"endsWithField,omitempty"`
	MatchTemplate    string   `json:"matchTemplate"`
	EndsWithTemplate string   `json:"endsWithTemplate,omitempty"`
	IgnoreCase       bool     `json:"ignoreCase,omitempty"`
}

// ParallelArraysSpec zips parallel column arrays into `[]map[string]any` row objects (`maxItems <= 2000`).
type ParallelArraysSpec struct {
	BasePath            string                   `json:"basePath,omitempty"`
	Fields              map[string]string        `json:"fields"`
	MaxItems            int                      `json:"maxItems,omitempty"`
	PriorityFilterAfter *PriorityFilterAfterSpec `json:"priorityFilterAfter,omitempty"`
	PrefixFilter        *PrefixFilterSpec        `json:"prefixFilter,omitempty"`
}

// PrefixFilterSpec keeps only zipped rows whose Field starts with the URL parameter Param (case-insensitive). Without
// that parameter it is off; with it, PriorityFilterAfter is off.
type PrefixFilterSpec struct {
	Field string `json:"field"`
	Param string `json:"param"`
}

// PriorityFilterAfterSpec restricts zipped rows beyond Index to an allowed set of Field values.
type PriorityFilterAfterSpec struct {
	Index       int      `json:"index"`
	Field       string   `json:"field"`
	AllowValues []string `json:"allowValues"`
}

// HTMLSourceSpec configures Stage 1 bounded HTML DOM, table, `<dl>`, `<meta>`, and JSON-LD reading (`<= 2 MiB`).
type HTMLSourceSpec struct {
	JSONLdTypes         []string                     `json:"jsonLdTypes,omitempty"`
	EmbeddedBalancedKey string                       `json:"embeddedBalancedKey,omitempty"`
	SelectAll           map[string]HTMLSelectAllSpec `json:"selectAll,omitempty"`
	Tables              map[string]HTMLTableSpec     `json:"tables,omitempty"`
	DLKv                map[string]HTMLDLKvSpec      `json:"dlKv,omitempty"`
	CleanPreset         string                       `json:"cleanPreset,omitempty"` // "ietf_rfc", "jsr_io", "mediawiki", "html_document"
	// JSONLd (PRIMITIVES-RFC P25) writes, under each name, the array of every JSON-LD node whose `@type` matches.
	JSONLd map[string]HTMLJSONLdSpec `json:"jsonLd,omitempty"`
	// JSObjects (PRIMITIVES-RFC P26) writes, under each name, the first balanced JSON object a locator finds in
	// inline script state (`window.x = {...}`, `"key": {...}`).
	JSObjects map[string]HTMLJSObjectSpec `json:"jsObjects,omitempty"`
	// NuxtData decodes Nuxt 3 / devalue flat-array `<script id="__NUXT_DATA__">` JSON payloads into dereferenced objects.
	NuxtData map[string]HTMLNuxtDataSpec `json:"nuxtData,omitempty"`
	// ReactSuspense (batch 55) reads the page as React 18 would show it after streaming: each `<div hidden id="S:n">`
	// that a `$RC("B:n","S:n")` call names is put where its `<template id="B:n">` placeholder stands, as
	// `<div id="S:n" data-ef-suspense="1">`. A slot without a placeholder stays where it is, under the same mark.
	// Every reader of this source sees the rewritten page; the pre-parse guards and variant probes see the page as
	// sent. It runs through ExecuteOptions.RescueReactSuspense. Not with cleanPreset.
	ReactSuspense bool `json:"reactSuspense,omitempty"`
}

// HTMLNuxtDataSpec decodes a Nuxt 3 / devalue flat-indexed `<script id="__NUXT_DATA__">` JSON payload (`[root, ...]`)
// into a bounded slice of dereferenced object maps (`<= MaxNuxtDataObjects`).
type HTMLNuxtDataSpec struct {
	ScriptID   string `json:"scriptId,omitempty"`
	MaxBytes   int    `json:"maxBytes,omitempty"`
	MaxObjects int    `json:"maxObjects,omitempty"`
}

// HTMLJSONLdSpec (P25) collects JSON-LD nodes. Scripts are scanned in document order (body capped at MaxHTMLBytes),
// `@graph` and nested arrays are flattened, and with ExpandItemLists each `itemListElement` entry (its `item` when
// present) becomes a node too. MaxNodes caps the nodes visited (default 60, max MaxJSONLdNodes); nested expansion
// stops at depth 16. A node matches when its `@type` (an array joins with commas) contains a Types entry, ASCII
// case-insensitive. ScriptContains skips, before decoding, any script whose text lacks that ASCII case-insensitive
// literal.
//
// ExactTypes (batch 46, jsonld_graph.go) compares whole type names instead, with or without the schema.org URL prefix,
// visits up to DefaultJSONLdExactNodes nodes when MaxNodes is unset, and adds the matched name to each node as `_type`.
// It enables two options: Nested also matches objects inside the nodes (MaxJSONLdNestedDepth levels,
// MaxJSONLdGraphNodes objects), and ResolveRefs replaces each bare `{"@id": X}` reference met along the listed field
// paths with the page's node X, through arrays too.
type HTMLJSONLdSpec struct {
	Types           []string `json:"types"`
	ScriptContains  string   `json:"scriptContains,omitempty"`
	ExpandItemLists bool     `json:"expandItemLists,omitempty"`
	MaxNodes        int      `json:"maxNodes,omitempty"`
	ExactTypes      bool     `json:"exactTypes,omitempty"`
	Nested          bool     `json:"nested,omitempty"`
	ResolveRefs     []string `json:"resolveRefs,omitempty"`
	// Microdata (batch 48) reads the page's Microdata items of the same types, as nodes of the same shape, when no
	// JSON-LD node matches.
	Microdata bool `json:"microdata,omitempty"`
}

// HTMLJSObjectSpec (P26) tries each locator in order; the first that yields a JSON object (or JSON array when
// AllowArray is true) wins. MaxDepth caps the decoded nesting (default 32, max MaxJSObjectDepth).
type HTMLJSObjectSpec struct {
	Locate     []JSObjectLocator `json:"locate"`
	MaxDepth   int               `json:"maxDepth,omitempty"`
	AllowArray bool              `json:"allowArray,omitempty"`
	// RequirePaths (batch 50) skips an object where none of these dot-paths holds a non-blank scalar, a non-empty array or
	// a non-empty object, and goes on to the next occurrence or locator. Not with AllowArray.
	RequirePaths []string `json:"requirePaths,omitempty"`
	// NextFlight (batch 54) looks for the anchors in the joined `self.__next_f.push([1,"..."])` strings of a Next.js App
	// Router page instead of the page itself, and puts the stream's text rows back where the object refers to them
	// (next_flight.go). Not with a scriptTag or attribute locator.
	NextFlight bool `json:"nextFlight,omitempty"`
}

// JSObjectLocator finds the first occurrence of the literal Anchor (case-sensitive, 1..MaxJSObjectAnchorChars bytes).
// With Assign, the anchor must be followed by optional ASCII whitespace, `=` or `:`, optional whitespace and `{`;
// otherwise the first `{` after the anchor opens the object. The object ends at the matching `}` found by a linear
// double-quote- and backslash-aware brace count within MaxBytes (default 250000, max MaxJSObjectBytes) and must
// decode as strict JSON (no single quotes, unquoted keys, comments or trailing commas). After `=` or `:` the object may
// also be the string argument of `JSON.parse('...')` (batch 54).
type JSObjectLocator struct {
	Anchor         string `json:"anchor"`
	Assign         bool   `json:"assign,omitempty"`
	MaxBytes       int    `json:"maxBytes,omitempty"`
	MaxOccurrences int    `json:"maxOccurrences,omitempty"`
	// JSLiteral (batch 49) reads the object as a JavaScript literal: ExecuteOptions.JSLiteralToJSON rewrites single
	// quotes, unquoted keys, comments and trailing commas to strict JSON first. Script is never run. It needs Assign.
	JSLiteral bool `json:"jsLiteral,omitempty"`
	// ScriptTag (batch 50) looks for the anchor in the opening tags of `<script>` elements that hold JSON (type absent,
	// application/json or text/json), ASCII case-insensitive, and reads that element's whole body:
	// `<script data-product-json>{...}</script>`. MaxOccurrences counts such elements. Not with Assign or JSLiteral.
	ScriptTag bool `json:"scriptTag,omitempty"`
	// Attribute (batch 50) takes the anchor as an attribute name, ASCII case-insensitive, and reads the object in that
	// attribute's quoted value after HTML entities are decoded: `<div data-product="{&quot;id&quot;:1}">`.
	// MaxOccurrences counts such attributes. Not with Assign, JSLiteral, ScriptTag or AllowArray.
	Attribute bool `json:"attribute,omitempty"`
}

// HTMLSelectAllSpec extracts up to `MaxSelectAllItems` (`500`) repeated elements as `[]map[string]any`.
type HTMLSelectAllSpec struct {
	CSS      string                       `json:"css"`
	MaxItems int                          `json:"maxItems,omitempty"`
	Fields   map[string]HTMLFieldReadSpec `json:"fields"`
	// KeepEmpty (PRIMITIVES-RFC P32) keeps a matched element whose fields all read empty (as an object of empty
	// strings) instead of dropping it, so `lenOf` counts every match and an element's existence can be tested
	// apart from its content.
	KeepEmpty bool `json:"keepEmpty,omitempty"`
	// ExcludeCSS skips matched elements and their subtrees before scanning or counting MaxItems.
	ExcludeCSS []string `json:"excludeCss,omitempty"`
	// WithinCSS scopes selection to the first element matching WithinCSS (`doc.first(*WithinCSS)`).
	WithinCSS *string `json:"withinCss,omitempty"`
	// ParentHeading walks each matched element's ancestors to find the nearest element matching ParentCSS and
	// stores its trimmed HeadingCSS text under IntoField on the item object.
	ParentHeading *HTMLParentHeadingSpec `json:"parentHeading,omitempty"`
	// LabelField (batch 51) reads unmarked label and value siblings (`<div><p>Fork</p><p>Carbon</p></div>`): matched
	// elements with the same parent are taken two at a time. The first one's text goes to this field and the item is the
	// second one. An element left without a partner is dropped.
	LabelField string `json:"labelField,omitempty"`
}

// HTMLParentHeadingSpec attaches the nearest matching ancestor's heading text to each matched selectAll item.
// Without ParentCSS (batch 51) the heading is the last one before the item in document order, for lists whose headings
// are not in a container with their items.
type HTMLParentHeadingSpec struct {
	ParentCSS  string `json:"parentCss,omitempty"`
	HeadingCSS string `json:"headingCss"`
	IntoField  string `json:"intoField"`
}

// HTMLFieldReadSpec reads a child field from a matched DOM node (or document root).
type HTMLFieldReadSpec struct {
	CSSText     []string        `json:"cssText,omitempty"` // "" or ":scope" reads the matched element itself
	CSSAttr     *CSSAttrSpec    `json:"cssAttr,omitempty"` // Selector "" or ":scope" reads attr on matched element itself
	CSSAllText  *CSSAllTextSpec `json:"cssAllText,omitempty"`
	CSSAllAttr  *CSSAllAttrSpec `json:"cssAllAttr,omitempty"`
	CSSHTMLToMd []string        `json:"cssHtmlToMd,omitempty"`
	// CSSHTMLToMdExclude (batch 53) drops matching descendants from the CSSHTMLToMd container before the conversion, as
	// the var option of the same name does. It needs CSSHTMLToMd.
	CSSHTMLToMdExclude []string `json:"cssHtmlToMdExclude,omitempty"`
	// CSSHTMLToMdQuotes (batch 53) converts each `<blockquote>` in that container on its own, so its paragraphs, lists
	// and code stay separate `> ` lines in the place where the quote stands (html_quotes.go). It needs CSSHTMLToMd.
	CSSHTMLToMdQuotes bool `json:"cssHtmlToMdQuotes,omitempty"`
	StripTags         bool `json:"stripTags,omitempty"`
	// CSSRichText (PRIMITIVES-RFC P31) reads one element's inner HTML as rich text: Markdown without images
	// (ExecuteOptions.HTMLToMarkdownNoImages) when it holds a tag, else (or when that Markdown is empty) the
	// plain-field text. See rich_text.go.
	CSSRichText *CSSRichTextSpec `json:"cssRichText,omitempty"`
	// DLKv parses `<dl>/<dt>/<dd>` definition lists inside the matched element into a key-value map.
	DLKv *HTMLDLKvSpec `json:"dlKv,omitempty"`
}

// CSSRichTextSpec (P31) selects the element whose inner HTML is read (Selector "" or ":scope" is the matched
// element itself, else its first matching descendant) and caps the Markdown at MaxChars UTF-16 code units, or the
// plain-field fallback at MaxChars runes (1..MaxRichTextChars).
type CSSRichTextSpec struct {
	Selector string `json:"selector,omitempty"`
	MaxChars int    `json:"maxChars"`
}

// CSSAttrSpec extracts an attribute from the first matching selector.
type CSSAttrSpec struct {
	Selector string `json:"selector,omitempty"`
	Attr     string `json:"attr"`
}

// CSSAllTextSpec extracts text from all matching nodes and joins them.
type CSSAllTextSpec struct {
	Selector string `json:"selector"`
	Limit    int    `json:"limit,omitempty"`
	Dedupe   *bool  `json:"dedupe,omitempty"`
	Join     string `json:"join,omitempty"`
	// CodeFile (batch 53, `selectAll` fields only) reads the matches as the lines of one code file: indentation and
	// empty lines stay, and the result is a fenced block whose language comes from the file name found by this selector.
	CodeFile string `json:"codeFile,omitempty"`
}

// HTMLTableSpec parses an HTML `<table>` linearly (`maxRows <= 500`, `maxCols <= 32`) with zero regexes.
type HTMLTableSpec struct {
	CSS           string   `json:"css,omitempty"`  // selector for <table> (defaults to "table")
	Mode          string   `json:"mode,omitempty"` // "rows" (default: []map[string]any) | "kv" (map[string]any + ordered pairs)
	Headers       []string `json:"headers,omitempty"`
	HasHeader     *bool    `json:"hasHeader,omitempty"`
	MaxRows       int      `json:"maxRows,omitempty"`
	MaxCols       int      `json:"maxCols,omitempty"`
	NormalizeKeys bool     `json:"normalizeKeys,omitempty"`
	// AllTables scans every matching `<table>` in document order up to MaxRows total rows instead of stopping at `doc.first(css)`.
	AllTables bool `json:"allTables,omitempty"`
	// WithinFirst limits the search to one container: the first selector in this list that matches anything (a CSS list in
	// `css` means "any of these, in document order" instead). The whole document is searched when none matches.
	WithinFirst []string `json:"withinFirst,omitempty"`
	// MinRows (0..10) skips tables with fewer non-empty rows (header included), such as layout stubs.
	MinRows int `json:"minRows,omitempty"`
	// Nth (1..10, not with `allTables`) reads the Nth table that satisfies MinRows instead of the first.
	Nth int `json:"nth,omitempty"`
	// SlidingPairs (valid only when `mode: "kv"`) inspects every adjacent `(col[i], col[i+1])` cell pair in each row instead of fixed even pairs `(col[0], col[1])`, `(col[2], col[3])`.
	SlidingPairs bool `json:"slidingPairs,omitempty"`
	// MinCols (valid when `mode != "kv"`, 0..MaxTableCols) returns an empty table when the first/header row has fewer than MinCols columns.
	// With AllTables it drops each narrower row instead, since the rows come from unrelated tables.
	MinCols int `json:"minCols,omitempty"`
	// RowHrefField (valid when `mode != "kv"`, 1..64-char ASCII identifier) writes the first non-anchor `<a href>` with non-empty text inside each `<tr>` onto `rowMap[RowHrefField]`.
	RowHrefField string `json:"rowHrefField,omitempty"`
}

// HTMLDLKvSpec parses `<dl>/<dt>/<dd>` definition lists into a key-value map (`maxRows <= 500`).
type HTMLDLKvSpec struct {
	CSS           string `json:"css,omitempty"` // defaults to "dl"
	NormalizeKeys *bool  `json:"normalizeKeys,omitempty"`
}

// HydrationSourceSpec extracts `#__NEXT_DATA__`, script JSON, or brace-balanced JS state assignments (`<= 512 KiB`, depth `<= 24`).
type HydrationSourceSpec struct {
	ScriptID        string   `json:"scriptId,omitempty"`
	AssignPrefixes  []string `json:"assignPrefixes,omitempty"` // e.g. ["window.__INITIAL_STATE__", "__PRELOADED_STATE__"]
	BalancedKey     string   `json:"balancedKey,omitempty"`    // e.g. `"protocolSection"`
	MaxBytes        int      `json:"maxBytes,omitempty"`
	MaxDepth        int      `json:"maxDepth,omitempty"`
	RootPath        string   `json:"rootPath,omitempty"`
	WrapRootArrayAs string   `json:"wrapRootArrayAs,omitempty"`
}

// XMLFeedSpec configures namespaced XML / RSS / Atom / JATS extraction (`maxItems <= 1000`).
type XMLFeedSpec struct {
	Mode                      string                  `json:"mode,omitempty"` // "items" (default) | "items_table" | "jats_article" | "tree"
	RequireAnyTags            []string                `json:"requireAnyTags,omitempty"`
	ItemTags                  []string                `json:"itemTags,omitempty"` // e.g. ["item", "entry"]
	MaxItems                  int                     `json:"maxItems,omitempty"`
	Namespaces                map[string]string       `json:"namespaces,omitempty"`
	ChannelTitleFallbackParam string                  `json:"channelTitleFallbackParam,omitempty"`
	FirstItemVars             map[string][]string     `json:"firstItemVars,omitempty"`
	Fields                    map[string]XMLFieldSpec `json:"fields,omitempty"`
	IntoField                 string                  `json:"intoField,omitempty"` // defaults to "items"
	// Tree configures `mode: tree` (PRIMITIVES-RFC P12): the document becomes a bounded JSON-like tree
	// (`@attr`, `#text`, repeated elements as arrays) that paths, collections and conditions read (xml_tree.go).
	Tree *XMLTreeSpec `json:"tree,omitempty"`
}

// XMLFieldSpec extracts tag text or attribute values (including `ns:tag` and `ns:tag@attr` or `tag[rel=alternate]@href`).
type XMLFieldSpec struct {
	Tags           []string `json:"tags"` // e.g. ["dc:creator", "author>name", "atom:link[rel=alternate]@href", "link@href", "link"]
	All            bool     `json:"all,omitempty"`
	Join           string   `json:"join,omitempty"`
	SplitColonPart *int     `json:"splitColonPart,omitempty"`
	SliceMax       int      `json:"sliceMax,omitempty"`
	StripTags      *bool    `json:"stripTags,omitempty"`
	Default        string   `json:"default,omitempty"`
}

// DelimitedSpec configures the bounded RFC 4180 CSV / TSV reader (`maxBytes <= 2 MiB`, `maxRows <= 2000`).
//
// PRIMITIVES-RFC P11 adds header projection and row selection (line_readers.go): header key normalization and
// required headers, comment lines, skipped descriptor rows, a strict field-count mode, a per-row `where` filter
// counted over the whole bounded input, and Range-cut partial last line handling.
type DelimitedSpec struct {
	Sep       string   `json:"sep,omitempty"`    // "," (default) or "\t" or ";" or "|"
	Header    *bool    `json:"header,omitempty"` // defaults to true
	Columns   []string `json:"columns,omitempty"`
	MaxRows   int      `json:"maxRows,omitempty"`
	MaxBytes  int      `json:"maxBytes,omitempty"`
	IntoField string   `json:"intoField,omitempty"` // defaults to "rows"

	// P11 options (line_readers.go):
	HeaderCase          string         `json:"headerCase,omitempty"`          // "" (as written, trimmed) | "lower"
	RequireHeaders      []string       `json:"requireHeaders,omitempty"`      // every name must be a header key
	RequireAnyHeaders   []string       `json:"requireAnyHeaders,omitempty"`   // at least one name must be a header key
	MinColumns          int            `json:"minColumns,omitempty"`          // the header row needs at least this many fields
	MinNonEmptyCells    int            `json:"minNonEmptyCells,omitempty"`    // skip data rows with fewer than this many non-empty trimmed cells (default 1)
	Comment             string         `json:"comment,omitempty"`             // one character; lines starting with it are skipped
	SkipRows            int            `json:"skipRows,omitempty"`            // data rows dropped right after the header
	StrictQuotes        bool           `json:"strictQuotes,omitempty"`        // a malformed quote ends the read (default: lazy quotes)
	DisableQuotes       bool           `json:"disableQuotes,omitempty"`       // split raw physical lines by sep without RFC 4180 quote parsing (TSV datasets with literal quotes)
	FixedFields         bool           `json:"fixedFields,omitempty"`         // a row whose field count differs from the first record ends the read
	SkipShortRows       bool           `json:"skipShortRows,omitempty"`       // skip data rows with fewer fields than the header row
	NullValues          []string       `json:"nullValues,omitempty"`          // sentinel cell tokens (e.g. `\N`, `NA`) normalized to "" after blank-row detection
	HeaderFirstCell     []string       `json:"headerFirstCell,omitempty"`     // scan preamble rows until cell 0 (trimmed, trailing ':' stripped) matches an entry case-insensitively
	PreambleField       string         `json:"preambleField,omitempty"`       // write preceding preamble rows into rootObj[preambleField] as lower(key) -> []string(row[1:])
	HeaderFallbackKeys  []string       `json:"headerFallbackKeys,omitempty"`  // fallback preamble keys supplying col 1..N names when the matched header row's col 1..N are blank
	Where               *ConditionSpec `json:"where,omitempty"`               // row filter (fields only): failing rows are neither kept nor counted
	DropPartialLastLine bool           `json:"dropPartialLastLine,omitempty"` // drop an unterminated last line (Range-cut bodies)
}

// TextSourceSpec configures plain-text / frontmatter / code-by-path twins.
type TextSourceSpec struct {
	Mode              string `json:"mode,omitempty"` // "plain" (default) | "yaml_frontmatter_card" | "code_or_markdown_by_path" | "lines" | "keyValue"
	PathParam         string `json:"pathParam,omitempty"`
	RejectHTMLSoft404 *bool  `json:"rejectHtmlSoft404,omitempty"`
	// BlankLineBeforeFences inserts a blank line before a fenced code block that directly follows a non-blank line
	// in Markdown bodies (plain mode, yaml_frontmatter_card, and Markdown paths of code_or_markdown_by_path). The
	// fail-closed sanitizer trusts a fence only after a blank line, so without this a CommonMark-valid fence that
	// interrupts a paragraph is escaped as text. Opt-in; code bodies are never changed.
	BlankLineBeforeFences bool `json:"blankLineBeforeFences,omitempty"`

	// Lines configures `mode: lines` and `mode: keyValue` (PRIMITIVES-RFC P11, line_readers.go).
	Lines *LineReaderSpec `json:"lines,omitempty"`
}

// ── Stage 2: Guards, Scalar Ops, Formatters & Bounded Collection Ops ────────────────────────────

// GuardSpec configures pre-parse and post-parse validation guards.
type GuardSpec struct {
	// Never marks a route that never emits (`guard: { never: true }`, never_guard.go): Execute returns (nil, false)
	// before reading the body, so the page falls through to the next route or extractor. It excludes every other
	// guard key, and the spec it sits in cannot have variants or a fallback (ValidateNeverGuard).
	Never bool `json:"never,omitempty"`

	// 64 KiB ASCII-lowercase probe substring prefilter (at least one needle must appear if non-empty).
	RequireAnyProbe []string `json:"requireAnyProbe,omitempty"`
	// PRIMITIVES-RFC P11: the same 64 KiB ASCII-lowercase probe, rejecting when any needle appears (e.g. an HTML
	// shell or WAF page served where a plain-text file is expected).
	RejectAnyProbe []string `json:"rejectAnyProbe,omitempty"`
	// RejectShellProbe (batch 45) rejects when any needle appears in the same 64 KiB probe and the probe carries no
	// rich-body marker (ProbeHasRichBody: ld+json, <h1, <article, <table, __next_data__, __nuxt). It is the conditional
	// empty client-rendered app-shell check (legacy `waveNegativeShellOpts.ExtraSPAShellMarkers`), unlike the
	// unconditional rejectAnyProbe: a page that carries the marker alongside real content still passes.
	RejectShellProbe []string `json:"rejectShellProbe,omitempty"`
	// RejectSmallPage (batch 46, small_page_guard.go) rejects a page under a size limit that carries an outage or empty
	// app-shell text, unless it also carries a listed content marker.
	RejectSmallPage []SmallPageRule `json:"rejectSmallPage,omitempty"`
	// RejectWAFProbe rejects common Cloudflare / Akamai / Incapsula bot-challenge and site-maintenance 64 KiB probes.
	RejectWAFProbe bool `json:"rejectWafProbe,omitempty"`
	// GateChallengePlatform exempts passive `challenge-platform` script embeds on >= 16 KiB content pages when RejectWAFProbe is set.
	GateChallengePlatform bool `json:"gateChallengePlatform,omitempty"`

	// Negative HTML shell guard (`#3`: 404/403/410/429/5xx/WAF/maintenance/login/empty-CSR + adapter-scoped genericTitles).
	RejectNegativeShell     bool     `json:"rejectNegativeShell,omitempty"`
	GenericTitles           []string `json:"genericTitles,omitempty"`
	ExtraNotFoundSubstrings []string `json:"extraNotFoundSubstrings,omitempty"`
	PathExemptions          []string `json:"pathExemptions,omitempty"`
	// AllowMountShell keeps pages whose body is only an empty app mount (`<div id="root"></div>`): their card comes from
	// the head. RequireVars must then name the vars that prove there is content.
	AllowMountShell bool `json:"allowMountShell,omitempty"`

	// Negative JSON error-envelope guard (`status >= 400`, `success == false`, `{ error, errors, fault }`).
	RejectJSONError        bool            `json:"rejectJsonError,omitempty"`
	RejectStrictJSONError  bool            `json:"rejectStrictJsonError,omitempty"`
	RejectIfFieldTruthy    string          `json:"rejectIfFieldTruthy,omitempty"`
	RejectIfAnyFieldTruthy []string        `json:"rejectIfAnyFieldTruthy,omitempty"`
	RequireFieldEquals     *PathEq         `json:"requireFieldEquals,omitempty"`
	RequireArrayItemField  *ArrayFieldGate `json:"requireArrayItemField,omitempty"`
	RequireFields          []string        `json:"requireFields,omitempty"`
	RequireAnyFields       []string        `json:"requireAnyFields,omitempty"`
	RequireVars            []string        `json:"requireVars,omitempty"`
	RequireBulletsOrVars   []string        `json:"requireBulletsOrVars,omitempty"`
	// FallbackUnlessVars (PRIMITIVES-RFC P27): after vars resolve, a blank listed var runs the spec's `fallback`
	// (checked before requireVars). It expresses "use this branch only when its computed title / rows exist",
	// which a shape condition on the raw root cannot. The spec must declare a fallback and each listed var.
	FallbackUnlessVars []string `json:"fallbackUnlessVars,omitempty"`

	// Structured post-parse conditions on the parsed root (PRIMITIVES-RFC P3). Vars are not resolved yet,
	// so `var` / `valueVar` are rejected by the compiler here.
	RejectWhen  []ConditionSpec `json:"rejectWhen,omitempty"`  // reject when any condition holds
	RequireWhen []ConditionSpec `json:"requireWhen,omitempty"` // reject unless every condition holds
}

// ArrayFieldGate requires `ArrayPath` to be an array and (if non-empty) its first element's `Field` to be truthy.
type ArrayFieldGate struct {
	ArrayPath string `json:"arrayPath"`
	Field     string `json:"field"`
}

// DynamicKeyPathSpec looks up `activeObj[Base][vars[KeyVar]][SubPath]`.
type DynamicKeyPathSpec struct {
	Base    string `json:"base"`
	KeyVar  string `json:"keyVar"`
	SubPath string `json:"subPath,omitempty"`
}

// SubFieldsJoinSpec joins subfields from objects inside an array.
type SubFieldsJoinSpec struct {
	Fields        []string `json:"fields"`
	Sep           string   `json:"sep"`
	FallbackField string   `json:"fallbackField,omitempty"`
}

// EachDedupe drops repeated per-element results produced by `VarSpec.Each`. Its presence enables
// dedupe; IgnoreCase compares the strings.ToLower forms. The first spelling seen wins.
type EachDedupe struct {
	IgnoreCase bool `json:"ignoreCase,omitempty"`
}

// NestedSubValuesSpec collects unique values across nested sub-arrays.
type NestedSubValuesSpec struct {
	ArrayPath     string   `json:"arrayPath"`
	SubArrayField string   `json:"subArrayField"`
	ValueField    string   `json:"valueField"`
	ExcludeValues []string `json:"excludeValues,omitempty"`
	Limit         int      `json:"limit,omitempty"`
	Join          string   `json:"join,omitempty"`
}

// FindLangSpec selects a localized string from an array of `{ lang, value }` objects.
type FindLangSpec struct {
	ArrayPath  string `json:"arrayPath"`
	LangField  string `json:"langField"`
	LangValue  string `json:"langValue"`
	ValueField string `json:"valueField"`
}

// PreferWhereSpec narrows an array value to the preferred matching element.
//
// Matches either `When` (a P3 ConditionSpec evaluated against each element) or `Path` == `Equals`.
// When no element matches, `FallbackEquals` (with `Path`) or `FallbackFirst` (element 0) supplies the fallback.
type PreferWhereSpec struct {
	Path           string         `json:"path,omitempty"`
	Equals         string         `json:"equals,omitempty"`
	When           *ConditionSpec `json:"when,omitempty"`
	FallbackEquals string         `json:"fallbackEquals,omitempty"`
	FallbackLast   bool           `json:"fallbackLast,omitempty"`
	FallbackFirst  bool           `json:"fallbackFirst,omitempty"`
}

// RegexExtractSpec runs a bounded RE2 linear regex capture on HTML or clean text.
type RegexExtractSpec struct {
	Source    string `json:"source,omitempty"` // "" (clean HTML <= 200KB) | "doc_text_and_img_alts" | P29 "probe" (raw first 64 KiB) | "raw" (raw body <= MaxHTMLBytes) | "markup" (the raw body without text, JSON-LD and links to other sites, see pageMarkup)
	Pattern   string `json:"pattern"`
	Group     int    `json:"group,omitempty"`
	Transform string `json:"transform,omitempty"` // "" | "upper" | "lower"
}

// VarSpec extracts and transforms a Stage 2 variable across ANY Stage 1 source.
type VarSpec struct {
	// Value selectors (work across JSON, Hydration, XML, CSV, and HTML Embedded/JSON-LD):
	Paths []string `json:"paths,omitempty"`
	// CaseInsensitive (PRIMITIVES-RFC P15) retries `paths` and `lenOf` with case-insensitive object keys
	// (GetByDotPathFold) after every path missed with exact keys.
	CaseInsensitive bool `json:"caseInsensitive,omitempty"`
	// PathTypes (PRIMITIVES-RFC P30) keeps a `paths` hit only when its raw JSON type is listed (string,
	// number, bool, array, object); any other hit is skipped as if the path missed. On `lenOf` it blanks the
	// count unless the value's type is listed. It needs `paths` or `lenOf`.
	PathTypes              []string             `json:"pathTypes,omitempty"`
	LenOf                  string               `json:"lenOf,omitempty"` // P2: element count of an array / key count of an object at this path
	CoalesceVars           []string             `json:"coalesceVars,omitempty"`
	Literal                string               `json:"literal,omitempty"`
	QueryParams            []string             `json:"queryParams,omitempty"`
	URLPathSegment         *int                 `json:"urlPathSegment,omitempty"`
	FirstMatchingObjectKey []string             `json:"firstMatchingObjectKey,omitempty"`
	DynamicKeyPath         *DynamicKeyPathSpec  `json:"dynamicKeyPath,omitempty"`
	NestedSubValues        *NestedSubValuesSpec `json:"nestedSubValues,omitempty"`
	TocHeading             string               `json:"tocHeading,omitempty"`
	FindInArrayLang        *FindLangSpec        `json:"findInArrayLang,omitempty"`
	PreferWhere            *PreferWhereSpec     `json:"preferWhere,omitempty"`
	FirstNonMatchingKey    string               `json:"firstNonMatchingKey,omitempty"`

	// HTML DOM / Meta / JSON-LD selectors (when Source.Kind == "html"):
	EmbeddedPaths    []string        `json:"embeddedPaths,omitempty"`
	JSONLdPaths      []string        `json:"jsonLdPaths,omitempty"`
	AllMetaKey       string          `json:"allMetaKey,omitempty"`
	MetaKeys         []string        `json:"metaKeys,omitempty"`
	StripRegexSuffix string          `json:"stripRegexSuffix,omitempty"`
	CSSText          []string        `json:"cssText,omitempty"`
	CSSAttr          *CSSAttrSpec    `json:"cssAttr,omitempty"`
	CSSAllText       *CSSAllTextSpec `json:"cssAllText,omitempty"`
	CSSHTMLToMd      []string        `json:"cssHtmlToMd,omitempty"`
	// CSSHTMLToMdExclude drops descendants matching any of these selectors from the cssHtmlToMd container before the
	// Markdown conversion (in-page navigation, share bars, "Jump To" menus inside <main>).
	CSSHTMLToMdExclude []string `json:"cssHtmlToMdExclude,omitempty"`
	// CSSHTMLToMdNoImages (PRIMITIVES-RFC P29) converts the cssHtmlToMd container through
	// ExecuteOptions.HTMLToMarkdownNoImages: images dropped and the full scraped-Markdown sanitizer applied.
	CSSHTMLToMdNoImages bool `json:"cssHtmlToMdNoImages,omitempty"`
	// MainContentMd is the page's main content as Markdown without images. Prefer it to `cssHtmlToMd: [main, article,
	// body]`, whose body fallback keeps the menus of a page that has neither <main> nor <article>.
	MainContentMd bool              `json:"mainContentMd,omitempty"`
	RegexExtract  *RegexExtractSpec `json:"regexExtract,omitempty"`

	// Template / Conditional composition:
	Template         string   `json:"template,omitempty"`
	SafeMarkdownTpl  bool     `json:"safeMarkdownTpl,omitempty"` // force safe Markdown template escaping
	WhenVars         []string `json:"whenVars,omitempty"`
	WhenAnyVars      []string `json:"whenAnyVars,omitempty"`
	FallbackVar      string   `json:"fallbackVar,omitempty"`
	FallbackTemplate string   `json:"fallbackTemplate,omitempty"`
	Default          string   `json:"default,omitempty"`

	// Array projection & scalar extraction options:
	SubField         string             `json:"subField,omitempty"`
	SubFieldsJoin    *SubFieldsJoinSpec `json:"subFieldsJoin,omitempty"`
	ItemWrap         string             `json:"itemWrap,omitempty"`
	Join             string             `json:"join,omitempty"`
	Limit            int                `json:"limit,omitempty"`
	DefaultArrayJoin string             `json:"defaultArrayJoin,omitempty"` // e.g. ", " for HTML DOM arrays
	DomObjectScalar  bool               `json:"domObjectScalar,omitempty"`  // extract m["name"] / m["value"] on object elements

	// Path-level match filters:
	ExcludeEquals string `json:"excludeEquals,omitempty"`
	EqualsVar     string `json:"equalsVar,omitempty"`

	// Format & boolean mapping shortcuts (100% compatible with v1 + v2):
	Format            string `json:"format,omitempty"`
	CurrencyVar       string `json:"currencyVar,omitempty"`
	TrueValue         string `json:"trueValue,omitempty"`
	FalseValue        string `json:"falseValue,omitempty"`
	StripFrontmatter  bool   `json:"stripFrontmatter,omitempty"`
	StripPrefix       string `json:"stripPrefix,omitempty"`
	StripSuffix       string `json:"stripSuffix,omitempty"`
	StripIgnoreCase   bool   `json:"stripIgnoreCase,omitempty"`
	ReplaceFrom       string `json:"replaceFrom,omitempty"`
	ReplaceTo         string `json:"replaceTo,omitempty"`
	HasReplace        bool   `json:"hasReplace,omitempty"`
	Trim              bool   `json:"trim,omitempty"`
	Upper             bool   `json:"upper,omitempty"`
	Lower             bool   `json:"lower,omitempty"`
	RequireHTTPS      bool   `json:"requireHttps,omitempty"`
	RequireHTTPPrefix bool   `json:"requireHttpPrefix,omitempty"`
	MinLen            int    `json:"minLen,omitempty"`
	SliceMax          int    `json:"sliceMax,omitempty"` // UTF-16 code unit safe truncation (v1 parity)

	// Chained Stage 2 pipeline steps (`<= 16` steps, `<= 64 KiB` scalar cap):
	Steps []StepSpec `json:"steps,omitempty"`

	// Per-element mapping (P4). When set, the value selected by `paths` / `embeddedPaths` /
	// `jsonLdPaths` is treated as a list (a lone value is a one-element list) and `Each` is
	// evaluated once per element with that element as the active object. Empty results are
	// dropped, then `Dedupe`, `Limit`, `ItemWrap` and `Join` apply. ValidateEachSpec (each.go)
	// holds the compile-time rules and bounds.
	Each   *VarSpec    `json:"each,omitempty"`
	Dedupe *EachDedupe `json:"dedupe,omitempty"`
	// EachEntries (DSL v2 batch 35) iterates sorted key/value entries of a selected object map (`{"_key": k, "_value": v}`)
	// instead of treating the object as a single-element list. Requires `Each`.
	EachEntries bool `json:"eachEntries,omitempty"`
	// EachVars (PRIMITIVES-RFC P28) declares element-local vars for `Each`: inside one element, a name resolves
	// to its EachVars entry (evaluated lazily against the element, memoized per element) before the element's own
	// keys and the outer vars. At most MaxEachVars entries; an entry cannot itself use `each`, `eachVars` or
	// `collectLinks`. A reference cycle resolves to "" (ValidateEachSpec rejects cycles at compile time).
	EachVars map[string]VarSpec `json:"eachVars,omitempty"`
	// RegexSplit (PRIMITIVES-RFC P33) splits an expanded template on an RE2 separator into at most `limit` parts
	// (the last part keeps the rest, as Go's regexp.Split does). The parts are the element list of `each`, which
	// it requires. See regex_split.go.
	RegexSplit *RegexSplitSpec `json:"regexSplit,omitempty"`

	// Marks variable output as pre-composed Markdown (e.g. html_to_md, cssHtmlToMd, inline code wrap).
	MarkdownFormatted bool `json:"markdownFormatted,omitempty"`

	// CollectLinks emits the hyperlinks found while converting this var's HTML to Markdown (`format: html_to_md`
	// or an `htmlToMd` step) into doc.Links, using the same HTML extractor as the legacy Go formatters. Links pass
	// the emitter's link gate (absolute https only, no whitespace, deduped, capped at MaxEmittedLinks) and come
	// before linksVars / linkTemplates. Top-level vars only.
	CollectLinks bool `json:"collectLinks,omitempty"`
}

// StepSpec represents one composable Stage 2 transformation step (`max 16` per pipeline).
type StepSpec struct {
	// Op is one of:
	//   "parseJson", "path", "resolveUrl",
	//   "split", "join", "replaceLiteral", "trimPrefix", "trimSuffix", "stripFrontmatter",
	//   "truncate", "case", "slugToTitle", "urlSlugTitle", "trim", "stripTags", "stripLeadingH1", "demoteH1", "htmlToMd",
	//   "coalesce", "lookup", "when", "boolMap",
	//   "formatDate", "formatCurrency", "formatNumber", "formatBytes", "formatDuration", "formatUnit",
	//   "count", "sum",
	//   "regex", "math", "joinNonEmpty", "urlEncode", "urlDecode" (PRIMITIVES-RFC P2, ops_scalar.go),
	//   "checkDigit" (PRIMITIVES-RFC P8, ops_scalar.go),
	//   "sanitizeUntrusted" (PRIMITIVES-RFC P17, ops_scalar.go),
	//   "toInt" (PRIMITIVES-RFC P34, int_coerce.go),
	//   "max", "min" (PRIMITIVES-RFC P9 list aggregation, aggregate.go),
	//   "treeText" (bounded rich-text AST text flattener, ops_scalar.go)
	Op string `json:"op"`

	// Path / parseJson / treeText / urlQuery options:
	Path        string `json:"path,omitempty"`
	Key         string `json:"key,omitempty"`      // urlQuery: query parameter key for mode "get"
	IfAbsent    bool   `json:"ifAbsent,omitempty"` // urlQuery: set map entries only when absent on the URL
	MaxBytes    int    `json:"maxBytes,omitempty"`
	MaxDepth    int    `json:"maxDepth,omitempty"`
	TextKey     string `json:"textKey,omitempty"`     // treeText: leaf string key (default "text")
	ChildrenKey string `json:"childrenKey,omitempty"` // treeText: child array key (default "content")

	// Text op options (zero-regex):
	Sep        string `json:"sep,omitempty"`
	Index      *int   `json:"index,omitempty"` // optional part index after split (supports negative from end)
	Limit      int    `json:"limit,omitempty"`
	From       string `json:"from,omitempty"`
	To         string `json:"to,omitempty"`
	Prefix     string `json:"prefix,omitempty"`
	Suffix     string `json:"suffix,omitempty"`
	IgnoreCase bool   `json:"ignoreCase,omitempty"`
	MaxChars   int    `json:"maxChars,omitempty"`
	Ellipsis   string `json:"ellipsis,omitempty"`
	CaseMode   string `json:"case,omitempty"` // "lower" | "upper" | "title"

	// Coalesce / Lookup / BoolMap / When options:
	Values []string `json:"values,omitempty"` // literal or `{var}` templates for coalesce / `in`
	// ValuesVar (rejectNegativeTitle / cleanCompositeTitle) names a var whose newline-separated lines are appended
	// to `values`, so several title candidates can share one generic-title list instead of repeating it.
	ValuesVar  string            `json:"valuesVar,omitempty"`
	Map        map[string]string `json:"map,omitempty"` // <= 256 entries for lookup
	Default    string            `json:"default,omitempty"`
	TrueValue  string            `json:"trueValue,omitempty"`
	FalseValue string            `json:"falseValue,omitempty"`
	When       *ConditionSpec    `json:"when,omitempty"`
	Then       string            `json:"then,omitempty"`
	Else       string            `json:"else,omitempty"`

	// PRIMITIVES-RFC P2 scalar ops (regex, math, joinNonEmpty, urlEncode/urlDecode); see ops_scalar.go.
	Pattern string `json:"pattern,omitempty"` // regex: RE2, <= MaxRegexPatternBytes
	Mode    string `json:"mode,omitempty"`    // regex: match|capture|replace; urlEncode/urlDecode: query|path; toInt: strict|truncate
	Group   int    `json:"group,omitempty"`   // regex capture group (0 = whole match)
	// PRIMITIVES-RFC P14 regex `mode: findAll`: Dedupe drops repeated matches (after `case`), MaxMatches caps
	// the raw matches scanned (default and max MaxRegexReplacements); `limit` caps the matches kept.
	Dedupe     bool     `json:"dedupe,omitempty"`
	MaxMatches int      `json:"maxMatches,omitempty"`
	Fn         string   `json:"fn,omitempty"`       // math: max|min|add|sub|mul|div|round|abs
	Args       []string `json:"args,omitempty"`     // math operands: templates, or "." for the current value
	Decimals   *int     `json:"decimals,omitempty"` // math: fixed output decimals 0..6

	// PRIMITIVES-RFC P8 checkDigit (ops_scalar.go).
	Scheme    string `json:"scheme,omitempty"`    // gtin | isbn10 | isbn13 | issn | luhn
	Normalize string `json:"normalize,omitempty"` // gtin14: left-pad a valid GTIN to 14 digits

	// Typed formatter options:
	Date     *DateFormatSpec     `json:"date,omitempty"`
	Currency *CurrencyFormatSpec `json:"currency,omitempty"`
	Number   *NumberFormatSpec   `json:"number,omitempty"`
	Bytes    *BytesFormatSpec    `json:"bytes,omitempty"`
	Duration *DurationFormatSpec `json:"duration,omitempty"`
	Unit     *UnitFormatSpec     `json:"unit,omitempty"`

	// PRIMITIVES-RFC P29: `htmlToMd` with NoImages converts through ExecuteOptions.HTMLToMarkdownNoImages (images
	// dropped, as the legacy plain-text job formatters do). `plainField` runs SanitizerHooks.SanitizePlainField with
	// MaxChars (1..MaxPlainFieldChars) as the cap.
	NoImages              bool `json:"noImages,omitempty"`
	PublicHTTPSImagesOnly bool `json:"publicHttpsImagesOnly,omitempty"`

	// PRIMITIVES-RFC P9 list aggregation (aggregate.go): the order `max` / `min` use,
	// "str" (default) | "num" | "date" | "version" | "semverCore". Rejected on every other op.
	Type string `json:"type,omitempty"`
}

// ConditionSpec defines a typed comparison predicate for `when`, `filter`, guards and variants (PRIMITIVES-RFC P3).
//
// A leaf compares one target against `value` / `values` / `num` / `valueVar`. A group sets `all` and/or `any`
// (and no `op`): every `all` child must hold and, when `any` is set, at least one `any` child. `not` negates
// either form. Groups nest at most MaxConditionDepth deep with at most MaxConditionLeaves leaves.
type ConditionSpec struct {
	Field      string   `json:"field,omitempty"`    // dot-path on item/object; empty tests current value
	Fields     []string `json:"fields,omitempty"`   // multi-field OR shorthand (1..16 non-empty dot-paths; mutually exclusive with field/var)
	Var        string   `json:"var,omitempty"`      // variable name to test instead of current value
	Op         string   `json:"op,omitempty"`       // see ValidConditionOp
	Value      string   `json:"value,omitempty"`    // literal right-hand side (RE2 pattern for `matches`)
	ValueVar   string   `json:"valueVar,omitempty"` // right-hand side read from a variable instead of `value`
	Values     []string `json:"values,omitempty"`
	Num        *float64 `json:"num,omitempty"`
	IgnoreCase bool     `json:"ignoreCase,omitempty"`
	Not        bool     `json:"not,omitempty"`
	// CaseInsensitive (PRIMITIVES-RFC P19) retries a `field` lookup with case-insensitive object keys
	// (GetByDotPathFold) when the exact path misses. It needs `field`.
	CaseInsensitive bool `json:"caseInsensitive,omitempty"`
	// FieldTypes (PRIMITIVES-RFC P3, reusing the P30 type names) makes a `field` leaf hold only when the raw
	// JSON value at `field` is one of the listed types (string, number, bool, array, object); any other value,
	// including a missing one, fails the leaf before `op` runs. `not` still negates the whole leaf. It needs `field`.
	FieldTypes []string `json:"fieldTypes,omitempty"`

	All []ConditionSpec `json:"all,omitempty"`
	Any []ConditionSpec `json:"any,omitempty"`
}

// DateFormatSpec configures deterministic locale-independent date formatting (`#2`).
type DateFormatSpec struct {
	InputLayouts []string `json:"inputLayouts,omitempty"` // optional explicit Go or YYYY-MM-DD layouts
	Output       string   `json:"output,omitempty"`       // "isoDate" (default: 2006-01-02) | "isoDateTime" | "humanDate" (Jan 2, 2006) | "monthYear" (Jan 2006) | custom Go layout
	EpochUnit    string   `json:"epochUnit,omitempty"`    // "" (auto) | "s" | "ms"
	OnInvalid    string   `json:"onInvalid,omitempty"`    // "keep" | "empty" (default "empty")
	// Layouts (DSL v2 batch 16, date_layouts.go) is an ordered list of DateLayoutTable names. With it, only these
	// layouts are tried, in order; it excludes InputLayouts and EpochUnit. At most MaxDateLayouts entries.
	Layouts []string `json:"layouts,omitempty"`
	// Min / Max (DSL v2 batch 16) are inclusive UTC bounds (YYYY-MM-DD or YYYY-MM-DDTHH:MM:SSZ), compared in whole seconds.
	// A date outside them is invalid (OnInvalid applies).
	Min string `json:"min,omitempty"`
	Max string `json:"max,omitempty"`
}

// CurrencyFormatSpec configures deterministic currency formatting (`#5`).
type CurrencyFormatSpec struct {
	Currency     string  `json:"currency,omitempty"`     // literal ISO-4217 code or symbol (e.g. "USD", "$")
	CurrencyPath string  `json:"currencyPath,omitempty"` // dot-path on active object
	CurrencyVar  string  `json:"currencyVar,omitempty"`  // variable name holding currency code
	Scale        float64 `json:"scale,omitempty"`        // e.g. 0.01 for minor units / cents
	Decimals     *int    `json:"decimals,omitempty"`     // defaults to 2 (0 for JPY/KRW when omitted)
	Style        string  `json:"style,omitempty"`        // "symbol" (default: $1,299.00) | "iso" (1,299.00 USD) | "compact" ($1.25M) | "free_or_iso"
	ThousandsSep *string `json:"thousandsSep,omitempty"` // defaults to ","
	OnInvalid    string  `json:"onInvalid,omitempty"`    // "keep" | "empty"
}

// NumberFormatSpec configures deterministic numeric formatting (`#11`).
type NumberFormatSpec struct {
	Decimals     *int    `json:"decimals,omitempty"`
	ThousandsSep string  `json:"thousandsSep,omitempty"` // e.g. ","
	Scale        float64 `json:"scale,omitempty"`        // multiplier (0 means 1.0)
	Prefix       string  `json:"prefix,omitempty"`
	Suffix       string  `json:"suffix,omitempty"`
	Compact      bool    `json:"compact,omitempty"`   // K / M / B suffix
	OnInvalid    string  `json:"onInvalid,omitempty"` // "keep" | "empty"
}

// BytesFormatSpec configures byte-size formatting (`#16`).
type BytesFormatSpec struct {
	Base      int    `json:"base,omitempty"`      // 1024 (`KiB`/`MiB`/`GiB`, default) | 1000 (`KB`/`MB`/`GB`)
	Style     string `json:"style,omitempty"`     // "" | "iec" (KiB/MiB) | "si" (KB/MB base 1000) | "legacy_kb_mb" (v1 bytes_human parity)
	Decimals  *int   `json:"decimals,omitempty"`  // defaults to 1 (0 for B)
	OnInvalid string `json:"onInvalid,omitempty"` // "keep" | "empty" | "dash"
}

// DurationFormatSpec configures duration formatting (`#16`).
type DurationFormatSpec struct {
	InputUnit string `json:"inputUnit,omitempty"` // "s" (default) | "ms" | "m" | "iso"
	Style     string `json:"style,omitempty"`     // "human" (default: "1h 2m 3s") | "clock" ("1:02:03" / "02:03")
	OnInvalid string `json:"onInvalid,omitempty"` // "keep" | "empty"
}

// UnitFormatSpec formats a numeric scalar with a physical/measurement unit (`#16`).
type UnitFormatSpec struct {
	Unit      string  `json:"unit,omitempty"`
	UnitPath  string  `json:"unitPath,omitempty"`
	UnitVar   string  `json:"unitVar,omitempty"`
	Decimals  *int    `json:"decimals,omitempty"`
	Scale     float64 `json:"scale,omitempty"`
	Thousands string  `json:"thousandsSep,omitempty"`
	Sep       *string `json:"sep,omitempty"` // defaults to " "
	OnInvalid string  `json:"onInvalid,omitempty"`
}

// ── Stage 2: Collection / Array Operators (`maxItems <= 2000`) ──────────────────────────────────

// ObjectEntriesSpec iterates sorted keys of the first non-empty object map at `Paths` (`<= MaxCollectionItems`),
// cloning each `map[string]any` entry with `KeyField` set to its map key.
type ObjectEntriesSpec struct {
	Paths    []string `json:"paths"`
	KeyField string   `json:"keyField,omitempty"` // defaults to "key"
	// ValueField (PRIMITIVES-RFC P24) also turns scalar entries (string, number, bool) into rows
	// `{<keyField>: key, <valueField>: value}`, e.g. the string map a `dlKv` reader yields. Without it scalar
	// entries are skipped. See ValidateObjectEntries.
	ValueField string `json:"valueField,omitempty"`
}

// CollectionPipelineSpec transforms a source array into a filtered/deduped/sorted/sliced collection or aggregate.
//
// P6 collection sources (PRIMITIVES-RFC) compose in a fixed order:
// source (`arrayPath` | `arrayPaths` [+ `asArray`] | `objectEntries` | `parallelArrays`) -> `unnest` -> `concat`
// -> `filter` -> `dedupeBy` -> `sort` -> `limit`. Every stage keeps `MaxCollectionItems`.
type CollectionPipelineSpec struct {
	ArrayPath string `json:"arrayPath,omitempty"`
	// ArrayPaths tries each dot-path in order; the first one that yields at least one object row wins
	// (`<= MaxCollectionArrayPaths`). A path may name an earlier collection.
	ArrayPaths []string `json:"arrayPaths,omitempty"`
	// AsArray turns a non-empty object found at `arrayPath`/`arrayPaths` into a single row.
	AsArray bool `json:"asArray,omitempty"`
	// ScalarRows (PRIMITIVES-RFC P9) turns string, number and bool elements of the source array, or a lone
	// scalar at the path, into rows `{"_value": el}` (the P4 `each` scalar key), so string lists such as
	// version arrays can be filtered, sorted and limited. Object elements stay rows; null and nested
	// arrays are skipped. When SplitSep is also set (`1..MaxScalarSplitSepBytes`), a string scalar at the path
	// is split on SplitSep into non-blank `{"_value": part}` rows (up to MaxCollectionItems).
	ScalarRows bool   `json:"scalarRows,omitempty"`
	SplitSep   string `json:"splitSep,omitempty"`
	// TupleRows projects 2D positional tuple rows (`[[v0, v1, ...], ...]`) or an embedded positional `tupleField`
	// array on object rows into keyed row maps (positional `col0`/`col1`, first-row header matrix, or `columnsPath`).
	TupleRows *TupleRowsSpec `json:"tupleRows,omitempty"`
	// CaseInsensitive (PRIMITIVES-RFC P15) retries every `arrayPath` / `arrayPaths` candidate with
	// case-insensitive object keys (GetByDotPathFold) after all of them missed with exact keys.
	CaseInsensitive bool `json:"caseInsensitive,omitempty"`
	// Unnest flattens `parent[].child[]` into child rows that carry selected parent fields
	// (`<= MaxUnnestStages` stages, depth 1 per stage).
	Unnest []UnnestSpec `json:"unnest,omitempty"`
	// Concat appends the rows of other (acyclic, compile-time checked) collections after the source rows.
	Concat         []string            `json:"concat,omitempty"`
	ObjectEntries  *ObjectEntriesSpec  `json:"objectEntries,omitempty"`
	ParallelArrays *ParallelArraysSpec `json:"parallelArrays,omitempty"`
	// FindArray (PRIMITIVES-RFC P22) searches the JSON tree for the first array whose objects carry one of
	// `itemKeys` (find_array.go). It is a source like `arrayPath`, so the later stages apply to its rows.
	FindArray *FindArraySpec `json:"findArray,omitempty"`
	// TreeWalk flattens a bounded recursive JSON object hierarchy into rows annotated with `_key`, `_path`, and `_depth`.
	TreeWalk  *TreeWalkSpec       `json:"treeWalk,omitempty"`
	Join      *CollectionJoinSpec `json:"join,omitempty"`
	StopWhere *ConditionSpec      `json:"stopWhere,omitempty"` // stop before the first row matching this condition (evaluated right before filter)
	Filter    *FilterSpec         `json:"filter,omitempty"`
	DedupeBy  *DedupeSpec         `json:"dedupeBy,omitempty"`
	Sort      []SortKeySpec       `json:"sort,omitempty"`
	Reverse   bool                `json:"reverse,omitempty"`
	PinFirst  *PinFirstSpec       `json:"pinFirst,omitempty"`
	Limit     int                 `json:"limit,omitempty"`
	KeepLast  bool                `json:"keepLast,omitempty"` // keep the last `limit` rows in original order instead of the first `limit`
}

// PinFirstSpec moves or places a selected row at index 0 of a collection (after sort and reverse, before limit).
// Either When (moves the first matching row in-place to index 0) or FromCollection + KeyField (places row 0 of
// FromCollection at index 0 and skips rows in the current collection with the same trimmed KeyField) is required.
type PinFirstSpec struct {
	When           *ConditionSpec `json:"when,omitempty"`
	FromCollection string         `json:"fromCollection,omitempty"`
	KeyField       string         `json:"keyField,omitempty"`
}

// TupleRowsSpec configures positional tuple / 2D matrix row projection on an `arrayPath`/`arrayPaths` collection.
type TupleRowsSpec struct {
	HeaderFromFirstRow    bool   `json:"headerFromFirstRow,omitempty"`
	ColumnsPath           string `json:"columnsPath,omitempty"`
	EmptyHeaderFallback   string `json:"emptyHeaderFallback,omitempty"`
	DefaultFirstHeader    string `json:"defaultFirstHeader,omitempty"`
	DefaultHeaderFallback string `json:"defaultHeaderFallback,omitempty"`
	MaxCols               int    `json:"maxCols,omitempty"`
	HeaderMaxChars        int    `json:"headerMaxChars,omitempty"`
	TupleField            string `json:"tupleField,omitempty"`
	IntoField             string `json:"intoField,omitempty"`
	MinLength             int    `json:"minLength,omitempty"`
}

// UnnestSpec is one P6 `unnest` stage: every row's `ChildPath` value becomes child rows.
//
//   - An array yields one row per object element.
//   - An object yields one row, unless `KeyField` is set: then it is read as a map of arrays or of objects
//     (`{"2024-01": [...], ...}`, `{"dark-mode": {...}, ...}`), walked in sorted key order, and each child row gets
//     the map key in `KeyField`.
//
// Each child row is a shallow copy of the child object plus `ParentFields` (output key -> parent dot-path),
// which are written last and therefore win over same-named child keys. With `KeepParent`, a parent row that
// yields zero child rows is kept as a shallow copy of itself (plus `ParentFields`) instead of being dropped.
type UnnestSpec struct {
	ChildPath     string            `json:"childPath"`
	ParentFields  map[string]string `json:"parentFields,omitempty"`
	KeyField      string            `json:"keyField,omitempty"`
	KeepParent    bool              `json:"keepParent,omitempty"`
	IncludeParent bool              `json:"includeParent,omitempty"` // emit parent (without childPath) immediately before its unnested children
	ScalarRows    bool              `json:"scalarRows,omitempty"`    // a string, number or bool child becomes {"_value": child}, as in a collection's scalarRows
}

// FilterSpec filters array elements in O(n) bounded time (`#13`).
type FilterSpec struct {
	// Composable v2 predicates (all conditions must hold when All is set; at least one when Any is set):
	All []ConditionSpec `json:"all,omitempty"`
	Any []ConditionSpec `json:"any,omitempty"`

	// Direct v1-compatible field filters:
	RequireField         string                   `json:"requireField,omitempty"`
	ExcludeFieldPrefix   *FieldPrefixFilterSpec   `json:"excludeFieldPrefix,omitempty"`
	ExcludeFieldSuffixes *FieldSuffixesFilterSpec `json:"excludeFieldSuffixes,omitempty"`
	TagFilterParam       *TagFilterParamSpec      `json:"tagFilterParam,omitempty"`
}

// FieldPrefixFilterSpec excludes items whose Field starts with Prefix.
type FieldPrefixFilterSpec struct {
	Field  string `json:"field"`
	Prefix string `json:"prefix"`
}

// FieldSuffixesFilterSpec excludes items whose Field is empty or ends with any suffix in Suffixes.
type FieldSuffixesFilterSpec struct {
	Field    string   `json:"field"`
	Suffixes []string `json:"suffixes"`
}

// TagFilterParamSpec narrows items when a query/path parameter is present and matches an entry in TagsField.
type TagFilterParamSpec struct {
	Param        string `json:"param"`
	SkipIfEquals string `json:"skipIfEquals,omitempty"`
	TagsField    string `json:"tagsField"`
}

// DedupeSpec deduplicates and merges array items by key (`#7`).
type DedupeSpec struct {
	KeyPaths          []string `json:"keyPaths"`
	MergeTextPaths    []string `json:"mergeTextPaths,omitempty"`
	MergeTargetField  string   `json:"mergeTargetField,omitempty"`
	MergeSep          string   `json:"mergeSep,omitempty"`
	MergeLimit        int      `json:"mergeLimit,omitempty"`
	OrBoolPaths       []string `json:"orBoolPaths,omitempty"`
	OrBoolTargetField string   `json:"orBoolTargetField,omitempty"`
}

// SortKeySpec defines a deterministic sort key (`#19`, extended in DSL v2 batch 26).
type SortKeySpec struct {
	Field         string         `json:"field,omitempty"`
	Paths         []string       `json:"paths,omitempty"`         // fallback dot-paths (first non-empty scalar wins, <= MaxSortKeyPaths)
	When          *ConditionSpec `json:"when,omitempty"`          // boolean condition sort key; mutually exclusive with field/paths/type/order/pattern/plainMaxChars
	Dir           string         `json:"dir,omitempty"`           // "asc" (default) | "desc"
	Type          string         `json:"type,omitempty"`          // "str" (default) | "num" | "date" | "bool" | "version" | "semverCore"
	Order         []string       `json:"order,omitempty"`         // explicit case-insensitive rank list (1..MaxSortOrderValues); unmatched sort last in asc, first in desc
	Pattern       string         `json:"pattern,omitempty"`       // optional RE2 guard; values whose trimmed text does not match sort as ""
	PlainMaxChars int            `json:"plainMaxChars,omitempty"` // optional P29 plainField pre-normalization (1..MaxPlainFieldChars) before pattern/order/version/semverCore/str comparison
}

// GroupBySpec partitions rows into ordered `###` groups (`#20`, `maxGroups <= 50`).
type GroupBySpec struct {
	Field           string `json:"field"`
	DefaultGroup    string `json:"defaultGroup,omitempty"`
	MaxGroups       int    `json:"maxGroups,omitempty"`
	HeadingTemplate string `json:"headingTemplate,omitempty"` // defaults to "{group} ({count})"
	CompactHeading  bool   `json:"compactHeading,omitempty"`
}

// ── Stage 3: Sanitized Document & Record Emitter ────────────────────────────────────────────────

// EmitSpec configures Stage 3 presentation blocks, records, links, and pagination.
type EmitSpec struct {
	TitleTemplate string `json:"titleTemplate,omitempty"`
	// HeadingTemplate (PRIMITIVES-RFC P16) is the text of the `# ` heading when it differs from the document
	// title. When it expands to a non-empty string it replaces the title in the H1 (escaped and sanitized like
	// the title); doc.Title is unchanged. `{_returned}` / `{_total}` work as in titleTemplate.
	// With `allowEmptyTitle`, a document whose title is empty still gets this heading (batch 49).
	HeadingTemplate       string `json:"headingTemplate,omitempty"`
	TitleWhenVar          string `json:"titleWhenVar,omitempty"`
	TitleFallbackTemplate string `json:"titleFallbackTemplate,omitempty"`
	AllowEmptyTitle       bool   `json:"allowEmptyTitle,omitempty"` // true for DOM HTML routes that omit title when body starts with H1

	DescriptionVar      string `json:"descriptionVar,omitempty"`
	DescriptionTemplate string `json:"descriptionTemplate,omitempty"`
	AuthorVar           string `json:"authorVar,omitempty"`
	AuthorTemplate      string `json:"authorTemplate,omitempty"`
	PublishedTimeVar    string `json:"publishedTimeVar,omitempty"`

	// TemplateMode selects subtle inline escaping parity ("safe_md" default vs "dom_bullet" for v1 DOM HTML routes).
	TemplateMode string `json:"templateMode,omitempty"`
	// BlockOrder selects block ordering ("standard" default: Title, MetaLine, Blockquote, Intro, Bullets, KVTable, Body, FooterItalic, Sections
	// vs "dom": Title/Blockquote, MetaItalic, Intro, Bullets, KVTable, Body, Sections, AppendCurrentMdDelta).
	BlockOrder string `json:"blockOrder,omitempty"`
	// BulletsAsBlocks separates bullet lines with a blank line ("\n\n") instead of "\n", for legacy formatters that
	// emitted each bullet as its own Markdown block.
	BulletsAsBlocks bool `json:"bulletsAsBlocks,omitempty"`

	MetaLine             []BulletSpec  `json:"metaLine,omitempty"`
	MetaLineItalic       bool          `json:"metaLineItalic,omitempty"`
	MetaItalicTemplate   string        `json:"metaItalicTemplate,omitempty"`
	MetaItalicWhenVar    string        `json:"metaItalicWhenVar,omitempty"`
	BlockquoteTemplate   string        `json:"blockquoteTemplate,omitempty"`
	BlockquoteWhenVar    string        `json:"blockquoteWhenVar,omitempty"`
	IntroVar             string        `json:"introVar,omitempty"`
	Bullets              []BulletSpec  `json:"bullets,omitempty"`
	ObjectLinksPath      string        `json:"objectLinksPath,omitempty"`
	KVTables             []KVTableSpec `json:"kvTables,omitempty"`
	BodyVar              string        `json:"bodyVar,omitempty"`
	BodyFallbackHeading  string        `json:"bodyFallbackHeading,omitempty"`
	FooterItalicTemplate string        `json:"footerItalicTemplate,omitempty"`
	FooterItalicWhenVar  string        `json:"footerItalicWhenVar,omitempty"`

	Sections             []SectionSpec             `json:"sections,omitempty"`
	AppendCurrentMdDelta *AppendCurrentMdDeltaSpec `json:"appendCurrentMdDelta,omitempty"`
	CodeByPath           *CodeByPathSpec           `json:"codeByPath,omitempty"`

	LinksVars     []string `json:"linksVars,omitempty"`
	LinkTemplates []string `json:"linkTemplates,omitempty"`
	// ReplaceLinks (batch 48, HTML routes) returns only the links this spec collects, instead of adding the page's
	// other links after them.
	ReplaceLinks bool `json:"replaceLinks,omitempty"`
	// PreserveBodyLinksFromVar names a cssHtmlToMd or mainContentMd var, or a coalesceVars var that picks one (batch 52),
	// or a `selectAll` whose fields use cssHtmlToMd (batch 53).
	PreserveBodyLinksFromVar string                    `json:"preserveBodyLinksFromVar,omitempty"`
	RecordFields             map[string]string         `json:"recordFields,omitempty"`
	RecordTypes              map[string]RecordTypeSpec `json:"recordTypes,omitempty"`
	KeepEmptyRecordFields    bool                      `json:"keepEmptyRecordFields,omitempty"`
	Pagination               *PaginationSpec           `json:"pagination,omitempty"`
}

// BulletSpec renders `- **<Label>**: <Template>` in Bullets or `**<Label>**: <Template>` in MetaLine.
type BulletSpec struct {
	Label           string `json:"label,omitempty"`
	Template        string `json:"template"`
	WhenVar         string `json:"whenVar,omitempty"`
	UnlessVar       string `json:"unlessVar,omitempty"`
	ColonInsideBold bool   `json:"colonInsideBold,omitempty"`
}

// KVTableSpec renders an object or `<dl>`/`<table>` KV map as a 2-column GFM table (`#14`).
type KVTableSpec struct {
	Heading     string            `json:"heading,omitempty"`
	Path        string            `json:"path,omitempty"` // dot-path to map[string]any ("" means root object)
	KeyHeader   string            `json:"keyHeader,omitempty"`
	ValueHeader string            `json:"valueHeader,omitempty"`
	AllowKeys   []string          `json:"allowKeys,omitempty"`   // explicit ordered allowlist of keys
	Labels      map[string]string `json:"labels,omitempty"`      // key -> display label
	IncludeRest bool              `json:"includeRest,omitempty"` // append remaining non-empty scalar keys after AllowKeys
	BoldKeys    bool              `json:"boldKeys,omitempty"`
	WhenVar     string            `json:"whenVar,omitempty"`
}

// TableColumnSpec defines a GFM table column in Stage 3 Sections.
type TableColumnSpec struct {
	Header          string   `json:"header"`
	Paths           []string `json:"paths,omitempty"`
	Template        string   `json:"template,omitempty"`
	FallbackVar     string   `json:"fallbackVar,omitempty"`
	Format          string   `json:"format,omitempty"`
	OutcomesField   string   `json:"outcomesField,omitempty"`
	PricesField     string   `json:"pricesField,omitempty"`
	DefaultOutcomes []string `json:"defaultOutcomes,omitempty"`
	StripPrefix     string   `json:"stripPrefix,omitempty"`
	Code            bool     `json:"code,omitempty"`
	SliceMax        int      `json:"sliceMax,omitempty"`
	StrictHTTPSLink bool     `json:"strictHttpsLink,omitempty"` // v1 XML items_table `[{label}]({url})` parity
	EmptyValue      *string  `json:"emptyValue,omitempty"`
	// KeepLink (batch 46) is accepted for older specs. Every cell now keeps its links whole (CutTableCell).
	KeepLink bool `json:"keepLink,omitempty"`
}

// TreeCommentsSpec renders bounded nested comment trees.
type TreeCommentsSpec struct {
	ChildrenPath string `json:"childrenPath"`
	AuthorPath   string `json:"authorPath"`
	HTMLTextPath string `json:"htmlTextPath"`
	MaxDepth     int    `json:"maxDepth,omitempty"`
	MaxItems     int    `json:"maxItems,omitempty"`
}

// SectionSpec renders a `## <Heading>` prose, GFM table, grouped `###` sub-sections, subsection array, or bullet list.
type SectionSpec struct {
	Heading         string `json:"heading,omitempty"`
	HeadingTemplate string `json:"headingTemplate,omitempty"`
	WhenVar         string `json:"whenVar,omitempty"`
	UnlessVar       string `json:"unlessVar,omitempty"`

	// Prose section:
	TextVar string `json:"textVar,omitempty"`

	// Tree comments section:
	TreeComments *TreeCommentsSpec `json:"treeComments,omitempty"`

	// KV table section:
	KVTable *KVTableSpec `json:"kvTable,omitempty"`

	// Collection source & inline Stage 2 operators:
	ArrayPath            string              `json:"arrayPath,omitempty"`
	SingleObjectPath     string              `json:"singleObjectPath,omitempty"`
	ObjectEntries        *ObjectEntriesSpec  `json:"objectEntries,omitempty"`
	ParallelArrays       *ParallelArraysSpec `json:"parallelArrays,omitempty"`
	ListArrayPath        string              `json:"listArrayPath,omitempty"`
	SubsectionsArrayPath string              `json:"subsectionsArrayPath,omitempty"`
	Filter               *FilterSpec         `json:"filter,omitempty"`
	DedupeBy             *DedupeSpec         `json:"dedupeBy,omitempty"`
	Sort                 []SortKeySpec       `json:"sort,omitempty"`
	Reverse              bool                `json:"reverse,omitempty"`
	GroupBy              *GroupBySpec        `json:"groupBy,omitempty"`
	MinItems             int                 `json:"minItems,omitempty"`
	Limit                int                 `json:"limit,omitempty"`
	LimitVar             string              `json:"limitVar,omitempty"` // dynamic row cap from top-level var (1..500; <=0 or non-numeric skips rows while keeping pre-limit total)
	EmptyText            string              `json:"emptyText,omitempty"`
	FailIfEmptyRows      bool                `json:"failIfEmptyRows,omitempty"` // v1 XML items_table parity when rows == 0
	// LimitAfterRequire (PRIMITIVES-RFC P20) applies `limit` to the rows that pass `requireItemVar` instead of
	// slicing the source first, so a dropped row never costs a slot. Every source row is evaluated (at most
	// MaxCollectionItems), and `pagination.totalFromCollection` counts the kept rows rather than the source rows.
	// It needs `requireItemVar` and `columns` (ValidateLimitAfterRequire).
	LimitAfterRequire bool `json:"limitAfterRequire,omitempty"`
	// RowNumberVar (P20 extension, DSL v2 batch 22) names a row var holding the 1-based ordinal of the rows the
	// section keeps: those that passed `requireItemVar` and the `limit`, counted across groups. Columns, item
	// templates and recordFields read it; itemVars do not (they are evaluated first). `index1` is the source
	// position instead. ValidateRowNumberVar holds the rules.
	RowNumberVar string `json:"rowNumberVar,omitempty"`

	// Row variables & output formats:
	ItemVars       map[string]VarSpec `json:"itemVars,omitempty"`
	RequireItemVar string             `json:"requireItemVar,omitempty"`
	Columns        []TableColumnSpec  `json:"columns,omitempty"`
	AutoColumns    *AutoColumnsSpec   `json:"autoColumns,omitempty"`    // P7: data-driven columns (auto_columns.go)
	TableSeparator string             `json:"tableSeparator,omitempty"` // "" (default `| --- |`) | "compact" (`|---|`)
	ItemTemplate   string             `json:"itemTemplate,omitempty"`
	// ListStyle (DSL v2 batch 35) sets the item marker and CommonMark heading blank line for `itemTemplate`:
	// "" (legacy "- " without heading blank line) | "bullet" ("- ") | "ordered" ("1. ", "2. ", ...) | "none" (no marker).
	ListStyle             string                    `json:"listStyle,omitempty"`
	ItemBlockTemplate     string                    `json:"itemBlockTemplate,omitempty"`
	IndentField           string                    `json:"indentField,omitempty"`
	IndentOffset          int                       `json:"indentOffset,omitempty"`
	MaxIndent             int                       `json:"maxIndent,omitempty"`
	CollectLinkVars       []string                  `json:"collectLinkVars,omitempty"`
	RecordFields          map[string]string         `json:"recordFields,omitempty"`
	RecordTypes           map[string]RecordTypeSpec `json:"recordTypes,omitempty"`
	KeepEmptyRecordFields bool                      `json:"keepEmptyRecordFields,omitempty"`
	// RecordLimit (P11) caps the records a `columns` table section emits while its rows keep rendering up to
	// `limit` (e.g. a 50-row index table with 25 records); 0 means one record per rendered row.
	RecordLimit int `json:"recordLimit,omitempty"`
	// EmptyRecordFields (P6) emits exactly one fallback record, expanded against top-level vars, when the
	// section's source yields no rows (`<= MaxEmptyRecordFields` keys).
	EmptyRecordFields map[string]string `json:"emptyRecordFields,omitempty"`

	// Subsections rendering:
	SubsectionHeadingTemplate    string   `json:"subsectionHeadingTemplate,omitempty"`
	SubsectionAltHeadingTemplate string   `json:"subsectionAltHeadingTemplate,omitempty"`
	SubsectionAltWhenVar         string   `json:"subsectionAltWhenVar,omitempty"`
	SubsectionBodyVar            string   `json:"subsectionBodyVar,omitempty"`
	SubsectionSubkeys            []string `json:"subsectionSubkeys,omitempty"`
}

// AppendCurrentMdDeltaSpec appends generic Readability Markdown when it is substantially richer than BaseVar.
type AppendCurrentMdDeltaSpec struct {
	BaseVar       string `json:"baseVar,omitempty"`
	MinExtraChars int    `json:"minExtraChars"`
}

// CodeByPathSpec formats a code/markdown variable using the file extension from a path parameter.
type CodeByPathSpec struct {
	SourceVar     string `json:"sourceVar"`
	PathParam     string `json:"pathParam"`
	RawIfMarkdown bool   `json:"rawIfMarkdown,omitempty"`
}

// PaginationSpec populates Document.Total, Returned, Truncated, and NextCursor.
type PaginationSpec struct {
	TotalPath           string `json:"totalPath,omitempty"`    // numeric field, or an array whose length is the total
	TotalVar            string `json:"totalVar,omitempty"`     // P2: integer total from a computed var (e.g. math max of meta total and lenOf)
	ReturnedVar         string `json:"returnedVar,omitempty"`  // P7: integer returned count from a computed var instead of the emitted row count
	TruncatedVar        string `json:"truncatedVar,omitempty"` // P11: a non-empty var forces truncated=true (e.g. a Range-cut body) even when total <= returned
	TotalOnly           bool   `json:"totalOnly,omitempty"`    // P9: Total alone; Returned, Truncated and the derived cursor stay unset (NextCursorPath still applies)
	TotalFromCollection bool   `json:"totalFromCollection,omitempty"`
	DefaultTotal        *int   `json:"defaultTotal,omitempty"`
	OmitFalseTruncated  bool   `json:"omitFalseTruncated,omitempty"`
	OnlyWhenTruncated   bool   `json:"onlyWhenTruncated,omitempty"`
	// OmitTruncated (PRIMITIVES-RFC P16) reports Total and Returned but never Truncated (nor the derived cursor),
	// for legacy documents that carried no truncation flag. See ValidatePagination for the exclusions.
	OmitTruncated bool `json:"omitTruncated,omitempty"`
	// PageSize (PRIMITIVES-RFC P21) is the most rows one document can hold. With it, `truncated` means the total
	// exceeds the page size (rather than the returned count): a source that reports 12 rows of which 2 render is
	// not truncated under a page size of 25. 1..MaxCollectionItems; see ValidatePagination for the exclusions.
	PageSize       int                 `json:"pageSize,omitempty"`
	NextCursorPath string              `json:"nextCursorPath,omitempty"`
	NextCursorVar  string              `json:"nextCursorVar,omitempty"`
	CursorMode     string              `json:"cursorMode,omitempty"` // "" | "id" | "offset" | "path"
	IDField        string              `json:"idField,omitempty"`
	PageInfo       *PagePaginationSpec `json:"pageInfo,omitempty"`
}

// PagePaginationSpec configures optional structured page-level pagination (`Document.Pagination`).
type PagePaginationSpec struct {
	PageVar           string `json:"pageVar,omitempty"`
	Limit             int    `json:"limit,omitempty"`
	LimitVar          string `json:"limitVar,omitempty"`
	NextURLVar        string `json:"nextUrlVar,omitempty"`
	OnlyWhenTruncated bool   `json:"onlyWhenTruncated,omitempty"`
}

// ── Shared Bounded Value Navigation Helpers ─────────────────────────────────────────────────────

// PRIMITIVES-RFC P5 path bounds.
const (
	// MaxPathFanOuts caps the number of `[*]` fan-outs in one path.
	MaxPathFanOuts = 2
	// MaxPathFanOutResults caps the flattened result list of a fan-out path.
	MaxPathFanOutResults = MaxCollectionItems
)

// PathHasFanOut reports whether p contains a `[*]` fan-out (PRIMITIVES-RFC P5).
func PathHasFanOut(p string) bool {
	return strings.Contains(p, "[*]")
}

// ValidatePathExpr checks the PRIMITIVES-RFC P5 bounds of one path expression: at most
// MaxPathFanOuts `[*]` fan-outs, and at most one `[*]` per segment chain (`[*][*]` is rejected).
// It mirrors validateDslV2PathExpr in hub/scripts/adapter-schema-and-docs.mjs.
func ValidatePathExpr(p string) error {
	if n := strings.Count(p, "[*]"); n > MaxPathFanOuts {
		return fmt.Errorf("path %q has %d [*] fan-outs (max %d)", p, n, MaxPathFanOuts)
	}
	if strings.Contains(p, "[*][*]") {
		return fmt.Errorf("path %q chains [*][*]; use one [*] per segment", p)
	}
	return nil
}

// FirstNonEmptyPathValue returns v unchanged unless it is a fan-out list, in which case it returns the
// first element that is a non-blank scalar or a non-empty object/array (PRIMITIVES-RFC P5 `paths` rule).
func FirstNonEmptyPathValue(v any) any {
	arr, ok := v.([]any)
	if !ok {
		return v
	}
	for _, el := range arr {
		switch t := el.(type) {
		case nil:
			continue
		case map[string]any:
			if len(t) > 0 {
				return el
			}
		case []any:
			if len(t) > 0 {
				return el
			}
		default:
			if strings.TrimSpace(ScalarToString(el)) != "" {
				return el
			}
		}
	}
	return nil
}

// resolvePathIndex parses an array index segment; negative indices count from the end (P5 `[-1]` / `.-1`).
func resolvePathIndex(s string, n int) (int, bool) {
	idx, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	if idx < 0 {
		idx += n
	}
	if idx < 0 || idx >= n {
		return 0, false
	}
	return idx, true
}

// firstSortedKeyValue returns the value of the lexically smallest key without allocating (P5 `*` segment).
func firstSortedKeyValue(m map[string]any) any {
	first := ""
	found := false
	for k := range m {
		if !found || k < first {
			first, found = k, true
		}
	}
	if !found {
		return nil
	}
	return m[first]
}

// GetByDotPath navigates nested `map[string]any` and `[]any` values using dot-separated segments
// AND bracket indices (both `items.0.title` and `items[0].title` or `[0].title` are supported in O(pathLen)).
// Keys containing literal `.` (e.g. `"01. symbol"`) are resolved via direct map lookup when the remaining
// suffix matches an existing property on the current object.
//
// PRIMITIVES-RFC P5 extensions:
//   - `[-1]` / `.-1`: negative indices count from the end.
//   - `[*]`: fans out over every array element, resolves the rest of the path per element, and flattens
//     one level (an element result that is itself an array contributes its elements). Nil results are
//     dropped; the list is capped at MaxPathFanOutResults; an empty fan-out yields nil. At most
//     MaxPathFanOuts fan-outs are honoured per path (deeper ones yield nil).
//   - `*` as a map segment: the value of the first key in sorted order (a literal `"*"` key wins).
func GetByDotPath(root any, dotPath string) any {
	return getByDotPath(root, dotPath, 0, false)
}

// GetByDotPathFold is GetByDotPath with PRIMITIVES-RFC P15 case-insensitive object keys: a map segment
// resolves to its exact key when present, else to the lexicographically smallest key that matches it under
// Unicode simple case folding (strings.EqualFold), so the result never depends on map iteration order. Each
// segment costs O(keys); array indexes and `[*]` fan-outs behave as in GetByDotPath.
func GetByDotPathFold(root any, dotPath string) any {
	return getByDotPath(root, dotPath, 0, true)
}

// foldKeyLookup returns m[key], else the value of the smallest key EqualFold to key (P15).
func foldKeyLookup(m map[string]any, key string) (any, bool) {
	if v, ok := m[key]; ok {
		return v, true
	}
	best := ""
	found := false
	for k := range m {
		if strings.EqualFold(k, key) && (!found || k < best) {
			best, found = k, true
		}
	}
	if !found {
		return nil, false
	}
	return m[best], true
}

func getByDotPath(root any, dotPath string, fanOuts int, fold bool) any {
	if dotPath == "" || root == nil {
		return root
	}
	cur := root
	n := len(dotPath)
	i := 0
	for i < n && cur != nil {
		if dotPath[i] == '.' {
			i++
			continue
		}
		if typedMap, isMap := cur.(map[string]any); isMap {
			if direct, exists := typedMap[dotPath[i:]]; exists {
				return direct
			}
		}
		if dotPath[i] == '[' {
			closeRel := strings.IndexByte(dotPath[i+1:], ']')
			if closeRel < 0 {
				return nil
			}
			idxStr := dotPath[i+1 : i+1+closeRel]
			i += closeRel + 2
			arr, ok := cur.([]any)
			if !ok {
				return nil
			}
			if idxStr == "*" {
				return fanOutPath(arr, dotPath[i:], fanOuts, fold)
			}
			idx, okIdx := resolvePathIndex(idxStr, len(arr))
			if !okIdx {
				return nil
			}
			cur = arr[idx]
			continue
		}
		segStart := i
		for i < n && dotPath[i] != '.' && dotPath[i] != '[' {
			i++
		}
		seg := dotPath[segStart:i]
		switch typed := cur.(type) {
		case map[string]any:
			if v, has := typed[seg]; has || seg != "*" {
				if !has && fold {
					v, _ = foldKeyLookup(typed, seg)
				}
				cur = v
			} else {
				cur = firstSortedKeyValue(typed)
			}
		case []any:
			idx, okIdx := resolvePathIndex(seg, len(typed))
			if !okIdx {
				return nil
			}
			cur = typed[idx]
		default:
			return nil
		}
	}
	return cur
}

// fanOutPath resolves rest against every element of arr and flattens one level (PRIMITIVES-RFC P5 `[*]`).
func fanOutPath(arr []any, rest string, fanOuts int, fold bool) any {
	if fanOuts >= MaxPathFanOuts {
		return nil
	}
	var out []any
	for _, el := range arr {
		if len(out) >= MaxPathFanOutResults {
			break
		}
		v := getByDotPath(el, rest, fanOuts+1, fold)
		if v == nil {
			continue
		}
		if sub, isArr := v.([]any); isArr {
			for _, sv := range sub {
				if len(out) >= MaxPathFanOutResults {
					break
				}
				if sv != nil {
					out = append(out, sv)
				}
			}
			continue
		}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ScalarToString converts a normalized JSON/DSL scalar (`string`, `json.Number`, `float64`, `int`, `int64`, `bool`) to string.
func ScalarToString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case json.Number:
		s := t.String()
		if strings.IndexByte(s, '.') >= 0 || strings.IndexByte(s, 'e') >= 0 || strings.IndexByte(s, 'E') >= 0 {
			if f, err := t.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return strconv.FormatFloat(f, 'f', -1, 64)
			}
		}
		return s
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return ""
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

// ValueToFloat parses numeric scalars (`json.Number`, `float64`, `int`, `int64`, or numeric strings) to `float64`.
func ValueToFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case json.Number:
		f, err := t.Float64()
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case float64:
		return t, !math.IsNaN(t) && !math.IsInf(t, 0)
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case string:
		trimmed := strings.TrimSpace(t)
		if trimmed == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(trimmed, 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		return 0, false
	}
}

// IsTruthy evaluates JavaScript/JSON-like truthiness on normalized DSL values.
func IsTruthy(v any) bool {
	switch t := v.(type) {
	case nil:
		return false
	case bool:
		return t
	case string:
		return t != ""
	case json.Number:
		f, err := t.Float64()
		return err == nil && f != 0 && !math.IsNaN(f)
	case float64:
		return t != 0 && !math.IsNaN(t)
	case int:
		return t != 0
	case int64:
		return t != 0
	default:
		return true
	}
}

func sortedMapKeys[V any](m map[string]V) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
