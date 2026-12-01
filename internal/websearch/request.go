package websearch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Input is one provider call: the query and the caller's filters, plus operator variables (a SearXNG base URL, a
// Cloudflare account id, …). Secrets never appear here; the caller attaches them to the request it sends.
type Input struct {
	Query          string            `json:"query"`
	Count          int               `json:"count"`
	TimeRange      string            `json:"timeRange,omitempty"`
	IncludeDomains []string          `json:"includeDomains,omitempty"`
	ExcludeDomains []string          `json:"excludeDomains,omitempty"`
	Country        string            `json:"country,omitempty"`
	Language       string            `json:"language,omitempty"`
	Category       string            `json:"category,omitempty"`
	Vars           map[string]string `json:"vars,omitempty"`
	// UseBinding builds the Workers AI binding call (request.binding) instead of the REST request.
	UseBinding bool `json:"useBinding,omitempty"`
}

// Request is a ready-to-send provider call without its secret.
type Request struct {
	Provider string            `json:"provider"`
	Method   string            `json:"method"`
	URL      string            `json:"url,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
	Body     string            `json:"body,omitempty"`
	// RetryURL / RetryBody repeat the request without its optional parameters, for a reply status in RetryOn.
	RetryURL  string `json:"retryUrl,omitempty"`
	RetryBody string `json:"retryBody,omitempty"`
	RetryOn   []int  `json:"retryOn,omitempty"`
	// SecretEnv names the environment variable holding the key; send it in SecretHeader as SecretPrefix+value.
	SecretEnv    string `json:"secretEnv,omitempty"`
	SecretHeader string `json:"secretHeader,omitempty"`
	SecretPrefix string `json:"secretPrefix,omitempty"`
	TimeoutMs    int    `json:"timeoutMs"`
	MinGapMs     int    `json:"minGapMs"`
	// Binding names the Workers AI method to call with BindingBody instead of sending an HTTP request.
	Binding     string         `json:"binding,omitempty"`
	BindingBody map[string]any `json:"bindingBody,omitempty"`
	// Skip is true when the query is empty after the provider's query rules; the provider is not called.
	Skip bool `json:"skip,omitempty"`
	// HTMLURL is the request for the provider's HTML results page (JSON-only parameters left out), used when the JSON
	// reply is refused or unparseable; parse it with ParseHTMLReply.
	HTMLURL string `json:"htmlUrl,omitempty"`
	// Replicas are the same request against each configured replica, in order (the first equals URL / Body). Send to
	// the next on a transport error or a 5xx.
	Replicas []Replica `json:"replicas,omitempty"`
}

// Replica is one replica's request.
type Replica struct {
	URL       string `json:"url"`
	Body      string `json:"body,omitempty"`
	RetryURL  string `json:"retryUrl,omitempty"`
	RetryBody string `json:"retryBody,omitempty"`
	HTMLURL   string `json:"htmlUrl,omitempty"`
}

// ErrUnknownProvider is returned for a provider id with no manifest.
var ErrUnknownProvider = errors.New("websearch: unknown provider")

var (
	reInlineSite  = regexp.MustCompile(`(?i)\bsite:`)
	rePlaceholder = regexp.MustCompile(`\{([A-Za-z.]+)\}`)
)

// NormalizeTimeRange maps "d"/"day", "w"/"week", "m"/"month", "y"/"year" to the long form; anything else is "".
func NormalizeTimeRange(tr string) string {
	switch strings.ToLower(strings.TrimSpace(tr)) {
	case "day", "d":
		return "day"
	case "week", "w":
		return "week"
	case "month", "m":
		return "month"
	case "year", "y":
		return "year"
	}
	return ""
}

// HasInlineSite reports whether the query already carries a site: operator.
func HasInlineSite(query string) bool { return reInlineSite.MatchString(query) }

// BuildRequest returns the request for one provider call.
func BuildRequest(id string, in Input) (*Request, error) {
	spec, ok := Lookup(id)
	if !ok {
		return nil, fmt.Errorf("%w %q", ErrUnknownProvider, id)
	}
	r := &spec.Request
	query := applyQueryRules(r.Query, strings.TrimSpace(in.Query), in.IncludeDomains)
	out := &Request{Provider: id, Method: r.Method, TimeoutMs: r.TimeoutMs, MinGapMs: r.MinGapMs}
	if query == "" {
		out.Skip = true
		return out, nil
	}
	useBinding := in.UseBinding && r.Binding != ""
	vars, lists, err := resolveVars(r.Vars, in.Vars, useBinding)
	if err != nil {
		return nil, fmt.Errorf("websearch: %s: %w", id, err)
	}
	ctx := &fillContext{spec: spec, in: in, query: query, vars: vars}

	if useBinding {
		body := map[string]any{}
		for _, p := range r.Params {
			if p.Rest {
				continue
			}
			if v, ok := ctx.fill(p.Value); ok {
				body[p.Name] = v
			}
		}
		out.Binding = r.Binding
		out.BindingBody = body
		return out, nil
	}

	if spec.Secret != "" && spec.Auth != nil {
		out.SecretEnv, out.SecretHeader, out.SecretPrefix = spec.Secret, spec.Auth.Header, spec.Auth.Prefix
	}
	out.Headers = map[string]string{"accept": "application/json"}
	if r.Method == "POST" {
		out.Headers["content-type"] = "application/json"
	}
	full, plain, htmlQuery, hasOptional, err := ctx.render(r.Method)
	if err != nil {
		return nil, fmt.Errorf("websearch: %s: %w", id, err)
	}
	if hasOptional && len(r.RetryWithoutOptionalOn) > 0 {
		out.RetryOn = slices.Clone(r.RetryWithoutOptionalOn)
	}
	// One replica per value of a list var (SEARXNG_URL "a;b"), else one.
	replicaVars := []map[string]string{vars}
	for name, values := range lists {
		replicaVars = replicaVars[:0]
		for _, v := range values {
			m := maps.Clone(vars)
			m[name] = v
			replicaVars = append(replicaVars, m)
		}
	}
	for _, rv := range replicaVars {
		ctx.vars = rv
		base, err := ctx.fillURL(r.URL)
		if err != nil {
			return nil, fmt.Errorf("websearch: %s: %w", id, err)
		}
		rep := Replica{}
		if r.Method == "GET" {
			rep.URL = joinQuery(base, full)
			if spec.Response.HTMLFallback != "" {
				rep.HTMLURL = joinQuery(base, htmlQuery)
			}
		} else {
			rep.URL, rep.Body = base, full
		}
		if out.RetryOn != nil {
			if r.Method == "GET" {
				rep.RetryURL = joinQuery(base, plain)
			} else {
				rep.RetryURL, rep.RetryBody = base, plain
			}
		}
		out.Replicas = append(out.Replicas, rep)
	}
	first := out.Replicas[0]
	out.URL, out.Body, out.RetryURL, out.RetryBody, out.HTMLURL = first.URL, first.Body, first.RetryURL, first.RetryBody, first.HTMLURL
	if len(out.Replicas) == 1 {
		out.Replicas = nil
	}
	return out, nil
}

func applyQueryRules(rules QueryRules, q string, include []string) string {
	if rules.SiteFromSingleIncludeDomain && len(include) == 1 && !HasInlineSite(q) && q != "" {
		q = "site:" + include[0] + " " + q
	}
	if rules.MaxWords > 0 {
		words := strings.Fields(q)
		q = strings.Join(words[:min(len(words), rules.MaxWords)], " ")
	}
	if rules.MaxChars > 0 && utf8.RuneCountInString(q) > rules.MaxChars {
		q = string([]rune(q)[:rules.MaxChars])
	}
	return q
}

func resolveVars(specs map[string]VarSpec, given map[string]string, useBinding bool) (map[string]string, map[string][]string, error) {
	out := make(map[string]string, len(specs))
	lists := map[string][]string{}
	names := make([]string, 0, len(specs))
	for n := range specs {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, name := range names {
		vs := specs[name]
		v := strings.TrimSpace(given[name])
		if vs.List && strings.Contains(v, ";") {
			var values []string
			for _, part := range strings.Split(v, ";") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				clean, err := httpBase(part)
				if err != nil {
					return nil, nil, fmt.Errorf("invalid %s", name)
				}
				values = append(values, clean)
			}
			if len(values) == 0 {
				return nil, nil, fmt.Errorf("missing %s", name)
			}
			out[name] = values[0]
			if len(values) > 1 {
				lists[name] = values
			}
			continue
		}
		if len(vs.Enum) > 0 && !slices.Contains(vs.Enum, strings.ToLower(v)) {
			v = ""
		} else if len(vs.Enum) > 0 {
			v = strings.ToLower(v)
		}
		if v != "" && vs.Pattern != "" && !regexp.MustCompile(vs.Pattern).MatchString(v) {
			if vs.Required || (vs.RequiredForRest && !useBinding) {
				return nil, nil, fmt.Errorf("invalid %s", name)
			}
			v = ""
		}
		if v != "" && vs.HTTPBase {
			clean, err := httpBase(v)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid %s", name)
			}
			v = clean
		}
		if v == "" {
			v = vs.Default
		}
		if v == "" && (vs.Required || (vs.RequiredForRest && !useBinding)) {
			return nil, nil, fmt.Errorf("missing %s", name)
		}
		out[name] = v
	}
	return out, lists, nil
}

// httpBase validates an operator base URL (http or https with a host) and strips its query, fragment and trailing
// slash. Userinfo is kept: an operator may put SearXNG basic-auth credentials in SEARXNG_URL (spans strip them).
func httpBase(v string) (string, error) {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", errors.New("invalid base url")
	}
	u.RawQuery, u.Fragment = "", ""
	return strings.TrimRight(u.String(), "/"), nil
}

type fillContext struct {
	spec  *Spec
	in    Input
	query string
	vars  map[string]string
}

func (c *fillContext) count() int {
	n := c.in.Count
	if cs := c.spec.Request.Count; cs != nil {
		n = min(cs.Max, max(cs.Min, n))
	}
	return n
}

// placeholder resolves one whole-value placeholder to a typed value; ok=false drops the parameter.
func (c *fillContext) placeholder(name string) (any, bool) {
	switch name {
	case "query":
		return c.query, c.query != ""
	case "count":
		return c.count(), true
	case "timeRange":
		v := c.spec.Request.TimeRange[NormalizeTimeRange(c.in.TimeRange)]
		return v, v != ""
	case "includeDomains":
		return slices.Clone(c.in.IncludeDomains), len(c.in.IncludeDomains) > 0
	case "excludeDomains":
		return slices.Clone(c.in.ExcludeDomains), len(c.in.ExcludeDomains) > 0
	case "country":
		v := strings.ToLower(strings.TrimSpace(c.in.Country))
		return v, v != ""
	case "COUNTRY":
		v := strings.ToUpper(strings.TrimSpace(c.in.Country))
		return v, v != ""
	case "language":
		v := strings.ToLower(strings.TrimSpace(c.in.Language))
		return v, v != ""
	case "category":
		v := strings.TrimSpace(c.in.Category)
		return v, v != ""
	}
	if v, ok := strings.CutPrefix(name, "var."); ok {
		s := c.vars[v]
		return s, s != ""
	}
	return nil, false
}

func (c *fillContext) fill(value any) (any, bool) {
	switch t := value.(type) {
	case string:
		if m := rePlaceholder.FindStringSubmatch(t); m != nil && m[0] == t {
			return c.placeholder(m[1])
		}
		missing := false
		s := rePlaceholder.ReplaceAllStringFunc(t, func(ph string) string {
			v, ok := c.placeholder(ph[1 : len(ph)-1])
			if !ok {
				missing = true
				return ""
			}
			return fmt.Sprint(v)
		})
		return s, !missing && s != ""
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, v := range t {
			if fv, ok := c.fill(v); ok {
				out[k] = fv
			}
		}
		return out, len(out) > 0
	default:
		return t, t != nil
	}
}

func (c *fillContext) fillURL(tmpl string) (string, error) {
	var missing string
	s := rePlaceholder.ReplaceAllStringFunc(tmpl, func(ph string) string {
		v, ok := c.placeholder(ph[1 : len(ph)-1])
		if !ok {
			missing = ph
			return ""
		}
		return fmt.Sprint(v)
	})
	if missing != "" {
		return "", fmt.Errorf("url needs %s", missing)
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return "", errors.New("invalid url")
	}
	return s, nil
}

// render returns the query string (GET) or JSON body (POST), with and without optional parameters.
func (c *fillContext) render(method string) (full, plain, html string, hasOptional bool, err error) {
	type kv struct {
		name     string
		value    any
		optional bool
		jsonOnly bool
	}
	var fields []kv
	for _, p := range c.spec.Request.Params {
		if p.Binding {
			continue
		}
		if v, ok := c.fill(p.Value); ok {
			fields = append(fields, kv{p.Name, v, p.Optional, p.JSONOnly})
			hasOptional = hasOptional || p.Optional
		}
	}
	encode := func(withOptional, withJSONOnly bool) (string, error) {
		if method == "GET" {
			var parts []string
			for _, f := range fields {
				if (f.optional && !withOptional) || (f.jsonOnly && !withJSONOnly) {
					continue
				}
				parts = append(parts, url.QueryEscape(f.name)+"="+url.QueryEscape(fmt.Sprint(f.value)))
			}
			return strings.Join(parts, "&"), nil
		}
		// Ordered JSON object: fields stay in manifest order.
		var b bytes.Buffer
		b.WriteByte('{')
		n := 0
		for _, f := range fields {
			if f.optional && !withOptional {
				continue
			}
			k, _ := json.Marshal(f.name)
			v, err := json.Marshal(f.value)
			if err != nil {
				return "", err
			}
			if n > 0 {
				b.WriteByte(',')
			}
			b.Write(k)
			b.WriteByte(':')
			b.Write(v)
			n++
		}
		b.WriteByte('}')
		return b.String(), nil
	}
	if full, err = encode(true, true); err != nil {
		return "", "", "", false, err
	}
	if plain, err = encode(false, true); err != nil {
		return "", "", "", false, err
	}
	if html, err = encode(false, false); err != nil {
		return "", "", "", false, err
	}
	return full, plain, html, hasOptional, nil
}

func joinQuery(base, query string) string {
	if query == "" {
		return base
	}
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	return base + sep + query
}
