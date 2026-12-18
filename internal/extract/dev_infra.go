package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	devInfraMaxJSONBytes = maxSiteJSONBytes
	devInfraMaxTextBytes = 4 * 1024 * 1024
	devInfraMaxRecords   = 25
)

var (
	devInfraFinalizeOpts = finalizeDocOpts{MaxRecords: devInfraMaxRecords}
)

// registerBuiltinHTMLModesDevInfra registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesDevInfra() {
	registerDevInfraHTMLModes()
}

func registerDevInfraHTMLModes() {
	for _, mode := range []string{
		"bitbucket_html",
		"sourceforge_launchpad_html",
		"bugzilla_html",
		"vscode_marketplace_html",
		"chrome_web_store_html",
		"artifact_hub_html",
		"puppet_forge_html",
		"apis_guru_html",
		"bundle_packagephobia_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return DevInfraRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsDevInfraJSONMode reports whether mode is handled by Category N JSON formatters.
func IsDevInfraJSONMode(mode string) bool {
	return isDevInfraJSONMode(mode)
}

func isDevInfraJSONMode(mode string) bool {
	switch mode {
	case "jira_public_json",
		"wordpress_plugin_json",
		"artifact_hub_json",
		"puppet_forge_json", // runs the ansible-puppet-forge forgeapi dslV2 route (PRIMITIVES-RFC P3)
		"apis_guru_json",    // runs the apis-guru /v2/*.json dslV2 route (PRIMITIVES-RFC P9)
		"endoflife_json",
		"web_compat_json",
		"bundlephobia_json",
		"packagephobia_json":
		return true
	default:
		return false
	}
}

// IsDevInfraTextMode reports whether mode is handled by Category N text/streaming formatters (`gerrit_json`, `apis_guru_list_bounded`, `web_compat_bounded`, `web_compat_json`).
func IsDevInfraTextMode(mode string) bool {
	return isDevInfraTextMode(mode)
}

func isDevInfraTextMode(mode string) bool {
	switch mode {
	case "gerrit_json",
		"apis_guru_list_bounded",
		"web_compat_bounded",
		"web_compat_json":
		return true
	default:
		return false
	}
}

func devInfraDefaultExtractorID(mode string) string {
	switch mode {
	case "bitbucket_html":
		return "bitbucket-cloud"
	case "sourceforge_launchpad_html":
		return "sourceforge-launchpad"
	case "gerrit_json":
		return "gerrit"
	case "bugzilla_html":
		return "bugzilla"
	case "jira_public_json":
		return "jira-public"
	case "wordpress_plugin_json":
		return "wordpress-org-plugins"
	case "vscode_marketplace_html":
		return "vscode-open-vsx"
	case "chrome_web_store_html":
		return "browser-addons-amo-cws"
	case "artifact_hub_html", "artifact_hub_json":
		return "artifact-hub"
	case "puppet_forge_html", "puppet_forge_json":
		return "ansible-puppet-forge"
	case "apis_guru_html", "apis_guru_json", "apis_guru_list_bounded":
		return "apis-guru"
	case "endoflife_json":
		return "endoflife-date"
	case "web_compat_json", "web_compat_bounded":
		return "web-compat-data"
	case "bundle_packagephobia_html", "bundlephobia_json", "packagephobia_json":
		return "bundlephobia-packagephobia"
	default:
		return ""
	}
}

// DevInfraRunHTML executes a Category N HTML extractor and returns DeclarativePostFetchResult.
func DevInfraRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	switch mode {
	case "bitbucket_html", "artifact_hub_html", "apis_guru_html", "sourceforge_launchpad_html", "bundle_packagephobia_html",
		"bugzilla_html", "vscode_marketplace_html", "chrome_web_store_html", "puppet_forge_html":
		// Migrated to the adapter's `mode: dsl_v2` htmlRoute; the mode name stays as a dispatcher.
		if extractorID == "" {
			extractorID = devInfraDefaultExtractorID(mode)
		}
		return dispatchLegacyHTMLModeToDSLV2(devInfraDefaultExtractorID(mode), rawHTML, baseURL, nil, extractorID)
	}
	return nil
}

// FormatDevInfraJSONDoc formats a Category N JSON twin payload into DeclarativeFormattedDoc.
func FormatDevInfraJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return formatDevInfraJSON(mode, raw, params, origURL)
}

func formatDevInfraJSON(mode string, raw []byte, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !isDevInfraJSONMode(mode) || len(raw) == 0 || len(raw) > devInfraMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	if mode == "puppet_forge_json" {
		// Migrated to the ansible-puppet-forge adapter's forgeapi.puppet.com dslV2 route (PRIMITIVES-RFC P3). The mode
		// name stays so packs and manifests that still say `uses: legacy/puppet_forge_json` (the frozen pack
		// baseline) validate.
		return formatAdapterDSLV2HostRouteJSON("ansible-puppet-forge", "forgeapi.puppet.com", trimmed, origURL)
	}
	// Migrated to dslV2 routes (DSL v2 batch 2; apis-guru: PRIMITIVES-RFC P9 `pagination.totalOnly`). The mode
	// names stay so packs and manifests that still say `uses: legacy/<mode>` (the frozen pack baseline) validate;
	// each runs its adapter's matching dslV2 route.
	switch mode {
	case "artifact_hub_json":
		return formatAdapterDSLV2CompanionJSON("artifact-hub", trimmed, origURL)
	case "bundlephobia_json":
		return formatAdapterDSLV2HostRouteJSON("bundlephobia-packagephobia", "bundlephobia.com", trimmed, origURL)
	case "packagephobia_json":
		return formatAdapterDSLV2HostRouteJSON("bundlephobia-packagephobia", "packagephobia.com", trimmed, origURL)
	case "apis_guru_json":
		return formatAdapterDSLV2HostRouteJSON("apis-guru", "api.apis.guru", trimmed, origURL)
	case "wordpress_plugin_json":
		// DSL v2 batch 5.
		return formatAdapterDSLV2CompanionJSON("wordpress-org-plugins", trimmed, origURL)
	case "endoflife_json":
		// The v1 object and the root-array shapes live on separate routes; the mode accepts both.
		return formatAdapterDSLV2AnyRouteJSON("endoflife-date", trimmed, origURL)
	case "jira_public_json":
		// DSL v2 batch 37: developer/jira-public twin route uses pure-data dslV2 (`op: treeText` for Jira v3 ADF).
		return formatAdapterDSLV2CompanionJSON("jira-public", trimmed, origURL)
	case "web_compat_json":
		// DSL v2 batch 39: developer/web-compat-data non-streaming JSON routes share one pure-data dslV2 spec (`collections.treeWalk`).
		return formatAdapterDSLV2AnyRouteJSON("web-compat-data", trimmed, origURL)
	}
	return nil, false
}

// FormatDevInfraTextDoc formats a Category N text/streaming twin payload (`gerrit_json`, `apis_guru_list_bounded`, `web_compat_bounded`).
func FormatDevInfraTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return formatDevInfraText(mode, rawBody, params, origURL)
}

func formatDevInfraText(mode, rawBody string, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !isDevInfraTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > devInfraMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, devInfraMaxTextBytes)
	}

	if mode == "gerrit_json" {
		// DSL v2 batch 5: the gerrit adapter's dslV2 route strips the `)]}'` XSSI prefix (`embeddedFrom: xssi`).
		return formatAdapterDSLV2CompanionText("gerrit", "", rawBody, origURL)
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "apis_guru_list_bounded":
		doc, handled = devInfraFormatAPIsGuruListBounded(rawBody, origURL)
	case "web_compat_bounded", "web_compat_json":
		doc, handled = devInfraFormatWebCompatText(rawBody, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return commonFinalizeDoc(doc, devInfraFinalizeOpts), true
}

// ── Prefilters & Shared Hygiene Helpers ──────────────────────────────────────────────────────────

func devInfraIntPtr(n int) *int    { return &n }
func devInfraBoolPtr(b bool) *bool { return &b }

func devInfraStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func devInfraPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(devInfraStringVal(v), maxLen)
}

func devInfraFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func devInfraAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func devInfraNestedMap(obj map[string]any, keys ...string) map[string]any {
	cur := obj
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

// ── #329 Gerrit Code Review (XSSI )]}' Stripper) ─────────────────────────────────────────────────

// ── #331 Jira Public (`jira_public_json` migrated to pure-data dslV2 in batch 37; `jira_public_html` below) ──

// ── #332 WordPress.org Plugins ───────────────────────────────────────────────────────────────────

// ── #335 Artifact Hub: artifact_hub_json runs the artifact-hub adapter's dslV2 route (DSL v2 batch 2) ──

// ── #336 Ansible Galaxy & Puppet Forge ───────────────────────────────────────────────────────────

func devInfraSkipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := tok.(json.Delim); !ok || (delim != '{' && delim != '[') {
		return nil
	}
	depth := 1
	for depth > 0 {
		t, errT := dec.Token()
		if errT != nil {
			return errT
		}
		if d, isDelim := t.(json.Delim); isDelim {
			switch d {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
	}
	return nil
}

// ── #337 APIs.guru (metrics.json, <provider>.json & bounded Range list.json) ─────────────────────

// devInfraFormatAPIsGuruListBounded scans Range-truncated list.json linearly up to 25 complete top-level provider entries.
func devInfraFormatAPIsGuruListBounded(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	s := strings.TrimSpace(strings.TrimPrefix(rawBody, "\xEF\xBB\xBF"))
	if len(s) < 2 || s[0] != '{' {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	i := 1
	n := len(s)
	skipWS := func() {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n' || s[i] == ',') {
			i++
		}
	}
	parseJSONStringEnd := func(start int) (string, int, bool) {
		if start >= n || s[start] != '"' {
			return "", start, false
		}
		j := start + 1
		for j < n {
			c := s[j]
			if c == '\\' {
				j += 2
				continue
			}
			if c == '"' {
				var out string
				if err := json.Unmarshal([]byte(s[start:j+1]), &out); err != nil {
					return "", j + 1, false
				}
				return out, j + 1, true
			}
			j++
		}
		return "", n, false
	}

	for i < n && len(recs) < devInfraMaxRecords {
		skipWS()
		if i >= n || s[i] == '}' {
			break
		}
		if s[i] != '"' {
			break
		}
		apiKey, afterKey, okKey := parseJSONStringEnd(i)
		i = afterKey
		if !okKey {
			break
		}
		skipWS()
		if i >= n || s[i] != ':' {
			break
		}
		i++
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
			i++
		}
		if i >= n || s[i] != '{' {
			break
		}
		valStart := i
		depth := 0
		inStr := false
		complete := false
		for i < n {
			c := s[i]
			if inStr {
				if c == '\\' {
					i += 2
					continue
				}
				if c == '"' {
					inStr = false
				}
				i++
				continue
			}
			switch c {
			case '"':
				inStr = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					i++
					complete = true
				}
			}
			if complete {
				break
			}
			i++
		}
		if !complete {
			// Truncated trailing entry at Range boundary — stop cleanly without failing.
			break
		}
		parsedEntry, okDec := decodeJSONWithNumbers([]byte(s[valStart:i]))
		if !okDec {
			continue
		}
		entry, okMap := parsedEntry.(map[string]any)
		if !okMap {
			continue
		}
		preferred := devInfraPlain(entry["preferred"], 48)
		var apiTitle, swURL string
		if versMap := devInfraNestedMap(entry, "versions"); versMap != nil {
			var vObj map[string]any
			if preferred != "" {
				vObj = devInfraNestedMap(versMap, preferred)
			}
			if vObj == nil {
				for _, rv := range versMap {
					if vm, okVM := rv.(map[string]any); okVM {
						vObj = vm
						break
					}
				}
			}
			if vObj != nil {
				if info := devInfraNestedMap(vObj, "info"); info != nil {
					apiTitle = devInfraPlain(info["title"], 140)
				}
				swURL = SanitizeSchemaHTTPSURL(devInfraStringVal(vObj["swaggerUrl"]), origURL)
				devInfraAddLink(&links, seen, swURL, origURL)
			}
		}
		apiTitle = devInfraFirstNonEmpty(apiTitle, apiKey)
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(apiKey),
			escapeDeclMarkdownBrackets(apiTitle),
			devInfraFirstNonEmpty(preferred, "-"),
		})
		rec := map[string]any{"apiKey": apiKey, "title": apiTitle, "preferred": preferred}
		if swURL != "" {
			rec["swaggerUrl"] = swURL
		}
		recs = append(recs, rec)
	}

	skipWS()
	reachedClose := i < n && s[i] == '}'
	if len(recs) == 0 {
		if i >= n {
			title := "APIs.guru Directory Index (Bounded Sample)"
			md := "# " + title + "\n\n- **Returned**: 0\n- **Truncated**: true\n\nNo complete API entries fit within the bounded prefix."
			return &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  md,
				Returned:  devInfraIntPtr(0),
				Truncated: devInfraBoolPtr(true),
			}, true
		}
		return nil, false
	}
	isTruncated := !reachedClose
	nextCur := ""
	if isTruncated {
		nextCur = strconv.Itoa(len(recs))
	}
	title := "APIs.guru Directory Index (Bounded Sample)"
	md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"API Key", "Title", "Preferred"}, rows)
	return &DeclarativeFormattedDoc{
		Title:      title,
		Markdown:   md,
		Links:      links,
		Records:    recs,
		Returned:   devInfraIntPtr(len(recs)),
		Truncated:  devInfraBoolPtr(isTruncated),
		NextCursor: nextCur,
	}, true
}

// ── #339 Web Compatibility Data (webstatus.dev, MDN BCD, CanIUse JSON, web-features, caniuse HTML) ─

func devInfraFormatWebCompatText(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\xEF\xBB\xBF"))
	if len(trimmed) < 2 || trimmed[0] != '{' {
		return nil, false
	}

	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, false
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, false
	}

	var browserNames []string
	var groupCount int
	var snapshotCount int
	var rows [][]string
	var recs []map[string]any
	sawFeatures := false
	sawMoreFeatures := false
	sawTopError := false

	for dec.More() {
		kt, kErr := dec.Token()
		if kErr != nil {
			break
		}
		key, okK := kt.(string)
		if !okK {
			break
		}
		switch key {
		case "error", "errors", "errorMessage":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			if s := devInfraStringVal(v); s != "" {
				sawTopError = true
			}
		case "browsers":
			var bm map[string]any
			if dec.Decode(&bm) != nil {
				goto doneStream
			}
			for bk := range bm {
				browserNames = append(browserNames, bk)
			}
			sort.Strings(browserNames)
		case "groups":
			var gm map[string]any
			if dec.Decode(&gm) != nil {
				goto doneStream
			}
			groupCount = len(gm)
		case "snapshots":
			var sm map[string]any
			if dec.Decode(&sm) != nil {
				goto doneStream
			}
			snapshotCount = len(sm)
		case "features":
			sawFeatures = true
			fTok, fErr := dec.Token()
			if fErr != nil {
				sawMoreFeatures = true
				goto doneStream
			}
			if fd, okFD := fTok.(json.Delim); !okFD || fd != '{' {
				goto doneStream
			}
			for dec.More() {
				if len(recs) >= devInfraMaxRecords {
					sawMoreFeatures = true
					goto doneStream
				}
				fkt, fkErr := dec.Token()
				if fkErr != nil {
					sawMoreFeatures = true
					goto doneStream
				}
				fk, okFK := fkt.(string)
				if !okFK {
					break
				}
				var fm map[string]any
				if dec.Decode(&fm) != nil {
					sawMoreFeatures = true
					goto doneStream
				}
				if fm == nil {
					continue
				}
				fname := devInfraFirstNonEmpty(devInfraPlain(fm["name"], 120), fk)
				var baseStr string
				if st := devInfraNestedMap(fm, "status"); st != nil {
					baseStr = devInfraPlain(st["baseline"], 32)
				}
				desc := devInfraFirstNonEmpty(devInfraPlain(fm["description"], 160), "-")
				rows = append(rows, []string{fk, escapeDeclMarkdownBrackets(fname), devInfraFirstNonEmpty(baseStr, "-"), escapeDeclMarkdownBrackets(desc)})
				recs = append(recs, map[string]any{"featureId": fk, "name": fname, "baseline": baseStr})
			}
			// Consumed all features in the object; try reading closing '}'.
			if endTok, endErr := dec.Token(); endErr != nil {
				sawMoreFeatures = true
			} else if ed, okED := endTok.(json.Delim); !okED || ed != '}' {
				sawMoreFeatures = true
			}
			goto doneStream
		default:
			if devInfraSkipJSONValue(dec) != nil {
				goto doneStream
			}
		}
	}

doneStream:
	if sawTopError && len(recs) == 0 {
		return nil, false
	}
	if sawFeatures {
		if len(recs) == 0 {
			return nil, false
		}
		title := "web-features Baseline Dataset"
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(title)
		md.WriteString("\n\n")
		if len(browserNames) > 0 {
			md.WriteString("- **Browsers**: ")
			md.WriteString(strings.Join(browserNames, ", "))
			md.WriteByte('\n')
		}
		if groupCount > 0 {
			md.WriteString(fmt.Sprintf("- **Groups**: %d\n", groupCount))
		}
		if snapshotCount > 0 {
			md.WriteString(fmt.Sprintf("- **Snapshots**: %d\n", snapshotCount))
		}
		md.WriteString(fmt.Sprintf("- **Returned**: %d", len(recs)))
		if sawMoreFeatures {
			md.WriteString(" (bounded prefix stream)")
		}
		md.WriteString("\n\n")
		md.WriteString(formatDeclarativeGFMTable([]string{"ID", "Feature", "Baseline", "Description"}, rows))
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  md.String(),
			Records:   recs,
			Returned:  devInfraIntPtr(len(recs)),
			Truncated: devInfraBoolPtr(sawMoreFeatures),
		}
		if sawMoreFeatures {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// Non-`features` web-compat payloads (`api.webstatus.dev`, `caniuse`, `@mdn/browser-compat-data`) when complete JSON.
	if len(trimmed) <= devInfraMaxJSONBytes {
		return formatAdapterDSLV2AnyRouteJSON("web-compat-data", []byte(trimmed), origURL)
	}
	return nil, false
}

// ── #338 endoflife.date ──────────────────────────────────────────────────────────────────────────

// ── #340 Bundlephobia & Packagephobia ────────────────────────────────────────────────────────────
