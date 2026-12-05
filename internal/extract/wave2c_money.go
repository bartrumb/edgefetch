package extract

import (
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	wave2cMoneyMaxJSONBytes = 4 * 1024 * 1024
	wave2cMoneyMaxHTMLBytes = 512 * 1024
	wave2cMoneyMaxRecords   = 25
	wave2cMoneyMaxXMLTokens = 45_000
)

var (
	wave2cMoneyNegShellOpts = waveNegativeShellOpts{
		URL: waveNegativeURLOpts{
			RejectErrorAspx: true,
		},
		Title: waveNegativeTitleOpts{
			ExtraNotFoundSubstrings: []string{"ezsearch - page not found", "ezsearch-page not found"},
		},
		HardBodyMarkers: []string{
			"just a moment...", "_incapsula_resource", "incapsula incident id",
			"request unsuccessful. incapsula", "site under maintenance",
			"scheduled maintenance", "temporarily unavailable", "server error in '/' application",
		},
		ExtraRichBodyMarkers: []string{"<dl"},
		SPAShellMaxBytes:     0,
	}
)

// IsWave2cMoneyJSONMode reports whether mode is handled by Category J (Money, Elections & Contracts) JSON dispatch.
func IsWave2cMoneyJSONMode(mode string) bool {
	switch mode {
	case "fec_json",
		"senate_lda_json",
		"sam_gov_json",
		"grants_gov_json",
		"fpds_sam_awards_json",
		"treasury_fiscal_json",
		"propublica_nonprofit_json",
		"irs_teos_json",
		"opencorporates_json",
		"state_sos_json":
		return true
	default:
		return false
	}
}

// IsWave2cMoneyTextMode reports whether mode is handled by Category J text/XML dispatch.
func IsWave2cMoneyTextMode(mode string) bool {
	return mode == "fpds_atom_xml"
}

// IsWave2cMoneyHTMLMode reports whether mode is handled by Category J HTML fallback dispatch.
func IsWave2cMoneyHTMLMode(mode string) bool {
	switch mode {
	case "fec_html",
		"senate_lda_html",
		"sam_gov_html",
		"grants_gov_html",
		"fpds_sam_awards_html",
		"treasury_fiscal_html",
		"propublica_nonprofit_html",
		"irs_teos_html",
		"fdic_bankfind_html",
		"ncua_html",
		"cfpb_complaints_html",
		"opencorporates_html",
		"state_sos_html":
		return true
	default:
		return false
	}
}

// FormatWave2cMoneyJSONMode formats a Category J JSON twin payload and returns rendered markdown.
func FormatWave2cMoneyJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cMoneyJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	return doc.Markdown, true
}

// FormatWave2cMoneyJSONDoc formats a Category J JSON twin payload into a full DeclarativeFormattedDoc.
func FormatWave2cMoneyJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2cMoneyJSONMode(mode) || len(raw) == 0 || len(raw) > wave2cMoneyMaxJSONBytes {
		return nil, false
	}
	// Every Category J JSON mode is migrated to its adapter's dslV2 spec. The mode names stay so packs and manifests
	// that still say `uses: legacy/<mode>` validate; each runs the adapter's dslV2 twin route.
	switch mode {
	case "treasury_fiscal_json":
		// PRIMITIVES-RFC P7 autoColumns.
		return formatAdapterDSLV2CompanionJSON("treasury-fiscal-data", raw, origURL)
	case "fpds_sam_awards_json":
		// The adapter's first dslV2 route reads the FPDS Atom feed; the contract-awards JSON route is on api.sam.gov.
		return formatAdapterDSLV2HostRouteJSON("fpds-sam-contract-awards", "api.sam.gov", raw, origURL)
	case "sam_gov_json":
		// The legacy mode normalized dates as the api.sam.gov routes do; the first (sam.gov page) route keeps them raw.
		return formatAdapterDSLV2HostRouteJSON("sam-gov", "api.sam.gov", raw, origURL)
	}
	if adapterID := wave2cMoneyJSONModeAdapters[mode]; adapterID != "" {
		return formatAdapterDSLV2CompanionJSON(adapterID, raw, origURL)
	}
	return nil, false
}

// wave2cMoneyJSONModeAdapters maps the migrated Category J JSON modes (DSL v2 batch 6) to the adapter whose first
// dslV2 twin route now formats them.
var wave2cMoneyJSONModeAdapters = map[string]string{
	"fec_json":                  "fec",
	"senate_lda_json":           "senate-lda",
	"grants_gov_json":           "grants-gov",
	"propublica_nonprofit_json": "propublica-nonprofits",
	"irs_teos_json":             "irs-teos",
	"opencorporates_json":       "opencorporates",
	"state_sos_json":            "state-sos-business",
}

// FormatWave2cMoneyTextMode formats a Category J text/XML twin payload (e.g. fpds_atom_xml) and returns rendered markdown.
func FormatWave2cMoneyTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cMoneyTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	return doc.Markdown, true
}

// FormatWave2cMoneyTextDoc formats a Category J text/XML twin payload into a full DeclarativeFormattedDoc.
func FormatWave2cMoneyTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if mode != "fpds_atom_xml" {
		return nil, false
	}
	return wave2cMoneyFormatFPDSAtomXML(rawBody, params, origURL)
}

// RunWave2cMoneyHTMLMode runs a Category J HTML fallback extractor and returns rendered markdown.
func RunWave2cMoneyHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res, ok := RunWave2cMoneyHTMLResult(mode, rawHTML, baseURL, "", nil, "")
	if !ok || res == nil {
		return "", false
	}
	return res.Markdown, true
}

// RunWave2cMoneyHTMLResult runs a Category J HTML fallback extractor and returns a full DeclarativePostFetchResult.
func RunWave2cMoneyHTMLResult(
	mode string,
	rawHTML string,
	baseURL string,
	currentMD string,
	htmlToMD func(frag, base string) (string, []string),
	extractorID string,
) (*DeclarativePostFetchResult, bool) {
	if !IsWave2cMoneyHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return nil, false
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil, false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	ctx := &htmlExtractContextDeclHTML{
		u:         u,
		baseURL:   baseURL,
		host:      host,
		path:      u.EscapedPath(),
		parts:     splitNonEmptyEscapedSegments(u.EscapedPath()),
		rawHTML:   rawHTML,
		currentMD: currentMD,
		htmlToMD:  htmlToMD,
	}
	res := wave2cMoneyRunHTML(mode, ctx, extractorID)
	if res == nil {
		return nil, false
	}
	return res, true
}

func wave2cMoneyRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || strings.TrimSpace(ctx.rawHTML) == "" {
		return nil
	}
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &wave2cMoneyNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2cMoneyDefaultExtractorIDForHTMLMode(mode)
	}
	switch mode {
	case "opencorporates_html":
		return wave2cMoneyRunOpenCorporatesHTML(ctx, extractorID)
	case "state_sos_html":
		return wave2cMoneyRunStateSOSHTML(ctx, extractorID)
	case "irs_teos_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "irs-teos")
	case "ncua_html":
		return wave2cMoneyRunNCUAHTML(ctx, extractorID)
	case "fec_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "fec")
	case "senate_lda_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "senate-lda")
	case "sam_gov_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "sam-gov")
	case "grants_gov_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "grants-gov")
	case "fpds_sam_awards_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "fpds-sam-contract-awards")
	case "treasury_fiscal_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "treasury-fiscal-data")
	case "propublica_nonprofit_html":
		return wave2cMoneyRunProPublicaHTML(ctx, extractorID)
	case "fdic_bankfind_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "fdic-bankfind")
	case "cfpb_complaints_html":
		return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "cfpb-complaints")
	default:
		return nil
	}
}

func wave2cMoneyDefaultExtractorIDForHTMLMode(mode string) string {
	switch mode {
	case "fec_html":
		return "fec"
	case "senate_lda_html":
		return "senate-lda"
	case "sam_gov_html":
		return "sam-gov"
	case "grants_gov_html":
		return "grants-gov"
	case "fpds_sam_awards_html":
		return "fpds-sam-contract-awards"
	case "treasury_fiscal_html":
		return "treasury-fiscal-data"
	case "propublica_nonprofit_html":
		return "propublica-nonprofits"
	case "irs_teos_html":
		return "irs-teos"
	case "fdic_bankfind_html":
		return "fdic-bankfind"
	case "ncua_html":
		return "ncua-credit-unions"
	case "cfpb_complaints_html":
		return "cfpb-complaints"
	case "opencorporates_html":
		return "opencorporates"
	case "state_sos_html":
		return "state-sos-business"
	default:
		return ""
	}
}

func wave2cMoneyIntPtr(n int) *int    { v := n; return &v }
func wave2cMoneyBoolPtr(b bool) *bool { v := b; return &v }

func wave2cMoneyPlain(v any, maxLen int) string {
	if v == nil {
		return ""
	}
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2cMoneyFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func wave2cMoneyNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if _, ok := waveCommonMatchISODatePrefix(s, false); ok {
		if _, err := time.Parse("2006-01-02", s[:10]); err != nil {
			return ""
		}
		if len(s) == 10 {
			return s
		}
		for _, layout := range []string{
			time.RFC3339,
			time.RFC3339Nano,
			"2006-01-02T15:04:05-0700",
			"2006-01-02T15:04:05.999999999-0700",
			"2006-01-02T15:04:05",
			"2006-01-02 15:04:05",
		} {
			if _, err := time.Parse(layout, s); err == nil {
				return s
			}
		}
		return s[:10]
	}
	if yyyy, mm, dd, ok := waveCommonParseYMDSlashDate(s, 2, true); ok {
		cand := fmt.Sprintf("%s-%s-%s", yyyy, mm, dd)
		if _, err := time.Parse("2006-01-02", cand); err == nil {
			return cand
		}
	}
	if mm, dd, yyyy, _, ok := waveCommonParseUSSlashDate(s, false); ok {
		mo, err1 := strconv.Atoi(mm)
		dy, err2 := strconv.Atoi(dd)
		yr, err3 := strconv.Atoi(yyyy)
		if err1 == nil && err2 == nil && err3 == nil && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 && yr >= 1900 && yr <= 2100 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
	}
	return ""
}

func wave2cMoneyFormatMoney(v any) (float64, string, bool) {
	if v == nil {
		return 0, "", false
	}
	var f float64
	var rawStr string
	if num, ok := jsonValueToFloat(v); ok {
		if math.IsNaN(num) || math.IsInf(num, 0) {
			return 0, "", false
		}
		f = num
		rawStr = strings.TrimSpace(jsonScalarToString(v))
	} else {
		s := strings.TrimSpace(jsonScalarToString(v))
		if s == "" {
			return 0, "", false
		}
		clean := strings.TrimSpace(strings.TrimLeft(s, "$"))
		clean = strings.ReplaceAll(clean, ",", "")
		parsed, err := strconv.ParseFloat(clean, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return 0, "", false
		}
		f = parsed
		rawStr = clean
	}
	neg := f < 0
	absVal := math.Abs(f)
	formatted := strconv.FormatFloat(absVal, 'f', 2, 64)
	if dot := strings.IndexByte(rawStr, '.'); dot >= 0 && len(rawStr)-dot-1 == 2 && absVal < 1e15 {
		// Preserve exact decimal precision when finite and <= 15 digits
		formatted = strconv.FormatFloat(absVal, 'f', 2, 64)
	}
	parts := strings.SplitN(formatted, ".", 2)
	intPart := parts[0]
	var withCommas strings.Builder
	for i := 0; i < len(intPart); i++ {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			withCommas.WriteByte(',')
		}
		withCommas.WriteByte(intPart[i])
	}
	out := "$" + withCommas.String() + "." + parts[1]
	if neg {
		out = "-" + out
	}
	return f, out, true
}

// ============================================================================
// #77 FPDS Atom XML & SAM.gov Contract Awards JSON
// ============================================================================

type wave2cMoneyFPDSFeedEntry struct {
	id           string
	title        string
	link         string
	updated      string
	summary      string
	piid         string
	agencyName   string
	signedDate   string
	obligatedAmt string
}

func wave2cMoneyFormatFPDSAtomXML(rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	clean := strings.TrimSpace(stripInvisibleAndNUL(rawBody))
	if clean == "" {
		return nil, false
	}
	head := clean
	if len(head) > 16384 {
		head = head[:16384]
	}
	headLow := asciiLowerExtractString(head)
	if strings.Contains(headLow, "<html") ||
		strings.Contains(headLow, "ezsearch - page not found") ||
		strings.Contains(headLow, "just a moment") ||
		strings.Contains(headLow, "access denied") ||
		!strings.Contains(headLow, "<feed") {
		return nil, false
	}

	dec := xml.NewDecoder(strings.NewReader(clean))
	dec.Strict = false

	var feedTitle string
	var entries []wave2cMoneyFPDSFeedEntry
	var cur *wave2cMoneyFPDSFeedEntry
	var stack []string
	var textBuf strings.Builder
	tokens := 0

xmlLoop:
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false
		}
		tokens++
		if tokens > wave2cMoneyMaxXMLTokens {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			stack = append(stack, local)
			textBuf.Reset()
			if local == "entry" {
				cur = &wave2cMoneyFPDSFeedEntry{}
			} else if local == "link" && cur != nil {
				for _, attr := range t.Attr {
					if strings.EqualFold(attr.Name.Local, "href") && cur.link == "" {
						cur.link = SanitizeSchemaHTTPSURL(attr.Value, "https://www.fpds.gov/")
					}
				}
			} else if local == "agencyid" && cur != nil {
				for _, attr := range t.Attr {
					if strings.EqualFold(attr.Name.Local, "name") && cur.agencyName == "" {
						cur.agencyName = SanitizeSchemaPlainField(attr.Value, 160)
					}
				}
			}
		case xml.CharData:
			if len(stack) > 0 {
				textBuf.Write(t)
			}
		case xml.EndElement:
			local := strings.ToLower(t.Name.Local)
			val := SanitizeSchemaPlainField(textBuf.String(), 600)
			textBuf.Reset()
			if cur == nil {
				if local == "title" && feedTitle == "" && val != "" {
					feedTitle = val
				}
			} else {
				switch local {
				case "id":
					if cur.id == "" {
						cur.id = val
					}
				case "title":
					if cur.title == "" {
						cur.title = val
					}
				case "updated", "modified":
					if cur.updated == "" {
						cur.updated = wave2cMoneyNormalizeDate(val)
					}
				case "summary":
					if cur.summary == "" {
						cur.summary = val
					}
				case "piid":
					if cur.piid == "" {
						cur.piid = val
					}
				case "signeddate":
					if cur.signedDate == "" {
						cur.signedDate = wave2cMoneyNormalizeDate(val)
					}
				case "obligatedamount", "dollarsobligated":
					if cur.obligatedAmt == "" {
						if _, amtStr, okAmt := wave2cMoneyFormatMoney(val); okAmt {
							cur.obligatedAmt = amtStr
						}
					}
				case "agencyid":
					if cur.agencyName == "" && val != "" {
						cur.agencyName = val
					}
				case "entry":
					if cur.title != "" || cur.piid != "" || cur.id != "" {
						entries = append(entries, *cur)
					}
					cur = nil
				}
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			if len(entries) >= wave2cMoneyMaxRecords*2 {
				break xmlLoop
			}
		}
	}

	if len(entries) == 0 {
		return nil, false
	}
	totalCount := len(entries)
	capLen := len(entries)
	if capLen > wave2cMoneyMaxRecords {
		capLen = wave2cMoneyMaxRecords
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, e := range entries[:capLen] {
		rec := map[string]any{
			"source": "fpds-sam-contract-awards",
		}
		if e.id != "" {
			rec["id"] = e.id
		}
		if e.piid != "" {
			rec["piid"] = e.piid
		}
		if e.title != "" {
			rec["title"] = e.title
		}
		if e.agencyName != "" {
			rec["agency"] = e.agencyName
		}
		if e.signedDate != "" {
			rec["signedDate"] = e.signedDate
		} else if e.updated != "" {
			rec["updated"] = e.updated
		}
		if e.obligatedAmt != "" {
			rec["obligatedAmount"] = e.obligatedAmt
		}
		if e.summary != "" {
			rec["summary"] = e.summary
		}
		if e.link != "" {
			rec["url"] = e.link
			if !seenLinks[e.link] {
				seenLinks[e.link] = true
				links = append(links, e.link)
			}
		}
		recs = append(recs, rec)

		dispTitle := escapeDeclMarkdownBrackets(wave2cMoneyFirstNonEmpty(e.title, e.piid, e.id))
		if e.link != "" {
			dispTitle = "[" + dispTitle + "](" + e.link + ")"
		}
		rows = append(rows, []string{
			wave2cMoneyFirstNonEmpty(e.piid, e.id, "-"),
			dispTitle,
			wave2cMoneyFirstNonEmpty(e.agencyName, "-"),
			wave2cMoneyFirstNonEmpty(e.obligatedAmt, e.summary, "-"),
			wave2cMoneyFirstNonEmpty(e.signedDate, e.updated, "-"),
		})
	}

	title := wave2cMoneyFirstNonEmpty(feedTitle, "FPDS Federal Contract Awards Feed")
	if q := wave2cMoneyPlain(params["q"], 100); q != "" && feedTitle == "" {
		title = "FPDS Contract Awards: " + q
	}
	truncated := totalCount > len(recs)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
		"## Contract Awards\n\n" + formatDeclarativeGFMTable([]string{"PIID / ID", "Award", "Agency", "Amount / Summary", "Date"}, rows),
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cMoneyIntPtr(totalCount),
		Returned:  wave2cMoneyIntPtr(len(recs)),
		Truncated: wave2cMoneyBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

// ============================================================================
// HTML Fallback Extractors
// ============================================================================

func wave2cMoneyRunOpenCorporatesHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(ctx.rawHTML, wave2cMoneyMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 240)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 240)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2cMoneyNegShellOpts.Title) {
		return nil
	}

	dl := doc.DLMap("dl.attributes, dl")
	rec := map[string]any{
		"source": "opencorporates",
		"name":   title,
		"url":    ctx.baseURL,
	}
	var bullets []string
	for _, k := range wave2cMoneySortedStringKeys(dl) {
		v := SanitizeSchemaPlainField(dl[k], 300)
		if v == "" {
			continue
		}
		vLow := strings.ToLower(v)
		// Rule 5: omit login-gated OpenCorporates placeholders honestly
		if strings.Contains(vLow, "please log in to see this data") || strings.Contains(vLow, "log in to view") {
			continue
		}
		bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
		kLow := strings.ToLower(k)
		switch {
		case strings.Contains(kLow, "company number"):
			rec["companyNumber"] = v
		case strings.Contains(kLow, "status"):
			rec["status"] = v
		case strings.Contains(kLow, "incorporation date"):
			if d := wave2cMoneyNormalizeDate(v); d != "" {
				rec["incorporationDate"] = d
			}
		case strings.Contains(kLow, "company type"):
			rec["companyType"] = v
		case strings.Contains(kLow, "jurisdiction"):
			rec["jurisdiction"] = v
		case strings.Contains(kLow, "registered address") || strings.Contains(kLow, "agent address"):
			rec["registeredAddress"] = v
		}
	}
	if len(bullets) == 0 {
		return nil
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
		Links:       []string{ctx.baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cMoneyIntPtr(1),
		Returned:    wave2cMoneyIntPtr(1),
		Truncated:   wave2cMoneyBoolPtr(false),
	}
}

func wave2cMoneyRunStateSOSHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(ctx.rawHTML, wave2cMoneyMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 240)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 240)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2cMoneyNegShellOpts.Title) {
		return nil
	}
	var bullets []string
	for _, tr := range doc.TableRows("table") {
		if len(tr) >= 2 && tr[0] != "" && tr[1] != "" {
			k := SanitizeSchemaPlainField(strings.TrimSuffix(tr[0], ":"), 80)
			v := SanitizeSchemaPlainField(tr[1], 300)
			if k != "" && v != "" {
				bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
			}
			if len(bullets) >= 20 {
				break
			}
		}
	}
	dl := doc.DLMap("dl")
	for _, k := range wave2cMoneySortedStringKeys(dl) {
		v := SanitizeSchemaPlainField(dl[k], 300)
		if v != "" {
			bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
		}
		if len(bullets) >= 20 {
			break
		}
	}
	var paras []string
	seenP := make(map[string]bool)
	for _, sel := range []string{"main p, #main-content p, article p, form p", "p"} {
		for _, p := range doc.Select(sel, 12) {
			txt := SanitizeSchemaPlainField(p.Text(), 500)
			if len(txt) >= 24 && !seenP[txt] {
				seenP[txt] = true
				paras = append(paras, txt)
			}
		}
		if len(paras) > 0 {
			break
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
		"source": "state-sos-business",
		"title":  title,
		"url":    ctx.baseURL,
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{ctx.baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cMoneyIntPtr(1),
		Returned:    wave2cMoneyIntPtr(1),
		Truncated:   wave2cMoneyBoolPtr(false),
	}
}

func wave2cMoneyRunNCUAHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	// mapping.ncua.gov is an Angular CSR shell (and disallowed by robots.txt); only extract real content on ncua.gov
	return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "ncua-credit-unions")
}

func wave2cMoneyRunProPublicaHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	return wave2cMoneyRunGenericGovHTML(ctx, extractorID, "propublica-nonprofits")
}

func wave2cMoneyRunGenericGovHTML(ctx *htmlExtractContextDeclHTML, extractorID, source string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(ctx.rawHTML, wave2cMoneyMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 240)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 240)
	}
	if title == "" || waveCommonIsNegativeTitle(title, &wave2cMoneyNegShellOpts.Title) {
		return nil
	}

	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 800)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 800)
	}
	var bullets []string
	dl := doc.DLMap("dl")
	for _, k := range wave2cMoneySortedStringKeys(dl) {
		v := SanitizeSchemaPlainField(dl[k], 300)
		if v != "" {
			bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
		}
		if len(bullets) >= 20 {
			break
		}
	}
	var paras []string
	for _, p := range doc.Select("main p, article p, section p, p", 20) {
		txt := SanitizeSchemaPlainField(p.Text(), 800)
		if len(txt) >= 20 {
			paras = append(paras, txt)
		}
		if len(paras) >= 8 {
			break
		}
	}
	if len(bullets) == 0 && len(paras) == 0 && desc == "" {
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
		"source": source,
		"title":  title,
		"url":    ctx.baseURL,
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{ctx.baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cMoneyIntPtr(1),
		Returned:    wave2cMoneyIntPtr(1),
		Truncated:   wave2cMoneyBoolPtr(false),
	}
}

func wave2cMoneySortedStringKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
