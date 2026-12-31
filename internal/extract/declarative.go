package extract

// This file defines the declarative adapter manifest types, embeds the compiled adapter bundle
// (`manifests/compiled.json.gz`) and public suffix list, validates domain and wildcard claims,
// indexes routes for host lookup, and backs `find_extractors` search. It coordinates with
// `declarative_twin_resolve.go` (twin API routing), `declarative_html.go` (HTML route execution),
// and `internal/extract/dsl` (`lazy.go`). Route specs stay as raw JSON until a host matches
// (bounded to 64 decoded entries in `dsl`) so loading all adapters fits the WASM memory budget.

import (
	"bytes"
	"compress/gzip"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

//go:embed manifests/compiled.json.gz manifests/public_suffix_list.dat
var embeddedManifestFS embed.FS

// DeclarativeParamSegment defines a strictly validated URL path segment capture.
type DeclarativeParamSegment struct {
	Param       string   `json:"param"`
	Charset     string   `json:"charset,omitempty"`
	AllowValues []string `json:"allowValues,omitempty"`
	Reserved    []string `json:"reserved,omitempty"`
	StripPrefix string   `json:"stripPrefix,omitempty"`
	StripSuffix string   `json:"stripSuffix,omitempty"`
	MinLen      int      `json:"minLen,omitempty"`
	MaxLen      int      `json:"maxLen,omitempty"`
	Greedy      bool     `json:"greedy,omitempty"`
	Optional    bool     `json:"optional,omitempty"`
	Transform   string   `json:"transform,omitempty"`
}

// DeclarativeSegmentSpec represents either a literal path segment ("gems") or a DeclarativeParamSegment.
type DeclarativeSegmentSpec struct {
	IsLiteral bool
	Literal   string
	ParamSpec DeclarativeParamSegment
}

// MarshalJSON encodes a literal segment as a JSON string and a parameter segment as a JSON object.
func (s DeclarativeSegmentSpec) MarshalJSON() ([]byte, error) {
	if s.IsLiteral {
		return json.Marshal(s.Literal)
	}
	return json.Marshal(s.ParamSpec)
}

// UnmarshalJSON decodes a string literal segment or an object parameter segment.
func (s *DeclarativeSegmentSpec) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var lit string
		if err := json.Unmarshal(trimmed, &lit); err != nil {
			return err
		}
		s.IsLiteral = true
		s.Literal = lit
		return nil
	}
	var ps DeclarativeParamSegment
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ps); err != nil {
		return err
	}
	if strings.TrimSpace(ps.Param) == "" {
		return fmt.Errorf("declarative segment object missing param name")
	}
	s.IsLiteral = false
	s.ParamSpec = ps
	return nil
}

// DeclarativeQueryParamSpec defines a query parameter capture and validation rule.
type DeclarativeQueryParamSpec struct {
	Name        string   `json:"name,omitempty"`
	Names       []string `json:"names,omitempty"`
	Param       string   `json:"param"`
	Charset     string   `json:"charset,omitempty"`
	AllowValues []string `json:"allowValues,omitempty"`
	MinLen      int      `json:"minLen,omitempty"`
	MaxLen      int      `json:"maxLen,omitempty"`
	Optional    bool     `json:"optional,omitempty"`
	Default     string   `json:"default,omitempty"`
	Transform   string   `json:"transform,omitempty"`
}

// DeclarativeHostSubdomainSpec captures `<sub-label><suffix>` from incoming hostnames.
type DeclarativeHostSubdomainSpec struct {
	Suffix                     string   `json:"suffix"`
	Param                      string   `json:"param"`
	Reserved                   []string `json:"reserved,omitempty"`
	StripOptional2LetterRegion bool     `json:"stripOptional2LetterRegion,omitempty"`
}

// DeclarativeHostMapSpec maps known hostnames or suffix subdomains to an API site parameter.
type DeclarativeHostMapSpec struct {
	Param           string            `json:"param"`
	Exact           map[string]string `json:"exact,omitempty"`
	StripWww        bool              `json:"stripWww,omitempty"`
	SuffixSubdomain string            `json:"suffixSubdomain,omitempty"`
}

// DeclarativeScanSegmentSpec scans path segments for a matching literal-followed or charset-validated segment.
type DeclarativeScanSegmentSpec struct {
	AfterLiteral        string `json:"afterLiteral,omitempty"`
	LastOrBeforeLiteral string `json:"lastOrBeforeLiteral,omitempty"`
	ScanLast            bool   `json:"scanLast,omitempty"`
	Param               string `json:"param"`
	Charset             string `json:"charset,omitempty"`
	StripPrefix         string `json:"stripPrefix,omitempty"`
	StripSuffix         string `json:"stripSuffix,omitempty"`
	// RequirePrefix only accepts segments that start with StripPrefix (which is otherwise stripped when present).
	RequirePrefix bool   `json:"requirePrefix,omitempty"`
	MinLen        int    `json:"minLen,omitempty"`
	MaxLen        int    `json:"maxLen,omitempty"`
	Transform     string `json:"transform,omitempty"`
}

// DeclarativeSplitSegmentSpec splits path segments around a delimiter segment (e.g. GitLab `/-/blob/`).
type DeclarativeSplitSegmentSpec struct {
	Delimiter    string `json:"delimiter"`
	LeftParam    string `json:"leftParam"`
	LeftMinSegs  int    `json:"leftMinSegs,omitempty"`
	AfterLiteral string `json:"afterLiteral,omitempty"`
	RightParam   string `json:"rightParam,omitempty"`
	TailParam    string `json:"tailParam,omitempty"`
}

// DeclarativeDerivedParamSpec computes a derived parameter from an existing captured parameter.
type DeclarativeDerivedParamSpec struct {
	FromParam string `json:"fromParam"`
	Transform string `json:"transform"`
}

// DeclarativeExactSegments accepts either a boolean (`exactSegments: false` alongside `pathSegments`)
// or a non-negative segment count (`exactSegments: 1`).
type DeclarativeExactSegments struct {
	Bool  bool
	Count *int
}

// MarshalJSON encodes DeclarativeExactSegments as an integer count when Count is set, or a boolean otherwise.
func (e DeclarativeExactSegments) MarshalJSON() ([]byte, error) {
	if e.Count != nil {
		return json.Marshal(*e.Count)
	}
	return json.Marshal(e.Bool)
}

// UnmarshalJSON decodes either a boolean or a non-negative integer segment count.
func (e *DeclarativeExactSegments) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("true")) {
		e.Bool = true
		e.Count = nil
		return nil
	}
	if bytes.Equal(trimmed, []byte("false")) {
		e.Bool = false
		e.Count = nil
		return nil
	}
	var n int
	if err := json.Unmarshal(trimmed, &n); err == nil && n >= 0 {
		e.Bool = n != 0
		e.Count = &n
		return nil
	}
	return fmt.Errorf("invalid exactSegments %s: expected boolean or non-negative integer", string(trimmed))
}

// DeclarativeMatchSpec matches incoming HTTPS URLs without regular-expression backtracking.
type DeclarativeMatchSpec struct {
	AnyOf                  []DeclarativeMatchSpec                 `json:"anyOf,omitempty"`
	Hosts                  []string                               `json:"hosts,omitempty"`
	ExcludeHosts           []string                               `json:"excludeHosts,omitempty"`
	SocrataHost            bool                                   `json:"socrataHost,omitempty"`
	HostSubdomain          *DeclarativeHostSubdomainSpec          `json:"hostSubdomain,omitempty"`
	HostMap                *DeclarativeHostMapSpec                `json:"hostMap,omitempty"`
	OptionalLeadingLocale  bool                                   `json:"optionalLeadingLocale,omitempty"`
	ExactSegments          *DeclarativeExactSegments              `json:"exactSegments,omitempty"`
	MinSegments            *int                                   `json:"minSegments,omitempty"`
	MaxSegments            *int                                   `json:"maxSegments,omitempty"`
	PathPrefix             string                                 `json:"pathPrefix,omitempty"`
	PathSuffix             string                                 `json:"pathSuffix,omitempty"`
	PathEquals             []string                               `json:"pathEquals,omitempty"`
	PathContainsSegment    string                                 `json:"pathContainsSegment,omitempty"`
	ExcludeSegmentSuffixes []string                               `json:"excludeSegmentSuffixes,omitempty"`
	AllSegmentsCharset     string                                 `json:"allSegmentsCharset,omitempty"`
	ReservedFirstSegment   []string                               `json:"reservedFirstSegment,omitempty"`
	ScanSegment            *DeclarativeScanSegmentSpec            `json:"scanSegment,omitempty"`
	SplitOnSegment         *DeclarativeSplitSegmentSpec           `json:"splitOnSegment,omitempty"`
	ArcgisRestLayer        bool                                   `json:"arcgisRestLayer,omitempty"`
	PathSegments           []DeclarativeSegmentSpec               `json:"pathSegments,omitempty"`
	QueryParams            []DeclarativeQueryParamSpec            `json:"queryParams,omitempty"`
	DerivedParams          map[string]DeclarativeDerivedParamSpec `json:"derivedParams,omitempty"`
	Defaults               map[string]string                      `json:"defaults,omitempty"`
}

// DeclarativePathOverrideSpec rewrites matched paths when `fetchUrl` is `{requestUrl}`.
type DeclarativePathOverrideSpec struct {
	MatchPaths []string `json:"matchPaths"`
	NewPath    string   `json:"newPath"`
}

// DeclarativeTwinSpec describes the 1-hop HTTPS JSON/text endpoint upgrade.
type DeclarativeTwinSpec struct {
	ID                 string                       `json:"id,omitempty"`
	FetchURL           string                       `json:"fetchUrl"`
	RawPathParams      []string                     `json:"rawPathParams,omitempty"`
	OverridePathIf     *DeclarativePathOverrideSpec `json:"overridePathIf,omitempty"`
	SetQueryParams     map[string]string            `json:"setQueryParams,omitempty"`
	DefaultQueryParams map[string]string            `json:"defaultQueryParams,omitempty"`
	// ForwardQueryParams copies these query parameters from the page URL onto a templated fetchUrl when the page
	// URL carries exactly one valid value (Name, Charset, AllowValues, MinLen, MaxLen, Transform), e.g. Shopify's
	// `country` market pin. An absent or invalid value is left out; the route still matches.
	ForwardQueryParams []DeclarativeQueryParamSpec `json:"forwardQueryParams,omitempty"`
	Kind               string                      `json:"kind"`
	Accept             string                      `json:"accept"`
	Method             string                      `json:"method,omitempty"`
	RequestBody        string                      `json:"requestBody,omitempty"`
	ContentType        string                      `json:"contentType,omitempty"`
	Headers            map[string]string           `json:"headers,omitempty"`
	MaxBytes           int                         `json:"maxBytes,omitempty"`
	// FallbackFetchURL is fetched (same route params, same host as FetchURL) when the primary twin yields nothing,
	// for example when its response exceeds MaxBytes.
	FallbackFetchURL string `json:"fallbackFetchUrl,omitempty"`
	// NotFoundText is what the endpoint writes when the requested entry does not exist, in a 404 answer or a short 200 error
	// document. Such an answer is final (IsTwinNotFoundAnswer); any other 404 can mean that the endpoint moved, so the page
	// itself is still read.
	NotFoundText string `json:"notFoundText,omitempty"`
	// Companion names one extra text document fetched when the served twin document (primary or fallback) lacks a
	// non-empty IntoField (npm: the README, empty in many packuments and absent from per-version documents).
	Companion            *DeclarativeTwinCompanionSpec `json:"companion,omitempty"`
	RequiresPageKeyOptIn bool                          `json:"requires_page_key_opt_in,omitempty"`
	AuthMode             string                        `json:"auth_mode,omitempty"`
}

// DeclarativeTwinCompanionSpec is a bounded text fetch whose body is spliced into the twin's JSON object as IntoField
// before formatting. Its host must be one of the manifest's domains or an approved cross-domain twin host, like any
// twin host.
type DeclarativeTwinCompanionSpec struct {
	FetchURL       string              `json:"fetchUrl"`
	IntoField      string              `json:"intoField"`
	Accept         string              `json:"accept,omitempty"`
	MaxBytes       int                 `json:"maxBytes,omitempty"`
	ParamsFromJSON map[string][]string `json:"paramsFromJson,omitempty"`
}

// defaultTwinCompanionMaxBytes caps a companion document when the manifest sets no maxBytes.
const defaultTwinCompanionMaxBytes = 512 << 10

// DeclarativeDynamicKeyPath looks up root[Base][vars[KeyVar]][SubPath].
type DeclarativeDynamicKeyPath struct {
	Base    string `json:"base"`
	KeyVar  string `json:"keyVar"`
	SubPath string `json:"subPath,omitempty"`
}

// DeclarativeSubFieldsJoin joins subfields from objects inside an array (e.g. Crossref given + family).
type DeclarativeSubFieldsJoin struct {
	Fields        []string `json:"fields"`
	Sep           string   `json:"sep"`
	FallbackField string   `json:"fallbackField,omitempty"`
}

// DeclarativeNestedSubValuesSpec collects unique values across nested sub-arrays (e.g. NIST NVD weaknesses).
type DeclarativeNestedSubValuesSpec struct {
	ArrayPath     string   `json:"arrayPath"`
	SubArrayField string   `json:"subArrayField"`
	ValueField    string   `json:"valueField"`
	ExcludeValues []string `json:"excludeValues,omitempty"`
	Limit         int      `json:"limit,omitempty"`
	Join          string   `json:"join,omitempty"`
}

// DeclarativeFindLangSpec selects a localized string from an array of `{ lang, value }` objects.
type DeclarativeFindLangSpec struct {
	ArrayPath  string `json:"arrayPath"`
	LangField  string `json:"langField"`
	LangValue  string `json:"langValue"`
	ValueField string `json:"valueField"`
}

// DeclarativePreferWhereSpec narrows an array value to the single element whose `Path` field equals `Equals`
// (e.g. a Wikidata claim with `rank: preferred`) before `subField` / `format` are applied. When no element
// matches, the first element whose `Path` equals `FallbackEquals` is used (the last one when `FallbackLast`);
// with no fallback match (or no `FallbackEquals`) the var resolves to empty rather than guessing.
type DeclarativePreferWhereSpec struct {
	Path           string `json:"path"`
	Equals         string `json:"equals"`
	FallbackEquals string `json:"fallbackEquals,omitempty"`
	FallbackLast   bool   `json:"fallbackLast,omitempty"`
}

// maxPreferWhereScanItems bounds the per-var array scan for `preferWhere`.
const maxPreferWhereScanItems = 2000

// selectPreferWhereElement returns the element chosen by `pw` from `arr`, or nil when nothing qualifies.
func selectPreferWhereElement(arr []any, pw *DeclarativePreferWhereSpec) any {
	if pw == nil || pw.Path == "" || pw.Equals == "" {
		return nil
	}
	var fallback any
	for i, el := range arr {
		if i >= maxPreferWhereScanItems {
			break
		}
		fv := jsonScalarToString(getByDotPath(el, pw.Path))
		if fv == pw.Equals {
			return el
		}
		if pw.FallbackEquals != "" && fv == pw.FallbackEquals && (fallback == nil || pw.FallbackLast) {
			fallback = el
		}
	}
	return fallback
}

// DeclarativeReplaceSpec defines a literal substring replacement.
type DeclarativeReplaceSpec struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// DeclarativeVarSpec extracts and formats a named string variable from JSON.
type DeclarativeVarSpec struct {
	Paths               []string                        `json:"paths,omitempty"`
	DynamicKeyPath      *DeclarativeDynamicKeyPath      `json:"dynamicKeyPath,omitempty"`
	NestedSubValues     *DeclarativeNestedSubValuesSpec `json:"nestedSubValues,omitempty"`
	TocHeading          string                          `json:"tocHeading,omitempty"`
	FindInArrayLang     *DeclarativeFindLangSpec        `json:"findInArrayLang,omitempty"`
	PreferWhere         *DeclarativePreferWhereSpec     `json:"preferWhere,omitempty"`
	Template            string                          `json:"template,omitempty"`
	WhenVars            []string                        `json:"whenVars,omitempty"`
	WhenAnyVars         []string                        `json:"whenAnyVars,omitempty"`
	FallbackVar         string                          `json:"fallbackVar,omitempty"`
	FirstNonMatchingKey string                          `json:"firstNonMatchingKey,omitempty"`
	SubField            string                          `json:"subField,omitempty"`
	SubFieldsJoin       *DeclarativeSubFieldsJoin       `json:"subFieldsJoin,omitempty"`
	ItemWrap            string                          `json:"itemWrap,omitempty"`
	Join                string                          `json:"join,omitempty"`
	Limit               int                             `json:"limit,omitempty"`
	Format              string                          `json:"format,omitempty"`
	TrueValue           string                          `json:"trueValue,omitempty"`
	FalseValue          string                          `json:"falseValue,omitempty"`
	StripFrontmatter    bool                            `json:"stripFrontmatter,omitempty"`
	StripPrefix         string                          `json:"stripPrefix,omitempty"`
	StripSuffix         string                          `json:"stripSuffix,omitempty"`
	ReplaceAll          *DeclarativeReplaceSpec         `json:"replaceAll,omitempty"`
	ExcludeEquals       string                          `json:"excludeEquals,omitempty"`
	EqualsVar           string                          `json:"equalsVar,omitempty"`
	Trim                bool                            `json:"trim,omitempty"`
	Upper               bool                            `json:"upper,omitempty"`
	Lower               bool                            `json:"lower,omitempty"`
	RequireHTTPS        bool                            `json:"requireHttps,omitempty"`
	RequireHTTPPrefix   bool                            `json:"requireHttpPrefix,omitempty"`
	SliceMax            int                             `json:"sliceMax,omitempty"`
	Default             string                          `json:"default,omitempty"`
	FallbackTemplate    string                          `json:"fallbackTemplate,omitempty"`
}

// DeclarativeBulletSpec renders `- **<Label>**: <Template>` (or `**<Label>**: <Template>` in metaLine).
type DeclarativeBulletSpec struct {
	Label     string `json:"label,omitempty"`
	Template  string `json:"template"`
	WhenVar   string `json:"whenVar,omitempty"`
	UnlessVar string `json:"unlessVar,omitempty"`
}

// DeclarativeTableColumn defines a column in a GFM Markdown table section.
type DeclarativeTableColumn struct {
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
}

// DeclarativeSectionFilterSpec filters array elements prior to table/list rendering.
type DeclarativeSectionFilterSpec struct {
	RequireField       string `json:"requireField,omitempty"`
	ExcludeFieldPrefix *struct {
		Field  string `json:"field"`
		Prefix string `json:"prefix"`
	} `json:"excludeFieldPrefix,omitempty"`
	ExcludeFieldSuffixes *struct {
		Field    string   `json:"field"`
		Suffixes []string `json:"suffixes"`
	} `json:"excludeFieldSuffixes,omitempty"`
	TagFilterParam *struct {
		Param        string `json:"param"`
		SkipIfEquals string `json:"skipIfEquals,omitempty"`
		TagsField    string `json:"tagsField"`
	} `json:"tagFilterParam,omitempty"`
}

// DeclarativeDedupeSpec merges multi-location duplicate rows (e.g. Rippling uuid, Workable shortcode).
type DeclarativeDedupeSpec struct {
	KeyPaths          []string `json:"keyPaths"`
	MergeTextPaths    []string `json:"mergeTextPaths,omitempty"`
	MergeTargetVar    string   `json:"mergeTargetVar,omitempty"`
	MergeSep          string   `json:"mergeSep,omitempty"`
	MergeLimit        int      `json:"mergeLimit,omitempty"`
	OrBoolPaths       []string `json:"orBoolPaths,omitempty"`
	OrBoolTargetField string   `json:"orBoolTargetField,omitempty"`
}

// DeclarativeParallelArraysSpec zips parallel column arrays into row objects (e.g. SEC EDGAR filings.recent).
type DeclarativeParallelArraysSpec struct {
	BasePath            string            `json:"basePath"`
	Fields              map[string]string `json:"fields"`
	PriorityFilterAfter *struct {
		Index       int      `json:"index"`
		Field       string   `json:"field"`
		AllowValues []string `json:"allowValues"`
	} `json:"priorityFilterAfter,omitempty"`
	// PrefixFilter keeps only rows whose Field starts with the URL parameter Param. Without that parameter it is off.
	PrefixFilter *struct {
		Field string `json:"field"`
		Param string `json:"param"`
	} `json:"prefixFilter,omitempty"`
}

// DeclarativeSortSpec sorts array rows before rendering.
type DeclarativeSortSpec struct {
	BoolDescField string `json:"boolDescField,omitempty"`
	NumDescField  string `json:"numDescField,omitempty"`
}

// DeclarativePaginationMetaSpec emits truncation counts for board feeds.
type DeclarativePaginationMetaSpec struct {
	TotalPath  string `json:"totalPath,omitempty"`
	CursorMode string `json:"cursorMode,omitempty"`
	IDField    string `json:"idField,omitempty"`
}

// DeclarativeTreeCommentsSpec renders nested comment trees (e.g. Hacker News Algolia).
type DeclarativeTreeCommentsSpec struct {
	ChildrenPath string `json:"childrenPath"`
	AuthorPath   string `json:"authorPath"`
	HTMLTextPath string `json:"htmlTextPath"`
	MaxDepth     int    `json:"maxDepth,omitempty"`
	MaxItems     int    `json:"maxItems,omitempty"`
}

// DeclarativeSectionSpec renders a `## <Heading>` prose, GFM table, subsection list, or nested bullet list section.
type DeclarativeSectionSpec struct {
	Heading                      string                         `json:"heading"`
	HeadingTemplate              string                         `json:"headingTemplate,omitempty"`
	WhenVar                      string                         `json:"whenVar,omitempty"`
	UnlessVar                    string                         `json:"unlessVar,omitempty"`
	TextVar                      string                         `json:"textVar,omitempty"`
	ArrayPath                    string                         `json:"arrayPath,omitempty"`
	ParallelArrays               *DeclarativeParallelArraysSpec `json:"parallelArrays,omitempty"`
	MinItems                     int                            `json:"minItems,omitempty"`
	EmptyText                    string                         `json:"emptyText,omitempty"`
	Filter                       *DeclarativeSectionFilterSpec  `json:"filter,omitempty"`
	DedupeBy                     *DeclarativeDedupeSpec         `json:"dedupeBy,omitempty"`
	SortBy                       *DeclarativeSortSpec           `json:"sortBy,omitempty"`
	Columns                      []DeclarativeTableColumn       `json:"columns,omitempty"`
	ListArrayPath                string                         `json:"listArrayPath,omitempty"`
	SubsectionsArrayPath         string                         `json:"subsectionsArrayPath,omitempty"`
	SubsectionHeadingTemplate    string                         `json:"subsectionHeadingTemplate,omitempty"`
	SubsectionAltHeadingTemplate string                         `json:"subsectionAltHeadingTemplate,omitempty"`
	SubsectionAltWhenVar         string                         `json:"subsectionAltWhenVar,omitempty"`
	SubsectionBodyVar            string                         `json:"subsectionBodyVar,omitempty"`
	SubsectionSubkeys            []string                       `json:"subsectionSubkeys,omitempty"`
	TreeComments                 *DeclarativeTreeCommentsSpec   `json:"treeComments,omitempty"`
	Limit                        int                            `json:"limit,omitempty"`
	IndentField                  string                         `json:"indentField,omitempty"`
	IndentOffset                 int                            `json:"indentOffset,omitempty"`
	MaxIndent                    int                            `json:"maxIndent,omitempty"`
	ItemTemplate                 string                         `json:"itemTemplate,omitempty"`
	RequireItemVar               string                         `json:"requireItemVar,omitempty"`
	ItemVars                     map[string]DeclarativeVarSpec  `json:"itemVars,omitempty"`
	CollectLinkVars              []string                       `json:"collectLinkVars,omitempty"`
	LinkScanLimit                int                            `json:"linkScanLimit,omitempty"`
	RecordFields                 map[string]string              `json:"recordFields,omitempty"`
	PaginationMeta               *DeclarativePaginationMetaSpec `json:"paginationMeta,omitempty"`
}

// DeclarativeFindInArray selects a matching element from a JSON array to serve as the active root object.
type DeclarativeFindInArray struct {
	ArrayPath        string   `json:"arrayPath"`
	MatchField       string   `json:"matchField,omitempty"`
	MatchFields      []string `json:"matchFields,omitempty"`
	EndsWithField    string   `json:"endsWithField,omitempty"`
	MatchTemplate    string   `json:"matchTemplate"`
	EndsWithTemplate string   `json:"endsWithTemplate,omitempty"`
	IgnoreCase       bool     `json:"ignoreCase,omitempty"`
}

// DeclarativeXMLItemVarSpec extracts a tag value inside an XML/RSS item block.
type DeclarativeXMLItemVarSpec struct {
	Tags           []string `json:"tags"`
	SplitColonPart *int     `json:"splitColonPart,omitempty"`
	SliceMax       int      `json:"sliceMax,omitempty"`
	Default        string   `json:"default,omitempty"`
}

// DeclarativeXMLColumnSpec renders a column in an XML/RSS table.
type DeclarativeXMLColumnSpec struct {
	Header   string `json:"header"`
	Template string `json:"template"`
}

// DeclarativeXMLSpec extracts structured tables or prose from XML, RSS, or JATS payloads.
type DeclarativeXMLSpec struct {
	Mode                      string                               `json:"mode"`
	RequireAnyTags            []string                             `json:"requireAnyTags,omitempty"`
	ItemTag                   string                               `json:"itemTag,omitempty"`
	ChannelTitleFallbackParam string                               `json:"channelTitleFallbackParam,omitempty"`
	FirstItemVars             map[string][]string                  `json:"firstItemVars,omitempty"`
	TitleTemplate             string                               `json:"titleTemplate,omitempty"`
	EmptyText                 string                               `json:"emptyText,omitempty"`
	Limit                     int                                  `json:"limit,omitempty"`
	RequireItemVar            string                               `json:"requireItemVar,omitempty"`
	ItemVars                  map[string]DeclarativeXMLItemVarSpec `json:"itemVars,omitempty"`
	Columns                   []DeclarativeXMLColumnSpec           `json:"columns,omitempty"`
	CollectLinkVar            string                               `json:"collectLinkVar,omitempty"`
	RecordFields              map[string]string                    `json:"recordFields,omitempty"`
	EmitTotals                bool                                 `json:"emitTotals,omitempty"`
}

// DeclarativeCodeByPathSpec formats a code/markdown variable using the file extension from a path parameter.
type DeclarativeCodeByPathSpec struct {
	SourceVar     string `json:"sourceVar"`
	PathParam     string `json:"pathParam"`
	RawIfMarkdown bool   `json:"rawIfMarkdown,omitempty"`
}

// DeclarativeExtractSpec defines how a JSON, XML, or text twin payload is converted into Markdown and metadata.
type DeclarativeExtractSpec struct {
	XML                     *DeclarativeXMLSpec `json:"xml,omitempty"`
	JSONSource              string              `json:"jsonSource,omitempty"`
	WrapRootArrayAs         string              `json:"wrapRootArrayAs,omitempty"`
	UnwrapFirstArrayElement bool                `json:"unwrapFirstArrayElement,omitempty"`
	RootPath                string              `json:"rootPath,omitempty"`
	RejectIfFieldTruthy     string              `json:"rejectIfFieldTruthy,omitempty"`
	RequireFieldEquals      *struct {
		Path  string `json:"path"`
		Value string `json:"value"`
	} `json:"requireFieldEquals,omitempty"`
	RequireArrayItemField *struct {
		ArrayPath string `json:"arrayPath"`
		Field     string `json:"field"`
	} `json:"requireArrayItemField,omitempty"`
	FindInArray           *DeclarativeFindInArray       `json:"findInArray,omitempty"`
	FallbackExtract       *DeclarativeExtractSpec       `json:"fallbackExtract,omitempty"`
	RequireFields         []string                      `json:"requireFields,omitempty"`
	RequireAnyFields      []string                      `json:"requireAnyFields,omitempty"`
	RequireVars           []string                      `json:"requireVars,omitempty"`
	Vars                  map[string]DeclarativeVarSpec `json:"vars,omitempty"`
	CodeByPath            *DeclarativeCodeByPathSpec    `json:"codeByPath,omitempty"`
	TitleTemplate         string                        `json:"titleTemplate,omitempty"`
	TitleWhenVar          string                        `json:"titleWhenVar,omitempty"`
	TitleFallbackTemplate string                        `json:"titleFallbackTemplate,omitempty"`
	DescriptionVar        string                        `json:"descriptionVar,omitempty"`
	DescriptionTemplate   string                        `json:"descriptionTemplate,omitempty"`
	AuthorVar             string                        `json:"authorVar,omitempty"`
	AuthorTemplate        string                        `json:"authorTemplate,omitempty"`
	PublishedTimeVar      string                        `json:"publishedTimeVar,omitempty"`
	BlockquoteTemplate    string                        `json:"blockquoteTemplate,omitempty"`
	BlockquoteWhenVar     string                        `json:"blockquoteWhenVar,omitempty"`
	MetaLine              []DeclarativeBulletSpec       `json:"metaLine,omitempty"`
	MetaLineItalic        bool                          `json:"metaLineItalic,omitempty"`
	FooterItalicTemplate  string                        `json:"footerItalicTemplate,omitempty"`
	FooterItalicWhenVar   string                        `json:"footerItalicWhenVar,omitempty"`
	IntroVar              string                        `json:"introVar,omitempty"`
	Bullets               []DeclarativeBulletSpec       `json:"bullets,omitempty"`
	ObjectLinksPath       string                        `json:"objectLinksPath,omitempty"`
	BodyVar               string                        `json:"bodyVar,omitempty"`
	Sections              []DeclarativeSectionSpec      `json:"sections,omitempty"`
	LinksVars             []string                      `json:"linksVars,omitempty"`
	LinkTemplates         []string                      `json:"linkTemplates,omitempty"`
	RecordFields          map[string]string             `json:"recordFields,omitempty"`
}

// DeclarativeRouteSpec pairs a URL match specification with its twin fetch and extraction contract.
type DeclarativeRouteSpec struct {
	Match         DeclarativeMatchSpec   `json:"match"`
	Twin          DeclarativeTwinSpec    `json:"twin"`
	Extract       DeclarativeExtractSpec `json:"extract,omitempty,omitzero"`
	DSLV2         *dsl.LazySpec          `json:"dslV2,omitempty"`
	Uses          string                 `json:"uses,omitempty"`
	Params        map[string]string      `json:"params,omitempty"`
	Justification string                 `json:"justification,omitempty"`
}

// DeclarativeHTMLVarSpec defines a post-fetch DOM/JSON-LD/Meta extraction variable in `htmlRoutes`.
type DeclarativeHTMLVarSpec struct {
	JSONLdPaths   []string `json:"jsonLdPaths,omitempty"`
	EmbeddedPaths []string `json:"embeddedPaths,omitempty"`
	MetaKeys      []string `json:"metaKeys,omitempty"`
	AllMetaKey    string   `json:"allMetaKey,omitempty"`
	CSSText       []string `json:"cssText,omitempty"`
	CSSAttr       *struct {
		Selector string `json:"selector"`
		Attr     string `json:"attr"`
	} `json:"cssAttr,omitempty"`
	CSSAllText *struct {
		Selector string `json:"selector"`
		Limit    int    `json:"limit,omitempty"`
		Dedupe   *bool  `json:"dedupe,omitempty"`
		Join     string `json:"join,omitempty"`
	} `json:"cssAllText,omitempty"`
	CSSHTMLToMd  []string `json:"cssHtmlToMd,omitempty"`
	RegexExtract *struct {
		Source    string `json:"source"`
		Pattern   string `json:"pattern"`
		Group     int    `json:"group,omitempty"`
		Transform string `json:"transform,omitempty"`
	} `json:"regexExtract,omitempty"`
	Template         string                  `json:"template,omitempty"`
	WhenVars         []string                `json:"whenVars,omitempty"`
	WhenAnyVars      []string                `json:"whenAnyVars,omitempty"`
	FallbackVar      string                  `json:"fallbackVar,omitempty"`
	FallbackTemplate string                  `json:"fallbackTemplate,omitempty"`
	Default          string                  `json:"default,omitempty"`
	Join             string                  `json:"join,omitempty"`
	Limit            int                     `json:"limit,omitempty"`
	Format           string                  `json:"format,omitempty"`
	CurrencyVar      string                  `json:"currencyVar,omitempty"`
	StripPrefix      string                  `json:"stripPrefix,omitempty"`
	StripSuffix      string                  `json:"stripSuffix,omitempty"`
	StripRegexSuffix string                  `json:"stripRegexSuffix,omitempty"`
	ReplaceAll       *DeclarativeReplaceSpec `json:"replaceAll,omitempty"`
	SliceMax         int                     `json:"sliceMax,omitempty"`
	MinLen           int                     `json:"minLen,omitempty"`
	Trim             *bool                   `json:"trim,omitempty"`
}

// DeclarativeHTMLRouteSpec defines a post-fetch HTML extraction rule in YAML manifests.
type DeclarativeHTMLRouteSpec struct {
	ID                    string                            `json:"id,omitempty"`
	Match                 DeclarativeMatchSpec              `json:"match"`
	Mode                  string                            `json:"mode,omitempty"`
	Uses                  string                            `json:"uses,omitempty"`
	Params                map[string]string                 `json:"params,omitempty"`
	Justification         string                            `json:"justification,omitempty"`
	JSONLdTypes           []string                          `json:"jsonLdTypes,omitempty"`
	EmbeddedBalancedKey   string                            `json:"embeddedBalancedKey,omitempty"`
	Vars                  map[string]DeclarativeHTMLVarSpec `json:"vars,omitempty"`
	RequireVars           []string                          `json:"requireVars,omitempty"`
	RequireBulletsOrVars  []string                          `json:"requireBulletsOrVars,omitempty"`
	TitleTemplate         string                            `json:"titleTemplate,omitempty"`
	TitleWhenVar          string                            `json:"titleWhenVar,omitempty"`
	TitleFallbackTemplate string                            `json:"titleFallbackTemplate,omitempty"`
	DescriptionVar        string                            `json:"descriptionVar,omitempty"`
	AuthorVar             string                            `json:"authorVar,omitempty"`
	PublishedTimeVar      string                            `json:"publishedTimeVar,omitempty"`
	BlockquoteTemplate    string                            `json:"blockquoteTemplate,omitempty"`
	BlockquoteWhenVar     string                            `json:"blockquoteWhenVar,omitempty"`
	MetaItalicTemplate    string                            `json:"metaItalicTemplate,omitempty"`
	MetaItalicWhenVar     string                            `json:"metaItalicWhenVar,omitempty"`
	IntroVar              string                            `json:"introVar,omitempty"`
	Bullets               []DeclarativeBulletSpec           `json:"bullets,omitempty"`
	BodyVar               string                            `json:"bodyVar,omitempty"`
	BodyFallbackHeading   string                            `json:"bodyFallbackHeading,omitempty"`
	Sections              []struct {
		Heading string `json:"heading"`
		TextVar string `json:"textVar"`
	} `json:"sections,omitempty"`
	AppendCurrentMdDelta *struct {
		BaseVar       string `json:"baseVar,omitempty"`
		MinExtraChars int    `json:"minExtraChars"`
	} `json:"appendCurrentMdDelta,omitempty"`
	LinkTemplates            []string                `json:"linkTemplates,omitempty"`
	PreserveBodyLinksFromVar string                  `json:"preserveBodyLinksFromVar,omitempty"`
	ScriptID                 string                  `json:"scriptId,omitempty"`
	DataAttr                 string                  `json:"dataAttr,omitempty"`
	Extract                  *DeclarativeExtractSpec `json:"extract,omitempty"`
	XML                      *DeclarativeXMLSpec     `json:"xml,omitempty"`
	CleanPreset              string                  `json:"cleanPreset,omitempty"`
	DSLV2                    *dsl.LazySpec           `json:"dslV2,omitempty"`
}

// DeclarativeCatalogConfig defines polite full-store catalog pagination (`shopify`, `woocommerce`).
type DeclarativeCatalogConfig struct {
	Platform               string `json:"platform"`
	PauseMs                int    `json:"pauseMs"`
	PageCap                int    `json:"pageCap"`
	FirstPageTemplate      string `json:"firstPageTemplate,omitempty"`
	CollectionPageTemplate string `json:"collectionPageTemplate,omitempty"`
	PerPage                int    `json:"perPage,omitempty"`
	MaxVariantsPerProduct  int    `json:"maxVariantsPerProduct,omitempty"`
	MaxImagesPerProduct    int    `json:"maxImagesPerProduct,omitempty"`
}

// DeclarativeAdapterManifest is the canonical shared Go + TypeScript declarative YAML v2 adapter contract.
type DeclarativeAdapterManifest struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Category        string   `json:"category"`
	Description     string   `json:"description"`
	Domains         []string `json:"domains"`
	UniversalEngine bool     `json:"universalEngine,omitempty"`
	// HashRoutes marks a hash-routed SPA host: a URL whose path is "/" and whose fragment starts with "/"
	// (https://host/#/help-center/error/503) is matched as if the fragment were the path. Opt-in per adapter so
	// fragments on other hosts never reach universal routes.
	HashRoutes bool `json:"hashRoutes,omitempty"`
	// CompleteOutput marks an adapter whose output stands for the whole page, so the page text is never added below it.
	CompleteOutput       bool                       `json:"completeOutput,omitempty"`
	ExampleURLs          []string                   `json:"exampleUrls"`
	AuthMode             string                     `json:"auth_mode,omitempty"`
	RequiresPageKeyOptIn bool                       `json:"requires_page_key_opt_in,omitempty"`
	UserAgentProfile     string                     `json:"user_agent_profile,omitempty"`
	MinIntervalMs        int                        `json:"min_interval_ms,omitempty"`
	MaxCacheTtlMs        int                        `json:"max_cache_ttl_ms,omitempty"`
	MaxConcurrent        int                        `json:"max_concurrent,omitempty"`
	StrictRobots         bool                       `json:"strict_robots,omitempty"`
	DSL                  int                        `json:"dsl,omitempty"`
	DSLV2                *dsl.LazySpec              `json:"dslV2,omitempty"`
	Uses                 string                     `json:"uses,omitempty"`
	Params               map[string]string          `json:"params,omitempty"`
	Justification        string                     `json:"justification,omitempty"`
	Match                *DeclarativeMatchSpec      `json:"match,omitempty"`
	Twin                 *DeclarativeTwinSpec       `json:"twin,omitempty"`
	Extract              *DeclarativeExtractSpec    `json:"extract,omitempty"`
	Routes               []DeclarativeRouteSpec     `json:"routes,omitempty"`
	HTMLRoutes           []DeclarativeHTMLRouteSpec `json:"htmlRoutes,omitempty"`
	Catalog              *DeclarativeCatalogConfig  `json:"catalog,omitempty"`

	// lazy defers decoding Routes and HTMLRoutes for embedded manifests until an adapter's host/ID is matched,
	// avoiding ~8-10 MiB of eager Go heap growth on first lookup in the WASM reactor. Stored behind a pointer so
	// copying DeclarativeAdapterManifest by value never copies a sync.Once.
	lazy *lazyManifestRoutes
}

type lazyManifestRoutes struct {
	once          sync.Once
	rawRoutes     dsl.RawBytes
	rawHTMLRoutes dsl.RawBytes
}

func (m *DeclarativeAdapterManifest) hasTwinRoutes() bool {
	if m == nil {
		return false
	}
	if m.lazy != nil {
		return m.lazy.rawRoutes.HasArrayElements()
	}
	return len(m.Routes) > 0
}

func (m *DeclarativeAdapterManifest) hasHTMLRoutes() bool {
	if m == nil {
		return false
	}
	if m.lazy != nil {
		return m.lazy.rawHTMLRoutes.HasArrayElements()
	}
	return len(m.HTMLRoutes) > 0
}

// ensureRoutes decodes lazy raw route slices on first access. Safe for concurrent callers.
func (m *DeclarativeAdapterManifest) ensureRoutes() {
	if m == nil || m.lazy == nil {
		return
	}
	m.lazy.once.Do(func() {
		if m.lazy.rawRoutes.HasArrayElements() {
			var routes []DeclarativeRouteSpec
			if err := dsl.UnmarshalSharingRaw(m.lazy.rawRoutes, &routes); err != nil {
				panic(fmt.Sprintf("extract: decode lazy routes for %q: %v", m.ID, err))
			}
			m.Routes = routes
		}
		if m.lazy.rawHTMLRoutes.HasArrayElements() {
			var htmlRoutes []DeclarativeHTMLRouteSpec
			if err := dsl.UnmarshalSharingRaw(m.lazy.rawHTMLRoutes, &htmlRoutes); err != nil {
				panic(fmt.Sprintf("extract: decode lazy htmlRoutes for %q: %v", m.ID, err))
			}
			m.HTMLRoutes = htmlRoutes
		}
		resolveSharedRouteDSLV2(m)
	})
}

// DeclarativeManifest is an alias for DeclarativeAdapterManifest.
type DeclarativeManifest = DeclarativeAdapterManifest

type compiledManifestBundle struct {
	Version   int                          `json:"version"`
	Manifests []DeclarativeAdapterManifest `json:"manifests"`
}

// DeclarativeAdapterSummary describes an embedded declarative site adapter in `GET /v1/extractors` and MCP `find_extractors`.
type DeclarativeAdapterSummary struct {
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	Category             string   `json:"category"`
	Description          string   `json:"description"`
	Modes                []string `json:"modes"`
	Domains              []string `json:"domains"`
	UniversalEngine      bool     `json:"universalEngine"`
	ExampleURLs          []string `json:"exampleUrls"`
	AuthMode             string   `json:"authMode,omitempty"`
	RequiresPageKeyOptIn bool     `json:"requiresPageKeyOptIn,omitempty"`
	UserAgentProfile     string   `json:"userAgentProfile,omitempty"`
	MinIntervalMs        int      `json:"minIntervalMs,omitempty"`
	MaxCacheTtlMs        int      `json:"maxCacheTtlMs,omitempty"`
	MaxConcurrent        int      `json:"maxConcurrent,omitempty"`
	StrictRobots         bool     `json:"strictRobots,omitempty"`
}

// DeclarativeResolveOptions controls twin resolution behavior (`page-key` twins default OFF when nil).
type DeclarativeResolveOptions struct {
	AllowPageKeyTwins *bool
	// ResponseHeaders are the twin response's headers, for the Format* helpers: see WithResponseHeaders.
	ResponseHeaders map[string]string
}

// BoolPtr returns a pointer to v (helper for DeclarativeResolveOptions and PlatformTwinDiscoveryInput).
func BoolPtr(v bool) *bool {
	return &v
}

func allowPageKeyTwinsEnabled(ptr *bool) bool {
	return ptr != nil && *ptr
}

// DeclarativeFormattedDoc holds the structured Markdown and metadata produced from a declarative twin payload.
type DeclarativeFormattedDoc struct {
	Title         string           `json:"title"`
	Description   string           `json:"description,omitempty"`
	Author        string           `json:"author,omitempty"`
	PublishedTime string           `json:"publishedTime,omitempty"`
	Markdown      string           `json:"markdown"`
	Links         []string         `json:"links,omitempty"`
	Records       []map[string]any `json:"records,omitempty"`
	Total         *int             `json:"total,omitempty"`
	Returned      *int             `json:"returned,omitempty"`
	Truncated     *bool            `json:"truncated,omitempty"`
	NextCursor    string           `json:"nextCursor,omitempty"`
	// Pagination is the page-level paging summary a commerce catalog twin reports (internal/catalog PaginationInfo).
	Pagination *DeclarativePagination `json:"pagination,omitempty"`
}

// DeclarativePagination mirrors internal/catalog PaginationInfo field for field (same JSON names), so a commerce
// catalog page carries its paging summary through the Go node, the Go hub and the Worker unchanged.
type DeclarativePagination struct {
	Page     int    `json:"page"`
	Returned int    `json:"returned"`
	Limit    int    `json:"limit,omitempty"`
	HasMore  bool   `json:"hasMore"`
	NextURL  string `json:"nextUrl,omitempty"`
}

// DeclarativeTwinMatch represents a resolved 1-hop declarative twin upgrade ready to fetch and format.
type DeclarativeTwinMatch struct {
	ID               string
	AdapterID        string
	FetchURL         string
	FallbackFetchURL string
	// CompanionURL, when set, is fetched when TwinNeedsCompanion reports the served document lacks CompanionField;
	// MergeTwinCompanion splices its body in.
	CompanionURL            string
	CompanionField          string
	CompanionAccept         string
	CompanionMaxBytes       int
	CompanionParamsFromJSON map[string][]string
	Kind                    classify.Kind
	Accept                  string
	Method                  string
	RequestBody             string
	ContentType             string
	Headers                 map[string]string
	RequiresPageKeyOptIn    bool
	AuthMode                string
	UserAgentProfile        string
	MinIntervalMs           int
	MaxCacheTtlMs           int
	MaxConcurrent           int
	StrictRobots            bool

	route           DeclarativeRouteSpec
	params          map[string]string
	origURL         string
	domains         []string
	universalEngine bool
}

// RawAccept returns the raw un-normalized Accept string declared on the matched twin route.
func (m *DeclarativeTwinMatch) RawAccept() string {
	if m == nil {
		return ""
	}
	return strings.TrimSpace(m.route.Twin.Accept)
}

// EffectiveMaxBytes returns the adapter route's configured twin maxBytes ceiling,
// defaulting to 2 MiB for JSON twins and 4 MiB for text/XML/patch twins so every
// built-in and community adapter inherits a safe edge WASM memory ceiling automatically.
func (m *DeclarativeTwinMatch) EffectiveMaxBytes() int {
	if m == nil {
		return 4 << 20
	}
	if m.route.Twin.MaxBytes > 0 {
		return m.route.Twin.MaxBytes
	}
	if m.Kind == classify.KindJSON {
		return 2 << 20
	}
	return 4 << 20
}

// maxTwinNotFoundTextChars caps `twin.notFoundText`.
const maxTwinNotFoundTextChars = 128

// NotFoundText returns the matched route's `twin.notFoundText`.
func (m *DeclarativeTwinMatch) NotFoundText() string {
	if m == nil {
		return ""
	}
	return m.route.Twin.NotFoundText
}

// maxTwinNotFoundOKBodyBytes caps a 200 answer that can still be a not-found answer. Some endpoints answer an unknown key
// with a short 200 error document instead of a 404 (NEOGOV's feed: `<Error>Invalid agency or RSS feed not enabled, ...`);
// a real document that merely quotes the text is far longer.
const maxTwinNotFoundOKBodyBytes = 1024

// IsTwinNotFoundAnswer reports whether an adapter endpoint said that the requested entry does not exist: the manifest's
// `twin.notFoundText` in an HTTP 404 body, or in a 200 body of at most maxTwinNotFoundOKBodyBytes.
func IsTwinNotFoundAnswer(status int, body, notFoundText string) bool {
	if notFoundText == "" || !strings.Contains(body, notFoundText) {
		return false
	}
	return status == 404 || (status == 200 && len(body) <= maxTwinNotFoundOKBodyBytes)
}

// AllowTruncatedStream reports whether a bounded streaming prefix (`maxBytes < 4 MiB` for text twins, or `cms-price-transparency` / `web-compat-data`) may be formatted when truncated.
func (m *DeclarativeTwinMatch) AllowTruncatedStream() bool {
	if m == nil {
		return false
	}
	mb := m.EffectiveMaxBytes()
	if mb <= 0 || mb > (4<<20) {
		return false
	}
	id := m.AdapterID
	if id == "" {
		id = m.ID
	}
	if m.Kind == classify.KindText {
		return id != "us-cfr-govinfo" && m.ID != "us-cfr-govinfo" && mb < (4<<20)
	}
	return id == "cms-price-transparency" || m.ID == "cms-price-transparency" || id == "web-compat-data" || m.ID == "web-compat-data"
}

// IsDomainSpecificExtractorID reports whether extractorID is a domain-specific adapter that preempts generic custom-domain storefront overlay enrichment.
func IsDomainSpecificExtractorID(extractorID string) bool {
	id := strings.ToLower(strings.TrimSpace(extractorID))
	if id == "" || strings.HasPrefix(id, "schema-") {
		return false
	}
	switch id {
	case "shopify",
		"woocommerce",
		"bigcommerce-store",
		"squarespace-commerce",
		"sfcc-demandware",
		"shopware-magento",
		"shopify-hydrogen",
		"shopify-storefront-graphql",
		"shopify-filter-apps",
		"aem",
		"arc-xp",
		"townnews-blox",
		"brightspot",
		"hubspot-cms",
		"wordpress-vip-newspack",
		"headless-commerce",
		"headless-cms-delivery":
		return false
	default:
		return true
	}
}

type declarativeWildcard struct {
	kind    string // "suffix", "prefix", or "infix"
	pattern string
	adapter *DeclarativeAdapterManifest
}

type universalRouteEntry struct {
	adapter *DeclarativeAdapterManifest
	route   DeclarativeRouteSpec
	order   int
}

type declarativeRegistry struct {
	manifests           []*DeclarativeAdapterManifest
	summaries           []DeclarativeAdapterSummary
	byID                map[string]*DeclarativeAdapterManifest
	byHost              map[string][]*DeclarativeAdapterManifest
	wildcards           []declarativeWildcard
	wildcardBySuffix    map[string][]declarativeWildcard
	wildcardsOther      []declarativeWildcard
	universal           []*DeclarativeAdapterManifest
	univNextOrder       int
	univByExactHost     map[string][]*universalRouteEntry
	univByHostSubdomain map[string][]*universalRouteEntry
	univSocrata         []*universalRouteEntry
	univArcgis          []*universalRouteEntry
	univByFirstSeg      map[string][]*universalRouteEntry
	univByQueryKey      map[string][]*universalRouteEntry
	univFallback        []*universalRouteEntry
}

var (
	regOnce    sync.Once
	defaultReg *declarativeRegistry
	regInitErr error
)

var approvedWildcardDomainPatterns = map[string]bool{
	"*.arcgis.com":         true,
	"*.bamboohr.com":       true,
	"*.breezy.hr":          true,
	"*.recruitee.com":      true,
	"*.jobs.personio.de":   true,
	"*.jobs.personio.com":  true,
	"*.oraclecloud.com":    true,
	"gitlab.*":             true,
	"*.applytojob.com":     true,
	"*.legistar.com":       true,
	"*.wikipedia.org":      true,
	"*.openfoodfacts.org":  true,
	"*.pinpointhq.com":     true,
	"*.reddit.com":         true,
	"careers.*.com":        true,
	"jobs.*.com":           true,
	"*.myshopify.com":      true,
	"*.mybigcommerce.com":  true,
	"*.socrata.com":        true,
	"*.stackexchange.com":  true,
	"*.teamtailor.com":     true,
	"*.zendesk.com":        true,
	"*.giant-bicycles.com": true,
	"*.liv-cycling.com":    true,
	// Local government
	"*.civicclerk.com":      true,
	"*.primegov.com":        true,
	"*.escribemeetings.com": true,
	"*.novusagenda.com":     true,
	"*.civicweb.net":        true,
	"*.opengov.com":         true,
	"*.bonfirehub.com":      true,
	"*.hub.arcgis.com":      true,
	"*.opendata.arcgis.com": true,
	"*.junar.com":           true,
	// Education
	"*.edlio.com":             true,
	"*.apptegy.us":            true,
	"*.sites.thrillshare.com": true,
	"*.acalog.com":            true,
	"*.coursedog.com":         true,
	"*.instructure.com":       true,
	// Public-sector and staffing jobs
	"*.governmentjobs.com":   true,
	"*.schooljobs.com":       true,
	"*.bullhornstaffing.com": true,
	"*.taleo.net":            true,
	"*.jobdiva.com":          true,
	"*.ceipal.com":           true,
	"*.zohorecruit.com":      true,
	"*.freshteam.com":        true,
	"*.homerun.co":           true,
	// Associations and communities
	"*.chambermaster.com": true,
	"*.growthzoneapp.com": true,
	"*.wildapricot.org":   true,
	"*.memberclicks.net":  true,
	"*.site-ym.com":       true,
	// Property, restaurants and investor relations
	"*.appfolio.com":       true,
	"*.managebuilding.com": true,
	"*.propertyware.com":   true,
	"*.rentmanager.com":    true,
	"*.rentcafe.com":       true,
	"*.entrata.com":        true,
	"*.realpage.com":       true,
	"*.idxbroker.com":      true,
	"*.getbento.com":       true,
	"*.q4web.com":          true,
	"*.prowly.com":         true,
	"*.prezly.com":         true,
	// Store add-ons
	"*.gorgias.help": true,
	"*.reamaze.com":  true,
	// Marketplaces
	"*.craigslist.org":   true,
	"*.gumroad.com":      true,
	"*.lemonsqueezy.com": true,
	// Music
	"*.bandcamp.com": true,
}

var reservedCoreATSDomains = map[string]bool{
	"jobs.ashbyhq.com":    true,
	"*.myworkdayjobs.com": true,
	"*.myworkdaysite.com": true,
}

var approvedCrossDomainTwinHosts = map[string]map[string]bool{
	"cpsc-recalls":  {"www.saferproducts.gov": true},
	"doi-crossref":  {"api.crossref.org": true},
	"ecfr":          {"www.govinfo.gov": true},
	"hackernews":    {"hn.algolia.com": true, "hacker-news.firebaseio.com": true},
	"jazzhr":        {"app.jazz.co": true},
	"maven-central": {"search.maven.org": true},
	"npm-registry":  {"registry.npmjs.org": true, "cdn.jsdelivr.net": true},
	"osv-ghsa":      {"api.osv.dev": true},
	"pubmed-pmc":    {"www.ebi.ac.uk": true},
}

func claimedRegistrableDomains(domains []string) map[string]bool {
	regs := make(map[string]bool, len(domains))
	for _, raw := range domains {
		d := strings.ToLower(strings.TrimSpace(raw))
		if d == "" {
			continue
		}
		probe := ""
		if strings.HasPrefix(d, "*.") && !strings.Contains(d[2:], "*") {
			probe = d[2:]
		} else if !strings.Contains(d, "*") {
			probe = d
		}
		if probe == "" {
			continue
		}
		if reg := GetRegistrableDomain(probe); reg != "" {
			regs[reg] = true
		}
	}
	return regs
}

// MatchesApprovedWildcard reports whether candidate (an exact domain or wildcard pattern) matches
// one of the 3 allowlisted wildcard shapes (`*.suffix`, `gitlab.*`, `careers.*.com` / `jobs.*.com`).
func MatchesApprovedWildcard(rawWildcard, rawCandidate string) bool {
	w := strings.ToLower(strings.TrimSpace(rawWildcard))
	c := strings.ToLower(strings.TrimSpace(rawCandidate))
	if w == "" || c == "" || !strings.Contains(w, "*") {
		return false
	}
	if w == c {
		return true
	}
	if strings.HasPrefix(w, "*.") && !strings.Contains(w[2:], "*") {
		suf := w[2:]
		return c != suf && strings.HasSuffix(c, "."+suf)
	}
	if strings.HasSuffix(w, ".*") && !strings.Contains(w[:len(w)-2], "*") {
		pre := w[:len(w)-2]
		return strings.HasPrefix(c, pre+".") && len(c) > len(pre)+1
	}
	star := strings.IndexByte(w, '*')
	if star > 0 && strings.LastIndexByte(w, '*') == star {
		head := w[:star]
		tail := w[star+1:]
		return strings.HasPrefix(c, head) && strings.HasSuffix(c, tail) && len(c) > len(head)+len(tail)
	}
	return false
}

var knownSocrataHosts = map[string]bool{
	"data.cityofnewyork.us": true, "data.sfgov.org": true, "data.sf.gov": true, "data.seattle.gov": true,
	"data.cityofchicago.org": true, "data.lacity.org": true, "data.wa.gov": true, "data.nj.gov": true,
	"data.colorado.gov": true, "data.texas.gov": true, "data.ny.gov": true, "data.ct.gov": true,
	"data.oregon.gov": true, "data.austintexas.gov": true, "data.nola.gov": true, "data.cincinnati-oh.gov": true,
	"data.cambridgema.gov": true, "data.montgomerycountymd.gov": true, "data.brla.gov": true,
	"data.cdc.gov": true, "data.cms.gov": true, "data.medicare.gov": true,
}

func isValidAdapterID(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLowerNum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if i == 0 && !isLowerNum {
			return false
		}
		if !isLowerNum && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func checkASCIIPrintableKey(k string) error {
	if k == "" {
		return fmt.Errorf("empty JSON key in manifest")
	}
	for i := 0; i < len(k); i++ {
		if k[i] < 0x20 || k[i] > 0x7e {
			return fmt.Errorf("non-ASCII JSON key %q is forbidden", k)
		}
	}
	return nil
}

func validateValueAgainstReflectTypePathStr(v any, t reflect.Type, pathLabel string) error {
	return validateValueAgainstReflectType(v, t, newWalkPath(pathLabel))
}

var (
	reflectLazySpecType        = reflect.TypeOf(dsl.LazySpec{})
	reflectSpecType            = reflect.TypeOf(dsl.Spec{})
	reflectSegmentSpecType     = reflect.TypeOf(DeclarativeSegmentSpec{})
	reflectParamSegmentType    = reflect.TypeOf(DeclarativeParamSegment{})
	reflectRecordTypeSpecType  = reflect.TypeOf(dsl.RecordTypeSpec{})
	reflectExactSegmentsType   = reflect.TypeOf(DeclarativeExactSegments{})
	reflectExactJSONFieldCache sync.Map // reflect.Type -> map[string]reflect.Type
)

// exactJSONFields maps a struct type's JSON field names (Go name when the tag gives none; `json:"-"`
// skipped) to their types. Built once per type: the strict-key check runs over every pack manifest.
func exactJSONFields(t reflect.Type) map[string]reflect.Type {
	if v, ok := reflectExactJSONFieldCache.Load(t); ok {
		return v.(map[string]reflect.Type)
	}
	exactFields := make(map[string]reflect.Type, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		jsonName, _, _ := strings.Cut(tag, ",")
		if jsonName == "" {
			jsonName = f.Name
		}
		exactFields[jsonName] = f.Type
	}
	v, _ := reflectExactJSONFieldCache.LoadOrStore(t, exactFields)
	return v.(map[string]reflect.Type)
}

func validateValueAgainstReflectType(v any, t reflect.Type, pathLabel *walkPath) error {
	if v == nil || t == nil {
		return nil
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == reflectLazySpecType {
		// `dslV2` fields hold the spec lazily; its JSON shape is dsl.Spec.
		t = reflectSpecType
	}
	if t == reflectSegmentSpecType {
		if _, isStr := v.(string); isStr {
			return nil
		}
		return validateValueAgainstReflectType(v, reflectParamSegmentType, pathLabel)
	}
	if t == reflectRecordTypeSpecType {
		// `recordTypes: {k: bool}` shorthand (dsl.RecordTypeSpec.UnmarshalJSON); the object form is checked strictly below.
		if _, isStr := v.(string); isStr {
			return nil
		}
	}
	if t == reflectExactSegmentsType {
		switch v.(type) {
		case bool, float64:
			return nil
		default:
			return fmt.Errorf("%s: expected boolean or non-negative integer", pathLabel)
		}
	}

	switch t.Kind() {
	case reflect.Struct:
		obj, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: expected JSON object", pathLabel)
		}
		exactFields := exactJSONFields(t)
		for k, child := range obj {
			if err := checkASCIIPrintableKey(k); err != nil {
				return err
			}
			ft, found := exactFields[k]
			if !found {
				return fmt.Errorf("%s: unknown or case-mismatched JSON key %q", pathLabel, k)
			}
			pathLabel.field(k)
			err := validateValueAgainstReflectType(child, ft, pathLabel)
			pathLabel.pop()
			if err != nil {
				return err
			}
		}
		return nil

	case reflect.Map:
		obj, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: expected JSON object map", pathLabel)
		}
		elemType := t.Elem()
		for k, child := range obj {
			if err := checkASCIIPrintableKey(k); err != nil {
				return err
			}
			pathLabel.field(k)
			err := validateValueAgainstReflectType(child, elemType, pathLabel)
			pathLabel.pop()
			if err != nil {
				return err
			}
		}
		return nil

	case reflect.Slice:
		arr, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s: expected JSON array", pathLabel)
		}
		elemType := t.Elem()
		for idx, el := range arr {
			pathLabel.index(idx)
			err := validateValueAgainstReflectType(el, elemType, pathLabel)
			pathLabel.pop()
			if err != nil {
				return err
			}
		}
		return nil

	default:
		// Ensure any untyped map[string]any / []any still has ASCII-only keys
		switch typed := v.(type) {
		case map[string]any:
			for k, child := range typed {
				if err := checkASCIIPrintableKey(k); err != nil {
					return err
				}
				pathLabel.field(k)
				err := validateValueAgainstReflectType(child, t, pathLabel)
				pathLabel.pop()
				if err != nil {
					return err
				}
			}
		case []any:
			for idx, el := range typed {
				pathLabel.index(idx)
				err := validateValueAgainstReflectType(el, t, pathLabel)
				pathLabel.pop()
				if err != nil {
					return err
				}
			}
		}
		return nil
	}
}

func validateStrictASCIIJSONKeys(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("invalid declarative adapter manifest: root must be a mapping")
	}
	var top map[string]any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&top); err != nil {
		return err
	}
	return validateValueAgainstReflectTypePathStr(top, reflect.TypeOf(DeclarativeAdapterManifest{}), "manifest")
}

func isValidAuthMode(mode string) bool {
	switch mode {
	case "", "pub", "page-key", "key", "html":
		return true
	default:
		return false
	}
}

func validateSafeTwinTransport(scope string, twin DeclarativeTwinSpec) error {
	m := strings.ToUpper(strings.TrimSpace(twin.Method))
	if m != "" && m != "GET" && m != "POST" {
		return fmt.Errorf("%s method %q must be GET or POST", scope, twin.Method)
	}
	if len(twin.RequestBody) > 16_384 {
		return fmt.Errorf("%s requestBody exceeds 16384 bytes", scope)
	}
	if twin.ContentType != "" {
		if len(twin.ContentType) > 128 {
			return fmt.Errorf("%s contentType exceeds 128 chars", scope)
		}
		for idx := 0; idx < len(twin.ContentType); idx++ {
			if twin.ContentType[idx] < 0x20 || twin.ContentType[idx] > 0x7e {
				return fmt.Errorf("%s contentType must be printable ASCII", scope)
			}
		}
	}
	if len(twin.Headers) > 8 {
		return fmt.Errorf("%s headers exceed 8 entries", scope)
	}
	totalBytes := 0
	for k, v := range twin.Headers {
		if len(k) == 0 || len(k) > 64 {
			return fmt.Errorf("%s invalid header name %q", scope, k)
		}
		for i := 0; i < len(k); i++ {
			c := k[i]
			if !isASCIIAlnum(c) && strings.IndexByte("!#$%&'*+.^_`|~-", c) < 0 {
				return fmt.Errorf("%s invalid header name %q", scope, k)
			}
		}
		lk := strings.ToLower(k)
		switch lk {
		case "host", "user-agent", "authorization", "cookie", "cookie2", "set-cookie",
			"connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "proxy-connection",
			"te", "trailer", "transfer-encoding", "upgrade", "content-length", "via", "forwarded",
			"signature", "signature-input", "signature-agent":
			return fmt.Errorf("%s forbidden header %q", scope, k)
		}
		if strings.HasPrefix(lk, "proxy-") || strings.HasPrefix(lk, "sec-") ||
			strings.HasPrefix(lk, "cf-") || strings.HasPrefix(lk, "x-forwarded-") ||
			strings.HasPrefix(lk, "x-real-ip") {
			return fmt.Errorf("%s forbidden header %q", scope, k)
		}
		for i := 0; i < len(v); i++ {
			if v[i] < 0x20 || v[i] > 0x7e {
				return fmt.Errorf("%s header %q contains non-printable ASCII", scope, k)
			}
		}
		totalBytes += len(k) + len(v)
		if totalBytes > 2048 {
			return fmt.Errorf("%s headers exceed 2048 bytes", scope)
		}
	}
	return nil
}

// CheckApprovedWildcardDomains verifies that every wildcard domain pattern in m is on the pinned allowlist.
func CheckApprovedWildcardDomains(m *DeclarativeAdapterManifest) error {
	if m == nil {
		return nil
	}
	for _, rawDom := range m.Domains {
		normDom := strings.ToLower(strings.TrimSpace(rawDom))
		if strings.Contains(normDom, "*") && !approvedWildcardDomainPatterns[normDom] {
			return fmt.Errorf("[%s] Unapproved wildcard domain pattern %q is forbidden: it must be listed in approvedWildcardDomainPatterns", m.ID, rawDom)
		}
	}
	return nil
}

// ParseDeclarativeManifest parses and strictly validates a single declarative JSON manifest.
func ParseDeclarativeManifest(raw []byte) (*DeclarativeAdapterManifest, error) {
	if err := validateStrictASCIIJSONKeys(raw); err != nil {
		return nil, err
	}
	var m DeclarativeAdapterManifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if err := MaterializeDSLV2Specs(&m); err != nil {
		return nil, err
	}
	if err := validateManifestRules(&m); err != nil {
		return nil, err
	}
	return &m, nil
}

// ParseDeclarativeYAMLManifest parses and validates a declarative YAML manifest (explicitly rejecting anchors, aliases, merge keys, and non-ASCII keys).
func ParseDeclarativeYAMLManifest(raw []byte) (*DeclarativeAdapterManifest, error) {
	jsonBytes, err := YAMLToJSON(raw)
	if err != nil {
		return nil, err
	}
	return ParseDeclarativeManifest(jsonBytes)
}

func lastTwoLabelsHost(host string) string {
	trimmed := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(host)), ".")
	if trimmed == "" {
		return ""
	}
	lastDot := strings.LastIndexByte(trimmed, '.')
	if lastDot <= 0 {
		return ""
	}
	prevDot := strings.LastIndexByte(trimmed[:lastDot], '.')
	if prevDot < 0 {
		return trimmed
	}
	return trimmed[prevDot+1:]
}

func indexUniversalRouteInRegistry(reg *declarativeRegistry, entry *universalRouteEntry) {
	spec := entry.route.Match
	if spec.SocrataHost {
		reg.univSocrata = append(reg.univSocrata, entry)
		return
	}
	if spec.ArcgisRestLayer {
		reg.univArcgis = append(reg.univArcgis, entry)
		return
	}
	if len(spec.Hosts) > 0 {
		allExact := true
		for _, hp := range spec.Hosts {
			if strings.Contains(hp, "*") {
				allExact = false
				break
			}
		}
		if allExact {
			if reg.univByExactHost == nil {
				reg.univByExactHost = make(map[string][]*universalRouteEntry)
			}
			seenH := make(map[string]bool, len(spec.Hosts))
			for _, hp := range spec.Hosts {
				hNorm := strings.ToLower(strings.TrimSpace(hp))
				if hNorm != "" && !seenH[hNorm] {
					seenH[hNorm] = true
					reg.univByExactHost[hNorm] = append(reg.univByExactHost[hNorm], entry)
				}
			}
			return
		}
		reg.univFallback = append(reg.univFallback, entry)
		return
	}
	if spec.HostSubdomain != nil {
		tail := lastTwoLabelsHost(spec.HostSubdomain.Suffix)
		if tail != "" {
			if reg.univByHostSubdomain == nil {
				reg.univByHostSubdomain = make(map[string][]*universalRouteEntry)
			}
			reg.univByHostSubdomain[tail] = append(reg.univByHostSubdomain[tail], entry)
			return
		}
		reg.univFallback = append(reg.univFallback, entry)
		return
	}
	if spec.HostMap != nil && len(spec.HostMap.Exact) > 0 && spec.HostMap.SuffixSubdomain == "" {
		if reg.univByExactHost == nil {
			reg.univByExactHost = make(map[string][]*universalRouteEntry)
		}
		seenH := make(map[string]bool, len(spec.HostMap.Exact)*2)
		for _, hk := range sortedMapKeys(spec.HostMap.Exact) {
			hNorm := strings.ToLower(strings.TrimSpace(hk))
			if hNorm != "" && !seenH[hNorm] {
				seenH[hNorm] = true
				reg.univByExactHost[hNorm] = append(reg.univByExactHost[hNorm], entry)
			}
			if spec.HostMap.StripWww && hNorm != "" && !strings.HasPrefix(hNorm, "www.") {
				wh := "www." + hNorm
				if !seenH[wh] {
					seenH[wh] = true
					reg.univByExactHost[wh] = append(reg.univByExactHost[wh], entry)
				}
			}
		}
		return
	}
	if !spec.OptionalLeadingLocale && len(spec.AnyOf) == 0 {
		if len(spec.PathSegments) > 0 && spec.PathSegments[0].Literal != "" {
			if reg.univByFirstSeg == nil {
				reg.univByFirstSeg = make(map[string][]*universalRouteEntry)
			}
			seg := strings.ToLower(spec.PathSegments[0].Literal)
			reg.univByFirstSeg[seg] = append(reg.univByFirstSeg[seg], entry)
			return
		}
		if spec.PathPrefix != "" {
			trimmed := strings.TrimPrefix(strings.ToLower(spec.PathPrefix), "/")
			if slash := strings.IndexByte(trimmed, '/'); slash > 0 {
				if reg.univByFirstSeg == nil {
					reg.univByFirstSeg = make(map[string][]*universalRouteEntry)
				}
				seg := trimmed[:slash]
				reg.univByFirstSeg[seg] = append(reg.univByFirstSeg[seg], entry)
				return
			}
			reg.univFallback = append(reg.univFallback, entry)
			return
		}
		if len(spec.PathEquals) > 0 {
			if reg.univByFirstSeg == nil {
				reg.univByFirstSeg = make(map[string][]*universalRouteEntry)
			}
			seenSeg := make(map[string]bool, len(spec.PathEquals))
			for _, pe := range spec.PathEquals {
				peLow := strings.TrimPrefix(strings.ToLower(pe), "/")
				seg := peLow
				if slash := strings.IndexByte(peLow, '/'); slash >= 0 {
					seg = peLow[:slash]
				}
				if !seenSeg[seg] {
					seenSeg[seg] = true
					reg.univByFirstSeg[seg] = append(reg.univByFirstSeg[seg], entry)
				}
			}
			return
		}
		if len(spec.QueryParams) > 0 && !spec.QueryParams[0].Optional && spec.QueryParams[0].Name != "" &&
			len(spec.PathSegments) == 0 && len(spec.PathEquals) == 0 {
			if reg.univByQueryKey == nil {
				reg.univByQueryKey = make(map[string][]*universalRouteEntry)
			}
			qk := spec.QueryParams[0].Name
			reg.univByQueryKey[qk] = append(reg.univByQueryKey[qk], entry)
			return
		}
	}
	reg.univFallback = append(reg.univFallback, entry)
}

func registerManifestInRegistry(reg *declarativeRegistry, m *DeclarativeAdapterManifest, seenIDs map[string]bool, twinOwners map[string]string) error {
	if seenIDs[m.ID] {
		return fmt.Errorf("duplicate declarative manifest id %q", m.ID)
	}
	seenIDs[m.ID] = true

	if len(m.Routes) == 0 && m.Match != nil && m.Twin != nil && (m.Extract != nil || m.DSLV2 != nil || m.Uses != "") {
		var extVal DeclarativeExtractSpec
		if m.Extract != nil {
			extVal = *m.Extract
		}
		m.Routes = []DeclarativeRouteSpec{{
			Match:         *m.Match,
			Twin:          *m.Twin,
			Extract:       extVal,
			DSLV2:         m.DSLV2,
			Uses:          m.Uses,
			Params:        m.Params,
			Justification: m.Justification,
		}}
		m.Match = nil
		m.Twin = nil
		m.Extract = nil
		m.DSLV2 = nil
		m.Uses = ""
		m.Params = nil
		m.Justification = ""
	}
	resolveSharedRouteDSLV2(m)

	for _, r := range m.Routes {
		tid := r.Twin.ID
		if tid == "" {
			tid = m.ID
		}
		if prev, exists := twinOwners[tid]; exists && prev != m.ID {
			return fmt.Errorf("duplicate twin id %q claimed by both %q and %q", tid, prev, m.ID)
		}
		twinOwners[tid] = m.ID
	}

	pageKey := m.RequiresPageKeyOptIn || m.AuthMode == "page-key"
	for _, r := range m.Routes {
		pageKey = pageKey || r.Twin.RequiresPageKeyOptIn || r.Twin.AuthMode == "page-key"
	}

	modes := []string{}
	if m.hasTwinRoutes() {
		modes = append(modes, "twin")
	}
	if m.hasHTMLRoutes() {
		modes = append(modes, "html")
	}
	if m.Catalog != nil {
		modes = append(modes, "catalog")
	}

	reg.manifests = append(reg.manifests, m)
	if reg.byID == nil {
		reg.byID = make(map[string]*DeclarativeAdapterManifest)
	}
	reg.byID[m.ID] = m
	reg.summaries = append(reg.summaries, DeclarativeAdapterSummary{
		ID:                   m.ID,
		Name:                 m.Name,
		Category:             m.Category,
		Description:          m.Description,
		Modes:                modes,
		Domains:              append([]string(nil), m.Domains...),
		UniversalEngine:      m.UniversalEngine,
		ExampleURLs:          append([]string(nil), m.ExampleURLs...),
		AuthMode:             m.AuthMode,
		RequiresPageKeyOptIn: pageKey,
		UserAgentProfile:     m.UserAgentProfile,
		MinIntervalMs:        m.MinIntervalMs,
		MaxCacheTtlMs:        m.MaxCacheTtlMs,
		MaxConcurrent:        m.MaxConcurrent,
		StrictRobots:         m.StrictRobots,
	})

	for _, d := range m.Domains {
		pat := strings.ToLower(strings.TrimSpace(d))
		if pat == "" {
			continue
		}
		if strings.HasPrefix(pat, "*.") && !strings.Contains(pat[2:], "*") {
			w := declarativeWildcard{kind: "suffix", pattern: pat[1:], adapter: m}
			reg.wildcards = append(reg.wildcards, w)
			if tail := lastTwoLabelsHost(pat[1:]); tail != "" {
				if reg.wildcardBySuffix == nil {
					reg.wildcardBySuffix = make(map[string][]declarativeWildcard)
				}
				reg.wildcardBySuffix[tail] = append(reg.wildcardBySuffix[tail], w)
			} else {
				reg.wildcardsOther = append(reg.wildcardsOther, w)
			}
		} else if strings.HasSuffix(pat, ".*") && !strings.Contains(pat[:len(pat)-2], "*") {
			w := declarativeWildcard{kind: "prefix", pattern: pat[:len(pat)-1], adapter: m}
			reg.wildcards = append(reg.wildcards, w)
			reg.wildcardsOther = append(reg.wildcardsOther, w)
		} else if strings.Contains(pat, "*") {
			w := declarativeWildcard{kind: "infix", pattern: pat, adapter: m}
			reg.wildcards = append(reg.wildcards, w)
			reg.wildcardsOther = append(reg.wildcardsOther, w)
		} else {
			reg.byHost[pat] = append(reg.byHost[pat], m)
		}
	}
	if m.UniversalEngine {
		reg.universal = append(reg.universal, m)
		for _, r := range m.Routes {
			entry := &universalRouteEntry{
				adapter: m,
				route:   r,
				order:   reg.univNextOrder,
			}
			reg.univNextOrder++
			indexUniversalRouteInRegistry(reg, entry)
		}
	}
	return nil
}

// maxEmbeddedCompiledManifestBytes caps the decompressed embedded bundle (the gzip ISIZE trailer is untrusted).
const maxEmbeddedCompiledManifestBytes = 32 << 20

// gunzipEmbeddedCompiledManifests decompresses manifests/compiled.json.gz into one buffer sized from the gzip
// ISIZE trailer. Decoding that buffer in place with json.Unmarshal avoids the ~8 MiB of doubling read buffers a
// streaming json.Decoder allocates for the 1.6 MB bundle, which in WASM would stay as grown linear memory.
func gunzipEmbeddedCompiledManifests() ([]byte, error) {
	gzBytes, err := fs.ReadFile(embeddedManifestFS, "manifests/compiled.json.gz")
	if err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	sizeHint := 0
	if n := len(gzBytes); n >= 4 {
		isize := int(uint32(gzBytes[n-4]) | uint32(gzBytes[n-3])<<8 | uint32(gzBytes[n-2])<<16 | uint32(gzBytes[n-1])<<24)
		if isize <= maxEmbeddedCompiledManifestBytes {
			sizeHint = isize
		}
	}
	var buf bytes.Buffer
	buf.Grow(sizeHint + bytes.MinRead) // ReadFrom wants MinRead spare bytes to detect EOF without regrowing
	if _, err := buf.ReadFrom(io.LimitReader(gz, maxEmbeddedCompiledManifestBytes)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// loadRegistry returns the embedded adapters, decoded once.
func loadRegistry() *declarativeRegistry {
	regOnce.Do(func() {
		reg := &declarativeRegistry{
			byHost: make(map[string][]*DeclarativeAdapterManifest),
		}
		seenIDs := make(map[string]bool)
		twinOwners := make(map[string]string)

		// Load canonical pre-compiled bundle (`manifests/compiled.json.gz`) produced by `npm run adapter:compile`.
		// Schema, strict ASCII keys, and PSL domain invariants are verified at compile time (`internal/adaptercompile`)
		// and in this package's tests (ValidateDeclarativeManifests).
		//
		// The bundle is decoded in place with json.Unmarshal (no streaming buffer copies) and each `dslV2` spec is
		// kept as raw JSON inside `raw` (dsl.LazySpec), decoded on first use into a bounded LRU. Unknown-field strictness and
		// spec decodability for these exact embedded bytes are pinned by TestEmbeddedCompiledBundleStrictDecode.
		raw, rErr := gunzipEmbeddedCompiledManifests()
		if rErr != nil {
			regInitErr = fmt.Errorf("read embedded manifests/compiled.json.gz: %w", rErr)
			defaultReg = reg
			return
		}

		var rawBundle struct {
			Version   int            `json:"version"`
			Manifests []dsl.RawBytes `json:"manifests"`
		}
		if dErr := dsl.UnmarshalSharingRaw(raw, &rawBundle); dErr != nil {
			regInitErr = fmt.Errorf("decode manifests/compiled.json: %w", dErr)
			panic("extract: " + regInitErr.Error())
		}
		if rawBundle.Version != 1 && rawBundle.Version != 2 {
			regInitErr = fmt.Errorf("unsupported compiled.json version %d", rawBundle.Version)
			panic("extract: " + regInitErr.Error())
		}
		type lazyManifestHeader struct {
			ID                   string                    `json:"id"`
			Name                 string                    `json:"name"`
			Category             string                    `json:"category"`
			Description          string                    `json:"description"`
			Domains              []string                  `json:"domains"`
			UniversalEngine      bool                      `json:"universalEngine,omitempty"`
			HashRoutes           bool                      `json:"hashRoutes,omitempty"`
			CompleteOutput       bool                      `json:"completeOutput,omitempty"`
			ExampleURLs          []string                  `json:"exampleUrls"`
			AuthMode             string                    `json:"auth_mode,omitempty"`
			RequiresPageKeyOptIn bool                      `json:"requires_page_key_opt_in,omitempty"`
			UserAgentProfile     string                    `json:"user_agent_profile,omitempty"`
			MinIntervalMs        int                       `json:"min_interval_ms,omitempty"`
			MaxCacheTtlMs        int                       `json:"max_cache_ttl_ms,omitempty"`
			MaxConcurrent        int                       `json:"max_concurrent,omitempty"`
			StrictRobots         bool                      `json:"strict_robots,omitempty"`
			DSL                  int                       `json:"dsl,omitempty"`
			DSLV2                *dsl.LazySpec             `json:"dslV2,omitempty"`
			Uses                 string                    `json:"uses,omitempty"`
			Params               map[string]string         `json:"params,omitempty"`
			Justification        string                    `json:"justification,omitempty"`
			Match                *DeclarativeMatchSpec     `json:"match,omitempty"`
			Twin                 *DeclarativeTwinSpec      `json:"twin,omitempty"`
			Extract              *DeclarativeExtractSpec   `json:"extract,omitempty"`
			Routes               dsl.RawBytes              `json:"routes,omitempty"`
			HTMLRoutes           dsl.RawBytes              `json:"htmlRoutes,omitempty"`
			Catalog              *DeclarativeCatalogConfig `json:"catalog,omitempty"`
		}
		n := len(rawBundle.Manifests)
		backing := make([]DeclarativeAdapterManifest, n)
		reg.manifests = make([]*DeclarativeAdapterManifest, 0, n)
		reg.summaries = make([]DeclarativeAdapterSummary, 0, n)
		reg.byID = make(map[string]*DeclarativeAdapterManifest, n)
		for i, rawManifest := range rawBundle.Manifests {
			var hdr lazyManifestHeader
			if dErr := dsl.UnmarshalSharingRaw(rawManifest, &hdr); dErr != nil {
				regInitErr = fmt.Errorf("decode manifests/compiled.json[%d]: %w", i, dErr)
				panic("extract: " + regInitErr.Error())
			}
			m := &backing[i]
			*m = DeclarativeAdapterManifest{
				ID:                   hdr.ID,
				Name:                 hdr.Name,
				Category:             hdr.Category,
				Description:          hdr.Description,
				Domains:              hdr.Domains,
				UniversalEngine:      hdr.UniversalEngine,
				HashRoutes:           hdr.HashRoutes,
				CompleteOutput:       hdr.CompleteOutput,
				ExampleURLs:          hdr.ExampleURLs,
				AuthMode:             hdr.AuthMode,
				RequiresPageKeyOptIn: hdr.RequiresPageKeyOptIn,
				UserAgentProfile:     hdr.UserAgentProfile,
				MinIntervalMs:        hdr.MinIntervalMs,
				MaxCacheTtlMs:        hdr.MaxCacheTtlMs,
				MaxConcurrent:        hdr.MaxConcurrent,
				StrictRobots:         hdr.StrictRobots,
				DSL:                  hdr.DSL,
				DSLV2:                hdr.DSLV2,
				Uses:                 hdr.Uses,
				Params:               hdr.Params,
				Justification:        hdr.Justification,
				Match:                hdr.Match,
				Twin:                 hdr.Twin,
				Extract:              hdr.Extract,
				Catalog:              hdr.Catalog,
			}
			if hdr.Routes.HasArrayElements() || hdr.HTMLRoutes.HasArrayElements() {
				m.lazy = &lazyManifestRoutes{rawRoutes: hdr.Routes, rawHTMLRoutes: hdr.HTMLRoutes}
				if m.UniversalEngine || m.Match != nil ||
					bytes.Contains(hdr.Routes, []byte("page-key")) ||
					bytes.Contains(hdr.Routes, []byte("requiresPageKeyOptIn")) ||
					bytes.Contains(hdr.Routes, []byte("requires_page_key_opt_in")) {
					m.ensureRoutes()
					m.lazy = nil
				}
			}
			if regErr := registerManifestInRegistry(reg, m, seenIDs, twinOwners); regErr != nil {
				regInitErr = regErr
				panic("extract: " + regInitErr.Error())
			}
		}
		defaultReg = reg
	})
	if regInitErr != nil {
		panic("extract: " + regInitErr.Error())
	}
	return defaultReg
}

// ListDeclarativeAdapters returns metadata summaries for all embedded declarative site adapters.
func ListDeclarativeAdapters() []DeclarativeAdapterSummary {
	reg := loadRegistry()
	out := make([]DeclarativeAdapterSummary, len(reg.summaries))
	for i, s := range reg.summaries {
		out[i] = DeclarativeAdapterSummary{
			ID:                   s.ID,
			Name:                 s.Name,
			Category:             s.Category,
			Description:          s.Description,
			Modes:                slices.Clone(s.Modes),
			Domains:              append([]string(nil), s.Domains...),
			UniversalEngine:      s.UniversalEngine,
			ExampleURLs:          append([]string(nil), s.ExampleURLs...),
			AuthMode:             s.AuthMode,
			RequiresPageKeyOptIn: s.RequiresPageKeyOptIn,
			UserAgentProfile:     s.UserAgentProfile,
			MinIntervalMs:        s.MinIntervalMs,
			MaxCacheTtlMs:        s.MaxCacheTtlMs,
			MaxConcurrent:        s.MaxConcurrent,
			StrictRobots:         s.StrictRobots,
		}
	}
	return out
}

// FindDeclarativeAdapters filters and ranks embedded declarative site adapters by optional query and category.
func FindDeclarativeAdapters(query, category string, limit int) []DeclarativeAdapterSummary {
	all := ListDeclarativeAdapters()
	catNorm := strings.ToLower(strings.TrimSpace(category))
	qNorm := strings.ToLower(strings.TrimSpace(query))
	qCompact := strings.ReplaceAll(strings.ReplaceAll(qNorm, " ", ""), "-", "")
	tokens := strings.Fields(qNorm)
	genericTokens := map[string]bool{
		"news": true, "api": true, "data": true, "docs": true, "store": true, "feed": true, "search": true,
	}

	type scored struct {
		item  DeclarativeAdapterSummary
		score int
	}
	var matches []scored
	for _, a := range all {
		if catNorm != "" && a.Category != catNorm {
			continue
		}
		if len(tokens) == 0 {
			matches = append(matches, scored{item: a, score: 1})
			continue
		}
		idLower := strings.ToLower(a.ID)
		idSpaced := strings.ReplaceAll(idLower, "-", " ")
		idCompact := strings.ReplaceAll(idLower, "-", "")
		nameLower := strings.ToLower(a.Name)
		haystack := idLower + " " + nameLower + " " + a.Category + " " + strings.ToLower(a.Description) + " " + strings.ToLower(strings.Join(a.Domains, " "))
		sc := 0
		if qNorm != "" {
			if idLower == qNorm || idSpaced == qNorm || (len(qCompact) >= 4 && idCompact == qCompact) {
				sc += 24
			} else if strings.Contains(nameLower, qNorm) {
				sc += 18
			}
		}
		for _, tok := range tokens {
			isGeneric := genericTokens[tok] && len(tokens) > 1
			if idLower == tok {
				sc += 10
			} else if strings.Contains(idLower, tok) {
				if isGeneric {
					sc += 1
				} else {
					sc += 6
				}
			}
			for _, dom := range a.Domains {
				if strings.Contains(strings.ToLower(dom), tok) {
					if isGeneric {
						sc += 1
					} else {
						sc += 6
					}
					break
				}
			}
			if strings.Contains(haystack, tok) {
				if isGeneric {
					sc += 1
				} else {
					sc += 2
				}
			}
		}
		if sc > 0 {
			matches = append(matches, scored{item: a, score: sc})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].item.ID < matches[j].item.ID
	})
	if len(tokens) <= 3 && len(matches) > 1 && matches[0].score >= 18 {
		cutoff := (matches[0].score * 35) / 100
		kept := matches[:0]
		for _, m := range matches {
			if m.score >= cutoff {
				kept = append(kept, m)
			}
		}
		matches = kept
	}
	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]DeclarativeAdapterSummary, len(matches))
	for i, m := range matches {
		out[i] = m.item
	}
	return out
}

func matchesHostPatternLinear(host, rawPat string) bool {
	pat := strings.ToLower(strings.TrimSpace(rawPat))
	if pat == "" {
		return false
	}
	if !strings.Contains(pat, "*") {
		return host == pat
	}
	if strings.HasPrefix(pat, "*.") && !strings.Contains(pat[2:], "*") {
		suf := pat[1:]
		return strings.HasSuffix(host, suf) && len(host) > len(suf)
	}
	if strings.HasSuffix(pat, ".*") && !strings.Contains(pat[:len(pat)-2], "*") {
		pre := pat[:len(pat)-1]
		return strings.HasPrefix(host, pre) && len(host) > len(pre)
	}
	parts := strings.Split(pat, "*")
	if parts[0] != "" && !strings.HasPrefix(host, parts[0]) {
		return false
	}
	lastPart := parts[len(parts)-1]
	if lastPart != "" && !strings.HasSuffix(host, lastPart) {
		return false
	}
	cursor := len(parts[0])
	endBound := len(host) - len(lastPart)
	if cursor > endBound {
		return false
	}
	for i := 1; i < len(parts)-1; i++ {
		mid := parts[i]
		if mid == "" {
			continue
		}
		idx := strings.Index(host[cursor:endBound], mid)
		if idx < 0 {
			return false
		}
		cursor += idx + len(mid)
	}
	return true
}

// MaterializeDSLV2Specs decodes every `dslV2` spec of m (manifest, then routes, then htmlRoutes) and returns
// the first decode error. `dslV2` fields are *dsl.LazySpec, whose UnmarshalJSON only records the JSON bytes so the
// embedded bundle stays compact in WASM linear memory (see dsl.LazySpec). Every path that decodes a manifest from
// untrusted input calls this right after json decoding, so malformed specs still fail at parse time with the same
// error Spec.UnmarshalJSON returned when the fields were *dsl.Spec.
func MaterializeDSLV2Specs(m *DeclarativeAdapterManifest) error {
	if m == nil {
		return nil
	}
	if err := m.DSLV2.Validate(); err != nil {
		return err
	}
	for i := range m.Routes {
		if err := m.Routes[i].DSLV2.Validate(); err != nil {
			return err
		}
	}
	for i := range m.HTMLRoutes {
		if err := m.HTMLRoutes[i].DSLV2.Validate(); err != nil {
			return err
		}
	}
	return nil
}
