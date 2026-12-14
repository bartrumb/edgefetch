package dsl

import (
	"encoding/json"
	"strings"
)

// maxEncodedListBytes bounds a JSON-LD string that DecodeJSONLDListStrings tries to decode.
const maxEncodedListBytes = 1024

// DecodeJSONLDListStrings replaces each property of one JSON-LD node whose text is itself a JSON list of strings, such
// as `"employmentType": "[\"FULL_TIME\"]"`, with that list. A list of one entry becomes the entry. Some job boards
// encode their values twice, and a reader would print the brackets and quotes as page text.
func DecodeJSONLDListStrings(node map[string]any) {
	for k, v := range node {
		s, ok := v.(string)
		if !ok || len(s) < 4 || len(s) > maxEncodedListBytes || s[0] != '[' || s[len(s)-1] != ']' {
			continue
		}
		if !strings.HasPrefix(strings.TrimLeft(s[1:], " \t\r\n"), `"`) {
			continue
		}
		var list []string
		if json.Unmarshal([]byte(s), &list) != nil {
			continue
		}
		if len(list) == 1 {
			node[k] = list[0]
			continue
		}
		out := make([]any, len(list))
		for i, el := range list {
			out[i] = el
		}
		node[k] = out
	}
}
