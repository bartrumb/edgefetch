package dsl

import (
	"fmt"
	"strings"
)

// PRIMITIVES-RFC P24: `objectEntries.valueField` turns the scalar entries of an object map into rows.
//
// A plain `objectEntries` source walks the sorted keys of a map of objects and clones each child object with its
// key in `keyField`. String maps (the `dlKv` reader's `<dt>`/`<dd>` pairs, a JSON `{"label": "value"}` block)
// produced no rows, so a sorted `- **key**: value` list over them needed Go. With `valueField` set, a string,
// number or bool entry yields `{<keyField>: key, <valueField>: value}`; object entries are cloned as before and
// null, array and nested values are still skipped. Rows keep the sorted key order and the MaxCollectionItems cap.

// MaxObjectEntriesValueField caps the length of `objectEntries.valueField`.
const MaxObjectEntriesValueField = 64

// ValidateObjectEntries checks one `objectEntries` source ("" when valid or unused). Messages are shared with
// validateObjectEntriesV2 in hub/scripts/adapter-schema-and-docs.mjs through
// testdata/object_entries_validation_cases.json.
func ValidateObjectEntries(oe *ObjectEntriesSpec) string {
	if oe == nil || oe.ValueField == "" {
		return ""
	}
	if strings.TrimSpace(oe.ValueField) != oe.ValueField {
		return "objectEntries.valueField must not have leading or trailing spaces"
	}
	if len(oe.ValueField) > MaxObjectEntriesValueField {
		return fmt.Sprintf("objectEntries.valueField must be <= %d chars", MaxObjectEntriesValueField)
	}
	keyField := oe.KeyField
	if keyField == "" {
		keyField = "key"
	}
	if oe.ValueField == keyField {
		return "objectEntries.valueField must differ from keyField"
	}
	return ""
}
