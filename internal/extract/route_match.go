package extract

import (
	"net/url"
	"strings"
)

// matchDeclarativeRoute tries a route's match rules on a URL. It returns the values the rules capture, which fill the
// {name} placeholders of the twin URL and of the page template. rawParts are the escaped path segments without empty ones.
//
// diagnoseDeclarativeRouteMatch explains a failed match and must check in the same order.
func matchDeclarativeRoute(spec DeclarativeMatchSpec, u *url.URL, host string, rawParts []string) (map[string]string, bool) {
	if !hostMatchesRoute(spec, host) || !pathMatchesRoute(spec, u.Path) {
		return nil, false
	}
	parts := rawParts
	if spec.OptionalLeadingLocale && len(parts) >= 2 && isLocaleSegmentGo(parts[0]) {
		parts = parts[1:]
	}
	if !segmentsMatchRoute(spec, parts) {
		return nil, false
	}
	if len(spec.AnyOf) > 0 {
		return matchAnyRoute(spec, u, host, parts)
	}

	params := routeParams{
		"host":   host,
		"origin": "https://" + host,
	}
	for k, v := range spec.Defaults {
		params[k] = v
	}
	if params.captureHost(spec, host) &&
		params.captureJoinedPath(spec, parts) &&
		(spec.SplitOnSegment == nil || params.captureSplitPath(spec.SplitOnSegment, parts)) &&
		(spec.ScanSegment == nil || params.captureScannedSegment(spec.ScanSegment, parts)) &&
		params.capturePathSegments(spec, parts) &&
		params.captureQuery(spec.QueryParams, u) &&
		params.derive(spec.DerivedParams) {
		return params, true
	}
	return nil, false
}

func hostMatchesRoute(spec DeclarativeMatchSpec, host string) bool {
	if len(spec.Hosts) > 0 && !matchesAnyHostPattern(host, spec.Hosts) {
		return false
	}
	return !matchesAnyHostPattern(host, spec.ExcludeHosts) &&
		(!spec.SocrataHost || isLikelySocrataHostGo(host))
}

func matchesAnyHostPattern(host string, patterns []string) bool {
	for _, p := range patterns {
		if matchesHostPatternLinearGo(host, p) {
			return true
		}
	}
	return false
}

func pathMatchesRoute(spec DeclarativeMatchSpec, path string) bool {
	if spec.PathPrefix != "" || spec.PathSuffix != "" {
		lower := strings.ToLower(path)
		if !strings.HasPrefix(lower, strings.ToLower(spec.PathPrefix)) || !strings.HasSuffix(lower, strings.ToLower(spec.PathSuffix)) {
			return false
		}
	}
	if len(spec.PathEquals) > 0 && !containsFold(spec.PathEquals, path) {
		return false
	}
	return !spec.ArcgisRestLayer || isArcgisRestLayerPathGo(path)
}

func containsFold(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}

// segmentsMatchRoute checks the rules that look at path segments without capturing anything.
func segmentsMatchRoute(spec DeclarativeMatchSpec, parts []string) bool {
	if spec.MinSegments != nil && len(parts) < *spec.MinSegments {
		return false
	}
	if spec.MaxSegments != nil && len(parts) > *spec.MaxSegments {
		return false
	}
	if len(spec.ReservedFirstSegment) > 0 && len(parts) > 0 && containsFold(spec.ReservedFirstSegment, unescapeOrKeep(parts[0])) {
		return false
	}
	if len(spec.ExcludeSegmentSuffixes) > 0 {
		for _, part := range parts {
			seg := strings.ToLower(unescapeOrKeep(part))
			for _, suffix := range spec.ExcludeSegmentSuffixes {
				if strings.HasSuffix(seg, strings.ToLower(suffix)) {
					return false
				}
			}
		}
	}
	return true
}

func unescapeOrKeep(part string) string {
	if seg, err := url.PathUnescape(part); err == nil {
		return seg
	}
	return part
}

// matchAnyRoute returns the captures of the first alternative that matches.
func matchAnyRoute(spec DeclarativeMatchSpec, u *url.URL, host string, parts []string) (map[string]string, bool) {
	for _, alternative := range spec.AnyOf {
		params, ok := matchDeclarativeRoute(alternative, u, host, parts)
		if !ok {
			continue
		}
		for k, v := range spec.Defaults {
			if _, exists := params[k]; !exists {
				params[k] = v
			}
		}
		return params, true
	}
	return nil, false
}

// routeParams are the values captured so far. Each capture method returns false when its rule does not match.
type routeParams map[string]string

func (p routeParams) captureHost(spec DeclarativeMatchSpec, host string) bool {
	if rule := spec.HostSubdomain; rule != nil {
		sub, ok := subdomainOf(host, rule.Suffix)
		if !ok {
			return false
		}
		if rule.StripOptional2LetterRegion {
			if dot := strings.LastIndexByte(sub, '.'); dot > 0 && len(sub)-dot-1 == 2 {
				sub = sub[:dot]
			}
		}
		if !validateDeclarativeParam(sub, "alnum_dash", nil, rule.Reserved, 1, 80) {
			return false
		}
		p[rule.Param] = sub
	}
	if rule := spec.HostMap; rule != nil {
		if rule.StripWww {
			host = strings.TrimPrefix(host, "www.")
		}
		mapped := rule.Exact[host]
		if mapped == "" && rule.SuffixSubdomain != "" {
			if sub, ok := subdomainOf(host, rule.SuffixSubdomain); ok && validateDeclarativeParam(sub, "pkg", nil, nil, 1, 80) {
				mapped = sub
			}
		}
		if mapped == "" {
			return false
		}
		p[rule.Param] = mapped
	}
	return true
}

// subdomainOf returns the part of host before suffix, such as "shop" for shop.example.com and ".example.com".
func subdomainOf(host, suffix string) (string, bool) {
	sub, ok := strings.CutSuffix(host, strings.ToLower(suffix))
	return sub, ok && sub != ""
}

func (p routeParams) captureJoinedPath(spec DeclarativeMatchSpec, parts []string) bool {
	if spec.AllSegmentsCharset != "" {
		if len(parts) == 0 {
			return false
		}
		segs := make([]string, len(parts))
		for i, part := range parts {
			seg, err := url.PathUnescape(part)
			if err != nil || !validateDeclarativeParam(seg, spec.AllSegmentsCharset, nil, nil, 1, 160) {
				return false
			}
			segs[i] = seg
		}
		p["joinedPath"] = strings.Join(segs, "/")
	}
	return spec.PathContainsSegment == "" || segmentIndexFold(parts, spec.PathContainsSegment) >= 0
}

func segmentIndexFold(parts []string, want string) int {
	for i, part := range parts {
		if seg, err := url.PathUnescape(part); err == nil && strings.EqualFold(seg, want) {
			return i
		}
	}
	return -1
}

// captureSplitPath captures the paths on both sides of a separator segment, such as the group and the file in
// /group/project/-/blob/main/dir/file.go.
func (p routeParams) captureSplitPath(rule *DeclarativeSplitSegmentSpec, parts []string) bool {
	at := -1
	for i, part := range parts {
		if seg, err := url.PathUnescape(part); err == nil && seg == rule.Delimiter {
			at = i
			break
		}
	}
	if at < max(rule.LeftMinSegs, 1) || !p.captureSubpath(rule.LeftParam, parts[:at]) {
		return false
	}
	right := parts[at+1:]
	if rule.AfterLiteral != "" {
		if len(right) == 0 {
			return false
		}
		if seg, err := url.PathUnescape(right[0]); err != nil || seg != rule.AfterLiteral {
			return false
		}
		right = right[1:]
	}
	if len(right) == 0 || (rule.TailParam != "" && len(right) < 2) {
		return false
	}
	return (rule.RightParam == "" || p.captureSubpath(rule.RightParam, right)) &&
		(rule.TailParam == "" || p.captureSubpath(rule.TailParam, right[1:]))
}

func (p routeParams) captureSubpath(name string, parts []string) bool {
	segs := make([]string, len(parts))
	for i, part := range parts {
		seg, err := url.PathUnescape(part)
		if err != nil || seg == "" {
			return false
		}
		segs[i] = seg
	}
	path := strings.Join(segs, "/")
	if !isValidSafeSubpath(path) {
		return false
	}
	p[name] = path
	return true
}

// captureScannedSegment captures one segment wherever it stands in the path, such as an id that follows "reviews".
func (p routeParams) captureScannedSegment(rule *DeclarativeScanSegmentSpec, parts []string) bool {
	part, ok := findScannedSegment(rule, parts)
	if !ok {
		return false
	}
	seg, err := url.PathUnescape(part)
	if err != nil || !hasRequiredPrefix(rule, seg) {
		return false
	}
	return p.capture(rule.Param, trimAffixesFold(seg, rule.StripPrefix, rule.StripSuffix), rule.Transform, func(v string) bool {
		return validateDeclarativeParam(v, rule.Charset, nil, nil, rule.MinLen, rule.MaxLen)
	})
}

func findScannedSegment(rule *DeclarativeScanSegmentSpec, parts []string) (string, bool) {
	last := len(parts) - 1
	switch {
	case rule.LastOrBeforeLiteral != "":
		if last >= 0 {
			if seg, _ := url.PathUnescape(parts[last]); strings.EqualFold(seg, rule.LastOrBeforeLiteral) {
				last--
			}
		}
		if last < 0 {
			return "", false
		}
		return parts[last], true
	case rule.AfterLiteral != "":
		if last < 0 {
			return "", false
		}
		i := segmentIndexFold(parts[:last], rule.AfterLiteral)
		if i < 0 {
			return "", false
		}
		return parts[i+1], true
	}
	for i := range parts {
		part := parts[i]
		if rule.ScanLast {
			part = parts[last-i]
		}
		seg, err := url.PathUnescape(part)
		if err == nil && hasRequiredPrefix(rule, seg) && validateDeclarativeParam(seg, rule.Charset, nil, nil, rule.MinLen, rule.MaxLen) {
			return part, true
		}
	}
	return "", false
}

func hasRequiredPrefix(rule *DeclarativeScanSegmentSpec, seg string) bool {
	prefix := rule.StripPrefix
	return !rule.RequirePrefix ||
		(prefix != "" && len(seg) > len(prefix) && strings.EqualFold(seg[:len(prefix)], prefix))
}

// trimAffixesFold removes a prefix and a suffix once each, in any letter case.
func trimAffixesFold(s, prefix, suffix string) string {
	if prefix != "" && len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		s = s[len(prefix):]
	}
	if suffix != "" && len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix) {
		s = s[:len(s)-len(suffix)]
	}
	return s
}

// capture stores a value that passes valid, after its transform. Removing dashes can leave too little of a value, so
// that result is checked again.
func (p routeParams) capture(name, val, transform string, valid func(string) bool) bool {
	if !valid(val) {
		return false
	}
	out := applyParamTransformGo(val, transform)
	if transform == "strip_dashes" && !valid(out) {
		return false
	}
	p[name] = out
	return true
}

func (p routeParams) capturePathSegments(spec DeclarativeMatchSpec, parts []string) bool {
	rules := spec.PathSegments
	if rules == nil {
		return spec.ExactSegments == nil || spec.ExactSegments.Count == nil || len(parts) == *spec.ExactSegments.Count
	}
	required := 0
	for _, rule := range rules {
		if rule.IsLiteral || !rule.ParamSpec.Optional {
			required++
		}
	}
	if len(parts) < required {
		return false
	}
	last := len(rules) - 1
	greedy := last >= 0 && !rules[last].IsLiteral && rules[last].ParamSpec.Greedy
	exact := spec.ExactSegments == nil || spec.ExactSegments.Bool
	if exact && !greedy && len(parts) > len(rules) {
		return false
	}

	for i, rule := range rules {
		if i >= len(parts) {
			if !rule.IsLiteral && rule.ParamSpec.Optional {
				continue
			}
			return false
		}
		part := parts[i]
		if greedy && i == last {
			part = strings.Join(parts[i:], "/")
		}
		seg, err := url.PathUnescape(part)
		if err != nil {
			return false
		}
		if rule.IsLiteral {
			if seg != rule.Literal {
				return false
			}
			continue
		}
		param := rule.ParamSpec
		seg = trimAffixesFold(seg, param.StripPrefix, param.StripSuffix)
		if !p.capture(param.Param, seg, param.Transform, func(v string) bool {
			return validateDeclarativeParam(v, param.Charset, param.AllowValues, param.Reserved, param.MinLen, param.MaxLen)
		}) {
			return false
		}
	}
	return true
}

func (p routeParams) captureQuery(rules []DeclarativeQueryParamSpec, u *url.URL) bool {
	if len(rules) == 0 {
		return true
	}
	query := u.Query()
	for _, rule := range rules {
		val, ok := singleQueryValue(query, rule)
		if !ok {
			return false
		}
		if val == "" {
			if !rule.Optional {
				return false
			}
			if rule.Default != "" {
				p[rule.Param] = rule.Default
			}
			continue
		}
		if !validQueryValue(query, rule, val) {
			return false
		}
		if rule.Charset == "cpsc_query_term" {
			val = strings.TrimSpace(val)
		}
		out := applyParamTransformGo(val, rule.Transform)
		if rule.Transform == "strip_dashes" && !validateDeclarativeParam(out, rule.Charset, rule.AllowValues, nil, rule.MinLen, rule.MaxLen) {
			return false
		}
		p[rule.Param] = out
	}
	return true
}

func validQueryValue(query url.Values, rule DeclarativeQueryParamSpec, val string) bool {
	if rule.Charset == "prismic_single_doc_query" {
		return validatePrismicSingleDocQueryParam(val, rule.AllowValues, rule.MinLen, rule.MaxLen, hasExactPageSize1(query))
	}
	return validateDeclarativeParam(val, rule.Charset, rule.AllowValues, nil, rule.MinLen, rule.MaxLen)
}

// singleQueryValue returns the value of a query parameter under any of its names, in any letter case. ok is false when
// the URL gives it more than once, because it is unclear which value the site uses.
func singleQueryValue(query url.Values, rule DeclarativeQueryParamSpec) (val string, ok bool) {
	names := rule.Names
	if len(names) == 0 && rule.Name != "" {
		names = []string{rule.Name}
	}
	found := 0
	for name, vals := range query {
		if len(vals) > 0 && containsFold(names, name) {
			val = vals[0]
			found += len(vals)
		}
	}
	return val, found <= 1
}

func (p routeParams) derive(rules map[string]DeclarativeDerivedParamSpec) bool {
	for name, rule := range rules {
		v := applyParamTransformGo(p[rule.FromParam], rule.Transform)
		if v == "" {
			// An empty value would leave a hole in the twin URL; let a later route match instead.
			return false
		}
		p[name] = v
	}
	return true
}
