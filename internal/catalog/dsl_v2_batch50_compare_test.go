package catalog

// The fact comparison of internal/extract/dsl_v2_batch50_compare_test.go, for the storefronts of this package.

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

var (
	// b50ScriptText also matches a script URL that the old sanitizer replaced with "#".
	b50ScriptText = regexp.MustCompile(`(?i)javascript:|\]\(#\)|^(?:- SKU: )?&?(?:amp;)?#8203;$|^- SKU:$`)
	b50Claims     = regexp.MustCompile(`variants\[[0-9]+\]\.(?:available|currency)$`)
	b50Code       = regexp.MustCompile("`[^`\n]*`")
	b50Space      = regexp.MustCompile(`\s+`)
	b50Tags       = regexp.MustCompile(`</?[a-z][a-z0-9]{0,5}>`)
	b50Origin     = regexp.MustCompile(`(https://example\.com)/([\s)|]|$)`)
)

// b50Plain undoes escaping, code spans and spacing, which the Go formatters and the shared emitter apply differently.
func b50Plain(s string) string {
	s = strings.NewReplacer(`\u0026`, "&", `\u003c`, "<", `\u003e`, ">").Replace(s)
	for range 4 {
		s = stdhtml.UnescapeString(s)
	}
	// A backtick inside a code span reads as an apostrophe or is dropped, depending on the field.
	s = b50Code.ReplaceAllStringFunc(s, func(code string) string { return strings.ReplaceAll(code, "'", "") })
	s = strings.NewReplacer(`\`, "", "\u00a0", " ", "`", "", "*", "", "](<", "](", "\u200b", "").Replace(s)
	s = b50Tags.ReplaceAllString(s, "")
	s = b50Origin.ReplaceAllString(s, "$1$2")
	return strings.TrimSpace(strings.ReplaceAll(b50Space.ReplaceAllString(s, " "), "] (", "]("))
}

// b50Lost lists every fact of the Go result that the spec result does not have. Data only the spec has is not listed.
func b50Lost(legacy, spec *extract.DeclarativePostFetchResult) (lost []string) {
	miss := func(what string, want, got any) {
		if want == "unknown" && strings.Contains(spec.Markdown, "**Availability**") {
			return // the page names a stock state that the Go did not know, such as Discontinued
		}
		if b50ScriptText.MatchString(b50Plain(fmt.Sprint(want))) {
			return // the DSL drops text that is a script URL or a zero-width space
		}
		lost = append(lost, fmt.Sprintf("%s: Go %.300q, spec %.300q", what, fmt.Sprint(want), fmt.Sprint(got)))
	}
	if spec == nil {
		if strings.Contains(strings.ToLower(legacy.Title), "javascript:") {
			return nil // a product named by a script URL
		}
		return []string{"the spec refuses the page"}
	}
	for _, f := range [][3]string{{"title", legacy.Title, spec.Title}, {"author", legacy.Author, spec.Author}, {"published", legacy.PublishedTime, spec.PublishedTime}} {
		if w, g := b50Plain(f[1]), b50Plain(f[2]); w != "" && w != g {
			miss(f[0], w, g)
		}
	}
	if w := b50Head(legacy.Description, 60); !strings.Contains(b50Plain(spec.Description), w) {
		miss("description", w, spec.Description)
	}
	for _, l := range legacy.Links {
		if !slices.Contains(spec.Links, l) {
			miss("link", l, spec.Links)
		}
	}
	var want, got any
	wantRaw, _ := json.Marshal(legacy.Records)
	gotRaw, _ := json.Marshal(spec.Records)
	_ = json.Unmarshal(wantRaw, &want)
	_ = json.Unmarshal(gotRaw, &got)
	b50Covers("records", want, got, miss)

	md := b50Plain(spec.Markdown)
	var rows [][]string
	for _, l := range strings.Split(spec.Markdown, "\n") {
		if strings.HasPrefix(l, "|") {
			rows = append(rows, b50Cells(l))
		}
	}
	for _, l := range strings.Split(legacy.Markdown, "\n") {
		if strings.HasPrefix(l, "|") {
			want := b50Cells(l)
			if !slices.ContainsFunc(rows, func(r []string) bool { return b50RowCovers(want, r) }) {
				miss("table row", l, "")
			}
		} else if w := b50Plain(l); !strings.Contains(md, w) {
			miss("text", w, "")
		}
	}
	return lost
}

func b50Head(s string, n int) string {
	r := []rune(b50Plain(s))
	return strings.TrimSpace(string(r[:min(len(r), n)]))
}

func b50Cells(row string) []string {
	cells := strings.Split(strings.Trim(strings.ReplaceAll(row, `\|`, "&#124;"), "|"), "|")
	for i, c := range cells {
		if cells[i] = b50Plain(c); cells[i] == "-" {
			cells[i] = ""
		}
	}
	return cells
}

func b50RowCovers(want, got []string) bool {
	if len(want) > len(got) {
		return false
	}
	for i, w := range want {
		if w != "" && w != got[i] {
			return false
		}
	}
	return true
}

func b50Covers(path string, want, got any, miss func(string, any, any)) {
	switch w := want.(type) {
	case map[string]any:
		g, _ := got.(map[string]any)
		for _, k := range slices.Sorted(maps.Keys(w)) {
			b50Covers(path+"."+k, w[k], g[k], miss)
		}
	case []any:
		g, _ := got.([]any)
		if len(g) < len(w) {
			miss(path, want, got)
			return
		}
		for i := range w {
			b50Covers(fmt.Sprintf("%s[%d]", path, i), w[i], g[i], miss)
		}
	case string:
		g, isText := got.(string)
		if !isText && got != nil {
			g = fmt.Sprint(got)
		}
		if strings.HasSuffix(path, "descriptionText") {
			if !strings.HasPrefix(b50Head(g, 200), b50Head(w, 100)) {
				miss(path, want, got)
			}
		} else if b50Plain(w) != "" && b50Plain(w) != b50Plain(g) {
			miss(path, want, got)
		}
	case nil:
		// A stock or currency that the Go did not know must not appear from nowhere.
		if got != nil && b50Claims.MatchString(path) {
			miss(path, "unknown", got)
		}
	default:
		if want != got {
			miss(path, want, got)
		}
	}
}
