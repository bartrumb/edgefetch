package adaptercompile

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// placeholderPattern finds {query}, {count} and {var.baseUrl} in a provider's request.
var placeholderPattern = regexp.MustCompile(`\{([A-Za-z0-9_.-]+)\}`)

// requestPlaceholders are the values that internal/websearch fills into a request, besides {var.<name>}.
var requestPlaceholders = words("query count timeRange includeDomains excludeDomains country COUNTRY language category")

// checkProvider reports what is wrong with one search provider manifest.
func (p *problems) checkProvider() {
	tree, err := decodeTree(p.file.Manifest)
	if err != nil {
		p.add("", "%v", err)
		return
	}
	if strings.ContainsFunc(string(p.file.Manifest), func(r rune) bool { return r > 0x7e }) {
		p.add("", "non-ASCII text outside comments")
	}
	p.checkShape("", tree, providerType, rule{})
	if p.any() {
		return
	}
	m := tree.(*object)
	if want := m.text("id") + ".yaml"; p.file.Label != want {
		p.add("id", "file name must be %s", want)
	}
	if strings.TrimSpace(m.text("name")) == "" {
		p.add("name", "name is required")
	}
	if m.has("secret") != m.has("auth") {
		p.add("", "secret and auth need each other")
	}
	if strings.ContainsAny(m.child("auth").text("prefix"), "\r\n") {
		p.add("auth.prefix", "must be a single-line string")
	}
	request := m.child("request")
	p.checkRequest(request)

	response := m.child("response")
	if response.has("htmlFallback") && request.text("method") != "GET" {
		p.add("response.htmlFallback", "needs a GET request")
	}
	cost := m.child("cost")
	if usd, err := cost.vals["usdPerRequest"].(json.Number).Float64(); err != nil || usd < 0 || usd > 1 {
		p.add("cost.usdPerRequest", "must be a number in 0..1")
	}
	if strings.TrimSpace(cost.text("basis")) == "" {
		p.add("cost.basis", "cost.basis is required")
	}
	if m.child("capabilities").vals["timeRange"] != request.has("timeRange") {
		p.add("capabilities.timeRange", "must match whether request.timeRange is set")
	}
}

func (p *problems) checkRequest(r *object) {
	vars := r.child("vars")
	url := r.text("url")
	p.checkPlaceholders("request.url", url, vars)
	for _, name := range placeholdersIn(url) {
		if !strings.HasPrefix(name, "var.") {
			p.add("request.url", "may only use {var.*} placeholders")
		}
	}
	// A name may be sent twice only when one entry is for the REST call and the other for the Workers AI binding.
	scopes := map[string][]string{}
	for i, param := range r.objects("params") {
		at, name, scope := indexed("request.params", i), param.text("name"), "both"
		if param.vals["binding"] == true && param.vals["rest"] == true {
			p.add(at, "cannot set both binding and rest on the same param")
		}
		for _, only := range words("binding rest") {
			if param.vals[only] != true {
				continue
			}
			scope = only
			if !r.has("binding") {
				p.add(at, "rest/binding needs request.binding")
			}
		}
		if used := scopes[name]; slices.Contains(used, scope) || slices.Contains(used, "both") || (scope == "both" && len(used) > 0) {
			p.add(at, "duplicate param %q", name)
		}
		scopes[name] = append(scopes[name], scope)
		if _, nested := param.vals["value"].(*object); nested && r.text("method") == "GET" {
			p.add(at, "GET params must be scalar")
		}
		p.checkPlaceholders(at+".value", param.vals["value"], vars)
	}
	if count := r.child("count"); count != nil && intOf(count, "max") < intOf(count, "min") {
		p.add("request.count", "needs min <= max")
	}
	if vars == nil {
		return
	}
	for _, name := range vars.keys {
		at, v := "request.vars."+name, vars.child(name)
		if v.has("list") && (v.vals["list"] != true || v.vals["httpBase"] != true) {
			p.add(at+".list", "must be true and needs httpBase")
		}
		if !v.has("pattern") {
			continue
		}
		pattern := v.text("pattern")
		if _, err := regexp.Compile(pattern); err != nil {
			p.add(at+".pattern", "is not a valid regex: %v", err)
		}
		if !strings.HasPrefix(pattern, "^") || !strings.HasSuffix(pattern, "$") {
			p.add(at+".pattern", "must be anchored")
		}
	}
}

func placeholdersIn(s string) []string {
	var names []string
	for _, m := range placeholderPattern.FindAllStringSubmatch(s, -1) {
		names = append(names, m[1])
	}
	return names
}

// checkPlaceholders checks the {placeholders} in a parameter value, which may be a nested map.
func (p *problems) checkPlaceholders(path string, value any, vars *object) {
	switch v := value.(type) {
	case string:
		for _, name := range placeholdersIn(v) {
			if variable, ok := strings.CutPrefix(name, "var."); ok {
				if !vars.has(variable) {
					p.add(path, "{%s} names an undeclared var", name)
				}
			} else if !slices.Contains(requestPlaceholders, name) {
				p.add(path, "unknown placeholder {%s}%s", name, didYouMean(name, requestPlaceholders))
			}
		}
	case *object:
		for _, k := range v.keys {
			p.checkText(joinPath(path, k), k, rule{pattern: identifier})
			p.checkPlaceholders(joinPath(path, k), v.vals[k], vars)
		}
	case []any:
		p.add(path, "list values are not supported (use {includeDomains} / {excludeDomains})")
	case nil:
		p.add(path, "unsupported value type")
	}
}

// intOf returns the whole number at key, or 0.
func intOf(o *object, key string) int {
	n := 0
	_, _ = fmt.Sscan(fmt.Sprint(o.vals[key]), &n)
	return n
}
