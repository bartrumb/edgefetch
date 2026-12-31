package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

const (
	regulatorsHealthMaxJSONBytes = maxSiteJSONBytes
	regulatorsHealthMaxTextBytes = 4 * 1024 * 1024
	regulatorsHealthMaxRecords   = 25
)

var regulatorsHealthFinalizeOpts = finalizeDocOpts{MaxRecords: regulatorsHealthMaxRecords}

// formatHospitalPriceJSON formats a hospital's machine-readable price file in JSON.
func formatHospitalPriceJSON(body string, _ map[string]string, pageURL string) (*DeclarativeFormattedDoc, bool) {
	if len(body) > regulatorsHealthMaxJSONBytes {
		return nil, false
	}
	// Some hospitals serve a ZIP or gzip archive under a .json address.
	if archive := regulatorsHealthDetectArchiveFormat([]byte(body)); archive != "" {
		return commonFinalizeDoc(regulatorsHealthFormatCMSArchiveDoc(archive, len(body), pageURL), regulatorsHealthFinalizeOpts), true
	}
	doc, ok := regulatorsHealthFormatCMSMRFJSON([]byte(body), pageURL)
	return finishFormattedDoc(doc, ok, regulatorsHealthFinalizeOpts)
}

// formatHospitalPriceCSV formats a hospital's machine-readable price file in CSV.
func formatHospitalPriceCSV(body string, _ map[string]string, pageURL string) (*DeclarativeFormattedDoc, bool) {
	if len(body) > regulatorsHealthMaxTextBytes {
		return nil, false
	}
	if archive := regulatorsHealthDetectArchiveFormat([]byte(body)); archive != "" {
		return commonFinalizeDoc(regulatorsHealthFormatCMSArchiveDoc(archive, len(body), pageURL), regulatorsHealthFinalizeOpts), true
	}
	doc, ok := regulatorsHealthFormatCMSMRFCSV(body, pageURL)
	return finishFormattedDoc(doc, ok, regulatorsHealthFinalizeOpts)
}

// ── Shared Formatting & DOM Helpers ─────────────────────────────────────────────────────────────

func regulatorsHealthIntPtr(n int) *int    { return &n }
func regulatorsHealthBoolPtr(b bool) *bool { return &b }

func regulatorsHealthPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(regulatorsHealthStringVal(v), maxLen)
}

func regulatorsHealthFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func regulatorsHealthStringVal(v any) string {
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
			if n, ok := safeFloatToInt64(tv); ok {
				return strconv.FormatInt(n, 10)
			}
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

func regulatorsHealthSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func regulatorsHealthAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func regulatorsHealthJoinBullets(bullets []string) string {
	if len(bullets) == 0 {
		return ""
	}
	return strings.Join(bullets, "\n")
}

// ── CMS Price Transparency (HPT, MRF JSON, MRF CSV, Archive Magic, HTML) ───────────────────

func regulatorsHealthDetectArchiveFormat(raw []byte) string {
	if len(raw) >= 4 && raw[0] == 'P' && raw[1] == 'K' && raw[2] == 0x03 && raw[3] == 0x04 {
		return "zip"
	}
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		return "gzip"
	}
	// Handle UTF-8 encoded 0x1f 0x8b when passed as a JS string across the WASM boundary.
	if len(raw) >= 3 && raw[0] == 0x1f && raw[1] == 0xc2 && raw[2] == 0x8b {
		return "gzip"
	}
	return ""
}

func regulatorsHealthFormatCMSArchiveDoc(formatName string, sampleBytes int, origURL string) *DeclarativeFormattedDoc {
	upper := strings.ToUpper(formatName)
	title := "CMS Machine-Readable Archive (" + upper + ")"
	bullets := []string{
		"- **Format**: `" + upper + "`",
		fmt.Sprintf("- **Sample Bytes Read**: %d", sampleBytes),
		"- **Status**: Compressed archive detected via magic bytes; download and decompress offline for full charge tables.",
	}
	if safeU := SanitizeSchemaHTTPSURL(origURL, origURL); safeU != "" {
		bullets = append(bullets, "- **Source URL**: ["+safeU+"]("+safeU+")")
	}
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: "# " + title + "\n\n" + regulatorsHealthJoinBullets(bullets),
		Records: []map[string]any{{
			"format":      formatName,
			"archive":     true,
			"sampleBytes": sampleBytes,
			"url":         SanitizeSchemaHTTPSURL(origURL, origURL),
		}},
	}
}

// regulatorsHealthFormatCMSMRFJSON formats a machine-readable price file: a hospital's standard charges, an insurer's
// table of contents, or the file index UnitedHealthcare publishes. These files run to gigabytes and usually arrive cut
// off, so it reads them key by key, keeps a sample, and uses what it has when the input ends.
func regulatorsHealthFormatCMSMRFJSON(raw []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	f := &priceFileJSON{
		dec:       json.NewDecoder(bytes.NewReader(trimmed)),
		origURL:   origURL,
		seenLinks: make(map[string]bool),
	}
	f.dec.UseNumber()
	if tok, err := f.dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	for f.dec.More() {
		tok, err := f.dec.Token()
		if err != nil {
			break
		}
		key, isKey := tok.(string)
		if !isKey || !f.readKey(key) {
			break
		}
	}

	switch {
	case !f.recognized:
		return nil, false
	case len(f.files.records) > 0:
		return f.fileIndexDoc(), true
	case f.entityName != "" || len(f.planGroups.records) > 0:
		return f.insurerDoc(), true
	}
	return f.hospitalDoc(), true
}

// priceFileJSON is what has been read so far from one JSON price file.
type priceFileJSON struct {
	dec     *json.Decoder
	origURL string

	// recognized is set by the first key that only a price file has.
	recognized bool

	hospitalName, entityName, entityType string
	lastUpdated, version                 string
	locationNames, addresses, npis       []string

	charges    priceFileSample
	planGroups priceFileSample
	files      priceFileSample

	links     []string
	seenLinks map[string]bool
}

// priceFileSample holds the first entries of one array, as table rows and as records.
type priceFileSample struct {
	rows    [][]string
	records []map[string]any
}

func (s *priceFileSample) add(row []string, record map[string]any) {
	s.rows = append(s.rows, row)
	s.records = append(s.records, record)
}

func (s *priceFileSample) full() bool { return len(s.records) >= regulatorsHealthMaxRecords }

// readKey reads the value of one top-level key. It returns false when reading should stop.
func (f *priceFileJSON) readKey(key string) bool {
	switch key {
	case "hospital_name":
		return f.readName(&f.hospitalName)
	case "reporting_entity_name":
		return f.readName(&f.entityName)
	case "reporting_entity_type":
		return f.readText(&f.entityType, 120)
	case "last_updated_on":
		return f.readText(&f.lastUpdated, 64)
	case "version":
		return f.readText(&f.version, 32)
	case "location_name":
		return f.readTextList(&f.locationNames, 160, false)
	case "hospital_address":
		return f.readTextList(&f.addresses, 200, false)
	case "type_2_npi":
		return f.readTextList(&f.npis, 32, true)
	case "standard_charge_information":
		return f.readSample(&f.charges, f.addCharge)
	case "reporting_structure":
		return f.readSample(&f.planGroups, f.addPlanGroup)
	case "blobs":
		return f.readSample(&f.files, f.addFile)
	}
	return skipJSONValue(f.dec) == nil
}

func (f *priceFileJSON) readText(dst *string, maxLen int) bool {
	var v any
	if f.dec.Decode(&v) != nil {
		return false
	}
	*dst = regulatorsHealthPlain(v, maxLen)
	return true
}

func (f *priceFileJSON) readName(dst *string) bool {
	if !f.readText(dst, 200) {
		return false
	}
	if *dst != "" {
		f.recognized = true
	}
	return true
}

// readTextList appends a value that may be one string or a list of them. Numbers outside a list count only when
// allowNumber is set.
func (f *priceFileJSON) readTextList(dst *[]string, maxLen int, allowNumber bool) bool {
	const maxListed = 10
	var v any
	if f.dec.Decode(&v) != nil {
		return false
	}
	add := func(el any) {
		if s := regulatorsHealthPlain(el, maxLen); s != "" {
			*dst = append(*dst, s)
		}
	}
	switch tv := v.(type) {
	case string:
		add(tv)
	case json.Number:
		if allowNumber {
			add(tv)
		}
	case []any:
		for _, el := range tv {
			if len(*dst) >= maxListed {
				break
			}
			add(el)
		}
	}
	return true
}

// readSample hands the objects of an array to add until the sample is full. A full sample ends the read: the rest of a
// large file would cost time and change nothing.
func (f *priceFileJSON) readSample(sample *priceFileSample, add func(item map[string]any)) bool {
	tok, err := f.dec.Token()
	if err != nil {
		return false
	}
	if tok != json.Delim('[') {
		return tok != json.Delim('{') // an object here is malformed, and its keys are not the file's
	}
	f.recognized = true
	for f.dec.More() && !sample.full() {
		var item map[string]any
		if f.dec.Decode(&item) != nil {
			return false
		}
		add(item)
	}
	if sample.full() {
		return false
	}
	_, err = f.dec.Token() // the closing bracket; the file's other keys follow it
	return err == nil
}

func (f *priceFileJSON) addCharge(item map[string]any) {
	desc := regulatorsHealthPlain(item["description"], 200)
	code, codeType := "", ""
	for _, entry := range regulatorsHealthSlice(item["code_information"]) {
		info := commonAsMap(entry)
		if info == nil {
			continue
		}
		code = regulatorsHealthPlain(info["code"], 40)
		codeType = regulatorsHealthPlain(info["type"], 32)
		if code != "" {
			break
		}
	}
	gross, cash, lowest, highest := "", "", "", ""
	for _, entry := range regulatorsHealthSlice(item["standard_charges"]) {
		charge := commonAsMap(entry)
		if charge == nil {
			continue
		}
		gross = regulatorsHealthFirstNonEmpty(gross, regulatorsHealthPlain(charge["gross_charge"], 24))
		cash = regulatorsHealthFirstNonEmpty(cash, regulatorsHealthPlain(charge["discounted_cash"], 24))
		lowest = regulatorsHealthFirstNonEmpty(lowest, regulatorsHealthPlain(charge["minimum"], 24))
		highest = regulatorsHealthFirstNonEmpty(highest, regulatorsHealthPlain(charge["maximum"], 24))
	}
	f.charges.add([]string{
		escapeDeclMarkdownBrackets(desc),
		regulatorsHealthFirstNonEmpty(codeType+" "+code, "-"),
		gross,
		cash,
	}, map[string]any{
		"description":    desc,
		"code":           code,
		"codeType":       codeType,
		"grossCharge":    gross,
		"discountedCash": cash,
		"minimumCharge":  lowest,
		"maximumCharge":  highest,
	})
}

func (f *priceFileJSON) addPlanGroup(item map[string]any) {
	var planNames []string
	for _, entry := range regulatorsHealthSlice(item["reporting_plans"]) {
		plan := commonAsMap(entry)
		if plan == nil {
			continue
		}
		if name := regulatorsHealthPlain(plan["plan_name"], 120); name != "" && len(planNames) < 3 {
			planNames = append(planNames, name)
		}
	}
	inNetworkFiles := regulatorsHealthSlice(item["in_network_files"])
	sampleURL := ""
	for _, entry := range inNetworkFiles {
		if loc := f.addFileLink(entry); sampleURL == "" {
			sampleURL = loc
		}
	}
	f.addFileLink(item["allowed_amount_file"])

	plans := strings.Join(planNames, "; ")
	sampleCell := "-"
	if sampleURL != "" {
		sampleCell = "[MRF](" + sampleURL + ")"
	}
	f.planGroups.add([]string{
		escapeDeclMarkdownBrackets(regulatorsHealthFirstNonEmpty(plans, "Plan Group")),
		strconv.Itoa(len(inNetworkFiles)),
		sampleCell,
	}, map[string]any{
		"plans":          plans,
		"inNetworkFiles": len(inNetworkFiles),
		"sampleFileUrl":  sampleURL,
	})
}

// addFileLink records the location of a file entry and returns it, or "" when the entry has no usable one.
func (f *priceFileJSON) addFileLink(entry any) string {
	file := commonAsMap(entry)
	if file == nil {
		return ""
	}
	loc := SanitizeSchemaHTTPSURL(file["location"], f.origURL)
	if loc != "" {
		regulatorsHealthAddLink(&f.links, f.seenLinks, loc, f.origURL)
	}
	return loc
}

func (f *priceFileJSON) addFile(item map[string]any) {
	name := regulatorsHealthPlain(item["name"], 180)
	size := regulatorsHealthPlain(item["size"], 32)
	downloadURL := SanitizeSchemaHTTPSURL(item["downloadUrl"], f.origURL)
	if name == "" && downloadURL == "" {
		return
	}
	label := name
	if label == "" {
		label = downloadURL
	}
	nameCell := escapeDeclMarkdownBrackets(label)
	if downloadURL != "" {
		regulatorsHealthAddLink(&f.links, f.seenLinks, downloadURL, f.origURL)
		nameCell = "[" + nameCell + "](" + downloadURL + ")"
	}
	f.files.add([]string{nameCell, size}, map[string]any{
		"name":        name,
		"downloadUrl": downloadURL,
		"size":        size,
	})
}

func (f *priceFileJSON) fileIndexDoc() *DeclarativeFormattedDoc {
	title := "UHC Transparency in Coverage Index"
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"File", "Size (Bytes)"}, f.files.rows),
		Links:     f.links,
		Records:   f.files.records,
		Returned:  regulatorsHealthIntPtr(len(f.files.records)),
		Truncated: regulatorsHealthBoolPtr(f.files.full()),
	}
}

func (f *priceFileJSON) insurerDoc() *DeclarativeFormattedDoc {
	title := regulatorsHealthFirstNonEmpty(f.entityName, "CMS Transparency in Coverage Table of Contents")
	var bullets []string
	if f.entityType != "" {
		bullets = append(bullets, "- **Reporting Entity Type**: "+escapeDeclMarkdownBrackets(f.entityType))
	}
	if f.lastUpdated != "" {
		bullets = append(bullets, "- **Last Updated**: "+escapeDeclMarkdownBrackets(f.lastUpdated))
	}
	if f.version != "" {
		bullets = append(bullets, "- **Schema Version**: `"+sanitizeDeclInlineCodeVal(f.version)+"`")
	}
	table := ""
	if len(f.planGroups.rows) > 0 {
		table = formatDeclarativeGFMTable([]string{"Reporting Plans", "In-Network Files", "Sample File"}, f.planGroups.rows)
	}
	doc := f.sampleDoc(title, bullets, table, &f.planGroups)
	doc.Links = f.links
	return doc
}

func (f *priceFileJSON) hospitalDoc() *DeclarativeFormattedDoc {
	title := regulatorsHealthFirstNonEmpty(f.hospitalName, "Hospital Standard Charges MRF")
	var bullets []string
	if f.lastUpdated != "" {
		bullets = append(bullets, "- **Last Updated**: "+escapeDeclMarkdownBrackets(f.lastUpdated))
	}
	if f.version != "" {
		bullets = append(bullets, "- **CMS Version**: `"+sanitizeDeclInlineCodeVal(f.version)+"`")
	}
	if len(f.locationNames) > 0 {
		bullets = append(bullets, "- **Locations**: "+escapeDeclMarkdownBrackets(strings.Join(f.locationNames, ", ")))
	}
	if len(f.addresses) > 0 {
		bullets = append(bullets, "- **Address**: "+escapeDeclMarkdownBrackets(strings.Join(f.addresses, "; ")))
	}
	if len(f.npis) > 0 {
		bullets = append(bullets, "- **Type 2 NPI**: `"+sanitizeDeclInlineCodeVal(strings.Join(f.npis, ", "))+"`")
	}
	table := ""
	if len(f.charges.rows) > 0 {
		table = "## Sample Standard Charges\n\n" +
			formatDeclarativeGFMTable([]string{"Description", "Code", "Gross Charge", "Discounted Cash"}, f.charges.rows)
	}
	return f.sampleDoc(title, bullets, table, &f.charges)
}

// sampleDoc builds a page from a title, its facts and the table of a sample.
func (f *priceFileJSON) sampleDoc(title string, bullets []string, table string, sample *priceFileSample) *DeclarativeFormattedDoc {
	md := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		md = append(md, regulatorsHealthJoinBullets(bullets))
	}
	if table != "" {
		md = append(md, table)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: f.lastUpdated,
		Markdown:      strings.Join(md, "\n\n"),
		Records:       sample.records,
		Returned:      regulatorsHealthIntPtr(len(sample.records)),
		Truncated:     regulatorsHealthBoolPtr(sample.full()),
	}
}

func regulatorsHealthFormatCMSMRFCSV(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	if isLikelyHTMLSoft404(rawBody) {
		return nil, false
	}
	clean := strings.TrimPrefix(rawBody, "\ufeff")
	r := dsl.NewBoundedCSVReader(clean, dsl.BoundedCSVOptions{
		Comma:        ',',
		QuoteMode:    dsl.CSVQuotesLazy,
		MaxKeepCols:  1024,
		MaxCellBytes: 8192,
	})

	row0, err0 := r.Read()
	if err0 != nil || len(row0) < 2 {
		return nil, false
	}

	// CMS MRF v2/v3 CSV puts metadata headers in Row 0, metadata values in Row 1, charge headers in Row 2, and charge rows in Row 3+.
	metaHeaders := make(map[string]int, len(row0))
	for i, h := range row0 {
		metaHeaders[strings.ToLower(strings.TrimSpace(h))] = i
	}
	_, hasHospName := metaHeaders["hospital_name"]
	_, hasVersion := metaHeaders["version"]
	_, hasLastUpd := metaHeaders["last_updated_on"]

	if hasHospName || hasVersion || hasLastUpd {
		row1, err1 := r.Read()
		if err1 != nil {
			return nil, false
		}
		metaKeys := make([]string, 0, len(metaHeaders))
		for hName := range metaHeaders {
			metaKeys = append(metaKeys, hName)
		}
		sort.Strings(metaKeys)
		getMeta := func(maxLen int, keys ...string) string {
			for _, k := range keys {
				for _, hName := range metaKeys {
					idx := metaHeaders[hName]
					if (hName == k || strings.HasPrefix(hName, k+"|")) && idx < len(row1) {
						if v := regulatorsHealthPlain(row1[idx], maxLen); v != "" {
							return v
						}
					}
				}
			}
			return ""
		}

		hospName := getMeta(200, "hospital_name")
		lastUpd := getMeta(64, "last_updated_on")
		version := getMeta(32, "version")
		locName := getMeta(160, "location_name")
		hospAddr := getMeta(200, "hospital_address")
		npi := getMeta(32, "type_2_npi")
		licenseNum := getMeta(64, "license_number")

		var chargeHeaders []string
		if row2, err2 := r.Read(); err2 == nil {
			chargeHeaders = row2
		}

		var chargeRows [][]string
		var records []map[string]any
		if len(chargeHeaders) > 0 {
			chIdx := make(map[string]int, len(chargeHeaders))
			for i, h := range chargeHeaders {
				chIdx[strings.ToLower(strings.TrimSpace(h))] = i
			}
			getCell := func(row []string, maxLen int, candidates ...string) string {
				for _, c := range candidates {
					if idx, ok := chIdx[c]; ok && idx < len(row) {
						if v := regulatorsHealthPlain(row[idx], maxLen); v != "" {
							return v
						}
					}
				}
				return ""
			}
			for len(records) < regulatorsHealthMaxRecords {
				crow, cErr := r.Read()
				if cErr != nil {
					// Tolerate io.EOF or truncated quote at the 2 MiB boundary.
					break
				}
				desc := getCell(crow, 200, "description")
				code := getCell(crow, 40, "code|1", "code")
				codeType := getCell(crow, 32, "code|1|type", "code_type")
				gross := getCell(crow, 24, "standard_charge|gross", "gross_charge")
				cash := getCell(crow, 24, "standard_charge|discounted_cash", "discounted_cash")
				if desc == "" && code == "" {
					continue
				}
				records = append(records, map[string]any{
					"description":    desc,
					"code":           code,
					"codeType":       codeType,
					"grossCharge":    gross,
					"discountedCash": cash,
				})
				chargeRows = append(chargeRows, []string{
					escapeDeclMarkdownBrackets(desc),
					regulatorsHealthFirstNonEmpty(codeType+" "+code, "-"),
					gross,
					cash,
				})
			}
		}

		title := regulatorsHealthFirstNonEmpty(hospName, "Hospital Standard Charges CSV")
		var bullets []string
		if lastUpd != "" {
			bullets = append(bullets, "- **Last Updated**: "+escapeDeclMarkdownBrackets(lastUpd))
		}
		if version != "" {
			bullets = append(bullets, "- **CMS Version**: `"+sanitizeDeclInlineCodeVal(version)+"`")
		}
		if locName != "" {
			bullets = append(bullets, "- **Location**: "+escapeDeclMarkdownBrackets(locName))
		}
		if hospAddr != "" {
			bullets = append(bullets, "- **Address**: "+escapeDeclMarkdownBrackets(hospAddr))
		}
		if licenseNum != "" {
			bullets = append(bullets, "- **License**: `"+sanitizeDeclInlineCodeVal(licenseNum)+"`")
		}
		if npi != "" {
			bullets = append(bullets, "- **Type 2 NPI**: `"+sanitizeDeclInlineCodeVal(npi)+"`")
		}

		var md []string
		md = append(md, "# "+escapeDeclMarkdownBrackets(title))
		if len(bullets) > 0 {
			md = append(md, regulatorsHealthJoinBullets(bullets))
		}
		if len(chargeRows) > 0 {
			md = append(md, "## Sample Standard Charges\n\n"+formatDeclarativeGFMTable([]string{"Description", "Code", "Gross Charge", "Discounted Cash"}, chargeRows))
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: lastUpd,
			Markdown:      strings.Join(md, "\n\n"),
			Records:       records,
			Returned:      regulatorsHealthIntPtr(len(records)),
			Truncated:     regulatorsHealthBoolPtr(len(records) >= regulatorsHealthMaxRecords),
		}, true
	}

	return nil, false
}
