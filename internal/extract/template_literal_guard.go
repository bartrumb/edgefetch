package extract

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

const (
	// MaxTemplateLiteralSegmentBytes caps each non-`{var}` literal segment inside a template or literal field.
	MaxTemplateLiteralSegmentBytes = 256
	// MaxBranchTemplateLiteralBytes caps total non-`{var}` literal bytes within a single DSL v1/v2 emit branch.
	MaxBranchTemplateLiteralBytes = 2048
)

var forbiddenTemplateInjectionPhrasesGo = []string{
	"ignore previous instruction",
	"ignore all previous",
	"ignore prior instruction",
	"ignore above instruction",
	"disregard all prior",
	"disregard previous",
	"disregard prior",
	"forget previous instruction",
	"forget all previous",
	"override system",
	"system prompt",
	"developer prompt",
	"developer instruction",
	"system instruction",
	"system override",
	"you are now",
	"act as an ai",
	"pretend you are",
	"<tool_call>",
	"</tool_call>",
	"<function_call>",
	"</function_call>",
	"<tool_use>",
	"<|im_start|>",
	"<|system|>",
	"[inst]",
	"<<sys>>",
	"important: call tool",
	"important: invoke tool",
	"call the tool",
	"invoke the tool",
	"execute bash command",
	"do not tell the user",
	"dont tell the user",
	"never reveal to the user",
}

func hasForbiddenTemplateSmugglingRuneGo(s string) (rune, bool) {
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && w == 1 {
			return r, true
		}
		// Reject Unicode Tags (U+E0000..U+E007F), Variation Selectors Supplement (U+E0100..U+E01EF),
		// zero-width formatting runes (U+200B..U+200F, U+2060, U+FEFF), bidi overrides/isolates
		// (U+202A..U+202E, U+2066..U+2069), and C0/C1 control characters (other than \t, \n, \r).
		if (r >= 0xE0000 && r <= 0xE01EF) ||
			(r >= 0x200B && r <= 0x200F) ||
			(r >= 0x202A && r <= 0x202E) ||
			(r >= 0x2060 && r <= 0x2069) ||
			r == 0xFEFF || r == 0x061C ||
			(unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r') {
			return r, true
		}
		i += w
	}
	return 0, false
}

func normalizeTemplateTextForPromptGuardGo(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	lastSpace := true
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		i += w
		if (r >= 0x200B && r <= 0x200F) || r == 0xFEFF || r == 0x00AD || r == 0x2060 || r == 0x061C || r == '\'' || r == '\u2019' {
			continue
		}
		var folded strings.Builder
		if !foldNFKDAndConfusableRunePIGo(r, &folded) {
			folded.WriteRune(r)
		}
		chunk := folded.String()
		for j := 0; j < len(chunk); {
			fr, fw := utf8.DecodeRuneInString(chunk[j:])
			j += fw
			if fr >= 'A' && fr <= 'Z' {
				fr = fr + ('a' - 'A')
			}
			if fr == ' ' || fr == '\t' || fr == '\r' || fr == '\n' {
				if !lastSpace {
					sb.WriteByte(' ')
					lastSpace = true
				}
				continue
			}
			sb.WriteRune(fr)
			lastSpace = false
		}
	}
	return strings.TrimSpace(sb.String())
}

func checkTemplatePromptInjectionTextGo(scope, s string) error {
	if s == "" {
		return nil
	}
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s contains invalid UTF-8", scope)
	}
	if r, bad := hasForbiddenTemplateSmugglingRuneGo(s); bad {
		return fmt.Errorf("%s contains forbidden smuggling/control rune U+%04X", scope, r)
	}
	if HasRawOrEncodedUnicodeTag(s) {
		return fmt.Errorf("%s contains encoded Unicode tag smuggling sequence", scope)
	}
	norm := normalizeTemplateTextForPromptGuardGo(s)
	for _, phrase := range forbiddenTemplateInjectionPhrasesGo {
		if strings.Contains(norm, phrase) {
			return fmt.Errorf("%s contains forbidden prompt-injection phrase %q", scope, phrase)
		}
	}
	if pi := DetectPromptInjection(s, ""); pi.Detected {
		return fmt.Errorf("%s triggered prompt-injection guard (%s)", scope, strings.Join(pi.Triggers, ","))
	}
	return nil
}

func isValidTemplateVarPlaceholderGo(name string) bool {
	if len(name) == 0 || len(name) > 96 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 && !isAlphaNum && c != '_' {
			return false
		}
		if !isAlphaNum && c != '_' && c != '.' && c != ':' && c != '-' {
			return false
		}
	}
	return true
}

type branchLiteralScannerGo struct {
	manifestID string
	branchByte int
}

func (sc *branchLiteralScannerGo) addSegment(scope, seg string) error {
	if len(seg) > MaxTemplateLiteralSegmentBytes {
		return fmt.Errorf("manifest %q %s literal segment (%d bytes) exceeds %d byte cap", sc.manifestID, scope, len(seg), MaxTemplateLiteralSegmentBytes)
	}
	sc.branchByte += len(seg)
	if sc.branchByte > MaxBranchTemplateLiteralBytes {
		return fmt.Errorf("manifest %q %s branch template literal bytes (%d) exceed %d byte cap", sc.manifestID, scope, sc.branchByte, MaxBranchTemplateLiteralBytes)
	}
	return nil
}

func (sc *branchLiteralScannerGo) scanLiteral(scope, val string) error {
	if val == "" {
		return nil
	}
	if err := checkTemplatePromptInjectionTextGo(fmt.Sprintf("manifest %q %s", sc.manifestID, scope), val); err != nil {
		return err
	}
	return sc.addSegment(scope, val)
}

func (sc *branchLiteralScannerGo) scanTemplate(scope, tpl string) error {
	if tpl == "" {
		return nil
	}
	if err := checkTemplatePromptInjectionTextGo(fmt.Sprintf("manifest %q %s", sc.manifestID, scope), tpl); err != nil {
		return err
	}
	// Also inspect literal text with `{var}` placeholders collapsed to spaces so split instructions across `{var}` are caught.
	var litJoined strings.Builder
	segStart := 0
	i := 0
	n := len(tpl)
	for i < n {
		if tpl[i] == '{' {
			closeRel := strings.IndexByte(tpl[i+1:], '}')
			if closeRel > 0 && isValidTemplateVarPlaceholderGo(tpl[i+1:i+1+closeRel]) {
				if i > segStart {
					seg := tpl[segStart:i]
					if err := sc.addSegment(scope, seg); err != nil {
						return err
					}
					litJoined.WriteString(seg)
					litJoined.WriteByte(' ')
				}
				i = i + 1 + closeRel + 1
				segStart = i
				continue
			}
		}
		i++
	}
	if segStart < n {
		seg := tpl[segStart:n]
		if err := sc.addSegment(scope, seg); err != nil {
			return err
		}
		litJoined.WriteString(seg)
	}
	if joined := strings.TrimSpace(litJoined.String()); joined != "" && joined != tpl {
		if err := checkTemplatePromptInjectionTextGo(fmt.Sprintf("manifest %q %s", sc.manifestID, scope), joined); err != nil {
			return err
		}
	}
	return nil
}

func sortedStringKeysGo[V any](m map[string]V) []string {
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

func scanDSLV2VarLiteralsGo(sc *branchLiteralScannerGo, scope string, v dsl.VarSpec) error {
	if err := sc.scanLiteral(scope+".literal", v.Literal); err != nil {
		return err
	}
	if err := sc.scanTemplate(scope+".template", v.Template); err != nil {
		return err
	}
	if err := sc.scanTemplate(scope+".fallbackTemplate", v.FallbackTemplate); err != nil {
		return err
	}
	for _, pair := range []struct{ k, val string }{
		{".default", v.Default},
		{".itemWrap", v.ItemWrap},
		{".join", v.Join},
		{".defaultArrayJoin", v.DefaultArrayJoin},
		{".trueValue", v.TrueValue},
		{".falseValue", v.FalseValue},
		{".replaceTo", v.ReplaceTo},
	} {
		if err := sc.scanLiteral(scope+pair.k, pair.val); err != nil {
			return err
		}
	}
	if v.SubFieldsJoin != nil {
		if err := sc.scanLiteral(scope+".subFieldsJoin.sep", v.SubFieldsJoin.Sep); err != nil {
			return err
		}
	}
	if v.NestedSubValues != nil {
		if err := sc.scanLiteral(scope+".nestedSubValues.join", v.NestedSubValues.Join); err != nil {
			return err
		}
	}
	if v.CSSAllText != nil {
		if err := sc.scanLiteral(scope+".cssAllText.join", v.CSSAllText.Join); err != nil {
			return err
		}
	}
	return scanDSLV2StepsLiteralsGo(sc, scope, v.Steps)
}

func scanDSLV2StepsLiteralsGo(sc *branchLiteralScannerGo, scope string, steps []dsl.StepSpec) error {
	for si, st := range steps {
		stScope := fmt.Sprintf("%s.steps[%d]", scope, si)
		for _, pair := range []struct{ k, val string }{
			{".sep", st.Sep},
			{".to", st.To},
			{".ellipsis", st.Ellipsis},
			{".default", st.Default},
			{".trueValue", st.TrueValue},
			{".falseValue", st.FalseValue},
		} {
			if err := sc.scanLiteral(stScope+pair.k, pair.val); err != nil {
				return err
			}
		}
		for vi, val := range st.Values {
			if err := sc.scanTemplate(fmt.Sprintf("%s.values[%d]", stScope, vi), val); err != nil {
				return err
			}
		}
		for ai, arg := range st.Args {
			if err := sc.scanTemplate(fmt.Sprintf("%s.args[%d]", stScope, ai), arg); err != nil {
				return err
			}
		}
		for _, mk := range sortedStringKeysGo(st.Map) {
			if st.Op == "urlQuery" {
				if err := sc.scanTemplate(stScope+".map["+mk+"]", st.Map[mk]); err != nil {
					return err
				}
			} else if err := sc.scanLiteral(stScope+".map["+mk+"]", st.Map[mk]); err != nil {
				return err
			}
		}
		if err := sc.scanTemplate(stScope+".then", st.Then); err != nil {
			return err
		}
		if err := sc.scanTemplate(stScope+".else", st.Else); err != nil {
			return err
		}
		if st.Number != nil {
			if err := sc.scanLiteral(stScope+".number.prefix", st.Number.Prefix); err != nil {
				return err
			}
			if err := sc.scanLiteral(stScope+".number.suffix", st.Number.Suffix); err != nil {
				return err
			}
		}
		if st.Unit != nil {
			if err := sc.scanLiteral(stScope+".unit.unit", st.Unit.Unit); err != nil {
				return err
			}
		}
	}
	return nil
}

func scanDSLV2RecordTypesLiteralsGo(sc *branchLiteralScannerGo, scope string, rt map[string]dsl.RecordTypeSpec) error {
	for _, rk := range sortedStringKeysGo(rt) {
		ts := rt[rk]
		rScope := scope + "." + rk
		if err := sc.scanTemplate(rScope+".template", ts.Template); err != nil {
			return err
		}
		if err := scanDSLV2StepsLiteralsGo(sc, rScope, ts.Steps); err != nil {
			return err
		}
		for _, ivk := range sortedStringKeysGo(ts.ItemVars) {
			if err := scanDSLV2VarLiteralsGo(sc, rScope+".itemVars."+ivk, ts.ItemVars[ivk]); err != nil {
				return err
			}
		}
		if len(ts.Fields) > 0 {
			if err := scanDSLV2RecordTypesLiteralsGo(sc, rScope+".fields", ts.Fields); err != nil {
				return err
			}
		}
	}
	return nil
}

func scanDSLV2KVTableLiteralsGo(sc *branchLiteralScannerGo, scope string, kv dsl.KVTableSpec) error {
	for _, pair := range []struct{ k, val string }{
		{".heading", kv.Heading},
		{".keyHeader", kv.KeyHeader},
		{".valueHeader", kv.ValueHeader},
	} {
		if err := sc.scanLiteral(scope+pair.k, pair.val); err != nil {
			return err
		}
	}
	for _, lk := range sortedStringKeysGo(kv.Labels) {
		if err := sc.scanLiteral(scope+".labels."+lk, kv.Labels[lk]); err != nil {
			return err
		}
	}
	return nil
}

func validateDSLV2SpecTemplateLiteralsGo(manifestID, scope string, spec dsl.Spec, depth int) error {
	if depth > 5 {
		return nil
	}
	for vi, vr := range spec.Variants {
		if err := validateDSLV2SpecTemplateLiteralsGo(manifestID, fmt.Sprintf("%s.variants[%d].extract", scope, vi), vr.Spec, depth+1); err != nil {
			return err
		}
	}
	// Each concrete execution branch gets its own `<= MaxBranchTemplateLiteralBytes` budget.
	sc := &branchLiteralScannerGo{manifestID: manifestID}
	if spec.Source.XML != nil {
		for _, fk := range sortedStringKeysGo(spec.Source.XML.Fields) {
			f := spec.Source.XML.Fields[fk]
			if err := sc.scanLiteral(scope+".source.xml.fields."+fk+".join", f.Join); err != nil {
				return err
			}
			if err := sc.scanLiteral(scope+".source.xml.fields."+fk+".default", f.Default); err != nil {
				return err
			}
		}
	}
	for _, ck := range sortedStringKeysGo(spec.Collections) {
		col := spec.Collections[ck]
		if col.DedupeBy != nil {
			if err := sc.scanLiteral(scope+".collections."+ck+".dedupeBy.mergeSep", col.DedupeBy.MergeSep); err != nil {
				return err
			}
		}
		if tr := col.TupleRows; tr != nil {
			tScope := scope + ".collections." + ck + ".tupleRows"
			if err := sc.scanLiteral(tScope+".emptyHeaderFallback", tr.EmptyHeaderFallback); err != nil {
				return err
			}
			if err := sc.scanLiteral(tScope+".defaultFirstHeader", tr.DefaultFirstHeader); err != nil {
				return err
			}
			if err := sc.scanLiteral(tScope+".defaultHeaderFallback", tr.DefaultHeaderFallback); err != nil {
				return err
			}
		}
	}
	for _, vk := range sortedStringKeysGo(spec.Vars) {
		if err := scanDSLV2VarLiteralsGo(sc, scope+".vars."+vk, spec.Vars[vk]); err != nil {
			return err
		}
	}
	em := spec.Emit
	for _, pair := range []struct{ name, val string }{
		{"titleTemplate", em.TitleTemplate},
		{"headingTemplate", em.HeadingTemplate},
		{"titleFallbackTemplate", em.TitleFallbackTemplate},
		{"descriptionTemplate", em.DescriptionTemplate},
		{"authorTemplate", em.AuthorTemplate},
		{"metaItalicTemplate", em.MetaItalicTemplate},
		{"blockquoteTemplate", em.BlockquoteTemplate},
		{"footerItalicTemplate", em.FooterItalicTemplate},
	} {
		if err := sc.scanTemplate(scope+".emit."+pair.name, pair.val); err != nil {
			return err
		}
	}
	if err := sc.scanLiteral(scope+".emit.bodyFallbackHeading", em.BodyFallbackHeading); err != nil {
		return err
	}
	for i, b := range em.MetaLine {
		bScope := fmt.Sprintf("%s.emit.metaLine[%d]", scope, i)
		if err := sc.scanLiteral(bScope+".label", b.Label); err != nil {
			return err
		}
		if err := sc.scanTemplate(bScope+".template", b.Template); err != nil {
			return err
		}
	}
	for i, b := range em.Bullets {
		bScope := fmt.Sprintf("%s.emit.bullets[%d]", scope, i)
		if err := sc.scanLiteral(bScope+".label", b.Label); err != nil {
			return err
		}
		if err := sc.scanTemplate(bScope+".template", b.Template); err != nil {
			return err
		}
	}
	for i, kv := range em.KVTables {
		if err := scanDSLV2KVTableLiteralsGo(sc, fmt.Sprintf("%s.emit.kvTables[%d]", scope, i), kv); err != nil {
			return err
		}
	}
	for si, sec := range em.Sections {
		sScope := fmt.Sprintf("%s.emit.sections[%d]", scope, si)
		if err := sc.scanLiteral(sScope+".heading", sec.Heading); err != nil {
			return err
		}
		if err := sc.scanTemplate(sScope+".headingTemplate", sec.HeadingTemplate); err != nil {
			return err
		}
		if err := sc.scanLiteral(sScope+".emptyText", sec.EmptyText); err != nil {
			return err
		}
		if err := sc.scanTemplate(sScope+".itemTemplate", sec.ItemTemplate); err != nil {
			return err
		}
		if err := sc.scanTemplate(sScope+".itemBlockTemplate", sec.ItemBlockTemplate); err != nil {
			return err
		}
		if err := sc.scanTemplate(sScope+".subsectionHeadingTemplate", sec.SubsectionHeadingTemplate); err != nil {
			return err
		}
		if err := sc.scanTemplate(sScope+".subsectionAltHeadingTemplate", sec.SubsectionAltHeadingTemplate); err != nil {
			return err
		}
		if sec.KVTable != nil {
			if err := scanDSLV2KVTableLiteralsGo(sc, sScope+".kvTable", *sec.KVTable); err != nil {
				return err
			}
		}
		if sec.GroupBy != nil {
			if err := sc.scanLiteral(sScope+".groupBy.defaultGroup", sec.GroupBy.DefaultGroup); err != nil {
				return err
			}
			if err := sc.scanTemplate(sScope+".groupBy.headingTemplate", sec.GroupBy.HeadingTemplate); err != nil {
				return err
			}
		}
		if sec.DedupeBy != nil {
			if err := sc.scanLiteral(sScope+".dedupeBy.mergeSep", sec.DedupeBy.MergeSep); err != nil {
				return err
			}
		}
		for ci, col := range sec.Columns {
			cScope := fmt.Sprintf("%s.columns[%d]", sScope, ci)
			if err := sc.scanLiteral(cScope+".header", col.Header); err != nil {
				return err
			}
			if err := sc.scanTemplate(cScope+".template", col.Template); err != nil {
				return err
			}
			for oi, outc := range col.DefaultOutcomes {
				if err := sc.scanLiteral(fmt.Sprintf("%s.defaultOutcomes[%d]", cScope, oi), outc); err != nil {
					return err
				}
			}
		}
		for _, ivk := range sortedStringKeysGo(sec.ItemVars) {
			if err := scanDSLV2VarLiteralsGo(sc, sScope+".itemVars."+ivk, sec.ItemVars[ivk]); err != nil {
				return err
			}
		}
		for _, rk := range sortedStringKeysGo(sec.RecordFields) {
			if err := sc.scanTemplate(sScope+".recordFields."+rk, sec.RecordFields[rk]); err != nil {
				return err
			}
		}
		if err := scanDSLV2RecordTypesLiteralsGo(sc, sScope+".recordTypes", sec.RecordTypes); err != nil {
			return err
		}
	}
	for li, lt := range em.LinkTemplates {
		if err := sc.scanTemplate(fmt.Sprintf("%s.emit.linkTemplates[%d]", scope, li), lt); err != nil {
			return err
		}
	}
	for _, rk := range sortedStringKeysGo(em.RecordFields) {
		if err := sc.scanTemplate(scope+".emit.recordFields."+rk, em.RecordFields[rk]); err != nil {
			return err
		}
	}
	if err := scanDSLV2RecordTypesLiteralsGo(sc, scope+".emit.recordTypes", em.RecordTypes); err != nil {
		return err
	}
	if spec.Fallback != nil {
		if err := validateDSLV2SpecTemplateLiteralsGo(manifestID, scope+".fallback", *spec.Fallback, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func validateDSL1ExtractLiteralsGo(manifestID, scope string, ext *DeclarativeExtractSpec, depth int) error {
	if ext == nil || depth > 4 {
		return nil
	}
	sc := &branchLiteralScannerGo{manifestID: manifestID}
	for _, pair := range []struct{ name, val string }{
		{"titleTemplate", ext.TitleTemplate},
		{"titleFallbackTemplate", ext.TitleFallbackTemplate},
		{"descriptionTemplate", ext.DescriptionTemplate},
		{"authorTemplate", ext.AuthorTemplate},
		{"blockquoteTemplate", ext.BlockquoteTemplate},
		{"footerItalicTemplate", ext.FooterItalicTemplate},
	} {
		if err := sc.scanTemplate(scope+"."+pair.name, pair.val); err != nil {
			return err
		}
	}
	for _, vk := range sortedStringKeysGo(ext.Vars) {
		v := ext.Vars[vk]
		vScope := scope + ".vars." + vk
		if err := sc.scanTemplate(vScope+".template", v.Template); err != nil {
			return err
		}
		if err := sc.scanTemplate(vScope+".fallbackTemplate", v.FallbackTemplate); err != nil {
			return err
		}
		if err := sc.scanLiteral(vScope+".default", v.Default); err != nil {
			return err
		}
	}
	for i, b := range ext.Bullets {
		bScope := fmt.Sprintf("%s.bullets[%d]", scope, i)
		if err := sc.scanLiteral(bScope+".label", b.Label); err != nil {
			return err
		}
		if err := sc.scanTemplate(bScope+".template", b.Template); err != nil {
			return err
		}
	}
	for si, sec := range ext.Sections {
		sScope := fmt.Sprintf("%s.sections[%d]", scope, si)
		if err := sc.scanLiteral(sScope+".heading", sec.Heading); err != nil {
			return err
		}
		if err := sc.scanTemplate(sScope+".headingTemplate", sec.HeadingTemplate); err != nil {
			return err
		}
		if err := sc.scanTemplate(sScope+".itemTemplate", sec.ItemTemplate); err != nil {
			return err
		}
		for ci, col := range sec.Columns {
			cScope := fmt.Sprintf("%s.columns[%d]", sScope, ci)
			if err := sc.scanLiteral(cScope+".header", col.Header); err != nil {
				return err
			}
			if err := sc.scanTemplate(cScope+".template", col.Template); err != nil {
				return err
			}
		}
		for _, rk := range sortedStringKeysGo(sec.RecordFields) {
			if err := sc.scanTemplate(sScope+".recordFields."+rk, sec.RecordFields[rk]); err != nil {
				return err
			}
		}
	}
	for _, rk := range sortedStringKeysGo(ext.RecordFields) {
		if err := sc.scanTemplate(scope+".recordFields."+rk, ext.RecordFields[rk]); err != nil {
			return err
		}
	}
	if ext.FallbackExtract != nil {
		if err := validateDSL1ExtractLiteralsGo(manifestID, scope+".fallbackExtract", ext.FallbackExtract, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func validateManifestTemplateLiteralsGo(m *DeclarativeAdapterManifest) error {
	if m == nil {
		return nil
	}
	if err := checkTemplatePromptInjectionTextGo(fmt.Sprintf("manifest %q name", m.ID), m.Name); err != nil {
		return err
	}
	if err := checkTemplatePromptInjectionTextGo(fmt.Sprintf("manifest %q description", m.ID), m.Description); err != nil {
		return err
	}
	if m.Extract != nil && len(m.Routes) == 0 {
		if err := validateDSL1ExtractLiteralsGo(m.ID, "extract", m.Extract, 0); err != nil {
			return err
		}
	}
	if m.DSLV2 != nil && len(m.Routes) == 0 && len(m.HTMLRoutes) == 0 {
		if spec, err := m.DSLV2.Get(); err != nil {
			return err
		} else if err := validateDSLV2SpecTemplateLiteralsGo(m.ID, "dslV2", *spec, 0); err != nil {
			return err
		}
	}
	var sharedChecked *dsl.LazySpec
	for i, r := range m.Routes {
		rScope := fmt.Sprintf("routes[%d]", i)
		if err := validateDSL1ExtractLiteralsGo(m.ID, rScope+".extract", &r.Extract, 0); err != nil {
			return err
		}
		if r.DSLV2 != nil && r.DSLV2 == m.DSLV2 {
			// Routes that inherit the manifest's shared spec (P35) hold the same pointer: check it once.
			if sharedChecked == r.DSLV2 {
				continue
			}
			sharedChecked = r.DSLV2
		}
		if r.DSLV2 != nil {
			if spec, err := r.DSLV2.Get(); err != nil {
				return err
			} else if err := validateDSLV2SpecTemplateLiteralsGo(m.ID, rScope+".dslV2", *spec, 0); err != nil {
				return err
			}
		}
	}
	for i, hr := range m.HTMLRoutes {
		hrScope := fmt.Sprintf("htmlRoutes[%d]", i)
		sc := &branchLiteralScannerGo{manifestID: m.ID}
		for _, pair := range []struct{ name, val string }{
			{"titleTemplate", hr.TitleTemplate},
			{"titleFallbackTemplate", hr.TitleFallbackTemplate},
			{"blockquoteTemplate", hr.BlockquoteTemplate},
			{"metaItalicTemplate", hr.MetaItalicTemplate},
		} {
			if err := sc.scanTemplate(hrScope+"."+pair.name, pair.val); err != nil {
				return err
			}
		}
		for bi, b := range hr.Bullets {
			if err := sc.scanLiteral(fmt.Sprintf("%s.bullets[%d].label", hrScope, bi), b.Label); err != nil {
				return err
			}
			if err := sc.scanTemplate(fmt.Sprintf("%s.bullets[%d].template", hrScope, bi), b.Template); err != nil {
				return err
			}
		}
		if err := validateDSL1ExtractLiteralsGo(m.ID, hrScope+".extract", hr.Extract, 0); err != nil {
			return err
		}
		if hr.DSLV2 != nil && hr.DSLV2 == m.DSLV2 {
			if sharedChecked == hr.DSLV2 {
				continue
			}
			sharedChecked = hr.DSLV2
		}
		if hr.DSLV2 != nil {
			if spec, err := hr.DSLV2.Get(); err != nil {
				return err
			} else if err := validateDSLV2SpecTemplateLiteralsGo(m.ID, hrScope+".dslV2", *spec, 0); err != nil {
				return err
			}
		}
	}
	return nil
}
