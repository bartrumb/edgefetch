package extract

import (
	"bytes"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

const (
	devMaxRecords   = 25
	devMaxJSONBytes = maxSiteJSONBytes
	devMaxXMLBytes  = 4 * 1024 * 1024
	devMaxHTMLBytes = 1024 * 1024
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

type htmlRouteTarget struct {
	adapterID string
	routeIdx  int
}

// devDSLV2HTMLModes maps every M4B Group A HTML mode migrated to its adapter's `mode: dsl_v2`
// htmlRoute (DSL v2 batch 42). The names stay valid so packs and older manifests that still say
// `uses: legacy/<mode>` keep loading and produce the adapter route's output.
var devDSLV2HTMLModes = map[string]htmlRouteTarget{
	"deps_dev_html":             {adapterID: "deps-dev", routeIdx: 0},
	"cran_html":                 {adapterID: "lang-registry-pack", routeIdx: 0},
	"cocoapods_html":            {adapterID: "lang-registry-pack", routeIdx: 1},
	"snapcraft_html":            {adapterID: "os-package-pack", routeIdx: 0},
	"chocolatey_html":           {adapterID: "os-package-pack", routeIdx: 1},
	"repology_html":             {adapterID: "repology", routeIdx: 0},
	"mcp_directory_html":        {adapterID: "mcp-directories", routeIdx: -1},
	"api_docs_portal_html":      {adapterID: "api-docs-portals", routeIdx: 0},
	"kaggle_html":               {adapterID: "kaggle", routeIdx: 0},
	"replicate_html":            {adapterID: "model-hub-pack", routeIdx: 0},
	"civitai_html":              {adapterID: "model-hub-pack", routeIdx: 1},
	"edge_cloud_changelog_html": {adapterID: "edge-cloud-changelogs", routeIdx: 0},
}

// ── Exported Integration Entrypoints ──────────────────────────────────────────────────────────────

// IsDevJSONMode reports whether mode is handled by M4B Group A (Developer Ecosystem) JSON formatters.
func IsDevJSONMode(mode string) bool {
	switch mode {
	case "deps_dev_json",
		"libraries_io_json",
		"anaconda_json", // runs the lang-registry-pack api.anaconda.org dslV2 route (PRIMITIVES-RFC P9)
		"snapcraft_json",
		"aur_json",    // runs the os-package-pack aur.archlinux.org dslV2 route (DSL v2 batch 16)
		"winget_json", // runs the os-package-pack api.winget.run dslV2 route (PRIMITIVES-RFC P9)
		"repology_json",
		"mcp_registry_json",
		"smithery_registry_json",
		"openapi_postman_json",
		"kaggle_json":
		return true
	default:
		return false
	}
}

// FormatDevJSONDoc formats an M4B Group A JSON twin payload into a DeclarativeFormattedDoc.
func FormatDevJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsDevJSONMode(mode) || len(raw) == 0 || len(raw) > devMaxJSONBytes {
		return nil, false
	}
	payload := bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	// Migrated to dslV2 routes (PRIMITIVES-RFC P9 version ordering). The mode names stay so packs and manifests
	// that still say `uses: legacy/anaconda_json` or `uses: legacy/winget_json` (the frozen pack baseline) validate.
	switch mode {
	case "anaconda_json":
		return formatAdapterDSLV2HostRouteJSON("lang-registry-pack", "api.anaconda.org", payload, origURL)
	case "winget_json":
		return formatAdapterDSLV2HostRouteJSON("os-package-pack", "api.winget.run", payload, origURL)
	case "mcp_registry_json":
		// DSL v2 batch 15: P3 `fieldTypes` mirrors the type-aware legacy error keys; P5 section link fan-out.
		return formatAdapterDSLV2CompanionJSON("mcp-registry", payload, origURL)
	case "smithery_registry_json":
		// DSL v2 batch 15: the three Smithery routes share one spec; records keep untrusted=true and remotes[].
		return formatAdapterDSLV2CompanionJSON("mcp-directories", payload, origURL)
	case "aur_json":
		// DSL v2 batch 16: `formatDate` layout table (epoch s/ms auto-detect, 2000..2100 window) and `urlEncode` path.
		return formatAdapterDSLV2HostRouteJSON("os-package-pack", "aur.archlinux.org", payload, origURL)
	case "libraries_io_json":
		// DSL v2 batch 23: P9 `max` / `min` list aggregation (`type: semverCore`) picks the newest stable version.
		return formatAdapterDSLV2CompanionJSON("libraries-io", payload, origURL)
	case "deps_dev_json":
		// DSL v2 batch 26: `sort` (`type: semverCore`), `reverse`, and `pinFirst` over `versions[]` + single-version variant.
		return formatAdapterDSLV2CompanionJSON("deps-dev", payload, origURL)
	case "snapcraft_json":
		// DSL v2 batch 26: `sort` (`order` risk table + `type: semverCore`) over `channel-map[]`.
		return formatAdapterDSLV2HostRouteJSON("os-package-pack", "api.snapcraft.io", payload, origURL)
	case "repology_json":
		// DSL v2 batch 26: `sort` (`order` status table + `type: semverCore`) over root repository array.
		return formatAdapterDSLV2CompanionJSON("repology", payload, origURL)
	case "kaggle_json":
		// DSL v2 batch 27: root dataset array table and single dataset detail variants on shared P35 dslV2 spec.
		return formatAdapterDSLV2CompanionJSON("kaggle", payload, origURL)
	}
	parsed, ok := decodeJSONWithNumbers(payload)
	if !ok || parsed == nil {
		return nil, false
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "openapi_postman_json":
		doc, handled = devFormatOpenAPIPostmanJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return commonFinalizeDoc(doc, devFinalizeOpts), true
}

// IsDevTextMode reports whether mode is handled by M4B Group A text/XML formatters.
func IsDevTextMode(mode string) bool {
	switch mode {
	case "javadoc_element_list_text",
		"chocolatey_xml",
		"edge_cloud_changelog_xml":
		return true
	default:
		return false
	}
}

// FormatDevTextDoc formats an M4B Group A text/XML payload into a DeclarativeFormattedDoc.
func FormatDevTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsDevTextMode(mode) || len(rawBody) == 0 || len(rawBody) > devMaxXMLBytes {
		return nil, false
	}
	switch mode {
	case "javadoc_element_list_text":
		// Migrated to the javadoc-dokka adapter's dslV2 spec (PRIMITIVES-RFC P11 line readers). The mode name
		// stays so packs and manifests that still say `uses: legacy/<mode>` validate.
		return formatAdapterDSLV2CompanionText("javadoc-dokka", "", rawBody, origURL)
	case "chocolatey_xml":
		// DSL v2 batch 26: P12 `source.xml.mode: tree` + `sort` (`when`, `paths`, `pattern`, `type: semverCore`).
		return formatAdapterDSLV2XMLRoute("os-package-pack", []byte(rawBody), origURL)
	case "edge_cloud_changelog_xml":
		// DSL v2 batch 27: P12 `source.xml.mode: tree` RSS 2.0 / Atom 1.0 feed across all six changelog routes.
		return formatAdapterDSLV2XMLRoute("edge-cloud-changelogs", []byte(rawBody), origURL)
	}
	return nil, false
}

// IsDevHTMLMode reports whether mode is handled by M4B Group A HTML extractors.
func IsDevHTMLMode(mode string) bool {
	_, ok := devDSLV2HTMLModes[mode]
	return ok
}

// DevRunHTML executes an M4B Group A post-fetch HTML extractor via its pure-data dslV2 htmlRoute.
func DevRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	target, ok := devDSLV2HTMLModes[mode]
	if !ok || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > devMaxHTMLBytes {
		rawHTML = rawHTML[:devMaxHTMLBytes]
	}
	if extractorID == "" {
		extractorID = target.adapterID
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	routeIdx := target.routeIdx
	if mode == "mcp_directory_html" {
		h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		switch {
		case h == "pulsemcp.com" || strings.HasSuffix(h, ".pulsemcp.com"):
			routeIdx = 1
		case h == "smithery.ai" || strings.HasSuffix(h, ".smithery.ai"):
			routeIdx = 2
		default:
			routeIdx = 0
		}
	}
	out := dispatchLegacyHTMLModeToDSLV2Route(target.adapterID, routeIdx, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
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

// ── #179 API Docs Portals (OpenAPI/Postman JSON & Redocly/Postman/Stoplight HTML) ───────────────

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
			var walkItems func(items []any, depth int)
			walkItems = func(items []any, depth int) {
				if depth > 6 {
					return
				}
				for _, el := range items {
					if len(recs) >= devMaxRecords {
						return
					}
					im, okIM := el.(map[string]any)
					if !okIM {
						continue
					}
					if sub, okSub := im["item"].([]any); okSub {
						walkItems(sub, depth+1)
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
			return &DeclarativeFormattedDoc{
				Title:       title,
				Description: sliceRunesMax(desc, 300),
				Markdown:    strings.Join(blocks, "\n\n"),
				Records:     recs,
				Total:       devIntPtr(len(recs)),
				Returned:    devIntPtr(len(recs)),
				Truncated:   devBoolPtr(false),
			}, true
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
	outDesc := sliceRunesMax(desc, 300)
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
