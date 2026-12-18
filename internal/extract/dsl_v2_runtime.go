package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// goFormatterPrefix starts a route's `uses:` value when it names a Go formatter.
const goFormatterPrefix = "legacy/"

const routeUsesPattern = "^(shared|engines|self|legacy)/[a-z0-9][a-z0-9_.-]{0,95}$"

func isValidRouteUsesGo(uses string) bool {
	prefix, name, ok := strings.Cut(uses, "/")
	if !ok || len(name) == 0 || len(name) > 96 {
		return false
	}
	switch prefix {
	case "shared", "engines", "self", "legacy":
	default:
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLowerNum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !isLowerNum && (i == 0 || (c != '_' && c != '.' && c != '-')) {
			return false
		}
	}
	return true
}

func isPrintableASCIIRangeGo(s string, minLen, maxLen int) bool {
	if len(s) < minLen || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func isZeroDeclarativeExtractSpec(e DeclarativeExtractSpec) bool {
	return reflect.ValueOf(e).IsZero()
}

// ResolveRouteUsesKindAndMode returns the Go formatter a route's `uses:` names and what it formats: "htmlMode" for a
// page, "textMode" or "jsonMode" for an API answer. Any other `uses:` value comes back unchanged with kind "uses".
func ResolveRouteUsesKindAndMode(uses string, isHTML bool, twinKind string) (kind, mode string) {
	name, isGo := strings.CutPrefix(uses, goFormatterPrefix)
	switch {
	case !isGo:
	case isHTML && goPageReader(name) != nil:
		return "htmlMode", name
	case !isHTML && goTwinFormatter(name) != nil && twinKind == "text":
		return "textMode", name
	case !isHTML && goTwinFormatter(name) != nil:
		return "jsonMode", name
	}
	return "uses", uses
}

func validateRouteUsesFieldsGo(scope, uses string, params map[string]string, justification string, isHTML bool) error {
	if !isValidRouteUsesGo(uses) {
		return fmt.Errorf("%s.uses %q must match %s", scope, uses, routeUsesPattern)
	}
	if len(params) > 16 {
		return fmt.Errorf("%s.params exceeds 16 entries", scope)
	}
	for pk, pv := range params {
		if !isPrintableASCIIRangeGo(pk, 1, 64) || !isPrintableASCIIRangeGo(pv, 0, 512) {
			return fmt.Errorf("%s.params[%q] must be printable ASCII (key <= 64, val <= 512)", scope, pk)
		}
	}
	if justification != "" && !isPrintableASCIIRangeGo(justification, 1, 512) {
		return fmt.Errorf("%s.justification must be printable ASCII <= 512 chars", scope)
	}
	if name, isGo := strings.CutPrefix(uses, goFormatterPrefix); isGo {
		if (isHTML && goPageReader(name) == nil) || (!isHTML && goTwinFormatter(name) == nil) {
			return fmt.Errorf("%s.uses %q names no Go formatter", scope, uses)
		}
		return nil
	}
	if strings.TrimSpace(justification) == "" {
		return fmt.Errorf("%s.uses %q requires a non-empty justification", scope, uses)
	}
	return nil
}

// dslVarConvertsHTML reports whether a var runs the HTML-to-Markdown converter (`format: html_to_md` or an
// `htmlToMd` step), the only conversions whose links `collectLinks` can capture.
func dslVarConvertsHTML(v dsl.VarSpec) bool {
	if v.Format == "html_to_md" {
		return true
	}
	for _, st := range v.Steps {
		if st.Op == "htmlToMd" {
			return true
		}
	}
	return false
}

func validateDSLV2VarGo(scope string, v dsl.VarSpec) error {
	if reason := dsl.ValidateEachSpec(v, 0); reason != "" {
		return fmt.Errorf("%s: %s", scope, reason)
	}
	return validateDSLV2VarBodyGo(scope, v)
}

// validateDSLV2VarBodyGo checks one var and, recursively, the element var of its `each`.
func validateDSLV2VarBodyGo(scope string, v dsl.VarSpec) error {
	if v.Each != nil {
		if err := validateDSLV2VarBodyGo(scope+".each", *v.Each); err != nil {
			return err
		}
	}
	for _, name := range sortedMapKeys(v.EachVars) {
		if err := validateDSLV2VarBodyGo(scope+".eachVars."+name, v.EachVars[name]); err != nil {
			return err
		}
	}
	if reason := dsl.ValidateCaseInsensitiveVar(v); reason != "" {
		return fmt.Errorf("%s.%s", scope, reason)
	}
	if reason := dsl.ValidateRegexSplit(v); reason != "" {
		return fmt.Errorf("%s.%s", scope, reason)
	}
	if reason := dsl.ValidateCSSHTMLToMdExclude(v); reason != "" {
		return fmt.Errorf("%s.%s", scope, reason)
	}
	if v.CSSAllText != nil && v.CSSAllText.CodeFile != "" {
		return fmt.Errorf("%s.cssAllText.codeFile is for selectAll fields only", scope)
	}
	if reason := dsl.ValidatePathTypes(v); reason != "" {
		return fmt.Errorf("%s.%s", scope, reason)
	}
	if reason := dsl.ValidateAggregateVar(v); reason != "" {
		return fmt.Errorf("%s: %s", scope, reason)
	}
	if reason := dsl.ValidatePreferWhere(v.PreferWhere); reason != "" {
		return fmt.Errorf("%s.%s", scope, reason)
	}
	if v.MainContentMd && len(v.CSSHTMLToMd) > 0 {
		return fmt.Errorf("%s.mainContentMd cannot be combined with cssHtmlToMd", scope)
	}
	if v.CSSHTMLToMdNoImages && len(v.CSSHTMLToMd) == 0 {
		return fmt.Errorf("%s.cssHtmlToMdNoImages requires cssHtmlToMd", scope)
	}
	if v.CollectLinks && !dslVarConvertsHTML(v) {
		return fmt.Errorf("%s.collectLinks requires format html_to_md or an htmlToMd step", scope)
	}
	if v.RegexExtract != nil {
		if v.RegexExtract.Pattern == "" || len(v.RegexExtract.Pattern) > 512 {
			return fmt.Errorf("%s.regexExtract.pattern must be 1..512 chars", scope)
		}
		if _, err := regexp.Compile("(?i)" + v.RegexExtract.Pattern); err != nil {
			return fmt.Errorf("%s.regexExtract.pattern invalid RE2: %w", scope, err)
		}
		switch v.RegexExtract.Source {
		case "", "doc_text_and_img_alts", "probe", "raw", "markup":
		default:
			return fmt.Errorf("%s.regexExtract.source %q must be doc_text_and_img_alts, probe, raw or markup", scope, v.RegexExtract.Source)
		}
	}
	if v.LenOf != "" {
		if len(v.LenOf) > 256 {
			return fmt.Errorf("%s.lenOf must be <= 256 chars", scope)
		}
		if len(v.Paths) > 0 || v.Literal != "" || v.Template != "" || len(v.CoalesceVars) > 0 {
			return fmt.Errorf("%s.lenOf cannot be combined with paths, literal, template or coalesceVars", scope)
		}
	}
	return validateDSLV2StepsSliceGo(scope, v.Steps, dsl.MaxPipelineSteps)
}

func validateDSLV2StepsSliceGo(scope string, steps []dsl.StepSpec, maxSteps int) error {
	if len(steps) > maxSteps {
		return fmt.Errorf("%s.steps exceeds MaxPipelineSteps (%d)", scope, maxSteps)
	}
	for si, st := range steps {
		switch st.Op {
		case "parseJson", "path", "resolveUrl",
			"split", "join", "replaceLiteral", "trimPrefix", "trimSuffix", "stripFrontmatter",
			"truncate", "case", "slugToTitle", "urlSlugTitle", "rejectNegativeTitle", "cleanCompositeTitle",
			"trim", "stripTags", "stripLeadingH1", "demoteH1", "htmlToMd",
			"coalesce", "lookup", "when", "boolMap",
			"formatDate", "formatCurrency", "formatNumber", "formatBytes", "formatDuration", "formatUnit",
			"count", "sum", "max", "min",
			"regex", "math", "joinNonEmpty", "urlEncode", "urlDecode", "urlQuery",
			"checkDigit", "sanitizeUntrusted", "plainField", "toInt", "treeText":
		default:
			return fmt.Errorf("%s.steps[%d].op %q is unsupported", scope, si, st.Op)
		}
		if reason := dsl.ValidateAggregateStep(st); reason != "" {
			return fmt.Errorf("%s.steps[%d].%s", scope, si, reason)
		}
		if reason := dsl.ValidateURLSlugTitleStep(st); reason != "" {
			return fmt.Errorf("%s.steps[%d].%s", scope, si, reason)
		}
		if reason := dsl.ValidateTitleStep(st); reason != "" {
			return fmt.Errorf("%s.steps[%d].%s", scope, si, reason)
		}
		if st.Op == "toInt" {
			if reason := dsl.ValidateToIntStep(st); reason != "" {
				return fmt.Errorf("%s.steps[%d].%s", scope, si, reason)
			}
		}
		if reason := dsl.ValidateDateFormatSpec(st.Date); reason != "" {
			return fmt.Errorf("%s.steps[%d].%s", scope, si, reason)
		}
		if reason := dsl.ValidateTextSanitizeStep(st); reason != "" {
			return fmt.Errorf("%s.steps[%d].%s", scope, si, reason)
		}
		if reason := dsl.ValidateURLQueryStep(st); reason != "" {
			return fmt.Errorf("%s.steps[%d].%s", scope, si, reason)
		}
		if err := dsl.ValidateScalarStep(st); err != nil {
			return fmt.Errorf("%s.steps[%d].%w", scope, si, err)
		}
		if st.MaxBytes < 0 || st.MaxBytes > dsl.MaxParseJSONBytes {
			return fmt.Errorf("%s.steps[%d].maxBytes (%d) out of range 0..%d", scope, si, st.MaxBytes, dsl.MaxParseJSONBytes)
		}
		if st.MaxDepth < 0 || st.MaxDepth > dsl.MaxParseJSONDepth {
			return fmt.Errorf("%s.steps[%d].maxDepth (%d) out of range 0..%d", scope, si, st.MaxDepth, dsl.MaxParseJSONDepth)
		}
		if len(st.Map) > dsl.MaxLookupEntries {
			return fmt.Errorf("%s.steps[%d].map exceeds MaxLookupEntries (%d)", scope, si, dsl.MaxLookupEntries)
		}
	}
	return nil
}

var (
	dslConditionSpecType  = reflect.TypeOf(dsl.ConditionSpec{})
	dslGuardSpecType      = reflect.TypeOf(dsl.GuardSpec{})
	dslShapePredicateType = reflect.TypeOf(dsl.ShapePredicate{})
	dslDelimitedSpecType  = reflect.TypeOf(dsl.DelimitedSpec{})
	dslResolveRefSpecType = reflect.TypeOf(dsl.ResolveRefSpec{})
)

// validateDSLV2ConditionsGo walks a spec and checks every ConditionSpec against its bounds
// (op, depth, leaves, RE2 pattern). Guard rejectWhen/requireWhen and variant when.condition run before
// vars exist, so they may not use var/valueVar.
func validateDSLV2ConditionsGo(v reflect.Value, path string, allowVars bool) error {
	return walkDSLV2Conditions(v, newWalkPath(path), allowVars)
}

// walkDSLV2Conditions skips subtrees whose type cannot hold a ConditionSpec and renders the
// error path only on failure; the checks and their order are those of the eager walk it replaced.
func walkDSLV2Conditions(v reflect.Value, path *walkPath, allowVars bool) error {
	if !mayHoldConditionSpec.may(v.Type()) {
		return nil
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return walkDSLV2Conditions(v.Elem(), path, allowVars)
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			path.index(i)
			err := walkDSLV2Conditions(v.Index(i), path, allowVars)
			path.pop()
			if err != nil {
				return err
			}
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			path.mapKey(iter.Key())
			err := walkDSLV2Conditions(iter.Value(), path, allowVars)
			path.pop()
			if err != nil {
				return err
			}
		}
	case reflect.Struct:
		t := v.Type()
		if t == dslConditionSpecType {
			if err := dsl.ValidateConditionTree(v.Interface().(dsl.ConditionSpec), allowVars); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			return nil
		}
		for _, f := range exportedFieldMeta(t) {
			childAllow := allowVars
			if (t == dslGuardSpecType && (f.goName == "RejectWhen" || f.goName == "RequireWhen")) ||
				(t == dslShapePredicateType && f.goName == "Condition") ||
				(t == dslDelimitedSpecType && f.goName == "Where") ||
				(t == dslResolveRefSpecType && f.goName == "PoolWhere") {
				childAllow = false
			}
			path.field(f.name)
			err := walkDSLV2Conditions(v.Field(f.index), path, childAllow)
			path.pop()
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// isDSLV2PathField reports whether a JSON field name holds dot-path expressions (`path`, `paths`,
// `*Path`, `*Paths`, `lenOf`). Mirrors isDslV2PathKey in hub/scripts/adapter-schema-and-docs.mjs.
func isDSLV2PathField(name string) bool {
	return name == "path" || name == "paths" || name == "lenOf" ||
		strings.HasSuffix(name, "Path") || strings.HasSuffix(name, "Paths")
}

// validateDSLV2PathsGo walks a spec and checks every path-ish string against the path
// bounds (dsl.ValidatePathExpr). inPath is true below a path-ish field (e.g. the elements of `paths`).
func validateDSLV2PathsGo(v reflect.Value, path string, inPath bool) error {
	return walkDSLV2Paths(v, newWalkPath(path), inPath)
}

// walkDSLV2Paths outside a path-ish field skips subtrees whose type has no path-ish field below it.
func walkDSLV2Paths(v reflect.Value, path *walkPath, inPath bool) error {
	if !inPath && !mayHoldPathField.may(v.Type()) {
		return nil
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return nil
		}
		return walkDSLV2Paths(v.Elem(), path, inPath)
	case reflect.String:
		if inPath {
			if err := dsl.ValidatePathExpr(v.String()); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			path.index(i)
			err := walkDSLV2Paths(v.Index(i), path, inPath)
			path.pop()
			if err != nil {
				return err
			}
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			path.mapKey(iter.Key())
			err := walkDSLV2Paths(iter.Value(), path, inPath)
			path.pop()
			if err != nil {
				return err
			}
		}
	case reflect.Struct:
		for _, f := range exportedFieldMeta(v.Type()) {
			// Same rule as validateDslV2PathExprs in JS: the field name decides, and string fields of an
			// object under a path-ish field (e.g. dynamicKeyPath.base) stay path-ish.
			childIn := isDSLV2PathField(f.name) || (inPath && f.typ.Kind() == reflect.String)
			path.field(f.name)
			err := walkDSLV2Paths(v.Field(f.index), path, childIn)
			path.pop()
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// validateDSLV2RecordTypesGo mirrors validateDslV2RecordTypes in hub/scripts/adapter-schema-and-docs.mjs.
func validateDSLV2RecordTypesGo(scope string, rt map[string]dsl.RecordTypeSpec) error {
	if len(rt) > 64 {
		return fmt.Errorf("%s: at most 64 typed record fields", scope)
	}
	keys := make([]string, 0, len(rt))
	for k := range rt {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		// The per-entry rules (types, bounds and the `type: objects` sub-field tree) live in dsl.ValidateRecordTypeSpec.
		if msg := dsl.ValidateRecordTypeSpec(rt[k], 0); msg != "" {
			return fmt.Errorf("%s.%s: %s", scope, k, msg)
		}
		if err := validateDSLV2RecordTypeStepsGo(scope+"."+k, rt[k]); err != nil {
			return err
		}
	}
	return nil
}

func validateDSLV2RecordTypeStepsGo(scope string, ts dsl.RecordTypeSpec) error {
	if len(ts.Steps) > 0 {
		if err := validateDSLV2StepsSliceGo(scope, ts.Steps, dsl.MaxRecordTypeSteps); err != nil {
			return err
		}
	}
	for _, ivk := range sortedMapKeys(ts.ItemVars) {
		if err := validateDSLV2VarGo(scope+".itemVars."+ivk, ts.ItemVars[ivk]); err != nil {
			return err
		}
	}
	for _, fk := range sortedMapKeys(ts.Fields) {
		if err := validateDSLV2RecordTypeStepsGo(scope+".fields."+fk, ts.Fields[fk]); err != nil {
			return err
		}
	}
	return nil
}

func validateDSLV2SpecGo(scope string, spec dsl.Spec, depth int) error {
	if depth > 4 {
		return fmt.Errorf("%s: dslV2 variant/fallback nesting exceeds depth 4", scope)
	}
	if depth == 0 {
		if err := validateDSLV2ConditionsGo(reflect.ValueOf(spec), scope, true); err != nil {
			return err
		}
		if err := validateDSLV2PathsGo(reflect.ValueOf(spec), scope, false); err != nil {
			return err
		}
	}
	if spec.DSL != 0 && spec.DSL != dsl.Version2 {
		return fmt.Errorf("%s.dsl (%d) must be 2 when set", scope, spec.DSL)
	}
	if spec.Defaults != nil {
		// dsl.Spec.UnmarshalJSON merges `defaults` into the branches validated below.
		return fmt.Errorf("%s.defaults must be resolved by decoding the spec from JSON", scope)
	}
	if len(spec.Variants) > dsl.MaxVariants {
		return fmt.Errorf("%s.variants (%d) exceeds MaxVariants (%d)", scope, len(spec.Variants), dsl.MaxVariants)
	}
	if msg := dsl.ValidateNeverGuard(spec); msg != "" {
		return fmt.Errorf("%s.%s", scope, msg)
	}
	if msg := dsl.ValidateFallbackUnlessVars(spec); msg != "" {
		return fmt.Errorf("%s.%s", scope, msg)
	}
	for i, vr := range spec.Variants {
		if err := validateDSLV2SpecGo(fmt.Sprintf("%s.variants[%d].extract", scope, i), vr.Spec, depth+1); err != nil {
			return err
		}
	}
	if spec.Fallback != nil {
		if err := validateDSLV2SpecGo(scope+".fallback", *spec.Fallback, depth+1); err != nil {
			return err
		}
	}
	if len(spec.Variants) == 0 || spec.Source.Kind != "" {
		switch spec.Source.Kind {
		case "json", "html", "hydration", "xml", "delimited", "text":
		default:
			return fmt.Errorf("%s.source.kind %q must be one of json, html, hydration, xml, delimited, text", scope, spec.Source.Kind)
		}
	}
	if msg := dsl.ValidateRejectSmallPage(spec.Guard); msg != "" {
		return fmt.Errorf("%s.%s", scope, msg)
	}
	if msg := dsl.ValidateAllowMountShell(spec.Guard); msg != "" {
		return fmt.Errorf("%s.%s", scope, msg)
	}
	if msg := dsl.ValidateReplaceLinks(spec); msg != "" {
		return fmt.Errorf("%s.%s", scope, msg)
	}
	if js := spec.Source.JSON; js != nil {
		switch js.EmbeddedFrom {
		case "", "inertia_data_page", "script_id", "data_attr", "xssi":
		default:
			return fmt.Errorf("%s.source.json.embeddedFrom %q is invalid", scope, js.EmbeddedFrom)
		}
		if js.ParallelArrays != nil && (js.ParallelArrays.MaxItems < 0 || js.ParallelArrays.MaxItems > dsl.MaxCollectionItems) {
			return fmt.Errorf("%s.source.json.parallelArrays.maxItems (%d) out of range 0..%d", scope, js.ParallelArrays.MaxItems, dsl.MaxCollectionItems)
		}
		if msg := dsl.ValidateHTMLFragments(js.HTMLFragments); msg != "" {
			return fmt.Errorf("%s.%s", scope, msg)
		}
		if msg := dsl.ValidateParseJSONFields(js.ParseJSONFields); msg != "" {
			return fmt.Errorf("%s.%s", scope, msg)
		}
		if msg := dsl.ValidateResolveRefs(js.ResolveRefs); msg != "" {
			return fmt.Errorf("%s.%s", scope, msg)
		}
	}
	if hs := spec.Source.HTML; hs != nil {
		switch hs.CleanPreset {
		case "", "ietf_rfc", "jsr_io", "mediawiki", "html_document":
		default:
			return fmt.Errorf("%s.source.html.cleanPreset %q is invalid", scope, hs.CleanPreset)
		}
		if msg := dsl.ValidateHTMLScriptState(hs, scope+".source.html"); msg != "" {
			return fmt.Errorf("%s", msg)
		}
		for k, sa := range hs.SelectAll {
			if strings.TrimSpace(sa.CSS) == "" {
				return fmt.Errorf("%s.source.html.selectAll.%s.css is required", scope, k)
			}
			if sa.MaxItems < 0 || sa.MaxItems > dsl.MaxSelectAllItems {
				return fmt.Errorf("%s.source.html.selectAll.%s.maxItems (%d) out of range 0..%d", scope, k, sa.MaxItems, dsl.MaxSelectAllItems)
			}
			if msg := dsl.ValidateSelectAllRichText(sa); msg != "" {
				return fmt.Errorf("%s.source.html.selectAll.%s.%s", scope, k, msg)
			}
			if msg := dsl.ValidateSelectAllStructuredFields(sa); msg != "" {
				return fmt.Errorf("%s.source.html.selectAll.%s.%s", scope, k, msg)
			}
			if msg := dsl.ValidateSelectAllExcludeCSS(sa); msg != "" {
				return fmt.Errorf("%s.source.html.selectAll.%s.%s", scope, k, msg)
			}
		}
		for k, tb := range hs.Tables {
			if tb.Mode != "" && tb.Mode != "rows" && tb.Mode != "kv" {
				return fmt.Errorf("%s.source.html.tables.%s.mode %q must be rows or kv", scope, k, tb.Mode)
			}
			if tb.MaxRows < 0 || tb.MaxRows > dsl.MaxTableRows {
				return fmt.Errorf("%s.source.html.tables.%s.maxRows (%d) out of range 0..%d", scope, k, tb.MaxRows, dsl.MaxTableRows)
			}
			if tb.MaxCols < 0 || tb.MaxCols > dsl.MaxTableCols {
				return fmt.Errorf("%s.source.html.tables.%s.maxCols (%d) out of range 0..%d", scope, k, tb.MaxCols, dsl.MaxTableCols)
			}
			if msg := dsl.ValidateHTMLTableExt(tb); msg != "" {
				return fmt.Errorf("%s.source.html.tables.%s.%s", scope, k, msg)
			}
		}
	}
	if hy := spec.Source.Hydration; hy != nil {
		if hy.MaxBytes < 0 || hy.MaxBytes > dsl.MaxHydrationBytes {
			return fmt.Errorf("%s.source.hydration.maxBytes (%d) out of range 0..%d", scope, hy.MaxBytes, dsl.MaxHydrationBytes)
		}
		if hy.MaxDepth < 0 || hy.MaxDepth > dsl.MaxHydrationDepth {
			return fmt.Errorf("%s.source.hydration.maxDepth (%d) out of range 0..%d", scope, hy.MaxDepth, dsl.MaxHydrationDepth)
		}
	}
	if xm := spec.Source.XML; xm != nil {
		switch xm.Mode {
		case "", "items", "items_table", "jats_article", "tree":
		default:
			return fmt.Errorf("%s.source.xml.mode %q is invalid", scope, xm.Mode)
		}
		if msg := dsl.ValidateXMLTree(xm); msg != "" {
			return fmt.Errorf("%s.%s", scope, msg)
		}
		if xm.MaxItems < 0 || xm.MaxItems > dsl.MaxXMLItems {
			return fmt.Errorf("%s.source.xml.maxItems (%d) out of range 0..%d", scope, xm.MaxItems, dsl.MaxXMLItems)
		}
		for ti, itag := range xm.ItemTags {
			if strings.TrimSpace(itag) == "" || strings.ContainsAny(itag, "/<> \t\r\n") {
				return fmt.Errorf("%s.source.xml.itemTags[%d] %q contains invalid tag characters", scope, ti, itag)
			}
		}
		for fk, fs := range xm.Fields {
			for ti, ftag := range fs.Tags {
				tagPart := ftag
				if at := strings.IndexByte(tagPart, '@'); at >= 0 {
					tagPart = tagPart[:at]
				}
				if br := strings.IndexByte(tagPart, '['); br >= 0 {
					tagPart = tagPart[:br]
				}
				if strings.TrimSpace(tagPart) == "" || strings.ContainsAny(tagPart, "/<> \t\r\n") {
					return fmt.Errorf("%s.source.xml.fields.%s.tags[%d] %q contains invalid tag characters", scope, fk, ti, ftag)
				}
			}
		}
	}
	if msg := dsl.ValidateLineReaderSource(spec.Source); msg != "" {
		return fmt.Errorf("%s.%s", scope, msg)
	}
	for ck, col := range spec.Collections {
		if col.Limit < 0 || col.Limit > dsl.MaxCollectionItems {
			return fmt.Errorf("%s.collections.%s.limit (%d) out of range 0..%d", scope, ck, col.Limit, dsl.MaxCollectionItems)
		}
	}
	if msg := dsl.ValidateCollections(spec.Collections); msg != "" {
		return fmt.Errorf("%s.%s", scope, msg)
	}
	for vk, vs := range spec.Vars {
		if err := validateDSLV2VarGo(scope+".vars."+vk, vs); err != nil {
			return err
		}
	}
	for i, ml := range spec.Emit.MetaLine {
		if strings.ContainsAny(ml.Label, "{}") {
			return fmt.Errorf("%s.emit.metaLine[%d].label: template variables ({...}) are forbidden in labels", scope, i)
		}
	}
	for i, b := range spec.Emit.Bullets {
		if strings.ContainsAny(b.Label, "{}") {
			return fmt.Errorf("%s.emit.bullets[%d].label: template variables ({...}) are forbidden in labels", scope, i)
		}
	}
	if pg := spec.Emit.Pagination; pg != nil && pg.TotalVar != "" {
		if pg.TotalPath != "" {
			return fmt.Errorf("%s.emit.pagination: totalVar and totalPath are mutually exclusive", scope)
		}
		if len(pg.TotalVar) > 64 {
			return fmt.Errorf("%s.emit.pagination.totalVar must be <= 64 chars", scope)
		}
	}
	if len(spec.Emit.HeadingTemplate) > dsl.MaxHeadingTemplateBytes {
		return fmt.Errorf("%s.emit.headingTemplate %s", scope, dsl.HeadingTemplateErrLen)
	}
	if pg := spec.Emit.Pagination; pg != nil && len(pg.ReturnedVar) > 64 {
		return fmt.Errorf("%s.emit.pagination.returnedVar must be <= 64 chars", scope)
	}
	if msg := dsl.ValidatePagination(spec.Emit.Pagination); msg != "" {
		return fmt.Errorf("%s.emit.%s", scope, msg)
	}
	if err := validateDSLV2RecordTypesGo(scope+".emit.recordTypes", spec.Emit.RecordTypes); err != nil {
		return err
	}
	for i, sec := range spec.Emit.Sections {
		if err := validateDSLV2RecordTypesGo(fmt.Sprintf("%s.emit.sections[%d].recordTypes", scope, i), sec.RecordTypes); err != nil {
			return err
		}
		if sec.Limit < 0 || sec.Limit > dsl.MaxCollectionItems {
			return fmt.Errorf("%s.emit.sections[%d].limit (%d) out of range 0..%d", scope, i, sec.Limit, dsl.MaxCollectionItems)
		}
		if sec.TableSeparator != "" && sec.TableSeparator != dsl.TableSeparatorCompact && sec.TableSeparator != dsl.TableSeparatorCompactTrailingSpace {
			return fmt.Errorf("%s.emit.sections[%d].tableSeparator (%q) must be empty, %q or %q", scope, i, sec.TableSeparator, dsl.TableSeparatorCompact, dsl.TableSeparatorCompactTrailingSpace)
		}
		if sec.GroupBy != nil && (sec.GroupBy.MaxGroups < 0 || sec.GroupBy.MaxGroups > dsl.MaxGroups) {
			return fmt.Errorf("%s.emit.sections[%d].groupBy.maxGroups (%d) out of range 0..%d", scope, i, sec.GroupBy.MaxGroups, dsl.MaxGroups)
		}
		if msg := dsl.ValidateSectionEmptyRecord(sec); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateSectionRecordLimit(sec); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateSectionAutoColumns(sec); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateObjectEntries(sec.ObjectEntries); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateLimitAfterRequire(sec); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateRowNumberVar(sec); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateLimitVar(sec); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateListStyle(sec); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		if msg := dsl.ValidateSortKeys(sec.Sort); msg != "" {
			return fmt.Errorf("%s.emit.sections[%d].%s", scope, i, msg)
		}
		for ivk, ivs := range sec.ItemVars {
			if ivs.CollectLinks {
				return fmt.Errorf("%s.emit.sections[%d].itemVars.%s.collectLinks is only allowed on top-level vars", scope, i, ivk)
			}
			if err := validateDSLV2VarGo(fmt.Sprintf("%s.emit.sections[%d].itemVars.%s", scope, i, ivk), ivs); err != nil {
				return err
			}
		}
	}
	return nil
}

func dslSpecHasNonJatsXMLSource(spec dsl.Spec, depth int) bool {
	if depth > 5 {
		return false
	}
	// Feed-item modes run the full Markdown sanitizer; `jats_article` and `tree` (JSON-like values) do not.
	if spec.Source.Kind == "xml" && (spec.Source.XML == nil || (spec.Source.XML.Mode != "jats_article" && spec.Source.XML.Mode != "tree")) {
		return true
	}
	for _, v := range spec.Variants {
		if dslSpecHasNonJatsXMLSource(v.Spec, depth+1) {
			return true
		}
	}
	if spec.Fallback != nil && dslSpecHasNonJatsXMLSource(*spec.Fallback, depth+1) {
		return true
	}
	return false
}

func formatDSLV2TwinRouteGo(spec dsl.Spec, rawBody, origURL string, params map[string]string) (*DeclarativeFormattedDoc, bool) {
	return formatDSLV2TwinRouteWithFetchGo(spec, rawBody, origURL, "", params)
}

func formatDSLV2TwinRouteWithFetchGo(spec dsl.Spec, rawBody, origURL, fetchURL string, params map[string]string) (*DeclarativeFormattedDoc, bool) {
	htmlToMD := func(frag, base string) (string, []string) {
		doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
			BaseURL:         base,
			OnlyMainContent: false,
			IncludeImages:   true,
			IsFragment:      true,
		})
		return doc.Markdown, doc.Links
	}
	usesFullMarkdownSanitizer := dslSpecHasNonJatsXMLSource(spec, 0)
	hooks := &dsl.SanitizerHooks{
		SanitizeMeta: SanitizeScrapedMeta,
		SanitizeMarkdown: func(md string) string {
			if usesFullMarkdownSanitizer {
				return escapeDangerousRawHTMLOutsideFencesDeclGo(SanitizeScrapedMarkdown(md))
			}
			return escapeDangerousRawHTMLOutsideFencesDeclGo(md)
		},
		IsSafePublicHTTPSURL:      isSafePublicHTTPSFeedURL,
		ConvertMarkdownHTML:       ConvertEmbeddedHTMLInMarkdownDoc,
		SanitizeUntrustedMarkdown: SanitizeScrapedMarkdown,
		SanitizePlainField:        dslPlainFieldHookGo,
		SanitizeRichField:         dslRichFieldHookGo,
		ResolveEncodedHTTPSURL:    dslEncodedHTTPSURLHookGo,
	}
	v2Doc, ok := dsl.Execute(spec, dsl.Input{
		Body:     rawBody,
		URL:      origURL,
		FetchURL: fetchURL,
		Params:   params,
	}, dsl.ExecuteOptions{
		HTMLToMarkdown:              htmlToMD,
		HTMLToMarkdownNoImages:      dslHTMLToMarkdownNoImagesGo,
		ExtractMainDocument:         dslExtractMainHTMLDocumentGo,
		ExtractMainMarkdownNoImages: dslExtractMainMarkdownNoImagesGo,
		Sanitizer:                   hooks,
	})
	if !ok || v2Doc == nil || strings.TrimSpace(v2Doc.Markdown) == "" {
		return nil, false
	}
	var pag *DeclarativePagination
	if p := v2Doc.Pagination; p != nil {
		pag = &DeclarativePagination{
			Page:     p.Page,
			Returned: p.Returned,
			Limit:    p.Limit,
			HasMore:  p.HasMore,
			NextURL:  p.NextURL,
		}
	}
	// Stage 3 (`dsl.Execute`) already ran `SanitizeScrapedMeta`, `escapeDangerousRawHTMLOutsideFencesDeclGo`,
	// `enforceStandaloneMetaInvariants` on `Records`, and `isSafePublicHTTPSFeedURL` on `Links`.
	return &DeclarativeFormattedDoc{
		Title:         v2Doc.Title,
		Description:   v2Doc.Description,
		Author:        v2Doc.Author,
		PublishedTime: v2Doc.PublishedTime,
		Markdown:      v2Doc.Markdown,
		Links:         v2Doc.Links,
		Records:       v2Doc.Records,
		Total:         v2Doc.Total,
		Returned:      v2Doc.Returned,
		Truncated:     v2Doc.Truncated,
		NextCursor:    v2Doc.NextCursor,
		Pagination:    pag,
	}, true
}

// dslV2Body is the page a spec reads. The readers stop at dsl.MaxHTMLBytes; a page over that loses its inline images
// first, because a few base64 pictures ahead of the text would push all of it out of reach.
func (ctx *htmlExtractContextDeclHTML) dslV2Body() string {
	if len(ctx.rawHTML) <= dsl.MaxHTMLBytes {
		return ctx.rawHTML
	}
	if ctx.dslBody == "" {
		ctx.dslBody = stripDataImageURIsDeclHTML(truncateUTF8SafeFullDocGo(ctx.rawHTML, HardMaxHTMLDocChars))
	}
	return ctx.dslBody
}

func executeDSLV2HTMLRouteGo(
	hr DeclarativeHTMLRouteSpec,
	ctx *htmlExtractContextDeclHTML,
	params map[string]string,
	extractorID string,
	sanitizeMarkdown bool,
) *DeclarativePostFetchResult {
	if hr.DSLV2 == nil {
		return nil
	}
	body := ctx.dslV2Body()
	rejected, screened := hr.DSLV2.RejectsPage(dsl.Input{Body: body, URL: ctx.baseURL, Params: params})
	if rejected {
		return nil
	}
	spec := hr.DSLV2.Spec()
	if spec == nil {
		return nil
	}
	htmlToMD := ctx.htmlToMD
	if htmlToMD == nil {
		isFragment := spec.Source.Kind == "json" && spec.Source.JSON != nil && spec.Source.JSON.EmbeddedFrom != ""
		htmlToMD = func(frag, base string) (string, []string) {
			ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
				BaseURL:         base,
				OnlyMainContent: false,
				IncludeImages:   true,
				IsFragment:      isFragment,
			})
			return ext.Markdown, ext.Links
		}
	}
	hooks := &dsl.SanitizerHooks{
		SanitizeMeta:              SanitizeScrapedMeta,
		IsSafePublicHTTPSURL:      isSafePublicHTTPSFeedURL,
		ConvertMarkdownHTML:       ConvertEmbeddedHTMLInMarkdownDoc,
		SanitizeUntrustedMarkdown: SanitizeScrapedMarkdown,
		SanitizePlainField:        dslPlainFieldHookGo,
		SanitizeRichField:         dslRichFieldHookGo,
		ResolveEncodedHTTPSURL:    dslEncodedHTTPSURLHookGo,
	}
	if sanitizeMarkdown {
		hooks.SanitizeMarkdown = SanitizeScrapedMarkdown
	}
	v2Doc, ok := dsl.Execute(*spec, dsl.Input{
		Body:               body,
		URL:                ctx.baseURL,
		Params:             params,
		CurrentMarkdown:    ctx.currentMD,
		GetCurrentMarkdown: ctx.getMD,
	}, dsl.ExecuteOptions{
		HTMLToMarkdown:              htmlToMD,
		HTMLToMarkdownNoImages:      dslHTMLToMarkdownNoImagesGo,
		JSLiteralToJSON:             dslJSLiteralToJSONGo,
		RescueReactSuspense:         rescueReactSuspenseSlotsGo,
		ExtractMainDocument:         dslExtractMainHTMLDocumentGo,
		ExtractMainMarkdownNoImages: dslExtractMainMarkdownNoImagesGo,
		Sanitizer:                   hooks,
		PageScreened:                screened,
	})
	if !ok || v2Doc == nil || strings.TrimSpace(v2Doc.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTMLWithOpts(&DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         v2Doc.Title,
		Description:   v2Doc.Description,
		Author:        v2Doc.Author,
		PublishedTime: v2Doc.PublishedTime,
		Markdown:      v2Doc.Markdown,
		Links:         v2Doc.Links,
		ReplaceLinks:  v2Doc.ReplaceLinks,
		Records:       v2Doc.Records,
		Total:         v2Doc.Total,
		Returned:      v2Doc.Returned,
		Truncated:     v2Doc.Truncated,
		NextCursor:    v2Doc.NextCursor,
	}, false)
}

// dslPlainFieldHookGo backs the `plainField` step: it strips tags, decodes entities, removes invisible characters,
// collapses whitespace, neutralizes Markdown links and caps the length.
func dslPlainFieldHookGo(s string, maxChars int) string {
	return SanitizeSchemaPlainField(s, maxChars)
}

// dslRichFieldHookGo backs `plainField` `mode: richMarkdown` with the Schema.org rich-text sanitizer.
func dslRichFieldHookGo(s, baseURL string, maxChars int) string {
	return SanitizeSchemaRichMarkdown(s, baseURL, nil, maxChars)
}

// dslEncodedHTTPSURLHookGo backs `resolveUrl` with `mode: encode`: the schema.org URL rules, which percent-encode
// characters that would break a Markdown link. An http link to the page's own host is returned as https.
func dslEncodedHTTPSURLHookGo(raw, baseURL string) string {
	if u := SanitizeSchemaHTTPSURL(raw, baseURL); u != "" {
		return u
	}
	raw = strings.TrimSpace(decodeBasicEntitiesSchemaGo(raw))
	if raw == "" {
		return ""
	}
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return ""
	}
	ref, err := base.Parse(raw)
	if err != nil || ref.Scheme != "http" || ref.Port() != "" || !strings.EqualFold(ref.Hostname(), base.Hostname()) {
		return ""
	}
	ref.Scheme = "https"
	return SanitizeSchemaHTTPSURL(ref.String(), baseURL)
}

// dslJSLiteralToJSONGo backs `jsObjects` `jsLiteral`: the balanced object literal at the start of src as strict JSON.
func dslJSLiteralToJSONGo(src string) (string, bool) {
	raw, _, ok := extractBalancedJSObjectAt(src, 0, len(src))
	if !ok {
		return "", false
	}
	if !json.Valid([]byte(raw)) {
		raw = normalizeJSObjectLiteralToJSONM4(raw)
	}
	return raw, json.Valid([]byte(raw))
}

// dslExtractMainHTMLDocumentGo backs `source.html.cleanPreset: "html_document"` with the shared main-content
// Readability/GFM HTML document pipeline (`OnlyMainContent: true, IncludeImages: true, SkipUniversalExtractors: true, SkipPlainText: true`).
func dslExtractMainHTMLDocumentGo(rawHTML, baseURL string) *dsl.Document {
	extDoc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return &dsl.Document{
		Title:         strings.TrimSpace(extDoc.Title),
		Description:   extDoc.Description,
		Author:        extDoc.Author,
		PublishedTime: extDoc.PublishedTime,
		Markdown:      extDoc.Markdown,
		Links:         extDoc.Links,
	}
}

// dslExtractMainMarkdownNoImagesGo backs `mainContentMd`: the page's main content as Markdown, without images.
func dslExtractMainMarkdownNoImagesGo(rawHTML, baseURL string) (string, []string) {
	doc := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         true,
		IncludeImages:           false,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return strings.TrimSpace(doc.Markdown), doc.Links
}

// dslHTMLToMarkdownNoImagesGo backs the `htmlToMd` `noImages` option: an HTML fragment converted without
// images and passed through the full scraped-Markdown sanitizer.
func dslHTMLToMarkdownNoImagesGo(frag, base string) (string, []string) {
	doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
		BaseURL:         base,
		OnlyMainContent: false,
		IncludeImages:   false,
		IsFragment:      true,
	})
	return strings.TrimSpace(SanitizeScrapedMarkdown(doc.Markdown)), doc.Links
}
