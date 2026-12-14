package extract

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	wave2UpgradedMaxHTMLBytes = 2 * 1024 * 1024
	wave2UpgradedMaxJSONBytes = maxSiteJSONBytes
	wave2UpgradedMaxRecords   = 25
)

var (
	wave2UpgradedRxHeaderStrip = newLazyRegexp(`(?is)<header\b[^>]*>.*?</header>|<nav\b[^>]*>.*?</nav>|<footer\b[^>]*>.*?</footer>`)

	wave2UpgradedNegShellOpts = waveNegativeShellOpts{
		URL: waveNegativeURLOpts{
			RejectErrorAspx:    true,
			ExtraURLSubstrings: []string{"productnotfoundview"},
		},
		Title: waveNegativeTitleOpts{
			ExtraNotFoundWordTokens: []string{"uh-oh", "forbidden"},
			ExtraGenericTitles: []string{
				"search", "product details", "item details",
				"target", "costco", "sam's club", "sams club",
				"opentable", "resy", "resy | right this way", "toast",
				"brokercheck", "pacer", "pacer case locator", "espn", "ncaa",
			},
		},
		GateChallengePlatform: true,
		HardBodyMarkers:       []string{"window.kpsdk", "kp_uidz", "_incapsula_resource", "incapsula incident"},
		ExtraRichBodyMarkers:  []string{"<main"},
		SPAShellMaxBytes:      8192,
	}
)

func wave2UpgradedMatchesLoginHeading(s string) bool {
	norm := strings.ToLower(strings.TrimSpace(waveCommonCollapseSpace(s)))
	for _, pref := range []string{"log in", "login", "sign in", "pacer: login", "pacer:login", "authentication required"} {
		if norm == pref || (strings.HasPrefix(norm, pref) && !((norm[len(pref)] >= 'a' && norm[len(pref)] <= 'z') || (norm[len(pref)] >= '0' && norm[len(pref)] <= '9'))) {
			return true
		}
	}
	return false
}

// registerBuiltinHTMLModesWave2UpgradedExtractors registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave2UpgradedExtractors() {
	for _, mode := range []string{
		"ncaa_espn_html",
		"pacer_case_locator_html",
		"state_court_portals_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return wave2UpgradedRunHTMLModeCore(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave2UpgradedHTMLMode reports whether mode is one of the upgraded Wave 2 HTML extractors.
func IsWave2UpgradedHTMLMode(mode string) bool {
	switch mode {
	case "ncaa_espn_html",
		"pacer_case_locator_html",
		"state_court_portals_html":
		return true
	default:
		return false
	}
}

// RunWave2UpgradedHTMLMode executes one of the 7 upgraded Wave 2 HTML modes and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2UpgradedHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	if !IsWave2UpgradedHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	res := wave2UpgradedRunHTMLModeCore(mode, rawHTML, baseURL, wave2UpgradedDefaultExtractorID(mode))
	res = sanitizePostFetchResultDeclHTML(res)
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2UpgradedJSONMode reports whether mode is handled by the upgraded Wave 2 JSON formatters (`finra_brokercheck_json`, `ncaa_espn_json`).
func IsWave2UpgradedJSONMode(mode string) bool {
	switch mode {
	case "finra_brokercheck_json", "ncaa_espn_json":
		return true
	default:
		return false
	}
}

// FormatWave2UpgradedJSONDoc formats a JSON twin payload for `finra_brokercheck_json` or `ncaa_espn_json`.
func FormatWave2UpgradedJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2UpgradedJSONMode(mode) || len(raw) == 0 || len(raw) > wave2UpgradedMaxJSONBytes {
		return nil, false
	}
	if mode == "ncaa_espn_json" {
		// DSL v2 batch 20: the four ncaa-espn twin routes share one pure-data dslV2 spec. The mode name stays for
		// packs and manifests that still say `uses: legacy/ncaa_espn_json`.
		return formatAdapterDSLV2CompanionJSON("ncaa-espn", raw, origURL)
	}
	if mode == "finra_brokercheck_json" {
		// DSL v2 batch 36: all three finra-brokercheck twin routes inherit one shared pure-data dslV2 spec (`parseJsonFields`, P35).
		return formatAdapterDSLV2CompanionJSONParams("finra-brokercheck", raw, origURL, params)
	}
	return nil, false
}

// FormatWave2UpgradedJSONMode formats a JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2UpgradedJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2UpgradedJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave2UpgradedDefaultExtractorID(mode string) string {
	switch mode {
	case "ncaa_espn_html":
		return "ncaa-espn"
	case "pacer_case_locator_html":
		return "pacer-case-locator"
	case "state_court_portals_html":
		return "state-court-portals"
	default:
		return ""
	}
}

func wave2UpgradedRunHTMLModeCore(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave2UpgradedMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave2UpgradedMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2UpgradedDefaultExtractorID(mode)
	}
	if waveCommonHasNegativeShell(mode, rawHTML, "", baseURL, &wave2UpgradedNegShellOpts) {
		return nil
	}
	switch mode {
	case "ncaa_espn_html":
		return wave2UpgradedExtractNcaaEspnHTML(rawHTML, baseURL, extractorID)
	case "pacer_case_locator_html":
		return wave2UpgradedExtractPacerHTML(rawHTML, baseURL, extractorID)
	case "state_court_portals_html":
		return wave2UpgradedExtractStateCourtPortalsHTML(rawHTML, baseURL, extractorID)
	default:
		return nil
	}
}

// ── Shared Negative-Shell & Normalization Helpers ────────────────────────────────────────────────

func wave2UpgradedFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave2UpgradedStringVal(v any) string {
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

func wave2UpgradedHasType(obj map[string]any, wanted ...string) bool {
	ts := strings.ToLower(jsonLDTypeStringDeclHTML(obj))
	if ts == "" {
		return false
	}
	for _, part := range strings.Split(ts, ",") {
		p := strings.TrimSpace(part)
		if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
			p = p[idx+1:]
		}
		for _, w := range wanted {
			if p == strings.ToLower(w) {
				return true
			}
		}
	}
	return false
}

func wave2UpgradedExtractNameField(v any) string {
	switch tv := v.(type) {
	case string:
		return waveCommonCleanText(tv)
	case map[string]any:
		return waveCommonCleanText(wave2UpgradedStringVal(tv["name"]))
	case []any:
		var names []string
		for _, el := range tv {
			if n := wave2UpgradedExtractNameField(el); n != "" {
				names = append(names, n)
			}
		}
		return strings.Join(names, ", ")
	default:
		return ""
	}
}

func wave2UpgradedExtractBalancedJSONAfterNeedle(src, needle string, maxScan int) map[string]any {
	idx := strings.Index(src, needle)
	if idx < 0 {
		return nil
	}
	after := idx + len(needle)
	openRel := strings.IndexByte(src[after:], '{')
	if openRel < 0 {
		return nil
	}
	openIdx := after + openRel
	depth := 0
	inStr := false
	esc := false
	endCap := openIdx + maxScan
	if endCap > len(src) {
		endCap = len(src)
	}
	for i := openIdx; i < endCap; i++ {
		ch := src[i]
		if inStr {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				parsed, ok := decodeJSONWithNumbers([]byte(src[openIdx : i+1]))
				if !ok {
					return nil
				}
				obj, _ := parsed.(map[string]any)
				return obj
			}
		}
	}
	return nil
}

func wave2UpgradedFragToMD(frag, baseURL string) string {
	if strings.TrimSpace(frag) == "" {
		return ""
	}
	doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         false,
		IncludeImages:           false,
		IsFragment:              true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return strings.TrimSpace(doc.Markdown)
}

func wave2UpgradedIntPtr(n int) *int {
	v := n
	return &v
}

func wave2UpgradedBoolPtr(b bool) *bool {
	v := b
	return &v
}

// ── 1. Costco & Sam's Club (`costco_sams_club_html`) ─────────────────────────────────────────────

// ── 3. Target (`target_html`) ────────────────────────────────────────────────────────────────────

// ── 4. NCAA & ESPN (`ncaa_espn_html`; `ncaa_espn_json` runs the adapter's dslV2 spec) ───────────────────────

func wave2UpgradedExtractNcaaEspnHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	h1 := waveCommonExtractH1(rawHTML)
	if waveCommonIsNegativeTitle(h1, &wave2UpgradedNegShellOpts.Title) {
		return nil
	}

	// 1. ESPN scoreboard hydration (`window['__espnfitt__']`)
	if strings.Contains(rawHTML, "__espnfitt__") {
		fitt := wave2UpgradedExtractBalancedJSONAfterNeedle(rawHTML, "__espnfitt__", 512*1024)
		if fitt != nil {
			if evts, ok := getByDotPath(fitt, "page.content.scoreboard.evts").([]any); ok && len(evts) > 0 {
				title := wave2UpgradedFirstNonEmpty(h1, waveCommonCleanText(extractTitleLinearQuick(truncateUTF8SafeFullDocGo(rawHTML, 32768))), "ESPN Scoreboard")
				var records []map[string]any
				var md strings.Builder
				md.WriteString("# ")
				md.WriteString(title)
				md.WriteString("\n\n| Matchup | Score | Status | Date |\n|---|---|---|---|\n")
				total := len(evts)
				for _, rawEvt := range evts {
					if len(records) >= wave2UpgradedMaxRecords {
						break
					}
					evt, okM := rawEvt.(map[string]any)
					if !okM {
						continue
					}
					shortName := wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(evt["shortName"]), wave2UpgradedStringVal(evt["name"]))
					dateStr := wave2UpgradedStringVal(evt["date"])
					statusStr := ""
					if st, okS := evt["status"].(map[string]any); okS {
						statusStr = wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(st["detail"]), wave2UpgradedStringVal(st["description"]), wave2UpgradedStringVal(st["desc"]))
					}
					var scores []string
					if comps, okC := evt["competitors"].([]any); okC {
						for _, rc := range comps {
							if cm, okCM := rc.(map[string]any); okCM {
								abbr := wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(cm["abbrev"]), wave2UpgradedStringVal(cm["displayName"]), wave2UpgradedStringVal(cm["shortDisplayName"]))
								sc := wave2UpgradedStringVal(cm["score"])
								if abbr != "" && sc != "" {
									scores = append(scores, abbr+" "+sc)
								} else if abbr != "" {
									scores = append(scores, abbr)
								}
							}
						}
					}
					scoreCol := strings.Join(scores, " - ")
					if shortName == "" && scoreCol == "" {
						continue
					}
					md.WriteString(fmt.Sprintf("| %s | %s | %s | %s |\n",
						strings.ReplaceAll(shortName, "|", "/"),
						strings.ReplaceAll(scoreCol, "|", "/"),
						strings.ReplaceAll(statusStr, "|", "/"),
						strings.ReplaceAll(dateStr, "|", "/")))
					rec := map[string]any{
						"matchup": shortName,
						"score":   scoreCol,
						"status":  statusStr,
						"date":    dateStr,
					}
					if id := wave2UpgradedStringVal(evt["id"]); id != "" {
						rec["id"] = id
					}
					records = append(records, rec)
				}
				if len(records) > 0 {
					trunc := total > len(records)
					return &DeclarativePostFetchResult{
						ExtractorID: extractorID,
						Title:       title,
						Markdown:    strings.TrimSpace(md.String()),
						Records:     records,
						Total:       wave2UpgradedIntPtr(total),
						Returned:    wave2UpgradedIntPtr(len(records)),
						Truncated:   wave2UpgradedBoolPtr(trunc),
					}
				}
			}
		}
	}

	// 2. JSON-LD (`NewsArticle` / `Article` / `SportsEvent` / `WebPage`) + `turner_metadata` + article DOM
	var articleObj, eventObj, webPageObj map[string]any
	for _, obj := range extractJSONLDObjectsDeclHTML(rawHTML, 30) {
		if articleObj == nil && wave2UpgradedHasType(obj, "NewsArticle", "Article", "ReportageNewsArticle", "BlogPosting") {
			articleObj = obj
		} else if eventObj == nil && wave2UpgradedHasType(obj, "SportsEvent", "Event") {
			eventObj = obj
		} else if webPageObj == nil && wave2UpgradedHasType(obj, "WebPage") {
			webPageObj = obj
		}
	}

	var turnerMeta map[string]any
	if strings.Contains(rawHTML, "turner_metadata") {
		turnerMeta = wave2UpgradedExtractBalancedJSONAfterNeedle(rawHTML, "turner_metadata", 32*1024)
	}

	var title, desc, author, pubTime, publisher string
	if articleObj != nil {
		title = waveCommonCleanText(wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(articleObj["headline"]), wave2UpgradedStringVal(articleObj["name"])))
		desc = waveCommonCleanText(wave2UpgradedStringVal(articleObj["description"]))
		author = wave2UpgradedExtractNameField(articleObj["author"])
		pubTime = wave2UpgradedStringVal(articleObj["datePublished"])
		publisher = wave2UpgradedExtractNameField(articleObj["publisher"])
	} else if eventObj != nil {
		title = waveCommonCleanText(wave2UpgradedStringVal(eventObj["name"]))
		desc = waveCommonCleanText(wave2UpgradedStringVal(eventObj["description"]))
		pubTime = wave2UpgradedStringVal(eventObj["startDate"])
	} else if webPageObj != nil {
		title = waveCommonCleanText(wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(webPageObj["name"]), wave2UpgradedStringVal(webPageObj["headline"])))
		desc = waveCommonCleanText(wave2UpgradedStringVal(webPageObj["description"]))
	}

	if turnerMeta != nil {
		title = wave2UpgradedFirstNonEmpty(title, waveCommonCleanText(wave2UpgradedStringVal(turnerMeta["title"])))
		if pubTime == "" {
			pubTime = wave2UpgradedStringVal(turnerMeta["publishDate"])
		}
	}

	bodyMD := ""
	if frag, ok := findElementInnerLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
		cls, okC := getAttrValueLinearDeclHTML(attrStr, "class")
		return okC && strings.Contains(cls, "article-body")
	}, 0); ok {
		bodyMD = wave2UpgradedFragToMD(frag, baseURL)
	}
	if bodyMD == "" {
		if frag, ok := findElementInnerLinearDeclHTML(rawHTML, "article", nil, 0); ok {
			bodyMD = wave2UpgradedFragToMD(frag, baseURL)
		}
	}
	if bodyMD == "" {
		if frag, ok := findElementInnerLinearDeclHTML(rawHTML, "main", nil, 0); ok {
			bodyMD = wave2UpgradedFragToMD(frag, baseURL)
		}
	}

	title = wave2UpgradedFirstNonEmpty(title, h1, waveCommonExtractMetaBounded(rawHTML, "og:title"))
	desc = wave2UpgradedFirstNonEmpty(desc, waveCommonExtractMetaBounded(rawHTML, "description"), waveCommonExtractMetaBounded(rawHTML, "og:description"))
	if title == "" || waveCommonIsNegativeTitle(title, &wave2UpgradedNegShellOpts.Title) || waveCommonIsGenericTitle(title, &wave2UpgradedNegShellOpts.Title) {
		return nil
	}
	if articleObj == nil && eventObj == nil && len(bodyMD) < 40 && len(desc) < 20 {
		return nil
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n")
	if publisher != "" {
		md.WriteString("- **Publisher**: ")
		md.WriteString(publisher)
		md.WriteByte('\n')
	}
	if author != "" {
		md.WriteString("- **Author**: ")
		md.WriteString(author)
		md.WriteByte('\n')
	}
	if pubTime != "" {
		md.WriteString("- **Published**: ")
		md.WriteString(pubTime)
		md.WriteByte('\n')
	}
	if desc != "" {
		md.WriteString("\n")
		md.WriteString(desc)
		md.WriteByte('\n')
	}
	if bodyMD != "" {
		md.WriteString("\n")
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        author,
		PublishedTime: pubTime,
		Markdown:      strings.TrimSpace(md.String()),
		Records: []map[string]any{{
			"title":         title,
			"publisher":     publisher,
			"author":        author,
			"publishedTime": pubTime,
			"url":           baseURL,
		}},
	}
}

// ── 6. PACER Case Locator (`pacer_case_locator_html`) ────────────────────────────────────────────

func wave2UpgradedExtractPacerHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lowURL := strings.ToLower(baseURL)
	if strings.Contains(lowURL, "pacer.login.uscourts.gov") || strings.Contains(lowURL, "csologin/login") || strings.Contains(lowURL, "/cgi-bin/login") {
		return nil
	}
	probe := truncateUTF8SafeFullDocGo(rawHTML, 65536)
	lowProbe := asciiLowerExtractString(probe)
	// Login-gated JSF / CM-ECF / SSO portals must return nil so ClassifyContentState reports login_wall
	if strings.Contains(lowProbe, `type="password"`) ||
		strings.Contains(lowProbe, `type='password'`) ||
		strings.Contains(lowProbe, "log in to pacer systems") ||
		strings.Contains(lowProbe, "log in to pcl") ||
		wave2UpgradedMatchesLoginHeading(strings.TrimSpace(extractTitleLinearQuick(probe))) {
		return nil
	}

	h1 := waveCommonExtractH1(rawHTML)
	if h1 == "" || waveCommonIsNegativeTitle(h1, &wave2UpgradedNegShellOpts.Title) || waveCommonIsGenericTitle(h1, &wave2UpgradedNegShellOpts.Title) || wave2UpgradedMatchesLoginHeading(h1) {
		return nil
	}
	desc := waveCommonExtractMetaBounded(rawHTML, "description")

	// Extract <main> or <article> and strip Drupal header/nav/footer chrome ("Log In" link in header)
	frag := ""
	if mainInner, ok := findElementInnerLinearDeclHTML(rawHTML, "main", nil, 0); ok {
		frag = mainInner
	} else if artInner, ok := findElementInnerLinearDeclHTML(rawHTML, "article", nil, 0); ok {
		frag = artInner
	}
	if frag != "" {
		frag = wave2UpgradedRxHeaderStrip.ReplaceAllString(frag, " ")
	}
	bodyMD := wave2UpgradedFragToMD(frag, baseURL)
	if bodyMD == "" && desc == "" {
		return nil
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(h1)
	md.WriteString("\n\n")
	if desc != "" {
		md.WriteString(desc)
		md.WriteString("\n\n")
	}
	if bodyMD != "" {
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       h1,
		Description: desc,
		Markdown:    strings.TrimSpace(md.String()),
		Records:     []map[string]any{{"title": h1, "url": baseURL}},
	}
}

// ── 7. State Court Portals (`state_court_portals_html`) ──────────────────────────────────────────

func wave2UpgradedExtractStateCourtPortalsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	probe := truncateUTF8SafeFullDocGo(rawHTML, 65536)
	lowProbe := asciiLowerExtractString(probe)
	// Reject login gates and re:SearchTX / Odyssey auth portals
	if strings.Contains(lowProbe, `type="password"`) ||
		strings.Contains(lowProbe, `type='password'`) ||
		strings.Contains(lowProbe, "sign in to continue") ||
		strings.Contains(lowProbe, "log in to continue") ||
		wave2UpgradedMatchesLoginHeading(strings.TrimSpace(extractTitleLinearQuick(probe))) {
		return nil
	}

	h1 := waveCommonExtractH1(rawHTML)
	titleTag := waveCommonCleanText(extractTitleLinearQuick(probe))
	title := wave2UpgradedFirstNonEmpty(h1, titleTag)
	if title == "" || waveCommonIsNegativeTitle(title, &wave2UpgradedNegShellOpts.Title) || waveCommonIsGenericTitle(title, &wave2UpgradedNegShellOpts.Title) {
		return nil
	}
	desc := waveCommonExtractMetaBounded(rawHTML, "description")

	frag := ""
	if mainInner, ok := findElementInnerLinearDeclHTML(rawHTML, "main", nil, 0); ok {
		frag = mainInner
	} else if open, ok := findOpenTagLinearDeclHTML(rawHTML, "div", func(attrStr string) bool {
		idVal, _ := getAttrValueLinearDeclHTML(attrStr, "id")
		clsVal, _ := getAttrValueLinearDeclHTML(attrStr, "class")
		idLow := strings.ToLower(idVal)
		clsLow := strings.ToLower(clsVal)
		return idLow == "main" || idLow == "content" || strings.Contains(clsLow, "main-content")
	}, 0); ok {
		if divMain, okBal := extractBalancedDivAtDeclHTML(rawHTML, open.index); okBal {
			frag = divMain
		}
	}
	if frag != "" {
		frag = wave2UpgradedRxHeaderStrip.ReplaceAllString(frag, " ")
	}
	bodyMD := wave2UpgradedFragToMD(frag, baseURL)
	if len(bodyMD) < 25 && len(desc) < 20 {
		return nil
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n")
	if desc != "" {
		md.WriteString(desc)
		md.WriteString("\n\n")
	}
	if bodyMD != "" {
		md.WriteString(bodyMD)
		md.WriteByte('\n')
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.TrimSpace(md.String()),
		Records:     []map[string]any{{"title": title, "url": baseURL}},
	}
}
