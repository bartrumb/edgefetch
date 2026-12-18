package extract

import (
	"bytes"
	"compress/gzip"
	"embed"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"io/fs"
	"math"
	"net"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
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

// DeclarativeTwinCompanionSpec is a bounded text fetch whose body is spliced into the twin's JSON object as
// IntoField before formatting. Its host must be one of the manifest's domains or an approved cross-domain twin
// host (H7), like any twin host.
type DeclarativeTwinCompanionSpec struct {
	FetchURL  string `json:"fetchUrl"`
	IntoField string `json:"intoField"`
	Accept    string `json:"accept,omitempty"`
	MaxBytes  int    `json:"maxBytes,omitempty"`
}

// defaultTwinCompanionMaxBytes caps a companion document when the manifest sets no maxBytes.
const defaultTwinCompanionMaxBytes = 512 << 10

// DeclarativeDetectOnlySpec describes structured guidance for detect-only / official-API-only targets.
type DeclarativeDetectOnlySpec struct {
	OfficialAPI         string `json:"official_api,omitempty"`
	RecommendedMCP      string `json:"recommended_mcp,omitempty"`
	HandoffAdapter      string `json:"handoff_adapter,omitempty"`
	AllowJSONLDFallback bool   `json:"allow_json_ld_fallback,omitempty"`
	Reason              string `json:"reason,omitempty"`
	Guidance            string `json:"guidance,omitempty"`
}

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
	CommerceMode            string              `json:"commerceMode,omitempty"`
	JSONMode                string              `json:"jsonMode,omitempty"`
	IcimsPortal             bool                `json:"icimsPortal,omitempty"`
	TextMode                string              `json:"textMode,omitempty"`
	PathParam               string              `json:"pathParam,omitempty"`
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
	DetectOnly           *DeclarativeDetectOnlySpec `json:"detect_only,omitempty"`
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

// DeclarativeResolveOptions controls twin resolution behavior (e.g. `page-key` twins default ON when nil).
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
	return ptr == nil || *ptr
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
	CompanionURL         string
	CompanionField       string
	CompanionAccept      string
	CompanionMaxBytes    int
	Kind                 classify.Kind
	Accept               string
	Method               string
	RequestBody          string
	ContentType          string
	Headers              map[string]string
	RequiresPageKeyOptIn bool
	AuthMode             string
	UserAgentProfile     string
	MinIntervalMs        int
	MaxCacheTtlMs        int
	MaxConcurrent        int
	StrictRobots         bool

	route           DeclarativeRouteSpec
	params          map[string]string
	origURL         string
	domains         []string
	universalEngine bool
}

// CommerceMode returns the matched route's commerceMode (if any).
func (m *DeclarativeTwinMatch) CommerceMode() string {
	if m == nil {
		return ""
	}
	if m.route.Extract.CommerceMode != "" {
		return m.route.Extract.CommerceMode
	}
	if m.route.Uses != "" {
		if ext, ok, err := resolveTwinUsesToExtractGo(m.route.Uses, m.route.Twin.Kind); err == nil && ok {
			return ext.CommerceMode
		}
	}
	return ""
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

// AllowCrossOriginRedirects reports whether this twin route is vetted to follow a trusted cross-origin CDN/S3 redirect.
func (m *DeclarativeTwinMatch) AllowCrossOriginRedirects() bool {
	if m == nil {
		return false
	}
	id := m.AdapterID
	if id == "" {
		id = m.ID
	}
	if (id == "ofac-sdn" || m.ID == "ofac-sdn") && isOfacSdnTrustedSourceURLGo(m.FetchURL) {
		return true
	}
	if (id == "musicbrainz-coverart" || m.ID == "musicbrainz-coverart") && isCoverArtArchiveSourceURLGo(m.FetchURL) {
		return true
	}
	return false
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
	regOnce      sync.Once
	defaultReg   *declarativeRegistry
	regInitErr   error
	activeRegPtr atomic.Pointer[declarativeRegistry]
)

var approvedWildcardDomainPatternsGo = map[string]bool{
	"*.arcgis.com":         true,
	"*.bamboohr.com":       true,
	"*.breezy.hr":          true,
	"*.recruitee.com":      true,
	"*.jobs.personio.de":   true,
	"*.jobs.personio.com":  true,
	"*.oraclecloud.com":    true,
	"gitlab.*":             true,
	"*.icims.com":          true,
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
	// Wave 3 B1 Category A
	"*.civicclerk.com":      true,
	"*.primegov.com":        true,
	"*.escribemeetings.com": true,
	"*.novusagenda.com":     true,
	"*.civicweb.net":        true,
	"*.opengov.com":         true,
	"*.bonfirehub.com":      true,
	"*.hub.arcgis.com":      true,
	"*.opendata.arcgis.com": true,
	"*.opendatasoft.com":    true,
	"*.junar.com":           true,
	// Wave 3 B1 Category B
	"*.edlio.com":             true,
	"*.apptegy.us":            true,
	"*.sites.thrillshare.com": true,
	"*.acalog.com":            true,
	"*.coursedog.com":         true,
	"*.instructure.com":       true,
	// Wave 3 B1 Category C
	"*.governmentjobs.com":   true,
	"*.schooljobs.com":       true,
	"*.bullhornstaffing.com": true,
	"*.taleo.net":            true,
	"*.paradox.ai":           true,
	"*.jobdiva.com":          true,
	"*.ceipal.com":           true,
	"*.zohorecruit.com":      true,
	"*.freshteam.com":        true,
	"*.homerun.co":           true,
	"*.healthcaresource.com": true,
	// Wave 3 B2 Category E
	"*.chambermaster.com": true,
	"*.growthzoneapp.com": true,
	"*.wildapricot.org":   true,
	"*.memberclicks.net":  true,
	"*.site-ym.com":       true,
	// Wave 3 B2 Categories F/G/H
	"*.appfolio.com":       true,
	"*.managebuilding.com": true,
	"*.propertyware.com":   true,
	"*.rentmanager.com":    true,
	"*.rentcafe.com":       true,
	"*.entrata.com":        true,
	"*.realpage.com":       true,
	"*.idxbroker.com":      true,
	"*.popmenu.com":        true,
	"*.getbento.com":       true,
	"*.q4web.com":          true,
	"*.prowly.com":         true,
	"*.prezly.com":         true,
	// Wave 3 B2 Category I
	"*.aftership.com": true,
	"*.narvar.com":    true,
	"*.gorgias.help":  true,
	"*.reamaze.com":   true,
	// Wave 3 B5 Category P
	"*.craigslist.org":   true,
	"*.gumroad.com":      true,
	"*.lemonsqueezy.com": true,
	// Wave 3 B6 Category R
	"*.bandcamp.com": true,
}

var reservedCoreATSDomainsGo = map[string]bool{
	"jobs.ashbyhq.com":    true,
	"*.myworkdayjobs.com": true,
	"*.myworkdaysite.com": true,
}

var approvedCrossDomainTwinHostsGo = map[string]map[string]bool{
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

var approvedSAPATSExactExemptionsGo = map[string]bool{
	"enterprise-ats:jobs.smartrecruiters.com": true,
	"enterprise-ats:jobs.jobvite.com":         true,
	"gem-ats:jobs.gem.com":                    true,
	"ukg-paylocity-dover:jobs.dover.com":      true,
	"paradox-olivia:jobs.mchire.com":          true,
	"staffing-ats-pack:jobs.crelate.com":      true,
	"smb-ats-full:jobs.manatal.com":           true,
	"edu-job-boards:jobs.chronicle.com":       true,
}

var approvedPathDisjointExactExemptionsGo = map[string]bool{
	"cpsc-ebike-incidents|cpsc-recalls:saferproducts.gov":     true,
	"cpsc-ebike-incidents|cpsc-recalls:www.saferproducts.gov": true,
}

func isExemptPathDisjointExactClaimGo(ownerA, ownerB, exactDom string) bool {
	if ownerA > ownerB {
		ownerA, ownerB = ownerB, ownerA
	}
	return approvedPathDisjointExactExemptionsGo[ownerA+"|"+ownerB+":"+exactDom]
}

func claimedRegistrableDomainsGo(domains []string) map[string]bool {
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

func isExemptSAPATSExactClaimGo(wildOwnerID, wildPat, exactOwnerID, exactDom string) bool {
	return wildOwnerID == "sap-rmk-jibe" && wildPat == "jobs.*.com" && approvedSAPATSExactExemptionsGo[exactOwnerID+":"+exactDom]
}

var knownSocrataHostsGo = map[string]bool{
	"data.cityofnewyork.us": true, "data.sfgov.org": true, "data.sf.gov": true, "data.seattle.gov": true,
	"data.cityofchicago.org": true, "data.lacity.org": true, "data.wa.gov": true, "data.nj.gov": true,
	"data.colorado.gov": true, "data.texas.gov": true, "data.ny.gov": true, "data.ct.gov": true,
	"data.oregon.gov": true, "data.austintexas.gov": true, "data.nola.gov": true, "data.cincinnati-oh.gov": true,
	"data.cambridgema.gov": true, "data.montgomerycountymd.gov": true, "data.brla.gov": true,
	"data.cdc.gov": true, "data.cms.gov": true, "data.medicare.gov": true,
}

func isValidAdapterIDGo(s string) bool {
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

func checkASCIIPrintableKeyGo(k string) error {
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

func validateValueAgainstReflectTypeGo(v any, t reflect.Type, pathLabel string) error {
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
			if err := checkASCIIPrintableKeyGo(k); err != nil {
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
			if err := checkASCIIPrintableKeyGo(k); err != nil {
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
				if err := checkASCIIPrintableKeyGo(k); err != nil {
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
	return validateValueAgainstReflectTypeGo(top, reflect.TypeOf(DeclarativeAdapterManifest{}), "manifest")
}

func isValidAuthModeGo(mode string) bool {
	switch mode {
	case "", "pub", "page-key", "key", "html", "detect-only":
		return true
	default:
		return false
	}
}

func validateSafeTwinTransportGo(scope string, twin DeclarativeTwinSpec) error {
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

func validateManifestRulesGo(m *DeclarativeAdapterManifest) error {
	if !isValidAdapterIDGo(m.ID) {
		return fmt.Errorf("manifest has invalid id %q", m.ID)
	}
	if strings.TrimSpace(m.Name) == "" || len(m.Domains) == 0 || len(m.ExampleURLs) == 0 {
		return fmt.Errorf("manifest %q missing required metadata", m.ID)
	}
	if !isValidAuthModeGo(m.AuthMode) {
		return fmt.Errorf("manifest %q has invalid auth_mode %q", m.ID, m.AuthMode)
	}
	if m.UserAgentProfile != "" {
		if len(m.UserAgentProfile) > 128 {
			return fmt.Errorf("manifest %q user_agent_profile exceeds 128 chars", m.ID)
		}
		for idx := 0; idx < len(m.UserAgentProfile); idx++ {
			if m.UserAgentProfile[idx] < 0x20 || m.UserAgentProfile[idx] > 0x7e {
				return fmt.Errorf("manifest %q user_agent_profile must be printable ASCII", m.ID)
			}
		}
	}
	if m.MinIntervalMs < 0 || m.MinIntervalMs > 604_800_000 {
		return fmt.Errorf("manifest %q min_interval_ms (%d) out of range", m.ID, m.MinIntervalMs)
	}
	if m.MaxCacheTtlMs < 0 || m.MaxCacheTtlMs > 604_800_000 {
		return fmt.Errorf("manifest %q max_cache_ttl_ms (%d) out of range", m.ID, m.MaxCacheTtlMs)
	}
	if m.MaxConcurrent < 0 || m.MaxConcurrent > 100 {
		return fmt.Errorf("manifest %q max_concurrent (%d) out of range", m.ID, m.MaxConcurrent)
	}
	if m.DetectOnly != nil && m.DetectOnly.HandoffAdapter != "" && !isValidAdapterIDGo(m.DetectOnly.HandoffAdapter) {
		return fmt.Errorf("manifest %q detect_only.handoff_adapter %q is invalid", m.ID, m.DetectOnly.HandoffAdapter)
	}
	switch m.Category {
	case "developer", "genai", "jobs", "finance", "public-records", "research-health", "commerce-social":
	default:
		return fmt.Errorf("manifest %q has invalid category %q", m.ID, m.Category)
	}
	for _, rawDom := range m.Domains {
		pat := strings.ToLower(strings.TrimSpace(rawDom))
		if pat == "" || pat == "*" || pat == "*.*" || strings.ContainsAny(pat, " \t\r\n/\\:?#@") {
			return fmt.Errorf("manifest %q domain %q is forbidden (M2)", m.ID, rawDom)
		}
		for idx := 0; idx < len(pat); idx++ {
			if pat[idx] < 0x20 || pat[idx] > 0x7e {
				return fmt.Errorf("manifest %q non-ASCII domain %q is forbidden", m.ID, rawDom)
			}
		}
		if reservedCoreATSDomainsGo[pat] {
			return fmt.Errorf("manifest %q domain %q is reserved by a built-in core ATS adapter and is forbidden (M2)", m.ID, rawDom)
		}
		if strings.Contains(pat, "*") {
			if strings.HasPrefix(pat, "*.") && !strings.Contains(pat[2:], "*") {
				rest := pat[2:]
				isBuiltInShopify := m.ID == "shopify" && pat == "*.myshopify.com"
				if !isBuiltInShopify && (IsPublicOrPrivateSuffix(rest) || HasPrivateSharedHostingSuffix(rest)) {
					return fmt.Errorf("manifest %q overly broad TLD/eTLD/hosting wildcard %q is forbidden (M2)", m.ID, rawDom)
				}
			}
			if strings.HasSuffix(pat, ".*") {
				pre := pat[:len(pat)-2]
				if len(pre) < 3 || strings.Contains(pre, "*") {
					return fmt.Errorf("manifest %q invalid prefix wildcard %q is forbidden (M2)", m.ID, rawDom)
				}
			}
		} else if IsPublicOrPrivateSuffix(pat) || HasPrivateSharedHostingSuffix(pat) {
			return fmt.Errorf("manifest %q claims forbidden public or private shared-hosting suffix in domain %q (H7)", m.ID, rawDom)
		}
	}
	for _, ex := range m.ExampleURLs {
		exNoFrag := ex
		if hashIdx := strings.IndexByte(exNoFrag, '#'); hashIdx >= 0 {
			exNoFrag = exNoFrag[:hashIdx]
		}
		if !isSafePublicTwinURL(exNoFrag) {
			return fmt.Errorf("manifest %q exampleUrl %q must be a safe public https:// URL", m.ID, ex)
		}
	}
	if m.Catalog != nil {
		plat := strings.ToLower(strings.TrimSpace(m.Catalog.Platform))
		if plat != "shopify" && plat != "woocommerce" {
			return fmt.Errorf("manifest %q has unsupported catalog.platform %q (expected \"shopify\" or \"woocommerce\")", m.ID, m.Catalog.Platform)
		}
	}

	if m.DSL != 0 && m.DSL != 1 && m.DSL != dsl.Version2 {
		return fmt.Errorf("manifest %q has unsupported dsl version %d (expected 1 or 2)", m.ID, m.DSL)
	}

	// A top-level dslV2 next to routes[] (and no single-route fields) is the routes' shared spec (P35), not the shorthand.
	sharedRouteSpec := manifestSharesRouteDSLV2(m)
	hasSingle := m.Match != nil || m.Twin != nil || m.Extract != nil || (m.DSLV2 != nil && !sharedRouteSpec) || m.Uses != "" || len(m.Params) > 0 || m.Justification != ""
	if sharedRouteSpec {
		if m.DSL != dsl.Version2 {
			return fmt.Errorf("manifest %q %s", m.ID, SharedRouteDSLV2ErrNeedsDSL2)
		}
		if resolveSharedRouteDSLV2(m) == 0 {
			return fmt.Errorf("manifest %q %s", m.ID, SharedRouteDSLV2ErrUnused)
		}
	}
	if m.Twin != nil {
		if !isValidAuthModeGo(m.Twin.AuthMode) {
			return fmt.Errorf("manifest %q twin has invalid auth_mode %q", m.ID, m.Twin.AuthMode)
		}
		if err := validateSafeTwinTransportGo(fmt.Sprintf("manifest %q twin", m.ID), *m.Twin); err != nil {
			return err
		}
		if m.Twin.MaxBytes != 0 && (m.Twin.MaxBytes < 16_384 || m.Twin.MaxBytes > (4<<20)) {
			return fmt.Errorf("manifest %q twin.maxBytes (%d) must be between 16384 and %d", m.ID, m.Twin.MaxBytes, 4<<20)
		}
	}
	if hasSingle {
		if m.Match == nil || m.Twin == nil {
			return fmt.Errorf("manifest %q single-route shorthand requires match, twin, and exactly one of extract, dslV2, or uses", m.ID)
		}
		singleChoices := 0
		if m.Extract != nil {
			singleChoices++
		}
		if m.DSLV2 != nil {
			singleChoices++
		}
		if m.Uses != "" {
			singleChoices++
		}
		if singleChoices != 1 {
			return fmt.Errorf("manifest %q single-route shorthand must set exactly one of extract, dslV2, or uses (mutual exclusion)", m.ID)
		}
		if m.DSLV2 != nil && m.DSL != dsl.Version2 {
			return fmt.Errorf("manifest %q top-level dslV2 requires dsl: 2", m.ID)
		}
		if m.Uses == "" && (len(m.Params) > 0 || m.Justification != "") {
			return fmt.Errorf("manifest %q params/justification require uses", m.ID)
		}
		if len(m.Routes) == 0 {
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
		}
	}
	if len(m.Routes) == 0 && len(m.HTMLRoutes) == 0 && m.Catalog == nil && m.DetectOnly == nil {
		return fmt.Errorf("manifest %q must define routes, match/twin/extract, htmlRoutes, catalog, or detect_only", m.ID)
	}

	for i, r := range m.Routes {
		if !isValidAuthModeGo(r.Twin.AuthMode) {
			return fmt.Errorf("manifest %q route %d twin has invalid auth_mode %q", m.ID, i, r.Twin.AuthMode)
		}
		if r.Twin.Kind != "json" && r.Twin.Kind != "text" {
			return fmt.Errorf("manifest %q route %d has unsupported twin kind %q", m.ID, i, r.Twin.Kind)
		}
		if r.Twin.ID != "" && !isValidAdapterIDGo(r.Twin.ID) {
			return fmt.Errorf("manifest %q route %d has invalid twin.id %q", m.ID, i, r.Twin.ID)
		}
		if err := validateSafeTwinTransportGo(fmt.Sprintf("manifest %q route %d twin", m.ID, i), r.Twin); err != nil {
			return err
		}
		if r.Twin.MaxBytes != 0 && (r.Twin.MaxBytes < 16_384 || r.Twin.MaxBytes > (4<<20)) {
			return fmt.Errorf("manifest %q route %d twin.maxBytes (%d) must be between 16384 and %d", m.ID, i, r.Twin.MaxBytes, 4<<20)
		}
		if !validTwinFallbackFetchURLGo(r.Twin.FallbackFetchURL) {
			return fmt.Errorf("manifest %q route %d twin.fallbackFetchUrl must be an absolute https:// URL template", m.ID, i)
		}
		if t := r.Twin.NotFoundText; t != "" && (strings.TrimSpace(t) == "" || len(t) > maxTwinNotFoundTextChars) {
			return fmt.Errorf("manifest %q route %d twin.notFoundText must be 1..%d chars", m.ID, i, maxTwinNotFoundTextChars)
		}
		if c := r.Twin.Companion; c != nil {
			if r.Twin.Kind != "json" {
				return fmt.Errorf("manifest %q route %d twin.companion requires a json twin", m.ID, i)
			}
			if c.FetchURL == "" || !validTwinFallbackFetchURLGo(c.FetchURL) {
				return fmt.Errorf("manifest %q route %d twin.companion.fetchUrl must be an absolute https:// URL template", m.ID, i)
			}
			if !isValidCompanionFieldGo(c.IntoField) {
				return fmt.Errorf("manifest %q route %d twin.companion.intoField %q must be a simple field name", m.ID, i, c.IntoField)
			}
			if c.MaxBytes != 0 && (c.MaxBytes < 4096 || c.MaxBytes > (1<<20)) {
				return fmt.Errorf("manifest %q route %d twin.companion.maxBytes (%d) must be between 4096 and %d", m.ID, i, c.MaxBytes, 1<<20)
			}
			if len(c.Accept) > 128 {
				return fmt.Errorf("manifest %q route %d twin.companion.accept exceeds 128 chars", m.ID, i)
			}
		}
		fu := r.Twin.FetchURL
		if fu != "{requestUrl}" {
			if !strings.HasPrefix(fu, "https://") && !strings.HasPrefix(fu, "{origin}/") {
				return fmt.Errorf("manifest %q route %d fetchUrl must use https://", m.ID, i)
			}
			if strings.Contains(fu, "{host}") || strings.Contains(fu, "{origin}") {
				if (!strings.HasPrefix(fu, "https://{host}/") && !strings.HasPrefix(fu, "{origin}/")) ||
					strings.HasPrefix(fu, "https://{host}//") || strings.HasPrefix(fu, "{origin}//") {
					return fmt.Errorf("manifest %q route %d cannot interpolate {host}/{origin} into non-origin URL %q (M2)", m.ID, i, fu)
				}
				restAfterOrigin := strings.TrimPrefix(fu, "https://{host}/")
				if strings.HasPrefix(fu, "{origin}/") {
					restAfterOrigin = strings.TrimPrefix(fu, "{origin}/")
				}
				if strings.Contains(restAfterOrigin, "{origin}") {
					return fmt.Errorf("manifest %q route %d cannot repeat {origin} in fetchUrl %q (M2)", m.ID, i, fu)
				}
				dynSample := expandTemplate(fu, func(k string) string {
					switch k {
					case "host":
						return "example.com"
					case "origin":
						return "https://example.com"
					default:
						return "sample"
					}
				})
				parsedDyn, dErr := url.Parse(dynSample)
				if dErr != nil || !isSafePublicTwinURL(dynSample) || strings.ToLower(parsedDyn.Hostname()) != "example.com" {
					return fmt.Errorf("manifest %q route %d fetchUrl failed same-origin public HTTPS check: %q", m.ID, i, fu)
				}
			}
			if !strings.HasPrefix(fu, "https://{host}/") && !strings.HasPrefix(fu, "{origin}/") {
				sample := expandTemplate(fu, func(string) string { return "sample" })
				if !isSafePublicTwinURL(sample) {
					return fmt.Errorf("manifest %q route %d fetchUrl failed public HTTPS check: %q", m.ID, i, fu)
				}
				if parsedSample, err := url.Parse(sample); err == nil {
					h := strings.TrimSuffix(strings.ToLower(parsedSample.Hostname()), ".")
					if IsPublicOrPrivateSuffix(h) || HasPrivateSharedHostingSuffix(h) {
						return fmt.Errorf("manifest %q route %d fetchUrl targets forbidden public or shared-hosting suffix: %q", m.ID, i, fu)
					}
				}
			}
		}
	}
	sharedSpecChecked := false
	for i, hr := range m.HTMLRoutes {
		if hr.ID != "" && !isValidAdapterIDGo(hr.ID) {
			return fmt.Errorf("manifest %q htmlRoute %d has invalid id %q", m.ID, i, hr.ID)
		}
		if (hr.Mode != "") == (hr.Uses != "") {
			return fmt.Errorf("manifest %q htmlRoute %d must set exactly one of mode or uses (never both)", m.ID, i)
		}
		if hr.Uses != "" {
			if hr.DSLV2 != nil || hr.Extract != nil || hr.XML != nil || len(hr.Vars) > 0 || hr.CleanPreset != "" {
				return fmt.Errorf("manifest %q htmlRoute %d cannot combine uses with pure-data mode/dslV2/vars/extract/xml fields", m.ID, i)
			}
			if err := validateRouteUsesFieldsGo(fmt.Sprintf("manifest %q htmlRoute %d", m.ID, i), hr.Uses, hr.Params, hr.Justification, true, ""); err != nil {
				return err
			}
		} else {
			if len(hr.Params) > 0 || hr.Justification != "" {
				return fmt.Errorf("manifest %q htmlRoute %d params/justification require uses", m.ID, i)
			}
			if hr.Mode == "dsl_v2" {
				if hr.DSLV2 == nil {
					return fmt.Errorf("manifest %q htmlRoute %d mode \"dsl_v2\" requires dslV2", m.ID, i)
				}
				inherited := sharedRouteSpec && hr.DSLV2 == m.DSLV2
				if !(inherited && sharedSpecChecked) {
					sharedSpecChecked = sharedSpecChecked || inherited
					if spec, err := hr.DSLV2.Get(); err != nil {
						return err
					} else if err := validateDSLV2SpecGo(fmt.Sprintf("manifest %q htmlRoute %d dslV2", m.ID, i), *spec, 0); err != nil {
						return err
					}
				}
			} else if hr.DSLV2 != nil {
				return fmt.Errorf("manifest %q htmlRoute %d sets dslV2 without mode: \"dsl_v2\"", m.ID, i)
			}
		}
	}
	for i, r := range m.Routes {
		hasExtract := !isZeroDeclarativeExtractSpec(r.Extract)
		hasDSLV2 := r.DSLV2 != nil
		hasUses := r.Uses != ""
		if hasUses {
			if hasExtract || hasDSLV2 {
				return fmt.Errorf("manifest %q route %d cannot combine uses with extract or dslV2 (mutual exclusion)", m.ID, i)
			}
			if err := validateRouteUsesFieldsGo(fmt.Sprintf("manifest %q route %d", m.ID, i), r.Uses, r.Params, r.Justification, false, r.Twin.Kind); err != nil {
				return err
			}
		} else {
			if len(r.Params) > 0 || r.Justification != "" {
				return fmt.Errorf("manifest %q route %d params/justification require uses", m.ID, i)
			}
			if hasDSLV2 && hasExtract {
				return fmt.Errorf("manifest %q route %d cannot combine dslV2 with extract (mutual exclusion)", m.ID, i)
			}
			// An inherited shared spec (P35) is one definition: validate it once, not once per route.
			inherited := sharedRouteSpec && r.DSLV2 == m.DSLV2
			if hasDSLV2 && !(inherited && sharedSpecChecked) {
				sharedSpecChecked = sharedSpecChecked || inherited
				if spec, err := r.DSLV2.Get(); err != nil {
					return err
				} else if err := validateDSLV2SpecGo(fmt.Sprintf("manifest %q route %d dslV2", m.ID, i), *spec, 0); err != nil {
					return err
				}
			}
		}
	}
	if err := validateManifestTemplateLiteralsGo(m); err != nil {
		return err
	}
	return nil
}

// CheckApprovedWildcardDomains verifies that every wildcard domain pattern in m is on the pinned M2 allowlist.
func CheckApprovedWildcardDomains(m *DeclarativeAdapterManifest) error {
	if m == nil {
		return nil
	}
	for _, rawDom := range m.Domains {
		normDom := strings.ToLower(strings.TrimSpace(rawDom))
		if strings.Contains(normDom, "*") && !approvedWildcardDomainPatternsGo[normDom] {
			return fmt.Errorf("[%s] Unapproved wildcard domain pattern %q is forbidden — must be allowlisted in APPROVED_WILDCARD_DOMAIN_PATTERNS (M2)", m.ID, rawDom)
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
	if err := validateManifestRulesGo(&m); err != nil {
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

// ValidateDeclarativeManifests enforces full compiler-equivalent security invariants across a manifest slice:
// per-manifest schema/host/twin/catalog validation, approved wildcard allowlist, reserved core ATS domains,
// exactOwners uniqueness + MatchesApprovedWildcard collision rejection, and same-registrable-domain twin.fetchUrl checks (H7).
func ValidateDeclarativeManifests(manifests []DeclarativeAdapterManifest) error {
	for i := range manifests {
		m := manifests[i]
		if err := validateManifestRulesGo(&m); err != nil {
			return err
		}
	}
	return ValidateDeclarativeManifestSetClaims(manifests)
}

// ValidateDeclarativeManifestSetClaims enforces cross-manifest and host-claim invariants across a manifest slice
// whose per-manifest schema/DSL rules were already validated via ParseDeclarativeManifest / validateManifestRulesGo:
// unique manifest and twin IDs (M2), catalog.platform uniqueness (H7), reserved core ATS domains (M2), approved
// wildcard allowlist + exact/wildcard overlap rejection (H7), and same-registrable-domain twin/companion fetchUrl checks (H7).
func ValidateDeclarativeManifestSetClaims(manifests []DeclarativeAdapterManifest) error {
	seenIDs := make(map[string]bool, len(manifests))
	twinOwners := make(map[string]string, len(manifests))
	exactOwners := make(map[string]string, len(manifests)*2)
	wildcardOwners := make(map[string]string, 32)
	catalogOwners := make(map[string]string, 2)
	type domainClaim struct {
		id      string
		pattern string
	}
	wildcardClaims := make([]domainClaim, 0, 32)

	for i := range manifests {
		m := manifests[i]
		routes := m.Routes
		if len(routes) == 0 && m.Match != nil && m.Twin != nil {
			routes = []DeclarativeRouteSpec{{
				Match: *m.Match,
				Twin:  *m.Twin,
			}}
		}
		if seenIDs[m.ID] {
			return fmt.Errorf("duplicate declarative adapter manifest id %q (M2)", m.ID)
		}
		seenIDs[m.ID] = true

		if m.Catalog != nil {
			plat := strings.ToLower(strings.TrimSpace(m.Catalog.Platform))
			if plat != "shopify" && plat != "woocommerce" {
				return fmt.Errorf("manifest %q has unsupported catalog.platform %q (H7)", m.ID, m.Catalog.Platform)
			}
			if prev, exists := catalogOwners[plat]; exists && prev != m.ID {
				return fmt.Errorf("duplicate catalog platform %q claimed by both %q and %q (H7)", plat, prev, m.ID)
			}
			catalogOwners[plat] = m.ID
		}

		for _, r := range routes {
			tid := r.Twin.ID
			if tid == "" {
				tid = m.ID
			}
			if prev, exists := twinOwners[tid]; exists && prev != m.ID {
				return fmt.Errorf("duplicate twin id %q claimed by both %q and %q (M2)", tid, prev, m.ID)
			}
			twinOwners[tid] = m.ID
		}

		manifestRegs := claimedRegistrableDomainsGo(m.Domains)
		for _, rawDom := range m.Domains {
			normDom := strings.ToLower(strings.TrimSpace(rawDom))
			if reservedCoreATSDomainsGo[normDom] {
				return fmt.Errorf("manifest %q claims reserved core ATS domain %q (M2)", m.ID, rawDom)
			}
			if strings.Contains(normDom, "*") {
				if !approvedWildcardDomainPatternsGo[normDom] {
					return fmt.Errorf("manifest %q claims unapproved wildcard domain %q (H7)", m.ID, rawDom)
				}
				if prev, exists := wildcardOwners[normDom]; exists && prev != m.ID {
					return fmt.Errorf("manifest %q duplicate domain %q overlaps %q already claimed by %q (H7)", m.ID, normDom, normDom, prev)
				}
				for prevExact, prevOwner := range exactOwners {
					if prevOwner == m.ID {
						continue
					}
					if MatchesApprovedWildcard(normDom, prevExact) && !isExemptSAPATSExactClaimGo(m.ID, normDom, prevOwner, prevExact) {
						return fmt.Errorf("manifest %q domain %q overlaps %q already claimed by %q (H7)", m.ID, normDom, prevExact, prevOwner)
					}
				}
				for _, prevWild := range wildcardClaims {
					if prevWild.id == m.ID {
						continue
					}
					if MatchesApprovedWildcard(normDom, prevWild.pattern) || MatchesApprovedWildcard(prevWild.pattern, normDom) {
						return fmt.Errorf("manifest %q domain %q overlaps %q already claimed by %q (H7)", m.ID, normDom, prevWild.pattern, prevWild.id)
					}
				}
				wildcardOwners[normDom] = m.ID
				wildcardClaims = append(wildcardClaims, domainClaim{id: m.ID, pattern: normDom})
			} else {
				if prev, exists := exactOwners[normDom]; exists && prev != m.ID && !isExemptPathDisjointExactClaimGo(prev, m.ID, normDom) {
					return fmt.Errorf("manifest %q duplicate domain %q overlaps claim by %q (H7)", m.ID, normDom, prev)
				}
				for _, prevWild := range wildcardClaims {
					if prevWild.id == m.ID {
						continue
					}
					if MatchesApprovedWildcard(prevWild.pattern, normDom) && !isExemptSAPATSExactClaimGo(prevWild.id, prevWild.pattern, m.ID, normDom) {
						return fmt.Errorf("manifest %q domain %q overlaps %q already claimed by %q (H7)", m.ID, normDom, prevWild.pattern, prevWild.id)
					}
				}
				exactOwners[normDom] = m.ID
			}
		}

		for rIdx, r := range routes {
			twinURLs := []string{r.Twin.FetchURL}
			if r.Twin.Companion != nil {
				twinURLs = append(twinURLs, r.Twin.Companion.FetchURL)
			}
			for _, fu := range twinURLs {
				if fu == "{requestUrl}" || strings.HasPrefix(fu, "https://{host}/") || strings.HasPrefix(fu, "{origin}/") {
					continue
				}
				sample := expandTemplate(fu, func(string) string { return "sample" })
				parsedSample, pErr := url.Parse(sample)
				if pErr != nil {
					return fmt.Errorf("manifest %q route %d invalid fetchUrl %q: %w", m.ID, rIdx, fu, pErr)
				}
				targetHost := strings.TrimSuffix(strings.ToLower(parsedSample.Hostname()), ".")
				targetReg := GetRegistrableDomain(targetHost)
				approvedCross := approvedCrossDomainTwinHostsGo[m.ID]
				if (targetReg == "" || !manifestRegs[targetReg]) && (approvedCross == nil || !approvedCross[targetHost]) {
					return fmt.Errorf("manifest %q route %d cross-domain twin host %q does not match manifest registrable domains and is not allowlisted (H7)", m.ID, rIdx, targetHost)
				}
			}
		}
	}
	return nil
}

func lastTwoLabelsHostGo(host string) string {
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
		tail := lastTwoLabelsHostGo(spec.HostSubdomain.Suffix)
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
		return fmt.Errorf("duplicate declarative manifest id %q (M2)", m.ID)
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
			return fmt.Errorf("duplicate twin id %q claimed by both %q and %q (M2)", tid, prev, m.ID)
		}
		twinOwners[tid] = m.ID
	}

	var modes []string
	if len(m.Routes) > 0 {
		modes = append(modes, "twin")
	}
	if len(m.HTMLRoutes) > 0 {
		modes = append(modes, "html")
	}
	if m.Catalog != nil {
		modes = append(modes, "catalog")
	}
	if m.DetectOnly != nil {
		modes = append(modes, "detect-only")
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
		RequiresPageKeyOptIn: m.RequiresPageKeyOptIn || m.AuthMode == "page-key",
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
			if tail := lastTwoLabelsHostGo(pat[1:]); tail != "" {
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

// EmbeddedCompiledManifestJSON returns a fresh copy of the binary's embedded manifests/compiled.json baseline bytes.
func EmbeddedCompiledManifestJSON() ([]byte, error) {
	return gunzipEmbeddedCompiledManifests()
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

func loadBaselineRegistry() *declarativeRegistry {
	regOnce.Do(func() {
		reg := &declarativeRegistry{
			byHost: make(map[string][]*DeclarativeAdapterManifest),
		}
		seenIDs := make(map[string]bool)
		twinOwners := make(map[string]string)

		// Load canonical pre-compiled bundle (`manifests/compiled.json.gz`) produced by `npm run adapter:compile`.
		// Schema, strict ASCII keys, and PSL domain invariants are verified at compile time (`compile-manifests.mjs`)
		// and explicitly via `ValidateDeclarativeManifests` / `ParseDeclarativeManifest`.
		//
		// The bundle is decoded in place with json.Unmarshal (no streaming buffer copies) and each `dslV2` spec is
		// kept as raw JSON inside `raw` (dsl.LazySpec), decoded on first use into a bounded LRU. Unknown-field strictness and
		// spec decodability for these exact embedded bytes are pinned by TestEmbeddedCompiledBundleStrictDecode.
		raw, rErr := gunzipEmbeddedCompiledManifests()
		if rErr != nil {
			regInitErr = fmt.Errorf("read embedded manifests/compiled.json.gz: %w", rErr)
			defaultReg = reg
			activeRegPtr.CompareAndSwap(nil, reg)
			return
		}

		noteBaselineBundleForRegistryView(raw)

		var bundle compiledManifestBundle
		if dErr := dsl.UnmarshalSharingRaw(raw, &bundle); dErr != nil {
			regInitErr = fmt.Errorf("decode manifests/compiled.json: %w", dErr)
			panic("extract: " + regInitErr.Error())
		}
		if bundle.Version != 1 && bundle.Version != 2 {
			regInitErr = fmt.Errorf("unsupported compiled.json version %d", bundle.Version)
			panic("extract: " + regInitErr.Error())
		}
		for i := range bundle.Manifests {
			if regErr := registerManifestInRegistry(reg, &bundle.Manifests[i], seenIDs, twinOwners); regErr != nil {
				regInitErr = regErr
				panic("extract: " + regInitErr.Error())
			}
		}
		defaultReg = reg
		activeRegPtr.CompareAndSwap(nil, reg)
	})
	if regInitErr != nil {
		panic("extract: " + regInitErr.Error())
	}
	return defaultReg
}

func loadRegistry() *declarativeRegistry {
	base := loadBaselineRegistry()
	if isRemotePacksKillSwitchActiveEnv() {
		return base
	}
	if active := activeRegPtr.Load(); active != nil {
		return active
	}
	return base
}

func loadRegistryFromFS(fsys fs.ReadDirFS) (*declarativeRegistry, error) {
	reg := &declarativeRegistry{
		byHost: make(map[string][]*DeclarativeAdapterManifest),
	}
	entries, err := fsys.ReadDir("manifests")
	if err != nil {
		return reg, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var initErr error
	var parsedManifests []DeclarativeAdapterManifest
	seenIDs := make(map[string]bool)
	twinOwners := make(map[string]string)
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		nameLower := strings.ToLower(ent.Name())
		if nameLower == "compiled.json" {
			continue
		}
		isYAML := strings.HasSuffix(nameLower, ".yaml") || strings.HasSuffix(nameLower, ".yml")
		isJSON := strings.HasSuffix(nameLower, ".json")
		if !isYAML && !isJSON {
			continue
		}
		raw, rErr := fs.ReadFile(fsys, "manifests/"+ent.Name())
		if rErr != nil {
			initErr = rErr
			continue
		}
		var m *DeclarativeAdapterManifest
		var pErr error
		if isYAML {
			m, pErr = ParseDeclarativeYAMLManifest(raw)
		} else {
			m, pErr = ParseDeclarativeManifest(raw)
		}
		if pErr != nil {
			initErr = fmt.Errorf("%s: %w", ent.Name(), pErr)
			continue
		}
		parsedManifests = append(parsedManifests, *m)
	}
	if catEntries, errA := fsys.ReadDir("adapters"); errA == nil {
		sort.Slice(catEntries, func(i, j int) bool { return catEntries[i].Name() < catEntries[j].Name() })
		hasAdapted := false
		for _, ce := range catEntries {
			if !ce.IsDir() || ce.Name() == "all" {
				continue
			}
			idEntries, rErr := fsys.ReadDir("adapters/" + ce.Name())
			if rErr != nil {
				initErr = rErr
				continue
			}
			sort.Slice(idEntries, func(i, j int) bool { return idEntries[i].Name() < idEntries[j].Name() })
			for _, ie := range idEntries {
				if !ie.IsDir() {
					continue
				}
				rel := "adapters/" + ce.Name() + "/" + ie.Name() + "/adapter.yaml"
				raw, fErr := fs.ReadFile(fsys, rel)
				if fErr != nil {
					continue
				}
				m, pErr := ParseDeclarativeYAMLManifest(raw)
				if pErr != nil {
					initErr = fmt.Errorf("%s: %w", rel, pErr)
					continue
				}
				parsedManifests = append(parsedManifests, *m)
				hasAdapted = true
			}
		}
		if hasAdapted {
			sort.Slice(parsedManifests, func(i, j int) bool {
				return parsedManifests[i].ID+".yaml" < parsedManifests[j].ID+".yaml"
			})
		}
	}
	if initErr == nil {
		if vErr := ValidateDeclarativeManifests(parsedManifests); vErr != nil {
			return reg, vErr
		}
	}
	for i := range parsedManifests {
		mCopy := parsedManifests[i]
		if regErr := registerManifestInRegistry(reg, &mCopy, seenIDs, twinOwners); regErr != nil {
			initErr = regErr
			continue
		}
	}
	return reg, initErr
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
			Modes:                append([]string(nil), s.Modes...),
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
	tokens := strings.Fields(qNorm)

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
		haystack := strings.ToLower(a.ID + " " + a.Name + " " + a.Category + " " + a.Description + " " + strings.Join(a.Domains, " "))
		sc := 0
		if qNorm != "" && (a.ID == qNorm || strings.Contains(strings.ToLower(a.Name), qNorm)) {
			sc += 10
		}
		for _, tok := range tokens {
			if a.ID == tok {
				sc += 8
			} else if strings.Contains(a.ID, tok) {
				sc += 5
			}
			for _, dom := range a.Domains {
				if strings.Contains(strings.ToLower(dom), tok) {
					sc += 5
					break
				}
			}
			if strings.Contains(haystack, tok) {
				sc += 2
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
	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]DeclarativeAdapterSummary, len(matches))
	for i, m := range matches {
		out[i] = m.item
	}
	return out
}

func matchesHostPatternLinearGo(host, rawPat string) bool {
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

// ResolveDeclarativeTwin checks if `rawURL` matches any embedded declarative adapter and returns its 1-hop twin descriptor
// (with `page-key` twins enabled by default unless explicitly disabled via DeclarativeResolveOptions{AllowPageKeyTwins: BoolPtr(false)}).
func ResolveDeclarativeTwin(rawURL string) (*DeclarativeTwinMatch, bool) {
	return ResolveDeclarativeTwinWithOptions(rawURL, DeclarativeResolveOptions{})
}

// ResolveDeclarativeTwinWithOptions checks if `rawURL` matches any embedded declarative adapter under the given options.
func ResolveDeclarativeTwinWithOptions(rawURL string, opts DeclarativeResolveOptions) (*DeclarativeTwinMatch, bool) {
	return resolveDeclarativeTwinWithRegistry(loadRegistry(), rawURL, opts)
}

func resolveDeclarativeTwinWithRegistry(reg *declarativeRegistry, rawURL string, opts DeclarativeResolveOptions) (*DeclarativeTwinMatch, bool) {
	trimmed := strings.TrimSpace(rawURL)
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return nil, false
	}
	if port := u.Port(); port != "" && port != "443" {
		return nil, false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if !isSafePublicHostnameGo(host) {
		return nil, false
	}
	var hostCandidates []*DeclarativeAdapterManifest
	seen := make(map[*DeclarativeAdapterManifest]bool)
	pushHost := func(a *DeclarativeAdapterManifest) {
		if len(a.Routes) > 0 && !seen[a] {
			seen[a] = true
			hostCandidates = append(hostCandidates, a)
		}
	}

	for _, a := range reg.byHost[host] {
		pushHost(a)
	}
	hostTail2 := lastTwoLabelsHostGo(host)
	if hostTail2 != "" {
		for _, w := range reg.wildcardBySuffix[hostTail2] {
			if strings.HasSuffix(host, w.pattern) && len(host) > len(w.pattern) {
				pushHost(w.adapter)
			}
		}
	}
	for _, w := range reg.wildcardsOther {
		switch w.kind {
		case "suffix":
			if strings.HasSuffix(host, w.pattern) && len(host) > len(w.pattern) {
				pushHost(w.adapter)
			}
		case "prefix":
			if strings.HasPrefix(host, w.pattern) && len(host) > len(w.pattern) {
				pushHost(w.adapter)
			}
		case "infix":
			if matchesHostPatternLinearGo(host, w.pattern) {
				pushHost(w.adapter)
			}
		}
	}

	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	hashURL, hashParts, hasHashRoute := hashRouteAsPathGo(u)
	for _, adapter := range hostCandidates {
		if match, ok := resolveManifestTwinOnParsedURL(adapter, u, host, rawParts, opts); ok {
			return match, true
		}
		if hasHashRoute && adapter.HashRoutes {
			if match, ok := resolveManifestTwinOnParsedURL(adapter, hashURL, host, hashParts, opts); ok {
				return match, true
			}
		}
	}

	// Universal (any-domain) routes build twins from `{host}` plus path segments. On the Wayback replay host the path
	// belongs to the archived site, so `/web/<ts>/https://<store>/products/<h>.json` would yield
	// `https://web.archive.org/products/<h>.json` (always 404). Only adapters that list the replay host itself apply.
	if len(reg.universal) == 0 || IsWaybackReplayHost(host) {
		return nil, false
	}

	var univCands []*universalRouteEntry
	appendUniv := func(list []*universalRouteEntry) {
		for _, e := range list {
			if !seen[e.adapter] {
				univCands = append(univCands, e)
			}
		}
	}
	appendUniv(reg.univByExactHost[host])
	if hostTail2 != "" {
		appendUniv(reg.univByHostSubdomain[hostTail2])
	}
	if len(reg.univSocrata) > 0 && isLikelySocrataHostGo(host) {
		appendUniv(reg.univSocrata)
	}
	if len(reg.univArcgis) > 0 && isArcgisRestLayerPathGo(u.Path) {
		appendUniv(reg.univArcgis)
	}
	if len(reg.univByFirstSeg) > 0 {
		firstSeg := ""
		if len(rawParts) > 0 {
			dec0, err0 := url.PathUnescape(rawParts[0])
			if err0 != nil {
				dec0 = rawParts[0]
			}
			firstSeg = strings.ToLower(dec0)
		}
		appendUniv(reg.univByFirstSeg[firstSeg])
	}
	if u.RawQuery != "" && len(reg.univByQueryKey) > 0 {
		for qk := range u.Query() {
			appendUniv(reg.univByQueryKey[qk])
		}
	}
	appendUniv(reg.univFallback)

	if len(univCands) == 0 {
		return nil, false
	}
	// Deterministic priority order across buckets (insertion sort on typically <= 8 candidates).
	for i := 1; i < len(univCands); i++ {
		cur := univCands[i]
		j := i - 1
		for j >= 0 && univCands[j].order > cur.order {
			univCands[j+1] = univCands[j]
			j--
		}
		univCands[j+1] = cur
	}
	prevOrder := -1
	for _, entry := range univCands {
		if entry.order == prevOrder {
			continue
		}
		prevOrder = entry.order
		if match, ok := resolveSingleTwinRouteOnParsedURL(entry.adapter, entry.route, u, host, rawParts, opts); ok {
			return match, true
		}
	}
	return nil, false
}

func resolveManifestTwinOnParsedURL(adapter *DeclarativeAdapterManifest, u *url.URL, host string, rawParts []string, opts DeclarativeResolveOptions) (*DeclarativeTwinMatch, bool) {
	for _, route := range adapter.Routes {
		if match, ok := resolveSingleTwinRouteOnParsedURL(adapter, route, u, host, rawParts, opts); ok {
			return match, true
		}
	}
	return nil, false
}

func resolveSingleTwinRouteOnParsedURL(adapter *DeclarativeAdapterManifest, route DeclarativeRouteSpec, u *url.URL, host string, rawParts []string, opts DeclarativeResolveOptions) (*DeclarativeTwinMatch, bool) {
	twinAuthMode := strings.TrimSpace(route.Twin.AuthMode)
	if twinAuthMode == "" {
		twinAuthMode = strings.TrimSpace(adapter.AuthMode)
	}
	requiresOptIn := route.Twin.RequiresPageKeyOptIn ||
		twinAuthMode == "page-key" ||
		(strings.TrimSpace(route.Twin.AuthMode) == "" && adapter.RequiresPageKeyOptIn)
	if requiresOptIn && !allowPageKeyTwinsEnabled(opts.AllowPageKeyTwins) {
		return nil, false
	}
	params, matched := matchDeclarativeRoute(route.Match, u, host, rawParts)
	if !matched {
		return nil, false
	}
	fetchURL, okURL := buildResolvedTwinURLGo(route, u, host, params)
	if !okURL {
		return nil, false
	}
	twinID := route.Twin.ID
	if twinID == "" {
		twinID = adapter.ID
	}
	kind := classify.KindJSON
	if route.Twin.Kind == "text" {
		kind = classify.KindText
	}
	cleanOrig := *u
	cleanOrig.Fragment = ""
	cleanOrig.User = nil
	fallbackFetchURL := ""
	if adapter.ID == "aem" && strings.HasSuffix(fetchURL, ".model.json") {
		candInf := fetchURL[:len(fetchURL)-len(".model.json")] + ".infinity.json"
		if isSafePublicTwinURL(candInf) {
			fallbackFetchURL = candInf
		}
	}
	if fallbackFetchURL == "" && route.Twin.FallbackFetchURL != "" {
		fbRoute := route
		fbRoute.Twin.FetchURL = route.Twin.FallbackFetchURL
		fbRoute.Twin.OverridePathIf = nil
		if fb, okFb := buildResolvedTwinURLGo(fbRoute, u, host, params); okFb && isSafePublicTwinURL(fb) && sameURLHostGo(fb, fetchURL) {
			fallbackFetchURL = fb
		}
	}
	var companionURL, companionField, companionAccept string
	companionMax := 0
	if c := route.Twin.Companion; c != nil {
		cRoute := route
		cRoute.Twin.FetchURL = c.FetchURL
		cRoute.Twin.OverridePathIf = nil
		cRoute.Twin.SetQueryParams = nil
		cRoute.Twin.DefaultQueryParams = nil
		cRoute.Twin.ForwardQueryParams = nil
		if cu, okC := buildResolvedTwinURLGo(cRoute, u, host, params); okC && isSafePublicTwinURL(cu) {
			companionURL = cu
			companionField = c.IntoField
			// Companions are fetched as KindText, which takes a single supported MIME type.
			companionAccept = "text/markdown"
			if strings.TrimSpace(c.Accept) != "" {
				companionAccept = normalizeDeclarativeAccept("text", c.Accept)
			}
			companionMax = c.MaxBytes
			if companionMax == 0 {
				companionMax = defaultTwinCompanionMaxBytes
			}
		}
	}
	var hdrsCopy map[string]string
	if len(route.Twin.Headers) > 0 {
		hdrsCopy = make(map[string]string, len(route.Twin.Headers))
		for hk, hv := range route.Twin.Headers {
			hdrsCopy[hk] = hv
		}
	}
	reqBody := route.Twin.RequestBody
	if reqBody != "" {
		reqBody = expandTemplate(reqBody, func(key string) string {
			var val string
			switch key {
			case "host":
				val = host
			case "origin":
				val = "https://" + host
			default:
				val = params[key]
			}
			encoded, mErr := json.Marshal(val)
			if mErr != nil || len(encoded) < 2 {
				return ""
			}
			return string(encoded[1 : len(encoded)-1])
		})
	}
	return &DeclarativeTwinMatch{
		ID:                   twinID,
		AdapterID:            adapter.ID,
		FetchURL:             fetchURL,
		FallbackFetchURL:     fallbackFetchURL,
		CompanionURL:         companionURL,
		CompanionField:       companionField,
		CompanionAccept:      companionAccept,
		CompanionMaxBytes:    companionMax,
		Kind:                 kind,
		Accept:               normalizeDeclarativeAccept(route.Twin.Kind, route.Twin.Accept),
		Method:               strings.ToUpper(strings.TrimSpace(route.Twin.Method)),
		RequestBody:          reqBody,
		ContentType:          strings.TrimSpace(route.Twin.ContentType),
		Headers:              hdrsCopy,
		RequiresPageKeyOptIn: requiresOptIn,
		AuthMode:             twinAuthMode,
		UserAgentProfile:     adapter.UserAgentProfile,
		MinIntervalMs:        adapter.MinIntervalMs,
		MaxCacheTtlMs:        adapter.MaxCacheTtlMs,
		MaxConcurrent:        adapter.MaxConcurrent,
		StrictRobots:         adapter.StrictRobots,
		route:                route,
		params:               params,
		origURL:              cleanOrig.String(),
		domains:              append([]string(nil), adapter.Domains...),
		universalEngine:      adapter.UniversalEngine,
	}, true
}

// ValidateRedirectTarget verifies that a twin HTTP redirect destination remains a safe public HTTPS URL
// on the exact initial FetchURL host or an explicitly declared non-wildcard manifest domain (matching
// TypeScript `isTrustedTwinRedirectUrl` 1:1 without following redirects to unclaimed same-registrable subdomains
// or across multi-tenant wildcards).
func (m *DeclarativeTwinMatch) ValidateRedirectTarget(finalURL string) bool {
	if m == nil {
		return false
	}
	if finalURL == "" {
		return true
	}
	cleanFinal := finalURL
	if hash := strings.IndexByte(cleanFinal, '#'); hash >= 0 {
		cleanFinal = cleanFinal[:hash]
	}
	if !isSafePublicTwinURL(cleanFinal) {
		return false
	}
	initParsed, err1 := url.Parse(m.FetchURL)
	finalParsed, err2 := url.Parse(cleanFinal)
	if err1 != nil || err2 != nil {
		return false
	}
	initHost := strings.TrimSuffix(strings.ToLower(initParsed.Hostname()), ".")
	finalHost := strings.TrimSuffix(strings.ToLower(finalParsed.Hostname()), ".")
	if finalHost == initHost {
		return true
	}
	if IsPublicOrPrivateSuffix(finalHost) || HasPrivateSharedHostingSuffix(finalHost) {
		return false
	}
	hasWildcard := m.universalEngine
	for _, d := range m.domains {
		if strings.Contains(d, "*") {
			hasWildcard = true
			break
		}
	}
	if hasWildcard {
		// On multi-tenant wildcard / universal adapters (e.g. *.myshopify.com), never follow redirects across tenants.
		return false
	}
	for _, d := range m.domains {
		if matchesHostPatternLinearGo(finalHost, d) {
			return true
		}
	}
	return false
}

var (
	reWorkdayHostTenantGo     = newLazyRegexp(`^([a-z0-9-]+)\.(?:wd\d+\.)?(myworkday(?:jobs|site)\.com)$`)
	reTwinRedirectErrorPathGo = newLazyRegexp(`(?i)(?:^|/)(?:errors?|40[34](?:-page)?|not-?found|page-?not-?found(?:-sub)?|notfound|sorrypages?)(?:\.[a-z0-9]{1,8})?(?:/|$)`)
	reOfacSdnS3PathGo         = newLazyRegexp(`(?i)^/(?:Published/(?:Current|(?:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/)?\d{4}-\d{2}-\d{2}(?:/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})?)|exports)/(?:SDN|CONS_PRIM|SDN_ENHANCED)\.XML$`)

	nonDeclarativeATSTrustedHostsGo = map[string][]string{
		"greenhouse-board":    {"boards-api.greenhouse.io", "boards-api.eu.greenhouse.io", "boards.greenhouse.io", "job-boards.greenhouse.io"},
		"greenhouse-eu-board": {"boards-api.eu.greenhouse.io", "boards-api.greenhouse.io", "eu-boards.greenhouse.io", "job-boards.eu.greenhouse.io"},
		"greenhouse-job":      {"boards-api.greenhouse.io", "boards-api.eu.greenhouse.io", "boards.greenhouse.io", "job-boards.greenhouse.io", "eu-boards.greenhouse.io", "job-boards.eu.greenhouse.io"},
		"ashby-board":         {"api.ashbyhq.com", "jobs.ashbyhq.com"},
		"ashby-job":           {"api.ashbyhq.com", "jobs.ashbyhq.com"},
		"lever-board":         {"api.lever.co", "api.eu.lever.co", "jobs.lever.co", "jobs.eu.lever.co"},
		"lever-eu-board":      {"api.eu.lever.co", "api.lever.co", "jobs.eu.lever.co", "jobs.lever.co"},
		"lever-job":           {"api.lever.co", "api.eu.lever.co", "jobs.lever.co", "jobs.eu.lever.co"},
		"workable-board":      {"apply.workable.com"},
		"workable-job":        {"apply.workable.com"},
		"gem-board":           {"api.gem.com", "jobs.gem.com"},
		"rippling-board":      {"api.rippling.com", "ats.rippling.com"},
		"rippling-job":        {"api.rippling.com", "ats.rippling.com"},
		"weworkremotely-feed": {"weworkremotely.com", "www.weworkremotely.com"},
		"himalayas-feed":      {"himalayas.app", "www.himalayas.app"},
		"workingnomads-feed":  {"workingnomads.com", "www.workingnomads.com"},
	}
)

func isOfacSdnTrustedSourceURLGo(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || strings.ToLower(u.Scheme) != "https" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "sanctionslistservice.ofac.treas.gov" {
		return true
	}
	return host == "www.treasury.gov" && strings.EqualFold(u.Path, "/ofac/downloads/sdn.xml")
}

func isCoverArtArchiveSourceURLGo(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || strings.ToLower(u.Scheme) != "https" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	return host == "coverartarchive.org" || host == "www.coverartarchive.org"
}

// IsTwinRedirectErrorPage reports whether finalURL redirected away from fetchURL onto a generic error, 404, or registration landing path.
func IsTwinRedirectErrorPage(fetchURL, finalURL string) bool {
	if finalURL == "" || finalURL == fetchURL {
		return false
	}
	finParsed, err1 := url.Parse(finalURL)
	initParsed, err2 := url.Parse(fetchURL)
	if err1 != nil || err2 != nil {
		return false
	}
	finalPath := finParsed.Path
	if finalPath == "" {
		finalPath = "/"
	}
	initPath := initParsed.Path
	if initPath == "" {
		initPath = "/"
	}
	if finalPath == initPath {
		return false
	}
	finHost := strings.TrimSuffix(strings.ToLower(finParsed.Hostname()), ".")
	initHost := strings.TrimSuffix(strings.ToLower(initParsed.Hostname()), ".")
	if (finHost == "transtats.bts.gov" || finHost == "www.transtats.bts.gov" || initHost == "transtats.bts.gov" || initHost == "www.transtats.bts.gov") &&
		(strings.EqualFold(finalPath, "/homepage.asp") || strings.EqualFold(finalPath, "/homepage.asp/")) &&
		!strings.EqualFold(initPath, "/homepage.asp") && !strings.EqualFold(initPath, "/homepage.asp/") {
		return true
	}
	if (finHost == "strava.com" || finHost == "www.strava.com") &&
		(strings.EqualFold(finalPath, "/register/free") || strings.EqualFold(finalPath, "/register/free/")) {
		return true
	}
	if (finHost == "typeform.com" || finHost == "www.typeform.com") &&
		(strings.EqualFold(finalPath, "/explore") || strings.EqualFold(finalPath, "/explore/")) &&
		strings.Contains(strings.ToLower(finParsed.RawQuery), "typeform-incorrecturl") {
		return true
	}
	return reTwinRedirectErrorPathGo.MatchString(finalPath)
}

// ValidateTwinRedirectFull validates whether finalURL is a trusted redirect destination for twinID starting from initialFetchURL,
// and also reports whether finalURL landed on an error page.
func ValidateTwinRedirectFull(twinID, initialFetchURL, finalURL, selfHost string) (trusted bool, errorPage bool) {
	trimmedFinal := strings.TrimSpace(finalURL)
	if trimmedFinal == "" {
		return true, false
	}
	errorPage = IsTwinRedirectErrorPage(initialFetchURL, trimmedFinal)
	finalParsed, errF := url.Parse(trimmedFinal)
	initParsed, errI := url.Parse(strings.TrimSpace(initialFetchURL))
	if errF != nil || errI != nil || strings.ToLower(finalParsed.Scheme) != "https" || finalParsed.User != nil {
		return false, errorPage
	}
	if port := finalParsed.Port(); port != "" && port != "443" {
		return false, errorPage
	}
	finalHost := strings.TrimSuffix(strings.ToLower(finalParsed.Hostname()), ".")
	initHost := strings.TrimSuffix(strings.ToLower(initParsed.Hostname()), ".")
	if !isSafePublicHostnameWithSelfSchemaGo(finalHost, selfHost) {
		return false, errorPage
	}
	finalPath := finalParsed.Path
	if finalPath == "" {
		finalPath = "/"
	}
	initPath := initParsed.Path
	if initPath == "" {
		initPath = "/"
	}
	if trimmedFinal != initialFetchURL {
		if reTwinRedirectErrorPathGo.MatchString(finalPath) && !reTwinRedirectErrorPathGo.MatchString(initPath) {
			return false, true
		}
		if (finalHost == "transtats.bts.gov" || finalHost == "www.transtats.bts.gov" || initHost == "transtats.bts.gov" || initHost == "www.transtats.bts.gov") &&
			(strings.EqualFold(finalPath, "/homepage.asp") || strings.EqualFold(finalPath, "/homepage.asp/")) &&
			!strings.EqualFold(initPath, "/homepage.asp") && !strings.EqualFold(initPath, "/homepage.asp/") {
			return false, true
		}
		if (finalHost == "strava.com" || finalHost == "www.strava.com") &&
			(strings.EqualFold(finalPath, "/register/free") || strings.EqualFold(finalPath, "/register/free/")) &&
			!strings.EqualFold(initPath, "/register/free") && !strings.EqualFold(initPath, "/register/free/") {
			return false, true
		}
		if (finalHost == "typeform.com" || finalHost == "www.typeform.com") &&
			(strings.EqualFold(finalPath, "/explore") || strings.EqualFold(finalPath, "/explore/")) &&
			strings.Contains(strings.ToLower(finalParsed.RawQuery), "typeform-incorrecturl") &&
			!strings.Contains(strings.ToLower(initParsed.RawQuery), "typeform-incorrecturl") {
			return false, true
		}
		finErr := strings.ToLower(finalParsed.Query().Get("error"))
		initErr := strings.ToLower(initParsed.Query().Get("error"))
		if (finErr == "true" || finErr == "1") && initErr != "true" && initErr != "1" {
			return false, errorPage
		}
	}
	if finalHost == initHost {
		return true, errorPage
	}
	id := strings.TrimSpace(twinID)
	if id == "" {
		return false, errorPage
	}
	if id == "workday-job" || id == "workday-board" {
		initM := reWorkdayHostTenantGo.FindStringSubmatch(initHost)
		finalM := reWorkdayHostTenantGo.FindStringSubmatch(finalHost)
		return len(initM) == 3 && len(finalM) == 3 && initM[1] == finalM[1] && initM[2] == finalM[2], errorPage
	}
	if id == "ofac-sdn" && isOfacSdnTrustedSourceURLGo(initialFetchURL) && finalHost == "wc2h-sls-prod-public-published.s3.us-gov-west-1.amazonaws.com" {
		return reOfacSdnS3PathGo.MatchString(finalPath), errorPage
	}
	if id == "musicbrainz-coverart" && isCoverArtArchiveSourceURLGo(initialFetchURL) && (finalHost == "archive.org" || strings.HasSuffix(finalHost, ".archive.org")) {
		return true, errorPage
	}
	if atsHosts, ok := nonDeclarativeATSTrustedHostsGo[id]; ok {
		for _, h := range atsHosts {
			if finalHost == h {
				return true, errorPage
			}
		}
		return false, errorPage
	}
	bm := LookupBuiltInManifest(id)
	if bm == nil || bm.UniversalEngine || len(bm.Domains) == 0 {
		return false, errorPage
	}
	if IsPublicOrPrivateSuffix(finalHost) || HasPrivateSharedHostingSuffix(finalHost) {
		return false, errorPage
	}
	for _, d := range bm.Domains {
		if strings.Contains(d, "*") {
			return false, errorPage
		}
	}
	for _, d := range bm.Domains {
		if matchesHostPatternLinearGo(finalHost, d) {
			return true, errorPage
		}
	}
	return false, errorPage
}

func buildResolvedTwinURLGo(route DeclarativeRouteSpec, u *url.URL, host string, params map[string]string) (string, bool) {
	twin := route.Twin
	var candidate string
	if twin.FetchURL == "{requestUrl}" {
		cloned := *u
		cloned.Fragment = ""
		cloned.User = nil
		cloned.Host = host
		if twin.OverridePathIf != nil {
			cleanCur := strings.TrimRight(cloned.Path, "/")
			if cleanCur == "" {
				cleanCur = "/"
			}
			for _, mp := range twin.OverridePathIf.MatchPaths {
				want := strings.TrimRight(mp, "/")
				if want == "" {
					want = "/"
				}
				if strings.EqualFold(cleanCur, want) {
					cloned.Path = twin.OverridePathIf.NewPath
					cloned.RawPath = ""
					break
				}
			}
		}
		if len(twin.DefaultQueryParams) > 0 || len(twin.SetQueryParams) > 0 {
			q := cloned.Query()
			queryModified := false
			for k, v := range twin.DefaultQueryParams {
				if q.Get(k) == "" {
					q.Set(k, v)
					queryModified = true
				}
			}
			for k, v := range twin.SetQueryParams {
				var toDelete []string
				for existingKey := range q {
					if existingKey != k && strings.EqualFold(existingKey, k) {
						toDelete = append(toDelete, existingKey)
					}
				}
				for _, dk := range toDelete {
					q.Del(dk)
					queryModified = true
				}
				if q.Get(k) != v || len(q[k]) != 1 {
					q.Set(k, v)
					queryModified = true
				}
			}
			if queryModified {
				keys := make([]string, 0, len(q))
				for k := range q {
					keys = append(keys, k)
				}
				sort.Slice(keys, func(i, j int) bool {
					if keys[i] == "ss" && keys[j] == "in_iframe" {
						return true
					}
					if keys[i] == "in_iframe" && keys[j] == "ss" {
						return false
					}
					return keys[i] < keys[j]
				})
				var qParts []string
				for _, k := range keys {
					ek := url.QueryEscape(k)
					for _, v := range q[k] {
						qParts = append(qParts, ek+"="+url.QueryEscape(v))
					}
				}
				cloned.RawQuery = strings.Join(qParts, "&")
			}
		}
		candidate = cloned.String()
	} else {
		rawSet := make(map[string]bool, len(twin.RawPathParams))
		for _, rp := range twin.RawPathParams {
			rawSet[rp] = true
		}
		candidate = expandTemplate(twin.FetchURL, func(key string) string {
			switch key {
			case "host":
				return host
			case "origin":
				return "https://" + host
			case "baseCleanUrl":
				return "https://" + host + strings.TrimRight(u.Path, "/")
			}
			val := params[key]
			if rawSet[key] {
				return encodeSafeSubpath(val)
			}
			return encodeURIComponent(val)
		})
		candidate = forwardTwinQueryParamsGo(candidate, twin.ForwardQueryParams, u)
	}
	if !isSafePublicTwinURL(candidate) {
		return "", false
	}
	return candidate, true
}

// forwardTwinQueryParamsGo sets each forwarded query parameter that the page URL carries exactly once with a valid
// value on the fetch URL, replacing a value the template gave it.
func forwardTwinQueryParamsGo(fetchURL string, specs []DeclarativeQueryParamSpec, page *url.URL) string {
	if len(specs) == 0 || page == nil || page.RawQuery == "" {
		return fetchURL
	}
	fu, err := url.Parse(fetchURL)
	if err != nil {
		return fetchURL
	}
	pageQuery := page.Query()
	changed := false
	q := fu.Query()
	for _, spec := range specs {
		name := strings.TrimSpace(spec.Name)
		if name == "" {
			continue
		}
		var vals []string
		for k, vs := range pageQuery {
			if strings.EqualFold(k, name) {
				vals = append(vals, vs...)
			}
		}
		if len(vals) != 1 || !validateDeclarativeParam(vals[0], spec.Charset, spec.AllowValues, nil, spec.MinLen, spec.MaxLen) {
			continue
		}
		q.Set(name, applyParamTransformGo(vals[0], spec.Transform))
		changed = true
	}
	if !changed {
		return fetchURL
	}
	fu.RawQuery = q.Encode()
	return fu.String()
}

func normalizeDeclarativeAccept(kind, rawAccept string) string {
	if kind != "text" {
		if strings.TrimSpace(rawAccept) == "" {
			return "application/json"
		}
		return strings.TrimSpace(rawAccept)
	}
	trimmed := strings.ToLower(strings.TrimSpace(rawAccept))
	if isAllowedGoKindTextAcceptGo(trimmed) {
		return trimmed
	}
	for _, rawPart := range strings.Split(trimmed, ",") {
		primary := strings.TrimSpace(strings.SplitN(rawPart, ";", 2)[0])
		if isAllowedGoKindTextAcceptGo(primary) {
			return primary
		}
	}
	return "text/plain"
}

func isAllowedGoKindTextAcceptGo(mime string) bool {
	switch mime {
	case "text/html", "text/markdown", "text/x-markdown", "application/xml", "text/xml", "application/rss+xml", "application/atom+xml", "application/json", "text/calendar", "text/plain":
		return true
	default:
		return false
	}
}

func isSafePublicHostnameGo(h string) bool {
	return IsSafePublicHostname(h)
}

// IsSafeDeclarativeTwinURL reports whether raw is a safe public HTTPS declarative twin URL.
func IsSafeDeclarativeTwinURL(raw string) bool {
	return isSafePublicTwinURL(raw)
}

// FormatJSONWithExtractSpec formats a raw JSON/Inertia twin payload against an explicit DeclarativeExtractSpec and route params.
func FormatJSONWithExtractSpec(rawBody string, ext DeclarativeExtractSpec, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if params == nil {
		params = map[string]string{}
	}
	tm := &DeclarativeTwinMatch{
		params:  params,
		origURL: origURL,
		route:   DeclarativeRouteSpec{Extract: ext},
	}
	doc, ok := tm.formatJSONTwin(rawBody, ext)
	if !ok || doc == nil {
		return nil, false
	}
	return sanitizeDeclarativeFormattedDocGo(doc)
}

// validTwinFallbackFetchURLGo accepts an empty value or an absolute https:// template without {host}/{origin}
// placeholders or backslashes. Resolution additionally requires the expanded URL to share the primary's host.
func validTwinFallbackFetchURLGo(fb string) bool {
	if fb == "" {
		return true
	}
	return strings.HasPrefix(fb, "https://") && !strings.Contains(fb, `\`) &&
		!strings.Contains(fb, "{host}") && !strings.Contains(fb, "{origin}")
}

// isValidCompanionFieldGo accepts a top-level JSON field name of ASCII letters, digits, '_' or '-' (1-64 chars).
func isValidCompanionFieldGo(f string) bool {
	if f == "" || len(f) > 64 {
		return false
	}
	for i := 0; i < len(f); i++ {
		c := f[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// TwinNeedsCompanion reports whether a twin's JSON object lacks a non-empty string at field, so the companion
// document is worth fetching. A body that is not a JSON object never needs one.
func TwinNeedsCompanion(rawJSON, field string) bool {
	if !isValidCompanionFieldGo(field) {
		return false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawJSON), &obj); err != nil || obj == nil {
		return false
	}
	cur, ok := obj[field]
	if !ok {
		return true
	}
	var str string
	return json.Unmarshal(cur, &str) != nil || strings.TrimSpace(str) == ""
}

// MergeTwinCompanion splices a companion document's text into the twin's JSON object as field, unless the
// object already carries a non-empty string there. It returns the merged JSON and true, or the input and false
// when the body is not a JSON object, the field name is invalid, or the companion text is empty.
func MergeTwinCompanion(rawJSON, field, companion string) (string, bool) {
	if !isValidCompanionFieldGo(field) || strings.TrimSpace(companion) == "" {
		return rawJSON, false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawJSON), &obj); err != nil || obj == nil {
		return rawJSON, false
	}
	if cur, ok := obj[field]; ok {
		var str string
		if json.Unmarshal(cur, &str) == nil && strings.TrimSpace(str) != "" {
			return rawJSON, false
		}
	}
	enc, err := json.Marshal(companion)
	if err != nil {
		return rawJSON, false
	}
	obj[field] = enc
	out, err := json.Marshal(obj)
	if err != nil {
		return rawJSON, false
	}
	return string(out), true
}

// hashRouteAsPathGo rewrites a hash-routed SPA URL (path "/" or empty, fragment "/a/b?x=1") into the equivalent
// path URL (https://host/a/b?x=1) for adapters that declare hashRoutes. It returns false for any other URL.
func hashRouteAsPathGo(u *url.URL) (*url.URL, []string, bool) {
	if u == nil || (u.Path != "" && u.Path != "/") || !strings.HasPrefix(u.Fragment, "/") || len(u.Fragment) > 2048 {
		return nil, nil, false
	}
	routed, err := url.Parse("https://" + u.Host + u.Fragment)
	if err != nil || routed.Host != u.Host || routed.Path == "" || routed.Path == "/" {
		return nil, nil, false
	}
	routed.Fragment = ""
	return routed, splitNonEmptyEscapedSegments(routed.EscapedPath()), true
}

// sameURLHostGo reports whether two absolute URLs share a hostname (case-insensitive), so a declared twin
// fallback can never reach a host the primary twin did not.
func sameURLHostGo(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil || ua.Hostname() == "" {
		return false
	}
	return strings.EqualFold(ua.Hostname(), ub.Hostname())
}

func isSafePublicTwinURL(raw string) bool {
	if !strings.HasPrefix(raw, "https://") || strings.ContainsAny(raw, " \t\r\n\\") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" {
		return false
	}
	if port := u.Port(); port != "" && port != "443" {
		return false
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if !isSafePublicHostnameGo(h) {
		return false
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func splitNonEmptyEscapedSegments(escapedPath string) []string {
	raw := strings.Split(escapedPath, "/")
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func isLikelySocrataHostGo(host string) bool {
	if knownSocrataHostsGo[host] {
		return true
	}
	if strings.HasSuffix(host, ".socrata.com") && len(host) > len(".socrata.com") {
		return true
	}
	if !strings.HasPrefix(host, "data.") {
		return false
	}
	parts := strings.Split(host, ".")
	if len(parts) != 3 || parts[1] == "" {
		return false
	}
	for i := 0; i < len(parts[1]); i++ {
		c := parts[1][i]
		if !isASCIIAlnum(c) && c != '-' {
			return false
		}
	}
	return parts[2] == "gov" || parts[2] == "org" || parts[2] == "us"
}

func asciiLowerExtractByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// LowerASCII lowers A-Z only, so a position in the result is the same position in s. Use it, not strings.ToLower, when a
// position found in the lowered copy is applied to the original: strings.ToLower changes the length of some letters, such
// as "İ" and the Kelvin sign, and of bytes that are not valid UTF-8.
func LowerASCII(s string) string { return asciiLowerExtractString(s) }

func asciiLowerExtractString(s string) string {
	hasUpper := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			hasUpper = true
			break
		}
	}
	if !hasUpper {
		return s
	}
	b := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		b[i] = asciiLowerExtractByte(s[i])
	}
	return string(b)
}

func indexFoldASCIIExtract(s, lowerNeedle string) int {
	nLen := len(lowerNeedle)
	if nLen == 0 {
		return 0
	}
	if len(s) < nLen {
		return -1
	}
	anchorIdx := -1
	bestAnchorRank := 999
	for j := 0; j < nLen; j++ {
		c := lowerNeedle[j]
		if c < 'a' || c > 'z' {
			rank := 10
			switch c {
			case '_', '=', '?', '&', ';', '[', '{', '#':
				rank = 1
			case '<', '>', '/', ':':
				rank = 2
			case '-':
				rank = 5
			case '.':
				rank = 6
			case ' ':
				rank = 8
			}
			if rank < bestAnchorRank {
				bestAnchorRank = rank
				anchorIdx = j
				if rank == 1 {
					break
				}
			}
		}
	}
	if anchorIdx >= 0 {
		if nLen >= 2 && lowerNeedle[0] == '<' && lowerNeedle[1] == '/' {
			limit := len(s) - nLen
			pos := 0
			for pos <= limit {
				rel := strings.Index(s[pos:], "</")
				if rel < 0 {
					return -1
				}
				cand := pos + rel
				if cand > limit {
					return -1
				}
				match := true
				for j := 2; j < nLen; j++ {
					if asciiLowerExtractByte(s[cand+j]) != lowerNeedle[j] {
						match = false
						break
					}
				}
				if match {
					return cand
				}
				pos = cand + 2
			}
			return -1
		}
		anchorByte := lowerNeedle[anchorIdx]
		limit := len(s) - nLen
		pos := 0
		for pos <= limit {
			rel := strings.IndexByte(s[pos+anchorIdx:limit+anchorIdx+1], anchorByte)
			if rel < 0 {
				return -1
			}
			cand := pos + rel
			match := true
			for j := 0; j < nLen; j++ {
				if asciiLowerExtractByte(s[cand+j]) != lowerNeedle[j] {
					match = false
					break
				}
			}
			if match {
				return cand
			}
			pos = cand + 1
		}
		return -1
	}
	bestIdx := 0
	bestRank := 999
	for j := 0; j < nLen; j++ {
		r := 20
		switch lowerNeedle[j] {
		case 'q', 'z', 'x', 'j':
			r = 1
		case 'k', 'v', 'w', 'y':
			r = 3
		case 'b', 'g', 'p', 'f', 'm':
			r = 6
		case 'h', 'u', 'c', 'd':
			r = 10
		}
		if r < bestRank {
			bestRank = r
			bestIdx = j
		}
	}
	cBest := lowerNeedle[bestIdx]
	CBest := cBest - ('a' - 'A')
	limit := len(s) - nLen
	i := bestIdx
	end := limit + bestIdx
	for ; i+3 <= end; i += 4 {
		b0, b1, b2, b3 := s[i], s[i+1], s[i+2], s[i+3]
		if b0 != cBest && b0 != CBest &&
			b1 != cBest && b1 != CBest &&
			b2 != cBest && b2 != CBest &&
			b3 != cBest && b3 != CBest {
			continue
		}
		for k := 0; k < 4; k++ {
			b := s[i+k]
			if b != cBest && b != CBest {
				continue
			}
			cand := i + k - bestIdx
			match := true
			for j := 0; j < nLen; j++ {
				if asciiLowerExtractByte(s[cand+j]) != lowerNeedle[j] {
					match = false
					break
				}
			}
			if match {
				return cand
			}
		}
	}
	for ; i <= end; i++ {
		b := s[i]
		if b != cBest && b != CBest {
			continue
		}
		cand := i - bestIdx
		match := true
		for j := 0; j < nLen; j++ {
			if asciiLowerExtractByte(s[cand+j]) != lowerNeedle[j] {
				match = false
				break
			}
		}
		if match {
			return cand
		}
	}
	return -1
}

// containsAnyFoldASCIIExtract checks whether s contains any of the given
// already-lowercased ASCII needles in a single scan for all-letter needles.
func containsAnyFoldASCIIExtract(s string, needles ...string) bool {
	if len(needles) == 0 || s == "" {
		return false
	}
	var letterNeedles []string
	for _, needle := range needles {
		if needle == "" {
			return true
		}
		hasAnchor := false
		for i := 0; i < len(needle); i++ {
			c := needle[i]
			if c < 'a' || c > 'z' {
				hasAnchor = true
				break
			}
		}
		if hasAnchor {
			if indexFoldASCIIExtract(s, needle) >= 0 {
				return true
			}
		} else {
			letterNeedles = append(letterNeedles, needle)
		}
	}
	if len(letterNeedles) == 0 {
		return false
	}
	if len(letterNeedles) == 1 {
		return indexFoldASCIIExtract(s, letterNeedles[0]) >= 0
	}
	var startMask [256]bool
	minLen := len(letterNeedles[0])
	for _, n := range letterNeedles {
		c := n[0]
		startMask[c] = true
		if c >= 'a' && c <= 'z' {
			startMask[c-('a'-'A')] = true
		}
		if len(n) < minLen {
			minLen = len(n)
		}
	}
	limit := len(s) - minLen
	for i := 0; i <= limit; i++ {
		if !startMask[s[i]] {
			continue
		}
		for _, n := range letterNeedles {
			if i+len(n) > len(s) {
				continue
			}
			match := true
			for j := 0; j < len(n); j++ {
				if asciiLowerExtractByte(s[i+j]) != n[j] {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
	}
	return false
}

func isArcgisRestLayerPathGo(p string) bool {
	clean := strings.TrimRight(p, "/")
	const marker = "/rest/services/"
	idx := indexFoldASCIIExtract(clean, marker)
	if idx < 0 {
		return false
	}
	tail := clean[idx+len(marker):]
	segs := splitNonEmptyEscapedSegments(tail)
	if len(segs) < 2 {
		return false
	}
	last := asciiLowerExtractString(segs[len(segs)-1])
	prev := asciiLowerExtractString(segs[len(segs)-2])
	if last == "featureserver" || last == "mapserver" {
		return true
	}
	if validateDeclarativeParam(last, "digits", nil, nil, 1, 10) && (prev == "featureserver" || prev == "mapserver") {
		return len(segs) >= 3
	}
	return false
}

func isLocaleSegmentGo(seg string) bool {
	if len(seg) == 2 {
		return seg[0] >= 'a' && seg[0] <= 'z' && seg[1] >= 'a' && seg[1] <= 'z'
	}
	if len(seg) >= 5 && len(seg) <= 7 && seg[2] == '-' {
		if !(seg[0] >= 'a' && seg[0] <= 'z' && seg[1] >= 'a' && seg[1] <= 'z') {
			return false
		}
		for i := 3; i < len(seg); i++ {
			c := seg[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
				return false
			}
		}
		return true
	}
	return false
}

func applyParamTransformGo(val, transform string) string {
	switch transform {
	case "lower":
		return strings.ToLower(val)
	case "upper":
		return strings.ToUpper(val)
	case "pad10_zero":
		trimmed := strings.TrimSpace(val)
		if len(trimmed) < 10 {
			return strings.Repeat("0", 10-len(trimmed)) + trimmed
		}
		return trimmed
	case "strip_leading_zeros":
		stripped := strings.TrimLeft(strings.TrimSpace(val), "0")
		if stripped == "" {
			return "0"
		}
		return stripped
	case "leading_digits":
		i := 0
		for i < len(val) && val[i] >= '0' && val[i] <= '9' {
			i++
		}
		return val[:i]
	case "strip_dashes":
		return strings.ReplaceAll(val, "-", "")
	case "after_first_dot":
		// "1910.37" -> "37": the text after the first '.', or "" when there is none (a CFR section number's
		// part and section are read separately with leading_digits and after_first_dot).
		if i := strings.IndexByte(val, '.'); i >= 0 {
			return val[i+1:]
		}
		return ""
	case "notion_uuid":
		hex32, ok := extractNotionPageUUID32(val)
		if !ok {
			return ""
		}
		return hex32[0:8] + "-" + hex32[8:12] + "-" + hex32[12:16] + "-" + hex32[16:20] + "-" + hex32[20:32]
	default:
		return val
	}
}

func isASCIIHexString(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')) {
			return false
		}
	}
	return true
}

func parseHyphenatedUUID32(s string) (string, bool) {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return "", false
	}
	joined := s[0:8] + s[9:13] + s[14:18] + s[19:23] + s[24:36]
	if !isASCIIHexString(joined) {
		return "", false
	}
	return strings.ToLower(joined), true
}

func extractNotionPageUUID32(seg string) (string, bool) {
	if len(seg) < 32 || seg == "." || seg == ".." || strings.ContainsAny(seg, "/\\?# \t\r\n") {
		return "", false
	}
	if len(seg) == 32 && isASCIIHexString(seg) {
		return strings.ToLower(seg), true
	}
	if len(seg) == 36 {
		if hex32, ok := parseHyphenatedUUID32(seg); ok {
			return hex32, true
		}
	}
	if len(seg) > 33 && seg[len(seg)-33] == '-' {
		tail := seg[len(seg)-32:]
		if isASCIIHexString(tail) {
			return strings.ToLower(tail), true
		}
	}
	if len(seg) > 37 && seg[len(seg)-37] == '-' {
		if hex32, ok := parseHyphenatedUUID32(seg[len(seg)-36:]); ok {
			return hex32, true
		}
	}
	return "", false
}

func matchDeclarativeRoute(spec DeclarativeMatchSpec, u *url.URL, host string, rawParts []string) (map[string]string, bool) {
	if len(spec.Hosts) > 0 {
		matchedHost := false
		for _, hp := range spec.Hosts {
			if matchesHostPatternLinearGo(host, hp) {
				matchedHost = true
				break
			}
		}
		if !matchedHost {
			return nil, false
		}
	}
	for _, ep := range spec.ExcludeHosts {
		if matchesHostPatternLinearGo(host, ep) {
			return nil, false
		}
	}
	if spec.SocrataHost && !isLikelySocrataHostGo(host) {
		return nil, false
	}

	pathLower := strings.ToLower(u.Path)
	if spec.PathPrefix != "" && !strings.HasPrefix(pathLower, strings.ToLower(spec.PathPrefix)) {
		return nil, false
	}
	if spec.PathSuffix != "" && !strings.HasSuffix(pathLower, strings.ToLower(spec.PathSuffix)) {
		return nil, false
	}
	if len(spec.PathEquals) > 0 {
		eqHit := false
		for _, pe := range spec.PathEquals {
			if strings.EqualFold(u.Path, pe) {
				eqHit = true
				break
			}
		}
		if !eqHit {
			return nil, false
		}
	}
	if spec.ArcgisRestLayer && !isArcgisRestLayerPathGo(u.Path) {
		return nil, false
	}

	activeParts := rawParts
	if spec.OptionalLeadingLocale && len(activeParts) >= 2 && isLocaleSegmentGo(activeParts[0]) {
		activeParts = activeParts[1:]
	}

	if spec.MinSegments != nil && len(activeParts) < *spec.MinSegments {
		return nil, false
	}
	if spec.MaxSegments != nil && len(activeParts) > *spec.MaxSegments {
		return nil, false
	}

	if len(spec.ReservedFirstSegment) > 0 && len(activeParts) > 0 {
		dec0, err0 := url.PathUnescape(activeParts[0])
		if err0 != nil {
			dec0 = activeParts[0]
		}
		for _, r := range spec.ReservedFirstSegment {
			if strings.EqualFold(dec0, r) {
				return nil, false
			}
		}
	}

	if len(spec.ExcludeSegmentSuffixes) > 0 {
		for _, rp := range activeParts {
			dec, err := url.PathUnescape(rp)
			if err != nil {
				dec = rp
			}
			decLow := strings.ToLower(dec)
			for _, suf := range spec.ExcludeSegmentSuffixes {
				if strings.HasSuffix(decLow, strings.ToLower(suf)) {
					return nil, false
				}
			}
		}
	}

	if len(spec.AnyOf) > 0 {
		for _, sub := range spec.AnyOf {
			if subParams, ok := matchDeclarativeRoute(sub, u, host, activeParts); ok {
				for k, v := range spec.Defaults {
					if _, exists := subParams[k]; !exists {
						subParams[k] = v
					}
				}
				return subParams, true
			}
		}
		return nil, false
	}

	params := map[string]string{
		"host":   host,
		"origin": "https://" + host,
	}
	for k, v := range spec.Defaults {
		params[k] = v
	}

	if spec.HostSubdomain != nil {
		suf := strings.ToLower(spec.HostSubdomain.Suffix)
		if !strings.HasSuffix(host, suf) || len(host) <= len(suf) {
			return nil, false
		}
		sub := host[:len(host)-len(suf)]
		if spec.HostSubdomain.StripOptional2LetterRegion {
			if dotIdx := strings.LastIndexByte(sub, '.'); dotIdx > 0 && len(sub)-dotIdx-1 == 2 {
				sub = sub[:dotIdx]
			}
		}
		if !validateDeclarativeParam(sub, "alnum_dash", nil, spec.HostSubdomain.Reserved, 1, 80) {
			return nil, false
		}
		params[spec.HostSubdomain.Param] = sub
	}

	if spec.HostMap != nil {
		normH := host
		if spec.HostMap.StripWww {
			normH = strings.TrimPrefix(normH, "www.")
		}
		mapped := spec.HostMap.Exact[normH]
		if mapped == "" && spec.HostMap.SuffixSubdomain != "" {
			suf := strings.ToLower(spec.HostMap.SuffixSubdomain)
			if strings.HasSuffix(normH, suf) && len(normH) > len(suf) {
				sub := normH[:len(normH)-len(suf)]
				if validateDeclarativeParam(sub, "pkg", nil, nil, 1, 80) {
					mapped = sub
				}
			}
		}
		if mapped == "" {
			return nil, false
		}
		params[spec.HostMap.Param] = mapped
	}

	if spec.AllSegmentsCharset != "" {
		if len(activeParts) == 0 {
			return nil, false
		}
		decodedAll := make([]string, len(activeParts))
		for i, rp := range activeParts {
			dec, err := url.PathUnescape(rp)
			if err != nil || !validateDeclarativeParam(dec, spec.AllSegmentsCharset, nil, nil, 1, 160) {
				return nil, false
			}
			decodedAll[i] = dec
		}
		params["joinedPath"] = strings.Join(decodedAll, "/")
	}

	if spec.PathContainsSegment != "" {
		foundSeg := false
		for _, rp := range activeParts {
			dec, err := url.PathUnescape(rp)
			if err == nil && strings.EqualFold(dec, spec.PathContainsSegment) {
				foundSeg = true
				break
			}
		}
		if !foundSeg {
			return nil, false
		}
	}

	if spec.SplitOnSegment != nil {
		sp := spec.SplitOnSegment
		delimIdx := -1
		for i, rp := range activeParts {
			dec, err := url.PathUnescape(rp)
			if err == nil && dec == sp.Delimiter {
				delimIdx = i
				break
			}
		}
		minLeft := sp.LeftMinSegs
		if minLeft <= 0 {
			minLeft = 1
		}
		if delimIdx < minLeft {
			return nil, false
		}
		leftParts := make([]string, delimIdx)
		for i := 0; i < delimIdx; i++ {
			dec, err := url.PathUnescape(activeParts[i])
			if err != nil || dec == "" {
				return nil, false
			}
			leftParts[i] = dec
		}
		leftVal := strings.Join(leftParts, "/")
		if !isValidSafeSubpath(leftVal) {
			return nil, false
		}
		params[sp.LeftParam] = leftVal

		rightStart := delimIdx + 1
		if sp.AfterLiteral != "" {
			if rightStart >= len(activeParts) {
				return nil, false
			}
			decLit, err := url.PathUnescape(activeParts[rightStart])
			if err != nil || decLit != sp.AfterLiteral {
				return nil, false
			}
			rightStart++
		}
		minTail := 1
		if sp.TailParam != "" {
			minTail = 2
		}
		if len(activeParts) < rightStart+minTail {
			return nil, false
		}
		if sp.RightParam != "" {
			rSegs := make([]string, 0, len(activeParts)-rightStart)
			for i := rightStart; i < len(activeParts); i++ {
				dec, err := url.PathUnescape(activeParts[i])
				if err != nil || dec == "" {
					return nil, false
				}
				rSegs = append(rSegs, dec)
			}
			rVal := strings.Join(rSegs, "/")
			if !isValidSafeSubpath(rVal) {
				return nil, false
			}
			params[sp.RightParam] = rVal
		}
		if sp.TailParam != "" {
			tSegs := make([]string, 0, len(activeParts)-rightStart-1)
			for i := rightStart + 1; i < len(activeParts); i++ {
				dec, err := url.PathUnescape(activeParts[i])
				if err != nil || dec == "" {
					return nil, false
				}
				tSegs = append(tSegs, dec)
			}
			tVal := strings.Join(tSegs, "/")
			if !isValidSafeSubpath(tVal) {
				return nil, false
			}
			params[sp.TailParam] = tVal
		}
	}

	if spec.ScanSegment != nil {
		sc := spec.ScanSegment
		hasPrefix := func(seg string) bool {
			return !sc.RequirePrefix || (sc.StripPrefix != "" && len(seg) > len(sc.StripPrefix) &&
				strings.EqualFold(seg[:len(sc.StripPrefix)], sc.StripPrefix))
		}
		var candRaw string
		hasCand := false
		if sc.LastOrBeforeLiteral != "" {
			if len(activeParts) == 0 {
				return nil, false
			}
			lastDec, _ := url.PathUnescape(activeParts[len(activeParts)-1])
			if strings.EqualFold(lastDec, sc.LastOrBeforeLiteral) {
				if len(activeParts) < 2 {
					return nil, false
				}
				candRaw = activeParts[len(activeParts)-2]
				hasCand = true
			} else {
				candRaw = activeParts[len(activeParts)-1]
				hasCand = true
			}
		} else if sc.AfterLiteral != "" {
			for i, rp := range activeParts {
				dec, err := url.PathUnescape(rp)
				if err == nil && strings.EqualFold(dec, sc.AfterLiteral) && i+1 < len(activeParts) {
					candRaw = activeParts[i+1]
					hasCand = true
					break
				}
			}
		} else if sc.ScanLast {
			for i := len(activeParts) - 1; i >= 0; i-- {
				rp := activeParts[i]
				dec, err := url.PathUnescape(rp)
				if err == nil && hasPrefix(dec) && validateDeclarativeParam(dec, sc.Charset, nil, nil, sc.MinLen, sc.MaxLen) {
					candRaw = rp
					hasCand = true
					break
				}
			}
		} else {
			for _, rp := range activeParts {
				dec, err := url.PathUnescape(rp)
				if err == nil && hasPrefix(dec) && validateDeclarativeParam(dec, sc.Charset, nil, nil, sc.MinLen, sc.MaxLen) {
					candRaw = rp
					hasCand = true
					break
				}
			}
		}
		if !hasCand {
			return nil, false
		}
		dec, err := url.PathUnescape(candRaw)
		if err != nil || !hasPrefix(dec) {
			return nil, false
		}
		if sc.StripPrefix != "" && len(dec) >= len(sc.StripPrefix) && strings.EqualFold(dec[:len(sc.StripPrefix)], sc.StripPrefix) {
			dec = dec[len(sc.StripPrefix):]
		}
		if sc.StripSuffix != "" && len(dec) >= len(sc.StripSuffix) && strings.EqualFold(dec[len(dec)-len(sc.StripSuffix):], sc.StripSuffix) {
			dec = dec[:len(dec)-len(sc.StripSuffix)]
		}
		if !validateDeclarativeParam(dec, sc.Charset, nil, nil, sc.MinLen, sc.MaxLen) {
			return nil, false
		}
		transformed := applyParamTransformGo(dec, sc.Transform)
		if sc.Transform == "strip_dashes" && !validateDeclarativeParam(transformed, sc.Charset, nil, nil, sc.MinLen, sc.MaxLen) {
			return nil, false
		}
		params[sc.Param] = transformed
	}

	if spec.ExactSegments != nil && spec.ExactSegments.Count != nil && spec.PathSegments == nil {
		if len(activeParts) != *spec.ExactSegments.Count {
			return nil, false
		}
	}

	if spec.PathSegments != nil {
		minReq := 0
		for _, s := range spec.PathSegments {
			if s.IsLiteral || !s.ParamSpec.Optional {
				minReq++
			}
		}
		exact := true
		if spec.ExactSegments != nil {
			exact = spec.ExactSegments.Bool
		}
		hasGreedy := len(spec.PathSegments) > 0 && !spec.PathSegments[len(spec.PathSegments)-1].IsLiteral && spec.PathSegments[len(spec.PathSegments)-1].ParamSpec.Greedy
		if hasGreedy {
			if len(activeParts) < minReq {
				return nil, false
			}
		} else if exact {
			if len(activeParts) < minReq || len(activeParts) > len(spec.PathSegments) {
				return nil, false
			}
		} else {
			if len(activeParts) < minReq {
				return nil, false
			}
		}

		for idx, seg := range spec.PathSegments {
			if idx >= len(activeParts) {
				if !seg.IsLiteral && seg.ParamSpec.Optional {
					continue
				}
				return nil, false
			}
			if seg.IsLiteral {
				decPart, err := url.PathUnescape(activeParts[idx])
				if err != nil || decPart != seg.Literal {
					return nil, false
				}
				continue
			}
			ps := seg.ParamSpec
			var candidate string
			if ps.Greedy && idx == len(spec.PathSegments)-1 {
				joinedEscaped := strings.Join(activeParts[idx:], "/")
				unesc, err := url.PathUnescape(joinedEscaped)
				if err != nil {
					return nil, false
				}
				candidate = unesc
			} else {
				unesc, err := url.PathUnescape(activeParts[idx])
				if err != nil {
					return nil, false
				}
				candidate = unesc
			}
			if ps.StripPrefix != "" && len(candidate) >= len(ps.StripPrefix) && strings.EqualFold(candidate[:len(ps.StripPrefix)], ps.StripPrefix) {
				candidate = candidate[len(ps.StripPrefix):]
			}
			if ps.StripSuffix != "" && len(candidate) >= len(ps.StripSuffix) && strings.EqualFold(candidate[len(candidate)-len(ps.StripSuffix):], ps.StripSuffix) {
				candidate = candidate[:len(candidate)-len(ps.StripSuffix)]
			}
			if !validateDeclarativeParam(candidate, ps.Charset, ps.AllowValues, ps.Reserved, ps.MinLen, ps.MaxLen) {
				return nil, false
			}
			transformed := applyParamTransformGo(candidate, ps.Transform)
			if ps.Transform == "strip_dashes" && !validateDeclarativeParam(transformed, ps.Charset, ps.AllowValues, ps.Reserved, ps.MinLen, ps.MaxLen) {
				return nil, false
			}
			params[ps.Param] = transformed
		}
	}

	if len(spec.QueryParams) > 0 {
		q := u.Query()
		for _, qp := range spec.QueryParams {
			keys := qp.Names
			if len(keys) == 0 && qp.Name != "" {
				keys = []string{qp.Name}
			}
			var matchedVals []string
			for qk, qvals := range q {
				for _, k := range keys {
					if strings.EqualFold(qk, k) {
						matchedVals = append(matchedVals, qvals...)
						break
					}
				}
			}
			if len(matchedVals) > 1 {
				return nil, false
			}
			val := ""
			if len(matchedVals) == 1 {
				val = matchedVals[0]
			}
			if val == "" {
				if qp.Optional {
					if qp.Default != "" {
						params[qp.Param] = qp.Default
					}
					continue
				}
				return nil, false
			}
			if qp.Charset == "prismic_single_doc_query" {
				if !validatePrismicSingleDocQueryParam(val, qp.AllowValues, qp.MinLen, qp.MaxLen, hasExactPageSize1(q)) {
					return nil, false
				}
			} else if !validateDeclarativeParam(val, qp.Charset, qp.AllowValues, nil, qp.MinLen, qp.MaxLen) {
				return nil, false
			}
			if qp.Charset == "cpsc_query_term" {
				val = strings.TrimSpace(val)
			}
			transformed := applyParamTransformGo(val, qp.Transform)
			if qp.Transform == "strip_dashes" && !validateDeclarativeParam(transformed, qp.Charset, qp.AllowValues, nil, qp.MinLen, qp.MaxLen) {
				return nil, false
			}
			params[qp.Param] = transformed
		}
	}

	for dk, dv := range spec.DerivedParams {
		v := applyParamTransformGo(params[dv.FromParam], dv.Transform)
		if v == "" {
			// An empty derived value would leave a hole in the twin URL; let a later route match instead.
			return nil, false
		}
		params[dk] = v
	}

	return params, true
}

func validateDeclarativeParam(val, charset string, allowValues, reserved []string, minLen, maxLen int) bool {
	if minLen <= 0 {
		minLen = 1
	}
	if maxLen <= 0 {
		maxLen = 160
	}
	if len(val) < minLen || len(val) > maxLen {
		return false
	}
	if len(allowValues) > 0 {
		matched := false
		for _, av := range allowValues {
			if val == av {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if len(reserved) > 0 {
		lower := strings.ToLower(val)
		for _, r := range reserved {
			if lower == strings.ToLower(r) {
				return false
			}
		}
	}
	cs := charset
	if cs == "" {
		cs = "pkg"
	}
	switch cs {
	case "alnum":
		for i := 0; i < len(val); i++ {
			if !isASCIIAlnum(val[i]) {
				return false
			}
		}
		return true
	case "digits":
		for i := 0; i < len(val); i++ {
			if val[i] < '0' || val[i] > '9' {
				return false
			}
		}
		return true
	case "alnum_dash", "slug":
		for i := 0; i < len(val); i++ {
			b := val[i]
			if !isASCIIAlnum(b) && b != '_' && b != '-' {
				return false
			}
		}
		return true
	case "hex":
		for i := 0; i < len(val); i++ {
			b := val[i]
			if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')) {
				return false
			}
		}
		return true
	case "cpsc_recall_num":
		for i := 0; i < len(val); i++ {
			b := val[i]
			if !isASCIIAlnum(b) && b != '-' {
				return false
			}
		}
		return true
	case "cpsc_query_term":
		trimmed := strings.TrimSpace(val)
		if len(trimmed) < minLen || len(trimmed) > maxLen || strings.Contains(trimmed, "..") {
			return false
		}
		for i := 0; i < len(trimmed); i++ {
			b := trimmed[i]
			if !isASCIIAlnum(b) && b != '.' && b != '_' && b != '~' && b != '-' && b != ' ' {
				return false
			}
		}
		return true
	case "pkg":
		for i := 0; i < len(val); i++ {
			b := val[i]
			if !isASCIIAlnum(b) && b != '_' && b != '-' && b != '.' {
				return false
			}
		}
		return val != "." && val != ".."
	case "model_slug", "url_seg":
		for i := 0; i < len(val); i++ {
			b := val[i]
			if !isASCIIAlnum(b) && b != '_' && b != '-' && b != '.' && b != ':' && b != '~' {
				return false
			}
		}
		return val != "." && val != ".."
	case "npm_scope":
		if len(val) < 2 || val[0] != '@' {
			return false
		}
		return isValidNpmTokenGo(val[1:])
	case "npm_pkg":
		return isValidNpmTokenGo(val)
	case "at_handle":
		return len(val) >= 2 && val[0] == '@' && !strings.ContainsAny(val, "/ ")
	case "socrata_4x4":
		return isValidSocrata4x4Go(val)
	case "cve_id":
		return isValidCVEIDGo(val)
	case "openalex_work":
		if len(val) < 6 || len(val) > 16 || (val[0] != 'W' && val[0] != 'w') {
			return false
		}
		return validateDeclarativeParam(val[1:], "digits", nil, nil, 5, 15)
	case "pmc_id":
		if len(val) < 4 || !strings.EqualFold(val[:3], "pmc") {
			return false
		}
		return validateDeclarativeParam(val[3:], "digits", nil, nil, 1, 15)
	case "nct_id":
		if len(val) != 11 || !strings.EqualFold(val[:3], "nct") {
			return false
		}
		return validateDeclarativeParam(val[3:], "digits", nil, nil, 8, 8)
	case "arxiv_id":
		if len(val) < 4 || len(val) > 64 || strings.Contains(val, "..") {
			return false
		}
		for i := 0; i < len(val); i++ {
			b := val[i]
			if !isASCIIAlnum(b) && b != '.' && b != '_' && b != '-' && b != '/' {
				return false
			}
		}
		return true
	case "doi_rest":
		return isValidDOIRest(val)
	case "safe_subpath":
		return isValidSafeSubpath(val)
	case "leading_digits_slug":
		digitEnd := 0
		for digitEnd < len(val) && val[digitEnd] >= '0' && val[digitEnd] <= '9' {
			digitEnd++
		}
		if digitEnd == 0 || digitEnd > 20 {
			return false
		}
		if digitEnd == len(val) {
			return true
		}
		if val[digitEnd] != '-' || digitEnd+1 >= len(val) {
			return false
		}
		return validateDeclarativeParam(val[digitEnd+1:], "url_seg", nil, nil, 1, 200)
	case "brew_id":
		for i := 0; i < len(val); i++ {
			b := val[i]
			if !isASCIIAlnum(b) && b != '_' && b != '+' && b != '@' && b != '.' && b != '-' {
				return false
			}
		}
		return val != "." && val != ".."
	case "notion_page_id":
		_, ok := extractNotionPageUUID32(val)
		return ok
	case "sanity_single_doc_query":
		return isSanitySingleDocGROQ(val)
	case "prismic_single_doc_query":
		return isPrismicSingleDocQuery(val, false)
	case "strapi_content_type":
		return isValidStrapiContentType(val)
	case "strapi_doc_id":
		return isValidStrapiDocID(val)
	default:
		return false
	}
}

var (
	rePrismicSingleDocPred = newLazyRegexp(`(?i)(?:^|[^a-z0-9_])at\s*\(\s*(?:document\.(?:id|uid)|my\.[a-z0-9_-]+\.uid)\s*,`)
	rePrismicAnyAtPred     = newLazyRegexp(`(?i)(?:^|[^a-z0-9_])at\s*\(`)
)

func isPrintableASCIIParam(val string) bool {
	if val == "" {
		return false
	}
	for i := 0; i < len(val); i++ {
		if val[i] < 0x20 || val[i] > 0x7e {
			return false
		}
	}
	return true
}

func isSanitySingleDocGROQ(val string) bool {
	if !isPrintableASCIIParam(val) {
		return false
	}
	trimmed := strings.TrimSpace(val)
	if len(trimmed) < 5 || trimmed[0] != '*' {
		return false
	}
	i := 1
	for i < len(trimmed) && (trimmed[i] == ' ' || trimmed[i] == '\t' || trimmed[i] == '\n' || trimmed[i] == '\r') {
		i++
	}
	if i >= len(trimmed) || trimmed[i] != '[' {
		return false
	}
	depth := 0
	var quote byte
	escaped := false
	closeFilterIdx := -1
	for ; i < len(trimmed); i++ {
		c := trimmed[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '[' {
			depth++
		} else if c == ']' {
			depth--
			if depth == 0 {
				closeFilterIdx = i
				break
			}
		}
	}
	if closeFilterIdx < 0 || depth != 0 {
		return false
	}
	rest := strings.TrimSpace(trimmed[closeFilterIdx+1:])
	if !strings.HasPrefix(rest, "[0]") {
		return false
	}
	afterSelector := strings.TrimSpace(rest[3:])
	if afterSelector == "" {
		return true
	}
	if afterSelector[0] != '{' {
		return false
	}
	// Verify balanced projection `{...}` running to end of query (reject trailing slices/arrays).
	braceDepth := 0
	quote = 0
	escaped = false
	for j := 0; j < len(afterSelector); j++ {
		c := afterSelector[j]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '{' {
			braceDepth++
		} else if c == '}' {
			braceDepth--
			if braceDepth == 0 {
				return strings.TrimSpace(afterSelector[j+1:]) == ""
			}
		}
	}
	return false
}

func hasExactPageSize1(q url.Values) bool {
	if len(q) == 0 {
		return false
	}
	var matched []string
	for k, vals := range q {
		if strings.EqualFold(k, "pageSize") {
			matched = append(matched, vals...)
		}
	}
	return len(matched) == 1 && strings.TrimSpace(matched[0]) == "1"
}

func isPrismicSingleDocQuery(val string, hasPageSize1 bool) bool {
	if !isPrintableASCIIParam(val) {
		return false
	}
	if rePrismicSingleDocPred.MatchString(val) {
		return true
	}
	if hasPageSize1 && rePrismicAnyAtPred.MatchString(val) {
		return true
	}
	return false
}

func validatePrismicSingleDocQueryParam(val string, allowValues []string, minLen, maxLen int, hasPageSize1 bool) bool {
	if minLen <= 0 {
		minLen = 1
	}
	if maxLen <= 0 {
		maxLen = 160
	}
	if len(val) < minLen || len(val) > maxLen {
		return false
	}
	if len(allowValues) > 0 {
		matched := false
		for _, av := range allowValues {
			if val == av {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return isPrismicSingleDocQuery(val, hasPageSize1)
}

func isValidStrapiContentType(val string) bool {
	if val == "" || len(val) > 80 {
		return false
	}
	c0 := val[0]
	if !((c0 >= 'a' && c0 <= 'z') || (c0 >= 'A' && c0 <= 'Z')) {
		return false
	}
	for i := 0; i < len(val); i++ {
		b := val[i]
		if !isASCIIAlnum(b) && b != '_' && b != '-' {
			return false
		}
	}
	low := strings.ToLower(val)
	// Reject API version tokens (v0..v9, v10, v2024, etc.)
	if low[0] == 'v' && len(low) >= 2 {
		allDigits := true
		for i := 1; i < len(low); i++ {
			if low[i] < '0' || low[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return false
		}
	}
	switch low {
	case "auth", "users", "upload", "graphql", "all", "list", "search", "export", "status", "health", "metrics", "admin", "oauth", "webhook", "webhooks":
		return false
	}
	return true
}

func isValidStrapiDocID(val string) bool {
	if val == "" || len(val) > 128 || val == "." || val == ".." {
		return false
	}
	for i := 0; i < len(val); i++ {
		b := val[i]
		if !isASCIIAlnum(b) && b != '_' && b != '-' && b != '.' && b != ':' && b != '~' {
			return false
		}
	}
	low := strings.ToLower(val)
	if strings.HasSuffix(low, ".json") || strings.HasSuffix(low, ".xml") || strings.HasSuffix(low, ".csv") {
		return false
	}
	switch low {
	case "all", "list", "search", "export", "graphql", "users":
		return false
	}
	return true
}

func isValidNpmTokenGo(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if i == 0 && !isASCIIAlnum(b) && b != '-' && b != '~' {
			return false
		}
		if !isASCIIAlnum(b) && b != '-' && b != '.' && b != '_' && b != '~' {
			return false
		}
	}
	return true
}

func isValidSocrata4x4Go(val string) bool {
	if len(val) != 9 || val[4] != '-' {
		return false
	}
	hasDigit := false
	for i := 0; i < 9; i++ {
		if i == 4 {
			continue
		}
		c := val[i]
		if c >= '0' && c <= '9' {
			hasDigit = true
		} else if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return hasDigit
}

func isValidCVEIDGo(val string) bool {
	if len(val) < 13 || !strings.EqualFold(val[:4], "cve-") || val[8] != '-' {
		return false
	}
	return validateDeclarativeParam(val[4:8], "digits", nil, nil, 4, 4) &&
		validateDeclarativeParam(val[9:], "digits", nil, nil, 4, 16)
}

func isASCIIAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isValidDOIRest(val string) bool {
	if !strings.HasPrefix(val, "10.") {
		return false
	}
	slashIdx := strings.IndexByte(val, '/')
	if slashIdx < 7 || slashIdx > 12 {
		return false
	}
	for i := 3; i < slashIdx; i++ {
		if val[i] < '0' || val[i] > '9' {
			return false
		}
	}
	suffix := val[slashIdx+1:]
	if len(suffix) == 0 {
		return false
	}
	for i := 0; i < len(suffix); i++ {
		b := suffix[i]
		if b <= 0x20 || b == 0x7f {
			return false
		}
	}
	return true
}

func isValidSafeSubpath(val string) bool {
	parts := strings.Split(val, "/")
	if len(parts) == 0 {
		return false
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		for i := 0; i < len(seg); i++ {
			b := seg[i]
			if b <= 0x20 || b >= 0x7f || b == '?' || b == '#' || b == '\\' {
				return false
			}
		}
	}
	return true
}

func encodeURIComponent(s string) string {
	const hexUpper = "0123456789ABCDEF"
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		b := s[i]
		if isASCIIAlnum(b) || b == '-' || b == '_' || b == '.' || b == '!' || b == '~' || b == '*' || b == '\'' || b == '(' || b == ')' {
			sb.WriteByte(b)
		} else {
			sb.WriteByte('%')
			sb.WriteByte(hexUpper[b>>4])
			sb.WriteByte(hexUpper[b&0x0f])
		}
	}
	return sb.String()
}

func encodePathPcharSegment(s string) string {
	const hexUpper = "0123456789ABCDEF"
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		b := s[i]
		if isASCIIAlnum(b) || b == '-' || b == '_' || b == '.' || b == '!' || b == '~' || b == '*' || b == '\'' || b == '(' || b == ')' || b == '@' || b == '+' {
			sb.WriteByte(b)
		} else {
			sb.WriteByte('%')
			sb.WriteByte(hexUpper[b>>4])
			sb.WriteByte(hexUpper[b&0x0f])
		}
	}
	return sb.String()
}

func encodeSafeSubpath(val string) string {
	parts := strings.Split(val, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			continue
		}
		out = append(out, encodePathPcharSegment(p))
	}
	return strings.Join(out, "/")
}

func isIdentChar(b byte) bool {
	return isASCIIAlnum(b) || b == '_'
}

func sanitizeDeclInlineCodeVal(val string) string {
	return strings.NewReplacer(
		"`", "'",
		"\r", " ",
		"\n", " ",
		"|", "&#124;",
	).Replace(val)
}

func isDeclarativeVarMarkdownFormatted(topVars, itemVars map[string]DeclarativeVarSpec, varName string, depth int) bool {
	if varName == "" || depth > 4 {
		return false
	}
	spec, ok := itemVars[varName]
	if !ok {
		spec, ok = topVars[varName]
	}
	if !ok {
		return false
	}
	if spec.Format == "html_to_md" || spec.Format == "se_markdown" {
		return true
	}
	if spec.FallbackVar != "" && isDeclarativeVarMarkdownFormatted(topVars, itemVars, spec.FallbackVar, depth+1) {
		return true
	}
	if strings.HasPrefix(spec.Template, "{") && strings.HasSuffix(spec.Template, "}") && strings.Count(spec.Template, "{") == 1 {
		inner := spec.Template[1 : len(spec.Template)-1]
		if isDeclarativeVarMarkdownFormatted(topVars, itemVars, inner, depth+1) {
			return true
		}
	}
	return false
}

func escapeDeclMarkdownBrackets(val string) string {
	clean := neutralizeAllUnsafeMarkdownLinksLinearGo(val)
	return strings.NewReplacer(
		"\r", " ",
		"\n", " ",
		"](", `\]\(`,
		"[", `\[`,
		"]", `\]`,
	).Replace(clean)
}

func escapeUnescapedMarkdownBracketsGo(val string) string {
	clean := val
	if strings.Contains(clean, "](") || strings.Contains(clean, "]:") || strings.Contains(clean, "//") {
		clean = neutralizeAllUnsafeMarkdownLinksLinearGo(clean)
	}
	if !strings.ContainsAny(clean, "\r\n[]") {
		return clean
	}
	var sb strings.Builder
	sb.Grow(len(clean) + 8)
	n := len(clean)
	for i := 0; i < n; i++ {
		c := clean[i]
		if c == '\r' || c == '\n' {
			sb.WriteByte(' ')
			continue
		}
		if c == '[' || c == ']' {
			if !isBackslashEscapedAt(clean, i) {
				sb.WriteByte('\\')
			}
			sb.WriteByte(c)
			if c == ']' && i+1 < n && clean[i+1] == '(' {
				sb.WriteString(`\(`)
				i++
			}
			continue
		}
		sb.WriteByte(c)
	}
	return sb.String()
}

func escapeDeclMarkdownBlock(val string) string {
	out := strings.TrimSpace(escapeDeclMarkdownBrackets(val))
	if strings.HasPrefix(out, "#") {
		out = `\` + out
	}
	return out
}

func escapeDeclPlainTextPreservingNewlines(val string) string {
	norm := strings.ReplaceAll(strings.ReplaceAll(val, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(norm, "\n")
	for i, line := range lines {
		escaped := neutralizeAllUnsafeMarkdownLinksLinearGo(line)
		escaped = strings.NewReplacer(
			"](", `\]\(`,
			"[", `\[`,
			"]", `\]`,
		).Replace(escaped)
		escaped = strings.ReplaceAll(escaped, "<", "&lt;")
		trimmedLeft := strings.TrimLeft(escaped, " \t")
		if strings.HasPrefix(trimmedLeft, "#") {
			leadingLen := len(escaped) - len(trimmedLeft)
			escaped = escaped[:leadingLen] + `\` + trimmedLeft
		}
		lines[i] = escaped
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func sanitizeDeclLinkURLVal(val string) string {
	cleaned := strings.NewReplacer("\r", "", "\n", "", "\t", "", " ", "%20").Replace(strings.TrimSpace(val))
	return PercentEncodeUnsafeRecordURLChars(cleaned)
}

func expandSafeMarkdownTemplate(tmpl string, lookup func(string) string, isComposedVar func(string) bool) string {
	var sb strings.Builder
	sb.Grow(len(tmpl) + 16)
	n := len(tmpl)
	i := 0
	for i < n {
		if tmpl[i] == '`' {
			end := strings.IndexByte(tmpl[i+1:], '`')
			if end >= 0 {
				inner := tmpl[i+1 : i+1+end]
				expanded := expandTemplate(inner, func(k string) string {
					v := lookup(k)
					if isComposedVar != nil && isComposedVar(k) {
						return v
					}
					return sanitizeDeclInlineCodeVal(v)
				})
				sb.WriteByte('`')
				sb.WriteString(expanded)
				sb.WriteByte('`')
				i += end + 2
				continue
			}
		}
		if tmpl[i] == '[' {
			mid := -1
			for j := i + 1; j < n; j++ {
				if tmpl[j] == '\n' || tmpl[j] == '[' {
					break
				}
				if tmpl[j] == ']' {
					if j+1 < n && tmpl[j+1] == '(' {
						mid = j
					}
					break
				}
			}
			if mid > i {
				closeIdx := -1
				for j := mid + 2; j < n; j++ {
					if tmpl[j] == '\n' || tmpl[j] == '(' || tmpl[j] == '`' {
						break
					}
					if tmpl[j] == ')' {
						closeIdx = j
						break
					}
				}
				if closeIdx > mid+2 {
					labelTpl := tmpl[i+1 : mid]
					urlTpl := tmpl[mid+2 : closeIdx]
					labelVal := strings.TrimSpace(expandSafeMarkdownTemplate(labelTpl, lookup, isComposedVar))
					urlVal := strings.TrimSpace(expandTemplate(urlTpl, func(k string) string {
						return sanitizeDeclLinkURLVal(lookup(k))
					}))
					if (strings.HasPrefix(urlVal, "https://") || strings.HasPrefix(urlVal, "http://")) &&
						!strings.ContainsAny(urlVal, "<>\"' \t\r\n") {
						sb.WriteByte('[')
						sb.WriteString(labelVal)
						sb.WriteString("](")
						sb.WriteString(urlVal)
						sb.WriteByte(')')
					} else {
						sb.WriteString(labelVal)
					}
					i = closeIdx + 1
					continue
				}
			}
		}
		if tmpl[i] == '{' {
			j := i + 1
			for j < n && isIdentChar(tmpl[j]) {
				j++
			}
			if j > i+1 && j < n && tmpl[j] == '}' {
				k := tmpl[i+1 : j]
				val := lookup(k)
				if isComposedVar != nil && isComposedVar(k) {
					sb.WriteString(val)
				} else {
					sb.WriteString(escapeDeclMarkdownBrackets(val))
				}
				i = j + 1
				continue
			}
		}
		sb.WriteByte(tmpl[i])
		i++
	}
	return sb.String()
}

func expandTemplate(tmpl string, lookup func(string) string) string {
	if strings.IndexByte(tmpl, '{') < 0 {
		return tmpl
	}
	var sb strings.Builder
	sb.Grow(len(tmpl) + 16)
	n := len(tmpl)
	i := 0
	for i < n {
		if tmpl[i] != '{' {
			sb.WriteByte(tmpl[i])
			i++
			continue
		}
		j := i + 1
		for j < n && isIdentChar(tmpl[j]) {
			j++
		}
		if j > i+1 && j < n && tmpl[j] == '}' {
			sb.WriteString(lookup(tmpl[i+1 : j]))
			i = j + 1
		} else {
			sb.WriteByte('{')
			i++
		}
	}
	return sb.String()
}

// Format transforms a fetched JSON, XML, or text twin body into clean GitHub-Flavored Markdown and structured metadata.
// Returns `(nil, false)` on malformed, HTML soft-404, or schema-mismatched payloads so callers safely fall back to HTML scraping.
func (m *DeclarativeTwinMatch) Format(rawBody string) (*DeclarativeFormattedDoc, bool) {
	if m == nil {
		return nil, false
	}
	doc, ok := m.format(rawBody)
	observeTwinOutcome(m, doc, ok)
	return doc, ok
}

func (m *DeclarativeTwinMatch) format(rawBody string) (*DeclarativeFormattedDoc, bool) {
	body := strings.TrimPrefix(rawBody, "\ufeff")
	if m.route.DSLV2 != nil {
		spec := m.route.DSLV2.Spec()
		if spec == nil {
			return nil, false
		}
		return formatDSLV2TwinRouteWithFetchGo(*spec, body, m.origURL, m.FetchURL, m.params)
	}
	ext := m.route.Extract
	if m.route.Uses != "" {
		resolvedExt, okLeg, err := resolveTwinUsesToExtractGo(m.route.Uses, m.route.Twin.Kind)
		if err != nil || !okLeg {
			return nil, false
		}
		if len(m.route.Params) > 0 {
			if v, ok := m.route.Params["titleTemplate"]; ok && resolvedExt.TitleTemplate == "" {
				resolvedExt.TitleTemplate = v
			}
			if v, ok := m.route.Params["pathParam"]; ok && resolvedExt.PathParam == "" {
				resolvedExt.PathParam = v
			}
		}
		ext = resolvedExt
	}
	var doc *DeclarativeFormattedDoc
	var ok bool
	if ext.CommerceMode != "" {
		// Commerce twins (JSON or text, e.g. the bigcommerce_sitemap XML) always format with their registered
		// internal/catalog formatter, whatever the twin kind.
		doc, ok = formatCommerceTwinGo([]byte(body), ext.CommerceMode, m.origURL, m.FetchURL)
	} else if m.route.Twin.Kind == "text" || ext.TextMode != "" || ext.XML != nil || ext.IcimsPortal {
		doc, ok = m.formatTextTwinWithExt(body, ext)
	} else {
		doc, ok = m.formatJSONTwin(body, ext)
	}
	if !ok || doc == nil {
		return nil, false
	}
	return sanitizeDeclarativeFormattedDocGo(doc)
}

func escapeDangerousRawHTMLInLineDeclGo(line string) string {
	firstLt := strings.IndexByte(line, '<')
	hasInline := strings.Contains(line, "](")
	hasRef := strings.Contains(line, "]:")
	if firstLt < 0 && !hasInline && !hasRef && !strings.Contains(line, "//") {
		return line
	}
	out := line
	if firstLt >= 0 {
		var sb strings.Builder
		sb.Grow(len(line) + 8)
		i := 0
		n := len(line)
		var scannedByLen [32]int
		for i < n {
			ch := line[i]
			if ch == '`' {
				tEnd := i + 1
				for tEnd < n && line[tEnd] == '`' {
					tEnd++
				}
				tickLen := tEnd - i
				if tickLen < 32 {
					search := tEnd
					if scannedByLen[tickLen] > search {
						search = scannedByLen[tickLen]
					}
					closeStart := -1
					for search < n {
						rel := strings.IndexByte(line[search:], '`')
						if rel < 0 {
							scannedByLen[tickLen] = n
							break
						}
						hit := search + rel
						cEnd := hit + 1
						for cEnd < n && line[cEnd] == '`' {
							cEnd++
						}
						if cEnd-hit == tickLen {
							closeStart = hit
							scannedByLen[tickLen] = cEnd
							break
						}
						search = cEnd
						scannedByLen[tickLen] = cEnd
					}
					if closeStart >= 0 {
						sb.WriteString(line[i : closeStart+tickLen])
						i = closeStart + tickLen
						continue
					}
				}
				sb.WriteString(line[i:tEnd])
				i = tEnd
				continue
			}
			if ch == '<' {
				sb.WriteString("&lt;")
				i++
				continue
			}
			sb.WriteByte(ch)
			i++
		}
		out = sb.String()
	}
	if hasInline || hasRef || strings.Contains(out, "//") {
		out = neutralizeAllUnsafeMarkdownLinksLinearGo(out)
	}
	return out
}

// SanitizeDeclarativeTwinMarkdown applies the Markdown pass DeclarativeTwinMatch.Format runs over every twin
// document: raw HTML outside fences is escaped and unsafe or bare-protocol links are neutralized.
func SanitizeDeclarativeTwinMarkdown(md string) string {
	return escapeDangerousRawHTMLOutsideFencesDeclGo(md)
}

func escapeDangerousRawHTMLOutsideFencesDeclGo(s string) string {
	if s == "" {
		return ""
	}
	noNul := stripInvisibleAndNUL(s)
	noNul = normalizeMarkdownLineEndings(noNul)
	if strings.IndexByte(noNul, '<') < 0 && !strings.Contains(noNul, "](") && !strings.Contains(noNul, "]:") && !strings.Contains(noNul, "//") {
		return strings.TrimSpace(noNul)
	}
	lines := strings.Split(noNul, "\n")
	inFence := false
	var fenceCh byte
	fenceLen := 0
	for i, ln := range lines {
		lead := 0
		for lead < len(ln) && lead < 4 && ln[lead] == ' ' {
			lead++
		}
		if lead <= 3 && lead+3 <= len(ln) {
			c0 := ln[lead]
			if c0 == '`' || c0 == '~' {
				p := lead
				for p < len(ln) && ln[p] == c0 {
					p++
				}
				rLen := p - lead
				if !inFence && rLen >= 3 && !(c0 == '`' && strings.IndexByte(ln[p:], '`') >= 0) {
					inFence = true
					fenceCh = c0
					fenceLen = rLen
					continue
				}
				if inFence && c0 == fenceCh && rLen >= fenceLen && isBlankASCIILineGo(ln[p:]) {
					inFence = false
					fenceCh = 0
					fenceLen = 0
					continue
				}
			}
		}
		if inFence {
			continue
		}
		lines[i] = escapeDangerousRawHTMLInLineDeclGo(ln)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// ConvertEmbeddedHTMLInMarkdownDoc converts raw HTML blocks and inline tags embedded in a Markdown document (a
// README or model card body) to Markdown, leaving fenced code blocks, indented code blocks and inline code spans
// untouched. It runs before the twin Markdown pass (escapeDangerousRawHTMLOutsideFencesDeclGo), which still
// escapes every `<` this conversion leaves behind, so the escaping guarantees are unchanged. Only Markdown
// document bodies go through it: JSON/HTML field values keep the plain escape.
func ConvertEmbeddedHTMLInMarkdownDoc(md string) string {
	if strings.IndexByte(md, '<') < 0 || strings.IndexByte(md, '>') < 0 {
		return md
	}
	md = stripInvisibleAndNUL(md)
	lines := strings.Split(normalizeMarkdownLineEndings(md), "\n")
	out := make([]string, 0, len(lines))
	// Consecutive prose lines (outside fenced and indented code) are collected into one run, so an HTML block
	// that spans several lines (a README badge row, a `<table>`) converts as a unit.
	var run []string
	flushRun := func() {
		if len(run) == 0 {
			return
		}
		out = append(out, convertEmbeddedHTMLInMarkdownProseDeclGo(strings.Join(run, "\n")))
		run = run[:0]
	}
	inFence := false
	var fenceCh byte
	fenceLen := 0
	inIndented := false
	prevBlank := true
	for _, ln := range lines {
		lead := 0
		for lead < len(ln) && lead < 4 && ln[lead] == ' ' {
			lead++
		}
		if lead <= 3 && lead+3 <= len(ln) {
			c0 := ln[lead]
			if c0 == '`' || c0 == '~' {
				p := lead
				for p < len(ln) && ln[p] == c0 {
					p++
				}
				rLen := p - lead
				if !inFence && rLen >= 3 && !(c0 == '`' && strings.IndexByte(ln[p:], '`') >= 0) {
					flushRun()
					inFence = true
					inIndented = false
					fenceCh = c0
					fenceLen = rLen
					out = append(out, ln)
					continue
				}
				if inFence && c0 == fenceCh && rLen >= fenceLen && isBlankASCIILineGo(ln[p:]) {
					inFence = false
					fenceCh = 0
					fenceLen = 0
					prevBlank = false
					out = append(out, ln)
					continue
				}
			}
		}
		if inFence {
			out = append(out, ln)
			continue
		}
		blank := isBlankASCIILineGo(ln)
		indented := isIndentedCodeLineDeclGo(ln)
		if inIndented && !blank && !indented {
			inIndented = false
		}
		if !inIndented && !blank && indented && prevBlank {
			inIndented = true
		}
		prevBlank = blank
		if inIndented {
			// Indented code blocks are literal text: never converted.
			flushRun()
			out = append(out, ln)
			continue
		}
		run = append(run, ln)
	}
	flushRun()
	return strings.Join(out, "\n")
}

// isIndentedCodeLineDeclGo reports whether ln starts with four columns of indentation (spaces, or a tab before
// the fourth column), the CommonMark indented-code-block marker.
func isIndentedCodeLineDeclGo(ln string) bool {
	for i := 0; i < len(ln) && i < 4; i++ {
		switch ln[i] {
		case ' ':
			continue
		case '\t':
			return true
		default:
			return false
		}
	}
	return len(ln) >= 4
}

// embeddedHTMLConvertibleTagsDeclGo are the HTML elements convertEmbeddedHTMLInMarkdownProseDeclGo hands to the
// shared prose converter (convertInlineHTMLInProseGo / convertSimpleHTMLTablesInProseGo) or to the dangerous
// subtree stripper. Every other `<name` stays literal text and is escaped, so type syntax such as `Vec<String>`
// is never mistaken for an MDX component and removed.
var embeddedHTMLConvertibleTagsDeclGo = func() map[string]bool {
	m := map[string]bool{
		"br": true, "hr": true, "img": true,
		"table": true, "thead": true, "tbody": true, "tfoot": true, "tr": true, "th": true, "td": true,
		"caption": true, "colgroup": true, "col": true,
	}
	for k := range inlinePairedHTMLTagsGo {
		m[k] = true
	}
	for k := range inlineWrapperStripTagsGo {
		m[k] = true
	}
	for k := range dangerousHTMLBlockSetGo {
		m[k] = true
	}
	return m
}()

// embeddedHTMLDropTagsDeclGo are presentational wrappers common in README HTML that the prose converter does not
// know: the tag is removed and its content kept.
var embeddedHTMLDropTagsDeclGo = map[string]bool{
	"center": true, "picture": true, "source": true, "font": true, "small": true, "big": true,
	"abbr": true, "mark": true, "ins": true, "figure": true, "figcaption": true, "tt": true,
}

// convertEmbeddedHTMLInMarkdownProseDeclGo converts raw HTML embedded in a Markdown prose run (no fences, no
// indented code) to Markdown with the same converter SanitizeMarkdown uses: links become `[text](url)`, images
// become Markdown images (tiny badges and unsafe sources are dropped), simple tables become GFM tables, and
// wrappers are removed. Dangerous subtrees (script, style, iframe, ...) and hidden chrome are stripped first,
// and inline code spans are stashed so their text is never touched. The twin Markdown pass still escapes every
// `<` left over, so anything this pass does not convert is escaped exactly as before.
func convertEmbeddedHTMLInMarkdownProseDeclGo(chunk string) string {
	if strings.IndexByte(chunk, '<') < 0 || strings.IndexByte(chunk, '>') < 0 {
		return chunk
	}
	var stash []string
	work := stashMarkdownInlineCodeSpansLinearGo(chunk, &stash)
	work, ok := isolateConvertibleEmbeddedHTMLTagsDeclGo(work)
	if !ok {
		return chunk
	}
	if strings.Contains(work, "<!--") && strings.Contains(work, "-->") {
		work = stripHtmlCommentsLinearGo(work, false)
	}
	work = stripDangerousHTMLSubtreesGo(work)
	work = stripHiddenAndChromeSubtreesGo(work)
	work = convertInlineHTMLInProseGo(work, "", &stash)
	work = restoreMarkdownInlineCodeStashGo(work, stash)
	// Block conversions pad their output with blank lines; keep the run's own leading/trailing newlines instead,
	// so a converted table or badge row sits next to a fence exactly as the source did.
	lead := len(chunk) - len(strings.TrimLeft(chunk, "\n"))
	trail := len(chunk) - len(strings.TrimRight(chunk, "\n"))
	work = strings.Trim(collapseExcessBlankLinesGo(work), "\n")
	if work == "" {
		return strings.Repeat("\n", lead)
	}
	return strings.Repeat("\n", lead) + work + strings.Repeat("\n", trail)
}

// isolateConvertibleEmbeddedHTMLTagsDeclGo makes one linear pass over the tags of s: convertible tags are kept,
// presentational drop tags are removed, and the `<` of every other tag is escaped to `&lt;`. ok is false when s
// holds no convertible or drop tag, so the caller can leave the run untouched.
func isolateConvertibleEmbeddedHTMLTagsDeclGo(s string) (string, bool) {
	noDbl, noSgl := false, false
	var sb strings.Builder
	found := false
	last := 0
	pos := 0
	for pos < len(s) {
		tag, ok := scanNextHTMLTagQuoteAwareGo(s, pos, &noDbl, &noSgl)
		if !ok {
			break
		}
		switch {
		case embeddedHTMLConvertibleTagsDeclGo[tag.tagLower]:
			found = true
			pos = tag.end
		case embeddedHTMLDropTagsDeclGo[tag.tagLower]:
			found = true
			if sb.Cap() == 0 {
				sb.Grow(len(s))
			}
			sb.WriteString(s[last:tag.start])
			last = tag.end
			pos = tag.end
		default:
			// Escape every `<` up to the tag's end and resume after it. Resuming one byte past the `<` instead would
			// rescan the same span from each `<` inside it: a run like `<tag "unclosed <tag "unclosed ...`, whose
			// quotes pair across tags, is one long tag and would cost O(n^2).
			if sb.Cap() == 0 {
				sb.Grow(len(s) + 16)
			}
			sb.WriteString(s[last:tag.start])
			sb.WriteString(strings.ReplaceAll(s[tag.start:tag.end], "<", "&lt;"))
			last = tag.end
			pos = tag.end
		}
	}
	if !found {
		return s, false
	}
	if last == 0 {
		return s, true
	}
	sb.WriteString(s[last:])
	return sb.String(), true
}

func sanitizeDeclarativeFormattedDocGo(doc *DeclarativeFormattedDoc) (*DeclarativeFormattedDoc, bool) {
	if doc == nil {
		return nil, false
	}
	doc.Title = SanitizeScrapedMeta(doc.Title)
	doc.Description = SanitizeScrapedMeta(doc.Description)
	doc.Author = SanitizeScrapedMeta(doc.Author)
	doc.PublishedTime = SanitizeScrapedMeta(doc.PublishedTime)
	doc.Markdown = escapeDangerousRawHTMLOutsideFencesDeclGo(doc.Markdown)
	if len(doc.Links) > 0 {
		filtered := make([]string, 0, len(doc.Links))
		seen := make(map[string]bool, len(doc.Links))
		for _, l := range doc.Links {
			clean := strings.TrimSpace(l)
			if isSafePublicHTTPSFeedURL(clean) && !seen[clean] {
				seen[clean] = true
				filtered = append(filtered, clean)
			}
		}
		if len(filtered) > 0 {
			doc.Links = filtered
		} else {
			doc.Links = nil
		}
	}
	return doc, strings.TrimSpace(doc.Markdown) != ""
}

func isLikelyHTMLSoft404(s string) bool {
	trimmed := strings.TrimLeft(s, " \t\r\n")
	if trimmed == "" {
		return true
	}
	prefix := trimmed
	if len(prefix) > 64 {
		prefix = prefix[:64]
	}
	lower := strings.ToLower(prefix)
	return strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html")
}

func findLinearElementInnerGo(src, tagLower string, start int) (string, int, bool) {
	n := len(src)
	tLen := len(tagLower)
	pos := start
	for pos < n {
		rel := strings.IndexByte(src[pos:], '<')
		if rel < 0 {
			return "", -1, false
		}
		lt := pos + rel
		if lt+1+tLen >= n {
			return "", -1, false
		}
		match := true
		for k := 0; k < tLen; k++ {
			c := src[lt+1+k]
			if c >= 'A' && c <= 'Z' {
				c += 32
			}
			if c != tagLower[k] {
				match = false
				break
			}
		}
		after := lt + 1 + tLen
		if !match || (src[after] != '>' && src[after] != '/' && src[after] != ' ' && src[after] != '\t' && src[after] != '\n' && src[after] != '\r') {
			pos = lt + 1
			continue
		}
		gtRel := strings.IndexByte(src[after:], '>')
		if gtRel < 0 {
			return "", -1, false
		}
		openEnd := after + gtRel + 1
		if src[openEnd-2] == '/' {
			return "", openEnd, true
		}
		// Find close `</tagLower`
		cPos := openEnd
		for cPos < n {
			cRel := strings.Index(src[cPos:], "</")
			if cRel < 0 {
				return "", -1, false
			}
			cLt := cPos + cRel
			if cLt+2+tLen >= n {
				return "", -1, false
			}
			cMatch := true
			for k := 0; k < tLen; k++ {
				c := src[cLt+2+k]
				if c >= 'A' && c <= 'Z' {
					c += 32
				}
				if c != tagLower[k] {
					cMatch = false
					break
				}
			}
			endName := cLt + 2 + tLen
			for endName < n && (src[endName] == ' ' || src[endName] == '\t' || src[endName] == '\r' || src[endName] == '\n') {
				endName++
			}
			if cMatch && endName < n && src[endName] == '>' {
				return src[openEnd:cLt], endName + 1, true
			}
			cPos = cLt + 2
		}
		return "", -1, false
	}
	return "", -1, false
}

func findAllLinearElementInnersGo(src, tagName string, maxItems int) []string {
	tagLower := strings.ToLower(tagName)
	var out []string
	pos := 0
	for pos < len(src) && len(out) < maxItems {
		inner, nextPos, ok := findLinearElementInnerGo(src, tagLower, pos)
		if !ok {
			break
		}
		out = append(out, inner)
		pos = nextPos
	}
	return out
}

func hasUnsafeFeedURLCharsGo(u string) bool {
	for i := 0; i < len(u); i++ {
		c := u[i]
		if c <= 0x20 || c == 0x7f || c == '(' || c == ')' || c == '[' || c == ']' || c == '<' || c == '>' || c == '"' || c == '\'' || c == '`' || c == '\\' {
			return true
		}
		if c >= 0x80 {
			for _, r := range u[i:] {
				if isIgnorableURIRuneGo(r) {
					return true
				}
			}
			break
		}
	}
	return false
}

func isSafePublicHTTPSFeedURL(raw string) bool {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "https://") || len(s) > 2048 {
		return false
	}
	if hasUnsafeFeedURLCharsGo(s) {
		return false
	}
	checkParsed := func(target string) bool {
		u, err := url.Parse(target)
		if err != nil || u.Scheme != "https" || u.User != nil {
			return false
		}
		if port := u.Port(); port != "" && port != "443" {
			return false
		}
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		if !isSafePublicHostnameGo(host) {
			return false
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
			return politeness.IsPublicIP(ip)
		}
		return true
	}
	if !checkParsed(s) {
		return false
	}
	if strings.IndexByte(s, '&') >= 0 {
		decoded := decodeURIEntitiesLinearGo(s)
		if decoded != s {
			if !strings.HasPrefix(decoded, "https://") || len(decoded) > 2048 || hasUnsafeFeedURLCharsGo(decoded) {
				return false
			}
			if !checkParsed(decoded) {
				return false
			}
		}
	}
	return true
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

func extractXMLTagTextGo(xmlSrc, tagName string) string {
	inner, _, ok := findLinearElementInnerGo(xmlSrc, strings.ToLower(tagName), 0)
	if !ok {
		return ""
	}
	trimmed := strings.TrimSpace(inner)
	if strings.HasPrefix(trimmed, "<![CDATA[") && strings.HasSuffix(trimmed, "]]>") {
		trimmed = strings.TrimSpace(trimmed[9 : len(trimmed)-3])
	}
	return stripTagsInlineLinear(trimmed)
}

func formatXMLTwinGo(rawXML string, xmlSpec *DeclarativeXMLSpec, params map[string]string) (*DeclarativeFormattedDoc, bool) {
	clean := stripInvisibleAndNUL(rawXML)
	if strings.TrimSpace(clean) == "" {
		return nil, false
	}
	if len(xmlSpec.RequireAnyTags) > 0 {
		head := clean
		if len(head) > 65536 {
			head = head[:65536]
		}
		headLow := strings.ToLower(head)
		anyHit := false
		for _, t := range xmlSpec.RequireAnyTags {
			if strings.Contains(headLow, "<"+strings.ToLower(t)) {
				anyHit = true
				break
			}
		}
		if !anyHit {
			return nil, false
		}
	}

	if xmlSpec.Mode == "jats_article" {
		title := SanitizeScrapedMeta(extractXMLTagTextGo(clean, "article-title"))
		if title == "" {
			return nil, false
		}
		abs := SanitizeScrapedMeta(extractXMLTagTextGo(clean, "abstract"))
		bodyInner, _, _ := findLinearElementInnerGo(clean, "body", 0)
		var bodyBlocks []string
		for _, sec := range findAllLinearElementInnersGo(bodyInner, "sec", 60) {
			secTitle := SanitizeScrapedMeta(extractXMLTagTextGo(sec, "title"))
			var paras []string
			for _, p := range findAllLinearElementInnersGo(sec, "p", 100) {
				pt := escapeDeclMarkdownBlock(SanitizeScrapedMeta(stripTagsInlineLinear(p)))
				if pt != "" {
					paras = append(paras, pt)
				}
			}
			if len(paras) > 0 && len(bodyBlocks) < 30 {
				if secTitle != "" {
					bodyBlocks = append(bodyBlocks, "## "+escapeDeclMarkdownBrackets(secTitle)+"\n\n"+strings.Join(paras, "\n\n"))
				} else {
					bodyBlocks = append(bodyBlocks, strings.Join(paras, "\n\n"))
				}
			}
		}
		sections := []string{"# " + escapeDeclMarkdownBrackets(title)}
		if pmcid := sanitizeDeclInlineCodeVal(params["pmcid"]); pmcid != "" {
			sections = append(sections, "- **PMCID**: `"+pmcid+"`")
		}
		if abs != "" {
			sections = append(sections, "## Abstract\n\n"+escapeDeclMarkdownBlock(abs))
		}
		sections = append(sections, bodyBlocks...)
		return &DeclarativeFormattedDoc{
			Title:    SanitizeScrapedMetadataField(title, 512),
			Markdown: strings.Join(sections, "\n\n"),
		}, true
	}

	itemTag := xmlSpec.ItemTag
	if itemTag == "" {
		itemTag = "item"
	}
	blocks := findAllLinearElementInnersGo(clean, itemTag, 500)
	topVars := make(map[string]string, len(params)+4)
	for k, v := range params {
		topVars[k] = v
	}
	topVars["itemCount"] = strconv.Itoa(len(blocks))

	if xmlSpec.ChannelTitleFallbackParam != "" {
		head := clean
		if len(head) > 4000 {
			head = head[:4000]
		}
		if idx := indexFoldASCIIExtract(head, "<"+asciiLowerExtractString(itemTag)); idx >= 0 {
			head = head[:idx]
		}
		ct := extractXMLTagTextGo(head, "title")
		if ct == "" {
			ct = params[xmlSpec.ChannelTitleFallbackParam]
		}
		topVars["channelTitle"] = ct
	}
	if len(xmlSpec.FirstItemVars) > 0 && len(blocks) > 0 {
		for _, vn := range sortedMapKeys(xmlSpec.FirstItemVars) {
			tList := xmlSpec.FirstItemVars[vn]
			got := ""
			for _, tg := range tList {
				got = extractXMLTagTextGo(blocks[0], tg)
				if got != "" {
					break
				}
			}
			if got == "" {
				got = params["host"]
			}
			topVars[vn] = got
		}
	}

	tpl := xmlSpec.TitleTemplate
	if tpl == "" {
		tpl = "{host} ({itemCount})"
	}
	title := SanitizeScrapedMeta(strings.TrimSpace(expandTemplate(tpl, func(k string) string { return topVars[k] })))
	if title == "" {
		return nil, false
	}
	if len(blocks) == 0 {
		if xmlSpec.EmptyText == "" {
			return nil, false
		}
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: SanitizeScrapedMarkdown("# " + escapeDeclMarkdownBrackets(title) + "\n\n" + xmlSpec.EmptyText),
		}, true
	}

	limit := xmlSpec.Limit
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	if limit > len(blocks) {
		limit = len(blocks)
	}
	xmlItemVarKeys := sortedMapKeys(xmlSpec.ItemVars)
	var rows [][]string
	var links []string
	for _, b := range blocks[:limit] {
		rowVars := make(map[string]string, len(topVars)+len(xmlSpec.ItemVars))
		for k, v := range topVars {
			rowVars[k] = v
		}
		for _, ivName := range xmlItemVarKeys {
			ivSpec := xmlSpec.ItemVars[ivName]
			val := ""
			for _, tg := range ivSpec.Tags {
				val = extractXMLTagTextGo(b, tg)
				if val != "" {
					break
				}
			}
			if val != "" && ivSpec.SplitColonPart != nil {
				if cIdx := strings.IndexByte(val, ':'); cIdx > 0 {
					if *ivSpec.SplitColonPart == 0 {
						val = strings.TrimSpace(val[:cIdx])
					} else {
						val = strings.TrimSpace(val[cIdx+1:])
					}
				} else if *ivSpec.SplitColonPart == 0 {
					val = ivSpec.Default
				}
			}
			if ivSpec.SliceMax > 0 && val != "" {
				val = sliceRunesMax(val, ivSpec.SliceMax)
			}
			if val == "" {
				val = ivSpec.Default
			}
			rowVars[ivName] = val
		}
		if xmlSpec.RequireItemVar != "" && strings.TrimSpace(rowVars[xmlSpec.RequireItemVar]) == "" {
			continue
		}
		if xmlSpec.CollectLinkVar != "" {
			lv := strings.TrimSpace(rowVars[xmlSpec.CollectLinkVar])
			if isSafePublicHTTPSFeedURL(lv) {
				links = append(links, lv)
			}
		}
		row := make([]string, len(xmlSpec.Columns))
		for cIdx, c := range xmlSpec.Columns {
			cell := ""
			if strings.HasPrefix(c.Template, "[{") && strings.HasSuffix(c.Template, "})") {
				mid := strings.Index(c.Template, "}]({")
				if mid > 2 && strings.Index(c.Template[mid+4:], "}") == len(c.Template)-(mid+4)-2 {
					labelVar := c.Template[2:mid]
					urlVar := c.Template[mid+4 : len(c.Template)-2]
					lTxt := escapeDeclMarkdownBrackets(strings.TrimSpace(rowVars[labelVar]))
					uTxt := strings.TrimSpace(rowVars[urlVar])
					if isSafePublicHTTPSFeedURL(uTxt) {
						cell = "[" + lTxt + "](" + sanitizeDeclLinkURLVal(uTxt) + ")"
					} else {
						cell = lTxt
					}
				} else {
					cell = strings.TrimSpace(expandSafeMarkdownTemplate(c.Template, func(k string) string { return rowVars[k] }, nil))
				}
			} else {
				cell = strings.TrimSpace(expandSafeMarkdownTemplate(c.Template, func(k string) string { return rowVars[k] }, nil))
			}
			if cell == "" {
				cell = "-"
			}
			row[cIdx] = cell
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, false
	}
	headers := make([]string, len(xmlSpec.Columns))
	for i, c := range xmlSpec.Columns {
		headers[i] = c.Header
	}
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: SanitizeScrapedMarkdown("# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable(headers, rows)),
		Links:    links,
	}, true
}

func extractInertiaDataPageBytesGo(rawHTML string) ([]byte, bool) {
	idx := strings.Index(rawHTML, "data-page=")
	if idx < 0 {
		return nil, false
	}
	rest := rawHTML[idx+len("data-page="):]
	if len(rest) < 2 || (rest[0] != '"' && rest[0] != '\'') {
		return nil, false
	}
	q := rest[0]
	end := strings.IndexByte(rest[1:], q)
	if end < 0 {
		return nil, false
	}
	unesc := html.UnescapeString(rest[1 : 1+end])
	return []byte(unesc), true
}

func (m *DeclarativeTwinMatch) formatTextTwin(rawBody string) (*DeclarativeFormattedDoc, bool) {
	return m.formatTextTwinWithExt(rawBody, m.route.Extract)
}

func (m *DeclarativeTwinMatch) formatTextTwinWithExt(rawBody string, ext DeclarativeExtractSpec) (*DeclarativeFormattedDoc, bool) {
	if ext.IcimsPortal {
		// DSL v2 batch 39: jobs/icims twin routes share one pure-data dslV2 spec.
		return FormatAdapterDSLV2Twin("icims", rawBody, m.origURL)
	}
	if ext.XML != nil {
		return formatXMLTwinGo(rawBody, ext.XML, m.params)
	}
	if IsWave2cMoneyTextMode(ext.TextMode) {
		return FormatWave2cMoneyTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave2cHealthTransportTextMode(ext.TextMode) {
		return FormatWave2cHealthTransportTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave2cScienceTextMode(ext.TextMode) {
		return FormatWave2cScienceTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave2dRetailTextMode(ext.TextMode) {
		return FormatWave2dRetailTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave2dMediaVideoTextMode(ext.TextMode) {
		return FormatWave2dMediaVideoTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave2dDevTextMode(ext.TextMode) {
		return FormatWave2dDevTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave2dLocalTextMode(ext.TextMode) {
		return FormatWave2dLocalTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave2dSportsMiscTextMode(ext.TextMode) {
		return FormatWave2dSportsMiscTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave3GovTextMode(ext.TextMode) {
		return FormatWave3GovTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave3TradeTextMode(ext.TextMode) {
		return FormatWave3TradeTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave3RegulatorsHealthTextMode(ext.TextMode) {
		return FormatWave3RegulatorsHealthTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave3ScholarlyTextMode(ext.TextMode) {
		return FormatWave3ScholarlyTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if isWave3SecurityIntelTextMode(ext.TextMode) {
		return formatWave3SecurityIntelText(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave3DevInfraTextMode(ext.TextMode) {
		return FormatWave3DevInfraTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave3GTINIdentityTextMode(ext.TextMode) {
		return FormatWave3GTINIdentityTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave3MediaLyricsTextMode(ext.TextMode) {
		return FormatWave3MediaLyricsTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if IsWave3FinanceTextMode(ext.TextMode) {
		return FormatWave3FinanceTextDoc(ext.TextMode, rawBody, m.params, m.origURL)
	}
	if ext.JSONSource == "inertia_data_page" {
		jsonBytes, ok := extractInertiaDataPageBytesGo(rawBody)
		if !ok {
			return nil, false
		}
		return m.formatJSONBytesTwin(jsonBytes, ext)
	}
	if ext.TextMode == "html_document" {
		// DSL v2 batch 37: migrated to pure-data `source.html.cleanPreset: "html_document"`; legacy mode name kept for packs.
		return formatDSLV2TwinRouteGo(dsl.Spec{
			Source: dsl.SourceSpec{
				Kind: "html",
				HTML: &dsl.HTMLSourceSpec{CleanPreset: "html_document"},
			},
			Emit: dsl.EmitSpec{TitleFallbackTemplate: ext.TitleTemplate},
		}, rawBody, m.origURL, m.params)
	}
	if isLikelyHTMLSoft404(rawBody) {
		return nil, false
	}
	fallbackTitle := strings.TrimSpace(expandTemplate(ext.TitleTemplate, func(k string) string { return m.params[k] }))
	safeHeadingTitle := escapeDeclMarkdownBrackets(SanitizeScrapedMeta(fallbackTitle))
	cleanRaw := stripInvisibleAndNUL(rawBody)

	switch ext.TextMode {
	case "kml_placemarks":
		// DSL v2 batch 37: migrated to pure-data `source.xml.mode: tree` (`ancestorFields`) on `google-my-maps-kml`.
		return formatAdapterDSLV2XMLRouteParams("google-my-maps-kml", []byte(rawBody), m.origURL, m.params)
	case "yaml_frontmatter_card":
		card := formatDeclarativeYAMLFrontmatterCard(cleanRaw, fallbackTitle)
		return card, card != nil && strings.TrimSpace(card.Markdown) != ""
	case "code_or_markdown_by_path":
		filePath := m.params[ext.PathParam]
		lang, isMd := detectDeclarativeFenceLang(filePath)
		if isMd {
			card := formatDeclarativeYAMLFrontmatterCard(cleanRaw, fallbackTitle)
			return card, card != nil && strings.TrimSpace(card.Markdown) != ""
		}
		return &DeclarativeFormattedDoc{
			Title:    fallbackTitle,
			Markdown: fmt.Sprintf("# %s\n\n%s", safeHeadingTitle, safeDeclarativeFence(cleanRaw, lang)),
		}, true
	default:
		trimmed := strings.TrimSpace(SanitizeScrapedMarkdown(cleanRaw))
		if trimmed == "" {
			return nil, false
		}
		md := trimmed
		if safeHeadingTitle != "" && !strings.HasPrefix(trimmed, "# ") {
			md = "# " + safeHeadingTitle + "\n\n" + trimmed
		}
		return &DeclarativeFormattedDoc{
			Title:    fallbackTitle,
			Markdown: md,
		}, true
	}
}

// externalCommerceFormatter formats one commerceMode twin body. fetchURL is the resolved twin fetch URL (empty when
// the caller has none, e.g. FormatJSONWithExtractSpec); catalog formatters read their page / limit query from it.
type externalCommerceFormatter func(rawBytes []byte, origURL, fetchURL string) (*DeclarativeFormattedDoc, bool)

var (
	externalCommerceModesMu sync.RWMutex
	externalCommerceModes   = make(map[string]externalCommerceFormatter)
)

// RegisterExternalCommerceMode registers the formatter for a declarative commerceMode twin. internal/catalog
// registers every commerce mode (it imports this package, so it cannot be called directly without an import cycle).
// internal/catalog is the single canonical implementation: the Go node, the self-hosted Go hub and the Cloudflare
// Worker (through the WASM manifest_format_twin op) all reach the same registered function.
func RegisterExternalCommerceMode(mode string, fn func(rawBytes []byte, origURL, fetchURL string) (*DeclarativeFormattedDoc, bool)) {
	if mode == "" || fn == nil {
		return
	}
	externalCommerceModesMu.Lock()
	externalCommerceModes[mode] = fn
	externalCommerceModesMu.Unlock()
}

func getExternalCommerceMode(mode string) externalCommerceFormatter {
	externalCommerceModesMu.RLock()
	fn := externalCommerceModes[mode]
	externalCommerceModesMu.RUnlock()
	return fn
}

// formatCommerceTwinGo dispatches a commerceMode twin to its registered internal/catalog formatter. There is no Go
// fallback: a binary that does not link internal/catalog cannot format commerce twins (every shipped binary and the
// WASM module link it).
func formatCommerceTwinGo(rawBytes []byte, mode, origURL string, fetchURL ...string) (*DeclarativeFormattedDoc, bool) {
	fn := getExternalCommerceMode(mode)
	if fn == nil {
		return nil, false
	}
	twinURL := ""
	if len(fetchURL) > 0 {
		twinURL = fetchURL[0]
	}
	return fn(rawBytes, origURL, twinURL)
}

func (m *DeclarativeTwinMatch) formatJSONTwin(rawBody string, ext DeclarativeExtractSpec) (*DeclarativeFormattedDoc, bool) {
	if ext.JSONSource == "inertia_data_page" {
		jb, ok := extractInertiaDataPageBytesGo(rawBody)
		if !ok {
			return nil, false
		}
		return m.formatJSONBytesTwin(jb, ext)
	}
	return m.formatJSONBytesTwin([]byte(rawBody), ext)
}

func (m *DeclarativeTwinMatch) formatJSONBytesTwin(rawBytes []byte, ext DeclarativeExtractSpec) (*DeclarativeFormattedDoc, bool) {
	if ext.CommerceMode != "" {
		return formatCommerceTwinGo(rawBytes, ext.CommerceMode, m.origURL, m.FetchURL)
	}
	if ext.JSONMode == "nuget_registration" {
		// DSL v2 batch 37: migrated to pure-data dslV2 (`collections.stopWhere`) on `nuget-gallery`.
		return formatAdapterDSLV2CompanionJSONParams("nuget-gallery", rawBytes, m.origURL, m.params)
	}
	if ext.JSONMode == "paylocity_feed" {
		// Migrated to the ukg-paylocity-dover adapter's dslV2 feed route (PRIMITIVES-RFC P15).
		return formatAdapterDSLV2CompanionJSONParams("ukg-paylocity-dover", rawBytes, m.origURL, m.params)
	}
	if ext.JSONMode != "" && isWave2aOr2bJSONMode(ext.JSONMode) {
		return formatWave2aJSONMode(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave2cLawJSONMode(ext.JSONMode) {
		if len(rawBytes) == 0 || len(rawBytes) > wave2cLawMaxJSONBytes {
			return nil, false
		}
		return wave2cLawFormatSharedSpecDSL(ext.JSONMode, rawBytes, m.origURL)
	}
	if IsWave2cMoneyJSONMode(ext.JSONMode) {
		doc, okMoney := FormatWave2cMoneyJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
		if !okMoney || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
			return nil, false
		}
		return doc, true
	}
	if IsWave2cEconJSONMode(ext.JSONMode) {
		return wave2cEconFormatJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave2cHealthTransportJSONMode(ext.JSONMode) {
		return FormatWave2cHealthTransportJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave2cScienceJSONMode(ext.JSONMode) {
		return FormatWave2cScienceJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave2cIpArchivesJSONMode(ext.JSONMode) {
		return FormatWave2cIpArchivesJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave2dRetailJSONMode(ext.JSONMode) {
		return FormatWave2dRetailJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave2dMediaVideoJSONMode(ext.JSONMode) {
		return FormatWave2dMediaVideoJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave2dJobsJSONMode(ext.JSONMode) {
		return FormatWave2dJobsJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave2dDevJSONMode(ext.JSONMode) {
		return FormatWave2dDevJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave2dLocalJSONMode(ext.JSONMode) {
		return FormatWave2dLocalJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave2dSportsMiscJSONMode(ext.JSONMode) {
		return FormatWave2dSportsMiscJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsRound2JSONMode(ext.JSONMode) {
		return FormatRound2JSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsBoschEbikeErrorCodeJSONMode(ext.JSONMode) {
		return FormatBoschEbikeErrorCodeJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave2UpgradedJSONMode(ext.JSONMode) {
		return FormatWave2UpgradedJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3GovJSONMode(ext.JSONMode) {
		return FormatWave3GovJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3EduJSONMode(ext.JSONMode) {
		return FormatWave3EduJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3JobsPublicJSONMode(ext.JSONMode) {
		return FormatWave3JobsPublicJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3CommunityJSONMode(ext.JSONMode) {
		return FormatWave3CommunityJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3StoreAddonsJSONMode(ext.JSONMode) {
		return FormatWave3StoreAddonsJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3TradeJSONMode(ext.JSONMode) {
		return FormatWave3TradeJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3RegulatorsJSONMode(ext.JSONMode) {
		return FormatWave3RegulatorsJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3RegulatorsHealthJSONMode(ext.JSONMode) {
		return FormatWave3RegulatorsHealthJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3ScholarlyJSONMode(ext.JSONMode) {
		return FormatWave3ScholarlyJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if isWave3SecurityIntelJSONMode(ext.JSONMode) {
		return formatWave3SecurityIntelJSON(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3DevInfraJSONMode(ext.JSONMode) {
		return FormatWave3DevInfraJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3CyclingComponentsJSONMode(ext.JSONMode) {
		return FormatWave3CyclingComponentsJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3GTINIdentityJSONMode(ext.JSONMode) {
		return FormatWave3GTINIdentityJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3MediaLyricsJSONMode(ext.JSONMode) {
		return FormatWave3MediaLyricsJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3FinanceJSONMode(ext.JSONMode) {
		return FormatWave3FinanceJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	if IsWave3SocialCreatorJSONMode(ext.JSONMode) {
		return FormatWave3SocialCreatorJSONDoc(ext.JSONMode, rawBytes, m.params, m.origURL)
	}
	var rootObj map[string]any
	var selectiveCache *selectiveJSONCache
	unwrappedArray := false
	usedFindInArray := false

	if selRoot, selCache, selOK := decodeJSONSelectiveForSpec(rawBytes, ext); selOK {
		rootObj = selRoot
		selectiveCache = selCache
	} else {
		parsed, ok := decodeJSONWithNumbers(rawBytes)
		if !ok || parsed == nil {
			return nil, false
		}
		rootVal := parsed
		if ext.WrapRootArrayAs != "" {
			if arr, isArr := rootVal.([]any); isArr {
				rootVal = map[string]any{ext.WrapRootArrayAs: arr}
			}
		}
		if ext.UnwrapFirstArrayElement {
			if arr, isArr := rootVal.([]any); isArr {
				if len(arr) == 0 {
					return nil, false
				}
				rootVal = arr[0]
				unwrappedArray = true
			}
		}
		var isObj bool
		rootObj, isObj = rootVal.(map[string]any)
		if !isObj {
			return nil, false
		}
		if ext.RootPath != "" {
			sub, subOK := getByDotPath(rootObj, ext.RootPath).(map[string]any)
			if !subOK || sub == nil {
				return nil, false
			}
			rootObj = sub
		}
	}
	if ext.RejectIfFieldTruthy != "" && isJSONTruthy(getByDotPath(rootObj, ext.RejectIfFieldTruthy)) {
		return nil, false
	}
	if ext.RequireFieldEquals != nil {
		if jsonScalarToString(getByDotPath(rootObj, ext.RequireFieldEquals.Path)) != ext.RequireFieldEquals.Value {
			return nil, false
		}
	}
	if ext.RequireArrayItemField != nil {
		arr, isArr := getByDotPath(rootObj, ext.RequireArrayItemField.ArrayPath).([]any)
		if !isArr {
			return nil, false
		}
		if len(arr) > 0 {
			firstObj, okO := arr[0].(map[string]any)
			if !okO || !isJSONTruthy(getByDotPath(firstObj, ext.RequireArrayItemField.Field)) {
				return nil, false
			}
		}
	}

	if ext.FindInArray != nil {
		fia := ext.FindInArray
		arr, isArr := getByDotPath(rootObj, fia.ArrayPath).([]any)
		if !isArr {
			return nil, false
		}
		want := expandTemplate(fia.MatchTemplate, func(k string) string { return m.params[k] })
		if want == "" {
			if ext.FallbackExtract != nil {
				return m.formatJSONBytesTwin(rawBytes, *ext.FallbackExtract)
			}
			return nil, false
		}
		wantEnds := ""
		if fia.EndsWithTemplate != "" {
			wantEnds = expandTemplate(fia.EndsWithTemplate, func(k string) string { return m.params[k] })
		}
		mFields := fia.MatchFields
		if len(mFields) == 0 && fia.MatchField != "" {
			mFields = []string{fia.MatchField}
		}
		var matched map[string]any
		for _, item := range arr {
			obj, okObj := item.(map[string]any)
			if !okObj {
				continue
			}
			hit := false
			for _, mf := range mFields {
				got := jsonScalarToString(getByDotPath(obj, mf))
				if got != "" && ((fia.IgnoreCase && strings.EqualFold(got, want)) || (!fia.IgnoreCase && got == want)) {
					hit = true
					break
				}
			}
			if !hit && fia.EndsWithField != "" && wantEnds != "" {
				gotEnd := jsonScalarToString(getByDotPath(obj, fia.EndsWithField))
				if strings.HasSuffix(gotEnd, wantEnds) {
					hit = true
				}
			}
			if hit {
				matched = obj
				break
			}
		}
		if matched == nil {
			if ext.FallbackExtract != nil {
				return m.formatJSONBytesTwin(rawBytes, *ext.FallbackExtract)
			}
			return nil, false
		}
		rootObj = matched
		usedFindInArray = true
	}

	for _, reqField := range ext.RequireFields {
		v := getByDotPath(rootObj, reqField)
		switch tv := v.(type) {
		case string:
			if tv == "" {
				return nil, false
			}
		case json.Number, float64:
		default:
			return nil, false
		}
	}
	if len(ext.RequireAnyFields) > 0 {
		anyOK := false
		for _, f := range ext.RequireAnyFields {
			v := getByDotPath(rootObj, f)
			if arr, isA := v.([]any); isA {
				if len(arr) > 0 {
					anyOK = true
					break
				}
			} else if isJSONTruthy(v) {
				anyOK = true
				break
			}
		}
		if !anyOK {
			return nil, false
		}
	}

	resolved := make(map[string]string, len(ext.Vars))
	resolvedComposed := make(map[string]bool, len(ext.Vars))
	resolvedPlainText := make(map[string]bool, len(ext.Vars))
	visiting := make(map[string]bool)

	var lookup func(string) string
	var isTopComposed func(string) bool
	var isTopPlainText func(string) bool
	var evalVar func(DeclarativeVarSpec, map[string]any, bool, func(string) string, func(string) bool, func(string) bool) (string, bool, bool)

	isTopComposed = func(name string) bool {
		return resolvedComposed[name]
	}

	isTopPlainText = func(name string) bool {
		return resolvedPlainText[name]
	}

	lookup = func(name string) string {
		if val, done := resolved[name]; done {
			return val
		}
		if spec, exists := ext.Vars[name]; exists {
			if visiting[name] {
				return ""
			}
			visiting[name] = true
			v, comp, isPlain := evalVar(spec, rootObj, true, lookup, isTopComposed, isTopPlainText)
			delete(visiting, name)
			resolved[name] = v
			if comp {
				resolvedComposed[name] = true
			}
			if isPlain {
				resolvedPlainText[name] = true
			}
			return v
		}
		return m.params[name]
	}

	orderedKeysFor := func(relPath string) []string {
		if selectiveCache != nil {
			if cached, hasCached := selectiveCache.orderedKeys[relPath]; hasCached {
				return cached
			}
		}
		if !usedFindInArray && ext.WrapRootArrayAs == "" {
			var fullSegs []string
			if unwrappedArray {
				fullSegs = append(fullSegs, "0")
			}
			if ext.RootPath != "" {
				fullSegs = append(fullSegs, strings.Split(ext.RootPath, ".")...)
			}
			if relPath != "" {
				fullSegs = append(fullSegs, strings.Split(relPath, ".")...)
			}
			if keys := extractOrderedObjectKeys(rawBytes, fullSegs); len(keys) > 0 {
				return keys
			}
		}
		obj, okObj := getByDotPath(rootObj, relPath).(map[string]any)
		if !okObj {
			return nil
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return keys
	}

	evalVar = func(spec DeclarativeVarSpec, activeObj map[string]any, isRootObj bool, varLookup func(string) string, isComposedParent func(string) bool, isPlainTextParent func(string) bool) (string, bool, bool) {
		var val string
		composed := false
		plainText := spec.Format == "plain_text"
		if spec.Template != "" {
			allPresent := true
			for _, w := range spec.WhenVars {
				if varLookup(w) == "" {
					allPresent = false
					break
				}
			}
			anyPresent := len(spec.WhenAnyVars) == 0
			for _, w := range spec.WhenAnyVars {
				if varLookup(w) != "" {
					anyPresent = true
					break
				}
			}
			if allPresent && anyPresent {
				if strings.Contains(spec.Template, "`") || strings.Contains(spec.Template, "](") {
					val = expandSafeMarkdownTemplate(spec.Template, varLookup, isComposedParent)
					composed = true
				} else {
					val = expandTemplate(spec.Template, varLookup)
					if strings.HasPrefix(spec.Template, "{") && strings.HasSuffix(spec.Template, "}") && strings.Count(spec.Template, "{") == 1 {
						innerK := spec.Template[1 : len(spec.Template)-1]
						if isComposedParent != nil && isComposedParent(innerK) {
							composed = true
						}
						if isPlainTextParent != nil && isPlainTextParent(innerK) {
							plainText = true
						}
					}
				}
			} else if spec.FallbackVar != "" {
				val = varLookup(spec.FallbackVar)
				if isComposedParent != nil && isComposedParent(spec.FallbackVar) {
					composed = true
				}
				if isPlainTextParent != nil && isPlainTextParent(spec.FallbackVar) {
					plainText = true
				}
			}
		} else if spec.Format == "bool_map" {
			truthy := false
			for _, p := range spec.Paths {
				raw := getByDotPath(activeObj, p)
				if s, isS := raw.(string); isS && strings.HasSuffix(p, "exports") {
					if strings.Contains(s, "types") {
						truthy = true
						break
					}
				} else if isJSONTruthy(raw) {
					truthy = true
					break
				}
			}
			if truthy {
				val = spec.TrueValue
			} else {
				val = spec.FalseValue
			}
		} else if spec.Format == "pubchem_toc" && spec.TocHeading != "" {
			val = lookupPubchemTocFieldGo(activeObj, spec.TocHeading, 0)
		} else if spec.NestedSubValues != nil {
			nsv := spec.NestedSubValues
			if outer, isA := getByDotPath(activeObj, nsv.ArrayPath).([]any); isA {
				excl := make(map[string]bool, len(nsv.ExcludeValues))
				for _, ev := range nsv.ExcludeValues {
					excl[ev] = true
				}
				seenV := make(map[string]bool)
				var collected []string
				maxLim := nsv.Limit
				if maxLim <= 0 {
					maxLim = 30
				}
				for i, w := range outer {
					if i >= 100 || len(collected) >= maxLim {
						break
					}
					wo, okW := w.(map[string]any)
					if !okW {
						continue
					}
					inner, isI := getByDotPath(wo, nsv.SubArrayField).([]any)
					if !isI {
						continue
					}
					for j, d := range inner {
						if j >= 50 || len(collected) >= maxLim {
							break
						}
						do, okD := d.(map[string]any)
						if !okD {
							continue
						}
						sv := strings.TrimSpace(jsonScalarToString(getByDotPath(do, nsv.ValueField)))
						if sv != "" && !excl[sv] && !seenV[sv] {
							seenV[sv] = true
							collected = append(collected, sv)
						}
					}
				}
				joinSep := nsv.Join
				if joinSep == "" {
					joinSep = ", "
				}
				val = strings.Join(collected, joinSep)
			}
		} else if spec.FindInArrayLang != nil {
			fl := spec.FindInArrayLang
			if arr, isA := getByDotPath(activeObj, fl.ArrayPath).([]any); isA {
				var fallback string
				for _, el := range arr {
					eo, okE := el.(map[string]any)
					if !okE {
						continue
					}
					vv := jsonScalarToString(eo[fl.ValueField])
					if vv != "" && fallback == "" {
						fallback = vv
					}
					if jsonScalarToString(eo[fl.LangField]) == fl.LangValue && vv != "" {
						val = vv
						break
					}
				}
				if val == "" {
					val = fallback
				}
			}
		} else if spec.DynamicKeyPath != nil {
			keyVal := varLookup(spec.DynamicKeyPath.KeyVar)
			if keyVal != "" {
				var entry any
				handledDyn := false
				if selectiveCache != nil && isRootObj {
					if ent, okDyn := selectiveCache.lookupDynEntry(spec.DynamicKeyPath.Base, keyVal); okDyn {
						entry = ent
						handledDyn = true
					}
				}
				if !handledDyn {
					if baseObj, okBase := getByDotPath(activeObj, spec.DynamicKeyPath.Base).(map[string]any); okBase {
						entry = baseObj[keyVal]
						handledDyn = true
					}
				}
				if handledDyn && entry != nil {
					if spec.DynamicKeyPath.SubPath != "" {
						if entryObj, okEntry := entry.(map[string]any); okEntry {
							entry = getByDotPath(entryObj, spec.DynamicKeyPath.SubPath)
						} else {
							entry = nil
						}
					}
					val = formatExtractedJSONValue(entry, spec, m.origURL)
				}
			}
		} else {
			for _, p := range spec.Paths {
				raw := getByDotPath(activeObj, p)
				if raw == nil {
					continue
				}
				if spec.FirstNonMatchingKey != "" {
					keys := orderedKeysFor(p)
					for _, k := range keys {
						if !strings.Contains(k, spec.FirstNonMatchingKey) {
							val = k
							break
						}
					}
					if val == "" && len(keys) > 0 {
						val = keys[0]
					}
					if val != "" {
						break
					}
					continue
				}
				formatted := formatExtractedJSONValue(raw, spec, m.origURL)
				if spec.ExcludeEquals != "" && formatted == spec.ExcludeEquals {
					continue
				}
				if spec.EqualsVar != "" {
					wantEq := varLookup(spec.EqualsVar)
					if wantEq == "" || formatted != wantEq {
						continue
					}
				}
				if formatted != "" {
					val = formatted
					break
				}
			}
		}

		if val == "" {
			if spec.FallbackTemplate != "" {
				val = expandTemplate(spec.FallbackTemplate, varLookup)
			} else if spec.Default != "" {
				val = spec.Default
			}
		}
		if spec.StripPrefix != "" && strings.HasPrefix(val, spec.StripPrefix) {
			val = val[len(spec.StripPrefix):]
		}
		if spec.StripSuffix != "" && strings.HasSuffix(val, spec.StripSuffix) {
			val = val[:len(val)-len(spec.StripSuffix)]
		}
		if spec.ReplaceAll != nil && val != "" {
			val = strings.ReplaceAll(val, spec.ReplaceAll.From, spec.ReplaceAll.To)
		}
		if spec.StripFrontmatter && val != "" {
			val = stripLeadingYAMLFrontmatter(val)
		}
		if spec.Format != "" &&
			spec.Format != "bool_map" && spec.Format != "int_comma" &&
			spec.Format != "usd_compact" && spec.Format != "usd_per_million_tokens" &&
			spec.Format != "date_parts" && spec.Format != "array_len" &&
			spec.Format != "array_len_comma" && spec.Format != "object_keys" &&
			spec.Format != "epoch_sec_date" && spec.Format != "epoch_ms_date" && spec.Format != "bytes_human" &&
			spec.Format != "inverted_abstract" && spec.Format != "gitlab_blob_html" &&
			spec.Format != "html_to_md" && spec.Format != "se_markdown" &&
			spec.Format != "plain_text" &&
			spec.Format != "fiscal_mmdd" && spec.Format != "pubchem_toc" {
			val = applyStringFormat(val, spec.Format)
		}
		if spec.Trim {
			val = strings.TrimSpace(val)
		}
		if spec.Upper {
			val = strings.ToUpper(val)
		}
		if spec.Lower {
			val = strings.ToLower(val)
		}
		val = stripInvisibleAndNUL(val)
		if spec.RequireHTTPS && !strings.HasPrefix(val, "https://") {
			val = ""
		}
		if spec.RequireHTTPPrefix && !strings.HasPrefix(val, "http://") && !strings.HasPrefix(val, "https://") {
			val = ""
		}
		if spec.SliceMax > 0 && val != "" {
			val = sliceRunesMax(val, spec.SliceMax)
		}
		if val != "" && (spec.ItemWrap == "`" || strings.Contains(spec.Join, "`")) {
			composed = true
		}
		return val, composed, plainText
	}

	for _, name := range sortedMapKeys(ext.Vars) {
		_ = lookup(name)
	}
	for _, reqVar := range ext.RequireVars {
		if strings.TrimSpace(lookup(reqVar)) == "" {
			return nil, false
		}
	}

	title := ""
	if ext.TitleWhenVar != "" {
		if lookup(ext.TitleWhenVar) != "" {
			title = expandTemplate(ext.TitleTemplate, lookup)
		} else {
			title = expandTemplate(ext.TitleFallbackTemplate, lookup)
		}
	} else {
		title = expandTemplate(ext.TitleTemplate, lookup)
		if strings.TrimSpace(title) == "" && ext.TitleFallbackTemplate != "" {
			title = expandTemplate(ext.TitleFallbackTemplate, lookup)
		}
	}
	title = SanitizeScrapedMeta(title)
	if title == "" {
		return nil, false
	}

	if ext.CodeByPath != nil {
		plain := lookup(ext.CodeByPath.SourceVar)
		if strings.TrimSpace(plain) == "" {
			return nil, false
		}
		fp := m.params[ext.CodeByPath.PathParam]
		lang, isMd := detectDeclarativeFenceLang(fp)
		if isMd && ext.CodeByPath.RawIfMarkdown {
			return &DeclarativeFormattedDoc{Title: title, Markdown: strings.TrimSpace(plain)}, true
		}
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: fmt.Sprintf("# %s\n\n%s", escapeDeclMarkdownBrackets(title), safeDeclarativeFence(plain, lang)),
		}, true
	}

	var links []string
	seenLinks := make(map[string]bool)
	pushLink := func(uStr string) {
		clean := strings.TrimSpace(uStr)
		if strings.HasPrefix(clean, "https://") && !strings.ContainsAny(clean, " \t\r\n<>") && !seenLinks[clean] && len(links) < 2000 {
			seenLinks[clean] = true
			links = append(links, clean)
		}
	}

	var metaParts []string
	for _, ml := range ext.MetaLine {
		if ml.WhenVar != "" && lookup(ml.WhenVar) == "" {
			continue
		}
		if ml.UnlessVar != "" && lookup(ml.UnlessVar) != "" {
			continue
		}
		rendered := strings.TrimSpace(expandSafeMarkdownTemplate(ml.Template, lookup, isTopComposed))
		if rendered != "" {
			if ml.Label != "" {
				metaParts = append(metaParts, fmt.Sprintf("**%s**: %s", ml.Label, rendered))
			} else {
				metaParts = append(metaParts, rendered)
			}
		}
	}

	var bulletLines []string
	for _, b := range ext.Bullets {
		if b.WhenVar != "" && lookup(b.WhenVar) == "" {
			continue
		}
		if b.UnlessVar != "" && lookup(b.UnlessVar) != "" {
			continue
		}
		rendered := strings.TrimSpace(expandSafeMarkdownTemplate(b.Template, lookup, isTopComposed))
		if rendered != "" {
			if b.Label != "" {
				bulletLines = append(bulletLines, fmt.Sprintf("- **%s**: %s", b.Label, rendered))
			} else {
				bulletLines = append(bulletLines, "- "+rendered)
			}
		}
	}
	if ext.ObjectLinksPath != "" {
		if linksObj, okObj := getByDotPath(rootObj, ext.ObjectLinksPath).(map[string]any); okObj {
			ordered := orderedKeysFor(ext.ObjectLinksPath)
			if len(ordered) > 50 {
				ordered = ordered[:50]
			}
			for _, label := range ordered {
				rawHref, isStr := linksObj[label].(string)
				href := strings.TrimSpace(rawHref)
				if isStr && isSafePublicHTTPSFeedURL(href) {
					bulletLines = append(bulletLines, fmt.Sprintf("- **%s**: %s", escapeDeclMarkdownBrackets(SanitizeScrapedMeta(label)), sanitizeDeclLinkURLVal(href)))
				}
			}
		}
	}

	blockquote := ""
	if ext.BlockquoteTemplate != "" && (ext.BlockquoteWhenVar == "" || lookup(ext.BlockquoteWhenVar) != "") {
		blockquote = strings.TrimSpace(expandSafeMarkdownTemplate(ext.BlockquoteTemplate, lookup, isTopComposed))
	}
	footerItalic := ""
	if ext.FooterItalicTemplate != "" && (ext.FooterItalicWhenVar == "" || lookup(ext.FooterItalicWhenVar) != "") {
		rawFooter := strings.TrimSpace(expandSafeMarkdownTemplate(ext.FooterItalicTemplate, lookup, isTopComposed))
		footerItalic = strings.NewReplacer("\r", " ", "\n", " ", "*", `\*`).Replace(rawFooter)
	}
	intro := ""
	if ext.IntroVar != "" {
		intro = strings.TrimSpace(lookup(ext.IntroVar))
		if intro != "" && !isTopComposed(ext.IntroVar) && !isDeclarativeVarMarkdownFormatted(ext.Vars, nil, ext.IntroVar, 0) {
			intro = escapeDeclMarkdownBlock(intro)
		}
	}
	bodyText := ""
	if ext.BodyVar != "" {
		bodyText = strings.TrimSpace(lookup(ext.BodyVar))
		if bodyText != "" && !isTopComposed(ext.BodyVar) {
			if isTopPlainText(ext.BodyVar) {
				bodyText = escapeDeclPlainTextPreservingNewlines(bodyText)
			}
		}
	}

	var renderedSections []string
	var collectedRecords []map[string]any
	for _, sec := range ext.Sections {
		if sec.WhenVar != "" && lookup(sec.WhenVar) == "" {
			continue
		}
		if sec.UnlessVar != "" && lookup(sec.UnlessVar) != "" {
			continue
		}
		resolveHeading := func(extra map[string]string) string {
			tpl := sec.HeadingTemplate
			if tpl == "" {
				tpl = sec.Heading
			}
			if tpl == "" {
				return ""
			}
			return escapeDeclMarkdownBrackets(SanitizeScrapedMeta(expandTemplate(tpl, func(k string) string {
				if v, okE := extra[k]; okE {
					return v
				}
				return lookup(k)
			})))
		}

		if sec.TextVar != "" {
			txt := strings.TrimSpace(lookup(sec.TextVar))
			if txt != "" {
				if !isTopComposed(sec.TextVar) && !isDeclarativeVarMarkdownFormatted(ext.Vars, nil, sec.TextVar, 0) {
					txt = escapeDeclMarkdownBlock(txt)
				}
				h := resolveHeading(nil)
				if h != "" {
					renderedSections = append(renderedSections, fmt.Sprintf("## %s\n\n%s", h, txt))
				} else {
					renderedSections = append(renderedSections, txt)
				}
			}
			continue
		}

		if sec.TreeComments != nil {
			tc := sec.TreeComments
			topChildren, isA := getByDotPath(rootObj, tc.ChildrenPath).([]any)
			if !isA || len(topChildren) == 0 {
				continue
			}
			maxDepth := tc.MaxDepth
			if maxDepth <= 0 {
				maxDepth = 2
			}
			maxItems := tc.MaxItems
			if maxItems <= 0 || maxItems > 200 {
				maxItems = 60
			}
			var commentLines []string
			var walkComments func([]any, int)
			walkComments = func(nodes []any, depth int) {
				for _, rn := range nodes {
					if len(commentLines) >= maxItems {
						return
					}
					co, okC := rn.(map[string]any)
					if !okC {
						continue
					}
					cHTML := jsonScalarToString(getByDotPath(co, tc.HTMLTextPath))
					if strings.TrimSpace(cHTML) == "" {
						continue
					}
					cAuth := escapeDeclMarkdownBrackets(SanitizeScrapedMeta(jsonScalarToString(getByDotPath(co, tc.AuthorPath))))
					if cAuth == "" {
						cAuth = "user"
					}
					cTxt := escapeDeclMarkdownBlock(SanitizeScrapedMeta(stripTagsInlineLinear(cHTML)))
					if cTxt != "" {
						indDepth := depth
						if indDepth > 4 {
							indDepth = 4
						}
						indent := strings.Repeat("  ", indDepth)
						commentLines = append(commentLines, fmt.Sprintf("%s- **%s**: %s", indent, cAuth, cTxt))
					}
					if depth < maxDepth {
						if sub, isSub := getByDotPath(co, tc.ChildrenPath).([]any); isSub {
							walkComments(sub, depth+1)
						}
					}
				}
			}
			walkComments(topChildren, 0)
			if len(commentLines) > 0 {
				h := resolveHeading(map[string]string{"topCount": strconv.Itoa(len(topChildren))})
				if h != "" {
					renderedSections = append(renderedSections, fmt.Sprintf("## %s\n\n%s", h, strings.Join(commentLines, "\n")))
				} else {
					renderedSections = append(renderedSections, strings.Join(commentLines, "\n"))
				}
			}
			continue
		}

		// Gather array items
		var rawArr []map[string]any
		hasArray := false
		if sec.ParallelArrays != nil {
			pa := sec.ParallelArrays
			base := any(rootObj)
			if pa.BasePath != "" {
				base = getByDotPath(rootObj, pa.BasePath)
			}
			if baseMap, okB := base.(map[string]any); okB {
				hasArray = true
				colMap := make(map[string][]any, len(pa.Fields))
				maxLen := 0
				for alias, srcKey := range pa.Fields {
					if a, isA := getByDotPath(baseMap, srcKey).([]any); isA {
						colMap[alias] = a
						if len(a) > maxLen {
							maxLen = len(a)
						}
					}
				}
				wantPrefix := ""
				if pa.PrefixFilter != nil {
					wantPrefix = strings.ToLower(strings.TrimSpace(m.params[pa.PrefixFilter.Param]))
				}
				maxRows := 500
				if wantPrefix != "" {
					maxRows = 2000
				}
				maxLen = min(maxLen, maxRows)
				allowSet := make(map[string]bool)
				if pa.PriorityFilterAfter != nil {
					for _, av := range pa.PriorityFilterAfter.AllowValues {
						allowSet[av] = true
					}
				}
				for i := 0; i < maxLen; i++ {
					rowObj := make(map[string]any, len(pa.Fields))
					for alias := range pa.Fields {
						if i < len(colMap[alias]) {
							rowObj[alias] = colMap[alias][i]
						}
					}
					if wantPrefix != "" {
						if !strings.HasPrefix(strings.ToLower(jsonScalarToString(rowObj[pa.PrefixFilter.Field])), wantPrefix) {
							continue
						}
					} else if pa.PriorityFilterAfter != nil && len(rawArr) >= pa.PriorityFilterAfter.Index {
						if !allowSet[jsonScalarToString(rowObj[pa.PriorityFilterAfter.Field])] {
							continue
						}
					}
					rawArr = append(rawArr, rowObj)
					if sec.Limit > 0 && len(rawArr) >= sec.Limit {
						break
					}
				}
			}
		} else {
			arrSource := sec.ArrayPath
			if arrSource == "" {
				arrSource = sec.ListArrayPath
			}
			if arrSource == "" {
				arrSource = sec.SubsectionsArrayPath
			}
			if arrSource != "" {
				if got, isA := getByDotPath(rootObj, arrSource).([]any); isA {
					hasArray = true
					for _, el := range got {
						if obj, okO := el.(map[string]any); okO {
							rawArr = append(rawArr, obj)
						}
					}
				}
			}
		}
		if !hasArray {
			continue
		}

		// Filter
		if sec.Filter != nil {
			flt := sec.Filter
			filtered := rawArr[:0]
			for _, it := range rawArr {
				if flt.RequireField != "" {
					v := getByDotPath(it, flt.RequireField)
					if s, isS := v.(string); isS {
						if strings.TrimSpace(s) == "" {
							continue
						}
					} else if !isJSONTruthy(v) {
						continue
					}
				}
				if flt.ExcludeFieldPrefix != nil {
					if strings.HasPrefix(jsonScalarToString(getByDotPath(it, flt.ExcludeFieldPrefix.Field)), flt.ExcludeFieldPrefix.Prefix) {
						continue
					}
				}
				if flt.ExcludeFieldSuffixes != nil {
					sv := jsonScalarToString(getByDotPath(it, flt.ExcludeFieldSuffixes.Field))
					if sv == "" {
						continue
					}
					badSuf := false
					for _, sf := range flt.ExcludeFieldSuffixes.Suffixes {
						if strings.HasSuffix(sv, sf) {
							badSuf = true
							break
						}
					}
					if badSuf {
						continue
					}
				}
				filtered = append(filtered, it)
			}
			rawArr = filtered
			if flt.TagFilterParam != nil {
				tagVal := strings.ToLower(m.params[flt.TagFilterParam.Param])
				if tagVal != "" && !strings.EqualFold(tagVal, flt.TagFilterParam.SkipIfEquals) {
					var subF []map[string]any
					for _, it := range rawArr {
						if tArr, isT := getByDotPath(it, flt.TagFilterParam.TagsField).([]any); isT {
							for _, t := range tArr {
								if strings.Contains(strings.ToLower(jsonScalarToString(t)), tagVal) {
									subF = append(subF, it)
									break
								}
							}
						}
					}
					if len(subF) > 0 {
						rawArr = subF
					}
				}
			}
		}

		// DedupeBy
		if sec.DedupeBy != nil {
			dd := sec.DedupeBy
			type mergedEntry struct {
				item  map[string]any
				texts []string
				seen  map[string]bool
				flag  bool
			}
			var order []string
			byKey := make(map[string]*mergedEntry)
			for _, it := range rawArr {
				key := ""
				for _, kp := range dd.KeyPaths {
					key = strings.TrimSpace(jsonScalarToString(getByDotPath(it, kp)))
					if key != "" {
						break
					}
				}
				if key == "" {
					continue
				}
				locPiece := ""
				for _, mp := range dd.MergeTextPaths {
					if strings.Contains(mp, "+") {
						var subP []string
						for _, f := range strings.Split(mp, "+") {
							sv := strings.TrimSpace(jsonScalarToString(getByDotPath(it, strings.TrimSpace(f))))
							if sv != "" {
								subP = append(subP, sv)
							}
						}
						locPiece = strings.Join(subP, ", ")
					} else {
						locPiece = strings.TrimSpace(jsonScalarToString(getByDotPath(it, mp)))
					}
					if locPiece != "" {
						break
					}
				}
				boolHit := false
				for _, bp := range dd.OrBoolPaths {
					bv := getByDotPath(it, bp)
					if s, isS := bv.(string); isS {
						if strings.Contains(strings.ToLower(s), "remote") {
							boolHit = true
							break
						}
					} else if isJSONTruthy(bv) {
						boolHit = true
						break
					}
				}
				if ex, okE := byKey[key]; okE {
					if locPiece != "" && !ex.seen[locPiece] {
						ex.seen[locPiece] = true
						ex.texts = append(ex.texts, locPiece)
					}
					if boolHit {
						ex.flag = true
					}
				} else {
					clone := make(map[string]any, len(it)+2)
					for k, v := range it {
						clone[k] = v
					}
					ent := &mergedEntry{item: clone, seen: make(map[string]bool), flag: boolHit}
					if locPiece != "" {
						ent.seen[locPiece] = true
						ent.texts = append(ent.texts, locPiece)
					}
					byKey[key] = ent
					order = append(order, key)
				}
			}
			sep := dd.MergeSep
			if sep == "" {
				sep = "; "
			}
			mLim := dd.MergeLimit
			if mLim <= 0 {
				mLim = 4
			}
			deduped := make([]map[string]any, 0, len(order))
			for _, k := range order {
				ent := byKey[k]
				txts := ent.texts
				if len(txts) > mLim {
					txts = txts[:mLim]
				}
				if dd.MergeTargetVar != "" {
					ent.item[dd.MergeTargetVar] = strings.Join(txts, sep)
				}
				if dd.OrBoolTargetField != "" {
					ent.item[dd.OrBoolTargetField] = ent.flag
				}
				deduped = append(deduped, ent.item)
			}
			rawArr = deduped
		}

		// SortBy
		if sec.SortBy != nil {
			sb := sec.SortBy
			sort.SliceStable(rawArr, func(i, j int) bool {
				if sb.BoolDescField != "" {
					bi := isJSONTruthy(getByDotPath(rawArr[i], sb.BoolDescField))
					bj := isJSONTruthy(getByDotPath(rawArr[j], sb.BoolDescField))
					if bi != bj {
						return bi
					}
				}
				if sb.NumDescField != "" {
					ni, _ := jsonValueToFloat(getByDotPath(rawArr[i], sb.NumDescField))
					nj, _ := jsonValueToFloat(getByDotPath(rawArr[j], sb.NumDescField))
					return ni > nj
				}
				return false
			})
		}

		if sec.MinItems > 0 && len(rawArr) < sec.MinItems {
			continue
		}
		if strings.Contains(title, "{dedupCount}") {
			title = SanitizeScrapedMeta(strings.ReplaceAll(title, "{dedupCount}", strconv.Itoa(len(rawArr))))
		}

		if len(rawArr) == 0 {
			if sec.EmptyText != "" {
				h := resolveHeading(map[string]string{"count": "0"})
				if h != "" {
					renderedSections = append(renderedSections, fmt.Sprintf("## %s\n\n%s", h, sec.EmptyText))
				} else {
					renderedSections = append(renderedSections, sec.EmptyText)
				}
			}
			continue
		}

		lim := sec.Limit
		if lim <= 0 || lim > 500 {
			lim = 500
		}
		if lim > len(rawArr) {
			lim = len(rawArr)
		}
		sliced := rawArr[:lim]

		secItemVarKeys := sortedMapKeys(sec.ItemVars)
		evalRowMap := func(itemObj map[string]any, idx int) (map[string]string, map[string]bool) {
			itemMap := make(map[string]string, len(sec.ItemVars)+1)
			itemComposed := make(map[string]bool, len(sec.ItemVars))
			itemMap["index1"] = strconv.Itoa(idx + 1)
			rowVisiting := make(map[string]bool, len(sec.ItemVars))
			var rowLookup func(string) string
			isRowComposed := func(k string) bool {
				if _, isRowVar := itemMap[k]; isRowVar {
					return itemComposed[k]
				}
				return isTopComposed(k)
			}
			rowLookup = func(k string) string {
				if v, has := itemMap[k]; has {
					return v
				}
				if ivSpec, isRowVar := sec.ItemVars[k]; isRowVar {
					if rowVisiting[k] {
						return ""
					}
					rowVisiting[k] = true
					v, comp, _ := evalVar(ivSpec, itemObj, false, rowLookup, isRowComposed, nil)
					delete(rowVisiting, k)
					itemMap[k] = v
					if comp {
						itemComposed[k] = true
					}
					return v
				}
				return lookup(k)
			}
			for _, ivName := range secItemVarKeys {
				_ = rowLookup(ivName)
			}
			return itemMap, itemComposed
		}

		if len(sec.Columns) > 0 {
			headers := make([]string, len(sec.Columns))
			for i, col := range sec.Columns {
				headers[i] = col.Header
			}
			var rows [][]string
			for i, itemObj := range sliced {
				itemMap, itemComposed := evalRowMap(itemObj, i)
				if sec.RequireItemVar != "" && strings.TrimSpace(itemMap[sec.RequireItemVar]) == "" {
					continue
				}
				rowLookup := func(k string) string {
					if v, has := itemMap[k]; has {
						return v
					}
					return lookup(k)
				}
				isRowComposed := func(k string) bool {
					if _, has := itemMap[k]; has {
						return itemComposed[k]
					}
					return isTopComposed(k)
				}
				for _, lv := range sec.CollectLinkVars {
					pushLink(itemMap[lv])
				}
				if len(sec.RecordFields) > 0 {
					rec := make(map[string]any, len(sec.RecordFields))
					for _, rk := range sortedMapKeys(sec.RecordFields) {
						val := strings.TrimSpace(expandTemplate(sec.RecordFields[rk], rowLookup))
						if val != "" {
							rec[rk] = val
						}
					}
					if len(rec) > 0 {
						collectedRecords = append(collectedRecords, rec)
					}
				}
				row := make([]string, len(sec.Columns))
				for cIdx, col := range sec.Columns {
					row[cIdx] = renderTableColumnCell(itemObj, col, rowLookup, isRowComposed)
				}
				rows = append(rows, row)
			}
			if len(rows) > 0 {
				h := resolveHeading(map[string]string{"count": strconv.Itoa(len(rawArr)), "shownCount": strconv.Itoa(len(rows))})
				tbl := formatDeclarativeGFMTable(headers, rows)
				if h != "" {
					renderedSections = append(renderedSections, fmt.Sprintf("## %s\n\n%s", h, tbl))
				} else {
					renderedSections = append(renderedSections, tbl)
				}
			}
			continue
		}

		if sec.SubsectionsArrayPath != "" {
			for i, itemObj := range sliced {
				itemMap, _ := evalRowMap(itemObj, i)
				if sec.RequireItemVar != "" && strings.TrimSpace(itemMap[sec.RequireItemVar]) == "" {
					continue
				}
				rowLookup := func(k string) string {
					if v, has := itemMap[k]; has {
						return v
					}
					return lookup(k)
				}
				headTpl := sec.SubsectionHeadingTemplate
				if sec.SubsectionAltWhenVar != "" && rowLookup(sec.SubsectionAltWhenVar) != "" && sec.SubsectionAltHeadingTemplate != "" {
					headTpl = sec.SubsectionAltHeadingTemplate
				}
				subH := escapeDeclMarkdownBrackets(SanitizeScrapedMeta(expandTemplate(headTpl, rowLookup)))
				if len(sec.SubsectionSubkeys) > 0 {
					var subLines []string
					if subH != "" {
						subLines = append(subLines, "## "+subH)
					}
					for _, sk := range sec.SubsectionSubkeys {
						rawV := itemObj[sk]
						txt := ""
						if a, isA := rawV.([]any); isA && len(a) > 0 {
							txt = strings.TrimSpace(jsonScalarToString(a[0]))
						} else if s, isS := rawV.(string); isS {
							txt = strings.TrimSpace(s)
						}
						if txt != "" {
							subLines = append(subLines, "### "+strings.ReplaceAll(sk, "_", " ")+"\n\n"+escapeDeclMarkdownBrackets(sliceRunesMax(txt, 1200)))
						}
					}
					if len(subLines) > 1 {
						renderedSections = append(renderedSections, strings.Join(subLines, "\n\n"))
					}
				} else if sec.SubsectionBodyVar != "" {
					bodyVal := strings.TrimSpace(rowLookup(sec.SubsectionBodyVar))
					if bodyVal != "" {
						if !isDeclarativeVarMarkdownFormatted(ext.Vars, sec.ItemVars, sec.SubsectionBodyVar, 0) {
							bodyVal = escapeDeclMarkdownBrackets(bodyVal)
						}
						if subH != "" {
							renderedSections = append(renderedSections, fmt.Sprintf("## %s\n\n%s", subH, bodyVal))
						} else {
							renderedSections = append(renderedSections, bodyVal)
						}
					}
				}
			}
			continue
		}

		if sec.ItemTemplate != "" {
			maxInd := sec.MaxIndent
			if maxInd <= 0 {
				maxInd = 6
			}
			h := resolveHeading(map[string]string{"count": strconv.Itoa(len(rawArr))})
			var lines []string
			if h != "" {
				lines = append(lines, "## "+h)
			}
			for i, itemObj := range sliced {
				itemMap, itemComposed := evalRowMap(itemObj, i)
				if sec.RequireItemVar != "" && strings.TrimSpace(itemMap[sec.RequireItemVar]) == "" {
					continue
				}
				for _, lv := range sec.CollectLinkVars {
					pushLink(itemMap[lv])
				}
				if len(sec.RecordFields) > 0 {
					rowLookup := func(k string) string {
						if v, has := itemMap[k]; has {
							return v
						}
						return lookup(k)
					}
					rec := make(map[string]any, len(sec.RecordFields))
					for _, rk := range sortedMapKeys(sec.RecordFields) {
						val := strings.TrimSpace(expandTemplate(sec.RecordFields[rk], rowLookup))
						if val != "" {
							rec[rk] = val
						}
					}
					if len(rec) > 0 {
						collectedRecords = append(collectedRecords, rec)
					}
				}
				depth := 0
				if sec.IndentField != "" {
					if n, okNum := jsonValueToFloat(getByDotPath(itemObj, sec.IndentField)); okNum {
						depth = int(n) + sec.IndentOffset
						if depth < 0 {
							depth = 0
						}
						if depth > maxInd {
							depth = maxInd
						}
					}
				}
				indent := strings.Repeat("  ", depth)
				if sec.RequireItemVar != "" {
					itemMap[sec.RequireItemVar] = collapseNewlinesWithIndent(itemMap[sec.RequireItemVar], indent+"  ")
				}
				rendered := expandSafeMarkdownTemplate(sec.ItemTemplate, func(k string) string {
					if v, has := itemMap[k]; has {
						return v
					}
					return lookup(k)
				}, func(k string) bool {
					if _, has := itemMap[k]; has {
						return itemComposed[k]
					}
					return isTopComposed(k)
				})
				lines = append(lines, fmt.Sprintf("%s- %s", indent, rendered))
			}
			minLines := 1
			if h != "" {
				minLines = 2
			}
			if len(lines) >= minLines {
				renderedSections = append(renderedSections, strings.Join(lines, "\n"))
			}
		}
	}

	var blocks []string
	onlyBodyAlreadyTitled := bodyText != "" && strings.HasPrefix(bodyText, "# ") &&
		len(metaParts) == 0 && blockquote == "" && intro == "" && len(bulletLines) == 0 && len(renderedSections) == 0
	if !onlyBodyAlreadyTitled {
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	}
	if len(metaParts) > 0 {
		joinedMeta := strings.Join(metaParts, " · ")
		if ext.MetaLineItalic {
			blocks = append(blocks, "*"+joinedMeta+"*")
		} else {
			blocks = append(blocks, joinedMeta)
		}
	}
	if blockquote != "" {
		blocks = append(blocks, blockquote)
	}
	if intro != "" {
		blocks = append(blocks, intro)
	}
	if len(bulletLines) > 0 {
		blocks = append(blocks, strings.Join(bulletLines, "\n"))
	}
	if bodyText != "" {
		blocks = append(blocks, bodyText)
	}
	if footerItalic != "" {
		blocks = append(blocks, "*"+footerItalic+"*")
	}
	blocks = append(blocks, renderedSections...)

	for _, lv := range ext.LinksVars {
		pushLink(lookup(lv))
	}
	for _, lt := range ext.LinkTemplates {
		pushLink(expandTemplate(lt, lookup))
	}

	if len(ext.RecordFields) > 0 && len(collectedRecords) == 0 {
		rec := make(map[string]any, len(ext.RecordFields))
		for _, rk := range sortedMapKeys(ext.RecordFields) {
			val := strings.TrimSpace(expandTemplate(ext.RecordFields[rk], lookup))
			if val != "" {
				rec[rk] = val
			}
		}
		if len(rec) > 0 {
			collectedRecords = append(collectedRecords, rec)
		}
	}

	doc := &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: strings.Join(blocks, "\n\n"),
		Links:    links,
		Records:  collectedRecords,
	}
	if ext.DescriptionTemplate != "" {
		doc.Description = expandTemplate(ext.DescriptionTemplate, lookup)
	} else if ext.DescriptionVar != "" {
		doc.Description = lookup(ext.DescriptionVar)
	}
	if ext.AuthorTemplate != "" {
		doc.Author = expandTemplate(ext.AuthorTemplate, lookup)
	} else if ext.AuthorVar != "" {
		doc.Author = lookup(ext.AuthorVar)
	}
	if ext.PublishedTimeVar != "" {
		doc.PublishedTime = lookup(ext.PublishedTimeVar)
	}
	return doc, true
}

func renderTableColumnCell(itemObj map[string]any, col DeclarativeTableColumn, lookup func(string) string, isComposedVar func(string) bool) string {
	if col.Template != "" {
		if col.Code {
			rendered := stripInvisibleAndNUL(strings.TrimSpace(expandTemplate(col.Template, lookup)))
			if rendered == "" {
				return "-"
			}
			return "`" + sanitizeDeclInlineCodeVal(rendered) + "`"
		}
		rendered := stripInvisibleAndNUL(strings.TrimSpace(expandSafeMarkdownTemplate(col.Template, lookup, isComposedVar)))
		if rendered == "" {
			return "-"
		}
		return rendered
	}
	if col.Format == "paired_percent" {
		outcomes := parseJSONStringArrayField(itemObj[col.OutcomesField], col.DefaultOutcomes)
		prices := parseJSONFloatArrayField(itemObj[col.PricesField])
		parts := make([]string, 0, len(outcomes))
		for idx, o := range outcomes {
			safeOutcome := escapeDeclMarkdownBrackets(SanitizeScrapedMeta(o))
			if safeOutcome == "" {
				safeOutcome = "-"
			}
			if idx < len(prices) && !math.IsNaN(prices[idx]) && !math.IsInf(prices[idx], 0) {
				parts = append(parts, fmt.Sprintf("%s: %.1f%%", safeOutcome, prices[idx]*100.0))
			} else {
				parts = append(parts, safeOutcome)
			}
		}
		if len(parts) == 0 {
			return "-"
		}
		return strings.Join(parts, " · ")
	}

	val := ""
	for _, p := range col.Paths {
		raw := getByDotPath(itemObj, p)
		if raw == nil {
			continue
		}
		switch col.Format {
		case "usd_compact":
			val = formatUSDCompact(raw)
		case "int_comma":
			if f, ok := jsonValueToFloat(raw); ok {
				val = formatIntComma(int64(math.Round(f)))
			}
		case "bytes_human":
			val = formatBytesHumanGo(raw)
		case "epoch_ms_date":
			if f, ok := jsonValueToFloat(raw); ok && f > 0 {
				val = time.UnixMilli(int64(f)).UTC().Format("2006-01-02")
			}
		case "strip_tags":
			val = stripTagsInlineLinear(jsonScalarToString(raw))
		default:
			val = strings.TrimSpace(jsonScalarToString(raw))
		}
		if val != "" {
			break
		}
	}
	if col.StripPrefix != "" && len(val) >= len(col.StripPrefix) && strings.EqualFold(val[:len(col.StripPrefix)], col.StripPrefix) {
		val = val[len(col.StripPrefix):]
	}
	if val == "" && col.FallbackVar != "" {
		val = strings.TrimSpace(lookup(col.FallbackVar))
	}
	val = stripInvisibleAndNUL(val)
	if col.SliceMax > 0 && val != "" {
		val = sliceRunesMax(val, col.SliceMax)
	}
	if val == "" {
		return "-"
	}
	if col.Code {
		return "`" + sanitizeDeclInlineCodeVal(val) + "`"
	}
	return escapeDeclMarkdownBrackets(val)
}

func parseJSONStringArrayField(raw any, fallback []string) []string {
	var v = raw
	if s, isStr := raw.(string); isStr {
		if dec, ok := decodeJSONWithNumbers([]byte(s)); ok {
			v = dec
		}
	}
	if arr, isArr := v.([]any); isArr {
		capLen := len(arr)
		if capLen > 50 {
			capLen = 50
		}
		out := make([]string, 0, capLen)
		for _, el := range arr[:capLen] {
			out = append(out, jsonScalarToString(el))
		}
		return out
	}
	return append([]string(nil), fallback...)
}

func parseJSONFloatArrayField(raw any) []float64 {
	var v = raw
	if s, isStr := raw.(string); isStr {
		if dec, ok := decodeJSONWithNumbers([]byte(s)); ok {
			v = dec
		}
	}
	if arr, isArr := v.([]any); isArr {
		capLen := len(arr)
		if capLen > 50 {
			capLen = 50
		}
		out := make([]float64, capLen)
		for i, el := range arr[:capLen] {
			if f, ok := jsonValueToFloat(el); ok {
				out[i] = f
			} else {
				out[i] = math.NaN()
			}
		}
		return out
	}
	return nil
}

func formatBytesHumanGo(raw any) string {
	f, ok := jsonValueToFloat(raw)
	if !ok || f <= 0 {
		return "-"
	}
	if f > 1048576 {
		return fmt.Sprintf("%.1f MB", f/1048576.0)
	}
	return fmt.Sprintf("%d KB", int64(math.Round(f/1024.0)))
}

func reconstructInvertedAbstractGo(raw any) string {
	obj, isObj := raw.(map[string]any)
	if !isObj {
		return ""
	}
	words := make([]string, 10000)
	maxIdx := -1
	entries := 0
	for _, token := range sortedMapKeys(obj) {
		posAny := obj[token]
		entries++
		if entries > 5000 {
			break
		}
		arr, isA := posAny.([]any)
		if !isA {
			continue
		}
		for _, p := range arr {
			if pf, ok := jsonValueToFloat(p); ok {
				idx := int(pf)
				if idx >= 0 && idx < len(words) {
					words[idx] = token
					if idx > maxIdx {
						maxIdx = idx
					}
				}
			}
		}
	}
	if maxIdx < 0 {
		return ""
	}
	var nonEmpty []string
	for i := 0; i <= maxIdx; i++ {
		if words[i] != "" {
			nonEmpty = append(nonEmpty, words[i])
		}
	}
	return strings.TrimSpace(strings.Join(nonEmpty, " "))
}

func extractGitlabBlobPlainSourceGo(raw any) string {
	s, isS := raw.(string)
	if !isS || s == "" {
		return ""
	}
	preInner, _, ok := findLinearElementInnerGo(s, "pre", 0)
	if !ok {
		return ""
	}
	codeInner, _, okC := findLinearElementInnerGo(preInner, "code", 0)
	if !okC {
		codeInner = preInner
	}
	var sb strings.Builder
	sb.Grow(len(codeInner))
	i := 0
	n := len(codeInner)
	cachedGt := strings.IndexByte(codeInner, '>')
	for i < n {
		if codeInner[i] != '<' {
			sb.WriteByte(codeInner[i])
			i++
			continue
		}
		if cachedGt < i+1 {
			rel := strings.IndexByte(codeInner[i+1:], '>')
			if rel < 0 {
				sb.WriteString(codeInner[i:])
				break
			}
			cachedGt = i + 1 + rel
		}
		i = cachedGt + 1
	}
	plain := html.UnescapeString(strings.ReplaceAll(sb.String(), "&#x000A;", "\n"))
	plain = strings.TrimRight(strings.ReplaceAll(plain, "\r\n", "\n"), " \t\n")
	if strings.TrimSpace(plain) == "" {
		return ""
	}
	return plain
}

func cleanStackExchangeMarkdownGo(raw any) string {
	s, isS := raw.(string)
	if !isS || strings.TrimSpace(s) == "" {
		return ""
	}
	decoded := html.UnescapeString(strings.ReplaceAll(s, "\r\n", "\n"))
	lines := strings.Split(decoded, "\n")
	inFence := false
	for i, line := range lines {
		tr := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(tr, "```") || strings.HasPrefix(tr, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			continue
		}
		for _, tag := range []string{"<sub>", "</sub>", "<sup>", "</sup>", "<kbd>", "</kbd>"} {
			line = strings.ReplaceAll(line, tag, "")
		}
		lines[i] = line
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func lookupPubchemTocFieldGo(obj map[string]any, targetHeading string, depth int) string {
	if depth > 8 {
		return ""
	}
	secs, isA := obj["Section"].([]any)
	if !isA {
		return ""
	}
	for _, rs := range secs {
		so, okS := rs.(map[string]any)
		if !okS {
			continue
		}
		if jsonScalarToString(so["TOCHeading"]) == targetHeading {
			if infoArr, isI := so["Information"].([]any); isI && len(infoArr) > 0 {
				if ioObj, okIO := infoArr[0].(map[string]any); okIO {
					if valObj, okVO := ioObj["Value"].(map[string]any); okVO {
						if smArr, isSM := valObj["StringWithMarkup"].([]any); isSM && len(smArr) > 0 {
							if sm0, ok0 := smArr[0].(map[string]any); ok0 {
								if s := strings.TrimSpace(jsonScalarToString(sm0["String"])); s != "" {
									return s
								}
							}
						}
					}
				}
			}
		}
		if sub := lookupPubchemTocFieldGo(so, targetHeading, depth+1); sub != "" {
			return sub
		}
	}
	return ""
}

func formatExtractedJSONValue(raw any, spec DeclarativeVarSpec, origURL string) string {
	if raw == nil {
		return ""
	}
	if spec.PreferWhere != nil {
		arr, isArr := raw.([]any)
		if !isArr {
			return ""
		}
		picked := selectPreferWhereElement(arr, spec.PreferWhere)
		if picked == nil {
			return ""
		}
		raw = picked
		if spec.SubField != "" {
			raw = getByDotPath(picked, spec.SubField)
			spec.SubField = ""
		}
		spec.PreferWhere = nil
		if raw == nil {
			return ""
		}
	}
	switch spec.Format {
	case "int_comma":
		if f, ok := jsonValueToFloat(raw); ok {
			return formatIntComma(int64(math.Round(f)))
		}
		return ""
	case "usd_compact":
		return formatUSDCompact(raw)
	case "usd_per_million_tokens":
		return formatUSDPerMillionTokens(raw)
	case "date_parts":
		arr, isArr := raw.([]any)
		if !isArr || len(arr) == 0 {
			return ""
		}
		parts := make([]string, 0, len(arr))
		for idx, el := range arr {
			f, ok := jsonValueToFloat(el)
			if !ok {
				continue
			}
			n := int64(f)
			if idx == 0 {
				parts = append(parts, strconv.FormatInt(n, 10))
			} else {
				parts = append(parts, fmt.Sprintf("%02d", n))
			}
		}
		return strings.Join(parts, "-")
	case "array_len":
		if arr, isA := raw.([]any); isA {
			return strconv.Itoa(len(arr))
		}
		return ""
	case "array_len_comma":
		if arr, isA := raw.([]any); isA {
			return formatIntComma(int64(len(arr)))
		}
		return ""
	case "object_keys":
		obj, isO := raw.(map[string]any)
		if !isO || len(obj) == 0 {
			return ""
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if spec.Limit > 0 && len(keys) > spec.Limit {
			keys = keys[:spec.Limit]
		} else if len(keys) > 200 {
			keys = keys[:200]
		}
		if spec.ItemWrap != "" {
			for i, k := range keys {
				cleanK := k
				if spec.ItemWrap == "`" {
					cleanK = sanitizeDeclInlineCodeVal(cleanK)
				}
				keys[i] = spec.ItemWrap + cleanK + spec.ItemWrap
			}
		} else if strings.Contains(spec.Join, "`") {
			for i, k := range keys {
				keys[i] = sanitizeDeclInlineCodeVal(k)
			}
		}
		sep := spec.Join
		if sep == "" {
			sep = ", "
		}
		return strings.Join(keys, sep)
	case "epoch_sec_date":
		if f, ok := jsonValueToFloat(raw); ok && f > 0 {
			return time.Unix(int64(f), 0).UTC().Format("2006-01-02")
		}
		return ""
	case "epoch_ms_date":
		if f, ok := jsonValueToFloat(raw); ok && f > 0 {
			return time.UnixMilli(int64(f)).UTC().Format("2006-01-02")
		}
		return ""
	case "bytes_human":
		return formatBytesHumanGo(raw)
	case "inverted_abstract":
		return reconstructInvertedAbstractGo(raw)
	case "gitlab_blob_html":
		return extractGitlabBlobPlainSourceGo(raw)
	case "html_to_md":
		s, isS := raw.(string)
		if !isS || strings.TrimSpace(s) == "" {
			return ""
		}
		if strings.IndexByte(s, '<') < 0 && strings.IndexByte(s, '&') < 0 {
			return strings.TrimSpace(SanitizeMarkdown(s, origURL))
		}
		doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+s+"</body></html>", FullExtractOptions{
			BaseURL:         origURL,
			OnlyMainContent: false,
			IncludeImages:   true,
			IsFragment:      true,
		})
		if strings.TrimSpace(doc.Markdown) != "" {
			return strings.TrimSpace(doc.Markdown)
		}
		return stripTagsInlineLinear(stripScriptsStylesNoscriptDeclHTML(s))
	case "se_markdown":
		return cleanStackExchangeMarkdownGo(raw)
	case "fiscal_mmdd":
		s := strings.TrimSpace(jsonScalarToString(raw))
		if len(s) == 4 {
			return s[:2] + "/" + s[2:]
		}
		return ""
	}

	if arr, isArr := raw.([]any); isArr {
		lim := spec.Limit
		if lim <= 0 || lim > 500 {
			lim = 500
		}
		if lim > len(arr) {
			lim = len(arr)
		}
		var items []string
		for _, el := range arr[:lim] {
			itemStr := ""
			if spec.SubFieldsJoin != nil {
				if obj, okObj := el.(map[string]any); okObj {
					var subParts []string
					for _, sf := range spec.SubFieldsJoin.Fields {
						if sv := strings.TrimSpace(jsonScalarToString(obj[sf])); sv != "" {
							subParts = append(subParts, sv)
						}
					}
					if len(subParts) > 0 {
						itemStr = strings.Join(subParts, spec.SubFieldsJoin.Sep)
					} else if spec.SubFieldsJoin.FallbackField != "" {
						itemStr = jsonScalarToString(obj[spec.SubFieldsJoin.FallbackField])
					}
				}
			} else if spec.SubField != "" {
				if obj, okObj := el.(map[string]any); okObj {
					itemStr = jsonScalarToString(getByDotPath(obj, spec.SubField))
				}
			} else {
				itemStr = jsonScalarToString(el)
			}
			if itemStr != "" {
				if spec.ItemWrap != "" {
					cleanItem := itemStr
					if spec.ItemWrap == "`" {
						cleanItem = sanitizeDeclInlineCodeVal(cleanItem)
					}
					itemStr = spec.ItemWrap + cleanItem + spec.ItemWrap
				} else if strings.Contains(spec.Join, "`") {
					itemStr = sanitizeDeclInlineCodeVal(itemStr)
				}
				items = append(items, itemStr)
			}
		}
		if len(items) == 0 {
			return ""
		}
		if spec.Join != "" {
			return strings.Join(items, spec.Join)
		}
		return items[0]
	}

	return jsonScalarToString(raw)
}

func decodeJSONWithNumbers(raw []byte) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	return v, true
}

func extractOrderedObjectKeys(raw []byte, pathSegs []string) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	keys, _ := walkOrderedJSONKeys(dec, pathSegs)
	return keys
}

func walkOrderedJSONKeys(dec *json.Decoder, segs []string) ([]string, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, isDelim := tok.(json.Delim)
	if !isDelim {
		return nil, nil
	}
	if len(segs) == 0 {
		if delim != '{' {
			return nil, skipJSONCompositeRest(dec, delim)
		}
		var keys []string
		for dec.More() {
			kt, kErr := dec.Token()
			if kErr != nil {
				return keys, kErr
			}
			if ks, ok := kt.(string); ok {
				keys = append(keys, ks)
			}
			if err := skipJSONValue(dec); err != nil {
				return keys, err
			}
		}
		_, _ = dec.Token()
		return keys, nil
	}

	head := segs[0]
	switch delim {
	case '{':
		var found []string
		for dec.More() {
			kt, kErr := dec.Token()
			if kErr != nil {
				return nil, kErr
			}
			ks, _ := kt.(string)
			if ks == head && found == nil {
				res, rErr := walkOrderedJSONKeys(dec, segs[1:])
				if rErr != nil {
					return res, rErr
				}
				found = res
			} else {
				if err := skipJSONValue(dec); err != nil {
					return nil, err
				}
			}
		}
		_, _ = dec.Token()
		return found, nil
	case '[':
		wantIdx, convErr := strconv.Atoi(head)
		if convErr != nil || wantIdx < 0 {
			return nil, skipJSONCompositeRest(dec, '[')
		}
		idx := 0
		var found []string
		for dec.More() {
			if idx == wantIdx {
				res, rErr := walkOrderedJSONKeys(dec, segs[1:])
				if rErr != nil {
					return res, rErr
				}
				found = res
			} else {
				if err := skipJSONValue(dec); err != nil {
					return nil, err
				}
			}
			idx++
		}
		_, _ = dec.Token()
		return found, nil
	}
	return nil, nil
}

func skipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, isDelim := tok.(json.Delim); isDelim {
		return skipJSONCompositeRest(dec, delim)
	}
	return nil
}

func skipJSONCompositeRest(dec *json.Decoder, open json.Delim) error {
	depth := 1
	_ = open
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if d, isDelim := tok.(json.Delim); isDelim {
			if d == '{' || d == '[' {
				depth++
			} else if d == '}' || d == ']' {
				depth--
			}
		}
	}
	return nil
}

func getByDotPath(root any, dotPath string) any {
	if dotPath == "" || root == nil {
		return root
	}
	cur := root
	for _, seg := range strings.Split(dotPath, ".") {
		if cur == nil {
			return nil
		}
		switch typed := cur.(type) {
		case map[string]any:
			cur = typed[seg]
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(typed) {
				return nil
			}
			cur = typed[idx]
		default:
			return nil
		}
	}
	return cur
}

func jsonScalarToString(v any) string {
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
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func jsonValueToFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case json.Number:
		f, err := t.Float64()
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case float64:
		return t, !math.IsNaN(t) && !math.IsInf(t, 0)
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

func isJSONTruthy(v any) bool {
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
	default:
		return true
	}
}

func formatIntComma(n int64) string {
	neg := n < 0
	if neg {
		if n == math.MinInt64 {
			return strconv.FormatInt(n, 10)
		}
		n = -n
	}
	raw := strconv.FormatInt(n, 10)
	if len(raw) <= 3 {
		if neg {
			return "-" + raw
		}
		return raw
	}
	var sb strings.Builder
	if neg {
		sb.WriteByte('-')
	}
	rem := len(raw) % 3
	if rem > 0 {
		sb.WriteString(raw[:rem])
		if len(raw) > rem {
			sb.WriteByte(',')
		}
	}
	for i := rem; i < len(raw); i += 3 {
		if i > rem {
			sb.WriteByte(',')
		}
		sb.WriteString(raw[i : i+3])
	}
	return sb.String()
}

func formatUSDCompact(v any) string {
	num, ok := jsonValueToFloat(v)
	if !ok {
		return ""
	}
	abs := math.Abs(num)
	sign := ""
	if num < 0 {
		sign = "-"
	}
	if abs >= 1e9 {
		return fmt.Sprintf("%s$%.2fB", sign, abs/1e9)
	}
	if abs >= 1e6 {
		return fmt.Sprintf("%s$%.2fM", sign, abs/1e6)
	}
	if abs >= 1e3 {
		return fmt.Sprintf("%s$%s", sign, formatIntComma(int64(math.Round(abs))))
	}
	return fmt.Sprintf("%s$%.2f", sign, abs)
}

func formatUSDPerMillionTokens(v any) string {
	num, ok := jsonValueToFloat(v)
	if !ok || num < 0 {
		return ""
	}
	if num == 0 {
		return "$0.00 / 1M tokens"
	}
	return fmt.Sprintf("$%.2f / 1M tokens", num*1_000_000.0)
}

func stripLeadingMarkdownH1Go(md string) string {
	norm := strings.ReplaceAll(md, "\r\n", "\n")
	if !strings.HasPrefix(norm, "# ") {
		return md
	}
	nl := strings.IndexByte(norm, '\n')
	if nl < 0 {
		return md
	}
	trimmed := strings.TrimSpace(norm[nl+1:])
	if trimmed == "" {
		return md
	}
	return trimmed
}

func demoteLeadingMarkdownH1Go(md string) string {
	norm := strings.TrimSpace(strings.ReplaceAll(md, "\r\n", "\n"))
	if strings.HasPrefix(norm, "# ") {
		return "## " + norm[2:]
	}
	return md
}

func applyStringFormat(s, format string) string {
	switch format {
	case "trim":
		return strings.TrimSpace(s)
	case "strip_tags":
		return stripTagsInlineLinear(s)
	case "strip_leading_h1":
		return stripLeadingMarkdownH1Go(s)
	case "demote_h1":
		return demoteLeadingMarkdownH1Go(s)
	case "jats_abstract":
		cleaned := stripTagsInlineLinear(s)
		if len(cleaned) >= 9 && strings.EqualFold(cleaned[:8], "abstract") && (cleaned[8] == ' ' || cleaned[8] == '\t') {
			cleaned = strings.TrimSpace(cleaned[9:])
		}
		return cleaned
	default:
		return s
	}
}

func stripLeadingYAMLFrontmatter(s string) string {
	norm := strings.ReplaceAll(s, "\r\n", "\n")
	if !strings.HasPrefix(norm, "---") {
		return s
	}
	searchCap := len(norm)
	if searchCap > 1510 {
		searchCap = 1510
	}
	window := norm[:searchCap]
	closeIdx := strings.Index(window[3:], "\n---")
	if closeIdx < 0 {
		return s
	}
	afterDash := 3 + closeIdx + 4
	if afterDash >= len(norm) || norm[afterDash] != '\n' {
		return s
	}
	for afterDash < len(norm) && norm[afterDash] == '\n' {
		afterDash++
	}
	return norm[afterDash:]
}

func collapseNewlinesWithIndent(s, indent string) string {
	var out strings.Builder
	out.Grow(len(s) + 8)
	prevNL := false
	for i := 0; i < len(s); i++ {
		if s[i] == '\r' {
			continue
		}
		if s[i] == '\n' {
			if !prevNL {
				out.WriteByte('\n')
				out.WriteString(indent)
				prevNL = true
			}
			continue
		}
		prevNL = false
		out.WriteByte(s[i])
	}
	return out.String()
}

func sliceRunesMax(s string, maxUnits int) string {
	if maxUnits <= 0 || len(s) <= maxUnits {
		return s
	}
	units := 0
	for byteIdx := 0; byteIdx < len(s); {
		r, width := utf8.DecodeRuneInString(s[byteIdx:])
		uLen := 1
		if r > 0xFFFF {
			uLen = 2
		}
		if units+uLen > maxUnits {
			return s[:byteIdx]
		}
		units += uLen
		byteIdx += width
	}
	return s
}

func escapeDeclarativeGFMCell(val string, maxLen int) string {
	if maxLen <= 0 {
		maxLen = 180
	}
	clean := strings.ReplaceAll(val, "\r", " ")
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.ReplaceAll(clean, "|", "\\|")
	clean = strings.Join(strings.Fields(clean), " ")
	if clean == "" {
		return "-"
	}
	return dsl.CutTableCell(clean, maxLen)
}

func formatDeclarativeGFMTable(headers []string, rows [][]string) string {
	if len(headers) == 0 || len(rows) == 0 {
		return ""
	}
	headCells := make([]string, len(headers))
	sepCells := make([]string, len(headers))
	for i, h := range headers {
		headCells[i] = escapeDeclarativeGFMCell(h, 80)
		sepCells[i] = "---"
	}
	lines := make([]string, 0, len(rows)+2)
	lines = append(lines, "| "+strings.Join(headCells, " | ")+" |")
	lines = append(lines, "| "+strings.Join(sepCells, " | ")+" |")
	for _, r := range rows {
		cells := make([]string, len(headers))
		for i := range headers {
			v := ""
			if i < len(r) {
				v = r[i]
			}
			cells[i] = escapeDeclarativeGFMCell(v, 180)
		}
		lines = append(lines, "| "+strings.Join(cells, " | ")+" |")
	}
	return strings.Join(lines, "\n")
}

func safeDeclarativeFence(code, lang string) string {
	maxTicks := 2
	run := 0
	for i := 0; i < len(code); i++ {
		if code[i] == '`' {
			run++
			if run > maxTicks {
				maxTicks = run
			}
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", maxTicks+1)
	norm := strings.TrimRight(strings.ReplaceAll(code, "\r\n", "\n"), " \t\n")
	return fence + lang + "\n" + norm + "\n" + fence
}

var declarativeCodeFenceMap = map[string]string{
	"ts": "ts", "tsx": "tsx", "js": "js", "jsx": "jsx", "mjs": "js", "cjs": "js",
	"py": "python", "go": "go", "rs": "rust", "rb": "ruby", "java": "java", "kt": "kotlin",
	"swift": "swift", "c": "c", "h": "c", "cpp": "cpp", "hpp": "cpp", "cs": "csharp",
	"php": "php", "sh": "bash", "bash": "bash", "zsh": "zsh", "ps1": "powershell",
	"yaml": "yaml", "yml": "yaml", "toml": "toml", "json": "json", "sql": "sql",
	"graphql": "graphql", "proto": "protobuf", "tf": "hcl", "hcl": "hcl", "nix": "nix",
	"zig": "zig", "lua": "lua", "ex": "elixir", "exs": "elixir", "erl": "erlang",
	"css": "css", "scss": "scss", "html": "html", "xml": "xml",
}

func detectDeclarativeFenceLang(filePath string) (string, bool) {
	base := filePath
	if idx := strings.LastIndexByte(filePath, '/'); idx >= 0 {
		base = filePath[idx+1:]
	}
	lower := strings.ToLower(base)
	if lower == "dockerfile" || strings.HasPrefix(lower, "dockerfile.") {
		return "dockerfile", false
	}
	if lower == "makefile" || lower == "gnumakefile" {
		return "makefile", false
	}
	dot := strings.LastIndexByte(lower, '.')
	if dot < 0 || dot == len(lower)-1 {
		return "", false
	}
	ext := lower[dot+1:]
	if ext == "md" || ext == "mdx" || ext == "markdown" {
		return "markdown", true
	}
	if mapped, ok := declarativeCodeFenceMap[ext]; ok {
		return mapped, false
	}
	return ext, false
}

func firstMarkdownH1(s string) string {
	pos := 0
	for pos < len(s) {
		if pos == 0 {
			if strings.HasPrefix(s, "# ") {
				nl := strings.IndexByte(s[2:], '\n')
				lineRest := s[2:]
				if nl >= 0 {
					lineRest = lineRest[:nl]
				}
				if h := strings.TrimSpace(lineRest); h != "" {
					return h
				}
			}
		}
		rel := strings.Index(s[pos:], "\n# ")
		if rel < 0 {
			return ""
		}
		start := pos + rel + 3
		nl := strings.IndexByte(s[start:], '\n')
		lineRest := s[start:]
		if nl >= 0 {
			lineRest = lineRest[:nl]
		}
		if h := strings.TrimSpace(lineRest); h != "" {
			return h
		}
		pos = start
	}
	return ""
}

func formatDeclarativeYAMLFrontmatterCard(rawMd, fallbackTitle string) *DeclarativeFormattedDoc {
	norm := strings.ReplaceAll(rawMd, "\r\n", "\n")
	if !strings.HasPrefix(norm, "---\n") {
		norm = ConvertEmbeddedHTMLInMarkdownDoc(norm)
		title := firstMarkdownH1(norm)
		if title == "" {
			title = fallbackTitle
		}
		trimmed := strings.TrimSpace(norm)
		md := trimmed
		if !strings.HasPrefix(trimmed, "# ") {
			md = "# " + escapeDeclMarkdownBrackets(SanitizeScrapedMeta(title)) + "\n\n" + trimmed
		}
		return &DeclarativeFormattedDoc{Title: SanitizeScrapedMetadataField(title, 512), Markdown: md}
	}

	windowEnd := len(norm)
	if windowEnd > 8012 {
		windowEnd = 8012
	}
	closeRel := strings.Index(norm[4:windowEnd], "\n---\n")
	if closeRel < 0 {
		norm = ConvertEmbeddedHTMLInMarkdownDoc(norm)
		title := firstMarkdownH1(norm)
		if title == "" {
			title = fallbackTitle
		}
		trimmed := strings.TrimSpace(norm)
		md := trimmed
		if !strings.HasPrefix(trimmed, "# ") {
			md = "# " + escapeDeclMarkdownBrackets(SanitizeScrapedMeta(title)) + "\n\n" + trimmed
		}
		return &DeclarativeFormattedDoc{Title: SanitizeScrapedMetadataField(title, 512), Markdown: md}
	}

	yamlBlock := norm[4 : 4+closeRel]
	afterFM := 4 + closeRel + 5
	for afterFM < len(norm) && norm[afterFM] == '\n' {
		afterFM++
	}
	body := strings.TrimSpace(ConvertEmbeddedHTMLInMarkdownDoc(norm[afterFM:]))

	type kvPair struct{ k, v string }
	var kvPairs []kvPair
	currentKey := ""
	var listItems []string
	flushList := func() {
		if currentKey != "" && len(listItems) > 0 {
			capLen := len(listItems)
			if capLen > 12 {
				capLen = 12
			}
			kvPairs = append(kvPairs, kvPair{k: currentKey, v: strings.Join(listItems[:capLen], ", ")})
		}
		currentKey = ""
		listItems = nil
	}

	for _, line := range strings.Split(yamlBlock, "\n") {
		trimLeft := strings.TrimLeft(line, " \t")
		if currentKey != "" && strings.HasPrefix(trimLeft, "- ") {
			item := strings.TrimSpace(trimLeft[2:])
			item = strings.Trim(item, `"'`)
			item = strings.TrimSpace(item)
			if item != "" && !strings.Contains(item, ":") && len(listItems) < 16 {
				listItems = append(listItems, item)
			}
			continue
		}
		colonIdx := strings.IndexByte(line, ':')
		if colonIdx > 0 {
			keyCand := line[:colonIdx]
			validKey := true
			for i := 0; i < len(keyCand); i++ {
				b := keyCand[i]
				if !isASCIIAlnum(b) && b != '_' && b != '-' {
					validKey = false
					break
				}
			}
			if validKey {
				flushList()
				val := strings.TrimSpace(line[colonIdx+1:])
				val = strings.Trim(val, `"'`)
				val = strings.TrimSpace(val)
				if val == "" {
					currentKey = keyCand
				} else if len(val) <= 140 && !strings.HasPrefix(val, "{") {
					kvPairs = append(kvPairs, kvPair{k: keyCand, v: val})
				}
			}
		}
	}
	flushList()

	title := firstMarkdownH1(body)
	if title == "" {
		for _, kv := range kvPairs {
			if kv.k == "pretty_name" || kv.k == "title" {
				title = kv.v
				break
			}
		}
	}
	if title == "" {
		title = fallbackTitle
	}

	keepKeys := map[string]bool{
		"license": true, "pipeline_tag": true, "library_name": true, "base_model": true,
		"language": true, "tags": true, "datasets": true, "sdk": true,
		"task_categories": true, "size_categories": true,
	}
	var rows [][]string
	for _, kv := range kvPairs {
		if keepKeys[kv.k] {
			rows = append(rows, []string{"**" + escapeDeclMarkdownBrackets(kv.k) + "**", escapeDeclMarkdownBrackets(SanitizeScrapedMeta(kv.v))})
			if len(rows) >= 10 {
				break
			}
		}
	}
	tableLines := ""
	if len(rows) > 0 {
		tableLines = formatDeclarativeGFMTable([]string{"Property", "Value"}, rows)
	}

	var parts []string
	if !strings.HasPrefix(body, "# ") {
		parts = append(parts, "# "+escapeDeclMarkdownBrackets(SanitizeScrapedMeta(title)))
	}
	if tableLines != "" {
		parts = append(parts, tableLines)
	}
	if body != "" {
		parts = append(parts, body)
	}
	var desc string
	for _, kv := range kvPairs {
		if kv.k == "description" || kv.k == "summary" {
			desc = kv.v
			break
		}
	}
	return &DeclarativeFormattedDoc{
		Title:       SanitizeScrapedMetadataField(title, 512),
		Description: SanitizeScrapedMetadataField(desc, 512),
		Markdown:    strings.TrimSpace(strings.Join(parts, "\n\n")),
	}
}

var _ = io.EOF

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
