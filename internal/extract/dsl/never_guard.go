package dsl

import "reflect"

// `guard: { never: true }` declares a route (or one variant branch) that never emits. It replaces the
// contradictory probe pair (`requireAnyProbe: ["<"]` + `rejectAnyProbe: ["<"]`) that companion adapters used to
// keep an htmlRoute that only exists so the page falls through to twin upgrades and the primary extractors.
//
// Runtime: Execute returns (nil, false) for a spec whose own guard has `never: true`, before it reads the body,
// evaluates variants or tries the fallback. Inside a variant branch the branch is chosen by its `when` and then
// emits nothing; later variants are not tried (the same first-match rule as every other branch).

// NeverGuardErrOtherKeys and NeverGuardErrBranches are the validation messages shared with the JS manifest
// compiler (hub/scripts/adapter-schema-and-docs.mjs) and the case table testdata/never_guard_validation_cases.json.
const (
	NeverGuardErrOtherKeys = "guard.never: excludes every other guard key"
	NeverGuardErrBranches  = "guard.never: a spec that never emits cannot have variants or fallback"
	NeverGuardErrDefaults  = "guard.never: not allowed in defaults (set it on the branch)"
)

// IsNeverGuard reports whether g declares a route that never emits.
func IsNeverGuard(g *GuardSpec) bool {
	return g != nil && g.Never
}

// ValidateNeverGuard checks the `guard.never` rules for one spec level (not its variants or fallback, which are
// validated as specs of their own). It returns "" when the spec has no `never` guard or obeys the rules.
func ValidateNeverGuard(spec Spec) string {
	if !IsNeverGuard(spec.Guard) {
		return ""
	}
	gv := reflect.ValueOf(*spec.Guard)
	gt := gv.Type()
	for i := 0; i < gt.NumField(); i++ {
		if gt.Field(i).Name == "Never" {
			continue
		}
		if !gv.Field(i).IsZero() {
			return NeverGuardErrOtherKeys
		}
	}
	if len(spec.Variants) > 0 || spec.Fallback != nil {
		return NeverGuardErrBranches
	}
	return ""
}
