package adaptercompile

import (
	"cmp"
	"slices"
	"strings"
)

// collationOrder is the order in which dictionaries sort ASCII: punctuation, digits, then letters whatever their case.
// The generated files have always been sorted this way, so "shopify-hydrogen" comes before "shopify.yaml".
const collationOrder = " _-,;:!?.'\"()[]{}@*/\\&#%`^+<=>|~$0123456789abcdefghijklmnopqrstuvwxyz"

func compareNames(a, b string) int {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	for i := 0; i < len(la) && i < len(lb); i++ {
		if c := cmp.Compare(strings.IndexByte(collationOrder, la[i]), strings.IndexByte(collationOrder, lb[i])); c != 0 {
			return c
		}
	}
	if c := cmp.Compare(len(la), len(lb)); c != 0 {
		return c
	}
	// Same letters: lower case first.
	return cmp.Compare(b, a)
}

func sortedNames(names []string) []string {
	out := slices.Clone(names)
	slices.SortFunc(out, compareNames)
	return slices.Compact(out)
}
