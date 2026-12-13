package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

const (
	wave3StoreMaxHTMLBytes = 2 * 1024 * 1024
	wave3StoreMaxJSONBytes = maxSiteJSONBytes
	wave3StoreMaxRecords   = 30
)

var (
	wave3StoreRxHydratedTrack = newLazyRegexp(`(?i)(?:"trackingNumber"|"tracking_number"|"checkpoints"|"trackingStatus"|"deliveryStatus"|"orderNumber"|"order_number"|"courierSlug"|"slug"\s*:\s*"(?:ups|usps|fedex|dhl|ontrac|lasership|dpd|royal-mail))`)
)

// registerBuiltinHTMLModesWave3StoreAddons registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.

var wave3StoreTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"forbidden", "tracking not found", "shipment not found",
		"article not found", "product not found",
	},
	ExtraGenericTitles: []string{
		"search", "menu", "navigation", "route tracking",
	},
}

var wave3StoreNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectStoreSegments: true,
	},
	Title:            wave3StoreTitleOpts,
	CheckH1Negative:  true,
	SPAShellMaxBytes: -1,
	HardBodyMarkers: []string{
		"cf-mitigated", "cdn-cgi/challenge-platform",
		"checking your browser before accessing",
		"enable javascript and cookies to continue",
		"ddos-guard", "px-captcha",
	},
	CustomCheck: func(_, _, low, _, _ string, _ bool) bool {
		doc := ParseHTMLDoc(low, 64*1024)
		title := strings.TrimSpace(doc.Text("title"))
		h1 := strings.TrimSpace(doc.Text("h1"))
		if waveCommonIsNegativeTitle(title, &wave3StoreTitleOpts) || waveCommonIsNegativeTitle(h1, &wave3StoreTitleOpts) {
			return true
		}
		bodyText := waveCommonCleanText(doc.Text("body"))
		if strings.Contains(low, "scheduled maintenance") || strings.Contains(low, "down for maintenance") || strings.Contains(low, "temporarily unavailable") {
			if len(bodyText) < 800 {
				return true
			}
		}
		if len(bodyText) < 120 &&
			!strings.Contains(low, "__next_data__") &&
			!strings.Contains(low, "__remixcontext") &&
			!strings.Contains(low, "selling_plan") &&
			!strings.Contains(low, "ld+json") &&
			!strings.Contains(low, "klaviyo") &&
			!strings.Contains(low, "attn.tv") {
			if strings.Contains(low, `id="root"`) || strings.Contains(low, `id='root'`) ||
				strings.Contains(low, `id="app"`) || strings.Contains(low, `id='app'`) ||
				strings.Contains(low, `id="__next"`) || strings.Contains(low, `id="__nuxt"`) ||
				waveCommonIsGenericTitle(title, &wave3StoreTitleOpts) {
				return true
			}
		}
		return false
	},
}

func registerBuiltinHTMLModesWave3StoreAddons() {
	for _, mode := range []string{
		"shopify_filter_apps_html",
		"rebuy_searchanise_html",
	} {
		registerExternalHTMLModeLazyBuiltin(mode, func(_, _ string, _ func() string, _ string) *DeclarativePostFetchResult {
			return runCompanionNoOpHTML()
		})
	}
	for _, mode := range []string{
		"aftership_tracking_html",
		"branded_tracking_pack_html",
		"gorgias_reamaze_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3StoreAddonsRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
	registerDSLV2DispatchHTMLModes(wave3StoreDSLV2Modes)
}

// wave3StoreDSLV2Modes maps the modes that DSL v2 batch 50 replaced to the adapters that read their pages now.
var wave3StoreDSLV2Modes = map[string]string{
	"shopify_hydrogen_html":            "shopify-hydrogen",
	"recharge_bold_subscriptions_html": "recharge-bold-subscriptions",
	"klaviyo_attentive_forms_html":     "klaviyo-attentive-forms",
}

// IsWave3StoreAddonsHTMLMode reports whether mode is handled by Category I Store Add-Ons HTML extractors (#263-#270).
func IsWave3StoreAddonsHTMLMode(mode string) bool {
	switch mode {
	case "shopify_hydrogen_html",
		"recharge_bold_subscriptions_html",
		"shopify_filter_apps_html",
		"rebuy_searchanise_html",
		"aftership_tracking_html",
		"branded_tracking_pack_html",
		"gorgias_reamaze_html",
		"klaviyo_attentive_forms_html":
		return true
	default:
		return false
	}
}

// IsWave3StoreAddonsJSONMode reports whether mode is handled by Category I Store Add-Ons JSON formatters (#265, #266).
func IsWave3StoreAddonsJSONMode(mode string) bool {
	switch mode {
	case "shopify_filter_apps_json",
		"rebuy_searchanise_json":
		return true
	default:
		return false
	}
}

func wave3StoreDefaultExtractorID(mode string) string {
	switch mode {
	case "shopify_hydrogen_html":
		return "shopify-hydrogen"
	case "recharge_bold_subscriptions_html":
		return "recharge-bold-subscriptions"
	case "shopify_filter_apps_html", "shopify_filter_apps_json":
		return "shopify-filter-apps"
	case "rebuy_searchanise_html", "rebuy_searchanise_json":
		return "rebuy-searchanise"
	case "aftership_tracking_html":
		return "aftership-tracking-page"
	case "branded_tracking_pack_html":
		return "branded-tracking-pack"
	case "gorgias_reamaze_html":
		return "gorgias-reamaze"
	case "klaviyo_attentive_forms_html":
		return "klaviyo-attentive-forms"
	default:
		return ""
	}
}

func wave3StoreMatchesModePrefilter(mode, rawHTML string) bool {
	probe256K := rawHTML
	if len(probe256K) > 256*1024 {
		probe256K = probe256K[:256*1024]
	}
	switch mode {
	case "aftership_tracking_html":
		if containsAnyFoldASCIIExtract(probe256K, "aftership") {
			return true
		}
		return containsAnyFoldASCIIExtract(rawHTML, "__next_data__") && containsAnyFoldASCIIExtract(probe256K, "tracking", "checkpoint")
	case "branded_tracking_pack_html":
		return containsAnyFoldASCIIExtract(probe256K, "narvar", "parcelpanel", "routeapp.io", "tracking.route.com", "route tracking", "malomo", "wonderment")
	case "gorgias_reamaze_html":
		return containsAnyFoldASCIIExtract(rawHTML, "gorgias.help", "gorgias-help", "reamaze.com") || containsAnyFoldASCIIExtract(probe256K, "reamaze")
	default:
		return true
	}
}

// Wave3StoreAddonsRunHTML executes a Category I Store Add-Ons HTML extractor (#263-#270).
// Companion-only modes (#265, #266) always return nil so they never preempt shopify_html.
func Wave3StoreAddonsRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if mode == "shopify_filter_apps_html" || mode == "rebuy_searchanise_html" {
		return runCompanionNoOpHTML()
	}
	if id := wave3StoreDSLV2Modes[mode]; id != "" {
		return ApplyAdapterDSLV2HTMLAs(id, rawHTML, baseURL, extractorID)
	}
	if !IsWave3StoreAddonsHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3StoreMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3StoreMaxHTMLBytes)
	}
	trimmed := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmed == "" || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil
	}
	if !wave3StoreMatchesModePrefilter(mode, rawHTML) {
		return nil
	}
	if waveCommonHasNegativeShell(mode, rawHTML, "", baseURL, &wave3StoreNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3StoreDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "aftership_tracking_html":
		res = wave3StoreExtractAfterShipHTML(rawHTML, baseURL, extractorID)
	case "branded_tracking_pack_html":
		res = wave3StoreExtractBrandedTrackingHTML(rawHTML, baseURL, extractorID)
	case "gorgias_reamaze_html":
		res = wave3StoreExtractGorgiasReamazeHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return res
}

// RunWave3StoreAddonsHTMLMode executes a Category I HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3StoreAddonsHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3StoreAddonsRunHTML(mode, rawHTML, baseURL, wave3StoreDefaultExtractorID(mode))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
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

// FormatWave3StoreAddonsJSONDoc formats a Category I Store Add-Ons JSON payload into DeclarativeFormattedDoc.
func FormatWave3StoreAddonsJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3StoreAddonsJSONMode(mode) || len(raw) == 0 || len(raw) > wave3StoreMaxJSONBytes {
		return nil, false
	}
	payload := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	// Both modes migrated to the adapters' JSON dslV2 routes (PRIMITIVES-RFC P16 headingTemplate). The mode
	// names stay so packs and manifests that still say `uses: legacy/<mode>` validate.
	switch mode {
	case "shopify_filter_apps_json":
		return formatAdapterDSLV2CompanionJSON("shopify-filter-apps", payload, origURL)
	case "rebuy_searchanise_json":
		return formatAdapterDSLV2CompanionJSON("rebuy-searchanise", payload, origURL)
	}
	return nil, false
}

// FormatWave3StoreAddonsJSONMode formats a Category I JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3StoreAddonsJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3StoreAddonsJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Shared Hygiene & Validation Helpers ─────────────────────────────────────────────────────────

func wave3StorePlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(v, maxLen)
}

func wave3StoreFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func wave3StoreLowerProbe(rawHTML string, maxBytes int) string {
	return strings.ToLower(truncateUTF8SafeFullDocGo(rawHTML, maxBytes))
}

func wave3StoreValidateISODate(raw string) string {
	s := strings.TrimSpace(raw)
	if d, ok := waveCommonMatchISODatePrefix(s, false); ok {
		return d
	}
	return ""
}

func wave3StoreHTMLToMD(frag, baseURL string) (string, []string) {
	trimmed := strings.TrimSpace(frag)
	if trimmed == "" {
		return "", nil
	}
	if !strings.Contains(trimmed, "<") {
		return SanitizeSchemaPlainField(trimmed, 8000), nil
	}
	ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+trimmed+"</body></html>", FullExtractOptions{
		BaseURL:                 baseURL,
		OnlyMainContent:         false,
		IncludeImages:           true,
		IsFragment:              true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	return ext.Markdown, ext.Links
}

func wave3StoreExtractScriptJSONByID(rawHTML, scriptID string) (any, bool) {
	marker := fmt.Sprintf(`id="%s"`, scriptID)
	idx := indexFoldASCIIExtract(rawHTML, strings.ToLower(marker))
	if idx < 0 {
		markerSQ := fmt.Sprintf(`id='%s'`, scriptID)
		idx = indexFoldASCIIExtract(rawHTML, strings.ToLower(markerSQ))
	}
	if idx < 0 {
		return nil, false
	}
	gt := strings.IndexByte(rawHTML[idx:], '>')
	if gt < 0 {
		return nil, false
	}
	start := idx + gt + 1
	endRel := indexFoldASCIIExtract(rawHTML[start:], "</script>")
	if endRel < 0 || endRel > 1024*1024 {
		return nil, false
	}
	rawJSON := strings.TrimSpace(rawHTML[start : start+endRel])
	if rawJSON == "" || (rawJSON[0] != '{' && rawJSON[0] != '[') {
		return nil, false
	}
	return decodeJSONWithNumbers([]byte(rawJSON))
}

func wave3StoreAppendLink(links *[]string, seen map[string]bool, rawURL string) {
	if rawURL == "" || seen[rawURL] || len(*links) >= 40 {
		return
	}
	seen[rawURL] = true
	*links = append(*links, rawURL)
}

func wave3StoreAsSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

// ── #262: Shopify Storefront GraphQL JSON Formatter ─────────────────────────────────────────────

// ── #265: Shopify Filter Apps (Boost Commerce / Globo) JSON Formatter ───────────────────────────

// ── #266: Rebuy & Searchanise JSON Formatter ────────────────────────────────────────────────────

// ── #267: AfterShip Tracking Page HTML Extractor ────────────────────────────────────────────────

func wave3StoreExtractAfterShipHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	low := wave3StoreLowerProbe(rawHTML, 256*1024)
	if !strings.Contains(low, "aftership") &&
		!(strings.Contains(rawHTML, "__NEXT_DATA__") && (strings.Contains(low, "tracking") || strings.Contains(low, "checkpoint"))) {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 256*1024)
	title := wave3StoreFirstNonEmpty(
		wave3StorePlain(doc.Text("h1"), 220),
		wave3StorePlain(doc.Text("title"), 220),
	)

	var md []string
	var recs []map[string]any
	var links []string
	seenLinks := map[string]bool{}

	// 1. Parse __NEXT_DATA__ for tracking payload or portal brand config
	trackingNum := ""
	courier := ""
	status := ""
	estDelivery := ""
	brandName := ""

	type checkpointRow struct {
		Time     string
		Location string
		Status   string
		Message  string
	}
	var checkpoints []checkpointRow

	if nextObj, okNext := wave3StoreExtractScriptJSONByID(rawHTML, "__NEXT_DATA__"); okNext {
		if nm := waveCommonAsMap(nextObj); nm != nil {
			if props := waveCommonAsMap(nm["props"]); props != nil {
				if pageProps := waveCommonAsMap(props["pageProps"]); pageProps != nil {
					if org := waveCommonAsMap(pageProps["organization"]); org != nil {
						brandName = wave3StorePlain(org["name"], 140)
					}
					if brandName == "" {
						if portal := waveCommonAsMap(pageProps["portal"]); portal != nil {
							brandName = wave3StorePlain(portal["brandName"], 140)
						}
					}
					tr := waveCommonAsMap(pageProps["tracking"])
					if tr == nil {
						tr = waveCommonAsMap(pageProps["shipment"])
					}
					if tr != nil {
						trackingNum = wave3StoreFirstNonEmpty(wave3StorePlain(tr["tracking_number"], 80), wave3StorePlain(tr["trackingNumber"], 80))
						courier = wave3StoreFirstNonEmpty(wave3StorePlain(tr["courier_name"], 100), wave3StorePlain(tr["slug"], 80), wave3StorePlain(tr["courier"], 100))
						status = wave3StoreFirstNonEmpty(wave3StorePlain(tr["subtag_message"], 120), wave3StorePlain(tr["tag"], 80), wave3StorePlain(tr["status"], 80))
						estDelivery = wave3StoreFirstNonEmpty(
							wave3StoreValidateISODate(wave3StorePlain(tr["expected_delivery"], 40)),
							wave3StorePlain(tr["expected_delivery"], 60),
						)
						for i, rawCP := range wave3StoreAsSlice(tr["checkpoints"]) {
							if i >= 25 {
								break
							}
							if cpm := waveCommonAsMap(rawCP); cpm != nil {
								checkpoints = append(checkpoints, checkpointRow{
									Time:     wave3StoreFirstNonEmpty(wave3StorePlain(cpm["checkpoint_time"], 40), wave3StorePlain(cpm["time"], 40)),
									Location: wave3StoreFirstNonEmpty(wave3StorePlain(cpm["location"], 100), wave3StorePlain(cpm["city"], 80)),
									Status:   wave3StoreFirstNonEmpty(wave3StorePlain(cpm["tag"], 60), wave3StorePlain(cpm["subtag_message"], 80)),
									Message:  wave3StorePlain(cpm["message"], 200),
								})
							}
						}
					}
				}
			}
		}
	}

	// 2. Fallback to hydrated AfterShip DOM
	if trackingNum == "" {
		trackingNum = wave3StorePlain(doc.Text(".tracking-number, [data-testid='tracking-number']"), 80)
	}
	if status == "" {
		status = wave3StorePlain(doc.Text(".tracking-status, [data-testid='tracking-status'], .tag-label"), 120)
	}
	if courier == "" {
		courier = wave3StorePlain(doc.Text(".courier-name, [data-testid='courier-name']"), 100)
	}
	if len(checkpoints) == 0 {
		for _, cp := range doc.Select(".checkpoint, .checkpoints-list li", 20) {
			msg := waveCommonCleanText(cp.Text())
			if len(msg) > 6 {
				checkpoints = append(checkpoints, checkpointRow{Message: wave3StorePlain(msg, 200)})
			}
		}
	}

	bodyText := waveCommonCleanText(doc.Text("main, .tracking-container, body"))
	hasTrackingData := trackingNum != "" || status != "" || len(checkpoints) > 0
	hasHydratedPortal := brandName != "" && len(bodyText) >= 80
	if !hasTrackingData && !hasHydratedPortal {
		return nil
	}

	heading := wave3StoreFirstNonEmpty(title, brandName, "AfterShip Order Tracking")
	md = append(md, "# "+escapeDeclMarkdownBrackets(heading))
	var bullets []string
	if brandName != "" {
		bullets = append(bullets, "- **Merchant**: "+escapeDeclMarkdownBrackets(brandName))
	}
	if trackingNum != "" {
		bullets = append(bullets, "- **Tracking Number**: `"+trackingNum+"`")
	}
	if courier != "" {
		bullets = append(bullets, "- **Carrier**: "+escapeDeclMarkdownBrackets(courier))
	}
	if status != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
	}
	if estDelivery != "" {
		bullets = append(bullets, "- **Estimated Delivery**: "+escapeDeclMarkdownBrackets(estDelivery))
	}
	if len(bullets) > 0 {
		md = append(md, strings.Join(bullets, "\n"))
	}

	if len(checkpoints) > 0 {
		var rows []string
		for _, cp := range checkpoints {
			rows = append(rows, fmt.Sprintf("| %s | %s | %s | %s |",
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(cp.Time, "-")),
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(cp.Location, "-")),
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(cp.Status, "-")),
				escapeDeclMarkdownBrackets(wave3StoreFirstNonEmpty(cp.Message, "-"))))
			recs = append(recs, map[string]any{
				"type":     "checkpoint",
				"time":     cp.Time,
				"location": cp.Location,
				"status":   cp.Status,
				"message":  cp.Message,
			})
		}
		md = append(md, "## Tracking Checkpoints\n\n| Time | Location | Status | Event |\n|---|---|---|---|\n"+strings.Join(rows, "\n"))
	} else if bodyText != "" {
		md = append(md, "## Tracking Portal\n\n"+wave3StorePlain(bodyText, 1200))
		recs = append(recs, map[string]any{"type": "portal", "brand": brandName, "tracking_number": trackingNum})
	}

	for _, a := range doc.Select("a[href]", 20) {
		if href, ok := a.Attr("href"); ok {
			wave3StoreAppendLink(&links, seenLinks, waveCommonResolveHTTPURL(href, baseURL, true))
		}
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       heading,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}

// ── #268: Branded Tracking Pack (Narvar / Route / ParcelPanel / Malomo / Wonderment) ────────────

func wave3StoreExtractBrandedTrackingHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	probe := truncateUTF8SafeFullDocGo(rawHTML, 256*1024)
	low := strings.ToLower(probe)
	if !strings.Contains(low, "narvar") &&
		!strings.Contains(low, "parcelpanel") &&
		!strings.Contains(low, "routeapp.io") &&
		!strings.Contains(low, "tracking.route.com") &&
		!strings.Contains(low, "route tracking") &&
		!strings.Contains(low, "malomo") &&
		!strings.Contains(low, "wonderment") {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, 256*1024)
	bodyText := waveCommonCleanText(doc.Text("body"))

	// Strictly reject empty 1 KB CSR shells like tracking.route.com/ lacking hydrated tracking/order/checkpoint payload
	hasHydratedTrack := wave3StoreRxHydratedTrack.MatchString(probe)
	if !hasHydratedTrack && len(bodyText) < 200 {
		return nil
	}
	if strings.Contains(low, "route tracking") && !hasHydratedTrack {
		return nil
	}

	platform := "Branded Tracking"
	switch {
	case strings.Contains(low, "narvar"):
		platform = "Narvar"
	case strings.Contains(low, "parcelpanel"):
		platform = "ParcelPanel"
	case strings.Contains(low, "route"):
		platform = "Route"
	case strings.Contains(low, "malomo"):
		platform = "Malomo"
	case strings.Contains(low, "wonderment"):
		platform = "Wonderment"
	}

	trackingNum := ""
	orderNum := ""
	carrier := ""
	status := ""
	retailer := ""
	var checkpointLines []string
	var recs []map[string]any

	if nextObj, okNext := wave3StoreExtractScriptJSONByID(rawHTML, "__NEXT_DATA__"); okNext {
		if nm := waveCommonAsMap(nextObj); nm != nil {
			if props := waveCommonAsMap(nm["props"]); props != nil {
				if pp := waveCommonAsMap(props["pageProps"]); pp != nil {
					retailer = wave3StoreFirstNonEmpty(wave3StorePlain(pp["retailer"], 100), wave3StorePlain(pp["retailerName"], 100), wave3StorePlain(pp["brand"], 100))
					trackingNum = wave3StoreFirstNonEmpty(wave3StorePlain(pp["trackingNumber"], 80), wave3StorePlain(pp["tracking_number"], 80))
					orderNum = wave3StoreFirstNonEmpty(wave3StorePlain(pp["orderNumber"], 80), wave3StorePlain(pp["order_number"], 80))
					carrier = wave3StoreFirstNonEmpty(wave3StorePlain(pp["carrier"], 80), wave3StorePlain(pp["carrierName"], 80))
					status = wave3StoreFirstNonEmpty(wave3StorePlain(pp["status"], 100), wave3StorePlain(pp["deliveryStatus"], 100))
					if tr := waveCommonAsMap(pp["tracking"]); tr != nil {
						trackingNum = wave3StoreFirstNonEmpty(trackingNum, wave3StorePlain(tr["trackingNumber"], 80), wave3StorePlain(tr["tracking_number"], 80))
						carrier = wave3StoreFirstNonEmpty(carrier, wave3StorePlain(tr["carrier"], 80))
						status = wave3StoreFirstNonEmpty(status, wave3StorePlain(tr["status"], 100))
						for i, rawCP := range wave3StoreAsSlice(tr["checkpoints"]) {
							if i >= 20 {
								break
							}
							if cpm := waveCommonAsMap(rawCP); cpm != nil {
								msg := wave3StoreFirstNonEmpty(wave3StorePlain(cpm["message"], 200), wave3StorePlain(cpm["description"], 200), wave3StorePlain(cpm["status"], 120))
								dt := wave3StoreFirstNonEmpty(wave3StorePlain(cpm["time"], 40), wave3StorePlain(cpm["date"], 40))
								loc := wave3StorePlain(cpm["location"], 100)
								if msg != "" {
									checkpointLines = append(checkpointLines, fmt.Sprintf("- %s %s %s", dt, loc, msg))
									recs = append(recs, map[string]any{"type": "checkpoint", "time": dt, "location": loc, "message": msg})
								}
							}
						}
					}
				}
			}
		}
	}

	if trackingNum == "" {
		trackingNum = wave3StorePlain(doc.Text(".tracking-number, .pp_tracking_number, [data-testid='tracking-number']"), 80)
	}
	if status == "" {
		status = wave3StorePlain(doc.Text(".tracking-status, .pp_tracking_status, .shipment-status"), 120)
	}
	if carrier == "" {
		carrier = wave3StorePlain(doc.Text(".carrier-name, .pp_carrier_name"), 100)
	}
	if len(checkpointLines) == 0 {
		for _, el := range doc.Select(".pp_checkpoint, .tracking-event, .checkpoint-item", 20) {
			txt := waveCommonCleanText(el.Text())
			if len(txt) > 6 {
				checkpointLines = append(checkpointLines, "- "+wave3StorePlain(txt, 220))
				recs = append(recs, map[string]any{"type": "checkpoint", "message": wave3StorePlain(txt, 220)})
			}
		}
	}

	title := wave3StoreFirstNonEmpty(
		wave3StorePlain(doc.Text("h1"), 200),
		wave3StorePlain(doc.Text("title"), 200),
		platform+" Tracking",
	)
	hasHydratedPayload := trackingNum != "" || orderNum != "" || status != "" || len(checkpointLines) > 0 || (retailer != "" && len(bodyText) >= 120)
	if !hasHydratedPayload {
		return nil
	}

	var md []string
	md = append(md, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Tracking Platform**: "+platform)
	if retailer != "" {
		bullets = append(bullets, "- **Retailer**: "+escapeDeclMarkdownBrackets(retailer))
	}
	if orderNum != "" {
		bullets = append(bullets, "- **Order**: `"+orderNum+"`")
	}
	if trackingNum != "" {
		bullets = append(bullets, "- **Tracking Number**: `"+trackingNum+"`")
	}
	if carrier != "" {
		bullets = append(bullets, "- **Carrier**: "+escapeDeclMarkdownBrackets(carrier))
	}
	if status != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
	}
	md = append(md, strings.Join(bullets, "\n"))
	if len(checkpointLines) > 0 {
		md = append(md, "## Checkpoints\n\n"+strings.Join(checkpointLines, "\n"))
	} else if bodyText != "" {
		md = append(md, "## Tracking Details\n\n"+wave3StorePlain(bodyText, 1200))
		recs = append(recs, map[string]any{"type": "tracking", "platform": platform, "retailer": retailer, "status": status})
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(md, "\n\n"),
		Records:     recs,
	}
}

// ── #269: Gorgias & Re:amaze Help Center HTML Extractor ─────────────────────────────────────────

func wave3StoreExtractGorgiasReamazeHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	low := wave3StoreLowerProbe(rawHTML, 256*1024)
	isGorgias := strings.Contains(low, "assets.gorgias.help") || strings.Contains(low, "gorgias.help") || strings.Contains(low, "gorgias-help")
	if !isGorgias && len(rawHTML) > 256*1024 {
		isGorgias = indexFoldASCIIExtract(rawHTML, "gorgias.help") >= 0 || indexFoldASCIIExtract(rawHTML, "gorgias-help") >= 0
	}
	isReamaze := strings.Contains(low, "cdn.reamaze.com") || strings.Contains(low, "reamaze.com") || (strings.Contains(low, "topic-index") && strings.Contains(low, "reamaze"))
	if !isGorgias && !isReamaze {
		return nil
	}

	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc == nil {
			slim := stripScriptsAndStylesDeclHTML(rawHTML)
			if len(slim) > 512*1024 {
				slim = truncateUTF8SafeFullDocGo(slim, 512*1024)
			}
			doc = ParseHTMLDoc(slim, 512*1024)
		}
		return doc
	}
	var md []string
	var recs []map[string]any
	var links []string
	seenLinks := map[string]bool{}
	title := ""
	desc := ""

	resolveGorgiasSlugURL := func(m map[string]any) string {
		if m == nil {
			return ""
		}
		if direct := wave3StoreFirstNonEmpty(wave3StorePlain(m["url"], 400), wave3StorePlain(m["path"], 400)); direct != "" {
			return waveCommonResolveHTTPURL(direct, baseURL, true)
		}
		slug := strings.Trim(wave3StorePlain(m["slug"], 200), "/")
		if slug == "" {
			return ""
		}
		if u, err := url.Parse(baseURL); err == nil && u.Scheme != "" && u.Host != "" {
			if idxArt := strings.Index(u.Path, "/articles/"); idxArt >= 0 {
				return waveCommonResolveHTTPURL(u.Path[:idxArt+len("/articles/")]+slug, baseURL, true)
			}
			return waveCommonResolveHTTPURL("/articles/"+slug, baseURL, true)
		}
		return ""
	}

	if isGorgias {
		// Parse Gorgias __NEXT_DATA__
		if nextObj, okNext := wave3StoreExtractScriptJSONByID(rawHTML, "__NEXT_DATA__"); okNext {
			if nm := waveCommonAsMap(nextObj); nm != nil {
				if props := waveCommonAsMap(nm["props"]); props != nil {
					if pp := waveCommonAsMap(props["pageProps"]); pp != nil {
						if art := waveCommonAsMap(pp["article"]); art != nil {
							title = wave3StorePlain(art["title"], 250)
							desc = wave3StorePlain(art["excerpt"], 300)
							bodyHTML := wave3StoreFirstNonEmpty(wave3StorePlain(art["body"], 64*1024), wave3StorePlain(art["bodyHtml"], 64*1024))
							if bodyHTML != "" {
								bodyMD, bodyLinks := wave3StoreHTMLToMD(bodyHTML, baseURL)
								if title != "" {
									md = append(md, "# "+escapeDeclMarkdownBrackets(title))
								}
								md = append(md, "- **Help Center**: Gorgias")
								if upd := wave3StoreValidateISODate(wave3StorePlain(art["updatedAt"], 40)); upd != "" {
									md[len(md)-1] += "\n- **Updated**: " + upd
								}
								if bodyMD != "" {
									md = append(md, bodyMD)
								}
								for _, l := range bodyLinks {
									wave3StoreAppendLink(&links, seenLinks, l)
								}
								recs = append(recs, map[string]any{"type": "article", "platform": "gorgias", "title": title})
							}
						}
						if len(recs) == 0 {
							var articleItems []string
							var navItems []string
							seenCats := map[string]bool{}

							if selCat := waveCommonAsMap(pp["selectedCategory"]); selCat != nil {
								if ct := wave3StoreFirstNonEmpty(wave3StorePlain(selCat["name"], 220), wave3StorePlain(selCat["title"], 220)); ct != "" {
									title = ct
								}
								if cd := wave3StoreFirstNonEmpty(wave3StorePlain(selCat["description"], 300), wave3StorePlain(selCat["subtitle"], 300)); cd != "" {
									desc = cd
								}
							}

							childArticles := wave3StoreAsSlice(pp["childrenArticles"])
							if len(childArticles) == 0 {
								if selCat := waveCommonAsMap(pp["selectedCategory"]); selCat != nil {
									childArticles = wave3StoreAsSlice(selCat["childrenArticles"])
									if len(childArticles) == 0 {
										childArticles = wave3StoreAsSlice(selCat["articles"])
									}
								}
							}
							for _, rawArt := range childArticles {
								if len(recs) >= wave3StoreMaxRecords {
									break
								}
								am := waveCommonAsMap(rawArt)
								if am == nil {
									continue
								}
								at := wave3StoreFirstNonEmpty(wave3StorePlain(am["title"], 200), wave3StorePlain(am["name"], 200))
								if at == "" {
									continue
								}
								au := resolveGorgiasSlugURL(am)
								ax := wave3StoreFirstNonEmpty(wave3StorePlain(am["excerpt"], 240), wave3StorePlain(am["description"], 240), wave3StorePlain(am["summary"], 240))
								line := "- " + escapeDeclMarkdownBrackets(at)
								if au != "" {
									line = fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(at), au)
									wave3StoreAppendLink(&links, seenLinks, au)
								}
								if ax != "" {
									line += " — " + escapeDeclMarkdownBrackets(ax)
								}
								articleItems = append(articleItems, line)
								rec := map[string]any{"type": "article", "platform": "gorgias", "title": at}
								if title != "" {
									rec["category"] = title
								}
								if au != "" {
									rec["url"] = au
								}
								if ax != "" {
									rec["excerpt"] = ax
								}
								recs = append(recs, rec)
							}

							appendCategories := func(rawCats []any) {
								for _, rawCat := range rawCats {
									cm := waveCommonAsMap(rawCat)
									if cm == nil {
										continue
									}
									cn := wave3StoreFirstNonEmpty(wave3StorePlain(cm["name"], 140), wave3StorePlain(cm["title"], 140))
									if cn == "" {
										continue
									}
									ck := strings.ToLower(cn)
									if seenCats[ck] {
										continue
									}
									seenCats[ck] = true
									cu := resolveGorgiasSlugURL(cm)
									if cu != "" {
										navItems = append(navItems, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(cn), cu))
										wave3StoreAppendLink(&links, seenLinks, cu)
									} else {
										navItems = append(navItems, "- "+escapeDeclMarkdownBrackets(cn))
									}
									if len(recs) < wave3StoreMaxRecords {
										catRec := map[string]any{"type": "category", "platform": "gorgias", "name": cn}
										if cu != "" {
											catRec["url"] = cu
										}
										recs = append(recs, catRec)
									}
								}
							}
							appendCategories(wave3StoreAsSlice(pp["categories"]))
							appendCategories(wave3StoreAsSlice(pp["sidebarCategories"]))

							for _, rawNav := range wave3StoreAsSlice(pp["headerNavigationItems"]) {
								if nm2 := waveCommonAsMap(rawNav); nm2 != nil {
									nt := wave3StorePlain(nm2["label"], 120)
									nu := waveCommonResolveHTTPURL(wave3StorePlain(nm2["url"], 400), baseURL, true)
									if nt != "" {
										if nu != "" {
											navItems = append(navItems, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(nt), nu))
											wave3StoreAppendLink(&links, seenLinks, nu)
										} else {
											navItems = append(navItems, "- "+escapeDeclMarkdownBrackets(nt))
										}
									}
								}
							}
							if len(articleItems) > 0 || len(navItems) > 0 {
								if title == "" {
									d := ensureDoc()
									title = wave3StoreFirstNonEmpty(wave3StorePlain(d.Text("h1"), 220), wave3StorePlain(d.Text("title"), 220), "Gorgias Help Center")
								}
								md = append(md, "# "+escapeDeclMarkdownBrackets(title))
								md = append(md, "- **Help Center**: Gorgias")
								if desc != "" {
									md = append(md, escapeDeclMarkdownBrackets(desc))
								}
								if len(articleItems) > 0 {
									md = append(md, "## Articles\n\n"+strings.Join(articleItems, "\n"))
								}
								if len(navItems) > 0 {
									md = append(md, "## Topics\n\n"+strings.Join(navItems, "\n"))
								}
							}
						}
					}
				}
			}
		}
	}

	// Re:amaze branch (or Gorgias DOM fallback)
	if len(md) == 0 {
		d := ensureDoc()
		platform := "Re:amaze"
		if isGorgias {
			platform = "Gorgias"
		}
		title = wave3StoreFirstNonEmpty(
			wave3StorePlain(d.Text(`h1[itemprop="name"]`), 250),
			wave3StorePlain(d.Text("h1"), 250),
			wave3StorePlain(d.Text("title"), 250),
		)
		if title == "" {
			return nil
		}
		bodyHTML := wave3StoreFirstNonEmpty(
			d.HTML(`[itemprop="text"]`),
			d.HTML(".kb-article-body"),
			d.HTML(".article-content"),
			d.HTML("article"),
		)
		bodyMD, bodyLinks := wave3StoreHTMLToMD(bodyHTML, baseURL)
		for _, l := range bodyLinks {
			wave3StoreAppendLink(&links, seenLinks, l)
		}

		var topicLines []string
		for _, a := range d.Select(".topic-index a, .content-list a, .kb-topic-list a", 30) {
			txt := waveCommonCleanText(a.Text())
			href, _ := a.Attr("href")
			resolved := waveCommonResolveHTTPURL(href, baseURL, true)
			if txt != "" && resolved != "" {
				topicLines = append(topicLines, fmt.Sprintf("- [%s](%s)", escapeDeclMarkdownBrackets(txt), resolved))
				wave3StoreAppendLink(&links, seenLinks, resolved)
				if len(recs) < wave3StoreMaxRecords {
					recs = append(recs, map[string]any{"type": "article_link", "platform": strings.ToLower(platform), "title": txt, "url": resolved})
				}
			}
		}

		if bodyMD == "" && len(topicLines) == 0 {
			return nil
		}
		md = append(md, "# "+escapeDeclMarkdownBrackets(title))
		md = append(md, "- **Help Center**: "+platform)
		if bodyMD != "" {
			md = append(md, bodyMD)
			if len(recs) == 0 {
				recs = append(recs, map[string]any{"type": "article", "platform": strings.ToLower(platform), "title": title})
			}
		}
		if len(topicLines) > 0 {
			md = append(md, "## Articles & Topics\n\n"+strings.Join(topicLines, "\n"))
		}
	}

	if len(md) == 0 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(md, "\n\n"),
		Links:       links,
		Records:     recs,
	}
}
