package extract

import "strings"

// unicodeTagMark is an invisible Unicode tag character. Appending it makes DetectPromptInjection report tag characters
// that stood in a part of the state that was too long to keep.
const unicodeTagMark = "\U000E0069"

// injectionText gathers the decoded strings of page state that the prompt-injection check must read: the record tables
// and prose made from the state leave some of them out.
type injectionText struct {
	chunks        []string
	size          int
	sawUnicodeTag bool

	visited       int  // containers and strings seen by walk
	maxDepth      int  // depth at which walk stops
	trim          bool // drop surrounding white space of each string
	allContainers bool // also read containers that hold page machinery, such as locale and build data
}

const maxInjectionTextNodes = 100_000

func (t *injectionText) add(s string) {
	if strings.IndexByte(s, '&') >= 0 {
		s = decodeBasicEntitiesSchemaGo(s)
	}
	if !t.sawUnicodeTag && HasRawOrEncodedUnicodeTag(s) {
		t.sawUnicodeTag = true
	}
	if t.size < maxStatePIBytesHydrateGo {
		if part := sliceUTF8CleanBytesSchemaGo(s, maxStatePIBytesHydrateGo-t.size); part != "" {
			t.chunks = append(t.chunks, part)
			t.size += len(part)
		}
	}
}

// walk adds every string below node.
func (t *injectionText) walk(node any, depth int) {
	if depth > t.maxDepth || t.visited > maxInjectionTextNodes {
		return
	}
	switch v := node.(type) {
	case string:
		if t.trim {
			v = strings.TrimSpace(v)
		}
		if v != "" {
			t.visited++
			t.add(v)
		}
	case []any:
		if len(v) == 0 {
			return
		}
		t.visited++
		for _, item := range v {
			if t.visited > maxInjectionTextNodes {
				return
			}
			t.walk(item, depth+1)
		}
	case map[string]any:
		if len(v) == 0 {
			return
		}
		t.visited++
		for _, k := range sortedMapKeysSchemaGo(v) {
			if t.visited > maxInjectionTextNodes {
				return
			}
			if unsafeObjectKeysHydrateGo[k] || !t.allContainers && skipWalkKeysHydrateGo[strings.ToLower(k)] {
				continue
			}
			t.walk(v[k], depth+1)
		}
	}
}

// texts returns the collected strings, with a mark when a Unicode tag character was seen.
func (t *injectionText) texts() []string {
	if t.sawUnicodeTag {
		return append(t.chunks, unicodeTagMark)
	}
	return t.chunks
}
