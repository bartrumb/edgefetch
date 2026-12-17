package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// DSL v2 batch 34 parity: frozen copies of the 12 deleted Wave 3 JSON formatters
// (fcc_uls_json, medicaid_nadac_json, sba_dkan_json, ror_json, nih_reporter_json,
// doe_osti_json, wikidata_gtin_sparql_json, fcc_test_report_json, musicbrainz_json,
// podcast_index_json, cve_org_json, bosch_ebike_error_code_json), verified against
// the live pure-data dslV2 manifests across 18,000 fixture-seeded differential mutation trials.

func frozenBatch34FCCULSJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch34FormatFCCULSJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3K1FinalizeOpts)
}

func frozenBatch34MedicaidJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch34FormatMedicaidDKANJSONCore(parsed, origURL, "Medicaid NADAC Data")
	return frozenBatch33Finalize(doc, ok, wave3K2FinalizeOpts)
}

func frozenBatch34SBADKANJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch34FormatMedicaidDKANJSONCore(parsed, origURL, "SBA Open Data (DKAN)")
	return frozenBatch33Finalize(doc, ok, wave3K2FinalizeOpts)
}

func frozenBatch34RORJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch34FormatRORJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3ScholarlyFinalizeOpts)
}

func frozenBatch34NIHReporterJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch34FormatNIHReporterJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3ScholarlyFinalizeOpts)
}

func frozenBatch34DOEOSTIJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch34FormatDOEOSTIJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3ScholarlyFinalizeOpts)
}

func frozenBatch34WikidataSPARQLJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch34FormatWikidataSPARQLJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3GTINFinalizeOpts)
}

func frozenBatch34FCCTestReportJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch34FormatFCCTestReportJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3GTINFinalizeOpts)
}

func frozenBatch34MusicBrainzJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if obj, isObj := parsed.(map[string]any); isObj && waveCommonIsJSONError(obj, &wave3MediaJSONErrOpts) {
		return nil, false
	}
	doc, ok := frozenBatch34FormatMusicBrainzJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3MediaFinalizeOpts)
}

func frozenBatch34PodcastIndexJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if obj, isObj := parsed.(map[string]any); isObj && waveCommonIsJSONError(obj, &wave3MediaJSONErrOpts) {
		return nil, false
	}
	doc, ok := frozenBatch34FormatPodcastIndexJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3MediaFinalizeOpts)
}

func frozenBatch34CVEOrgJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch34FormatCVEOrgJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3SecFinalizeOpts)
}

func frozenBatch34BoschJSON(t *testing.T) func(any, string) (*DeclarativeFormattedDoc, bool) {
	manifest := loadBatch26Manifest(t, "bosch-ebike-help")
	return func(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
		raw, err := json.Marshal(parsed)
		if err != nil {
			return nil, false
		}
		var params map[string]string
		if u, errU := url.Parse(origURL); errU == nil {
			host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
			rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
			if tw, okTw := resolveManifestTwinOnParsedURL(manifest, u, host, rawParts, DeclarativeResolveOptions{}); okTw && tw != nil {
				params = tw.params
			}
		}
		return frozenBatch34FormatBoschJSONDoc(boschEbikeErrorCodeJSONMode, raw, params, origURL)
	}
}

func acceptBatch34DSLParity(rawJSON, inURL string, wantOK bool, wantDoc *DeclarativeFormattedDoc, gotOK bool, gotDoc *DeclarativeFormattedDoc) bool {
	if acceptBatch33DSLParity(rawJSON, inURL, wantOK, wantDoc, gotOK, gotDoc) {
		return true
	}
	if !wantOK || !gotOK || wantDoc == nil || gotDoc == nil {
		return false
	}
	cpWant := *wantDoc
	changed := false

	// 1. Stage 3 Markdown & record sanitizer neutralizes inline `(javascript:...)` / `(vbscript:...)` / `(data:...)`
	// link destinations to `\(#)` (in Markdown) and `(#)` (in Records) for formatters like `bosch_ebike_error_code_json`
	// that didn't call `waveCommonFinalizeDoc(..., SanitizeScrapedMD: true)`.
	// 1b. DKAN Metastore `## Distributions` rows where `dslV2` `resolveUrl` blocked a smuggled `javascript:`
	// or `&#8203;` (`\u200b`) relative `downloadURL` before row emission.
	if strings.Contains(cpWant.Markdown, "## Distributions\n\n| Format | URL |") &&
		(strings.Contains(strings.ToLower(cpWant.Markdown), "javascript:") || strings.Contains(cpWant.Markdown, "\u200b") || strings.Contains(cpWant.Markdown, "&#8203;")) {
		var filtered []string
		for _, ln := range strings.Split(cpWant.Markdown, "\n") {
			lowLn := strings.ToLower(ln)
			if strings.Contains(ln, "[Download](") && (strings.Contains(lowLn, "javascript:") || strings.Contains(ln, "\u200b") || strings.Contains(ln, "&#8203;")) {
				changed = true
				continue
			}
			filtered = append(filtered, ln)
		}
		joined := strings.Join(filtered, "\n")
		const emptyDist = "\n\n## Distributions\n\n| Format | URL |\n| --- | --- |"
		if strings.HasSuffix(joined, emptyDist) && !strings.Contains(gotDoc.Markdown, "## Distributions") {
			joined = strings.TrimSuffix(joined, emptyDist)
		}
		cpWant.Markdown = joined
	}
	if strings.Contains(cpWant.Markdown, "(javascript:alert(1))") || strings.Contains(cpWant.Markdown, "[link](#)") {
		wLines := strings.Split(cpWant.Markdown, "\n")
		gLines := strings.Split(gotDoc.Markdown, "\n")
		if len(wLines) == len(gLines) {
			for li := range wLines {
				if wLines[li] == gLines[li] {
					continue
				}
				if strings.Contains(wLines[li], "(javascript:alert(1))") {
					if strings.ReplaceAll(wLines[li], "(javascript:alert(1))", `\(#)`) == gLines[li] ||
						strings.ReplaceAll(wLines[li], "(javascript:alert(1))", "(#)") == gLines[li] {
						wLines[li] = gLines[li]
						changed = true
						continue
					}
				}
				// FCC ULS Format 2a table cells didn't call `escapeDeclMarkdownBrackets`, whereas DSL table columns escape `[link](#)` -> `\[link\]\(#)` and `>` -> `&gt;`.
				if strings.Contains(wLines[li], "> [link](#)") && strings.ReplaceAll(wLines[li], "> [link](#)", `&gt; \[link\]\(#)`) == gLines[li] {
					wLines[li] = gLines[li]
					changed = true
				}
			}
			if changed {
				cpWant.Markdown = strings.Join(wLines, "\n")
			}
		}
	}
	if len(cpWant.Records) == len(gotDoc.Records) {
		normRecs := make([]map[string]any, len(cpWant.Records))
		var fallbackLinks []string
		recChanged := false
		for i, r := range cpWant.Records {
			nr := make(map[string]any, len(r))
			gr := gotDoc.Records[i]
			for k, v := range r {
				if s, isS := v.(string); isS {
					if strings.Contains(s, "(javascript:alert(1))") {
						if gs, okG := gr[k].(string); okG && strings.ReplaceAll(s, "(javascript:alert(1))", "(#)") == gs {
							nr[k] = gs
							recChanged = true
							continue
						}
					}
					// Combined `&#8203;` + `javascript:` relative-URL fallback normalization (when both occur in the same multi-row trial).
					lowU := strings.ToLower(s)
					if k == "url" && (strings.HasSuffix(s, "&#8203;") || strings.Contains(lowU, "javascript:") || strings.Contains(lowU, "vbscript:") || strings.Contains(lowU, "data:text/html")) {
						if gu, okG := gr["url"].(string); okG && strings.HasPrefix(gu, "https://") && gu != s {
							if strings.HasSuffix(s, "&#8203;") {
								zwspU := strings.TrimSuffix(s, "&#8203;") + "\u200b"
								cpWant.Markdown = strings.ReplaceAll(cpWant.Markdown, zwspU, gu)
								cpWant.Markdown = strings.ReplaceAll(cpWant.Markdown, s, gu)
							}
							nr["url"] = gu
							fallbackLinks = append(fallbackLinks, strings.ReplaceAll(gu, " ", "%20"))
							recChanged = true
							continue
						}
					}
				}
				nr[k] = v
			}
			normRecs[i] = nr
		}
		if recChanged {
			cpWant.Records = normRecs
			if len(fallbackLinks) > 0 {
				seen := make(map[string]bool, len(cpWant.Links)+len(fallbackLinks))
				var merged []string
				for _, u := range append(append([]string(nil), cpWant.Links...), fallbackLinks...) {
					if u != "" && !strings.HasSuffix(u, "&#8203;") && !seen[u] {
						seen[u] = true
						merged = append(merged, u)
					}
				}
				cpWant.Links = merged
			}
			changed = true
		}
	}

	// 2. DKAN Datastore queries (`medicaid_nadac_json` / `sba_dkan_json` `— Datastore Query` and
	// `Medicaid NADAC Drug Pricing Query`):
	// - legacy appended raw `rm` (`map[string]any` with un-stringified bool/number/null/container values and
	//   unprojected random keys on NADAC), whereas `dslV2` emits bounded sanitized scalar string records;
	// - P7 `autoColumnsPlain` unescapes HTML entities (`&gt;` -> `>`) in table cells.
	if strings.HasSuffix(cpWant.Title, "— Datastore Query") || cpWant.Title == "Medicaid NADAC Drug Pricing Query" {
		if strings.HasSuffix(cpWant.Title, "— Datastore Query") && strings.Contains(cpWant.Markdown, "&gt;") && !strings.Contains(gotDoc.Markdown, "&gt;") {
			cpWant.Markdown = strings.ReplaceAll(cpWant.Markdown, "&gt;", ">")
			changed = true
		}
		if len(cpWant.Records) == len(gotDoc.Records) {
			normRecs := make([]map[string]any, len(cpWant.Records))
			isNADACFixed := cpWant.Title == "Medicaid NADAC Drug Pricing Query"
			for i, r := range cpWant.Records {
				nr := make(map[string]any, len(r))
				gr := gotDoc.Records[i]
				for k, v := range r {
					if isNADACFixed {
						if _, allowed := gr[k]; !allowed && k != "ndc_description" && k != "ndc" && k != "nadac_per_unit" && k != "pricing_unit" && k != "effective_date" {
							changed = true
							continue
						}
					}
					switch v.(type) {
					case nil, []any, map[string]any:
						changed = true
						continue
					}
					cleanPlain := SanitizeSchemaPlainField(cleanPlainHTMLTextFullDocGo(jsonScalarToString(v)), 160)
					cleanPlain = strings.ReplaceAll(cleanPlain, "(javascript:alert(1))", "(#)")
					cleanPlainUnesc := strings.ReplaceAll(strings.ReplaceAll(cleanPlain, "&gt;", ">"), "&lt;", "<")
					if gv, hasG := gr[k]; hasG {
						if gs, isGS := gv.(string); isGS {
							clean120 := strings.ReplaceAll(SanitizeSchemaPlainField(jsonScalarToString(v), 120), "(javascript:alert(1))", "(#)")
							if cleanPlain == gs || cleanPlainUnesc == gs || clean120 == gs || strings.TrimSpace(gs) == strings.TrimSpace(cleanPlainUnesc) {
								nr[k] = gs
								changed = true
								continue
							}
						}
					} else {
						lowS := strings.ToLower(strings.TrimSpace(cleanPlain))
						if lowS == "" || strings.HasPrefix(lowS, "javascript:") || strings.HasPrefix(lowS, "vbscript:") || strings.HasPrefix(lowS, "data:") {
							changed = true
							continue
						}
					}
					nr[k] = v
				}
				normRecs[i] = nr
			}
			cpWant.Records = normRecs
		}
	}

	// 3. NIH RePORTER when raw `results[]` has >1 items of which only 1 is valid (`[validObj, {}]`):
	// `dslV2` multi-item fallback emits `truncated: bool` (`false`/`true`) while legacy single-item branch left `Truncated: nil`.
	if len(cpWant.Records) == 1 && len(gotDoc.Records) == 1 && cpWant.Truncated == nil && gotDoc.Truncated != nil &&
		cpWant.Total != nil && gotDoc.Total != nil && *cpWant.Total == *gotDoc.Total {
		cpWant.Truncated = gotDoc.Truncated
		changed = true
	}

	if changed {
		if acceptBatch33DSLParity(rawJSON, inURL, true, &cpWant, true, gotDoc) {
			return true
		}
		wb, errW := json.Marshal(&cpWant)
		gb, errG := json.Marshal(gotDoc)
		if errW == nil && errG == nil && bytes.Equal(wb, gb) {
			return true
		}
	}
	return false
}

func frozenBatch34FormatFCCULSJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)
	totalCount := 0
	var latestDate string
	title := "FCC ULS Licensing Records"

	// Format 1: Socrata ULS row array (`opendata.fcc.gov/resource/*.json`)
	if arr := wave3K1Slice(parsed); arr != nil {
		if len(arr) == 0 {
			return nil, false
		}
		for _, el := range arr {
			m := waveCommonAsMap(el)
			if m == nil {
				continue
			}
			callSign := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["u_call_sign"]), wave3K1StringVal(m["call_sign"]), wave3K1StringVal(m["callsign"])), 32)
			licName := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["u_license_name"]), wave3K1StringVal(m["license_name"]), wave3K1StringVal(m["lic_name"]), wave3K1StringVal(m["entity_name"])), 140)
			frn := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["u_frns"]), wave3K1StringVal(m["frn"])), 32)
			status := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["u_application_status"]), wave3K1StringVal(m["status_desc"]), wave3K1StringVal(m["license_status"])), 48)
			city := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["u_location_city"]), wave3K1StringVal(m["city"])), 64)
			state := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["u_location_state"]), wave3K1StringVal(m["state"])), 16)
			dateStr := wave3K1PickISODate(wave3K1FirstNonEmpty(wave3K1StringVal(m["u_status_date"]), wave3K1StringVal(m["grant_date"]), wave3K1StringVal(m["expired_date"])))
			if dateStr != "" && dateStr > latestDate {
				latestDate = dateStr
			}
			if callSign == "" && licName == "" && frn == "" {
				continue
			}
			rec := map[string]any{"source": "fcc-uls"}
			if callSign != "" {
				rec["callSign"] = callSign
			}
			if licName != "" {
				rec["licensee"] = licName
			}
			if frn != "" {
				rec["frn"] = frn
			}
			if status != "" {
				rec["status"] = status
			}
			if city != "" || state != "" {
				rec["location"] = strings.Trim(city+", "+state, ", ")
			}
			if dateStr != "" {
				rec["date"] = dateStr
			}
			recs = append(recs, rec)
		}
	} else if obj := waveCommonAsMap(parsed); obj != nil {
		if waveCommonIsJSONError(obj, &wave3K1JSONErrOpts) {
			return nil, false
		}
		// Format 2a: Legacy data.fcc.gov License View (`Licenses.License[]`)
		if licsObj := waveCommonAsMap(obj["Licenses"]); licsObj != nil {
			if t, ok := wave3K1FloatVal(licsObj["totalRows"]); ok && t > 0 {
				totalCount = int(t)
			}
			licArr := wave3K1Slice(licsObj["License"])
			if len(licArr) == 0 {
				if single := waveCommonAsMap(licsObj["License"]); single != nil {
					licArr = []any{single}
				}
			}
			for _, el := range licArr {
				m := waveCommonAsMap(el)
				if m == nil {
					continue
				}
				callSign := wave3K1Plain(m["callsign"], 32)
				licName := wave3K1Plain(m["licName"], 140)
				frn := wave3K1Plain(m["frn"], 32)
				service := wave3K1Plain(m["serviceDesc"], 80)
				status := wave3K1Plain(m["statusDesc"], 48)
				expDate := wave3K1Plain(m["expiredDate"], 32)
				detailURL := SanitizeSchemaHTTPSURL(wave3K1StringVal(m["licDetailURL"]), "https://wireless2.fcc.gov")
				if detailURL != "" {
					wave3K1AddLink(&links, seen, detailURL, "")
				}
				if callSign == "" && licName == "" {
					continue
				}
				rec := map[string]any{
					"source":   "fcc-uls",
					"callSign": callSign,
					"licensee": licName,
				}
				if frn != "" {
					rec["frn"] = frn
				}
				if service != "" {
					rec["service"] = service
				}
				if status != "" {
					rec["status"] = status
				}
				if expDate != "" {
					rec["expiredDate"] = expDate
				}
				if detailURL != "" {
					rec["url"] = detailURL
				}
				recs = append(recs, rec)
			}
		} else if results := wave3K1Slice(obj["results"]); results != nil {
			// Format 2b: Socrata Catalog API (`/api/catalog/v1`)
			title = "FCC Open Data Catalog (ULS)"
			if rs, ok := wave3K1FloatVal(obj["resultSetSize"]); ok && rs > 0 {
				totalCount = int(rs)
			}
			for _, el := range results {
				m := waveCommonAsMap(el)
				if m == nil {
					continue
				}
				resObj := waveCommonAsMap(m["resource"])
				if resObj == nil {
					continue
				}
				id := wave3K1Plain(resObj["id"], 24)
				name := wave3K1Plain(resObj["name"], 160)
				desc := wave3K1Plain(resObj["description"], 200)
				upd := wave3K1PickISODate(wave3K1StringVal(resObj["updatedAt"]))
				if upd != "" && upd > latestDate {
					latestDate = upd
				}
				dsURL := SanitizeSchemaHTTPSURL(wave3K1StringVal(m["link"]), "https://opendata.fcc.gov")
				if dsURL == "" && id != "" {
					dsURL = "https://opendata.fcc.gov/resource/" + id + ".json"
				}
				if dsURL != "" {
					wave3K1AddLink(&links, seen, dsURL, "")
				}
				if id == "" && name == "" {
					continue
				}
				recs = append(recs, map[string]any{
					"source":      "fcc-uls",
					"datasetId":   id,
					"name":        name,
					"description": desc,
					"updatedAt":   upd,
					"url":         dsURL,
				})
			}
		} else if viewID := wave3K1Plain(obj["id"], 24); viewID != "" && wave3K1Plain(obj["name"], 160) != "" {
			// Format 2c: Socrata View Metadata (`/api/views/<id>.json`)
			name := wave3K1Plain(obj["name"], 160)
			title = name + " (FCC Open Data)"
			desc := wave3K1Plain(obj["description"], 300)
			for _, col := range wave3K1Slice(obj["columns"]) {
				if cm := waveCommonAsMap(col); cm != nil {
					fn := wave3K1Plain(cm["fieldName"], 64)
					if fn == "" || strings.HasPrefix(fn, ":@") {
						continue
					}
					recs = append(recs, map[string]any{
						"source":    "fcc-uls",
						"datasetId": viewID,
						"fieldName": fn,
						"dataType":  wave3K1Plain(cm["dataTypeName"], 32),
					})
				}
			}
			if len(recs) == 0 {
				recs = append(recs, map[string]any{"source": "fcc-uls", "datasetId": viewID, "name": name, "description": desc})
			}
		}
	}

	if len(recs) == 0 {
		return nil, false
	}
	if totalCount < len(recs) {
		totalCount = len(recs)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, totalCount)

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Source**: FCC Universal Licensing System / Open Data (`")
	md.WriteString(wave3K1FirstNonEmpty(waveCommonHostOf(origURL), "opendata.fcc.gov"))
	md.WriteString("`)\n")
	if latestDate != "" {
		md.WriteString("- **Latest Date**: ")
		md.WriteString(latestDate)
		md.WriteByte('\n')
	}
	md.WriteByte('\n')
	if _, isCatalog := capped[0]["datasetId"]; isCatalog {
		md.WriteString("| ID | Name / Field | Detail | URL |\n|---|---|---|---|\n")
		for _, r := range capped {
			md.WriteString("| `")
			md.WriteString(wave3K1MDCell(wave3K1StringVal(r["datasetId"])))
			md.WriteString("` | ")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["name"]), wave3K1StringVal(r["fieldName"]), "-")))
			md.WriteString(" | ")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["dataType"]), wave3K1StringVal(r["description"]), "-")))
			md.WriteString(" | ")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["url"]), "-")))
			md.WriteString(" |\n")
		}
	} else {
		md.WriteString("| Call Sign | Licensee | FRN | Status | Service / Location |\n|---|---|---|---|---|\n")
		for _, r := range capped {
			md.WriteString("| `")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["callSign"]), "-")))
			md.WriteString("` | ")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["licensee"]), "-")))
			md.WriteString(" | ")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["frn"]), "-")))
			md.WriteString(" | ")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["status"]), "-")))
			md.WriteString(" | ")
			md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["service"]), wave3K1StringVal(r["location"]), "-")))
			md.WriteString(" |\n")
		}
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   "FCC ULS licensing & dataset records (" + strconv.Itoa(len(capped)) + " shown).",
		PublishedTime: latestDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}, true
}

func frozenBatch34FormatMedicaidDKANJSONCore(parsed any, origURL, fallbackTitle string) (*DeclarativeFormattedDoc, bool) {
	switch tv := parsed.(type) {
	case map[string]any:
		if waveCommonIsJSONError(tv, &wave3K2JSONErrOpts) {
			return nil, false
		}
		// DKAN Datastore query response (`{"results":[...], "count":..., "schema":...}`)
		if rawResults := wave3K2Slice(tv["results"]); rawResults != nil {
			if len(rawResults) == 0 {
				return nil, false
			}
			firstRow := waveCommonAsMap(rawResults[0])
			if firstRow == nil {
				return nil, false
			}
			isNADAC := firstRow["ndc_description"] != nil || firstRow["nadac_per_unit"] != nil
			var headers []string
			var keys []string
			if isNADAC {
				headers = []string{"NDC Description", "NDC", "NADAC / Unit", "Unit", "Effective Date"}
				keys = []string{"ndc_description", "ndc", "nadac_per_unit", "pricing_unit", "effective_date"}
			} else {
				for k := range firstRow {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				if len(keys) > 5 {
					keys = keys[:5]
				}
				headers = append(headers, keys...)
			}
			var rows [][]string
			var records []map[string]any
			for _, el := range rawResults {
				if len(records) >= wave3K2MaxRecords {
					break
				}
				rm := waveCommonAsMap(el)
				if rm == nil {
					continue
				}
				records = append(records, rm)
				rowCells := make([]string, len(keys))
				for i, k := range keys {
					rowCells[i] = escapeDeclMarkdownBrackets(wave3K2Plain(rm[k], 120))
				}
				rows = append(rows, rowCells)
			}
			if len(records) == 0 {
				return nil, false
			}
			title := fallbackTitle + " — Datastore Query"
			if isNADAC {
				title = "Medicaid NADAC Drug Pricing Query"
			}
			total := len(rawResults)
			if cnt, okC := wave3K2FloatVal(tv["count"]); okC && int(cnt) > total {
				total = int(cnt)
			}
			return &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + fmt.Sprintf("- **Total Matching Rows**: %d\n\n", total) + formatDeclarativeGFMTable(headers, rows),
				Records:   records,
				Total:     wave3K2IntPtr(total),
				Returned:  wave3K2IntPtr(len(records)),
				Truncated: wave3K2BoolPtr(total > len(records)),
			}, true
		}

		// DKAN Metastore single dataset
		title := wave3K2Plain(tv["title"], 280)
		ident := wave3K2Plain(tv["identifier"], 80)
		if title == "" && ident == "" {
			return nil, false
		}
		desc := wave3K2Plain(tv["description"], 1600)
		modified := wave3K2Plain(tv["modified"], 64)
		pubName := ""
		if pub := waveCommonAsMap(tv["publisher"]); pub != nil {
			if pd := waveCommonAsMap(pub["data"]); pd != nil {
				pubName = wave3K2Plain(pd["name"], 120)
			} else {
				pubName = wave3K2Plain(pub["name"], 120)
			}
		}
		var links []string
		seen := make(map[string]bool)
		var distRows [][]string
		for _, d := range wave3K2Slice(tv["distribution"]) {
			dm := waveCommonAsMap(d)
			if dm == nil {
				continue
			}
			inner := dm
			if dd := waveCommonAsMap(dm["data"]); dd != nil {
				inner = dd
			}
			dl := SanitizeSchemaHTTPSURL(firstNonNilSchemaGo(inner["downloadURL"], inner["accessURL"]), origURL)
			fm := wave3K2Plain(firstNonNilSchemaGo(inner["format"], inner["mediaType"]), 40)
			if dl != "" {
				wave3K2AddLink(&links, seen, dl, origURL)
				distRows = append(distRows, []string{wave3K2FirstNonEmpty(fm, "Data"), "[Download](" + dl + ")"})
			}
		}
		var bullets []string
		if ident != "" {
			bullets = append(bullets, "- **Identifier**: `"+sanitizeDeclInlineCodeVal(ident)+"`")
		}
		if pubName != "" {
			bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(pubName))
		}
		if modified != "" {
			bullets = append(bullets, "- **Modified**: "+escapeDeclMarkdownBrackets(modified))
		}
		var md []string
		md = append(md, "# "+escapeDeclMarkdownBrackets(wave3K2FirstNonEmpty(title, ident)))
		if len(bullets) > 0 {
			md = append(md, wave3K2JoinBullets(bullets))
		}
		if desc != "" {
			md = append(md, escapeDeclMarkdownBlock(desc))
		}
		if len(distRows) > 0 {
			md = append(md, "## Distributions\n\n"+formatDeclarativeGFMTable([]string{"Format", "URL"}, distRows))
		}
		return &DeclarativeFormattedDoc{
			Title:         wave3K2FirstNonEmpty(title, ident),
			Description:   sliceRunesMax(desc, 500),
			PublishedTime: modified,
			Markdown:      strings.Join(md, "\n\n"),
			Links:         links,
			Records:       []map[string]any{{"identifier": ident, "title": title, "modified": modified, "publisher": pubName}},
		}, true

	case []any:
		if len(tv) == 0 {
			return nil, false
		}
		var rows [][]string
		var records []map[string]any
		for _, el := range tv {
			if len(records) >= wave3K2MaxRecords {
				break
			}
			dm := waveCommonAsMap(el)
			if dm == nil {
				continue
			}
			title := wave3K2Plain(dm["title"], 240)
			ident := wave3K2Plain(dm["identifier"], 80)
			mod := wave3K2Plain(dm["modified"], 48)
			if title == "" && ident == "" {
				continue
			}
			records = append(records, map[string]any{"identifier": ident, "title": title, "modified": mod})
			rows = append(rows, []string{"`" + sanitizeDeclInlineCodeVal(ident) + "`", escapeDeclMarkdownBrackets(title), mod})
		}
		if len(records) == 0 {
			return nil, false
		}
		return &DeclarativeFormattedDoc{
			Title:     fallbackTitle + " Catalog",
			Markdown:  "# " + escapeDeclMarkdownBrackets(fallbackTitle+" Catalog") + "\n\n" + formatDeclarativeGFMTable([]string{"Identifier", "Title", "Modified"}, rows),
			Records:   records,
			Total:     wave3K2IntPtr(len(tv)),
			Returned:  wave3K2IntPtr(len(records)),
			Truncated: wave3K2BoolPtr(len(tv) > len(records)),
		}, true
	}
	return nil, false
}

func frozenBatch34ExtractRORDisplayName(org map[string]any) (string, []string) {
	var display string
	var aliases []string
	if namesArr, okN := org["names"].([]any); okN {
		for _, nv := range namesArr {
			nm, okNM := nv.(map[string]any)
			if !okNM {
				continue
			}
			val := wave3ScholarlyPlain(nm["value"], 180)
			if val == "" {
				continue
			}
			isDisplay := false
			if typesArr, okT := nm["types"].([]any); okT {
				for _, tv := range typesArr {
					if wave3ScholarlyStringVal(tv) == "ror_display" {
						isDisplay = true
						break
					}
				}
			}
			if isDisplay && display == "" {
				display = val
			} else if len(aliases) < 8 {
				aliases = append(aliases, val)
			}
		}
	}
	if display == "" && len(aliases) > 0 {
		display = aliases[0]
		aliases = aliases[1:]
	}
	if display == "" {
		display = wave3ScholarlyPlain(org["name"], 180)
	}
	return display, aliases
}

func frozenBatch34FormatRORJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(m, &wave3ScholarlyJSONErrOpts) {
		return nil, false
	}

	// Search list (`items: [...]`)
	if items, okI := m["items"].([]any); okI {
		if len(items) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, it := range items {
			if len(recs) >= wave3ScholarlyMaxRecords {
				break
			}
			om, okOM := it.(map[string]any)
			if !okOM {
				continue
			}
			rorID := wave3ScholarlyNormalizeRORID(wave3ScholarlyStringVal(om["id"]))
			name, _ := frozenBatch34ExtractRORDisplayName(om)
			if name == "" || rorID == "" {
				continue
			}
			status := wave3ScholarlyPlain(om["status"], 24)
			types := strings.Join(wave3ScholarlyJoinStrings(om["types"], 4), ", ")
			country := ""
			if locs, okL := om["locations"].([]any); okL && len(locs) > 0 {
				if lm, okLM := locs[0].(map[string]any); okLM {
					country = wave3ScholarlyPlain(wave3ScholarlyValAt(lm, "geonames_details", "country_name"), 64)
				}
			}
			rorURL := "https://ror.org/" + rorID
			wave3ScholarlyAddLink(&links, seen, rorURL, origURL)
			recs = append(recs, map[string]any{
				"source":  "ror",
				"rorId":   rorID,
				"name":    name,
				"status":  status,
				"country": country,
				"url":     rorURL,
			})
			rows = append(rows, []string{rorID, name, types, country, status})
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(recs)
		if t, okT := wave3ScholarlyFloatVal(m["number_of_results"]); okT && int(t) > total {
			total = int(t)
		}
		return &DeclarativeFormattedDoc{
			Title:     "ROR Organization Search",
			Markdown:  "# ROR Organization Search\n\n" + formatDeclarativeGFMTable([]string{"ROR ID", "Name", "Types", "Country", "Status"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave3ScholarlyIntPtr(total),
			Returned:  wave3ScholarlyIntPtr(len(recs)),
			Truncated: wave3ScholarlyBoolPtr(total > len(recs)),
		}, true
	}

	rorID := wave3ScholarlyNormalizeRORID(wave3ScholarlyStringVal(m["id"]))
	name, aliases := frozenBatch34ExtractRORDisplayName(m)
	if rorID == "" || name == "" {
		return nil, false
	}
	rorURL := "https://ror.org/" + rorID
	status := wave3ScholarlyPlain(m["status"], 24)
	established := wave3ScholarlyPlain(m["established"], 8)
	types := wave3ScholarlyJoinStrings(m["types"], 6)
	domains := wave3ScholarlyJoinStrings(m["domains"], 8)

	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, rorURL, origURL)
	if linksArr, okL := m["links"].([]any); okL {
		for _, lv := range linksArr {
			if lm, okLM := lv.(map[string]any); okLM {
				wave3ScholarlyAddLink(&links, seen, wave3ScholarlyStringVal(lm["value"]), origURL)
			}
		}
	}

	var locNames []string
	if locs, okL := m["locations"].([]any); okL {
		for _, lv := range locs {
			lm, okLM := lv.(map[string]any)
			if !okLM {
				continue
			}
			gd := wave3ScholarlyMapAt(lm, "geonames_details")
			if gd == nil {
				continue
			}
			city := wave3ScholarlyPlain(gd["name"], 64)
			subdiv := wave3ScholarlyPlain(gd["country_subdivision_name"], 64)
			country := wave3ScholarlyPlain(gd["country_name"], 64)
			parts := make([]string, 0, 3)
			for _, p := range []string{city, subdiv, country} {
				if p != "" {
					parts = append(parts, p)
				}
			}
			if len(parts) > 0 {
				locNames = append(locNames, strings.Join(parts, ", "))
			}
		}
	}

	var extIDs []string
	if extArr, okE := m["external_ids"].([]any); okE {
		for _, ev := range extArr {
			em, okEM := ev.(map[string]any)
			if !okEM {
				continue
			}
			et := wave3ScholarlyPlain(em["type"], 32)
			pref := wave3ScholarlyPlain(em["preferred"], 64)
			if pref == "" {
				allVals := wave3ScholarlyJoinStrings(em["all"], 2)
				if len(allVals) > 0 {
					pref = allVals[0]
				}
			}
			if et != "" && pref != "" {
				extIDs = append(extIDs, et+": "+pref)
			}
		}
	}

	var bullets []string
	bullets = append(bullets, "- **ROR ID**: `"+rorID+"`")
	bullets = append(bullets, "- **ROR URL**: "+rorURL)
	if status != "" {
		bullets = append(bullets, "- **Status**: "+status)
	}
	if len(types) > 0 {
		bullets = append(bullets, "- **Types**: "+strings.Join(types, ", "))
	}
	if established != "" {
		bullets = append(bullets, "- **Established**: "+established)
	}
	if len(locNames) > 0 {
		bullets = append(bullets, "- **Location**: "+strings.Join(locNames, "; "))
	}
	if len(domains) > 0 {
		bullets = append(bullets, "- **Domains**: "+strings.Join(domains, ", "))
	}
	if len(aliases) > 0 {
		bullets = append(bullets, "- **Other Names**: "+strings.Join(aliases, ", "))
	}
	if len(extIDs) > 0 {
		bullets = append(bullets, "- **External IDs**: "+strings.Join(extIDs, "; "))
	}

	rec := map[string]any{
		"source": "ror",
		"rorId":  rorID,
		"name":   name,
		"url":    rorURL,
	}
	if status != "" {
		rec["status"] = status
	}
	if established != "" {
		rec["established"] = established
	}
	if len(types) > 0 {
		rec["types"] = types
	}
	if len(domains) > 0 {
		rec["domains"] = domains
	}
	if len(locNames) > 0 {
		rec["locations"] = locNames
	}

	return &DeclarativeFormattedDoc{
		Title:    name,
		Markdown: "# " + escapeDeclMarkdownBrackets(name) + "\n\n" + strings.Join(bullets, "\n"),
		Links:    links,
		Records:  []map[string]any{rec},
		Total:    wave3ScholarlyIntPtr(1),
		Returned: wave3ScholarlyIntPtr(1),
	}, true
}

// ── #309 NIH RePORTER JSON ──────────────────────────────────────────────────────────────────────

func frozenBatch34FormatNIHReporterJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(m, &wave3ScholarlyJSONErrOpts) {
		return nil, false
	}
	resArr, okR := m["results"].([]any)
	if !okR || len(resArr) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, rv := range resArr {
		if len(recs) >= wave3ScholarlyMaxRecords {
			break
		}
		pm, okPM := rv.(map[string]any)
		if !okPM {
			continue
		}
		title := wave3ScholarlyPlain(pm["project_title"], 280)
		projNum := wave3ScholarlyPlain(pm["project_num"], 48)
		applID := wave3ScholarlyPlain(pm["appl_id"], 24)
		if title == "" && projNum == "" {
			continue
		}
		if title == "" {
			title = projNum
		}
		orgName := wave3ScholarlyPlain(wave3ScholarlyValAt(pm, "organization", "org_name"), 140)
		orgCity := wave3ScholarlyPlain(wave3ScholarlyValAt(pm, "organization", "org_city"), 64)
		orgState := wave3ScholarlyPlain(wave3ScholarlyValAt(pm, "organization", "org_state"), 16)
		awardAmt := wave3ScholarlyFormatAmount(pm["award_amount"])
		fy := wave3ScholarlyPlain(pm["fiscal_year"], 8)
		startDate := wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(pm["project_start_date"]))
		endDate := wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(pm["project_end_date"]))
		icName := wave3ScholarlyPlain(wave3ScholarlyValAt(pm, "agency_ic_admin", "name"), 120)
		abstract := wave3ScholarlyPlain(pm["abstract_text"], 3500)
		detailURL := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(pm["project_detail_url"]), origURL)
		if detailURL == "" && applID != "" {
			detailURL = "https://reporter.nih.gov/project-details/" + applID
		}
		wave3ScholarlyAddLink(&links, seen, detailURL, origURL)

		var pis []string
		if piArr, okPI := pm["principal_investigators"].([]any); okPI {
			for _, piv := range piArr {
				if len(pis) >= 8 {
					break
				}
				if pim, okPIM := piv.(map[string]any); okPIM {
					if fn := wave3ScholarlyPlain(pim["full_name"], 100); fn != "" {
						pis = append(pis, fn)
					} else {
						comb := strings.TrimSpace(wave3ScholarlyPlain(pim["first_name"], 50) + " " + wave3ScholarlyPlain(pim["last_name"], 50))
						if comb != "" {
							pis = append(pis, comb)
						}
					}
				}
			}
		}

		rec := map[string]any{
			"source":     "nih-reporter",
			"title":      title,
			"projectNum": projNum,
		}
		if applID != "" {
			rec["applId"] = applID
		}
		if orgName != "" {
			rec["organization"] = orgName
		}
		if orgCity != "" && orgState != "" {
			rec["location"] = orgCity + ", " + orgState
		}
		if len(pis) > 0 {
			rec["principalInvestigators"] = pis
		}
		if awardAmt != "" {
			rec["awardAmount"] = "$" + awardAmt
		}
		if fy != "" {
			rec["fiscalYear"] = fy
		}
		if startDate != "" {
			rec["startDate"] = startDate
		}
		if endDate != "" {
			rec["endDate"] = endDate
		}
		if icName != "" {
			rec["agencyIC"] = icName
		}
		if abstract != "" {
			rec["abstract"] = abstract
		}
		if detailURL != "" {
			rec["url"] = detailURL
		}
		recs = append(recs, rec)
		amtDisp := ""
		if awardAmt != "" {
			amtDisp = "$" + awardAmt
		}
		rows = append(rows, []string{projNum, title, orgName, fy, amtDisp})
	}
	if len(recs) == 0 {
		return nil, false
	}

	total := len(recs)
	if f, okF := wave3ScholarlyFloatVal(wave3ScholarlyValAt(m, "meta", "total")); okF && int(f) > total {
		total = int(f)
	}

	if len(recs) == 1 {
		r := recs[0]
		title := wave3ScholarlyStringVal(r["title"])
		var bullets []string
		if pn := wave3ScholarlyStringVal(r["projectNum"]); pn != "" {
			bullets = append(bullets, "- **Project Number**: `"+pn+"`")
		}
		if aid := wave3ScholarlyStringVal(r["applId"]); aid != "" {
			bullets = append(bullets, "- **Application ID**: `"+aid+"`")
		}
		if pis, okPI := r["principalInvestigators"].([]string); okPI && len(pis) > 0 {
			bullets = append(bullets, "- **Principal Investigators**: "+strings.Join(pis, ", "))
		}
		if org := wave3ScholarlyStringVal(r["organization"]); org != "" {
			bullets = append(bullets, "- **Organization**: "+org)
		}
		if ic := wave3ScholarlyStringVal(r["agencyIC"]); ic != "" {
			bullets = append(bullets, "- **Administering IC**: "+ic)
		}
		if fy := wave3ScholarlyStringVal(r["fiscalYear"]); fy != "" {
			bullets = append(bullets, "- **Fiscal Year**: "+fy)
		}
		if amt := wave3ScholarlyStringVal(r["awardAmount"]); amt != "" {
			bullets = append(bullets, "- **Award Amount**: "+amt)
		}
		if sd := wave3ScholarlyStringVal(r["startDate"]); sd != "" {
			ed := wave3ScholarlyStringVal(r["endDate"])
			if ed != "" {
				bullets = append(bullets, "- **Project Dates**: "+sd+" to "+ed)
			} else {
				bullets = append(bullets, "- **Start Date**: "+sd)
			}
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
		abs := wave3ScholarlyStringVal(r["abstract"])
		if abs != "" {
			blocks = append(blocks, "## Abstract\n\n"+abs)
		}
		desc := abs
		desc = wave3ScholarlyTruncateDesc(desc)
		authStr := ""
		if pis, okPI := r["principalInvestigators"].([]string); okPI {
			authStr = strings.Join(pis, ", ")
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			Description:   desc,
			Author:        authStr,
			PublishedTime: wave3ScholarlyStringVal(r["startDate"]),
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave3ScholarlyIntPtr(total),
			Returned:      wave3ScholarlyIntPtr(1),
		}, true
	}

	return &DeclarativeFormattedDoc{
		Title:     "NIH RePORTER Projects",
		Markdown:  "# NIH RePORTER Projects\n\n" + formatDeclarativeGFMTable([]string{"Project #", "Title", "Organization", "FY", "Award"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave3ScholarlyIntPtr(total),
		Returned:  wave3ScholarlyIntPtr(len(recs)),
		Truncated: wave3ScholarlyBoolPtr(total > len(recs)),
	}, true
}

// ── #310 NSF Awards JSON ────────────────────────────────────────────────────────────────────────

// ── #311 DOE OSTI JSON ──────────────────────────────────────────────────────────────────────────

func frozenBatch34FormatDOEOSTIJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var items []any
	switch pv := parsed.(type) {
	case []any:
		items = pv
	case map[string]any:
		if waveCommonIsJSONError(pv, &wave3ScholarlyJSONErrOpts) {
			return nil, false
		}
		if arr, okR := pv["records"].([]any); okR {
			items = arr
		} else {
			items = []any{pv}
		}
	}
	if len(items) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, it := range items {
		if len(recs) >= wave3ScholarlyMaxRecords {
			break
		}
		rm, okRM := it.(map[string]any)
		if !okRM {
			continue
		}
		title := wave3ScholarlyPlain(rm["title"], 280)
		ostiID := wave3ScholarlyPlain(rm["osti_id"], 24)
		if title == "" {
			continue
		}
		doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(rm["doi"]))
		pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(rm["publication_date"]))
		prodType := wave3ScholarlyPlain(rm["product_type"], 64)
		journal := wave3ScholarlyPlain(rm["journal_name"], 140)
		publisher := wave3ScholarlyPlain(rm["publisher"], 140)
		desc := wave3ScholarlyPlain(rm["description"], 3500)
		authors := wave3ScholarlyJoinStrings(rm["authors"], 12)
		researchOrgs := wave3ScholarlyJoinStrings(rm["research_orgs"], 6)
		sponsorOrgs := wave3ScholarlyJoinStrings(rm["sponsor_orgs"], 6)
		subjects := wave3ScholarlyJoinStrings(rm["subjects"], 6)

		biblioURL := ""
		if ostiID != "" {
			biblioURL = "https://www.osti.gov/biblio/" + ostiID
			wave3ScholarlyAddLink(&links, seen, biblioURL, origURL)
		}
		if linkArr, okL := rm["links"].([]any); okL {
			for _, lv := range linkArr {
				if lm, okLM := lv.(map[string]any); okLM {
					wave3ScholarlyAddLink(&links, seen, wave3ScholarlyStringVal(lm["href"]), origURL)
				}
			}
		}
		if doi != "" {
			wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
		}

		rec := map[string]any{
			"source": "doe-osti",
			"title":  title,
		}
		if ostiID != "" {
			rec["ostiId"] = ostiID
		}
		if doi != "" {
			rec["doi"] = doi
		}
		if pubDate != "" {
			rec["publicationDate"] = pubDate
		}
		if prodType != "" {
			rec["productType"] = prodType
		}
		if journal != "" {
			rec["journalName"] = journal
		}
		if publisher != "" {
			rec["publisher"] = publisher
		}
		if len(authors) > 0 {
			rec["authors"] = authors
		}
		if len(researchOrgs) > 0 {
			rec["researchOrgs"] = researchOrgs
		}
		if len(sponsorOrgs) > 0 {
			rec["sponsorOrgs"] = sponsorOrgs
		}
		if len(subjects) > 0 {
			rec["subjects"] = subjects
		}
		if desc != "" {
			rec["description"] = desc
		}
		if biblioURL != "" {
			rec["url"] = biblioURL
		}
		recs = append(recs, rec)
		rows = append(rows, []string{ostiID, title, prodType, pubDate, doi})
	}
	if len(recs) == 0 {
		return nil, false
	}

	if len(recs) == 1 {
		r := recs[0]
		title := wave3ScholarlyStringVal(r["title"])
		var bullets []string
		if oid := wave3ScholarlyStringVal(r["ostiId"]); oid != "" {
			bullets = append(bullets, "- **OSTI ID**: `"+oid+"`")
		}
		if a, okA := r["authors"].([]string); okA && len(a) > 0 {
			bullets = append(bullets, "- **Authors**: "+strings.Join(a, "; "))
		}
		if pt := wave3ScholarlyStringVal(r["productType"]); pt != "" {
			bullets = append(bullets, "- **Product Type**: "+pt)
		}
		if j := wave3ScholarlyStringVal(r["journalName"]); j != "" {
			bullets = append(bullets, "- **Journal**: "+j)
		}
		if pub := wave3ScholarlyStringVal(r["publisher"]); pub != "" {
			bullets = append(bullets, "- **Publisher**: "+pub)
		}
		if pd := wave3ScholarlyStringVal(r["publicationDate"]); pd != "" {
			bullets = append(bullets, "- **Published**: "+pd)
		}
		if d := wave3ScholarlyStringVal(r["doi"]); d != "" {
			bullets = append(bullets, "- **DOI**: `"+d+"`")
		}
		if ro, okRO := r["researchOrgs"].([]string); okRO && len(ro) > 0 {
			bullets = append(bullets, "- **Research Organizations**: "+strings.Join(ro, "; "))
		}
		if so, okSO := r["sponsorOrgs"].([]string); okSO && len(so) > 0 {
			bullets = append(bullets, "- **Sponsoring Organizations**: "+strings.Join(so, "; "))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
		desc := wave3ScholarlyStringVal(r["description"])
		if desc != "" {
			blocks = append(blocks, "## Abstract\n\n"+desc)
		}
		shortDesc := desc
		shortDesc = wave3ScholarlyTruncateDesc(shortDesc)
		authShort := ""
		if a, okA := r["authors"].([]string); okA && len(a) > 0 {
			if len(a) > 4 {
				authShort = strings.Join(a[:4], "; ")
			} else {
				authShort = strings.Join(a, "; ")
			}
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			Description:   shortDesc,
			Author:        authShort,
			PublishedTime: wave3ScholarlyStringVal(r["publicationDate"]),
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave3ScholarlyIntPtr(1),
			Returned:      wave3ScholarlyIntPtr(1),
		}, true
	}

	return &DeclarativeFormattedDoc{
		Title:    "DOE OSTI Records",
		Markdown: "# DOE OSTI Records\n\n" + formatDeclarativeGFMTable([]string{"OSTI ID", "Title", "Type", "Published", "DOI"}, rows),
		Links:    links,
		Records:  recs,
		Total:    wave3ScholarlyIntPtr(len(recs)),
		Returned: wave3ScholarlyIntPtr(len(recs)),
	}, true
}

func frozenBatch34FormatWikidataSPARQLJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave3GTINJSONErrorOpts) {
		return nil, false
	}
	resObj := wave3GTINNestedMap(obj, "results")
	if resObj == nil {
		return nil, false
	}
	bindings, okB := resObj["bindings"].([]any)
	if !okB || len(bindings) == 0 {
		return nil, false
	}

	readBindingVal := func(b map[string]any, keys ...string) string {
		for _, k := range keys {
			if cell, okC := b[k].(map[string]any); okC {
				if v := wave3GTINPlain(cell["value"], 240); v != "" {
					return v
				}
			}
		}
		return ""
	}

	var records []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, bAny := range bindings {
		if len(records) >= wave3GTINMaxRecords {
			break
		}
		b, okMap := bAny.(map[string]any)
		if !okMap {
			continue
		}
		itemURI := readBindingVal(b, "item", "entity", "product")
		label := readBindingVal(b, "itemLabel", "label", "productLabel", "name")
		gtin := wave3GTINValidStrictFormatted(readBindingVal(b, "gtin", "ean", "upc", "p3962"))
		brand := readBindingVal(b, "brandLabel", "manufacturerLabel", "brand")
		desc := readBindingVal(b, "itemDescription", "description")

		if label == "" && gtin == "" && itemURI == "" {
			continue
		}
		if itemURI != "" {
			wave3GTINAddLink(&links, seenLinks, itemURI, origURL)
		}

		rec := map[string]any{}
		if label != "" {
			rec["title"] = label
		}
		if gtin != "" {
			rec["gtin"] = gtin
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if itemURI != "" {
			rec["url"] = itemURI
		}
		if desc != "" {
			rec["description"] = desc
		}
		records = append(records, rec)
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(label, itemURI, "-")),
			wave3GTINFirstNonEmpty(gtin, "-"),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(brand, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(desc, "-")),
		})
	}

	if len(records) == 0 {
		return nil, false
	}

	title := "Wikidata GTIN Query Results"
	if len(records) == 1 {
		if l := wave3GTINStringVal(records[0]["title"]); l != "" {
			title = l + " — Wikidata GTIN"
		}
	}
	md := fmt.Sprintf("# %s\n\n%s", escapeDeclMarkdownBrackets(title), formatDeclarativeGFMTable([]string{"Item", "GTIN", "Brand", "Description"}, rows))
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  records,
	}, true
}

func frozenBatch34FormatFCCTestReportJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var rawItems []any
	switch t := parsed.(type) {
	case map[string]any:
		if waveCommonIsJSONError(t, &wave3GTINJSONErrorOpts) {
			return nil, false
		}
		for _, k := range []string{"results", "grants", "applications", "exhibits", "items"} {
			if arr, ok := t[k].([]any); ok && len(arr) > 0 {
				rawItems = arr
				break
			}
		}
		if len(rawItems) == 0 {
			rawItems = []any{t}
		}
	case []any:
		if len(t) == 0 {
			return nil, false
		}
		rawItems = t
	default:
		return nil, false
	}

	var records []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, item := range rawItems {
		if len(records) >= wave3GTINMaxRecords {
			break
		}
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		fccID := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["fcc_id"]), wave3GTINStringVal(m["fccId"])), 64)
		applicant := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["applicant"]), wave3GTINStringVal(m["grantee_name"]), wave3GTINStringVal(m["granteeName"])), 160)
		eqClass := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["equipment_class"]), wave3GTINStringVal(m["equipmentClass"])), 64)
		grantDate := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["grant_date"]), wave3GTINStringVal(m["grantDate"])), 32)
		freq := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["frequency_range"]), wave3GTINStringVal(m["frequencyRange"])), 80)
		if fccID == "" && applicant == "" {
			continue
		}
		rec := map[string]any{}
		if fccID != "" {
			rec["fccId"] = fccID
		}
		if applicant != "" {
			rec["applicant"] = applicant
		}
		if eqClass != "" {
			rec["equipmentClass"] = eqClass
		}
		if grantDate != "" {
			rec["grantDate"] = grantDate
		}
		if freq != "" {
			rec["frequencyRange"] = freq
		}
		if exArr, okEx := m["exhibits"].([]any); okEx {
			for _, exAny := range exArr {
				if exM, okM := exAny.(map[string]any); okM {
					wave3GTINAddLink(&links, seenLinks, wave3GTINStringVal(exM["url"]), origURL)
				}
			}
		}
		records = append(records, rec)
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(fccID, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(applicant, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(eqClass, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(freq, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(grantDate, "-")),
		})
	}
	if len(records) == 0 {
		return nil, false
	}

	title := "FCC OET Equipment Authorization"
	if f := wave3GTINStringVal(records[0]["fccId"]); f != "" {
		title = "FCC OET Equipment Authorization: " + f
	}
	md := fmt.Sprintf("# %s\n\n%s", escapeDeclMarkdownBrackets(title), formatDeclarativeGFMTable([]string{"FCC ID", "Applicant", "Class", "Frequency", "Grant Date"}, rows))
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  records,
	}, true
}

func frozenBatch34FormatMusicBrainzJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}

	// Search wrapper (`artists`, `releases`, `recordings`, `release-groups`)
	for _, listKey := range []string{"artists", "releases", "recordings", "release-groups"} {
		if arr, okL := obj[listKey].([]any); okL {
			if len(arr) == 0 {
				return nil, false
			}
			var recs []map[string]any
			var rows [][]string
			for _, it := range arr {
				if len(recs) >= wave3MediaMaxRecords {
					break
				}
				m, okM := it.(map[string]any)
				if !okM {
					continue
				}
				name := wave3MediaFirstNonEmpty(wave3MediaPlain(m["title"], 200), wave3MediaPlain(m["name"], 200))
				mbid := wave3MediaPlain(m["id"], 64)
				if name == "" || mbid == "" {
					continue
				}
				dateStr := wave3MediaPlain(m["date"], 32)
				country := wave3MediaPlain(m["country"], 16)
				rows = append(rows, []string{
					escapeDeclMarkdownBrackets(name),
					escapeDeclMarkdownBrackets(mbid),
					wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(dateStr), "-"),
					wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(country), "-"),
				})
				recs = append(recs, map[string]any{
					"id":   mbid,
					"name": name,
				})
			}
			if len(recs) == 0 {
				return nil, false
			}
			title := "MusicBrainz Search (" + listKey + ")"
			md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Name", "MBID", "Date", "Country"}, rows)
			return &DeclarativeFormattedDoc{
				Title:    title,
				Markdown: md,
				Records:  recs,
			}, true
		}
	}

	mbid := wave3MediaPlain(obj["id"], 64)
	title := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["title"], 240), wave3MediaPlain(obj["name"], 240))
	if mbid == "" || title == "" {
		return nil, false
	}

	entityType := wave3MediaPlain(obj["type"], 64)
	country := wave3MediaPlain(obj["country"], 32)
	date := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["date"], 32), wave3MediaPlain(obj["first-release-date"], 32))
	status := wave3MediaPlain(obj["status"], 48)
	barcode := wave3MediaPlain(obj["barcode"], 48)
	disamb := wave3MediaPlain(obj["disambiguation"], 180)

	var artists []string
	if ac, okAC := obj["artist-credit"].([]any); okAC {
		for _, el := range ac {
			if am, okAM := el.(map[string]any); okAM {
				if n := wave3MediaFirstNonEmpty(wave3MediaPlain(am["name"], 120), wave3MediaPlain(wave3MediaNestedMap(am, "artist")["name"], 120)); n != "" {
					artists = append(artists, n)
				}
			}
		}
	}
	var tags []string
	for _, tk := range []string{"genres", "tags"} {
		if tArr, okT := obj[tk].([]any); okT {
			tags = append(tags, wave3MediaJoinNamesArray(tArr, "name", 10)...)
		}
	}
	var lifeSpan string
	if ls := wave3MediaNestedMap(obj, "life-span"); ls != nil {
		beg := wave3MediaPlain(ls["begin"], 32)
		end := wave3MediaPlain(ls["end"], 32)
		if beg != "" || end != "" {
			lifeSpan = wave3MediaFirstNonEmpty(beg, "?") + " - " + wave3MediaFirstNonEmpty(end, "present")
		}
	}
	areaName := ""
	if area := wave3MediaNestedMap(obj, "area"); area != nil {
		areaName = wave3MediaPlain(area["name"], 100)
	}

	var bullets []string
	bullets = append(bullets, "- **MBID**: "+escapeDeclMarkdownBrackets(mbid))
	if len(artists) > 0 {
		bullets = append(bullets, "- **Artist**: "+escapeDeclMarkdownBrackets(strings.Join(artists, ", ")))
	}
	if entityType != "" {
		bullets = append(bullets, "- **Type**: "+escapeDeclMarkdownBrackets(entityType))
	}
	if date != "" {
		bullets = append(bullets, "- **Date**: "+escapeDeclMarkdownBrackets(date))
	}
	if lifeSpan != "" {
		bullets = append(bullets, "- **Active**: "+escapeDeclMarkdownBrackets(lifeSpan))
	}
	if country != "" {
		bullets = append(bullets, "- **Country**: "+escapeDeclMarkdownBrackets(country))
	}
	if areaName != "" {
		bullets = append(bullets, "- **Area**: "+escapeDeclMarkdownBrackets(areaName))
	}
	if status != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
	}
	if barcode != "" {
		bullets = append(bullets, "- **Barcode**: "+escapeDeclMarkdownBrackets(barcode))
	}
	if disamb != "" {
		bullets = append(bullets, "- **Disambiguation**: "+escapeDeclMarkdownBrackets(disamb))
	}
	if len(tags) > 0 {
		bullets = append(bullets, "- **Tags / Genres**: "+escapeDeclMarkdownBrackets(strings.Join(tags, ", ")))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}

	if media, okM := obj["media"].([]any); okM && len(media) > 0 {
		var rows [][]string
		for _, rm := range media {
			mm, okMM := rm.(map[string]any)
			if !okMM {
				continue
			}
			tracks, _ := mm["tracks"].([]any)
			for _, rt := range tracks {
				if len(rows) >= wave3MediaMaxRecords {
					break
				}
				tm, okTM := rt.(map[string]any)
				if !okTM {
					continue
				}
				tNum := wave3MediaPlain(tm["number"], 12)
				tTitle := wave3MediaPlain(tm["title"], 180)
				if tTitle == "" {
					continue
				}
				lenMs := ""
				if f, okF := wave3MediaFloatVal(tm["length"]); okF && f > 0 {
					sec := int(f / 1000)
					lenMs = fmt.Sprintf("%d:%02d", sec/60, sec%60)
				}
				rows = append(rows, []string{wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(tNum), "-"), escapeDeclMarkdownBrackets(tTitle), wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(lenMs), "-")})
			}
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Tracklist\n\n"+formatDeclarativeGFMTable([]string{"#", "Track", "Length"}, rows))
		}
	}

	rec := map[string]any{
		"mbid":  mbid,
		"title": title,
	}
	if len(artists) > 0 {
		rec["artist"] = strings.Join(artists, ", ")
	}
	if date != "" {
		rec["date"] = date
	}
	if country != "" {
		rec["country"] = country
	}
	if barcode != "" {
		rec["barcode"] = barcode
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        strings.Join(artists, ", "),
		PublishedTime: date,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
	}, true
}

func frozenBatch34FormatPodcastIndexJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}

	var links []string
	seen := make(map[string]bool)

	if feed := wave3MediaNestedMap(obj, "feed"); feed != nil {
		title := wave3MediaPlain(feed["title"], 240)
		idStr := wave3MediaPlain(feed["id"], 32)
		if title == "" {
			return nil, false
		}
		author := wave3MediaFirstNonEmpty(wave3MediaPlain(feed["author"], 160), wave3MediaPlain(feed["ownerName"], 160))
		feedURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(feed["url"]), origURL)
		siteURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(feed["link"]), origURL)
		wave3MediaAddLink(&links, seen, feedURL, origURL)
		wave3MediaAddLink(&links, seen, siteURL, origURL)
		lang := wave3MediaPlain(feed["language"], 32)
		epCount := wave3MediaPlain(feed["episodeCount"], 24)
		itunesID := wave3MediaPlain(feed["itunesId"], 32)
		desc := wave3MediaPlain(feed["description"], 1800)

		var cats []string
		if cm, okC := feed["categories"].(map[string]any); okC {
			catKeys := make([]string, 0, len(cm))
			for k := range cm {
				catKeys = append(catKeys, k)
			}
			sort.Strings(catKeys)
			for _, k := range catKeys {
				if c := wave3MediaPlain(cm[k], 64); c != "" {
					cats = append(cats, c)
				}
			}
		}

		var bullets []string
		if idStr != "" {
			bullets = append(bullets, "- **Podcast Index ID**: "+escapeDeclMarkdownBrackets(idStr))
		}
		if author != "" {
			bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
		}
		if lang != "" {
			bullets = append(bullets, "- **Language**: "+escapeDeclMarkdownBrackets(lang))
		}
		if epCount != "" {
			bullets = append(bullets, "- **Episodes**: "+escapeDeclMarkdownBrackets(epCount))
		}
		if itunesID != "" {
			bullets = append(bullets, "- **iTunes ID**: "+escapeDeclMarkdownBrackets(itunesID))
		}
		if len(cats) > 0 {
			bullets = append(bullets, "- **Categories**: "+escapeDeclMarkdownBrackets(strings.Join(cats, ", ")))
		}
		if feedURL != "" {
			bullets = append(bullets, "- **RSS Feed**: "+feedURL)
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+escapeDeclPlainTextPreservingNewlines(desc))
		}
		rec := map[string]any{"title": title}
		if idStr != "" {
			rec["id"] = idStr
		}
		if author != "" {
			rec["author"] = author
		}
		if feedURL != "" {
			rec["feedUrl"] = feedURL
		}
		return &DeclarativeFormattedDoc{
			Title:       title,
			Author:      author,
			Description: sliceRunesMax(desc, 260),
			Markdown:    strings.Join(blocks, "\n\n"),
			Links:       links,
			Records:     []map[string]any{rec},
		}, true
	}

	// Feeds / Items list
	for _, listKey := range []string{"feeds", "items"} {
		if arr, okL := obj[listKey].([]any); okL {
			if len(arr) == 0 {
				return nil, false
			}
			var recs []map[string]any
			var rows [][]string
			for _, it := range arr {
				if len(recs) >= wave3MediaMaxRecords {
					break
				}
				m, okM := it.(map[string]any)
				if !okM {
					continue
				}
				t := wave3MediaPlain(m["title"], 200)
				if t == "" {
					continue
				}
				idStr := wave3MediaPlain(m["id"], 32)
				auth := wave3MediaFirstNonEmpty(wave3MediaPlain(m["author"], 120), wave3MediaPlain(m["datePublishedPretty"], 48))
				u := SanitizeSchemaHTTPSURL(wave3MediaFirstNonEmpty(wave3MediaStringVal(m["link"]), wave3MediaStringVal(m["enclosureUrl"]), wave3MediaStringVal(m["url"])), origURL)
				wave3MediaAddLink(&links, seen, u, origURL)
				rows = append(rows, []string{
					escapeDeclMarkdownBrackets(t),
					wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(idStr), "-"),
					wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(auth), "-"),
				})
				rec := map[string]any{"title": t}
				if idStr != "" {
					rec["id"] = idStr
				}
				if u != "" {
					rec["url"] = u
				}
				recs = append(recs, rec)
			}
			if len(recs) == 0 {
				return nil, false
			}
			title := "Podcast Index " + strings.ToUpper(listKey[:1]) + listKey[1:]
			md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Title", "ID", "Author / Date"}, rows)
			return &DeclarativeFormattedDoc{
				Title:    title,
				Markdown: md,
				Links:    links,
				Records:  recs,
			}, true
		}
	}

	return nil, false
}

func frozenBatch34FormatCVEOrgJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave3SecJSONErrOpts) {
		return nil, false
	}
	meta, okM := obj["cveMetadata"].(map[string]any)
	if !okM {
		return nil, false
	}
	cveID := strings.ToUpper(wave3SecPlain(meta["cveId"], 32))
	if !isValidCVEIDGo(cveID) {
		return nil, false
	}
	state := wave3SecPlain(meta["state"], 32)
	assigner := wave3SecPlain(meta["assignerShortName"], 64)
	datePub := wave3SecNormalizeDate(wave3SecStringVal(meta["datePublished"]))
	dateUpd := wave3SecNormalizeDate(wave3SecStringVal(meta["dateUpdated"]))

	containers, _ := obj["containers"].(map[string]any)
	cna, _ := containers["cna"].(map[string]any)
	cnaTitle := wave3SecPlain(cna["title"], 220)

	desc := ""
	if descs, okD := cna["descriptions"].([]any); okD {
		for _, rd := range descs {
			dm, okDM := rd.(map[string]any)
			if !okDM {
				continue
			}
			val := wave3SecPlain(dm["value"], 2000)
			if val == "" {
				continue
			}
			lang := strings.ToLower(wave3SecPlain(dm["lang"], 16))
			if desc == "" || strings.HasPrefix(lang, "en") {
				desc = val
				if strings.HasPrefix(lang, "en") {
					break
				}
			}
		}
	}

	var cvssScore, cvssSev, cvssVec string
	extractMetrics := func(metricsAny any) {
		mArr, okMA := metricsAny.([]any)
		if !okMA {
			return
		}
		for _, rm := range mArr {
			mm, okMM := rm.(map[string]any)
			if !okMM {
				continue
			}
			for _, key := range []string{"cvssV4_0", "cvssV3_1", "cvssV3_0"} {
				if cm, okCM := mm[key].(map[string]any); okCM && cvssScore == "" {
					cvssScore = wave3SecPlain(cm["baseScore"], 16)
					cvssSev = wave3SecPlain(cm["baseSeverity"], 24)
					cvssVec = wave3SecPlain(cm["vectorString"], 128)
				}
			}
		}
	}
	extractMetrics(cna["metrics"])
	if adpArr, okADP := containers["adp"].([]any); okADP && cvssScore == "" {
		for _, ra := range adpArr {
			if am, okAM := ra.(map[string]any); okAM {
				extractMetrics(am["metrics"])
			}
		}
	}

	var cwes []string
	if ptArr, okPT := cna["problemTypes"].([]any); okPT {
		for _, rpt := range ptArr {
			pm, okPM := rpt.(map[string]any)
			if !okPM {
				continue
			}
			if descs, okPD := pm["descriptions"].([]any); okPD {
				for _, rd := range descs {
					if dm, okDM := rd.(map[string]any); okDM {
						cwe := wave3SecFirstNonEmpty(wave3SecPlain(dm["cweId"], 32), wave3SecPlain(dm["description"], 120))
						if cwe != "" && len(cwes) < 8 {
							cwes = append(cwes, cwe)
						}
					}
				}
			}
		}
	}

	var affRows [][]string
	if affArr, okAF := cna["affected"].([]any); okAF {
		for _, raf := range affArr {
			if len(affRows) >= 20 {
				break
			}
			am, okAM := raf.(map[string]any)
			if !okAM {
				continue
			}
			vendor := wave3SecFirstNonEmpty(wave3SecPlain(am["vendor"], 80), "-")
			product := wave3SecFirstNonEmpty(wave3SecPlain(am["product"], 80), "-")
			var vers []string
			if vArr, okVA := am["versions"].([]any); okVA {
				for _, rv := range vArr {
					if vm, okVM := rv.(map[string]any); okVM && len(vers) < 5 {
						v := wave3SecPlain(vm["version"], 48)
						st := wave3SecPlain(vm["status"], 24)
						if v != "" {
							if st != "" {
								vers = append(vers, v+" ("+st+")")
							} else {
								vers = append(vers, v)
							}
						}
					}
				}
			}
			affRows = append(affRows, []string{vendor, product, wave3SecFirstNonEmpty(strings.Join(vers, ", "), "-")})
		}
	}

	var links []string
	seen := make(map[string]bool)
	if refArr, okRF := cna["references"].([]any); okRF {
		for _, rrf := range refArr {
			if rm, okRM := rrf.(map[string]any); okRM && len(links) < 20 {
				wave3SecAddLink(&links, seen, wave3SecStringVal(rm["url"]), origURL)
			}
		}
	}

	title := cveID
	if cnaTitle != "" {
		title = fmt.Sprintf("%s — %s", cveID, cnaTitle)
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if state != "" {
		md.WriteString("- **State**: `" + state + "`\n")
	}
	if assigner != "" {
		md.WriteString("- **CNA**: " + assigner + "\n")
	}
	if datePub != "" {
		md.WriteString("- **Published**: " + datePub + "\n")
	}
	if dateUpd != "" {
		md.WriteString("- **Updated**: " + dateUpd + "\n")
	}
	if cvssScore != "" {
		md.WriteString("- **CVSS**: **" + cvssScore + "**")
		if cvssSev != "" {
			md.WriteString(" (" + cvssSev + ")")
		}
		if cvssVec != "" {
			md.WriteString(" — `" + cvssVec + "`")
		}
		md.WriteString("\n")
	}
	if len(cwes) > 0 {
		md.WriteString("- **CWEs**: " + strings.Join(cwes, ", ") + "\n")
	}
	if desc != "" {
		md.WriteString("\n## Description\n\n" + desc + "\n")
	}
	if len(affRows) > 0 {
		md.WriteString("\n## Affected Products\n\n" + formatDeclarativeGFMTable([]string{"Vendor", "Product", "Versions"}, affRows))
	}

	rec := map[string]any{
		"cveId":    cveID,
		"state":    state,
		"assigner": assigner,
	}
	if cvssScore != "" {
		rec["cvssScore"] = cvssScore
		rec["cvssSeverity"] = cvssSev
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   SanitizeSchemaPlainField(desc, 300),
		PublishedTime: datePub,
		Markdown:      md.String(),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3SecIntPtr(1),
		Returned:      wave3SecIntPtr(1),
	}, true
}

func frozenBatch34BoschText(v any) string {
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 || strings.IndexByte(s, '&') >= 0 {
		s = cleanPlainHTMLTextFullDocGo(s)
	}
	s = strings.Join(strings.Fields(s), " ")
	return sliceRunesMax(s, 4000)
}

func frozenBatch34BoschGenLabel(gen string) string {
	switch strings.ToUpper(gen) {
	case "BES3":
		return "BES3 (smart system)"
	case "BES2":
		return "BES2 (eBike Connect / Gen 2-4)"
	default:
		return gen
	}
}

// frozenBatch34FormatBoschJSONDoc formats a /v2/error_code response into a per-generation
// code / severity / description / remedy document with one record per generation entry.
func frozenBatch34FormatBoschJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsBoschEbikeErrorCodeJSONMode(mode) || len(raw) == 0 || len(raw) > boschEbikeErrorCodeMaxJSON {
		return nil, false
	}
	payload := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(payload) == 0 || payload[0] != '{' {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(payload)
	if !ok {
		return nil, false
	}
	root, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if sc := jsonScalarToString(root["statusCode"]); sc != "" && sc != "200" {
		return nil, false
	}
	entries, ok := root["data"].([]any)
	if !ok || len(entries) == 0 {
		return nil, false
	}

	wantCode := strings.ToUpper(strings.TrimSpace(params["code"]))
	type entry struct {
		code, generation, version, severity, component, title, description, remedy, targetRelease string
		hidden                                                                                    bool
	}
	var list []entry
	for _, raw := range entries {
		if len(list) >= 16 {
			break
		}
		obj, isObj := raw.(map[string]any)
		if !isObj {
			continue
		}
		code := strings.ToUpper(strings.TrimSpace(jsonScalarToString(obj["code"])))
		if !validateDeclarativeParam(code, "hex", nil, nil, 3, 6) {
			continue
		}
		if wantCode != "" && code != wantCode {
			continue
		}
		e := entry{
			code:          code,
			generation:    frozenBatch34BoschText(obj["generation"]),
			version:       frozenBatch34BoschText(obj["version"]),
			severity:      frozenBatch34BoschText(obj["severity"]),
			component:     frozenBatch34BoschText(obj["component_name"]),
			title:         frozenBatch34BoschText(obj["title"]),
			description:   frozenBatch34BoschText(obj["description"]),
			remedy:        frozenBatch34BoschText(obj["measures"]),
			targetRelease: frozenBatch34BoschText(obj["target_release"]),
		}
		if b, isB := obj["hidden"].(bool); isB {
			e.hidden = b
		}
		if e.title == "" && e.description == "" && e.remedy == "" {
			continue
		}
		list = append(list, e)
	}
	if len(list) == 0 {
		return nil, false
	}

	code := list[0].code
	title := "Bosch eBike error code " + code
	esc := escapeMarkdownBracketsOnlyGo

	rows := make([][]string, 0, len(list))
	records := make([]map[string]any, 0, len(list))
	sections := make([]string, 0, len(list))
	for _, e := range list {
		severity := e.severity
		if e.hidden {
			severity = strings.TrimSpace(severity + " (inactive)")
		}
		rows = append(rows, []string{
			esc(frozenBatch34BoschGenLabel(e.generation)),
			esc(e.code),
			esc(severity),
			esc(e.component),
			esc(e.description),
			esc(e.remedy),
		})
		rec := map[string]any{
			"code":        e.code,
			"generation":  e.generation,
			"severity":    e.severity,
			"title":       e.title,
			"description": e.description,
			"remedy":      e.remedy,
			"hidden":      e.hidden,
		}
		if e.component != "" {
			rec["component"] = e.component
		}
		if e.version != "" {
			rec["version"] = e.version
		}
		if e.targetRelease != "" {
			rec["targetRelease"] = e.targetRelease
		}
		records = append(records, rec)

		head := "## " + esc(frozenBatch34BoschGenLabel(e.generation))
		if e.title != "" {
			head += ": " + esc(e.title)
		}
		var lines []string
		lines = append(lines, head)
		var facts []string
		facts = append(facts, "- **Code**: "+esc(e.code))
		if severity != "" {
			facts = append(facts, "- **Severity**: "+esc(severity))
		}
		if e.component != "" {
			facts = append(facts, "- **Component**: "+esc(e.component))
		}
		if e.targetRelease != "" {
			facts = append(facts, "- **Release**: "+esc(e.targetRelease))
		}
		lines = append(lines, strings.Join(facts, "\n"))
		if e.description != "" {
			lines = append(lines, "**Description**: "+esc(e.description))
		}
		if e.remedy != "" {
			lines = append(lines, "**Solution steps**: "+esc(e.remedy))
		}
		sections = append(sections, strings.Join(lines, "\n\n"))
	}

	blocks := []string{
		"# " + esc(title),
		formatDeclarativeGFMTable([]string{"Generation", "Code", "Severity", "Component", "Description", "Remedy"}, rows),
	}
	blocks = append(blocks, sections...)

	desc := list[0].title
	if desc == "" {
		desc = list[0].description
	}
	n := len(records)
	doc := &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     records,
		Returned:    &n,
	}
	if strings.HasPrefix(origURL, "https://help.bosch-ebike.com/") {
		doc.Links = []string{origURL}
	}
	doc.Markdown = SanitizeScrapedMarkdown(doc.Markdown)
	if sanitized, okS := sanitizeDeclarativeFormattedDocGo(doc); okS && sanitized != nil {
		return sanitized, true
	}
	return nil, false
}

func TestBatch34FCCULSDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "fcc-uls", "public-records/fcc-uls", 3401, 1500, nil,
		frozenBatch34FCCULSJSON, acceptBatch34DSLParity)
}

func TestBatch34MedicaidNADACDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "medicaid-nadac", "research-health/medicaid-nadac", 3402, 1500, nil,
		frozenBatch34MedicaidJSON, acceptBatch34DSLParity)
}

func TestBatch34SBADKANDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "sba-dsbs-loans", "finance/sba-dsbs-loans", 3403, 1500, nil,
		frozenBatch34SBADKANJSON, acceptBatch34DSLParity)
}

func TestBatch34RORDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "ror", "research-health/ror", 3404, 1500, nil,
		frozenBatch34RORJSON, acceptBatch34DSLParity)
}

func TestBatch34NIHReporterDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "nih-reporter", "research-health/nih-reporter", 3405, 1500, nil,
		frozenBatch34NIHReporterJSON, acceptBatch34DSLParity)
}

func TestBatch34DOEOSTIDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "doe-osti", "research-health/doe-osti", 3406, 1500, nil,
		frozenBatch34DOEOSTIJSON, acceptBatch34DSLParity)
}

func TestBatch34WikidataGTINSPARQLDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "open-product-wikidata-gtin", "commerce-social/open-product-wikidata-gtin", 3407, 1500,
		func(u string) bool { return strings.Contains(u, "query.wikidata.org") },
		frozenBatch34WikidataSPARQLJSON, acceptBatch34DSLParity)
}

func TestBatch34FCCTestReportDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "fcc-test-report", "public-records/fcc-test-report", 3408, 1500, nil,
		frozenBatch34FCCTestReportJSON, acceptBatch34DSLParity)
}

func TestBatch34MusicBrainzDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "musicbrainz-coverart", "commerce-social/musicbrainz-coverart", 3409, 1500,
		func(u string) bool { return strings.Contains(u, "musicbrainz.org/ws/2/") },
		frozenBatch34MusicBrainzJSON, acceptBatch34DSLParity)
}

func TestBatch34PodcastIndexDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "podcast-index", "commerce-social/podcast-index", 3410, 1500, nil,
		frozenBatch34PodcastIndexJSON, acceptBatch34DSLParity)
}

func TestBatch34CVEOrgDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "cve-org", "developer/cve-org", 3411, 1500, nil,
		frozenBatch34CVEOrgJSON, acceptBatch34DSLParity)
}

func TestBatch34BoschEbikeErrorCodeDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "bosch-ebike-help", "developer/bosch-ebike-help", 3412, 1500, nil,
		frozenBatch34BoschJSON(t), acceptBatch34DSLParity)
}
