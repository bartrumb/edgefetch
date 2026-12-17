package dsl

// PRIMITIVES-RFC P19-P22 listing primitives: shared validation messages and rules.
//
//   - P19 `caseInsensitive` on a condition leaf's `field` (ops_guards_text.go evalConditionLeaf)
//   - P20 section `limitAfterRequire` (emitter.go), and its batch 22 extension `rowNumberVar` (kept-row ordinal)
//   - P21 `pagination.pageSize` (emitter.go applyPaginationMeta)
//   - P22 `findArray` collection source (find_array.go)
//
// hub/scripts/adapter-schema-and-docs.mjs mirrors these rules; testdata/listing_primitives_validation_cases.json is
// the case table both validators run.

const (
	// ConditionCaseInsensitiveErr rejects `caseInsensitive` on a condition leaf without `field`.
	ConditionCaseInsensitiveErr = "requires field"
	// LimitAfterRequireErr rejects `limitAfterRequire` on a section that cannot use it.
	LimitAfterRequireErr = "requires requireItemVar and columns or itemBlockTemplate, and cannot be combined with groupBy, autoColumns or recordLimit"
	// PageSizeErrRange rejects a `pagination.pageSize` outside 1..MaxCollectionItems.
	PageSizeErrRange = "must be 1..2000"
	// PageSizeErrCombo rejects `pagination.pageSize` next to an option that drops truncation.
	PageSizeErrCombo = "cannot be combined with omitTruncated or totalOnly"
	// FindArrayErrKeys rejects an empty `findArray.keys` / `findArray.itemKeys`.
	FindArrayErrKeys = "must list at least one key"
	// FindArrayErrTooMany rejects more than MaxFindArrayKeys entries.
	FindArrayErrTooMany = "has more than 16 keys"
	// FindArrayErrKey rejects a blank or dotted key (keys are single object keys, not paths).
	FindArrayErrKey = "entries must be non-empty keys without dots"
	// FindArrayErrDepth rejects a `findArray.maxDepth` outside 0..MaxFindArrayDepth.
	FindArrayErrDepth = "must be 0..8"
	// RowNumberVarErrName rejects a `rowNumberVar` that is not a plain name or that shadows another row name.
	RowNumberVarErrName = "must be a name of 1..64 letters, digits or underscores, not starting with a digit, and not index1, requireItemVar or an itemVars key"
	// RowNumberVarErrRender rejects `rowNumberVar` on a section that renders no per-row output.
	RowNumberVarErrRender = "requires columns, itemTemplate or itemBlockTemplate, and cannot be combined with autoColumns"
	// LimitVarErrName rejects a `limitVar` that is not a plain top-level var name.
	LimitVarErrName = "must be a var name of 1..64 letters, digits or underscores, not starting with a digit"
	// LimitVarErrCombo rejects `limitVar` next to `limit` or a non-collection section kind.
	LimitVarErrCombo = "cannot be combined with limit, textVar, treeComments or kvTable"
	// FindArrayErrSource rejects `findArray` next to another collection source.
	FindArrayErrSource = "cannot be combined with arrayPath, arrayPaths, asArray, scalarRows, objectEntries or parallelArrays"
	// ListStyleBullet, ListStyleOrdered and ListStyleNone are the valid non-empty `SectionSpec.ListStyle` modes.
	ListStyleBullet  = "bullet"
	ListStyleOrdered = "ordered"
	ListStyleNone    = "none"
	// ListStyleErrValue rejects an unknown `listStyle` value.
	ListStyleErrValue = "must be bullet, ordered or none"
	// ListStyleErrItemTemplate rejects `listStyle` when `itemTemplate` is unset.
	ListStyleErrItemTemplate = "requires itemTemplate"
)

// ValidateConditionCaseInsensitive reports the P19 rule for one condition leaf.
func ValidateConditionCaseInsensitive(c ConditionSpec) string {
	if c.CaseInsensitive && c.Field == "" && len(c.Fields) == 0 {
		return "caseInsensitive " + ConditionCaseInsensitiveErr
	}
	return ""
}

// ValidateLimitAfterRequire reports the P20 rule for a section ("" when valid or unused).
func ValidateLimitAfterRequire(sec SectionSpec) string {
	if !sec.LimitAfterRequire {
		return ""
	}
	if sec.RequireItemVar == "" || (len(sec.Columns) == 0 && sec.ItemBlockTemplate == "") || sec.GroupBy != nil || sec.AutoColumns != nil || sec.RecordLimit > 0 {
		return "limitAfterRequire " + LimitAfterRequireErr
	}
	return ""
}

// MaxRowNumberVarLen bounds the length of a section `rowNumberVar` name.
const MaxRowNumberVarLen = 64

// ValidateRowNumberVar reports the batch 22 `rowNumberVar` rule for a section ("" when valid or unused).
func ValidateRowNumberVar(sec SectionSpec) string {
	name := sec.RowNumberVar
	if name == "" {
		return ""
	}
	okName := len(name) <= MaxRowNumberVarLen && !(name[0] >= '0' && name[0] <= '9')
	for i := 0; okName && i < len(name); i++ {
		c := name[i]
		okName = c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
	}
	if _, shadows := sec.ItemVars[name]; !okName || shadows || name == "index1" || name == sec.RequireItemVar {
		return "rowNumberVar " + RowNumberVarErrName
	}
	if (len(sec.Columns) == 0 && sec.ItemTemplate == "" && sec.ItemBlockTemplate == "") || sec.AutoColumns != nil {
		return "rowNumberVar " + RowNumberVarErrRender
	}
	return ""
}

// ValidateLimitVar reports the batch 28 `limitVar` rule for a section ("" when valid or unused).
func ValidateLimitVar(sec SectionSpec) string {
	name := sec.LimitVar
	if name == "" {
		return ""
	}
	okName := len(name) <= MaxRowNumberVarLen && !(name[0] >= '0' && name[0] <= '9')
	for i := 0; okName && i < len(name); i++ {
		c := name[i]
		okName = c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
	}
	if !okName {
		return "limitVar " + LimitVarErrName
	}
	if sec.Limit != 0 || sec.TextVar != "" || sec.TreeComments != nil || sec.KVTable != nil {
		return "limitVar " + LimitVarErrCombo
	}
	return ""
}

// ValidateListStyle reports the batch 35 `listStyle` rule for a section ("" when valid or unused).
func ValidateListStyle(sec SectionSpec) string {
	if sec.ListStyle == "" {
		return ""
	}
	if sec.ListStyle != ListStyleBullet && sec.ListStyle != ListStyleOrdered && sec.ListStyle != ListStyleNone {
		return "listStyle " + ListStyleErrValue
	}
	if sec.ItemTemplate == "" {
		return "listStyle " + ListStyleErrItemTemplate
	}
	return ""
}

// ValidatePageSize reports the P21 rule for pagination ("" when valid or unused).
func ValidatePageSize(pg *PaginationSpec) string {
	if pg == nil || pg.PageSize == 0 {
		return ""
	}
	if pg.PageSize < 0 || pg.PageSize > MaxCollectionItems {
		return "pagination.pageSize " + PageSizeErrRange
	}
	if pg.OmitTruncated || pg.TotalOnly {
		return "pagination.pageSize " + PageSizeErrCombo
	}
	return ""
}
