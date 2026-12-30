package extract

import (
	"encoding/json"
	"fmt"
	"strings"
)

// inertiaPage renders the props of an Inertia page object as Markdown sections.
type inertiaPage struct {
	baseURL     string
	htmlToMD    func(frag, base string) (string, []string)
	title       string
	description string
	visited     int
}

const maxInertiaProps = 400

func formatInertiaPage(inertiaObj map[string]any, baseURL string, htmlToMD func(frag, base string) (string, []string), rawHasUnicodeTag bool) *HydratedFrameworkStateResult {
	rawComponent, _ := inertiaObj["component"].(string)
	component := strings.TrimSpace(strings.ReplaceAll(preEscapeUntrustedInlineHydrate(rawComponent, 200), "`", " "))
	if component == "" {
		return nil
	}
	props, _ := inertiaObj["props"].(map[string]any)
	if len(props) == 0 {
		return nil
	}
	p := &inertiaPage{baseURL: baseURL, htmlToMD: htmlToMD}
	propSections := p.sections(props, 0)
	if len(propSections) == 0 {
		return nil
	}

	heading := preEscapeUntrustedInlineHydrate(p.title, 180)
	if heading == "" {
		heading = preEscapeUntrustedInlineHydrate(strings.ReplaceAll(component, "/", " — "), 180)
	}
	sections := append([]string{
		"# " + strings.Join(strings.Fields(heading), " "),
		fmt.Sprintf("- **Inertia Component**: `%s`", component),
	}, propSections...)
	out := &HydratedFrameworkStateResult{
		Title:       p.title,
		Description: p.description,
		Markdown:    strings.TrimSpace(strings.Join(sections, "\n\n")),
		Framework:   "inertia",
	}
	if records := distillRecords(props, baseURL, 250); records != nil {
		out.addRecords(records)
	}
	injection := injectionText{maxDepth: 18, allContainers: true, sawUnicodeTag: rawHasUnicodeTag}
	injection.walk(inertiaObj, 0)
	out.RawDecodedStringsForPICheck = strings.Join(injection.texts(), "\n")
	return out
}

// sections returns one bullet list of the short values, followed by a block for each long text, list and object.
func (p *inertiaPage) sections(obj map[string]any, depth int) []string {
	if depth > 3 || p.visited > maxInertiaProps {
		return nil
	}
	var bullets, blocks []string
	for _, key := range sortedMapKeysSchema(obj) {
		p.visited++
		if p.visited > maxInertiaProps {
			break
		}
		value := obj[key]
		lower := strings.ToLower(key)
		if unsafeObjectKeysHydrate[key] || inertiaSkipPropKeysHydrate[lower] || value == nil || value == "" {
			continue
		}
		if auth, ok := value.(map[string]any); ok && lower == "auth" && auth["user"] == nil {
			continue
		}
		label := inertiaLabel(key)
		switch typed := value.(type) {
		case string:
			bullet, block := p.text(lower, typed)
			if block != "" {
				blocks = append(blocks, block)
			}
			if bullet != "" {
				bullets = append(bullets, "- **"+label+"**: "+bullet)
			}
		case float64, int, int64, json.Number, bool:
			if scalar := preEscapeUntrustedInlineHydrate(typed, 120); scalar != "" {
				bullets = append(bullets, "- **"+label+"**: "+scalar)
			}
		case []any:
			bullet, block := p.list(typed[:min(len(typed), 40)])
			if block != "" {
				blocks = append(blocks, "### "+label+"\n\n"+block)
			}
			if bullet != "" {
				bullets = append(bullets, "- **"+label+"**: "+bullet)
			}
		case map[string]any:
			if depth >= 2 {
				continue
			}
			if nested := p.sections(typed, depth+1); len(nested) > 0 {
				blocks = append(blocks, "##"+strings.Repeat("#", depth)+" "+label+"\n\n"+strings.Join(nested, "\n\n"))
			}
		}
	}
	if len(bullets) == 0 {
		return blocks
	}
	return append([]string{strings.Join(bullets, "\n")}, blocks...)
}

// text returns a bullet value for a short string or a block for prose, and remembers the page's title and description.
func (p *inertiaPage) text(lowerKey, raw string) (bullet, block string) {
	clean := strings.TrimSpace(StripInvisibleSchemaChars(raw))
	if clean == "" {
		return "", ""
	}
	isProse := len(clean) >= 80
	switch lowerKey {
	case "title", "pagetitle", "headline", "name":
		if p.title == "" && len(clean) <= 180 {
			p.title = SanitizeScrapedMetadataField(clean, 180)
		}
	case "description", "summary", "excerpt":
		if p.description == "" && len(clean) >= 20 && len(clean) <= 400 && !reAnyAlphaTagHydrate.MatchString(clean) {
			p.description = SanitizeScrapedMetadataField(clean, 400)
		}
	case "body", "content", "markdown", "html", "descriptionhtml":
		isProse = true
	}
	if isProse && containsWhitespaceHydrate(clean) {
		return "", p.richText(clean)
	}
	return preEscapeUntrustedInlineHydrate(clean, 300), ""
}

// richText converts HTML or text to Markdown without raw tags or unsafe links.
func (p *inertiaPage) richText(raw string) string {
	text := strings.TrimSpace(StripInvisibleSchemaChars(raw))
	if text == "" {
		return ""
	}
	if strings.IndexByte(text, '<') >= 0 && reInertiaHTMLTagHydrate.MatchString(text) {
		text = strings.TrimSpace(StripInvisibleSchemaChars(convertHTMLFragmentHydrate(text, p.baseURL, p.htmlToMD)))
	} else {
		text = preEscapeLtDecodeEntitiesHydrate(text)
	}
	return strings.ReplaceAll(neutralizeAllUnsafeMarkdownLinksLinear(text), "<", "&lt;")
}

func isInertiaScalar(v any) bool {
	switch v.(type) {
	case string, float64, int, int64, json.Number, bool:
		return true
	}
	return false
}

// list returns scalars as one bullet value, and objects as a table or a list of labels. Mixed lists are left out.
func (p *inertiaPage) list(items []any) (bullet, block string) {
	var scalars []string
	var objects []map[string]any
	scalarCount := 0
	for _, item := range items {
		if object, ok := item.(map[string]any); ok {
			objects = append(objects, object)
		} else if isInertiaScalar(item) {
			scalarCount++
			if s := preEscapeUntrustedInlineHydrate(item, 160); s != "" {
				scalars = append(scalars, s)
			}
		}
	}
	switch len(items) {
	case 0:
		return "", ""
	case scalarCount:
		return strings.Join(scalars, ", "), ""
	case len(objects):
		if columns := scalarColumns(objects[0]); len(columns) >= 2 {
			return "", inertiaTable(objects, columns)
		}
		return "", p.labelList(objects)
	}
	return "", ""
}

// scalarColumns returns at most six keys of the first row that hold plain values.
func scalarColumns(row map[string]any) []string {
	var columns []string
	for _, key := range sortedMapKeysSchema(row) {
		if !unsafeObjectKeysHydrate[key] && isInertiaScalar(row[key]) {
			columns = append(columns, key)
			if len(columns) == 6 {
				break
			}
		}
	}
	return columns
}

func inertiaTable(rows []map[string]any, columns []string) string {
	line := func(cell func(column string) string) string {
		cells := make([]string, len(columns))
		for i, column := range columns {
			cells[i] = cell(column)
		}
		return "| " + strings.Join(cells, " | ") + " |"
	}
	lines := []string{
		line(func(column string) string { return inertiaCell(column) }),
		line(func(string) string { return "---" }),
	}
	for _, row := range rows {
		lines = append(lines, line(func(column string) string { return inertiaCell(row[column]) }))
	}
	return strings.Join(lines, "\n")
}

func (p *inertiaPage) labelList(objects []map[string]any) string {
	var lines []string
	for _, object := range objects {
		label := preEscapeUntrustedInlineHydrate(firstNonNilSchema(object["title"], object["name"], object["label"], object["id"]), 160)
		if label == "" {
			continue
		}
		text, ok := object["body"].(string)
		if !ok {
			text, _ = object["description"].(string)
		}
		if description := strings.Join(strings.Fields(p.richText(text)), " "); description != "" {
			lines = append(lines, fmt.Sprintf("- **%s**: %s", label, truncateProseUTF16WordEllipsis(description, 400)))
		} else {
			lines = append(lines, "- "+label)
		}
	}
	return strings.Join(lines, "\n")
}

var inertiaLabelMarkup = strings.NewReplacer("*", "", "_", "", "`", "", "[", "", "]", "", "|", "")

// inertiaLabel makes a property name safe in a heading or in bold text.
func inertiaLabel(key string) string {
	label := strings.TrimLeft(preEscapeUntrustedInlineHydrate(key, 120), "# \t")
	if label = strings.TrimSpace(inertiaLabelMarkup.Replace(label)); label == "" {
		return "field"
	}
	return label
}

func inertiaCell(value any) string {
	cell := preEscapeUntrustedInlineHydrate(value, 160)
	if cell == "" {
		return "-"
	}
	return strings.ReplaceAll(cell, "|", `\|`)
}
