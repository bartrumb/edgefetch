// Package websearch holds everything about web-search providers that is not I/O: the provider manifests
// (providers/*.yaml, compiled to providers/compiled.json), request building, reply parsing and result cleanup.
//
// Both hubs use it. The self-hosted Go hub sends the requests itself; the Cloudflare Worker reaches BuildRequest and
// ParseReply through the WASM engine and only performs the HTTPS call (or the Workers AI binding call) with the secret
// attached. A new HTTP search provider is a YAML file, not code.
package websearch

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
)

//go:embed providers/compiled.json
var compiledProviders []byte

// Spec is one provider manifest (internal/adaptercompile checks it).
type Spec struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Secret       string       `json:"secret,omitempty"`
	Auth         *AuthSpec    `json:"auth,omitempty"`
	Request      RequestSpec  `json:"request"`
	Response     ResponseSpec `json:"response"`
	Cost         CostSpec     `json:"cost"`
	Capabilities Capabilities `json:"capabilities"`
}

// AuthSpec says which header carries the secret, and with what prefix ("Bearer ").
type AuthSpec struct {
	Header string `json:"header"`
	Prefix string `json:"prefix,omitempty"`
}

// RequestSpec is the request template.
type RequestSpec struct {
	Method                 string             `json:"method"`
	URL                    string             `json:"url"`
	TimeoutMs              int                `json:"timeoutMs"`
	MinGapMs               int                `json:"minGapMs"`
	Query                  QueryRules         `json:"query"`
	Params                 []ParamSpec        `json:"params"`
	RetryWithoutOptionalOn []int              `json:"retryWithoutOptionalOn,omitempty"`
	Count                  *CountSpec         `json:"count,omitempty"`
	TimeRange              map[string]string  `json:"timeRange,omitempty"`
	Vars                   map[string]VarSpec `json:"vars,omitempty"`
	Binding                string             `json:"binding,omitempty"`
}

// QueryRules adapt the query text to a provider's limits.
type QueryRules struct {
	SiteFromSingleIncludeDomain bool `json:"siteFromSingleIncludeDomain,omitempty"`
	MaxWords                    int  `json:"maxWords,omitempty"`
	MaxChars                    int  `json:"maxChars,omitempty"`
}

// ParamSpec is one query-string parameter (GET) or JSON body field (POST). Value is a literal, a placeholder string
// ("{query}", "{count}", "{var.x}", …) or, for POST, a nested map of those. A placeholder that resolves to nothing
// drops the parameter.
type ParamSpec struct {
	Name     string `json:"name"`
	Value    any    `json:"value"`
	Optional bool   `json:"optional,omitempty"`
	Rest     bool   `json:"rest,omitempty"`
	Binding  bool   `json:"binding,omitempty"`
	// JSONOnly parameters are left out of the HTML-fallback request (for example SearXNG's format=json).
	JSONOnly bool `json:"jsonOnly,omitempty"`
}

// CountSpec clamps the {count} placeholder.
type CountSpec struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// VarSpec validates one operator-supplied variable (a base URL, an account id, an engine name).
type VarSpec struct {
	Required        bool `json:"required,omitempty"`
	RequiredForRest bool `json:"requiredForRest,omitempty"`
	HTTPBase        bool `json:"httpBase,omitempty"`
	// List accepts several base URLs separated by ";": replicas tried in order.
	List    bool     `json:"list,omitempty"`
	Pattern string   `json:"pattern,omitempty"`
	Enum    []string `json:"enum,omitempty"`
	Default string   `json:"default,omitempty"`
}

// ResponseSpec maps a reply onto hits.
type ResponseSpec struct {
	Lists               []ListSpec `json:"lists"`
	MaxItemsPerCount    int        `json:"maxItemsPerCount,omitempty"`
	RetryAfterBodyField string     `json:"retryAfterBodyField,omitempty"`
	// HTMLFallback names the HTML results parser used when JSON is unavailable ("searxng", "searxng-images").
	HTMLFallback string `json:"htmlFallback,omitempty"`
}

// ListSpec is one list (or single object) of results in the reply.
type ListSpec struct {
	Path            pathList `json:"path"`
	Single          bool     `json:"single,omitempty"`
	URL             string   `json:"url"`
	Title           string   `json:"title,omitempty"`
	Snippet         string   `json:"snippet,omitempty"`
	ExtraSnippets   string   `json:"extraSnippets,omitempty"`
	Compose         bool     `json:"compose,omitempty"`
	Dates           []string `json:"dates,omitempty"`
	SnippetMaxChars int      `json:"snippetMaxChars,omitempty"`
	FetchURL        *bool    `json:"fetchUrl,omitempty"`
	ImageURL        string   `json:"imageUrl,omitempty"`
	ThumbnailURL    string   `json:"thumbnailUrl,omitempty"`
	ImageWidth      string   `json:"imageWidth,omitempty"`
	ImageHeight     string   `json:"imageHeight,omitempty"`
	Resolution      string   `json:"resolution,omitempty"`
	ImageFormat     string   `json:"imageFormat,omitempty"`
	Source          string   `json:"source,omitempty"`
}

// CostSpec is the provider's list price per request, used for telemetry (an estimate, not a bill).
type CostSpec struct {
	USDPerRequest float64 `json:"usdPerRequest"`
	Basis         string  `json:"basis"`
}

// Capabilities drive routing: whether a provider can honor domain and time filters, and how fresh its index is.
type Capabilities struct {
	// DomainFilter is "native" (an include/exclude parameter), "site" (a site: operator) or "none".
	DomainFilter string `json:"domainFilter"`
	TimeRange    bool   `json:"timeRange"`
	// Freshness is "high", "normal" or "low".
	Freshness string `json:"freshness"`
}

// pathList accepts one dotted path or a list of alternatives (the first that resolves wins).
type pathList []string

func (p *pathList) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*p = pathList{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*p = many
	return nil
}

var (
	loadOnce sync.Once
	specs    map[string]*Spec
	order    []string
	loadErr  error
)

func load() {
	var doc struct {
		Version   int    `json:"version"`
		Providers []Spec `json:"providers"`
	}
	if err := json.Unmarshal(compiledProviders, &doc); err != nil {
		loadErr = fmt.Errorf("websearch: compiled providers: %w", err)
		return
	}
	specs = make(map[string]*Spec, len(doc.Providers))
	for i := range doc.Providers {
		s := &doc.Providers[i]
		specs[s.ID] = s
		order = append(order, s.ID)
	}
	slices.Sort(order)
}

// Lookup returns the manifest for a provider id.
func Lookup(id string) (*Spec, bool) {
	loadOnce.Do(load)
	s, ok := specs[id]
	return s, ok
}

// IDs lists the known provider ids, sorted.
func IDs() []string {
	loadOnce.Do(load)
	return slices.Clone(order)
}
