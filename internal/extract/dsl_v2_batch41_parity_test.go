package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// DSL v2 Batch 41 HTML parity suite: 23,000 differential HTML mutation trials (1,000 per migrated htmlMode)
// asserting byte-for-byte parity between the frozen legacy Go HTML extractors across wave2c_health_transport (4),
// wave2c_science (2), wave2d_media_video (14), and wave2d_local (3) and the pure-data dslV2 manifests.

type batch41HTMLSeed struct {
	html string
	url  string
}

type batch41ModeSpec struct {
	mode       string
	adapterID  string
	adapterDir string
	legacyRun  func(rawHTML, targetURL string) *DeclarativePostFetchResult
}

func batch41NormalizeResult(res *DeclarativePostFetchResult) ([]byte, bool) {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil, false
	}
	clean := sanitizePostFetchResultDeclHTML(res)
	if clean == nil || strings.TrimSpace(clean.Markdown) == "" {
		return nil, false
	}
	encoded, err := json.Marshal(clean)
	if err != nil {
		return nil, false
	}
	return encoded, true
}

func loadBatch41Seeds(t *testing.T, adapterDir string) []batch41HTMLSeed {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("adapters", adapterDir, "fixtures", "*.json"))
	sort.Strings(files)
	var seeds []batch41HTMLSeed
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read fixture %s: %v", f, err)
		}
		var fx struct {
			Mode        string `json:"mode"`
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
			Negatives   []struct {
				FinalURL string `json:"finalUrl"`
				Payload  string `json:"payload"`
			} `json:"negativeCases"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal %s: %v", f, err)
		}
		if fx.Mode != "html" {
			continue
		}
		seeds = append(seeds, batch41HTMLSeed{html: fx.MockPayload, url: fx.InputURL})
		for _, neg := range fx.Negatives {
			u := neg.FinalURL
			if u == "" {
				u = fx.InputURL
			}
			seeds = append(seeds, batch41HTMLSeed{html: neg.Payload, url: u})
		}
	}
	if len(seeds) == 0 {
		t.Fatalf("no HTML seeds found for %s", adapterDir)
	}
	return seeds
}

var batch41MutationTitles = []string{
	"<title>404 Page Not Found</title>",
	"<title>Scheduled Maintenance</title>",
	"<title>Just a moment...</title>",
	"<title>Search</title>",
	"<title>Valid Overview | Portal</title>",
}

func mutateBatch41Seed(rng *rand.Rand, base batch41HTMLSeed) (string, string) {
	html := base.html
	u := base.url
	ops := 1 + rng.Intn(3)
	for i := 0; i < ops; i++ {
		switch rng.Intn(8) {
		case 0:
			// Strip first <script...>...<\/script>
			low := strings.ToLower(html)
			if a := strings.Index(low, "<script"); a >= 0 {
				if b := strings.Index(low[a:], "</script>"); b >= 0 {
					html = html[:a] + html[a+b+9:]
				}
			}
		case 1:
			// Strip first <h1>...</h1>
			low := strings.ToLower(html)
			if a := strings.Index(low, "<h1"); a >= 0 {
				if b := strings.Index(low[a:], "</h1>"); b >= 0 {
					html = html[:a] + html[a+b+5:]
				}
			}
		case 2:
			// Strip first <dl>...</dl>
			low := strings.ToLower(html)
			if a := strings.Index(low, "<dl"); a >= 0 {
				if b := strings.Index(low[a:], "</dl>"); b >= 0 {
					html = html[:a] + html[a+b+5:]
				}
			}
		case 3:
			// Strip first <table>...</table>
			low := strings.ToLower(html)
			if a := strings.Index(low, "<table"); a >= 0 {
				if b := strings.Index(low[a:], "</table>"); b >= 0 {
					html = html[:a] + html[a+b+8:]
				}
			}
		case 4:
			// Mutate <title>...</title>
			snip := batch41MutationTitles[rng.Intn(len(batch41MutationTitles))]
			low := strings.ToLower(html)
			if a := strings.Index(low, "<title>"); a >= 0 {
				if b := strings.Index(low[a:], "</title>"); b >= 0 {
					html = html[:a] + snip + html[a+b+8:]
				}
			}
		case 5:
			// Mutate URL path to negative/edge variants
			suffixes := []string{"", "/404", "/error", "/not-found", "/Homepage.asp", "/login"}
			if parsedU, err := url.Parse(u); err == nil && parsedU.Host != "" {
				suf := suffixes[rng.Intn(len(suffixes))]
				if suf != "" {
					parsedU.Path = suf
				}
				u = parsedU.String()
			}
		case 6:
			// Replace entire HTML with negative/edge shells
			shells := []string{
				"",
				"plain text without angle brackets",
				`<html><head><title>Just a moment...</title></head><body><div id="root"></div></body></html>`,
				`<!doctype html><html><head><title>Loading</title></head><body><div id="app"></div></body></html>`,
				`<!doctype html><html><head><title>Sign in to your Wistia account</title></head><body><h1>Sign in to your Wistia account</h1></body></html>`,
			}
			html = shells[rng.Intn(len(shells))]
		case 7:
			// Inject harmless whitespace or extra paragraph before </body>
			low := strings.ToLower(html)
			if idx := strings.Index(low, "</body>"); idx >= 0 && len(html) < 32768 {
				html = html[:idx] + "\n<!-- comment -->\n" + html[idx:]
			}
		}
	}
	return html, u
}

func batch41AllModes() []batch41ModeSpec {
	runHT := func(mode string) func(string, string) *DeclarativePostFetchResult {
		return func(rawHTML, targetURL string) *DeclarativePostFetchResult {
			return frozenB41HTRunHTMLResult(mode, rawHTML, targetURL, frozenB41HTDefaultID(mode))
		}
	}
	runSci := func(mode string) func(string, string) *DeclarativePostFetchResult {
		return func(rawHTML, targetURL string) *DeclarativePostFetchResult {
			return frozenB41SciRunHTMLResult(mode, rawHTML, targetURL, frozenB41SciDefaultID(mode))
		}
	}
	runMV := func(mode string) func(string, string) *DeclarativePostFetchResult {
		return func(rawHTML, targetURL string) *DeclarativePostFetchResult {
			return frozenB41MediaVideoRunHTML(mode, rawHTML, targetURL, frozenB41MVDefaultID(mode))
		}
	}
	runLoc := func(mode string) func(string, string) *DeclarativePostFetchResult {
		return func(rawHTML, targetURL string) *DeclarativePostFetchResult {
			return frozenB41LocalRunHTMLEntry(mode, rawHTML, targetURL)
		}
	}
	return []batch41ModeSpec{
		// wave2c_health_transport (4)
		{mode: "dailymed_html", adapterID: "dailymed", adapterDir: "research-health/dailymed", legacyRun: runHT("dailymed_html")},
		{mode: "medlineplus_html", adapterID: "medlineplus", adapterDir: "research-health/medlineplus", legacyRun: runHT("medlineplus_html")},
		{mode: "fmcsa_safer_html", adapterID: "fmcsa-safer", adapterDir: "public-records/fmcsa-safer", legacyRun: runHT("fmcsa_safer_html")},
		{mode: "auto_dealer_html", adapterID: "auto-dealer-inventory", adapterDir: "commerce-social/auto-dealer-inventory", legacyRun: runHT("auto_dealer_html")},
		// wave2c_science (2)
		{mode: "weather_gov_html", adapterID: "weather-gov", adapterDir: "research-health/weather-gov", legacyRun: runSci("weather_gov_html")},
		{mode: "recreation_gov_html", adapterID: "recreation-gov-ridb", adapterDir: "public-records/recreation-gov-ridb", legacyRun: runSci("recreation_gov_html")},
		// wave2d_media_video (14)
		{mode: "brightspot_html", adapterID: "brightspot", adapterDir: "commerce-social/brightspot", legacyRun: runMV("brightspot_html")},
		{mode: "wp_vip_newspack_html", adapterID: "wordpress-vip-newspack", adapterDir: "commerce-social/wordpress-vip-newspack", legacyRun: runMV("wp_vip_newspack_html")},
		{mode: "nyt_html", adapterID: "nyt-api", adapterDir: "commerce-social/nyt-api", legacyRun: runMV("nyt_html")},
		{mode: "npr_pbs_html", adapterID: "npr-pbs", adapterDir: "commerce-social/npr-pbs", legacyRun: runMV("npr_pbs_html")},
		{mode: "medium_html", adapterID: "medium", adapterDir: "commerce-social/medium", legacyRun: runMV("medium_html")},
		{mode: "newsletter_archives_html", adapterID: "newsletter-archives", adapterDir: "commerce-social/newsletter-archives", legacyRun: runMV("newsletter_archives_html")},
		{mode: "newswire_html", adapterID: "newswire-pack", adapterDir: "commerce-social/newswire-pack", legacyRun: runMV("newswire_html")},
		{mode: "podcasts_apple_html", adapterID: "podcasts-apple-lookup", adapterDir: "commerce-social/podcasts-apple-lookup", legacyRun: runMV("podcasts_apple_html")},
		{mode: "vimeo_html", adapterID: "vimeo", adapterDir: "commerce-social/vimeo", legacyRun: runMV("vimeo_html")},
		{mode: "wistia_html", adapterID: "wistia", adapterDir: "commerce-social/wistia", legacyRun: runMV("wistia_html")},
		{mode: "brightcove_html", adapterID: "brightcove", adapterDir: "commerce-social/brightcove", legacyRun: runMV("brightcove_html")},
		{mode: "jwplayer_html", adapterID: "jwplayer", adapterDir: "commerce-social/jwplayer", legacyRun: runMV("jwplayer_html")},
		{mode: "twitch_kick_html", adapterID: "twitch-kick", adapterDir: "commerce-social/twitch-kick", legacyRun: runMV("twitch_kick_html")},
		{mode: "rumble_odysee_html", adapterID: "rumble-odysee", adapterDir: "commerce-social/rumble-odysee", legacyRun: runMV("rumble_odysee_html")},
		// wave2d_local (3)
		{mode: "ticketmaster_html", adapterID: "ticketmaster-discovery", adapterDir: "commerce-social/ticketmaster-discovery", legacyRun: runLoc("ticketmaster_html")},
		{mode: "county_assessor_html", adapterID: "county-assessor", adapterDir: "public-records/county-assessor", legacyRun: runLoc("county_assessor_html")},
		{mode: "hud_fhfa_html", adapterID: "hud-fhfa", adapterDir: "public-records/hud-fhfa", legacyRun: runLoc("hud_fhfa_html")},
	}
}

func TestBatch41DSLV2HTMLDifferentialParity(t *testing.T) {
	trialsPerMode := 1000
	if extractRaceSlowdown > 1 {
		trialsPerMode = max(250, trialsPerMode/extractRaceSlowdown)
	}
	modes := batch41AllModes()
	if len(modes) != 23 {
		t.Fatalf("expected 23 Batch 41 HTML modes, got %d", len(modes))
	}
	for idx, ms := range modes {
		ms := ms
		idx := idx
		t.Run(ms.mode, func(t *testing.T) {
			seeds := loadBatch41Seeds(t, ms.adapterDir)
			rng := rand.New(rand.NewSource(int64(20261211 + idx*1009)))
			for trial := 0; trial < trialsPerMode; trial++ {
				var rawHTML, targetURL string
				if trial < len(seeds) {
					rawHTML, targetURL = seeds[trial].html, seeds[trial].url
				} else {
					base := seeds[rng.Intn(len(seeds))]
					rawHTML, targetURL = mutateBatch41Seed(rng, base)
				}
				wantBytes, wantOK := batch41NormalizeResult(ms.legacyRun(rawHTML, targetURL))
				gotBytes, gotOK := batch41NormalizeResult(dispatchLegacyHTMLModeToDSLV2(ms.adapterID, rawHTML, targetURL, nil, ms.adapterID))
				if wantOK != gotOK {
					t.Fatalf("trial %d (%s): ok mismatch: legacy=%v dslV2=%v\nURL: %s\nHTML: %s\nwant=%s\ngot=%s",
						trial, ms.mode, wantOK, gotOK, targetURL, rawHTML, string(wantBytes), string(gotBytes))
				}
				if wantOK && !bytes.Equal(wantBytes, gotBytes) {
					t.Fatalf("trial %d (%s): payload mismatch\nURL: %s\nHTML: %s\nLEGACY: %s\nDSLV2:  %s",
						trial, ms.mode, targetURL, rawHTML, string(wantBytes), string(gotBytes))
				}
			}
		})
	}
}

var (
	_ = bytes.Equal
	_ = stdhtml.UnescapeString
	_ = math.Round
	_ = strconv.Atoi
	_ = time.RFC3339
)

// ── Frozen legacy vars, consts & HTML extractors (moved out of production binaries) ──

const (
	wave2cHTMaxRecords   = 25
	wave2cHTMaxHTMLBytes = 512 * 1024
	wave2cHTMaxXMLTokens = 45_000
)

var (
	wave2cHTNegShellOpts = waveNegativeShellOpts{
		URL: waveNegativeURLOpts{
			SkipDefault404AndMaint: true,
			ExtraPathSubstrings:    []string{"/sorrypages/", "/controller/datarequest"},
			ExtraPathSuffixes:      []string{"/404", "/404.html", "/homepage.asp"},
		},
		Title: waveNegativeTitleOpts{
			CheckGenericTitleInNeg:  true,
			ExtraNotFoundWordTokens: []string{"feed not found", "missing key", "invalid key", "invalid api key", "no aircraft found", "record inactive"},
			ExtraErrorPrefixes:      []string{"pqdc"},
			ExtraGenericTitles:      []string{"search", "npi registry", "faa registry", "transtats", "medlineplus", "dailymed", "findtreatment.gov"},
		},
		HardBodyMarkers:  []string{"the requested url was rejected", "transtats error page", "must provide webkey", "webkey not found", "no aircraft found"},
		SPAShellMaxBytes: 4096,
	}
	wave2cHTJSONErrorOpts = waveJSONErrorOpts{
		CheckStatusFailWords: true,
		ExtraErrorKeys:       []string{"Errors"},
	}
	wave2cHTFinalizeOpts    = waveFinalizeOpts{SanitizeScrapedMD: true, PublishedMeta: true}
	wave2cHTRxUSDOT         = newLazyRegexp(`^\d{1,12}$`)
	wave2cHTRxYearPrefix    = newLazyRegexp(`^(19\d{2}|20\d{2})\b`)
	wave2cHTRxDDCJsonAssign = newLazyRegexp(`window\.DDC\s*=`)
)

func frozenB41HTDefaultID(mode string) string {
	switch mode {
	case "nppes_npi_html":
		return "nppes-npi"
	case "cms_data_html":
		return "cms-data"
	case "dailymed_html":
		return "dailymed"
	case "medlineplus_html":
		return "medlineplus"
	case "cdc_wonder_html":
		return "cdc-wonder-healthdata"
	case "hrsa_samhsa_html":
		return "hrsa-samhsa-locator"
	case "fmcsa_safer_html":
		return "fmcsa-safer"
	case "bts_transtats_html":
		return "bts-transtats"
	case "transitland_html":
		return "transitland-gtfs"
	case "auto_dealer_html":
		return "auto-dealer-inventory"
	default:
		return ""
	}
}

func frozenB41HTRunHTMLResult(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2cHealthTransportHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if waveCommonHasNegativeShell("", rawHTML, "", baseURL, &wave2cHTNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = frozenB41HTDefaultID(mode)
	}
	switch mode {
	case "dailymed_html":
		return wave2cHTExtractDailyMedHTML(rawHTML, baseURL, extractorID)
	case "medlineplus_html":
		return wave2cHTExtractMedlinePlusHTML(rawHTML, baseURL, extractorID)
	case "fmcsa_safer_html":
		return wave2cHTExtractFMCSASaferHTML(rawHTML, baseURL, extractorID)
	case "auto_dealer_html":
		if indexFoldASCIIExtract(rawHTML, "application/ld+json") < 0 &&
			indexFoldASCIIExtract(rawHTML, "vehicle-card") < 0 &&
			indexFoldASCIIExtract(rawHTML, "srp-vehicle-item") < 0 &&
			indexFoldASCIIExtract(rawHTML, "inventory-listing") < 0 &&
			indexFoldASCIIExtract(rawHTML, "data-vin") < 0 {
			return nil
		}
		return wave2cHTExtractAutoDealerHTML(rawHTML, baseURL, extractorID)
	default:
		return nil
	}
}

// ── Shared Utilities & Rule 4/5 Validators ───────────────────────────────────────────────────────

func wave2cHTHead(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

func wave2cHTIntPtr(n int) *int {
	v := n
	return &v
}

func wave2cHTBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2cHTPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2cHTFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func wave2cHTNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if _, ok := waveCommonMatchISODatePrefix(s, false); ok {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s[:10]
		}
		return ""
	}
	if mm, dd, yyyy, _, ok := waveCommonParseUSSlashDate(s, false); ok {
		mo, _ := strconv.Atoi(mm)
		dy, _ := strconv.Atoi(dd)
		yr, _ := strconv.Atoi(yyyy)
		if yr >= 1700 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
		return ""
	}
	if yyyy, mm, dd, ok := waveCommonParseCompactYMD(s); ok {
		cand := yyyy + "-" + mm + "-" + dd
		if _, err := time.Parse("2006-01-02", cand); err == nil {
			return cand
		}
		return ""
	}
	for _, layout := range []string{"Jan 2, 2006", "Jan 02, 2006", "January 2, 2006", "2006-01-02T15:04:05Z", time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format("2006-01-02")
		}
	}
	return ""
}

func wave2cHTExtractQueryParam(rawURL string, keys ...string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	q := u.Query()
	for _, k := range keys {
		if val := SanitizeSchemaPlainField(q.Get(k), 160); val != "" {
			return val
		}
	}
	return ""
}

// ── HTML Fallback & Native HTML Extractors ───────────────────────────────────────────────────────

func wave2cHTExtractDailyMedHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cHTMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2cHTNegShellOpts.Title) {
		return nil
	}
	setID := wave2cHTExtractQueryParam(baseURL, "setid")
	var bullets []string
	if setID != "" {
		bullets = append(bullets, "- **Set ID**: `"+setID+"`")
	}
	specs := doc.DLMap("dl")
	keys := make([]string, 0, len(specs))
	for k := range specs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v := SanitizeSchemaPlainField(specs[k], 200); v != "" {
			bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
		}
	}
	var paras []string
	for _, p := range doc.Select("#drug-label p, main p, .drug-label-sections p, p", 14) {
		if txt := SanitizeSchemaPlainField(p.Text(), 900); len(txt) >= 20 {
			paras = append(paras, txt)
		}
	}
	if len(bullets) == 0 && len(paras) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	rec := map[string]any{
		"source": "dailymed",
		"title":  title,
		"url":    baseURL,
	}
	if setID != "" {
		rec["setid"] = setID
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cHTIntPtr(1),
		Returned:    wave2cHTIntPtr(1),
		Truncated:   wave2cHTBoolPtr(false),
	}
}

func wave2cHTExtractMedlinePlusHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cHTMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2cHTNegShellOpts.Title) {
		return nil
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 1000)
	var paras []string
	seen := make(map[string]bool)
	for _, sel := range []string{"#topic-summary p", "article p, main p", "p"} {
		for _, p := range doc.Select(sel, 18) {
			txt := SanitizeSchemaPlainField(p.Text(), 900)
			if len(txt) < 20 || seen[txt] {
				continue
			}
			seen[txt] = true
			paras = append(paras, txt)
			if len(paras) >= 10 {
				break
			}
		}
		if len(paras) > 0 {
			break
		}
	}
	if desc == "" && len(paras) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records: []map[string]any{{
			"source": "medlineplus",
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave2cHTIntPtr(1),
		Returned:  wave2cHTIntPtr(1),
		Truncated: wave2cHTBoolPtr(false),
	}
}

func wave2cHTExtractFMCSASaferHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := asciiLowerExtractString(wave2cHTHead(rawHTML, 32768))
	if strings.Contains(lower, "no records matching") || strings.Contains(lower, "record not found") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave2cHTMaxHTMLBytes)
	fields := make(map[string]string)
	targetKeys := []string{
		"Entity Type",
		"USDOT Status",
		"USDOT Number",
		"Operating Authority Status",
		"MC/MX/FF Number(s)",
		"Legal Name",
		"DBA Name",
		"Physical Address",
		"Phone",
		"Power Units",
		"Drivers",
		"Out of Service Date",
		"MCS-150 Form Date",
	}
	for _, tbl := range doc.Select("table", 20) {
		rows := tbl.TableRows()
		for _, row := range rows {
			for i := 0; i+1 < len(row); i++ {
				k := strings.TrimSuffix(strings.TrimSpace(row[i]), ":")
				v := SanitizeSchemaPlainField(row[i+1], 240)
				if k == "" || v == "" {
					continue
				}
				for _, tk := range targetKeys {
					if strings.EqualFold(k, tk) {
						if _, exists := fields[tk]; !exists {
							fields[tk] = v
						}
					}
				}
			}
		}
	}

	legal := fields["Legal Name"]
	dot := fields["USDOT Number"]
	if dot != "" && !wave2cHTRxUSDOT.MatchString(dot) {
		dot = wave2cHTExtractQueryParam(baseURL, "query_string")
		if !wave2cHTRxUSDOT.MatchString(dot) {
			dot = ""
		}
	}
	if legal == "" && dot == "" {
		return nil
	}
	title := wave2cHTFirstNonEmpty(legal, "USDOT "+dot)
	if legal != "" && dot != "" {
		title = fmt.Sprintf("%s (USDOT %s)", legal, dot)
	}

	var bullets []string
	rec := map[string]any{
		"source": "fmcsa-safer",
		"url":    baseURL,
	}
	if dot != "" {
		rec["dotNumber"] = dot
		bullets = append(bullets, "- **USDOT Number**: `"+dot+"`")
	}
	if legal != "" {
		rec["legalName"] = legal
	}
	for _, tk := range targetKeys {
		if tk == "USDOT Number" || tk == "Legal Name" {
			continue
		}
		if v := fields[tk]; v != "" {
			bullets = append(bullets, "- **"+tk+"**: "+v)
			switch tk {
			case "DBA Name":
				rec["dbaName"] = v
			case "Entity Type":
				rec["entityType"] = v
			case "USDOT Status":
				rec["usdotStatus"] = v
			case "Operating Authority Status":
				rec["operatingAuthorityStatus"] = v
			case "Physical Address":
				rec["physicalAddress"] = v
			case "Phone":
				rec["phone"] = v
			case "Power Units":
				rec["powerUnits"] = v
			case "Drivers":
				rec["drivers"] = v
			case "Out of Service Date":
				if norm := wave2cHTNormalizeDate(v); norm != "" {
					rec["outOfServiceDate"] = norm
				}
			}
		}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cHTIntPtr(1),
		Returned:    wave2cHTIntPtr(1),
		Truncated:   wave2cHTBoolPtr(false),
	}
}

// ── #120 Auto Dealer Inventory (Dealer.com / Dealer Inspire / DealerOn JSON-LD + DOM) ────────────

type wave2cHTDealerVehicle struct {
	Title    string
	VIN      string
	Stock    string
	Year     int
	Make     string
	Model    string
	Price    float64
	Currency string
	Mileage  int
	Color    string
	Avail    string
	URL      string
	Dealer   string
}

func wave2cHTExtractAutoDealerHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	var vehicles []wave2cHTDealerVehicle
	seenKey := make(map[string]bool)
	dealerName := ""

	addVehicle := func(v wave2cHTDealerVehicle) {
		if len(vehicles) >= wave2cHTMaxRecords {
			return
		}
		v.Title = SanitizeSchemaPlainField(v.Title, 200)
		v.VIN = wave2cHTValidateVIN(v.VIN)
		v.Stock = SanitizeSchemaPlainField(v.Stock, 64)
		v.Make = SanitizeSchemaPlainField(v.Make, 80)
		v.Model = SanitizeSchemaPlainField(v.Model, 100)
		v.Color = SanitizeSchemaPlainField(v.Color, 64)
		v.URL = SanitizeSchemaHTTPSURL(v.URL, baseURL)
		if v.Title == "" && (v.Make == "" || v.Model == "") {
			return
		}
		if v.Title == "" {
			if v.Year > 0 {
				v.Title = fmt.Sprintf("%d %s %s", v.Year, v.Make, v.Model)
			} else {
				v.Title = v.Make + " " + v.Model
			}
		}
		if v.Year == 0 {
			if m := wave2cHTRxYearPrefix.FindStringSubmatch(v.Title); len(m) == 2 {
				if yr, ok := wave2cHTValidateYear(m[1]); ok {
					v.Year = yr
				}
			}
		}
		dedupe := wave2cHTFirstNonEmpty(v.VIN, v.URL, v.Title+"|"+v.Stock)
		if seenKey[dedupe] {
			return
		}
		seenKey[dedupe] = true
		vehicles = append(vehicles, v)
	}

	parseVehicleMap := func(m map[string]any) {
		if m == nil {
			return
		}
		var v wave2cHTDealerVehicle
		v.Title = wave2cHTFirstNonEmpty(wave2cHTPlain(m["name"], 200), wave2cHTPlain(m["headline"], 200))
		v.VIN = jsonScalarToString(m["vehicleIdentificationNumber"])
		if v.VIN == "" {
			v.VIN = jsonScalarToString(m["vin"])
		}
		v.Stock = wave2cHTFirstNonEmpty(wave2cHTPlain(m["sku"], 64), wave2cHTPlain(m["stockNumber"], 64))
		if yr, okY := wave2cHTValidateYear(wave2cHTFirstNonEmpty(jsonScalarToString(m["vehicleModelDate"]), jsonScalarToString(m["modelDate"]), jsonScalarToString(m["year"]))); okY {
			v.Year = yr
		}
		switch br := m["brand"].(type) {
		case map[string]any:
			v.Make = wave2cHTPlain(br["name"], 80)
		case string:
			v.Make = wave2cHTPlain(br, 80)
		}
		if v.Make == "" {
			v.Make = wave2cHTPlain(m["make"], 80)
		}
		switch md := m["model"].(type) {
		case map[string]any:
			v.Model = wave2cHTPlain(md["name"], 100)
		case string:
			v.Model = wave2cHTPlain(md, 100)
		}
		v.Color = wave2cHTFirstNonEmpty(wave2cHTPlain(m["color"], 64), wave2cHTPlain(m["exteriorColor"], 64))
		v.URL = jsonScalarToString(m["url"])
		if odo, okO := m["mileageFromOdometer"].(map[string]any); okO {
			if f, okF := wave2cHTParseFloat(odo["value"]); okF && f >= 0 && f < 2_000_000 {
				v.Mileage = int(math.Round(f))
			}
		} else if f, okF := wave2cHTParseFloat(m["mileage"]); okF && f >= 0 && f < 2_000_000 {
			v.Mileage = int(math.Round(f))
		}
		if off, okOff := m["offers"].(map[string]any); okOff {
			if p, okP := wave2cHTParseFloat(off["price"]); okP && p > 0 && p < 10_000_000 {
				v.Price = p
				v.Currency = wave2cHTFirstNonEmpty(wave2cHTPlain(off["priceCurrency"], 8), "USD")
			}
			v.Avail = wave2cHTPlain(off["availability"], 64)
			if seller, okS := off["seller"].(map[string]any); okS && dealerName == "" {
				dealerName = wave2cHTPlain(seller["name"], 160)
			}
		} else if p, okP := wave2cHTParseFloat(m["price"]); okP && p > 0 && p < 10_000_000 {
			v.Price = p
			v.Currency = "USD"
		}
		if v.VIN != "" || v.Price > 0 || (v.Make != "" && v.Model != "") {
			addVehicle(v)
		}
	}

	hasCarOrVehicleType := func(m map[string]any) bool {
		tVal := m["@type"]
		checkStr := func(s string) bool {
			ls := strings.ToLower(strings.TrimSpace(s))
			return ls == "car" || ls == "vehicle" || ls == "motorizedbicycle" || ls == "product"
		}
		switch tv := tVal.(type) {
		case string:
			return checkStr(tv)
		case []any:
			for _, el := range tv {
				if s, okS := el.(string); okS && checkStr(s) {
					return true
				}
			}
		}
		return false
	}

	// 1. JSON-LD extraction (CollectionPage -> about.offers.itemOffered[], ItemList -> itemListElement[], or direct Car/Vehicle)
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 32) {
		if hasCarOrVehicleType(ld) {
			parseVehicleMap(ld)
			continue
		}
		if dt, _ := ld["@type"].(string); strings.EqualFold(dt, "AutoDealer") && dealerName == "" {
			dealerName = wave2cHTPlain(ld["name"], 160)
		}
		if about, okA := ld["about"].(map[string]any); okA {
			if dealerName == "" {
				dealerName = wave2cHTPlain(about["name"], 160)
			}
			if off, okO := about["offers"].(map[string]any); okO {
				if items, okI := off["itemOffered"].([]any); okI {
					for _, it := range items {
						if im, okIM := it.(map[string]any); okIM {
							parseVehicleMap(im)
						}
					}
				}
			}
		}
		if ile, okIL := ld["itemListElement"].([]any); okIL {
			for _, el := range ile {
				if em, okEM := el.(map[string]any); okEM {
					if itemMap, okIt := em["item"].(map[string]any); okIt {
						parseVehicleMap(itemMap)
					} else {
						parseVehicleMap(em)
					}
				}
			}
		}
	}

	// 2. Dealer.com / Dealer Inspire / DealerOn DOM card fallback when JSON-LD yielded < 1 item
	var doc *HTMLDoc
	if len(vehicles) == 0 {
		doc = ParseHTMLDoc(rawHTML, wave2cHTMaxHTMLBytes)
		for _, card := range doc.Select(".vehicle-card, .srp-vehicle-item, .inventory-listing, [data-vin]", 40) {
			if len(vehicles) >= wave2cHTMaxRecords {
				break
			}
			vin := wave2cHTFirstNonEmpty(card.AttrOrEmpty("data-vin"), card.AttrOrEmpty("data-vehicle-vin"))
			vTitle := SanitizeSchemaPlainField(card.Text(".vehicle-card-title, .vehicle-title, h2, h3"), 200)
			vMake := card.AttrOrEmpty("data-make")
			vModel := card.AttrOrEmpty("data-model")
			yr, _ := wave2cHTValidateYear(card.AttrOrEmpty("data-year"))
			price, _ := wave2cHTParseFloat(wave2cHTFirstNonEmpty(card.AttrOrEmpty("data-price"), card.Text(".vehicle-price, .price-value, .primary-price")))
			vURL := card.AttrOf("a", "href")
			if vin != "" || price > 0 || (vMake != "" && vModel != "") {
				addVehicle(wave2cHTDealerVehicle{
					Title:    vTitle,
					VIN:      vin,
					Year:     yr,
					Make:     vMake,
					Model:    vModel,
					Price:    price,
					Currency: "USD",
					URL:      vURL,
				})
			}
		}
	}

	if len(vehicles) == 0 {
		return nil
	}

	pageTitle := extractTitleLinearQuick(rawHTML)
	if pageTitle == "" || waveCommonIsNegativeTitle(pageTitle, &wave2cHTNegShellOpts.Title) {
		if doc == nil {
			doc = ParseHTMLDoc(rawHTML, wave2cHTMaxHTMLBytes)
		}
		pageTitle = SanitizeSchemaPlainField(doc.Text("title"), 200)
		if pageTitle == "" || waveCommonIsNegativeTitle(pageTitle, &wave2cHTNegShellOpts.Title) {
			pageTitle = SanitizeSchemaPlainField(doc.Text("h1"), 200)
		}
	}
	if pageTitle == "" || waveCommonIsNegativeTitle(pageTitle, &wave2cHTNegShellOpts.Title) {
		pageTitle = wave2cHTFirstNonEmpty(dealerName, vehicles[0].Title)
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)
	for _, v := range vehicles {
		rec := map[string]any{
			"source": "auto-dealer-inventory",
			"title":  v.Title,
		}
		if v.VIN != "" {
			rec["vin"] = v.VIN
		}
		if v.Stock != "" {
			rec["stockNumber"] = v.Stock
		}
		if v.Year > 0 {
			rec["year"] = v.Year
		}
		if v.Make != "" {
			rec["make"] = v.Make
		}
		if v.Model != "" {
			rec["model"] = v.Model
		}
		if v.Price > 0 {
			rec["price"] = math.Round(v.Price*100) / 100
			rec["currency"] = wave2cHTFirstNonEmpty(v.Currency, "USD")
		}
		if v.Mileage > 0 {
			rec["mileage"] = v.Mileage
		}
		if v.Color != "" {
			rec["color"] = v.Color
		}
		if v.URL != "" {
			rec["url"] = v.URL
			if !seenLinks[v.URL] {
				seenLinks[v.URL] = true
				links = append(links, v.URL)
			}
		}
		recs = append(recs, rec)
		priceStr := "-"
		if v.Price > 0 {
			priceStr = fmt.Sprintf("$%.0f", v.Price)
		}
		rows = append(rows, []string{
			v.Title,
			wave2cHTFirstNonEmpty(v.VIN, v.Stock, "-"),
			priceStr,
			wave2cHTFirstNonEmpty(v.Color, "-"),
		})
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(pageTitle))
	if dealerName != "" {
		blocks = append(blocks, "- **Dealer**: "+dealerName)
	} else if wave2cHTRxDDCJsonAssign.MatchString(wave2cHTHead(rawHTML, 32768)) {
		blocks = append(blocks, "- **Platform**: Dealer.com Inventory")
	}
	if len(recs) == 1 {
		v0 := vehicles[0]
		var bullets []string
		if v0.Title != "" && !strings.EqualFold(v0.Title, pageTitle) {
			bullets = append(bullets, "- **Vehicle**: "+v0.Title)
		}
		if v0.VIN != "" {
			bullets = append(bullets, "- **VIN**: `"+v0.VIN+"`")
		}
		if v0.Stock != "" {
			bullets = append(bullets, "- **Stock #**: `"+v0.Stock+"`")
		}
		if v0.Price > 0 {
			bullets = append(bullets, fmt.Sprintf("- **Price**: $%.0f", v0.Price))
		}
		if v0.Mileage > 0 {
			bullets = append(bullets, fmt.Sprintf("- **Mileage**: %d mi", v0.Mileage))
		}
		if v0.Color != "" {
			bullets = append(bullets, "- **Color**: "+v0.Color)
		}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
	} else {
		blocks = append(blocks, "## Inventory\n\n"+formatDeclarativeGFMTable([]string{"Vehicle", "VIN / Stock", "Price", "Color"}, rows))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2cHTIntPtr(len(recs)),
		Returned:    wave2cHTIntPtr(len(recs)),
		Truncated:   wave2cHTBoolPtr(false),
	}
}

const (
	wave2cScienceMaxRecords   = 25
	wave2cScienceMaxHTMLBytes = 512 * 1024
)

var (
	wave2cScienceNegShellOpts = waveNegativeShellOpts{
		Title: waveNegativeTitleOpts{
			DisallowTrailingErrorSep: true,
			ExtraNotFoundWordTokens:  []string{"missing key", "invalid key", "invalid api key"},
			ExtraMaintSubstrings:     []string{"all query workers are busy"},
		},
		HardBodyMarkers:  []string{"the request could not be satisfied", "all query workers are busy", "invalid api key"},
		SPAShellMaxBytes: 8192,
		CustomCheck: func(_, rawHTML, probeLower, _, _ string, hasRealBody bool) bool {
			return len(rawHTML) < 8192 && !hasRealBody && strings.Contains(probeLower, `id="recapp"`) && !strings.Contains(probeLower, `id="rec-sr-content"`)
		},
	}
	wave2cScienceFinalizeOpts = waveFinalizeOpts{SanitizeScrapedMD: true, PublishedMeta: true}
	wave2cScienceRxLatLonPair = newLazyRegexp(`lat\s*:\s*(-?\d+(?:\.\d+)?)\s*,\s*long?\s*:\s*(-?\d+(?:\.\d+)?)`)
)

func frozenB41SciDefaultID(mode string) string {
	switch mode {
	case "weather_gov_html":
		return "weather-gov"
	case "noaa_ncei_html":
		return "noaa-ncei-cdo"
	case "noaa_tides_html":
		return "noaa-tides-currents"
	case "epa_echo_html":
		return "epa-envirofacts-echo"
	case "airnow_html":
		return "airnow"
	case "nps_html":
		return "nps"
	case "recreation_gov_html":
		return "recreation-gov-ridb"
	case "openstreetmap_html":
		return "openstreetmap"
	default:
		return ""
	}
}

func frozenB41SciRunHTMLResult(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2cScienceHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if waveCommonHasNegativeShell("", rawHTML, "", baseURL, &wave2cScienceNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = frozenB41SciDefaultID(mode)
	}
	switch mode {
	case "weather_gov_html":
		return wave2cScienceExtractWeatherGovHTML(rawHTML, baseURL, extractorID)
	case "recreation_gov_html":
		return wave2cScienceExtractRecreationGovHTML(rawHTML, baseURL, extractorID)
	default:
		return nil
	}
}

// ── Shared Helpers ────────────────────────────────────────────────────────────────────────────────

func wave2cScienceIntPtr(n int) *int {
	v := n
	return &v
}

func wave2cScienceBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2cSciencePlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2cScienceFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func wave2cScienceParseFloat(v any) (float64, bool) {
	if f, ok := jsonValueToFloat(v); ok {
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
		return 0, false
	}
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return 0, false
	}
	s = strings.ReplaceAll(s, ",", "")
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func wave2cScienceValidateCoords(latV, lonV any) (float64, float64, bool) {
	lat, okLat := wave2cScienceParseFloat(latV)
	lon, okLon := wave2cScienceParseFloat(lonV)
	if !okLat || !okLon {
		return 0, 0, false
	}
	if lat < -90 || lat > 90 || lon < -180 || lon > 180 {
		return 0, 0, false
	}
	return lat, lon, true
}

func wave2cScienceFormatCoord(v float64) string {
	return strconv.FormatFloat(v, 'f', 4, 64)
}

func wave2cScienceNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if _, ok := waveCommonMatchISODatePrefix(s, true); ok {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s
		}
		return ""
	}
	if mm, dd, yyyy, _, ok := waveCommonParseUSSlashDate(s, false); ok {
		mo, _ := strconv.Atoi(mm)
		dy, _ := strconv.Atoi(dd)
		yr, _ := strconv.Atoi(yyyy)
		if yr >= 1700 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
	}
	return ""
}

func wave2cScienceIsGenericError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	for _, k := range []string{"error", "errors", "error_message", "errorMessage", "errorCode", "WebServiceError"} {
		if v, exists := obj[k]; exists && v != nil {
			switch tv := v.(type) {
			case string:
				if strings.TrimSpace(tv) != "" {
					return true
				}
			case []any:
				if len(tv) > 0 {
					return true
				}
			case map[string]any:
				if len(tv) > 0 {
					return true
				}
			case bool:
				if tv {
					return true
				}
			}
		}
	}
	for _, k := range []string{"error_code", "statusCode", "code"} {
		if ec, ok := wave2cScienceParseFloat(obj[k]); ok && ec >= 400 {
			return true
		}
	}
	if st, ok := wave2cScienceParseFloat(obj["status"]); ok && st >= 400 {
		return true
	}
	return false
}

func wave2cScienceAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

// ── Group B HTML Fallback Extractors & Negative Guards ────────────────────────────────────────────

func wave2cScienceExtractWeatherGovHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cScienceMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("#current-conditions .panel-title"), 200)
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("h1"), 200)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 200)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 200)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2cScienceNegShellOpts.Title) {
		return nil
	}

	curCond := SanitizeSchemaPlainField(doc.Text(".myforecast-current"), 120)
	curTempF := SanitizeSchemaPlainField(doc.Text(".myforecast-current-lrg"), 48)
	curTempC := SanitizeSchemaPlainField(doc.Text(".myforecast-current-sm"), 48)
	var bullets []string
	if curCond != "" {
		bullets = append(bullets, "- **Current Conditions**: "+curCond)
	}
	if curTempF != "" {
		tempLine := curTempF
		if curTempC != "" {
			tempLine += " (" + curTempC + ")"
		}
		bullets = append(bullets, "- **Temperature**: "+tempLine)
	}

	var forecastRows [][]string
	for _, tomb := range doc.Select("#seven-day-forecast-list .tombstone-container", 14) {
		pName := SanitizeSchemaPlainField(tomb.Text(".period-name"), 64)
		shortDesc := SanitizeSchemaPlainField(tomb.Text(".short-desc"), 160)
		tempTxt := SanitizeSchemaPlainField(tomb.Text(".temp"), 48)
		if pName != "" || shortDesc != "" {
			forecastRows = append(forecastRows, []string{
				wave2cScienceFirstNonEmpty(pName, "-"),
				wave2cScienceFirstNonEmpty(tempTxt, "-"),
				wave2cScienceFirstNonEmpty(shortDesc, "-"),
			})
		}
	}

	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 800)
	var paras []string
	if len(bullets) == 0 && len(forecastRows) == 0 {
		for _, p := range doc.Select("main p, article p, p", 12) {
			if txt := SanitizeSchemaPlainField(p.Text(), 800); len(txt) >= 20 {
				paras = append(paras, txt)
			}
		}
	}
	tableMD, _ := waveCommonExtractTableBlock(doc, "table", wave2cScienceMaxRecords, false)
	if len(bullets) == 0 && len(forecastRows) == 0 && desc == "" && len(paras) == 0 && tableMD == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(forecastRows) > 0 {
		blocks = append(blocks, "## 7-Day Forecast\n\n"+formatDeclarativeGFMTable([]string{"Period", "Temp", "Forecast"}, forecastRows))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records: []map[string]any{{
			"source": "weather-gov",
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave2cScienceIntPtr(1),
		Returned:  wave2cScienceIntPtr(1),
		Truncated: wave2cScienceBoolPtr(false),
	}
}

func wave2cScienceExtractRecreationGovHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := asciiLowerExtractString(rawHTML)
	hasSSRContent := strings.Contains(lower, `id="rec-sr-content"`)
	hasJSONLD := strings.Contains(lower, "application/ld+json")
	if strings.Contains(lower, `id="recapp"`) && !hasSSRContent && !hasJSONLD {
		return nil
	}

	var ldName, ldDesc, ldPrice, ldRating string
	var ldLat, ldLon float64
	hasLDCoords := false
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 16) {
		if ldName == "" {
			ldName = wave2cScienceFirstNonEmpty(wave2cSciencePlain(ld["name"], 240), wave2cSciencePlain(ld["headline"], 240))
		}
		if ldDesc == "" {
			ldDesc = wave2cSciencePlain(ld["description"], 1200)
		}
		if ldPrice == "" {
			if offers, okO := ld["makesOffer"].(map[string]any); okO {
				if pr := wave2cSciencePlain(offers["price"], 32); pr != "" {
					cur := wave2cScienceFirstNonEmpty(wave2cSciencePlain(offers["priceCurrency"], 8), "USD")
					ldPrice = pr + " " + cur
				}
			}
		}
		if ldRating == "" {
			if ar, okAR := ld["aggregateRating"].(map[string]any); okAR {
				if rv := wave2cSciencePlain(ar["ratingValue"], 16); rv != "" {
					rc := wave2cSciencePlain(ar["ratingCount"], 16)
					if rc != "" {
						ldRating = fmt.Sprintf("%s (%s reviews)", rv, rc)
					} else {
						ldRating = rv
					}
				}
			}
		}
		if !hasLDCoords {
			if geo, okG := ld["geo"].(map[string]any); okG {
				ldLat, ldLon, hasLDCoords = wave2cScienceValidateCoords(geo["latitude"], geo["longitude"])
			}
		}
	}

	doc := ParseHTMLDoc(rawHTML, wave2cScienceMaxHTMLBytes)
	title := wave2cScienceFirstNonEmpty(
		ldName,
		SanitizeSchemaPlainField(doc.Text("#rec-sr-content h1"), 240),
		SanitizeSchemaPlainField(doc.Text("h1"), 240),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 240),
	)
	if title == "" || waveCommonIsNegativeTitle(title, &wave2cScienceNegShellOpts.Title) {
		return nil
	}
	desc := wave2cScienceFirstNonEmpty(
		ldDesc,
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 1000),
	)
	var bullets []string
	if ldPrice != "" {
		bullets = append(bullets, "- **Fee / Price**: "+ldPrice)
	}
	if ldRating != "" {
		bullets = append(bullets, "- **Rating**: "+ldRating)
	}
	if hasLDCoords {
		bullets = append(bullets, fmt.Sprintf("- **Coordinates**: %s, %s", wave2cScienceFormatCoord(ldLat), wave2cScienceFormatCoord(ldLon)))
	}
	var paras []string
	for _, p := range doc.Select("#rec-sr-content p, main p, p", 12) {
		if txt := SanitizeSchemaPlainField(p.Text(), 800); len(txt) >= 20 {
			paras = append(paras, txt)
		}
	}
	if desc == "" && len(bullets) == 0 && len(paras) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	rec := map[string]any{
		"source": "recreation-gov-ridb",
		"title":  title,
		"url":    baseURL,
	}
	if hasLDCoords {
		rec["lat"] = ldLat
		rec["lon"] = ldLon
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cScienceIntPtr(1),
		Returned:    wave2cScienceIntPtr(1),
		Truncated:   wave2cScienceBoolPtr(false),
	}
}

const (
	wave2dMaxRecords = 25
)

var (
	wave2dMediaTitleOpts = waveNegativeTitleOpts{
		DisallowTrailingErrorSep: true,
		ExtraGenericTitles:       []string{"sign in", "log in"},
	}
	wave2dMediaNegShellOpts = waveNegativeShellOpts{
		RequireAngleBracket: true,
		CheckH1Negative:     true,
		SPAShellMaxBytes:    -1,
		URL: waveNegativeURLOpts{
			DisableDefaultURLCheck: true,
		},
		Title: wave2dMediaTitleOpts,
		HardBodyMarkers: []string{
			"just a moment...",
			"we're unable to allow access",
			"sign in to your wistia account",
			"geo.captcha-delivery.com",
			"datadome",
			"px-captcha",
			"<title>access restricted</title>",
			"<h1>access restricted</h1>",
		},
		CustomCheck: func(_ string, rawHTML, probeLower, baseURL, title string, _ bool) bool {
			needSPABodyCheck := false
			if !strings.Contains(probeLower, "application/ld+json") && !strings.Contains(probeLower, "serialized-server-data") {
				if strings.Contains(probeLower, `id="root"`) ||
					strings.Contains(probeLower, `id="app"`) ||
					strings.Contains(probeLower, `id="__next"`) ||
					strings.Contains(probeLower, "enable javascript") ||
					waveCommonIsGenericTitle(title, &wave2dMediaTitleOpts) {
					needSPABodyCheck = true
				}
			}
			isErrPath := false
			if u, err := url.Parse(baseURL); err == nil {
				p := strings.ToLower(u.Path)
				if p == "/error" || p == "/404" || p == "/not-found" {
					isErrPath = true
				}
			}
			if !needSPABodyCheck && !isErrPath {
				return false
			}
			probe := rawHTML
			if len(probe) > 64*1024 {
				probe = probe[:64*1024]
			}
			doc := ParseHTMLDoc(probe, 64*1024)
			bodyText := strings.TrimSpace(doc.Text("body"))
			if needSPABodyCheck {
				if len(bodyText) < 20 && (strings.Contains(probeLower, `id="root"`) || strings.Contains(probeLower, `id="app"`) || strings.Contains(probeLower, `id="__next"`) || strings.Contains(probeLower, "enable javascript")) {
					return true
				}
				if len(bodyText) < 12 && waveCommonIsGenericTitle(title, &wave2dMediaTitleOpts) {
					return true
				}
			}
			if isErrPath && len(bodyText) < 400 {
				return true
			}
			return false
		},
	}
)

func frozenB41MediaVideoRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2dMediaVideoHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave2dMaxHTMLBytes {
		rawHTML = rawHTML[:wave2dMaxHTMLBytes]
	}
	if extractorID == "" {
		extractorID = frozenB41MVDefaultID(mode)
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")

	var out *DeclarativePostFetchResult
	switch mode {
	case "brightspot_html":
		out = wave2dRunBrightspotHTML(rawHTML, trimmedBase, host, extractorID)
	case "wp_vip_newspack_html":
		out = wave2dRunWPVipNewspackHTML(rawHTML, trimmedBase, host, extractorID)
	case "nyt_html":
		out = wave2dRunNYTHTML(rawHTML, trimmedBase, extractorID)
	case "npr_pbs_html":
		out = wave2dRunNprPbsHTML(rawHTML, trimmedBase, host, extractorID)
	case "medium_html":
		out = wave2dRunMediumHTML(rawHTML, trimmedBase, host, extractorID)
	case "newsletter_archives_html":
		out = wave2dRunNewsletterArchivesHTML(rawHTML, trimmedBase, host, extractorID)
	case "newswire_html":
		out = wave2dRunNewswireHTML(rawHTML, trimmedBase, extractorID)
	case "podcasts_apple_html":
		out = wave2dRunApplePodcastsHTML(rawHTML, trimmedBase, extractorID)
	case "vimeo_html":
		out = wave2dRunVideoHTML(rawHTML, trimmedBase, extractorID, "Vimeo Video")
	case "wistia_html":
		out = wave2dRunWistiaHTML(rawHTML, trimmedBase, extractorID)
	case "brightcove_html":
		out = wave2dRunBrightcoveHTML(rawHTML, trimmedBase, extractorID)
	case "jwplayer_html":
		out = wave2dRunVideoHTML(rawHTML, trimmedBase, extractorID, "JW Player Video")
	case "twitch_kick_html":
		out = wave2dRunTwitchKickHTML(rawHTML, trimmedBase, extractorID)
	case "rumble_odysee_html":
		out = wave2dRunRumbleOdyseeHTML(rawHTML, trimmedBase, extractorID)
	}
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	if waveCommonHasNegativeShell("", rawHTML, "", trimmedBase, &wave2dMediaNegShellOpts) {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

func frozenB41MVDefaultID(mode string) string {
	switch mode {
	case "brightspot_html":
		return "brightspot"
	case "wp_vip_newspack_html":
		return "wordpress-vip-newspack"
	case "nyt_html":
		return "nyt-api"
	case "npr_pbs_html":
		return "npr-pbs"
	case "medium_html":
		return "medium"
	case "newsletter_archives_html":
		return "newsletter-archives"
	case "newswire_html":
		return "newswire-pack"
	case "podcasts_apple_html":
		return "podcasts-apple-lookup"
	case "vimeo_html":
		return "vimeo"
	case "wistia_html":
		return "wistia"
	case "brightcove_html":
		return "brightcove"
	case "jwplayer_html":
		return "jwplayer"
	case "twitch_kick_html":
		return "twitch-kick"
	case "rumble_odysee_html":
		return "rumble-odysee"
	default:
		return ""
	}
}

// ── Shared Helpers ──────────────────────────────────────────────────────────────────────────────

func wave2dIntPtr(n int) *int {
	v := n
	return &v
}

func wave2dBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2dPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2dFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave2dValidHTTPS(raw string) string {
	s := strings.TrimSpace(raw)
	if isSafePublicHTTPSFeedURL(s) {
		return s
	}
	return ""
}

func wave2dNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if _, ok := waveCommonMatchISODatePrefix(s, false); ok {
		if _, err := time.Parse("2006-01-02", s[:10]); err != nil {
			return ""
		}
		return s
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, time.RFC1123, time.RFC1123Z, time.RFC822, time.RFC822Z} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func wave2dIndexASCIIFold(haystack, needleLower string) int {
	nl := len(needleLower)
	if nl == 0 {
		return 0
	}
	hl := len(haystack)
	if nl > hl {
		return -1
	}
	b0 := needleLower[0]
	u0 := b0
	if b0 >= 'a' && b0 <= 'z' {
		u0 = b0 - 32
	}
	limit := hl - nl
	for i := 0; i <= limit; i++ {
		c := haystack[i]
		if c != b0 && c != u0 {
			continue
		}
		match := true
		for j := 1; j < nl; j++ {
			hc := haystack[i+j]
			nc := needleLower[j]
			if hc != nc {
				if nc >= 'a' && nc <= 'z' && hc == nc-32 {
					continue
				}
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

func wave2dPrefixProbe(rawHTML string, maxBytes int) string {
	if maxBytes > 0 && len(rawHTML) > maxBytes {
		return rawHTML[:maxBytes]
	}
	return rawHTML
}

func wave2dHeadProbe(rawHTML string, maxBytes int) string {
	probe := wave2dPrefixProbe(rawHTML, maxBytes)
	if idx := wave2dIndexASCIIFold(probe, "</head>"); idx >= 0 {
		return probe[:idx+len("</head>")]
	}
	if len(probe) > 48*1024 {
		return probe[:48*1024]
	}
	return probe
}

func wave2dHasMediumMetaTag(head string) bool {
	pos := 0
	for {
		idx := wave2dIndexASCIIFold(head[pos:], "<meta")
		if idx < 0 {
			return false
		}
		start := pos + idx
		endRel := strings.IndexByte(head[start:], '>')
		if endRel < 0 {
			return false
		}
		tag := head[start : start+endRel+1]
		pos = start + endRel + 1

		hasContentMedium := wave2dContainsASCIIFold(tag, `content="medium"`) || wave2dContainsASCIIFold(tag, `content='medium'`)
		if hasContentMedium && (wave2dContainsASCIIFold(tag, "al:ios:app_name") ||
			wave2dContainsASCIIFold(tag, "al:android:app_name") ||
			wave2dContainsASCIIFold(tag, "twitter:app:name:iphone") ||
			wave2dContainsASCIIFold(tag, `name="generator"`) ||
			wave2dContainsASCIIFold(tag, `name='generator'`) ||
			wave2dContainsASCIIFold(tag, "og:site_name")) {
			return true
		}
		if wave2dContainsASCIIFold(tag, `content="medium://`) || wave2dContainsASCIIFold(tag, `content='medium://`) {
			return true
		}
	}
}

func wave2dExtractJSONStringAfterKey(raw, keyLower string) string {
	pos := 0
	for {
		idx := strings.Index(raw[pos:], keyLower)
		if idx < 0 {
			return ""
		}
		i := pos + idx + len(keyLower)
		for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t' || raw[i] == '\r' || raw[i] == '\n') {
			i++
		}
		if i < len(raw) && raw[i] == ':' {
			i++
			for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t' || raw[i] == '\r' || raw[i] == '\n') {
				i++
			}
			if i < len(raw) && raw[i] == '"' {
				qStart := i
				i++
				escaped := false
				for i < len(raw) {
					c := raw[i]
					if escaped {
						escaped = false
						i++
						continue
					}
					if c == '\\' {
						escaped = true
						i++
						continue
					}
					if c == '"' {
						var val string
						if err := json.Unmarshal([]byte(raw[qStart:i+1]), &val); err == nil && val != "" {
							return val
						}
						break
					}
					i++
				}
				return ""
			}
		}
		pos = pos + idx + len(keyLower)
	}
}

func wave2dHostMatchesAny(host string, targets ...string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	for _, t := range targets {
		if h == t || strings.HasSuffix(h, "."+t) {
			return true
		}
	}
	return false
}

// ── Shared HTML Extraction Helpers & 16 HTML Modes ──────────────────────────────────────────────

func wave2dExtractNewsArticleLD(rawHTML string) (title, desc, author, pubDate, body string, found bool) {
	objs := ExtractJSONLDObjects(rawHTML, 50)
	for _, ld := range objs {
		t := strings.ToLower(jsonScalarToString(ld["@type"]))
		if !strings.Contains(t, "article") && !strings.Contains(t, "blogposting") && !strings.Contains(t, "reportage") {
			continue
		}
		title = wave2dFirstNonEmpty(wave2dPlain(ld["headline"], 320), wave2dPlain(ld["name"], 320))
		if title == "" {
			continue
		}
		desc = wave2dPlain(ld["description"], 600)
		author = wave2dExtractAuthorLD(ld["author"])
		pubDate = wave2dNormalizeDate(wave2dFirstNonEmpty(wave2dPlain(ld["datePublished"], 48), wave2dPlain(ld["dateModified"], 48)))
		body = wave2dPlain(ld["articleBody"], 12000)
		return title, desc, author, pubDate, body, true
	}
	return "", "", "", "", "", false
}

func wave2dExtractVideoLD(rawHTML string) (title, desc, author, pubDate, dur, contentURL string, found bool) {
	objs := ExtractJSONLDObjects(rawHTML, 50)
	for _, ld := range objs {
		t := strings.ToLower(jsonScalarToString(ld["@type"]))
		if !strings.Contains(t, "videoobject") && !strings.Contains(t, "broadcastevent") {
			continue
		}
		title = wave2dFirstNonEmpty(wave2dPlain(ld["name"], 320), wave2dPlain(ld["headline"], 320))
		if title == "" {
			continue
		}
		desc = wave2dPlain(ld["description"], 1200)
		author = wave2dExtractAuthorLD(ld["author"])
		pubDate = wave2dNormalizeDate(wave2dFirstNonEmpty(wave2dPlain(ld["uploadDate"], 48), wave2dPlain(ld["datePublished"], 48)))
		dur = wave2dPlain(ld["duration"], 48)
		contentURL = wave2dValidHTTPS(wave2dFirstNonEmpty(wave2dPlain(ld["contentUrl"], 400), wave2dPlain(ld["embedUrl"], 400)))
		return title, desc, author, pubDate, dur, contentURL, true
	}
	return "", "", "", "", "", "", false
}

func wave2dExtractAuthorLD(v any) string {
	switch tv := v.(type) {
	case string:
		return SanitizeSchemaPlainField(tv, 160)
	case map[string]any:
		return wave2dPlain(tv["name"], 160)
	case []any:
		var names []string
		for _, el := range tv {
			if len(names) >= 5 {
				break
			}
			if s := wave2dExtractAuthorLD(el); s != "" {
				names = append(names, s)
			}
		}
		return strings.Join(names, ", ")
	}
	return ""
}

func wave2dBuildArticleHTMLResultWithDoc(rawHTML, baseURL, extractorID string, preDoc *HTMLDoc, bodySelectors ...string) *DeclarativePostFetchResult {
	ldTitle, ldDesc, ldAuthor, ldPub, ldBody, hasLD := wave2dExtractNewsArticleLD(rawHTML)

	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc != nil {
			return doc
		}
		if preDoc != nil {
			doc = preDoc
			return doc
		}
		doc = ParseHTMLDoc(rawHTML, wave2dMaxHTMLBytes)
		return doc
	}

	selText := ""
	if !(hasLD && ldTitle != "" && len(ldBody) >= 200) {
		d := ensureDoc()
		for _, sel := range bodySelectors {
			if t := SanitizeSchemaPlainField(d.Text(sel), 12000); len(t) > len(selText) {
				selText = t
				if len(selText) >= 120 && sel != "article" && sel != "main" && sel != "section" && sel != "body" {
					break
				}
			}
		}
		if selText == "" && ldBody == "" {
			var paras []string
			for _, pNode := range d.Select("p", 40) {
				if t := SanitizeSchemaPlainField(pNode.Text(), 1500); t != "" {
					paras = append(paras, t)
				}
			}
			if len(paras) > 0 {
				selText = strings.Join(paras, "\n\n")
				if len(selText) > 12000 {
					selText = sliceRunesMax(selText, 12000)
				}
			}
		}
	}

	var headDoc *HTMLDoc
	ensureHeadOrDoc := func() *HTMLDoc {
		if doc != nil {
			return doc
		}
		if preDoc != nil {
			return preDoc
		}
		if headDoc == nil {
			head := wave2dHeadProbe(rawHTML, 64*1024)
			headDoc = ParseHTMLDoc(head, 64*1024)
		}
		return headDoc
	}

	title := ldTitle
	if title == "" {
		d := ensureDoc()
		title = wave2dFirstNonEmpty(
			SanitizeSchemaPlainField(d.Text("h1"), 320),
			SanitizeSchemaPlainField(d.AttrOf(`meta[property="og:title"]`, "content"), 320),
			SanitizeSchemaPlainField(d.Text("title"), 320),
			ExtractSlugTitleFromURL(baseURL),
		)
	}
	if title == "" {
		return nil
	}
	if waveCommonIsNegativeTitle(title, &wave2dMediaTitleOpts) {
		return nil
	}
	author := ldAuthor
	if author == "" {
		author = SanitizeSchemaPlainField(ensureHeadOrDoc().AttrOf(`meta[name="author"]`, "content"), 160)
	}
	pubDate := ldPub
	if pubDate == "" {
		pubDate = wave2dNormalizeDate(ensureHeadOrDoc().AttrOf(`meta[property="article:published_time"]`, "content"))
	}
	desc := ldDesc
	if desc == "" {
		hd := ensureHeadOrDoc()
		desc = wave2dFirstNonEmpty(
			SanitizeSchemaPlainField(hd.AttrOf(`meta[property="og:description"]`, "content"), 500),
			SanitizeSchemaPlainField(hd.AttrOf(`meta[name="description"]`, "content"), 500),
		)
	}
	body := wave2dFirstNonEmpty(selText, ldBody, desc)
	if ldBody != "" && (len(ldBody) > len(selText) || strings.EqualFold(strings.TrimSpace(strings.TrimPrefix(selText, "# ")), title)) {
		body = ldBody
	}
	if !hasLD && strings.TrimSpace(body) == "" {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if author != "" {
		bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if body != "" {
		blocks = append(blocks, body)
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        author,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records: []map[string]any{
			{
				"source": extractorID,
				"title":  title,
				"url":    baseURL,
			},
		},
		Total:     wave2dIntPtr(1),
		Returned:  wave2dIntPtr(1),
		Truncated: wave2dBoolPtr(false),
	}
}

func wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID string, bodySelectors ...string) *DeclarativePostFetchResult {
	return wave2dBuildArticleHTMLResultWithDoc(rawHTML, baseURL, extractorID, nil, bodySelectors...)
}

func wave2dRunBrightspotHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	if !wave2dHostMatchesAny(host, "latimes.com", "news.byu.edu") {
		probe := wave2dPrefixProbe(rawHTML, 256*1024)
		if !containsAnyFoldASCIIExtract(probe,
			"brightspotcdn.",
			"brightspot.cached",
			"bspcontentuuid",
			"bsp-",
			"richtextarticlebody",
			"richtextstorybody",
			"page-headline",
		) {
			return nil
		}
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, ".RichTextArticleBody", ".RichTextStoryBody", "article", "main")
}

func wave2dRunWPVipNewspackHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	probe := wave2dPrefixProbe(rawHTML, 128*1024)
	// Never hijack WooCommerce storefronts (avoid matching Jetpack analytics identifiers like jetpack-woocommerce-stats).
	if wave2dContainsASCIIFold(probe, "woocommerce-page") ||
		wave2dContainsASCIIFold(probe, `class="woocommerce`) ||
		wave2dContainsASCIIFold(probe, "/wp-content/plugins/woocommerce/") ||
		wave2dContainsASCIIFold(probe, `content="woocommerce`) ||
		wave2dContainsASCIIFold(probe, "wc-block") ||
		wave2dContainsASCIIFold(probe, "/wp-json/wc/") {
		return nil
	}
	// Require explicit Newspack / WordPress VIP markers or claimed newsroom hosts so standard WordPress blogs stay on Tier 1B wordpress-rest.
	if !wave2dHostMatchesAny(host, "calmatters.org", "missionlocal.org", "berkeleyside.org") &&
		!wave2dContainsASCIIFold(probe, "newspack-") &&
		!wave2dContainsASCIIFold(probe, "newspack_") &&
		!wave2dContainsASCIIFold(probe, "wpcomvip") &&
		!wave2dContainsASCIIFold(probe, "automattic.com/vip") &&
		!wave2dContainsASCIIFold(probe, "wp-vip") {
		return nil
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, ".entry-content", ".newspack-post", "article", "main")
}

func wave2dRunNYTHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, `section[name="articleBody"]`, ".StoryBodyCompanionColumn", "article", "main")
}

func wave2dRunNprPbsHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	if strings.EqualFold(host, "text.npr.org") {
		return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, ".story-text", ".paragraphs-container", "main", "body")
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, ".storytext", ".body-text", "article", "main")
}

func wave2dRunMediumHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	if !wave2dHostMatchesAny(host, "medium.com") {
		// Inspect only <head> metadata and Medium runtime CDN signals; NEVER match outbound medium.com/ hyperlinks in body/footer.
		head := wave2dHeadProbe(rawHTML, 128*1024)
		if !wave2dHasMediumMetaTag(head) &&
			!wave2dContainsASCIIFold(head, "cdn-client.medium.com") &&
			!wave2dContainsASCIIFold(head, "glyph.medium.com") {
			return nil
		}
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, "article", "section", "main")
}

func wave2dRunNewsletterArchivesHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	isPlatform := wave2dHostMatchesAny(host, "ghost.org", "buttondown.com", "beehiiv.com", "ghost.io", "ck.page", "kit.com")
	if !isPlatform {
		probe := wave2dPrefixProbe(rawHTML, 128*1024)
		isPlatform = wave2dContainsASCIIFold(probe, "media.beehiiv.com") ||
			wave2dContainsASCIIFold(probe, "beehiivusercontent.com") ||
			wave2dContainsASCIIFold(probe, `name="generator" content="ghost`) ||
			wave2dContainsASCIIFold(probe, "storage.ghost.io") ||
			wave2dContainsASCIIFold(probe, "gh-content") ||
			wave2dContainsASCIIFold(probe, `name="generator" content="buttondown"`) ||
			wave2dContainsASCIIFold(probe, "static-assets.buttondown.com") ||
			wave2dContainsASCIIFold(probe, "convertkit.com") ||
			wave2dContainsASCIIFold(probe, "ck.page")
	}
	if !isPlatform {
		return nil
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, ".gh-content", ".post-content", ".newsletter-body", "article", "main")
}

func wave2dRunNewswireHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, ".release-body", ".bw-release-story", ".article-body", "article", "main")
}

func wave2dRunApplePodcastsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	var title, author, desc, feedURL, pubDate, genre string
	var recs []map[string]any
	var rows [][]string

	var showLD, ssd string
	scanScriptBlocksLinearSchemaGo(rawHTML, wave2dMaxHTMLBytes, func(attrStr, inner string) bool {
		if showLD == "" && wave2dContainsASCIIFold(attrStr, "schema:show") {
			showLD = strings.TrimSpace(inner)
		} else if ssd == "" && wave2dContainsASCIIFold(attrStr, "serialized-server-data") {
			ssd = strings.TrimSpace(inner)
		}
		return showLD == "" || ssd == ""
	})

	// 1. Parse <script id="schema:show" type="application/ld+json">
	if showLD != "" {
		if parsed, ok := decodeJSONWithNumbers([]byte(showLD)); ok {
			if m, okM := parsed.(map[string]any); okM {
				title = wave2dPlain(m["name"], 280)
				desc = wave2dPlain(m["description"], 1200)
				author = wave2dExtractAuthorLD(m["author"])
				if author == "" {
					author = wave2dExtractAuthorLD(m["publisher"])
				}
				genre = wave2dPlain(m["genre"], 80)
				if eps, okE := m["workExample"].([]any); okE {
					for _, el := range eps {
						if len(recs) >= wave2dMaxRecords {
							break
						}
						em, okEM := el.(map[string]any)
						if !okEM {
							continue
						}
						epTitle := wave2dPlain(em["name"], 220)
						if epTitle == "" {
							continue
						}
						epDate := wave2dNormalizeDate(wave2dPlain(em["datePublished"], 48))
						epURL := wave2dValidHTTPS(wave2dPlain(em["url"], 400))
						recs = append(recs, map[string]any{
							"source":      extractorID,
							"title":       epTitle,
							"publishedAt": epDate,
							"url":         epURL,
						})
						rows = append(rows, []string{epTitle, wave2dFirstNonEmpty(epDate, "-"), wave2dFirstNonEmpty(epURL, "-")})
					}
				}
			}
		}
	}

	// 2. Fast linear extraction on <script id="serialized-server-data"> before full JSON tree decode.
	if ssd != "" {
		if feedURL == "" {
			if fu := wave2dValidHTTPS(wave2dExtractJSONStringAfterKey(ssd, `"feedUrl"`)); fu != "" {
				feedURL = fu
			}
		}
		if title == "" {
			if t := SanitizeSchemaPlainField(wave2dExtractJSONStringAfterKey(ssd, `"title"`), 280); t != "" {
				title = t
			}
		}
		if author == "" {
			if a := SanitizeSchemaPlainField(wave2dExtractJSONStringAfterKey(ssd, `"artistName"`), 160); a != "" {
				author = a
			}
		}
		if feedURL == "" && title == "" && len(ssd) <= 128*1024 {
			if parsed, ok := decodeJSONWithNumbers([]byte(ssd)); ok {
				var scan func(v any, depth int)
				scan = func(v any, depth int) {
					if depth > 10 {
						return
					}
					switch tv := v.(type) {
					case map[string]any:
						if feedURL == "" {
							if fu := wave2dValidHTTPS(wave2dPlain(tv["feedUrl"], 400)); fu != "" {
								feedURL = fu
							}
						}
						if title == "" {
							if t := wave2dPlain(tv["title"], 280); t != "" {
								title = t
							}
						}
						if author == "" {
							if a := wave2dPlain(tv["artistName"], 160); a != "" {
								author = a
							}
						}
						for _, child := range tv {
							scan(child, depth+1)
						}
					case []any:
						for i, child := range tv {
							if i >= 20 {
								break
							}
							scan(child, depth+1)
						}
					}
				}
				scan(parsed, 0)
			}
		}
	}

	if title == "" {
		for _, ld := range ExtractJSONLDObjects(rawHTML, 25) {
			t := strings.ToLower(jsonScalarToString(ld["@type"]))
			if strings.Contains(t, "podcast") || strings.Contains(t, "creativeworkseries") {
				title = wave2dPlain(ld["name"], 280)
				if desc == "" {
					desc = wave2dPlain(ld["description"], 1200)
				}
				if author == "" {
					author = wave2dExtractAuthorLD(ld["author"])
				}
				break
			}
		}
	}
	if title == "" {
		doc := ParseHTMLDoc(wave2dHeadProbe(rawHTML, 128*1024), 128*1024)
		title = SanitizeSchemaPlainField(wave2dFirstNonEmpty(
			doc.Text("h1"),
			doc.AttrOf(`meta[property="og:title"]`, "content"),
			doc.Text("title"),
		), 280)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2dMediaTitleOpts) {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if author != "" {
		bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(author))
	}
	if genre != "" {
		bullets = append(bullets, "- **Genre**: "+escapeDeclMarkdownBrackets(genre))
	}
	if feedURL != "" {
		bullets = append(bullets, "- **Feed URL**: "+feedURL)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Episodes\n\n"+formatDeclarativeGFMTable([]string{"Episode", "Published", "URL"}, rows))
	}
	if len(recs) == 0 {
		rec := map[string]any{"source": extractorID, "title": title, "url": baseURL}
		if feedURL != "" {
			rec["feedUrl"] = feedURL
		}
		recs = append(recs, rec)
	}
	var links []string
	if feedURL != "" {
		links = append(links, feedURL)
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		Author:        author,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2dIntPtr(len(recs)),
		Returned:      wave2dIntPtr(len(recs)),
		Truncated:     wave2dBoolPtr(false),
	}
}

func wave2dRunVideoHTML(rawHTML, baseURL, extractorID, fallbackPrefix string) *DeclarativePostFetchResult {
	return wave2dRunVideoHTMLWithDoc(rawHTML, baseURL, extractorID, fallbackPrefix, nil)
}

func wave2dRunVideoHTMLWithDoc(rawHTML, baseURL, extractorID, fallbackPrefix string, preDoc *HTMLDoc) *DeclarativePostFetchResult {
	title, desc, author, pubDate, dur, contentURL, hasLD := wave2dExtractVideoLD(rawHTML)
	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc != nil {
			return doc
		}
		if preDoc != nil {
			doc = preDoc
			return doc
		}
		doc = ParseHTMLDoc(rawHTML, wave2dMaxHTMLBytes)
		return doc
	}
	if title == "" {
		d := ensureDoc()
		title = SanitizeSchemaPlainField(wave2dFirstNonEmpty(
			d.AttrOf(`meta[property="og:title"]`, "content"),
			d.Text("h1"),
			d.Text("title"),
			ExtractSlugTitleFromURL(baseURL),
		), 280)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2dMediaTitleOpts) {
		return nil
	}
	if desc == "" {
		var metaDoc *HTMLDoc
		if doc != nil {
			metaDoc = doc
		} else if preDoc != nil {
			metaDoc = preDoc
		} else {
			head := wave2dHeadProbe(rawHTML, 64*1024)
			metaDoc = ParseHTMLDoc(head, 64*1024)
		}
		desc = SanitizeSchemaPlainField(wave2dFirstNonEmpty(
			metaDoc.AttrOf(`meta[property="og:description"]`, "content"),
			metaDoc.AttrOf(`meta[name="description"]`, "content"),
		), 600)
	}
	bodyFallback := ""
	if !hasLD && desc == "" {
		d := ensureDoc()
		bodyFallback = SanitizeSchemaPlainField(wave2dFirstNonEmpty(d.Text("article"), d.Text("main")), 4000)
	}
	if !hasLD && desc == "" && bodyFallback == "" {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if author != "" {
		bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
	}
	if dur != "" {
		bullets = append(bullets, "- **Duration**: "+escapeDeclMarkdownBrackets(dur))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if contentURL != "" {
		bullets = append(bullets, "- **Media URL**: "+contentURL)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	} else if bodyFallback != "" {
		blocks = append(blocks, bodyFallback)
	}
	var links []string
	if contentURL != "" {
		links = append(links, contentURL)
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		Author:        author,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records: []map[string]any{
			{
				"source": extractorID,
				"title":  title,
				"url":    baseURL,
			},
		},
		Total:     wave2dIntPtr(1),
		Returned:  wave2dIntPtr(1),
		Truncated: wave2dBoolPtr(false),
	}
}

func wave2dRunWistiaHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if wave2dContainsASCIIFold(wave2dPrefixProbe(rawHTML, 64*1024), "sign in to your wistia account") {
		return nil
	}
	if res := wave2dRunVideoHTML(rawHTML, baseURL, extractorID, "Wistia Video"); res != nil {
		return res
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, "article", "main")
}

func wave2dRunBrightcoveHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dMaxHTMLBytes)
	accountID := SanitizeSchemaPlainField(doc.AttrOf("video-js", "data-account"), 32)
	videoID := SanitizeSchemaPlainField(doc.AttrOf("video-js", "data-video-id"), 64)
	if videoID == "" {
		if u, err := url.Parse(baseURL); err == nil {
			videoID = SanitizeSchemaPlainField(u.Query().Get("videoId"), 64)
		}
	}
	if res := wave2dRunVideoHTML(rawHTML, baseURL, extractorID, "Brightcove Video"); res != nil {
		var extras []string
		if videoID != "" && !strings.Contains(res.Markdown, videoID) {
			extras = append(extras, "- **Video ID**: `"+videoID+"`")
		}
		if accountID != "" && !strings.Contains(res.Markdown, accountID) {
			extras = append(extras, "- **Account ID**: `"+accountID+"`")
		}
		if len(extras) > 0 {
			res.Markdown = res.Markdown + "\n\n" + strings.Join(extras, "\n")
		}
		if len(res.Records) > 0 {
			if videoID != "" {
				res.Records[0]["videoId"] = videoID
			}
			if accountID != "" {
				res.Records[0]["accountId"] = accountID
			}
		}
		return res
	}
	title := SanitizeSchemaPlainField(wave2dFirstNonEmpty(
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		doc.Text("h1"),
		doc.Text("title"),
	), 240)
	if title == "" && videoID == "" {
		return nil
	}
	if title == "" {
		title = "Brightcove Player " + videoID
	}
	desc := SanitizeSchemaPlainField(wave2dFirstNonEmpty(
		doc.AttrOf(`meta[property="og:description"]`, "content"),
		doc.AttrOf(`meta[name="description"]`, "content"),
	), 500)
	var bullets []string
	if videoID != "" {
		bullets = append(bullets, "- **Video ID**: `"+videoID+"`")
	}
	if accountID != "" {
		bullets = append(bullets, "- **Account ID**: `"+accountID+"`")
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	rec := map[string]any{"source": extractorID, "title": title, "url": baseURL}
	if videoID != "" {
		rec["videoId"] = videoID
	}
	if accountID != "" {
		rec["accountId"] = accountID
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
		Total:       wave2dIntPtr(1),
		Returned:    wave2dIntPtr(1),
		Truncated:   wave2dBoolPtr(false),
	}
}

func wave2dRunTwitchKickHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if res := wave2dRunVideoHTML(rawHTML, baseURL, extractorID, "Twitch / Kick"); res != nil {
		return res
	}
	headDoc := ParseHTMLDoc(wave2dHeadProbe(rawHTML, 64*1024), 64*1024)
	title := SanitizeSchemaPlainField(wave2dFirstNonEmpty(
		headDoc.AttrOf(`meta[property="og:title"]`, "content"),
		headDoc.Text("title"),
	), 240)
	desc := SanitizeSchemaPlainField(wave2dFirstNonEmpty(
		headDoc.AttrOf(`meta[property="og:description"]`, "content"),
		headDoc.AttrOf(`meta[name="description"]`, "content"),
	), 600)
	if title == "" || desc == "" {
		doc := ParseHTMLDoc(rawHTML, wave2dMaxHTMLBytes)
		if title == "" {
			title = SanitizeSchemaPlainField(wave2dFirstNonEmpty(doc.Text("h1"), title), 240)
		}
		if title == "" || (desc == "" && len(strings.TrimSpace(doc.Text("main"))) < 20) {
			return nil
		}
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if desc != "" {
		blocks = append(blocks, desc)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{{"source": extractorID, "title": title, "url": baseURL}},
		Total:       wave2dIntPtr(1),
		Returned:    wave2dIntPtr(1),
		Truncated:   wave2dBoolPtr(false),
	}
}

func wave2dRunRumbleOdyseeHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if res := wave2dRunVideoHTML(rawHTML, baseURL, extractorID, "Rumble / Odysee"); res != nil {
		return res
	}
	return wave2dBuildArticleHTMLResult(rawHTML, baseURL, extractorID, "article", "main")
}

const (
	wave2dLocalMaxRecords = 25
)

var (
	wave2dLocalNegShellOpts = waveNegativeShellOpts{
		RequireAngleBracket: true,
		SPAShellMaxBytes:    4096,
		URL: waveNegativeURLOpts{
			RejectLoginPaths: true,
		},
		Title: waveNegativeTitleOpts{
			ExtraNotFoundWordTokens: []string{"missing key", "invalid key", "invalid api key"},
			ExtraGenericTitles: []string{
				"search", "sign in", "log in", "event details",
				"business profile", "property search", "parcel details",
			},
		},
		HardBodyMarkers: []string{
			"just a moment...", "<title>access restricted</title>",
			"<h1>access denied</h1>", "geo.captcha-delivery.com",
			"px-captcha", "x-amzn-waf-action", "awswaf",
		},
		CustomCheck: func(mode, rawHTML, probeLower, baseURL, _ string, _ bool) bool {
			if mode != "county_assessor_html" {
				return false
			}
			probe := rawHTML
			if len(probe) > 65536 {
				probe = probe[:65536]
			}
			if strings.Contains(probeLower, "divsmaint") && wave2dLocalHasVisibleMaintenanceDiv(probe) {
				return true
			}
			if indexFoldASCIIExtract(baseURL, "usesearch=no") >= 0 {
				if !strings.Contains(probeLower, "dataletdata") && !strings.Contains(probeLower, "maincontent_lbl") {
					return true
				}
			}
			return false
		},
	}
	wave2dLocalFinalizeOpts = waveFinalizeOpts{
		MaxRecords:        wave2dLocalMaxRecords,
		SanitizeScrapedMD: true,
	}
	wave2dLocalRxDivSMaintOpen = newLazyRegexp(`(?i)<div\b[^>]*\bid\s*=\s*['"]?divSMaint['"]?([^>]*)>`)
)

func frozenB41LocalRunHTMLEntry(mode, rawHTML, baseURL string) *DeclarativePostFetchResult {
	if !IsWave2dLocalHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	decodedParts := make([]string, len(rawParts))
	for i, rp := range rawParts {
		if dec, dErr := url.PathUnescape(rp); dErr == nil {
			decodedParts[i] = dec
		} else {
			decodedParts[i] = rp
		}
	}
	ctx := &htmlExtractContextDeclHTML{
		u:       u,
		baseURL: trimmedBase,
		host:    host,
		path:    u.Path,
		parts:   decodedParts,
		rawHTML: rawHTML,
	}
	return frozenB41LocalRunHTML(mode, ctx, frozenB41LocDefaultID(mode))
}

func frozenB41LocalRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2dLocalHTMLMode(mode) || ctx == nil || ctx.rawHTML == "" || strings.IndexByte(ctx.rawHTML, '<') < 0 || strings.IndexByte(ctx.rawHTML, '>') < 0 {
		return nil
	}
	rawHTML := ctx.rawHTML
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave2dLocalMaxHTMLBytes {
		rawHTML = rawHTML[:wave2dLocalMaxHTMLBytes]
	}
	var isVision, isIasWorld, isQPublic bool
	if mode == "county_assessor_html" {
		isVision, isIasWorld, isQPublic = wave2dLocalDetectCountyAssessorPlatform(rawHTML, ctx.baseURL)
		if !isVision && !isIasWorld && !isQPublic {
			return nil
		}
	}
	if waveCommonHasNegativeShell(mode, rawHTML, "", ctx.baseURL, &wave2dLocalNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = frozenB41LocDefaultID(mode)
	}

	var out *DeclarativePostFetchResult
	switch mode {
	case "ticketmaster_html":
		out = wave2dLocalRunEventHTML(rawHTML, ctx.baseURL, extractorID, "ticketmaster-discovery")
	case "county_assessor_html":
		out = wave2dLocalRunCountyAssessorHTMLWithPlatforms(rawHTML, ctx.baseURL, extractorID, isVision, isIasWorld, isQPublic)
	case "hud_fhfa_html":
		out = wave2dLocalRunHUDFHFAHTML(rawHTML, ctx.baseURL, extractorID)
	}
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return out
}

func frozenB41LocDefaultID(mode string) string {
	switch mode {
	case "ticketmaster_html":
		return "ticketmaster-discovery"
	case "county_assessor_html":
		return "county-assessor"
	case "hud_fhfa_html":
		return "hud-fhfa"
	default:
		return ""
	}
}

// ── Shared Sanitizers & Validators ────────────────────────────────────────────────────────────────

func wave2dLocalIntPtr(n int) *int {
	v := n
	return &v
}

func wave2dLocalBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2dLocalPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2dLocalFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave2dLocalMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

func wave2dLocalSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func wave2dLocalParseFloat(v any) (float64, bool) {
	if f, ok := jsonValueToFloat(v); ok {
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
		return 0, false
	}
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return 0, false
	}
	s = strings.ReplaceAll(s, ",", "")
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func wave2dLocalNormalizeCurrency(raw any, fallback string) string {
	s := strings.ToUpper(strings.TrimSpace(jsonScalarToString(raw)))
	if waveCommonIsCurrency3(s, false) {
		return s
	}
	return fallback
}

func wave2dLocalFormatPrice(raw any, defaultCurrency string) (string, string) {
	if f, ok := jsonValueToFloat(raw); ok {
		if f >= 0 && f <= 100_000_000 && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return strconv.FormatFloat(f, 'f', 2, 64), defaultCurrency
		}
		return "", ""
	}
	cleaned := strings.TrimSpace(jsonScalarToString(raw))
	if cleaned == "" || strings.HasPrefix(cleaned, "-") {
		return "", ""
	}
	cur := defaultCurrency
	upper := strings.ToUpper(cleaned)
	switch {
	case strings.Contains(upper, "USD") || strings.Contains(cleaned, "$"):
		cur = "USD"
	case strings.Contains(upper, "CAD"):
		cur = "CAD"
	case strings.Contains(upper, "EUR") || strings.Contains(cleaned, "€"):
		cur = "EUR"
	case strings.Contains(upper, "GBP") || strings.Contains(cleaned, "£"):
		cur = "GBP"
	case strings.Contains(upper, "AUD"):
		cur = "AUD"
	}
	rawNum := waveCommonExtractPriceNum(cleaned)
	if rawNum == "" {
		return "", ""
	}
	numStr := strings.ReplaceAll(rawNum, ",", "")
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || val < 0 || val > 100_000_000 || math.IsNaN(val) || math.IsInf(val, 0) {
		return "", ""
	}
	return strconv.FormatFloat(val, 'f', 2, 64), cur
}

func wave2dLocalNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if _, ok := waveCommonMatchISODatePrefix(s, true); ok {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s
		}
		return ""
	}
	if mm, dd, yyyy, _, ok := waveCommonParseUSSlashDate(s, false); ok {
		mo, _ := strconv.Atoi(mm)
		dy, _ := strconv.Atoi(dd)
		yr, _ := strconv.Atoi(yyyy)
		if yr >= 1900 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
		return ""
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, time.RFC1123, time.RFC1123Z, time.RFC822, time.RFC822Z} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func wave2dLocalHasVisibleMaintenanceDiv(probe string) bool {
	m := wave2dLocalRxDivSMaintOpen.FindStringSubmatch(probe)
	if len(m) == 0 {
		return false
	}
	attrsLower := asciiLowerExtractString(m[1])
	return !strings.Contains(attrsLower, "display:none") && !strings.Contains(attrsLower, "display: none")
}

func wave2dLocalAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave2dLocalHTMLToPlain(frag string, maxLen int) string {
	clean := strings.TrimSpace(frag)
	if clean == "" {
		return ""
	}
	if strings.IndexByte(clean, '<') < 0 {
		return SanitizeSchemaPlainField(stdhtml.UnescapeString(clean), maxLen)
	}
	ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+clean+"</body></html>", FullExtractOptions{
		OnlyMainContent: false,
		IncludeImages:   false,
		IsFragment:      true,
	})
	txt := strings.TrimSpace(ext.Markdown)
	if txt == "" {
		txt = SanitizeSchemaPlainField(stdhtml.UnescapeString(stripTagsInlineLinear(clean)), maxLen)
	}
	if maxLen > 0 && len(txt) > maxLen {
		txt = sliceRunesMax(txt, maxLen)
	}
	return txt
}

func wave2dLocalFallbackTitle(rawTitle, rawURL string) string {
	t := SanitizeSchemaPlainField(rawTitle, 220)
	if t != "" && !waveCommonIsNegativeTitle(t, &wave2dLocalNegShellOpts.Title) && !waveCommonIsGenericTitle(t, &wave2dLocalNegShellOpts.Title) {
		return t
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	parts := splitNonEmptyEscapedSegments(u.EscapedPath())
	for i := len(parts) - 1; i >= 0; i-- {
		seg, decErr := url.PathUnescape(parts[i])
		if decErr != nil {
			seg = parts[i]
		}
		seg = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(seg, "-", " "), "_", " "))
		if seg != "" && !waveCommonIsGenericTitle(seg, &wave2dLocalNegShellOpts.Title) {
			return SanitizeSchemaPlainField(seg, 160)
		}
	}
	return SanitizeSchemaPlainField(u.Hostname(), 120)
}

// ── #186 / #187 / #188 Event JSON-LD & __NEXT_DATA__ HTML Extractors ─────────────────────────────

func wave2dLocalIsSchemaEventType(t string) bool {
	low := strings.ToLower(strings.TrimSpace(stripSchemaOrgURLPrefixSchemaGo(t)))
	if low == "" {
		return false
	}
	return low == "event" || strings.HasSuffix(low, "event") || low == "festival" || low == "courseinstance"
}

type wave2dLocalEventNorm struct {
	Name        string
	EventType   string
	Description string
	StartDate   string
	EndDate     string
	Venue       string
	Address     string
	Organizer   string
	Price       string
	Currency    string
	Status      string
	URL         string
}

func wave2dLocalExtractEventFromJSONLD(rawHTML, baseURL string) *wave2dLocalEventNorm {
	objs := ExtractJSONLDObjects(rawHTML, 20)
	for _, obj := range objs {
		types := normalizeSchemaTypesSchemaGo(obj["@type"])
		matchedType := ""
		for _, t := range types {
			if wave2dLocalIsSchemaEventType(t) {
				matchedType = stripSchemaOrgURLPrefixSchemaGo(t)
				break
			}
		}
		if matchedType == "" {
			continue
		}
		name := SanitizeSchemaPlainField(obj["name"], 240)
		if name == "" || waveCommonIsNegativeTitle(name, &wave2dLocalNegShellOpts.Title) {
			continue
		}
		ev := &wave2dLocalEventNorm{
			Name:        name,
			EventType:   matchedType,
			Description: wave2dLocalHTMLToPlain(jsonScalarToString(obj["description"]), 1500),
			StartDate:   wave2dLocalNormalizeDate(jsonScalarToString(obj["startDate"])),
			EndDate:     wave2dLocalNormalizeDate(jsonScalarToString(obj["endDate"])),
			Status:      stripSchemaOrgURLPrefixSchemaGo(SanitizeSchemaPlainField(obj["eventStatus"], 80)),
			URL:         SanitizeSchemaHTTPSURL(jsonScalarToString(obj["url"]), baseURL),
		}
		if loc := wave2dLocalMap(obj["location"]); loc != nil {
			ev.Venue = SanitizeSchemaPlainField(loc["name"], 160)
			ev.Address = formatPostalAddressSchemaGo(loc["address"])
			if ev.Venue == "" {
				ev.Venue = ev.Address
			}
		} else if locArr := wave2dLocalSlice(obj["location"]); len(locArr) > 0 {
			if lm := wave2dLocalMap(locArr[0]); lm != nil {
				ev.Venue = SanitizeSchemaPlainField(lm["name"], 160)
				ev.Address = formatPostalAddressSchemaGo(lm["address"])
			}
		}
		if org := wave2dLocalMap(obj["organizer"]); org != nil {
			ev.Organizer = SanitizeSchemaPlainField(org["name"], 160)
		} else if orgStr := SanitizeSchemaPlainField(obj["organizer"], 160); orgStr != "" {
			ev.Organizer = orgStr
		}
		var offerMap map[string]any
		if om := wave2dLocalMap(obj["offers"]); om != nil {
			offerMap = om
		} else if oArr := wave2dLocalSlice(obj["offers"]); len(oArr) > 0 {
			offerMap = wave2dLocalMap(oArr[0])
		}
		if offerMap != nil {
			cur := wave2dLocalNormalizeCurrency(offerMap["priceCurrency"], "USD")
			if p, c := wave2dLocalFormatPrice(firstNonNilSchemaGo(offerMap["price"], offerMap["lowPrice"]), cur); p != "" {
				ev.Price = p
				ev.Currency = c
			}
		}
		return ev
	}
	return nil
}

func wave2dLocalExtractEventFromNextData(rawHTML, baseURL string) *wave2dLocalEventNorm {
	root := waveCommonExtractNextDataObj(rawHTML)
	if root == nil {
		return nil
	}
	props := wave2dLocalMap(root["props"])
	pp := wave2dLocalMap(props["pageProps"])
	if pp == nil {
		return nil
	}

	// Meetup: pageProps.event
	if evObj := wave2dLocalMap(pp["event"]); evObj != nil {
		name := wave2dLocalFirstNonEmpty(wave2dLocalPlain(evObj["title"], 240), wave2dLocalPlain(evObj["name"], 240))
		if name != "" && !waveCommonIsNegativeTitle(name, &wave2dLocalNegShellOpts.Title) {
			ev := &wave2dLocalEventNorm{
				Name:        name,
				EventType:   "Event",
				Description: wave2dLocalHTMLToPlain(jsonScalarToString(evObj["description"]), 1500),
				StartDate:   wave2dLocalNormalizeDate(wave2dLocalFirstNonEmpty(jsonScalarToString(evObj["dateTime"]), jsonScalarToString(evObj["startDate"]))),
				EndDate:     wave2dLocalNormalizeDate(wave2dLocalFirstNonEmpty(jsonScalarToString(evObj["endTime"]), jsonScalarToString(evObj["endDate"]))),
				Status:      wave2dLocalPlain(evObj["status"], 40),
				URL:         SanitizeSchemaHTTPSURL(jsonScalarToString(evObj["eventUrl"]), baseURL),
			}
			if venue := wave2dLocalMap(evObj["venue"]); venue != nil {
				ev.Venue = wave2dLocalPlain(venue["name"], 160)
				ev.Address = strings.Trim(strings.Join([]string{
					wave2dLocalPlain(venue["address"], 120),
					wave2dLocalPlain(venue["city"], 60),
					wave2dLocalPlain(venue["state"], 30),
				}, ", "), ", ")
			}
			if grp := wave2dLocalMap(evObj["group"]); grp != nil {
				ev.Organizer = wave2dLocalPlain(grp["name"], 160)
			}
			return ev
		}
	}

	// Luma: pageProps.initialData.data.event (or initialData.data)
	if initData := wave2dLocalMap(pp["initialData"]); initData != nil {
		dataObj := wave2dLocalMap(initData["data"])
		evObj := wave2dLocalMap(dataObj["event"])
		if evObj == nil {
			evObj = dataObj
		}
		if evObj != nil {
			name := wave2dLocalPlain(evObj["name"], 240)
			if name != "" && !waveCommonIsNegativeTitle(name, &wave2dLocalNegShellOpts.Title) {
				ev := &wave2dLocalEventNorm{
					Name:        name,
					EventType:   "Event",
					Description: wave2dLocalHTMLToPlain(jsonScalarToString(evObj["description"]), 1500),
					StartDate:   wave2dLocalNormalizeDate(jsonScalarToString(evObj["start_at"])),
					EndDate:     wave2dLocalNormalizeDate(jsonScalarToString(evObj["end_at"])),
					URL:         SanitizeSchemaHTTPSURL(jsonScalarToString(evObj["url"]), baseURL),
				}
				if geo := wave2dLocalMap(evObj["geo_address_info"]); geo != nil {
					ev.Venue = wave2dLocalFirstNonEmpty(wave2dLocalPlain(geo["place_name"], 160), wave2dLocalPlain(geo["full_address"], 180))
					ev.Address = wave2dLocalPlain(geo["full_address"], 200)
				}
				if cal := wave2dLocalMap(dataObj["calendar"]); cal != nil {
					ev.Organizer = wave2dLocalPlain(cal["name"], 160)
				}
				return ev
			}
		}
	}

	// Eventbrite / generic Next.js event pageProps
	if evObj := wave2dLocalMap(pp["eventData"]); evObj != nil {
		name := wave2dLocalFirstNonEmpty(wave2dLocalPlain(evObj["name"], 240), wave2dLocalPlain(evObj["title"], 240))
		if name != "" && !waveCommonIsNegativeTitle(name, &wave2dLocalNegShellOpts.Title) {
			return &wave2dLocalEventNorm{
				Name:        name,
				EventType:   "Event",
				Description: wave2dLocalHTMLToPlain(jsonScalarToString(evObj["description"]), 1500),
				StartDate:   wave2dLocalNormalizeDate(jsonScalarToString(evObj["startDate"])),
				EndDate:     wave2dLocalNormalizeDate(jsonScalarToString(evObj["endDate"])),
				URL:         SanitizeSchemaHTTPSURL(jsonScalarToString(evObj["url"]), baseURL),
			}
		}
	}
	return nil
}

func wave2dLocalBuildEventResult(ev *wave2dLocalEventNorm, baseURL, extractorID string) *DeclarativePostFetchResult {
	if ev == nil || strings.TrimSpace(ev.Name) == "" {
		return nil
	}
	rec := map[string]any{
		"source": extractorID,
		"name":   ev.Name,
	}
	if ev.EventType != "" {
		rec["eventType"] = ev.EventType
	}
	if ev.StartDate != "" {
		rec["startDate"] = ev.StartDate
	}
	if ev.EndDate != "" {
		rec["endDate"] = ev.EndDate
	}
	if ev.Venue != "" {
		rec["venue"] = ev.Venue
	}
	if ev.Address != "" {
		rec["address"] = ev.Address
	}
	if ev.Organizer != "" {
		rec["organizer"] = ev.Organizer
	}
	if ev.Price != "" {
		rec["price"] = ev.Price
		rec["currency"] = ev.Currency
	}
	if ev.Status != "" {
		rec["status"] = ev.Status
	}
	evURL := wave2dLocalFirstNonEmpty(ev.URL, baseURL)
	if evURL != "" {
		rec["url"] = evURL
	}

	var bullets []string
	if ev.EventType != "" {
		bullets = append(bullets, "- **Type**: "+ev.EventType)
	}
	if ev.StartDate != "" {
		bullets = append(bullets, "- **Start**: "+ev.StartDate)
	}
	if ev.EndDate != "" {
		bullets = append(bullets, "- **End**: "+ev.EndDate)
	}
	if ev.Venue != "" {
		bullets = append(bullets, "- **Venue**: "+ev.Venue)
	}
	if ev.Address != "" && ev.Address != ev.Venue {
		bullets = append(bullets, "- **Address**: "+ev.Address)
	}
	if ev.Organizer != "" {
		bullets = append(bullets, "- **Organizer**: "+ev.Organizer)
	}
	if ev.Price != "" {
		bullets = append(bullets, "- **Price**: "+ev.Price+" "+ev.Currency)
	}
	if ev.Status != "" {
		bullets = append(bullets, "- **Status**: "+ev.Status)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(ev.Name)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if ev.Description != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(ev.Description))
	}
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, evURL, baseURL)
	wave2dLocalAddLink(&links, seen, baseURL, "")
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         ev.Name,
		Description:   sliceRunesMax(ev.Description, 280),
		Author:        ev.Organizer,
		PublishedTime: ev.StartDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2dLocalIntPtr(1),
		Returned:      wave2dLocalIntPtr(1),
		Truncated:     wave2dLocalBoolPtr(false),
	}
}

func wave2dLocalRunEventHTML(rawHTML, baseURL, extractorID, defaultID string) *DeclarativePostFetchResult {
	if extractorID == "" {
		extractorID = defaultID
	}
	if ev := wave2dLocalExtractEventFromJSONLD(rawHTML, baseURL); ev != nil {
		return wave2dLocalBuildEventResult(ev, baseURL, extractorID)
	}
	if ev := wave2dLocalExtractEventFromNextData(rawHTML, baseURL); ev != nil {
		return wave2dLocalBuildEventResult(ev, baseURL, extractorID)
	}
	return nil
}

// ── #191 County Assessor HTML Extractor (Vision, Tyler iasWorld, qPublic/Beacon) ─────────────────

func wave2dLocalMapAssessorKV(kv map[string]string, k, v string) {
	ck := strings.TrimSpace(strings.TrimSuffix(strings.ToLower(k), ":"))
	cv := SanitizeSchemaPlainField(v, 220)
	if ck == "" || cv == "" || cv == "-" || strings.EqualFold(cv, "n/a") {
		return
	}
	if _, exists := kv[ck]; !exists {
		kv[ck] = cv
	}
}

func wave2dLocalDetectCountyAssessorPlatform(rawHTML, baseURL string) (isVision, isIasWorld, isQPublic bool) {
	probe := rawHTML
	if len(probe) > 256*1024 {
		probe = probe[:256*1024]
	}
	isVision = indexFoldASCIIExtract(probe, "maincontent_lbl") >= 0 || indexFoldASCIIExtract(probe, "vgsi") >= 0
	isIasWorld = indexFoldASCIIExtract(probe, "iasworld") >= 0 || indexFoldASCIIExtract(probe, "dataletheader") >= 0 || indexFoldASCIIExtract(probe, "dataletdata") >= 0
	isQPublic = indexFoldASCIIExtract(probe, "qpublic") >= 0 || indexFoldASCIIExtract(probe, "schneidercorp") >= 0 || indexFoldASCIIExtract(probe, "ctlbodypane_") >= 0 || indexFoldASCIIExtract(baseURL, "keyvalue=") >= 0
	return isVision, isIasWorld, isQPublic
}

func wave2dLocalRunCountyAssessorHTMLWithPlatforms(rawHTML, baseURL, extractorID string, isVision, isIasWorld, isQPublic bool) *DeclarativePostFetchResult {
	if extractorID == "" {
		extractorID = "county-assessor"
	}
	if !isVision && !isIasWorld && !isQPublic {
		return nil
	}

	doc := ParseHTMLDoc(rawHTML, wave2dLocalMaxHTMLBytes)
	kv := make(map[string]string)
	platform := "county-assessor"

	switch {
	case isVision:
		platform = "vision-vgsi"
		for _, pair := range []struct {
			key      string
			selector string
		}{
			{"address", "#MainContent_lblLocation"},
			{"mblu", "#MainContent_lblMblu"},
			{"account number", "#MainContent_lblAcctNum"},
			{"parcel id", "#MainContent_lblPid"},
			{"owner", "#MainContent_lblOwner, #MainContent_lblGenOwner"},
			{"co-owner", "#MainContent_lblCoOwner"},
			{"assessed value", "#MainContent_lblGenAssessment"},
			{"appraised value", "#MainContent_lblGenAppraisal"},
			{"zoning", "#MainContent_lblZone"},
			{"land size", "#MainContent_lblLndSize"},
			{"sale price", "#MainContent_lblPrice"},
			{"sale date", "#MainContent_lblSaleDate"},
			{"building count", "#MainContent_lblBldCount"},
		} {
			if val := doc.Text(pair.selector); val != "" {
				wave2dLocalMapAssessorKV(kv, pair.key, val)
			}
		}
	case isIasWorld:
		platform = "tyler-iasworld"
		for _, tbl := range doc.Select("table", 80) {
			for _, row := range tbl.TableRows() {
				if len(row) >= 2 {
					wave2dLocalMapAssessorKV(kv, row[0], row[1])
				}
			}
		}
		for _, sel := range []string{".DataletHeaderBottom", ".DataletHeaderTop"} {
			for _, hdr := range doc.Select(sel, 10) {
				txt := SanitizeSchemaPlainField(hdr.Text(), 220)
				if idx := strings.IndexByte(txt, ':'); idx > 0 && idx < 48 {
					wave2dLocalMapAssessorKV(kv, txt[:idx], txt[idx+1:])
				}
			}
		}
	case isQPublic:
		platform = "qpublic-beacon"
		for _, tbl := range doc.Select("table", 80) {
			for _, row := range tbl.TableRows() {
				if len(row) >= 2 {
					wave2dLocalMapAssessorKV(kv, row[0], row[1])
				}
			}
		}
		for k, v := range doc.DLMap("dl") {
			wave2dLocalMapAssessorKV(kv, k, v)
		}
	}

	pickKV := func(keys ...string) string {
		for _, k := range keys {
			if v := kv[k]; v != "" {
				return v
			}
		}
		return ""
	}

	parcelID := pickKV("parcel id", "parcel number", "parid", "parcel #", "map #", "map number", "pin")
	acctNum := pickKV("account number", "account #", "acct num", "unique id#")
	mblu := pickKV("mblu")
	address := pickKV("address", "property address", "location address", "site address", "location")
	owner := pickKV("owner", "owner name", "owner 1", "primary owner")
	coOwner := pickKV("co-owner")
	assessedRaw := pickKV("assessed value", "total assessed value", "total assessment", "total market value")
	appraisedRaw := pickKV("appraised value", "total appraised value", "total value", "appraisal", "fair market value")
	zoning := pickKV("zoning", "zone", "zoning code")
	landSize := pickKV("land size", "acreage", "acres", "lot size", "land area")
	salePriceRaw := pickKV("sale price", "last sale price")
	saleDateRaw := pickKV("sale date", "last sale date")

	assessedPrice, assessedCur := wave2dLocalFormatPrice(assessedRaw, "USD")
	appraisedPrice, appraisedCur := wave2dLocalFormatPrice(appraisedRaw, "USD")
	salePrice, saleCur := wave2dLocalFormatPrice(salePriceRaw, "USD")
	saleDate := wave2dLocalNormalizeDate(saleDateRaw)

	// Require real parcel/assessment/owner/address fields (reject search-only forms & empty shells).
	if parcelID == "" && acctNum == "" && address == "" && owner == "" && assessedPrice == "" && appraisedPrice == "" {
		return nil
	}

	title := wave2dLocalFirstNonEmpty(
		address,
		func() string {
			if parcelID != "" {
				return "Parcel " + parcelID
			}
			return ""
		}(),
		wave2dLocalFallbackTitle(doc.Text("title"), baseURL),
	)
	if title == "" || waveCommonIsNegativeTitle(title, &wave2dLocalNegShellOpts.Title) {
		return nil
	}

	rec := map[string]any{
		"source":   "county-assessor",
		"platform": platform,
	}
	if parcelID != "" {
		rec["parcelId"] = parcelID
	}
	if acctNum != "" {
		rec["accountNumber"] = acctNum
	}
	if mblu != "" {
		rec["mblu"] = mblu
	}
	if address != "" {
		rec["address"] = address
	}
	if owner != "" {
		rec["owner"] = owner
	}
	if coOwner != "" {
		rec["coOwner"] = coOwner
	}
	if assessedPrice != "" {
		rec["assessedValue"] = assessedPrice
		rec["currency"] = assessedCur
	}
	if appraisedPrice != "" {
		rec["appraisedValue"] = appraisedPrice
		rec["currency"] = appraisedCur
	}
	if zoning != "" {
		rec["zoning"] = zoning
	}
	if landSize != "" {
		rec["landSize"] = landSize
	}
	if salePrice != "" {
		rec["salePrice"] = salePrice
		rec["saleCurrency"] = saleCur
	}
	if saleDate != "" {
		rec["saleDate"] = saleDate
	}
	if baseURL != "" {
		rec["url"] = baseURL
	}

	var bullets []string
	bullets = append(bullets, "- **Platform**: `"+platform+"`")
	if parcelID != "" {
		bullets = append(bullets, "- **Parcel ID**: `"+parcelID+"`")
	}
	if acctNum != "" {
		bullets = append(bullets, "- **Account Number**: `"+acctNum+"`")
	}
	if mblu != "" {
		bullets = append(bullets, "- **MBLU**: `"+mblu+"`")
	}
	if address != "" {
		bullets = append(bullets, "- **Address**: "+address)
	}
	if owner != "" {
		bullets = append(bullets, "- **Owner**: "+owner)
	}
	if coOwner != "" {
		bullets = append(bullets, "- **Co-Owner**: "+coOwner)
	}
	if assessedPrice != "" {
		bullets = append(bullets, "- **Assessed Value**: "+assessedPrice+" "+assessedCur)
	}
	if appraisedPrice != "" {
		bullets = append(bullets, "- **Appraised Value**: "+appraisedPrice+" "+appraisedCur)
	}
	if zoning != "" {
		bullets = append(bullets, "- **Zoning**: "+zoning)
	}
	if landSize != "" {
		bullets = append(bullets, "- **Land Size**: "+landSize)
	}
	if salePrice != "" {
		bullets = append(bullets, "- **Sale Price**: "+salePrice+" "+saleCur)
	}
	if saleDate != "" {
		bullets = append(bullets, "- **Sale Date**: "+saleDate)
	}

	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, baseURL, "")
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
		Links:       links,
		Records:     []map[string]any{rec},
		Total:       wave2dLocalIntPtr(1),
		Returned:    wave2dLocalIntPtr(1),
		Truncated:   wave2dLocalBoolPtr(false),
	}
}

// ── #192 HUD / FHFA HTML Extractor ────────────────────────────────────────────────────────────────

func wave2dLocalRunHUDFHFAHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if extractorID == "" {
		extractorID = "hud-fhfa"
	}
	doc := ParseHTMLDoc(rawHTML, wave2dLocalMaxHTMLBytes)
	title := wave2dLocalFirstNonEmpty(
		SanitizeSchemaPlainField(doc.Text("h1"), 220),
		wave2dLocalFallbackTitle(doc.Text("title"), baseURL),
	)
	if title == "" || waveCommonIsNegativeTitle(title, &wave2dLocalNegShellOpts.Title) || waveCommonIsGenericTitle(title, &wave2dLocalNegShellOpts.Title) {
		return nil
	}

	var dsLinks []string
	seen := make(map[string]bool)
	var rows [][]string
	var recs []map[string]any
	for _, a := range doc.Select("a[href]", 200) {
		href := strings.TrimSpace(a.AttrOrEmpty("href"))
		low := strings.ToLower(href)
		if !strings.Contains(low, ".csv") && !strings.Contains(low, ".json") && !strings.Contains(low, "/hpi/download/") && !strings.Contains(low, "/hudapi/") {
			continue
		}
		abs := SanitizeSchemaHTTPSURL(href, baseURL)
		if abs == "" || seen[abs] {
			continue
		}
		seen[abs] = true
		dsLinks = append(dsLinks, abs)
		label := wave2dLocalFirstNonEmpty(SanitizeSchemaPlainField(a.Text(), 140), abs)
		if len(recs) < wave2dLocalMaxRecords {
			recs = append(recs, map[string]any{
				"source": "hud-fhfa",
				"label":  label,
				"url":    abs,
			})
			rows = append(rows, []string{label, abs})
		}
	}

	ext := ExtractHTMLDocumentFull(rawHTML, FullExtractOptions{
		BaseURL:         baseURL,
		OnlyMainContent: true,
		IncludeImages:   false,
		IsFragment:      true,
	})
	bodyMD := strings.TrimSpace(ext.Markdown)
	if len(recs) == 0 && len(bodyMD) < 40 {
		return nil
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(rows) > 0 {
		blocks = append(blocks, "## Datasets & Downloads\n\n"+formatDeclarativeGFMTable([]string{"Dataset", "URL"}, rows))
	}
	if bodyMD != "" {
		blocks = append(blocks, sliceRunesMax(bodyMD, 6000))
	}
	var links []string
	linkSeen := make(map[string]bool)
	wave2dLocalAddLink(&links, linkSeen, baseURL, "")
	for _, u := range dsLinks {
		wave2dLocalAddLink(&links, linkSeen, u, baseURL)
	}
	total := len(recs)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: SanitizeSchemaPlainField(ext.Description, 280),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dLocalIntPtr(total),
		Returned:    wave2dLocalIntPtr(len(recs)),
		Truncated:   wave2dLocalBoolPtr(false),
	}
}
