package extract

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

const (
	devMaxRecords   = 25
	devMaxJSONBytes = maxSiteJSONBytes
)

var (
	devJSONErrorOpts = jsonErrorOpts{
		CheckGRPCErrorCodes: true,
		CheckDataStatus:     true,
	}
	devFinalizeOpts = finalizeDocOpts{
		MaxRecords:        devMaxRecords,
		SanitizeScrapedMD: true,
		PublishedMeta:     true,
	}
)

// formatOpenAPIOrPostman formats an OpenAPI document or a Postman collection.
func formatOpenAPIOrPostman(body string, _ map[string]string, pageURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := trimJSONBody(body, devMaxJSONBytes)
	if trimmed == "" {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers([]byte(trimmed))
	if !ok || parsed == nil {
		return nil, false
	}
	doc, ok := devFormatOpenAPIPostmanJSON(parsed, pageURL)
	return finishFormattedDoc(doc, ok, devFinalizeOpts)
}

// ── Shared Helpers ──────────────────────────────────────────────────────────────────────────────

func devIntPtr(n int) *int {
	v := n
	return &v
}

func devBoolPtr(b bool) *bool {
	v := b
	return &v
}

func devPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func devFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func devValidHTTPS(raw string) string {
	s := strings.TrimSpace(raw)
	if isSafePublicHTTPSFeedURL(s) {
		return s
	}
	return ""
}

// ── API Docs Portals (OpenAPI/Postman JSON & Redocly/Postman/Stoplight HTML) ───────────────

func devFormatOpenAPIPostmanJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || commonIsJSONError(obj, &devJSONErrorOpts) {
		return nil, false
	}

	// Case 1: Postman Collection v2.x
	if info, okInfo := obj["info"].(map[string]any); okInfo {
		schema := devPlain(info["schema"], 200)
		if _, hasPM := info["_postman_id"]; hasPM || strings.Contains(strings.ToLower(schema), "getpostman.com") {
			title := devFirstNonEmpty(devPlain(info["name"], 200), "Postman Collection")
			desc := devPlain(info["description"], 800)
			var recs []map[string]any
			var rows [][]string
			truncated := false
			var walkItems func(items []any, depth int)
			walkItems = func(items []any, depth int) {
				if depth > 6 {
					return
				}
				for _, el := range items {
					im, okIM := el.(map[string]any)
					if !okIM {
						continue
					}
					if sub, okSub := im["item"].([]any); okSub {
						walkItems(sub, depth+1)
						if truncated {
							return
						}
						continue
					}
					reqName := devPlain(im["name"], 160)
					reqMap, _ := im["request"].(map[string]any)
					method := strings.ToUpper(devPlain(reqMap["method"], 16))
					rawURL := ""
					switch uv := reqMap["url"].(type) {
					case string:
						rawURL = devPlain(uv, 300)
					case map[string]any:
						rawURL = devPlain(uv["raw"], 300)
					}
					if reqName == "" && rawURL == "" {
						continue
					}
					if len(recs) >= devMaxRecords {
						truncated = true
						return
					}
					recs = append(recs, map[string]any{
						"source": "api-docs-portals",
						"format": "postman",
						"method": devFirstNonEmpty(method, "GET"),
						"name":   reqName,
						"url":    rawURL,
					})
					rows = append(rows, []string{devFirstNonEmpty(method, "GET"), devFirstNonEmpty(rawURL, "-"), devFirstNonEmpty(reqName, "-")})
				}
			}
			if items, okItems := obj["item"].([]any); okItems {
				walkItems(items, 0)
			}
			var blocks []string
			blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
			if desc != "" {
				blocks = append(blocks, desc)
			}
			if len(rows) > 0 {
				blocks = append(blocks, formatDeclarativeGFMTable([]string{"Method", "URL", "Operation"}, rows))
			}
			if len(recs) == 0 {
				recs = append(recs, map[string]any{"source": "api-docs-portals", "format": "postman", "title": title})
			}
			doc := &DeclarativeFormattedDoc{
				Title:       title,
				Description: truncateProseUTF16WordEllipsis(desc, 300),
				Markdown:    strings.Join(blocks, "\n\n"),
				Records:     recs,
				Returned:    devIntPtr(len(recs)),
				Truncated:   devBoolPtr(truncated),
			}
			if !truncated {
				doc.Total = devIntPtr(len(recs))
			}
			return doc, true
		}
	}

	// Case 2: OpenAPI 3.x or Swagger 2.0 JSON
	oaVer := devPlain(obj["openapi"], 32)
	swVer := devPlain(obj["swagger"], 32)
	if oaVer == "" && swVer == "" {
		return nil, false
	}
	info, _ := obj["info"].(map[string]any)
	title := devFirstNonEmpty(devPlain(info["title"], 200), "OpenAPI Specification")
	apiVer := devPlain(info["version"], 48)
	desc := devPlain(info["description"], 800)

	var serverURLs []string
	if srvs, okS := obj["servers"].([]any); okS {
		for _, el := range srvs {
			if sm, okSM := el.(map[string]any); okSM {
				if su := devValidHTTPS(devPlain(sm["url"], 300)); su != "" {
					serverURLs = append(serverURLs, su)
				}
			}
		}
	}

	var pathKeys []string
	pathsMap, _ := obj["paths"].(map[string]any)
	for k := range pathsMap {
		pathKeys = append(pathKeys, k)
	}
	sort.Strings(pathKeys)

	var recs []map[string]any
	var rows [][]string
	totalOps := 0
	httpMethods := []string{"get", "post", "put", "patch", "delete", "head", "options"}
	for _, p := range pathKeys {
		pm, okPM := pathsMap[p].(map[string]any)
		if !okPM {
			continue
		}
		for _, meth := range httpMethods {
			op, okOp := pm[meth].(map[string]any)
			if !okOp {
				continue
			}
			totalOps++
			if len(recs) >= devMaxRecords {
				continue
			}
			summary := devFirstNonEmpty(devPlain(op["summary"], 160), devPlain(op["operationId"], 120))
			recs = append(recs, map[string]any{
				"source":  "api-docs-portals",
				"format":  "openapi",
				"method":  strings.ToUpper(meth),
				"path":    p,
				"summary": summary,
			})
			rows = append(rows, []string{strings.ToUpper(meth), "`" + p + "`", devFirstNonEmpty(summary, "-")})
		}
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"source": "api-docs-portals", "format": "openapi", "title": title, "version": apiVer})
	}

	fullTitle := title
	if apiVer != "" {
		fullTitle += " " + apiVer
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(fullTitle))
	var bullets []string
	if oaVer != "" {
		bullets = append(bullets, "- **Spec**: OpenAPI `"+oaVer+"`")
	} else {
		bullets = append(bullets, "- **Spec**: Swagger `"+swVer+"`")
	}
	if len(serverURLs) > 0 {
		bullets = append(bullets, "- **Servers**: "+strings.Join(serverURLs, ", "))
	}
	bullets = append(bullets, "- **Operations**: "+strconv.Itoa(totalOps))
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(rows) > 0 {
		blocks = append(blocks, formatDeclarativeGFMTable([]string{"Method", "Path", "Summary"}, rows))
	}

	total := totalOps
	if total == 0 {
		total = len(recs)
	}
	truncated := total > len(recs)
	outTitle := title
	outDesc := truncateProseUTF16WordEllipsis(desc, 300)
	outMd := strings.Join(blocks, "\n\n")
	if rawJSON, err := json.Marshal(obj); err == nil {
		if oaDoc := FormatOpenAPISpecToMarkdown(string(rawJSON), origURL); oaDoc != nil && oaDoc.Markdown != "" {
			if oaDoc.Title != "" {
				outTitle = oaDoc.Title
			}
			if oaDoc.Description != "" {
				outDesc = oaDoc.Description
			}
			outMd = oaDoc.Markdown
		}
	}
	doc := &DeclarativeFormattedDoc{
		Title:       outTitle,
		Description: outDesc,
		Markdown:    outMd,
		Links:       serverURLs,
		Records:     recs,
		Total:       devIntPtr(total),
		Returned:    devIntPtr(len(recs)),
		Truncated:   devBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}
