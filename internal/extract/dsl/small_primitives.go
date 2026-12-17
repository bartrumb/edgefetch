package dsl

// PRIMITIVES-RFC P14-P17 small primitives: shared validation messages and rules.
//
//   - P14 regex `mode: findAll` (ops_scalar.go evalRegexFindAll)
//   - P15 `caseInsensitive` key lookup on vars and collections (types.go GetByDotPathFold)
//   - P16 `emit.headingTemplate` (emitter.go)
//   - P17 `sanitizeUntrusted` step (ops_scalar.go evalSanitizeUntrustedStep)
//
// hub/scripts/adapter-schema-and-docs.mjs mirrors these rules; testdata/small_primitives_validation_cases.json is
// the case table both validators run.

const (
	// CaseInsensitiveErrVar rejects `caseInsensitive` on a var with nothing to look up.
	CaseInsensitiveErrVar = "requires paths or lenOf"
	// CaseInsensitiveErrCollection rejects `caseInsensitive` on a collection without an array path.
	CaseInsensitiveErrCollection = "requires arrayPath or arrayPaths"
	// MaxHeadingTemplateBytes bounds `emit.headingTemplate`.
	MaxHeadingTemplateBytes = 512
	// HeadingTemplateErrLen rejects an oversized `emit.headingTemplate`.
	HeadingTemplateErrLen = "must be <= 512 bytes"
	// OmitTruncatedErr rejects `pagination.omitTruncated` next to an option that sets or derives truncation.
	OmitTruncatedErr = "cannot be combined with truncatedVar, omitFalseTruncated, cursorMode or totalOnly"
)

// ValidateCaseInsensitiveVar reports the P15 rule for a var: `caseInsensitive` needs `paths` or `lenOf`.
func ValidateCaseInsensitiveVar(v VarSpec) string {
	if v.CaseInsensitive && len(v.Paths) == 0 && v.LenOf == "" {
		return "caseInsensitive " + CaseInsensitiveErrVar
	}
	return ""
}
