package dsl

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Batch 39 bounds for relational `source.json.resolveRefs`, recursive `collections[].treeWalk`,
// collection `join`, `urlQuery` scalar step, and scoped `selectAll` `dlKv` / `cssAllAttr` field readers.
const (
	MaxResolveRefs     = 4
	MaxResolveRefPaths = 6
	MaxResolveRefKeys  = 4

	MaxTreeWalkDepth        = 24
	DefaultTreeWalkDepth    = 12
	DefaultTreeWalkNodes    = 250
	MaxTreeWalkRootPaths    = 8
	MaxTreeWalkSkipKeys     = 16
	MaxTreeWalkSkipPrefixes = 8

	MaxURLQueryEntries = 16
	MaxURLQueryKeyLen  = 128
)

// ResolveRefSpec hydrates foreign-key references in Stage 1 JSON payloads against an indexed object pool
// (e.g. JSON:API `included[]` resources or sibling product `images[]` referenced by `image_id` / `variant_ids[]`).
type ResolveRefSpec struct {
	ScopePaths        []string       `json:"scopePaths,omitempty"`        // dot-paths on rootObj yielding scope object(s); default ["."]
	PoolPath          string         `json:"poolPath,omitempty"`          // dot-path on rootObj to pool []any (mutually exclusive with PoolField)
	PoolField         string         `json:"poolField,omitempty"`         // dot-path on each scope object to pool []any
	PoolWhere         *ConditionSpec `json:"poolWhere,omitempty"`         // optional filter condition evaluated on each pool object before indexing
	PoolKeyFields     []string       `json:"poolKeyFields,omitempty"`     // 1..4 scalar dot-paths on pool item (mutually exclusive with PoolArrayKeyField)
	PoolArrayKeyField string         `json:"poolArrayKeyField,omitempty"` // scalar-array dot-path on pool item (e.g. "variant_ids")
	TargetFields      []string       `json:"targetFields"`                // 1..6 dot-paths on scope object to ref object or []any of ref objects
	RefKeyFields      []string       `json:"refKeyFields"`                // 1..4 scalar dot-paths on each ref object
	IntoField         string         `json:"intoField,omitempty"`         // writes []any of matched pool objects onto scopeObj[IntoField]
	TargetIntoField   string         `json:"targetIntoField,omitempty"`   // writes matched pool object onto each refObj[TargetIntoField]
	IgnoreCase        bool           `json:"ignoreCase,omitempty"`        // ASCII-lowercase keys when indexing and matching
}

// TreeWalkSpec flattens a bounded recursive JSON object hierarchy into rows annotated with `_key`, `_path`, and `_depth`.
type TreeWalkSpec struct {
	RootPaths        []string `json:"rootPaths,omitempty"`        // candidate dot-paths on rootObj (default ["."])
	MaxDepth         int      `json:"maxDepth,omitempty"`         // 0..16 (default 12)
	MaxNodes         int      `json:"maxNodes,omitempty"`         // 0..MaxCollectionItems (default 250)
	IncludeRoot      bool     `json:"includeRoot,omitempty"`      // visit/emit walk root at depth 0
	ChildrenKey      string   `json:"childrenKey,omitempty"`      // optional child-map container key (e.g. ":items")
	OrderKey         string   `json:"orderKey,omitempty"`         // optional string-array key ordering ChildrenKey (e.g. ":itemsOrder")
	WalkObjectFields bool     `json:"walkObjectFields,omitempty"` // traverse direct object-valued properties in sorted key order
	WalkArrays       bool     `json:"walkArrays,omitempty"`       // when WalkObjectFields is true, also descend into array-valued properties
	SkipKeys         []string `json:"skipKeys,omitempty"`         // exact keys skipped during WalkObjectFields
	SkipKeyPrefixes  []string `json:"skipKeyPrefixes,omitempty"`  // key prefixes skipped during WalkObjectFields
	RequireKey       string   `json:"requireKey,omitempty"`       // emit only visited nodes where node[RequireKey] is non-nil/truthy
}

// CollectionJoinSpec left-joins a collection against another declared collection by key or regex-captured key.
type CollectionJoinSpec struct {
	FromCollection string `json:"fromCollection"`       // declared right-side collection name
	KeyField       string `json:"keyField"`             // dot-path on left row
	ForeignField   string `json:"foreignField"`         // dot-path on right row (scalar or []any of scalars)
	KeyPattern     string `json:"keyPattern,omitempty"` // optional RE2 pattern; capture group 1 (or 0) extracts key
	IgnoreCase     bool   `json:"ignoreCase,omitempty"` // case-insensitive key match
	IntoField      string `json:"intoField"`            // target identifier on cloned left row
}

// CSSAllAttrSpec extracts an attribute across multiple matching descendants of a `selectAll` node.
// When Join is empty, it writes `[]any` of non-empty trimmed attribute strings; when Join is set, it joins them.
type CSSAllAttrSpec struct {
	Selector string `json:"selector"`
	Attr     string `json:"attr"`
	Limit    int    `json:"limit,omitempty"`
	Dedupe   *bool  `json:"dedupe,omitempty"`
	Join     string `json:"join,omitempty"`
}

var strictJSONErrKeys = []string{
	"error", "errors", "errorMessages", "error_message", "errorMessage",
	"errorCode", "error-code", "error_description", "developer-message",
	"fault", "exception",
}

var strictJSONStatusKeys = []string{
	"error_code", "statusCode", "status_code", "HTTP_status_code",
	"status-code", "status", "code",
}

// CheckStrictJSONError evaluates `guard.rejectStrictJsonError`: unconditionally rejects REST error envelopes
// (`success == false`, truthy/non-empty error keys, numeric status/code >= 400, or `code` starting with `rest_`)
// even when sibling payload fields exist.
func CheckStrictJSONError(rootObj map[string]any) bool {
	if rootObj == nil {
		return true
	}
	if b, ok := rootObj["success"].(bool); ok && !b {
		return true
	}
	for _, k := range strictJSONErrKeys {
		v, exists := rootObj[k]
		if !exists || v == nil {
			continue
		}
		switch tv := v.(type) {
		case string:
			if strings.TrimSpace(tv) != "" {
				return true
			}
		case bool:
			if tv {
				return true
			}
		case []any:
			if len(tv) > 0 {
				return true
			}
		case map[string]any:
			if len(tv) > 0 {
				return true
			}
		default:
			if k == "errorCode" || k == "error-code" {
				if f, ok := ValueToFloat(tv); ok && f != 0 {
					return true
				}
			}
		}
	}
	for _, sk := range strictJSONStatusKeys {
		v, exists := rootObj[sk]
		if !exists || v == nil {
			continue
		}
		if f, ok := ValueToFloat(v); ok && f >= 400 {
			return true
		}
	}
	if codeStr := strings.TrimSpace(ScalarToString(rootObj["code"])); strings.HasPrefix(codeStr, "rest_") {
		return true
	}
	return false
}

var rePublicHTTPSMdImage = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\r\n]+)\)`)

func isStrictPublicHTTPSAssetURL(raw string, hooks *SanitizerHooks) bool {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 2048 || strings.IndexByte(s, '\\') >= 0 {
		return false
	}
	for _, r := range s {
		if r <= 0x20 || (r >= 0x7f && r <= 0x9f) {
			return false
		}
	}
	cand := s
	if strings.HasPrefix(s, "//") {
		if strings.HasPrefix(s, "///") {
			return false
		}
		cand = "https:" + s
	} else if len(s) < 8 || !strings.EqualFold(s[:8], "https://") {
		return false
	}
	u, err := url.Parse(cand)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return false
	}
	if port := u.Port(); port != "" && port != "443" {
		return false
	}
	u.Scheme = "https"
	u.Host = strings.ToLower(u.Hostname())
	return isSafePublicHTTPSURL(u.String(), hooks)
}

func filterPublicHTTPSMarkdownImages(md string, hooks *SanitizerHooks) string {
	if md == "" || !strings.Contains(md, "![") {
		return md
	}
	return rePublicHTTPSMdImage.ReplaceAllStringFunc(md, func(full string) string {
		sub := rePublicHTTPSMdImage.FindStringSubmatch(full)
		if len(sub) < 3 {
			return full
		}
		trimmed := strings.TrimSpace(sub[2])
		var rawDest string
		if strings.HasPrefix(trimmed, "<") {
			if gt := strings.IndexByte(trimmed, '>'); gt > 0 {
				rawDest = strings.TrimSpace(trimmed[1:gt])
			} else {
				rawDest = strings.TrimSpace(trimmed[1:])
			}
		} else if fields := strings.Fields(trimmed); len(fields) > 0 {
			rawDest = fields[0]
		}
		if isStrictPublicHTTPSAssetURL(rawDest, hooks) {
			return full
		}
		return ""
	})
}

// ValidateURLQueryStep checks `op: "urlQuery"` and rejects `key`/`ifAbsent` on other step ops.
// Mirrored by validateUrlQueryStepV2 in hub/scripts/adapter-schema-and-docs.mjs.
func ValidateURLQueryStep(st StepSpec) string {
	if st.Op != "urlQuery" {
		if st.Key != "" || st.IfAbsent {
			return "key and ifAbsent are only valid on op urlQuery"
		}
		return ""
	}
	switch st.Mode {
	case "get":
		if strings.TrimSpace(st.Key) == "" || len(st.Key) > MaxURLQueryKeyLen {
			return fmt.Sprintf("urlQuery.key must be 1..%d bytes for mode get", MaxURLQueryKeyLen)
		}
		if len(st.Map) > 0 || len(st.Values) > 0 || st.IfAbsent {
			return "urlQuery mode get cannot set map, values or ifAbsent"
		}
	case "set":
		if len(st.Map) == 0 || len(st.Map) > MaxURLQueryEntries {
			return fmt.Sprintf("urlQuery.map must have 1..%d entries for mode set", MaxURLQueryEntries)
		}
		for _, k := range sortedMapKeys(st.Map) {
			if strings.TrimSpace(k) == "" || len(k) > MaxURLQueryKeyLen || len(st.Map[k]) > MaxScalarArgBytes {
				return fmt.Sprintf("urlQuery.map keys must be 1..%d bytes and values <= %d bytes", MaxURLQueryKeyLen, MaxScalarArgBytes)
			}
		}
		if st.Key != "" || len(st.Values) > 0 {
			return "urlQuery mode set cannot set key or values"
		}
	case "delete":
		if len(st.Values) == 0 || len(st.Values) > MaxURLQueryEntries {
			return fmt.Sprintf("urlQuery.values must have 1..%d keys for mode delete", MaxURLQueryEntries)
		}
		for _, v := range st.Values {
			if strings.TrimSpace(v) == "" || len(v) > MaxURLQueryKeyLen {
				return fmt.Sprintf("urlQuery.values entries must be 1..%d bytes", MaxURLQueryKeyLen)
			}
		}
		if st.Key != "" || len(st.Map) > 0 || st.IfAbsent {
			return "urlQuery mode delete cannot set key, map or ifAbsent"
		}
	default:
		return "urlQuery.mode must be get, set or delete"
	}
	return ""
}

func evalURLQueryStep(raw string, st StepSpec, varLookup func(string) string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		if st.Mode == "get" {
			return capScalarOutput(st.Default)
		}
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		if st.Mode == "get" {
			return capScalarOutput(st.Default)
		}
		return ""
	}
	q := u.Query()
	switch st.Mode {
	case "get":
		v := q.Get(st.Key)
		if v == "" {
			return capScalarOutput(st.Default)
		}
		return capScalarOutput(v)
	case "set":
		for _, k := range sortedMapKeys(st.Map) {
			if st.IfAbsent && q.Has(k) {
				continue
			}
			val := expandPlainTemplate(st.Map[k], varLookup)
			if val == "" {
				continue
			}
			q.Set(k, val)
		}
		u.RawQuery = q.Encode()
		return capScalarOutput(u.String())
	case "delete":
		for _, k := range st.Values {
			q.Del(k)
		}
		u.RawQuery = q.Encode()
		return capScalarOutput(u.String())
	default:
		return ""
	}
}

// ValidateResolveRefs validates `source.json.resolveRefs` (`""` when valid or empty).
// Mirrored by validateJsonResolveRefsV2 in hub/scripts/adapter-schema-and-docs.mjs.
func ValidateResolveRefs(refs []ResolveRefSpec) string {
	const base = "source.json.resolveRefs"
	if len(refs) > MaxResolveRefs {
		return fmt.Sprintf("%s: at most %d entries", base, MaxResolveRefs)
	}
	checkPlainPath := func(ctx, p string, maxLen int) string {
		if strings.TrimSpace(p) == "" || len(p) > maxLen {
			return fmt.Sprintf("%s must be 1..%d chars", ctx, maxLen)
		}
		if PathHasFanOut(p) {
			return ctx + " must not fan out ([*])"
		}
		return ""
	}
	for i, r := range refs {
		ctx := fmt.Sprintf("%s[%d]", base, i)
		if len(r.ScopePaths) > MaxResolveRefPaths {
			return fmt.Sprintf("%s.scopePaths: at most %d paths", ctx, MaxResolveRefPaths)
		}
		for si, sp := range r.ScopePaths {
			if msg := checkPlainPath(fmt.Sprintf("%s.scopePaths[%d]", ctx, si), sp, MaxHTMLFragmentPathLen); msg != "" {
				return msg
			}
		}
		hasPoolPath := r.PoolPath != ""
		hasPoolField := r.PoolField != ""
		if hasPoolPath == hasPoolField {
			return ctx + ": set exactly one of poolPath or poolField"
		}
		if hasPoolPath {
			if msg := checkPlainPath(ctx+".poolPath", r.PoolPath, MaxHTMLFragmentPathLen); msg != "" {
				return msg
			}
		} else {
			if msg := checkPlainPath(ctx+".poolField", r.PoolField, MaxHTMLFragmentPathLen); msg != "" {
				return msg
			}
		}
		hasPoolKeys := len(r.PoolKeyFields) > 0
		hasPoolArrKey := r.PoolArrayKeyField != ""
		if hasPoolKeys == hasPoolArrKey {
			return ctx + ": set either poolKeyFields or poolArrayKeyField"
		}
		if hasPoolKeys {
			if len(r.PoolKeyFields) > MaxResolveRefKeys {
				return fmt.Sprintf("%s.poolKeyFields: at most %d keys", ctx, MaxResolveRefKeys)
			}
			for ki, pk := range r.PoolKeyFields {
				if msg := checkPlainPath(fmt.Sprintf("%s.poolKeyFields[%d]", ctx, ki), pk, 128); msg != "" {
					return msg
				}
			}
			if len(r.RefKeyFields) != len(r.PoolKeyFields) {
				return ctx + ".refKeyFields must have the same length as poolKeyFields"
			}
		} else {
			if msg := checkPlainPath(ctx+".poolArrayKeyField", r.PoolArrayKeyField, 128); msg != "" {
				return msg
			}
			if len(r.RefKeyFields) != 1 {
				return ctx + ".refKeyFields must have 1 entry when poolArrayKeyField is set"
			}
		}
		for ri, rk := range r.RefKeyFields {
			if msg := checkPlainPath(fmt.Sprintf("%s.refKeyFields[%d]", ctx, ri), rk, 128); msg != "" {
				return msg
			}
		}
		if len(r.TargetFields) == 0 || len(r.TargetFields) > MaxResolveRefPaths {
			return fmt.Sprintf("%s.targetFields: needs 1..%d paths", ctx, MaxResolveRefPaths)
		}
		for ti, tf := range r.TargetFields {
			if msg := checkPlainPath(fmt.Sprintf("%s.targetFields[%d]", ctx, ti), tf, MaxHTMLFragmentPathLen); msg != "" {
				return msg
			}
		}
		hasInto := r.IntoField != ""
		hasTargetInto := r.TargetIntoField != ""
		if hasInto == hasTargetInto {
			return ctx + ": set exactly one of intoField or targetIntoField"
		}
		fieldName := r.IntoField
		fieldCtx := ctx + ".intoField"
		if hasTargetInto {
			fieldName = r.TargetIntoField
			fieldCtx = ctx + ".targetIntoField"
		}
		if !validHTMLFragmentName(fieldName) {
			return fmt.Sprintf("%s: must be an identifier of at most %d chars", fieldCtx, MaxHTMLFragmentNameLen)
		}
	}
	return ""
}

func compositeRefKey(obj map[string]any, fields []string, ignoreCase bool) (string, bool) {
	if len(fields) == 0 {
		return "", false
	}
	if len(fields) == 1 {
		v := strings.TrimSpace(ScalarToString(GetByDotPath(obj, fields[0])))
		if v == "" {
			return "", false
		}
		if ignoreCase {
			v = asciiLowerString(v)
		}
		return v, true
	}
	var sb strings.Builder
	for i, f := range fields {
		v := strings.TrimSpace(ScalarToString(GetByDotPath(obj, f)))
		if v == "" {
			return "", false
		}
		if ignoreCase {
			v = asciiLowerString(v)
		}
		if i > 0 {
			sb.WriteByte(0)
		}
		sb.WriteString(v)
	}
	return sb.String(), true
}

func buildResolveRefPoolIndex(poolArr []any, r ResolveRefSpec) map[string]map[string]any {
	if len(poolArr) == 0 {
		return nil
	}
	capPool := minInt(len(poolArr), MaxCollectionItems)
	idx := make(map[string]map[string]any, capPool)
	for _, el := range poolArr[:capPool] {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		if r.PoolWhere != nil && !evalConditionAny(*r.PoolWhere, m, m, nil, 0) {
			continue
		}
		if r.PoolArrayKeyField != "" {
			arr, okA := GetByDotPath(m, r.PoolArrayKeyField).([]any)
			if !okA {
				continue
			}
			capKeys := minInt(len(arr), MaxCollectionItems)
			for _, kv := range arr[:capKeys] {
				ks := strings.TrimSpace(ScalarToString(kv))
				if ks == "" {
					continue
				}
				if r.IgnoreCase {
					ks = asciiLowerString(ks)
				}
				idx[ks] = m
			}
			continue
		}
		if k, okK := compositeRefKey(m, r.PoolKeyFields, r.IgnoreCase); okK {
			idx[k] = m
		}
	}
	return idx
}

func applyResolveRefs(rootObj map[string]any, refs []ResolveRefSpec) map[string]any {
	if len(refs) == 0 || rootObj == nil {
		return rootObj
	}
	clonedRoot := make(map[string]any, len(rootObj)+2)
	for k, v := range rootObj {
		clonedRoot[k] = v
	}
	rootObj = clonedRoot

	capRefs := minInt(len(refs), MaxResolveRefs)
	for i := 0; i < capRefs; i++ {
		r := refs[i]
		var globalIdx map[string]map[string]any
		if r.PoolPath != "" {
			if poolArr, okA := GetByDotPath(rootObj, r.PoolPath).([]any); okA {
				globalIdx = buildResolveRefPoolIndex(poolArr, r)
			}
		}

		scopePaths := r.ScopePaths
		if len(scopePaths) == 0 {
			scopePaths = []string{"."}
		}
		for _, sp := range scopePaths[:minInt(len(scopePaths), MaxResolveRefPaths)] {
			if sp == "." || sp == "" {
				rootObj = resolveRefsOnScopeObject(rootObj, r, globalIdx)
				continue
			}
			if strings.ContainsAny(sp, ".[") {
				// Multi-segment scope path: resolve parent object and final key.
				lastDot := strings.LastIndexByte(sp, '.')
				if lastDot <= 0 || lastDot == len(sp)-1 {
					continue
				}
				parent, okP := GetByDotPath(rootObj, sp[:lastDot]).(map[string]any)
				if !okP {
					continue
				}
				leafKey := sp[lastDot+1:]
				parent[leafKey] = resolveRefsAtScopeValue(parent[leafKey], r, globalIdx)
				continue
			}
			if curVal, exists := rootObj[sp]; exists && curVal != nil {
				rootObj[sp] = resolveRefsAtScopeValue(curVal, r, globalIdx)
			}
		}
	}
	return rootObj
}

func resolveRefsAtScopeValue(val any, r ResolveRefSpec, globalIdx map[string]map[string]any) any {
	switch tv := val.(type) {
	case map[string]any:
		return resolveRefsOnScopeObject(tv, r, globalIdx)
	case []any:
		capItems := minInt(len(tv), MaxCollectionItems)
		out := make([]any, len(tv))
		copy(out, tv)
		for i := 0; i < capItems; i++ {
			if obj, ok := out[i].(map[string]any); ok {
				out[i] = resolveRefsOnScopeObject(obj, r, globalIdx)
			}
		}
		return out
	default:
		return val
	}
}

func resolveRefsOnScopeObject(scopeObj map[string]any, r ResolveRefSpec, globalIdx map[string]map[string]any) map[string]any {
	idx := globalIdx
	if r.PoolField != "" {
		if poolArr, okA := GetByDotPath(scopeObj, r.PoolField).([]any); okA {
			idx = buildResolveRefPoolIndex(poolArr, r)
		}
	}
	if len(idx) == 0 {
		return scopeObj
	}

	if r.IntoField != "" {
		var resolved []any
		for _, tf := range r.TargetFields[:minInt(len(r.TargetFields), MaxResolveRefPaths)] {
			rawTarget := GetByDotPath(scopeObj, tf)
			hadRefs := false
			switch tv := rawTarget.(type) {
			case map[string]any:
				if len(tv) > 0 {
					hadRefs = true
				}
				if k, okK := compositeRefKey(tv, r.RefKeyFields, r.IgnoreCase); okK {
					if hit, okH := idx[k]; okH {
						resolved = []any{hit}
					}
				}
			case []any:
				if len(tv) > 0 {
					hadRefs = true
				}
				capT := minInt(len(tv), MaxCollectionItems)
				for _, el := range tv[:capT] {
					refObj, okO := el.(map[string]any)
					if !okO {
						continue
					}
					if k, okK := compositeRefKey(refObj, r.RefKeyFields, r.IgnoreCase); okK {
						if hit, okH := idx[k]; okH {
							resolved = append(resolved, hit)
						}
					}
				}
			}
			if hadRefs || len(resolved) > 0 {
				break
			}
		}
		if len(resolved) == 0 {
			return scopeObj
		}
		cp := make(map[string]any, len(scopeObj)+1)
		for k, v := range scopeObj {
			cp[k] = v
		}
		cp[r.IntoField] = resolved
		return cp
	}

	// TargetIntoField: annotate matching ref objects inside the first existing TargetFields array/object.
	for _, tf := range r.TargetFields[:minInt(len(r.TargetFields), MaxResolveRefPaths)] {
		if strings.ContainsAny(tf, ".[") {
			continue
		}
		rawTarget, exists := scopeObj[tf]
		if !exists || rawTarget == nil {
			continue
		}
		switch tv := rawTarget.(type) {
		case map[string]any:
			if k, okK := compositeRefKey(tv, r.RefKeyFields, r.IgnoreCase); okK {
				if hit, okH := idx[k]; okH {
					refCopy := make(map[string]any, len(tv)+1)
					for fk, fv := range tv {
						refCopy[fk] = fv
					}
					refCopy[r.TargetIntoField] = hit
					scopeCopy := make(map[string]any, len(scopeObj))
					for sk, sv := range scopeObj {
						scopeCopy[sk] = sv
					}
					scopeCopy[tf] = refCopy
					return scopeCopy
				}
			}
		case []any:
			capT := minInt(len(tv), MaxCollectionItems)
			changed := false
			arrCopy := make([]any, len(tv))
			copy(arrCopy, tv)
			for j := 0; j < capT; j++ {
				refObj, okO := arrCopy[j].(map[string]any)
				if !okO {
					continue
				}
				if k, okK := compositeRefKey(refObj, r.RefKeyFields, r.IgnoreCase); okK {
					if hit, okH := idx[k]; okH {
						refCopy := make(map[string]any, len(refObj)+1)
						for fk, fv := range refObj {
							refCopy[fk] = fv
						}
						refCopy[r.TargetIntoField] = hit
						arrCopy[j] = refCopy
						changed = true
					}
				}
			}
			if changed {
				scopeCopy := make(map[string]any, len(scopeObj))
				for sk, sv := range scopeObj {
					scopeCopy[sk] = sv
				}
				scopeCopy[tf] = arrCopy
				return scopeCopy
			}
		}
	}
	return scopeObj
}

// ValidateTreeWalk validates `collections.<name>.treeWalk` (`""` when valid or nil).
// Mirrored by validateTreeWalkV2 in hub/scripts/adapter-schema-and-docs.mjs.
func ValidateTreeWalk(name string, cp CollectionPipelineSpec) string {
	tw := cp.TreeWalk
	if tw == nil {
		return ""
	}
	base := "collections." + name + ".treeWalk"
	if len(tw.RootPaths) > MaxTreeWalkRootPaths {
		return fmt.Sprintf("%s.rootPaths has %d paths (max %d)", base, len(tw.RootPaths), MaxTreeWalkRootPaths)
	}
	for i, rp := range tw.RootPaths {
		if strings.TrimSpace(rp) == "" || len(rp) > MaxHTMLFragmentPathLen {
			return fmt.Sprintf("%s.rootPaths[%d] must be 1..%d chars", base, i, MaxHTMLFragmentPathLen)
		}
		if PathHasFanOut(rp) {
			return fmt.Sprintf("%s.rootPaths[%d] must not fan out ([*])", base, i)
		}
	}
	if tw.MaxDepth < 0 || tw.MaxDepth > MaxTreeWalkDepth {
		return fmt.Sprintf("%s.maxDepth (%d) out of range 0..%d", base, tw.MaxDepth, MaxTreeWalkDepth)
	}
	if tw.MaxNodes < 0 || tw.MaxNodes > MaxCollectionItems {
		return fmt.Sprintf("%s.maxNodes (%d) out of range 0..%d", base, tw.MaxNodes, MaxCollectionItems)
	}
	if tw.ChildrenKey == "" && !tw.WalkObjectFields {
		return base + " requires childrenKey or walkObjectFields"
	}
	if tw.WalkArrays && !tw.WalkObjectFields {
		return base + ".walkArrays requires walkObjectFields"
	}
	if len(tw.ChildrenKey) > 64 || (tw.ChildrenKey != "" && strings.TrimSpace(tw.ChildrenKey) == "") {
		return base + ".childrenKey must be 1..64 chars when set"
	}
	if tw.OrderKey != "" {
		if tw.ChildrenKey == "" {
			return base + ".orderKey requires childrenKey"
		}
		if strings.TrimSpace(tw.OrderKey) == "" || len(tw.OrderKey) > 64 {
			return base + ".orderKey must be 1..64 chars"
		}
	}
	if len(tw.SkipKeys) > MaxTreeWalkSkipKeys {
		return fmt.Sprintf("%s.skipKeys has %d entries (max %d)", base, len(tw.SkipKeys), MaxTreeWalkSkipKeys)
	}
	for i, sk := range tw.SkipKeys {
		if sk == "" || len(sk) > 64 {
			return fmt.Sprintf("%s.skipKeys[%d] must be 1..64 chars", base, i)
		}
	}
	if len(tw.SkipKeyPrefixes) > MaxTreeWalkSkipPrefixes {
		return fmt.Sprintf("%s.skipKeyPrefixes has %d entries (max %d)", base, len(tw.SkipKeyPrefixes), MaxTreeWalkSkipPrefixes)
	}
	for i, sp := range tw.SkipKeyPrefixes {
		if sp == "" || len(sp) > 32 {
			return fmt.Sprintf("%s.skipKeyPrefixes[%d] must be 1..32 chars", base, i)
		}
	}
	if len(tw.RequireKey) > 64 || (tw.RequireKey != "" && strings.TrimSpace(tw.RequireKey) == "") {
		return base + ".requireKey must be 1..64 chars when set"
	}
	if cp.AsArray || cp.ScalarRows || cp.TupleRows != nil {
		return base + " cannot be combined with asArray, scalarRows or tupleRows"
	}
	return ""
}

func evalTreeWalk(rootObj map[string]any, tw *TreeWalkSpec, emitStopCap int) []map[string]any {
	if tw == nil || rootObj == nil {
		return nil
	}
	start := rootObj
	if len(tw.RootPaths) > 0 {
		matched := false
		for _, rp := range tw.RootPaths[:minInt(len(tw.RootPaths), MaxTreeWalkRootPaths)] {
			if rp == "." {
				start = rootObj
				matched = true
				break
			}
			if sub, ok := GetByDotPath(rootObj, rp).(map[string]any); ok && sub != nil {
				start = sub
				matched = true
				break
			}
		}
		if !matched {
			return nil
		}
	}
	maxDepth := tw.MaxDepth
	if maxDepth <= 0 || maxDepth > MaxTreeWalkDepth {
		maxDepth = DefaultTreeWalkDepth
	}
	maxNodes := tw.MaxNodes
	if maxNodes <= 0 {
		maxNodes = DefaultTreeWalkNodes
	}
	if maxNodes > MaxCollectionItems {
		maxNodes = MaxCollectionItems
	}
	maxEmit := MaxCollectionItems
	if emitStopCap > 0 && emitStopCap < maxEmit {
		maxEmit = emitStopCap
	}

	skipExact := make(map[string]bool, len(tw.SkipKeys)+2)
	for _, sk := range tw.SkipKeys {
		skipExact[sk] = true
	}
	if tw.ChildrenKey != "" {
		skipExact[tw.ChildrenKey] = true
	}
	if tw.OrderKey != "" {
		skipExact[tw.OrderKey] = true
	}

	var out []map[string]any
	visited := 0

	shouldEmit := func(node map[string]any) bool {
		if tw.RequireKey == "" {
			return true
		}
		m, isM := node[tw.RequireKey].(map[string]any)
		return isM && m != nil
	}

	emitNode := func(node map[string]any, key, path string, depth int) {
		if !shouldEmit(node) || len(out) >= maxEmit {
			return
		}
		cp := make(map[string]any, len(node)+3)
		for k, v := range node {
			cp[k] = v
		}
		cp["_key"] = key
		cp["_path"] = path
		cp["_depth"] = strconv.Itoa(depth)
		out = append(out, cp)
	}

	var walk func(node map[string]any, key, path string, depth int, isRoot bool)
	walk = func(node map[string]any, key, path string, depth int, isRoot bool) {
		if node == nil || depth > maxDepth || visited >= maxNodes || len(out) >= maxEmit {
			return
		}
		visited++
		if !isRoot || tw.IncludeRoot {
			emitNode(node, key, path, depth)
			if len(out) >= maxEmit {
				return
			}
		}

		if tw.ChildrenKey != "" {
			if itemsMap, okI := node[tw.ChildrenKey].(map[string]any); okI && len(itemsMap) > 0 {
				seenChild := make(map[string]bool, len(itemsMap))
				var ordered []string
				if tw.OrderKey != "" {
					if ordArr, okO := node[tw.OrderKey].([]any); okO {
						for _, rawK := range ordArr[:minInt(len(ordArr), MaxCollectionItems)] {
							ks, okS := rawK.(string)
							if okS && ks != "" && !seenChild[ks] {
								if _, exists := itemsMap[ks]; exists {
									seenChild[ks] = true
									ordered = append(ordered, ks)
								}
							}
						}
					}
				}
				for _, remK := range sortedMapKeys(itemsMap) {
					if !seenChild[remK] {
						ordered = append(ordered, remK)
					}
				}
				for _, ck := range ordered {
					if visited >= maxNodes || len(out) >= maxEmit {
						return
					}
					if childObj, okC := itemsMap[ck].(map[string]any); okC {
						nextPath := ck
						if path != "" {
							nextPath = path + "." + ck
						}
						walk(childObj, ck, nextPath, depth+1, false)
					}
				}
			}
		}

		if tw.WalkObjectFields {
			for _, fk := range sortedMapKeys(node) {
				if visited >= maxNodes || len(out) >= maxEmit {
					return
				}
				if skipExact[fk] {
					continue
				}
				skipPfx := false
				for _, pfx := range tw.SkipKeyPrefixes {
					if pfx != "" && strings.HasPrefix(fk, pfx) {
						skipPfx = true
						break
					}
				}
				if skipPfx {
					continue
				}
				if childObj, okC := node[fk].(map[string]any); okC {
					nextPath := fk
					if path != "" {
						nextPath = path + "." + fk
					}
					walk(childObj, fk, nextPath, depth+1, false)
				} else if tw.WalkArrays {
					if childArr, okA := node[fk].([]any); okA {
						var walkArr func(arr []any, arrKey, arrPath string, arrDepth int)
						walkArr = func(arr []any, arrKey, arrPath string, arrDepth int) {
							if arrDepth > maxDepth {
								return
							}
							for idx, elem := range arr {
								if visited >= maxNodes || len(out) >= maxEmit {
									return
								}
								idxStr := strconv.Itoa(idx)
								elemPath := arrPath + "." + idxStr
								if elemObj, okEO := elem.(map[string]any); okEO {
									walk(elemObj, arrKey, elemPath, arrDepth, false)
								} else if nestedArr, okNA := elem.([]any); okNA {
									walkArr(nestedArr, arrKey, elemPath, arrDepth+1)
								}
							}
						}
						basePath := fk
						if path != "" {
							basePath = path + "." + fk
						}
						walkArr(childArr, fk, basePath, depth+1)
					}
				}
			}
		}
	}

	walk(start, "", "", 0, true)
	return out
}

// ValidateCollectionJoin validates `collections.<name>.join` (`""` when valid or nil).
// Mirrored by validateCollectionJoinV2 in hub/scripts/adapter-schema-and-docs.mjs.
func ValidateCollectionJoin(name string, j *CollectionJoinSpec, cols map[string]CollectionPipelineSpec) string {
	if j == nil {
		return ""
	}
	base := "collections." + name + ".join"
	if strings.TrimSpace(j.FromCollection) == "" {
		return base + ".fromCollection is required"
	}
	if j.FromCollection == name {
		return base + ".fromCollection cannot reference itself"
	}
	if _, ok := cols[j.FromCollection]; !ok {
		return fmt.Sprintf("%s.fromCollection %q is not a declared collection", base, j.FromCollection)
	}
	if strings.TrimSpace(j.KeyField) == "" || len(j.KeyField) > MaxHTMLFragmentPathLen || PathHasFanOut(j.KeyField) {
		return fmt.Sprintf("%s.keyField must be a plain path of 1..%d chars", base, MaxHTMLFragmentPathLen)
	}
	if strings.TrimSpace(j.ForeignField) == "" || len(j.ForeignField) > MaxHTMLFragmentPathLen || PathHasFanOut(j.ForeignField) {
		return fmt.Sprintf("%s.foreignField must be a plain path of 1..%d chars", base, MaxHTMLFragmentPathLen)
	}
	if j.KeyPattern != "" {
		if _, err := compileStepRegex(j.KeyPattern, false); err != nil {
			return fmt.Sprintf("%s.keyPattern: %v", base, err)
		}
	}
	if !validHTMLFragmentName(j.IntoField) {
		return fmt.Sprintf("%s.intoField must be an identifier of at most %d chars", base, MaxHTMLFragmentNameLen)
	}
	return ""
}

func extractJoinKeyFromScalar(raw string, re *regexp.Regexp, ignoreCase bool) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if re != nil {
		if len(s) > MaxRegexInputBytes {
			s = s[:MaxRegexInputBytes]
		}
		m := re.FindStringSubmatch(s)
		if len(m) == 0 {
			return ""
		}
		if len(m) >= 2 {
			s = strings.TrimSpace(m[1])
		} else {
			s = strings.TrimSpace(m[0])
		}
		if s == "" {
			return ""
		}
	}
	if ignoreCase {
		s = asciiLowerString(s)
	}
	return s
}

func applyCollectionJoin(rows []map[string]any, rootObj map[string]any, j *CollectionJoinSpec) []map[string]any {
	if j == nil || len(rows) == 0 || rootObj == nil {
		return rows
	}
	rightArr, okR := rootObj[j.FromCollection].([]any)
	if !okR || len(rightArr) == 0 {
		return rows
	}
	var re *regexp.Regexp
	if j.KeyPattern != "" {
		var err error
		re, err = compileStepRegex(j.KeyPattern, false)
		if err != nil {
			return rows
		}
	}
	capR := minInt(len(rightArr), MaxCollectionItems)
	rightIdx := make(map[string]map[string]any, capR)
	for _, el := range rightArr[:capR] {
		rm, okM := el.(map[string]any)
		if !okM {
			continue
		}
		fv := GetByDotPath(rm, j.ForeignField)
		switch tv := fv.(type) {
		case []any:
			for _, item := range tv[:minInt(len(tv), 64)] {
				if k := extractJoinKeyFromScalar(ScalarToString(item), re, j.IgnoreCase); k != "" {
					if _, exists := rightIdx[k]; !exists {
						rightIdx[k] = rm
					}
					break
				}
			}
		default:
			if k := extractJoinKeyFromScalar(ScalarToString(fv), re, j.IgnoreCase); k != "" {
				if _, exists := rightIdx[k]; !exists {
					rightIdx[k] = rm
				}
			}
		}
	}
	if len(rightIdx) == 0 {
		return rows
	}
	capL := minInt(len(rows), MaxCollectionItems)
	out := make([]map[string]any, 0, capL)
	for _, lr := range rows[:capL] {
		k := extractJoinKeyFromScalar(ScalarToString(GetByDotPath(lr, j.KeyField)), re, j.IgnoreCase)
		if k != "" {
			if hit, okH := rightIdx[k]; okH {
				cp := make(map[string]any, len(lr)+1)
				for fk, fv := range lr {
					cp[fk] = fv
				}
				cp[j.IntoField] = hit
				out = append(out, cp)
				continue
			}
		}
		out = append(out, lr)
	}
	return out
}

// ValidateSelectAllStructuredFields checks `dlKv` and `cssAllAttr` on `selectAll` fields (`""` when valid).
// Mirrored by validateSelectAllStructuredFieldsV2 in hub/scripts/adapter-schema-and-docs.mjs.
func ValidateSelectAllStructuredFields(sa HTMLSelectAllSpec) string {
	for _, name := range sortedMapKeys(sa.Fields) {
		fs := sa.Fields[name]
		otherReaders := len(fs.CSSText) > 0 || fs.CSSAttr != nil || fs.CSSAllText != nil || len(fs.CSSHTMLToMd) > 0 || fs.CSSRichText != nil || fs.StripTags
		if fs.CSSAllText != nil {
			if msg := validateCodeFile(*fs.CSSAllText); msg != "" {
				return "fields." + name + ".cssAllText." + msg
			}
		}
		if fs.DLKv != nil {
			at := "fields." + name + ".dlKv"
			if len(fs.DLKv.CSS) > 256 || (fs.DLKv.CSS != "" && strings.TrimSpace(fs.DLKv.CSS) == "") {
				return at + ".css must be 1..256 chars when set"
			}
			if otherReaders || fs.CSSAllAttr != nil {
				return at + " cannot be combined with another reader on the same field"
			}
		}
		if fs.CSSAllAttr != nil {
			at := "fields." + name + ".cssAllAttr"
			if strings.TrimSpace(fs.CSSAllAttr.Selector) == "" || len(fs.CSSAllAttr.Selector) > 256 {
				return at + ".selector must be 1..256 chars"
			}
			if strings.TrimSpace(fs.CSSAllAttr.Attr) == "" || len(fs.CSSAllAttr.Attr) > 64 {
				return at + ".attr must be 1..64 chars"
			}
			if fs.CSSAllAttr.Limit < 0 || fs.CSSAllAttr.Limit > MaxSelectAllItems {
				return fmt.Sprintf("%s.limit must be 0..%d", at, MaxSelectAllItems)
			}
			if len(fs.CSSAllAttr.Join) > MaxScalarSepBytes {
				return fmt.Sprintf("%s.join must be <= %d bytes", at, MaxScalarSepBytes)
			}
			if otherReaders || fs.DLKv != nil {
				return at + " cannot be combined with another reader on the same field"
			}
		}
	}
	return ""
}
