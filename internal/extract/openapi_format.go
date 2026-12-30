package extract

import (
	"strconv"
	"strings"
)

// How much of a large API description is shown.
const (
	maxOpenAPITableRows   = 150
	maxOpenAPIOperations  = 60
	maxOpenAPIParams      = 12
	maxOpenAPIResponses   = 6
	maxOpenAPIAuthSchemes = 12
	maxOpenAPISchemas     = 30
	maxOpenAPISchemaProps = 10
)

// openAPISpec is an OpenAPI 3.x or Swagger 2.0 description. raw is its JSON text, which has the order of the keys.
type openAPISpec struct {
	root       map[string]any
	components map[string]any
	raw        []byte
}

// formatOpenAPISpec renders an API description as a Markdown reference, or returns nil when parsed is not one.
func formatOpenAPISpec(parsed any, jsonBytes []byte) *FormattedPayloadDoc {
	root, ok := parsed.(map[string]any)
	if !ok {
		return nil
	}
	version := openAPIVersion(root)
	paths, hasPaths := root["paths"].(map[string]any)
	if version == "" || !hasPaths {
		return nil
	}
	components, _ := root["components"].(map[string]any)
	spec := openAPISpec{root: root, components: components, raw: jsonBytes}

	info, _ := root["info"].(map[string]any)
	title := strings.TrimSpace(jsonScalarToStringFmt(info["title"]))
	if title == "" {
		title = "API Specification"
	}
	description := trimmedText(info, "description")
	summary := truncateProseUTF16WordEllipsis(strings.Join(strings.Fields(stripMarkdownLinksToLabelsLinearFmt(description)), " "), 300)

	var sections []string
	add := func(heading, body string) {
		if body != "" {
			sections = append(sections, underHeading(heading, body))
		}
	}
	add("", openAPITitleLine(title, strings.TrimSpace(jsonScalarToStringFmt(info["version"])), version))
	if description != "" {
		sections = append(sections, escapeDeclMarkdownBlock(description))
	}
	add("Servers", spec.servers())
	add("Authentication", spec.authSchemes())
	table, operations, count := spec.operations(paths)
	add("Endpoints ("+strconv.Itoa(count)+")", table)
	add("Operations", operations)
	add("Schemas", spec.schemas())

	return &FormattedPayloadDoc{
		Title:       SanitizeScrapedMetadataField(title, 512),
		Description: SanitizeScrapedMetadataField(summary, 300),
		Markdown:    SanitizeScrapedMarkdown(strings.Join(sections, "\n\n")),
		Structured:  parsed,
	}
}

// openAPIVersion returns the format and its version, such as "OpenAPI 3.1.0", or "" when root is in neither format.
func openAPIVersion(root map[string]any) string {
	openAPI := strings.TrimSpace(jsonScalarToStringFmt(root["openapi"]))
	swagger := strings.TrimSpace(jsonScalarToStringFmt(root["swagger"]))
	if swagger == "2" { // YAML reads an unquoted 2.0 as a number
		swagger = "2.0"
	}
	if !strings.HasPrefix(openAPI, "3.") && !strings.HasPrefix(swagger, "2.") {
		return ""
	}
	if openAPI != "" {
		return "OpenAPI " + openAPI
	}
	return "Swagger " + swagger
}

func openAPITitleLine(title, apiVersion, format string) string {
	clean := func(s string) string { return escapeDeclMarkdownBrackets(SanitizeScrapedMeta(s)) }
	detail := clean(format)
	if v := clean(apiVersion); v != "" {
		detail = "v" + v + " — " + detail
	}
	return "# " + clean(title) + " (" + detail + ")"
}

func trimmedText(obj map[string]any, field string) string {
	s, _ := obj[field].(string)
	return strings.TrimSpace(s)
}

func inlineCode(s string) string {
	return "`" + sanitizeDeclInlineCodeVal(s) + "`"
}

func (s openAPISpec) servers() string {
	if servers, _ := s.root["servers"].([]any); len(servers) > 0 {
		var lines []string
		for _, el := range servers {
			server, _ := el.(map[string]any)
			address := trimmedText(server, "url")
			if address == "" {
				continue
			}
			line := "- " + inlineCode(address)
			if description := trimmedText(server, "description"); description != "" {
				line += " — " + escapeDeclMarkdownBrackets(description)
			}
			lines = append(lines, line)
		}
		return strings.Join(lines, "\n")
	}
	// Swagger 2.0 has the parts of one address.
	host := trimmedText(s.root, "host")
	if host == "" {
		return ""
	}
	scheme := "https"
	if schemes, _ := s.root["schemes"].([]any); len(schemes) > 0 {
		if first, _ := schemes[0].(string); first != "" {
			scheme = first
		}
	}
	basePath, _ := s.root["basePath"].(string)
	return "- " + inlineCode(scheme+"://"+host+basePath)
}

// definitions returns the objects under components.<name>, or under legacyName as in Swagger 2.0, with their path.
func (s openAPISpec) definitions(name, legacyName string) (map[string]any, []string) {
	if defs, ok := s.components[name].(map[string]any); ok {
		return defs, []string{"components", name}
	}
	defs, _ := s.root[legacyName].(map[string]any)
	return defs, []string{legacyName}
}

// firstKeys returns at most limit keys of the object at path, in document order when that is known.
func (s openAPISpec) firstKeys(obj map[string]any, limit int, path ...string) []string {
	if len(obj) == 0 {
		return nil
	}
	keys := orderedKeysWithFallbackFmt(s.raw, path, obj)
	return keys[:min(len(keys), limit)]
}

func (s openAPISpec) authSchemes() string {
	schemes, path := s.definitions("securitySchemes", "securityDefinitions")
	var lines []string
	for _, name := range s.firstKeys(schemes, maxOpenAPIAuthSchemes, path...) {
		scheme, isObject := schemes[name].(map[string]any)
		if !isObject {
			continue
		}
		detail := ""
		if httpScheme, _ := scheme["scheme"].(string); httpScheme != "" {
			detail = " (" + escapeDeclMarkdownBrackets(httpScheme) + ")"
		} else if in, _ := scheme["in"].(string); in != "" {
			field, _ := scheme["name"].(string)
			detail = " (in " + escapeDeclMarkdownBrackets(in) + ": " + escapeDeclMarkdownBrackets(field) + ")"
		}
		kind, _ := scheme["type"].(string)
		lines = append(lines, "- **"+escapeDeclMarkdownBrackets(name)+"**: "+inlineCode(kind)+detail)
	}
	return strings.Join(lines, "\n")
}

// openAPIOperation is one method of one path.
type openAPIOperation struct {
	method, path string
	summary      string
	fields       map[string]any
	sharedParams []any // parameters that the path gives to all its methods
}

// operations renders the table of all operations and the details of the first ones.
func (s openAPISpec) operations(paths map[string]any) (table, details string, count int) {
	var rows, blocks []string
	for _, path := range s.firstKeys(paths, len(paths), "paths") {
		item, _ := paths[path].(map[string]any)
		sharedParams, _ := item["parameters"].([]any)
		for _, method := range []string{"get", "post", "put", "patch", "delete", "options", "head"} {
			fields, isObject := item[method].(map[string]any)
			if !isObject {
				continue
			}
			op := openAPIOperation{method: method, path: path, summary: operationSummary(fields), fields: fields, sharedParams: sharedParams}
			count++
			if count <= maxOpenAPITableRows {
				rows = append(rows, op.tableRow())
			}
			if count <= maxOpenAPIOperations {
				blocks = append(blocks, s.operationDetails(op))
			}
		}
	}
	if len(rows) > 0 {
		table = "| Method | Path | Summary | Operation ID |\n| --- | --- | --- | --- |\n" + strings.Join(rows, "\n")
	}
	return table, strings.Join(blocks, "\n\n"), count
}

func operationSummary(fields map[string]any) string {
	text, _ := fields["summary"].(string)
	if text == "" {
		description, _ := fields["description"].(string)
		text, _, _ = strings.Cut(description, "\n")
	}
	text = strings.ReplaceAll(strings.Join(strings.Fields(text), " "), "|", `\|`)
	return escapeDeclMarkdownBrackets(truncateProseUTF16WordEllipsis(text, 120))
}

func (op openAPIOperation) tableRow() string {
	id := trimmedText(op.fields, "operationId")
	if id != "" {
		id = inlineCode(id)
	}
	return "| `" + strings.ToUpper(op.method) + "` | " + inlineCode(op.path) + " | " + op.summary + " | " + id + " |"
}

func (s openAPISpec) operationDetails(op openAPIOperation) string {
	heading := "### `" + strings.ToUpper(op.method) + " " + sanitizeDeclInlineCodeVal(op.path) + "`"
	if op.summary != "" {
		heading += " — " + op.summary
	}
	lines := []string{heading}
	if params := op.parameters(); params != "" {
		lines = append(lines, "- **Parameters**: "+params)
	}
	if body, isObject := op.fields["requestBody"].(map[string]any); isObject {
		lines = append(lines, "- **Request Body**"+requestBodySummary(body))
	}
	if responses := s.responses(op); responses != "" {
		lines = append(lines, "- **Responses**: "+responses)
	}
	return strings.Join(lines, "\n")
}

func (op openAPIOperation) parameters() string {
	own, _ := op.fields["parameters"].([]any)
	all := append(append([]any(nil), op.sharedParams...), own...)
	var parts []string
	for _, el := range all[:min(len(all), maxOpenAPIParams)] {
		param, _ := el.(map[string]any)
		name, _ := param["name"].(string)
		if name == "" {
			continue
		}
		detail, _ := param["in"].(string)
		if detail == "" {
			detail = "query"
		}
		detail = escapeDeclMarkdownBrackets(detail)
		kind := schemaTypeName(param["schema"])
		if kind == "" {
			kind, _ = param["type"].(string)
		}
		if kind != "" {
			detail += ": " + escapeDeclMarkdownBrackets(kind)
		}
		if required, _ := param["required"].(bool); required {
			detail += ", required"
		}
		parts = append(parts, inlineCode(name)+" ("+detail+")")
	}
	return strings.Join(parts, ", ")
}

func requestBodySummary(body map[string]any) string {
	content, _ := body["content"].(map[string]any)
	media, isObject := content["application/json"].(map[string]any)
	if !isObject {
		for _, mediaType := range sortedMapKeys(content) {
			if media, isObject = content[mediaType].(map[string]any); isObject {
				break
			}
		}
	}
	label := "JSON"
	if kind := schemaTypeName(media["schema"]); kind != "" {
		label = inlineCode(kind)
	}
	if required, _ := body["required"].(bool); required {
		return " *(required)*: " + label
	}
	return ": " + label
}

func (s openAPISpec) responses(op openAPIOperation) string {
	responses, _ := op.fields["responses"].(map[string]any)
	var parts []string
	for _, status := range s.firstKeys(responses, maxOpenAPIResponses, "paths", op.path, op.method, "responses") {
		response, isObject := responses[status].(map[string]any)
		if !isObject {
			continue
		}
		content, _ := response["content"].(map[string]any)
		media, _ := content["application/json"].(map[string]any)
		schema := media["schema"]
		if schema == nil {
			schema = response["schema"] // Swagger 2.0
		}
		part := inlineCode(status)
		if kind := schemaTypeName(schema); kind != "" {
			part += " → " + inlineCode(kind)
		}
		description, _ := response["description"].(string)
		if description = truncateProseUTF16WordEllipsis(strings.Join(strings.Fields(description), " "), 80); description != "" {
			part += " (" + escapeDeclMarkdownBrackets(description) + ")"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

// schemaTypeName names a schema in a few characters: the object it refers to, or its type such as "string(date)[]".
func schemaTypeName(schema any) string {
	fields, _ := schema.(map[string]any)
	if ref, _ := fields["$ref"].(string); ref != "" {
		return ref[strings.LastIndexByte(ref, '/')+1:]
	}
	kind, _ := fields["type"].(string)
	if kind == "array" && fields["items"] != nil {
		item := schemaTypeName(fields["items"])
		if item == "" {
			item = "any"
		}
		return item + "[]"
	}
	if format, _ := fields["format"].(string); kind != "" && format != "" {
		return kind + "(" + format + ")"
	}
	return kind
}

// schemas lists the named objects with the names of their first properties.
func (s openAPISpec) schemas() string {
	schemas, path := s.definitions("schemas", "definitions")
	var lines []string
	for _, name := range s.firstKeys(schemas, maxOpenAPISchemas, path...) {
		schema, isObject := schemas[name].(map[string]any)
		if !isObject {
			continue
		}
		line := "- **" + inlineCode(name) + "**"
		props, _ := schema["properties"].(map[string]any)
		shown := s.firstKeys(props, maxOpenAPISchemaProps, append(path[:len(path):len(path)], name, "properties")...)
		for i, prop := range shown {
			if i == 0 {
				line += ": "
			} else {
				line += ", "
			}
			line += inlineCode(prop)
		}
		if len(props) > len(shown) {
			line += ", …"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}
