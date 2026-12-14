package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// DSL v2 batch 36 parity: frozen copies of the 13 migrated Round 2 / Wave 2 / Wave 2C / Wave 3
// JSON and TSV formatters (dkan_metastore_json, dkan_datastore_json, laserfiche_folder_json,
// rdap_bootstrap_json, rdap_json, census_json, nasdaq_data_link_json, finra_brokercheck_json,
// imdb_datasets_tsv, state_legislatures_json, hathitrust_json, runsignup_json, bikereg_json),
// verified against the live pure-data dslV2 manifests across 19,500 differential mutation trials.

func frozenBatch36Finish(doc *DeclarativeFormattedDoc, ok bool, opts waveFinalizeOpts, hasOpts bool) (*DeclarativeFormattedDoc, bool) {
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	if hasOpts {
		doc = waveCommonFinalizeDoc(doc, opts)
	}
	if doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return sanitizeDeclarativeFormattedDocGo(doc)
}

func frozenBatch36DKANMetastoreJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	host := waveCommonHostOf(origURL)
	doc := frozenBatch36Round2FormatDKANMetastore(parsed, host)
	return frozenBatch36Finish(doc, doc != nil, wave2dDevFinalizeOpts, true)
}

func frozenBatch36DKANDatastoreJSON(parsed any, rawBytes []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	host := waveCommonHostOf(origURL)
	doc := frozenBatch36Round2FormatDKANDatastore(parsed, rawBytes, host, params)
	return frozenBatch36Finish(doc, doc != nil, wave2dDevFinalizeOpts, true)
}

func frozenBatch36LaserficheFolderJSON(parsed any, _ []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	host := waveCommonHostOf(origURL)
	doc := frozenBatch36Round2FormatLaserficheFolder(parsed, host, params)
	return frozenBatch36Finish(doc, doc != nil, wave2dDevFinalizeOpts, true)
}

func frozenBatch36RDAPBootstrapJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch36FormatRDAPBootstrapCore(parsed, origURL)
	return frozenBatch36Finish(doc, ok, wave3SecFinalizeOpts, true)
}

func frozenBatch36RDAPJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch36FormatRDAPJSONCore(parsed, origURL)
	return frozenBatch36Finish(doc, ok, wave3SecFinalizeOpts, true)
}

func frozenBatch36CensusJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch36FormatCensusJSONCore(parsed, origURL)
	return frozenBatch36Finish(doc, ok, wave2cEconFinalizeOpts, true)
}

func frozenBatch36NasdaqDataLinkJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if obj, isObj := parsed.(map[string]any); isObj {
		if waveCommonIsJSONError(obj, &wave3FinJSONErrorOpts) {
			return nil, false
		}
	}
	doc, ok := frozenBatch36FormatNasdaqDataLinkCore(parsed, origURL)
	return frozenBatch36Finish(doc, ok, wave3FinFinalizeOpts, true)
}

func frozenBatch36FinraBrokerCheckJSON(parsed any, _ []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch36FormatFinraCore(parsed, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	doc.Title = SanitizeScrapedMeta(doc.Title)
	doc.Description = SanitizeScrapedMeta(doc.Description)
	doc.Author = SanitizeScrapedMeta(doc.Author)
	doc.PublishedTime = SanitizeScrapedMeta(doc.PublishedTime)
	doc.Markdown = escapeDangerousRawHTMLOutsideFencesDeclGo(doc.Markdown)
	return sanitizeDeclarativeFormattedDocGo(doc)
}

func frozenBatch36IMDbDatasetsTSV(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	if len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > wave3MediaMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, wave3MediaMaxTextBytes)
	}
	doc, ok := frozenBatch36FormatIMDbDatasetsTSVCore(rawBody, origURL)
	return frozenBatch36Finish(doc, ok, wave3MediaFinalizeOpts, true)
}

func frozenBatch36StateLegislaturesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch36FormatStateLegislaturesCore(parsed, origURL)
	return frozenBatch36Finish(doc, ok, waveFinalizeOpts{}, false)
}

func frozenBatch36HathiTrustJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch36FormatHathiTrustCore(parsed, origURL)
	return frozenBatch36Finish(doc, ok, wave2cIpFinalizeOpts, true)
}

func frozenBatch36RunSignupJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch36FormatRunSignupCore(parsed, origURL)
	return frozenBatch36Finish(doc, ok, wave3CommFinalizeOpts, true)
}

func frozenBatch36BikeRegJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch36FormatBikeRegCore(parsed, origURL)
	return frozenBatch36Finish(doc, ok, wave3CommFinalizeOpts, true)
}

// ── Frozen Legacy Implementations ─────────────────────────────────────────────────────────────────

func frozenBatch36Round2DKANDataset(m map[string]any, host string) (map[string]any, string) {
	title := round2Plain(m["title"], 300)
	id := round2Plain(m["identifier"], 120)
	if title == "" || id == "" {
		return nil, ""
	}
	rec := map[string]any{"title": title, "identifier": id}
	if v := round2Plain(m["modified"], 40); v != "" {
		rec["modified"] = v
	}
	if v := round2Plain(m["issued"], 40); v != "" {
		rec["issued"] = v
	}
	if pub, ok := m["publisher"].(map[string]any); ok {
		name := round2Text(pub["data"], 200)
		if name == "" {
			name = round2Text(pub, 200)
		}
		if name != "" {
			rec["publisher"] = name
		}
	}
	if v := round2Plain(m["description"], 4000); v != "" {
		rec["description"] = v
	}
	if v := round2Plain(m["accessLevel"], 40); v != "" {
		rec["accessLevel"] = v
	}
	if v := round2Plain(m["license"], 300); v != "" {
		rec["license"] = v
	}
	if kw := round2StringList(m["keyword"], 15); len(kw) > 0 {
		rec["keywords"] = kw
	}
	if th := round2StringList(m["theme"], 10); len(th) > 0 {
		rec["themes"] = th
	}
	var dists []map[string]any
	var formats []string
	seenFmt := map[string]bool{}
	if arr, ok := m["distribution"].([]any); ok {
		for _, el := range arr {
			dm, _ := el.(map[string]any)
			if inner, ok := dm["data"].(map[string]any); ok {
				dm = inner
			}
			if dm == nil {
				continue
			}
			d := map[string]any{}
			f := strings.ToLower(round2Plain(dm["format"], 20))
			if f == "" {
				f = strings.ToLower(round2Plain(dm["mediaType"], 60))
			}
			if f != "" {
				d["format"] = f
				if !seenFmt[f] {
					seenFmt[f] = true
					formats = append(formats, f)
				}
			}
			if u := wave2dDevValidHTTPS(jsonScalarToString(dm["downloadURL"])); u != "" {
				d["downloadURL"] = u
			} else if u := wave2dDevValidHTTPS(jsonScalarToString(dm["accessURL"])); u != "" {
				d["accessURL"] = u
			}
			if t := round2Plain(dm["title"], 200); t != "" {
				d["title"] = t
			}
			if len(d) > 0 && len(dists) < 20 {
				dists = append(dists, d)
			}
		}
	}
	if len(dists) > 0 {
		rec["distributions"] = dists
	}
	if host != "" {
		rec["datastoreQueryUrl"] = "https://" + host + "/api/1/datastore/query/" + url.PathEscape(id) + "/0?limit=20"
	}
	return rec, strings.Join(formats, ", ")
}

func frozenBatch36Round2FormatDKANMetastore(parsed any, host string) *DeclarativeFormattedDoc {
	var sb strings.Builder
	switch t := parsed.(type) {
	case map[string]any:
		if round2IsGenericError(t) {
			return nil
		}
		rec, formats := frozenBatch36Round2DKANDataset(t, host)
		if rec == nil {
			return nil
		}
		title := rec["title"].(string)
		sb.WriteString("# " + round2Inline(title) + "\n\n")
		round2Bullet(&sb, "Portal", "`"+host+"` (DKAN)")
		round2Bullet(&sb, "Dataset ID", "`"+rec["identifier"].(string)+"`")
		if v, ok := rec["publisher"].(string); ok {
			round2Bullet(&sb, "Publisher", round2Inline(v))
		}
		if v, ok := rec["modified"].(string); ok {
			round2Bullet(&sb, "Modified", v)
		}
		if v, ok := rec["license"].(string); ok {
			round2Bullet(&sb, "License", round2Inline(v))
		}
		round2Bullet(&sb, "Formats", formats)
		if kw, ok := rec["keywords"].([]string); ok {
			round2Bullet(&sb, "Keywords", round2Inline(strings.Join(kw, ", ")))
		}
		if v, ok := rec["datastoreQueryUrl"].(string); ok {
			round2Bullet(&sb, "Datastore Query API", "`"+v+"`")
		}
		if v, ok := rec["description"].(string); ok {
			sb.WriteString("\n## Description\n\n" + round2Inline(v) + "\n")
		}
		var links []string
		if dists, ok := rec["distributions"].([]map[string]any); ok && len(dists) > 0 {
			sb.WriteString("\n## Distributions\n\n")
			round2TableHeader(&sb, []string{"Format", "Download"})
			for _, d := range dists {
				href, _ := d["downloadURL"].(string)
				if href == "" {
					href, _ = d["accessURL"].(string)
				}
				f, _ := d["format"].(string)
				label, _ := d["title"].(string)
				if label == "" {
					label = "Download"
				}
				round2TableRow(&sb, []string{round2Cell(f), round2Link(label, href)})
				if href != "" {
					links = append(links, href)
				}
			}
		}
		desc, _ := rec["description"].(string)
		mod, _ := rec["modified"].(string)
		pub, _ := rec["publisher"].(string)
		return &DeclarativeFormattedDoc{Title: title, Description: sliceRunesMax(desc, 300), Author: pub, PublishedTime: mod,
			Markdown: sb.String(), Links: links, Records: []map[string]any{rec}, Total: round2Total(1), Returned: round2Total(1)}
	case []any:
		var recs []map[string]any
		var fmts []string
		for _, el := range t {
			m, ok := el.(map[string]any)
			if !ok {
				continue
			}
			if rec, f := frozenBatch36Round2DKANDataset(m, host); rec != nil && len(recs) < round2MaxRecords {
				recs = append(recs, rec)
				fmts = append(fmts, f)
			}
		}
		if len(recs) == 0 {
			return nil
		}
		total := len(t)
		title := host + " DKAN datasets"
		sb.WriteString("# " + round2Inline(title) + "\n\n")
		round2Bullet(&sb, "Portal", "`"+host+"` (DKAN metastore)")
		round2Bullet(&sb, "Datasets", round2Countf("%d (showing %d)", total, len(recs)))
		sb.WriteString("\n")
		round2TableHeader(&sb, []string{"Dataset", "Identifier", "Modified", "Publisher", "Formats"})
		for i, r := range recs {
			pub, _ := r["publisher"].(string)
			mod, _ := r["modified"].(string)
			round2TableRow(&sb, []string{round2Cell(r["title"].(string)), "`" + r["identifier"].(string) + "`", round2Cell(sliceRunesMax(mod, 10)), round2Cell(pub), round2Cell(fmts[i])})
		}
		return &DeclarativeFormattedDoc{Title: title, Markdown: sb.String(), Records: recs, Total: round2Total(total),
			Returned: round2Total(len(recs)), Truncated: wave2dDevBoolPtr(total > len(recs))}
	}
	return nil
}

func frozenBatch36Round2FormatDKANDatastore(parsed any, payload []byte, host string, params map[string]string) *DeclarativeFormattedDoc {
	obj, ok := parsed.(map[string]any)
	if !ok || round2IsGenericError(obj) {
		return nil
	}
	results, ok := obj["results"].([]any)
	if !ok {
		return nil
	}
	count, _ := jsonValueToFloat(obj["count"])
	labels := map[string]string{}
	if schema, ok := obj["schema"].(map[string]any); ok {
		for _, sv := range schema {
			if sm, ok := sv.(map[string]any); ok {
				if fields, ok := sm["fields"].(map[string]any); ok {
					for k, fv := range fields {
						if fm, ok := fv.(map[string]any); ok {
							if d := round2Plain(fm["description"], 80); d != "" {
								labels[k] = d
							}
						}
					}
				}
			}
		}
	}
	cols := extractOrderedObjectKeys(payload, []string{"results", "0"})
	return frozenBatch36Round2RowsDoc("DKAN datastore", host, params["datasetId"], results, cols, labels, int(count))
}

func frozenBatch36Round2RowsDoc(kind, host, datasetID string, results []any, cols []string, labels map[string]string, total int) *DeclarativeFormattedDoc {
	var filtered []string
	for _, c := range cols {
		if strings.HasPrefix(c, "_") || strings.HasPrefix(c, "geo_") || c == "geometry" {
			continue
		}
		filtered = append(filtered, c)
		if len(filtered) >= round2MaxColumns {
			break
		}
	}
	if len(filtered) == 0 && len(results) > 0 {
		if m, ok := results[0].(map[string]any); ok {
			for k := range m {
				filtered = append(filtered, k)
			}
			sort.Strings(filtered)
			if len(filtered) > round2MaxColumns {
				filtered = filtered[:round2MaxColumns]
			}
		}
	}
	var recs []map[string]any
	var sb strings.Builder
	title := kind + " records"
	if datasetID != "" {
		title = datasetID + " — " + title
	}
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	round2Bullet(&sb, "Portal", "`"+host+"`")
	if total < len(results) {
		total = len(results)
	}
	round2Bullet(&sb, "Rows", round2Countf("%d total (showing %d)", total, min(len(results), round2MaxRecords)))
	if len(results) == 0 {
		sb.WriteString("\nNo rows matched this query.\n")
		return &DeclarativeFormattedDoc{Title: title, Markdown: sb.String(), Total: round2Total(total), Returned: round2Total(0)}
	}
	sb.WriteString("\n")
	header := make([]string, len(filtered))
	for i, c := range filtered {
		h := c
		if l := labels[c]; l != "" {
			h = l
		}
		header[i] = round2Cell(h)
	}
	round2TableHeader(&sb, header)
	for _, el := range results {
		m, ok := el.(map[string]any)
		if !ok {
			continue
		}
		if len(recs) >= round2MaxRecords {
			break
		}
		rec := map[string]any{}
		cells := make([]string, len(filtered))
		for i, c := range filtered {
			v := round2Plain(m[c], 200)
			if _, isObj := m[c].(map[string]any); isObj {
				v = ""
			}
			cells[i] = round2Cell(v)
			if v != "" {
				rec[c] = v
			}
		}
		recs = append(recs, rec)
		round2TableRow(&sb, cells)
	}
	return &DeclarativeFormattedDoc{Title: title, Markdown: sb.String(), Records: recs, Total: round2Total(total),
		Returned: round2Total(len(recs)), Truncated: wave2dDevBoolPtr(total > len(recs))}
}

func frozenBatch36Round2WebLinkURL(host, vdir, page, repo, id string) string {
	if host == "" || vdir == "" || id == "" {
		return ""
	}
	q := url.Values{}
	q.Set("id", id)
	if repo != "" {
		q.Set("repo", repo)
	}
	return "https://" + host + "/" + url.PathEscape(vdir) + "/" + page + "?" + q.Encode()
}

func frozenBatch36Round2WebLinkPath(v any) string {
	return strings.ReplaceAll(strings.Trim(round2Plain(v, 500), `\ `), `\`, " / ")
}

func frozenBatch36Round2FormatLaserficheFolder(parsed any, host string, params map[string]string) *DeclarativeFormattedDoc {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil
	}
	data, _ := obj["data"].(map[string]any)
	if data == nil {
		return nil
	}
	if failed, _ := data["failed"].(bool); failed {
		return nil
	}
	results, ok := data["results"].([]any)
	if !ok {
		return nil
	}
	folderName := round2Plain(data["name"], 300)
	if folderName == "" && len(results) == 0 {
		return nil
	}
	colIdx := map[string]int{}
	if cols, ok := data["colTypes"].([]any); ok {
		for i, c := range cols {
			cm, _ := c.(map[string]any)
			if n := round2Plain(cm["name"], 60); n != "" {
				colIdx[n] = i
			}
		}
	}
	col := func(row []any, name string) string {
		if i, ok := colIdx[name]; ok && i < len(row) {
			return round2Plain(row[i], 120)
		}
		return ""
	}
	repo, vdir := params["repo"], params["vdir"]
	total := len(results)
	if n, ok := jsonValueToFloat(data["totalEntries"]); ok && int(n) > total {
		total = int(n)
	}
	path := frozenBatch36Round2WebLinkPath(data["path"])
	var recs []map[string]any
	var links []string
	var sb strings.Builder
	title := folderName
	if title == "" {
		title = "Laserfiche folder"
	}
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	round2Bullet(&sb, "Repository", round2Inline(repo)+" (`"+host+"`, Laserfiche WebLink)")
	round2Bullet(&sb, "Folder Path", round2Inline(path))
	round2Bullet(&sb, "Entries", round2Countf("%d (showing %d)", total, min(len(results), round2MaxRecords)))
	sb.WriteString("\n")
	round2TableHeader(&sb, []string{"Name", "Type", "Pages", "Created", "Modified", "Template"})
	for _, el := range results {
		rm, ok := el.(map[string]any)
		if !ok || len(recs) >= round2MaxRecords {
			continue
		}
		name := round2Plain(rm["name"], 300)
		id := round2Plain(rm["entryId"], 20)
		if name == "" || id == "" {
			continue
		}
		row, _ := rm["data"].([]any)
		typ, _ := jsonValueToFloat(rm["type"])
		kind, page := "Document", "DocView.aspx"
		if int(typ) == 0 {
			kind, page = "Folder", "Browse.aspx"
		} else if int(typ) == -1 || int(typ) == 1 {
			kind = "Shortcut"
		}
		if isEdoc, _ := rm["isEdoc"].(bool); isEdoc {
			kind = "Electronic file"
			if ext := round2Plain(rm["extension"], 12); ext != "" {
				kind += " (" + ext + ")"
			}
		}
		href := frozenBatch36Round2WebLinkURL(host, vdir, page, repo, id)
		rec := map[string]any{"name": name, "entryId": id, "type": kind}
		for k, v := range map[string]string{"pageCount": col(row, "PageCount"), "created": col(row, "CreationDate"),
			"modified": col(row, "LastModified"), "template": col(row, "TemplateName"), "url": href} {
			if v != "" {
				rec[k] = v
			}
		}
		if href != "" {
			links = append(links, href)
		}
		round2TableRow(&sb, []string{round2Link(name, href), kind, round2Cell(col(row, "PageCount")), round2Cell(col(row, "CreationDate")),
			round2Cell(col(row, "LastModified")), round2Cell(col(row, "TemplateName"))})
		recs = append(recs, rec)
	}
	return &DeclarativeFormattedDoc{Title: title, Markdown: sb.String(), Links: links, Records: recs,
		Total: round2Total(total), Returned: round2Total(len(recs)), Truncated: wave2dDevBoolPtr(total > len(recs))}
}

func frozenBatch36FormatRDAPBootstrapCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave3SecJSONErrOpts) {
		return nil, false
	}
	services, okS := obj["services"].([]any)
	if !okS || len(services) == 0 {
		return nil, false
	}
	title := wave3SecFirstNonEmpty(wave3SecPlain(obj["description"], 180), "IANA RDAP Bootstrap Registry")
	pub := wave3SecNormalizeDate(wave3SecStringVal(obj["publication"]))
	ver := wave3SecPlain(obj["version"], 24)

	var records []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, rs := range services {
		if len(records) >= wave3SecMaxRecords {
			break
		}
		pair, okP := rs.([]any)
		if !okP || len(pair) < 2 {
			continue
		}
		keysAny, _ := pair[0].([]any)
		urlsAny, _ := pair[1].([]any)
		var keys, urls []string
		for _, k := range keysAny {
			if ks := wave3SecPlain(k, 64); ks != "" && len(keys) < 10 {
				keys = append(keys, ks)
			}
		}
		for _, u := range urlsAny {
			if us := SanitizeSchemaHTTPSURL(wave3SecStringVal(u), origURL); us != "" {
				urls = append(urls, us)
				if len(links) < 25 {
					wave3SecAddLink(&links, seen, us, origURL)
				}
			}
		}
		if len(keys) == 0 || len(urls) == 0 {
			continue
		}
		records = append(records, map[string]any{
			"prefixes": keys,
			"rdapUrls": urls,
		})
		rows = append(rows, []string{
			strings.Join(keys, ", "),
			strings.Join(urls, ", "),
		})
	}
	if len(records) == 0 {
		return nil, false
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if ver != "" {
		md.WriteString("- **Bootstrap Version**: `" + ver + "`\n")
	}
	if pub != "" {
		md.WriteString("- **Publication**: " + pub + "\n")
	}
	md.WriteString(fmt.Sprintf("- **Total Service Entries**: %d\n\n", len(services)))
	md.WriteString(formatDeclarativeGFMTable([]string{"Keys / Prefixes", "RDAP Base URLs"}, rows))
	return &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: pub,
		Markdown:      md.String(),
		Links:         links,
		Records:       records,
		Total:         wave3SecIntPtr(len(services)),
		Returned:      wave3SecIntPtr(len(records)),
		Truncated:     wave3SecBoolPtr(len(services) > len(records)),
	}, true
}

func frozenBatch36ExtractVCardField(vcardAny any) (org, email string) {
	outer, ok := vcardAny.([]any)
	if !ok || len(outer) < 2 {
		return "", ""
	}
	props, okP := outer[1].([]any)
	if !okP {
		return "", ""
	}
	for _, rp := range props {
		prop, okPr := rp.([]any)
		if !okPr || len(prop) < 4 {
			continue
		}
		pname := strings.ToLower(wave3SecPlain(prop[0], 24))
		pval := wave3SecPlain(prop[3], 120)
		if (pname == "fn" || pname == "org") && org == "" && pval != "" {
			org = pval
		}
		if pname == "email" && email == "" && pval != "" {
			email = pval
		}
	}
	return org, email
}

func frozenBatch36FormatRDAPJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave3SecJSONErrOpts) {
		return nil, false
	}
	if errCode, okEC := wave3SecFloatVal(obj["errorCode"]); okEC && errCode >= 400 {
		return nil, false
	}
	objClass := strings.ToLower(wave3SecPlain(obj["objectClassName"], 48))
	switch objClass {
	case "domain", "ip network", "autnum", "entity", "nameserver":
	default:
		if obj["rdapConformance"] == nil {
			return nil, false
		}
	}

	handle := wave3SecPlain(obj["handle"], 80)
	ldhName := wave3SecPlain(obj["ldhName"], 160)
	name := wave3SecPlain(obj["name"], 160)
	country := wave3SecPlain(obj["country"], 16)
	startAddr := wave3SecPlain(obj["startAddress"], 64)
	endAddr := wave3SecPlain(obj["endAddress"], 64)
	startAut := wave3SecPlain(obj["startAutnum"], 24)
	endAut := wave3SecPlain(obj["endAutnum"], 24)
	port43 := wave3SecPlain(obj["port43"], 120)

	var statuses []string
	if stArr, okS := obj["status"].([]any); okS {
		for _, rs := range stArr {
			if ss := wave3SecPlain(rs, 48); ss != "" {
				statuses = append(statuses, ss)
			}
		}
	}

	var events [][]string
	if evArr, okE := obj["events"].([]any); okE {
		for _, re := range evArr {
			em, okEM := re.(map[string]any)
			if !okEM {
				continue
			}
			act := wave3SecPlain(em["eventAction"], 48)
			dt := wave3SecNormalizeDate(wave3SecStringVal(em["eventDate"]))
			if act != "" && dt != "" {
				events = append(events, []string{act, dt})
			}
		}
	}

	var nameservers []string
	if nsArr, okNS := obj["nameservers"].([]any); okNS {
		for _, rns := range nsArr {
			if nsm, okNSM := rns.(map[string]any); okNSM {
				if n := wave3SecPlain(nsm["ldhName"], 120); n != "" {
					nameservers = append(nameservers, n)
				}
			}
		}
	}

	var entityRows [][]string
	if entArr, okEN := obj["entities"].([]any); okEN {
		for _, ren := range entArr {
			if len(entityRows) >= 15 {
				break
			}
			enm, okENM := ren.(map[string]any)
			if !okENM {
				continue
			}
			eh := wave3SecPlain(enm["handle"], 64)
			var roles []string
			if rArr, okR := enm["roles"].([]any); okR {
				for _, rr := range rArr {
					if rs := wave3SecPlain(rr, 32); rs != "" {
						roles = append(roles, rs)
					}
				}
			}
			org, email := frozenBatch36ExtractVCardField(enm["vcardArray"])
			roleText := escapeDeclMarkdownBrackets(strings.Join(roles, ", "))
			if len([]rune(roleText)) > 180 { // the cell cut of the old Go; the table writer now keeps a URL whole
				roleText = sliceRunesMax(roleText, 179) + "…"
			}
			entityRows = append(entityRows, []string{
				wave3SecFirstNonEmpty(eh, "-"),
				wave3SecFirstNonEmpty(roleText, "-"),
				wave3SecFirstNonEmpty(org, "-"),
				wave3SecFirstNonEmpty(email, "-"),
			})
		}
	}

	subject := wave3SecFirstNonEmpty(ldhName, name, handle)
	if startAut != "" {
		subject = "AS" + startAut
		if endAut != "" && endAut != startAut {
			subject = fmt.Sprintf("AS%s–AS%s", startAut, endAut)
		}
	}
	if subject == "" && startAddr != "" {
		subject = startAddr
	}
	if subject == "" {
		return nil, false
	}

	title := fmt.Sprintf("RDAP (%s) — %s", wave3SecFirstNonEmpty(objClass, "object"), subject)
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if handle != "" {
		md.WriteString("- **Handle**: `" + handle + "`\n")
	}
	if objClass != "" {
		md.WriteString("- **Object Class**: `" + objClass + "`\n")
	}
	if startAddr != "" && endAddr != "" {
		md.WriteString("- **IP Range**: `" + startAddr + " - " + endAddr + "`\n")
	}
	if name != "" && name != subject {
		md.WriteString("- **Network / Name**: " + name + "\n")
	}
	if country != "" {
		md.WriteString("- **Country**: `" + country + "`\n")
	}
	if len(statuses) > 0 {
		md.WriteString("- **Status**: `" + strings.Join(statuses, "`, `") + "`\n")
	}
	if len(nameservers) > 0 {
		md.WriteString("- **Nameservers**: `" + strings.Join(nameservers, "`, `") + "`\n")
	}
	if port43 != "" {
		md.WriteString("- **WHOIS Server**: `" + port43 + "`\n")
	}
	if len(events) > 0 {
		md.WriteString("\n## Events\n\n" + formatDeclarativeGFMTable([]string{"Event", "Date"}, events))
	}
	if len(entityRows) > 0 {
		md.WriteString("\n## Entities\n\n" + formatDeclarativeGFMTable([]string{"Handle", "Roles", "Organization", "Email"}, entityRows))
	}

	rec := map[string]any{
		"objectClassName": objClass,
		"handle":          handle,
		"subject":         subject,
		"status":          statuses,
	}
	if len(nameservers) > 0 {
		rec["nameservers"] = nameservers
	}
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md.String(),
		Records:  []map[string]any{rec},
		Total:    wave3SecIntPtr(1),
		Returned: wave3SecIntPtr(1),
	}, true
}

func frozenBatch36FormatCensusJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if matrix, isArr := parsed.([]any); isArr {
		if len(matrix) < 2 {
			return nil, false
		}
		headerRow, okHdr := matrix[0].([]any)
		if !okHdr || len(headerRow) == 0 {
			return nil, false
		}
		var headers []string
		isIntlTrade := strings.Contains(strings.ToLower(origURL), "/intltrade/")
		for _, h := range headerRow {
			col := wave2cEconPlain(h, 64)
			if col == "" {
				col = fmt.Sprintf("col_%d", len(headers))
			}
			switch strings.ToUpper(col) {
			case "I_COMMODITY", "E_COMMODITY", "GEN_VAL_MO", "CON_VAL_MO", "ALL_VAL_MO", "CTY_CODE", "CTY_NAME":
				isIntlTrade = true
			}
			headers = append(headers, col)
			if len(headers) >= 12 {
				break
			}
		}
		tableCols := len(headers)
		maxTableCols := 6
		if isIntlTrade {
			maxTableCols = 8
		}
		if tableCols > maxTableCols {
			tableCols = maxTableCols
		}
		totalRows := len(matrix) - 1
		var recs []map[string]any
		var rows [][]string
		for i := 1; i < len(matrix); i++ {
			if len(recs) >= wave2cEconMaxRecords {
				break
			}
			rowArr, okRow := matrix[i].([]any)
			if !okRow || len(rowArr) == 0 {
				continue
			}
			rec := map[string]any{"source": "census"}
			if isIntlTrade {
				rec["dataset"] = "intltrade"
			}
			tRow := make([]string, tableCols)
			for c := 0; c < len(headers) && c < len(rowArr); c++ {
				val := wave2cEconPlain(rowArr[c], 160)
				rec[headers[c]] = val
				if c < tableCols {
					tRow[c] = val
				}
			}
			recs = append(recs, rec)
			rows = append(rows, tRow)
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "U.S. Census Data Query"
		if isIntlTrade {
			title = "U.S. Census International Trade"
		}
		if u, err := url.Parse(origURL); err == nil {
			p := strings.Trim(u.Path, "/")
			if p != "" {
				if isIntlTrade {
					title = "U.S. Census International Trade: " + p
				} else {
					title = "U.S. Census: " + p
				}
			}
		}
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(title),
			fmt.Sprintf("- **Returned**: %d of %d rows", len(recs), totalRows),
			"## Results\n\n" + formatDeclarativeGFMTable(headers[:tableCols], rows),
		}
		truncated := totalRows > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2cEconIntPtr(totalRows),
			Returned:  wave2cEconIntPtr(len(recs)),
			Truncated: wave2cEconBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave2cEconJSONErrorOpts) {
		return nil, false
	}

	if dsArr, okDS := obj["dataset"].([]any); okDS && len(dsArr) > 0 {
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range dsArr {
			if len(recs) >= wave2cEconMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			dTitle := wave2cEconPlain(m["title"], 200)
			ident := wave2cEconPlain(m["identifier"], 120)
			vintage := wave2cEconPlain(m["c_vintage"], 16)
			mod := wave2cEconNormalizeDate(jsonScalarToString(m["modified"]))
			lp := SanitizeSchemaHTTPSURL(m["landingPage"], origURL)
			if dTitle == "" && ident == "" {
				continue
			}
			rec := map[string]any{
				"source": "census-catalog",
			}
			if dTitle != "" {
				rec["title"] = dTitle
			}
			if ident != "" {
				rec["identifier"] = ident
			}
			if vintage != "" {
				rec["vintage"] = vintage
			}
			if mod != "" {
				rec["modified"] = mod
			}
			if lp != "" {
				rec["url"] = lp
				if !seen[lp] {
					seen[lp] = true
					links = append(links, lp)
				}
			}
			if cDS, okCDS := m["c_dataset"].([]any); okCDS && len(cDS) > 0 {
				var parts []string
				for _, p := range cDS {
					if ps := wave2cEconPlain(p, 40); ps != "" {
						parts = append(parts, ps)
					}
				}
				if len(parts) > 0 {
					rec["datasetPath"] = strings.Join(parts, "/")
				}
			}
			for _, linkKey := range []string{"c_variablesLink", "c_examplesLink"} {
				if extraLink := SanitizeSchemaHTTPSURL(m[linkKey], origURL); extraLink != "" && !seen[extraLink] {
					seen[extraLink] = true
					links = append(links, extraLink)
				}
			}
			recs = append(recs, rec)
			rows = append(rows, []string{dTitle, vintage, mod, ident})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "U.S. Census Bureau Data Catalog"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Datasets**: %d returned of %d", len(recs), len(dsArr)),
			"## Datasets\n\n" + formatDeclarativeGFMTable([]string{"Title", "Vintage", "Modified", "Identifier"}, rows),
		}
		truncated := len(dsArr) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cEconIntPtr(len(dsArr)),
			Returned:  wave2cEconIntPtr(len(recs)),
			Truncated: wave2cEconBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	if varsMap, okVars := obj["variables"].(map[string]any); okVars && len(varsMap) > 0 {
		keys := make([]string, 0, len(varsMap))
		for k := range varsMap {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var recs []map[string]any
		var rows [][]string
		for _, k := range keys {
			if len(recs) >= wave2cEconMaxRecords {
				break
			}
			vm, okVM := varsMap[k].(map[string]any)
			if !okVM {
				continue
			}
			label := wave2cEconPlain(vm["label"], 180)
			concept := wave2cEconPlain(vm["concept"], 160)
			recs = append(recs, map[string]any{
				"source":   "census-variables",
				"variable": k,
				"label":    label,
				"concept":  concept,
			})
			rows = append(rows, []string{k, label, concept})
		}
		if len(recs) == 0 {
			return nil, false
		}
		truncated := len(keys) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     "U.S. Census API Variables",
			Markdown:  "# U.S. Census API Variables\n\n" + formatDeclarativeGFMTable([]string{"Variable", "Label", "Concept"}, rows),
			Records:   recs,
			Total:     wave2cEconIntPtr(len(keys)),
			Returned:  wave2cEconIntPtr(len(recs)),
			Truncated: wave2cEconBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	return nil, false
}

func frozenBatch36FormatNasdaqDataLinkCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}

	var ds map[string]any
	if m, isMap := obj["dataset"].(map[string]any); isMap {
		ds = m
	} else if m, isMap := obj["dataset_data"].(map[string]any); isMap {
		ds = m
	}
	if ds != nil {
		dbCode := wave3FinPlain(ds["database_code"], 60)
		dsCode := wave3FinPlain(ds["dataset_code"], 80)
		name := wave3FinPlain(ds["name"], 220)
		desc := wave3FinPlain(ds["description"], 400)
		freq := wave3FinPlain(ds["frequency"], 40)
		newest := wave3FinPlain(ds["newest_available_date"], 30)
		oldest := wave3FinPlain(ds["oldest_available_date"], 30)

		rawCols, _ := ds["column_names"].([]any)
		rawRows, _ := ds["data"].([]any)
		if len(rawCols) == 0 && len(rawRows) == 0 {
			return nil, false
		}
		cols := make([]string, 0, len(rawCols))
		for _, c := range rawCols {
			cols = append(cols, wave3FinFirstNonEmpty(wave3FinPlain(c, 60), "Value"))
		}
		if len(cols) == 0 && len(rawRows) > 0 {
			if firstArr, ok := rawRows[0].([]any); ok {
				for i := range firstArr {
					if i == 0 {
						cols = append(cols, "Date")
					} else {
						cols = append(cols, fmt.Sprintf("Col %d", i))
					}
				}
			}
		}
		if len(cols) == 0 {
			return nil, false
		}

		title := name
		if title == "" && dbCode != "" && dsCode != "" {
			title = dbCode + "/" + dsCode
		} else if title == "" {
			title = "Nasdaq Data Link Dataset"
		}
		if dbCode != "" && dsCode != "" && !strings.Contains(title, dbCode+"/"+dsCode) {
			title = fmt.Sprintf("%s (%s/%s)", title, dbCode, dsCode)
		}

		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		if dbCode != "" || dsCode != "" {
			md.WriteString("- **Dataset:** `")
			md.WriteString(sanitizeDeclInlineCodeVal(wave3FinFirstNonEmpty(dbCode+"/"+dsCode, dsCode)))
			md.WriteString("`\n")
		}
		if freq != "" {
			md.WriteString("- **Frequency:** ")
			md.WriteString(escapeDeclMarkdownBrackets(freq))
			md.WriteByte('\n')
		}
		if oldest != "" || newest != "" {
			md.WriteString("- **Date Range:** ")
			md.WriteString(escapeDeclMarkdownBrackets(wave3FinFirstNonEmpty(oldest, "?")))
			md.WriteString(" to ")
			md.WriteString(escapeDeclMarkdownBrackets(wave3FinFirstNonEmpty(newest, "?")))
			md.WriteByte('\n')
		}
		if desc != "" {
			md.WriteString("- **Description:** ")
			md.WriteString(escapeDeclMarkdownBrackets(desc))
			md.WriteByte('\n')
		}

		maxCols := len(cols)
		if maxCols > 8 {
			maxCols = 8
		}
		hdr := cols[:maxCols]
		total := len(rawRows)
		var tblRows [][]string
		var records []map[string]any
		for i, rr := range rawRows {
			if i >= wave3FinanceMaxRecords {
				break
			}
			arr, ok := rr.([]any)
			if !ok {
				continue
			}
			rowCells := make([]string, maxCols)
			rec := map[string]any{}
			for c := 0; c < maxCols && c < len(arr); c++ {
				val := wave3FinPlain(arr[c], 120)
				rowCells[c] = val
				rec[hdr[c]] = val
			}
			tblRows = append(tblRows, rowCells)
			records = append(records, rec)
		}
		if len(tblRows) > 0 {
			md.WriteString("\n## Observations\n\n")
			md.WriteString(waveCommonBuildGFMTable(hdr, tblRows))
		}
		doc := &DeclarativeFormattedDoc{
			Title:       title,
			Description: desc,
			Markdown:    md.String(),
			Records:     records,
			Total:       wave3FinIntPtr(total),
			Returned:    wave3FinIntPtr(len(records)),
		}
		if total > len(records) {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
		if safe := wave3FinSafeHTTPSLink(origURL, ""); safe != "" {
			doc.Links = []string{safe}
		}
		return doc, true
	}

	if dt, isDT := obj["datatable"].(map[string]any); isDT {
		rawCols, _ := dt["columns"].([]any)
		rawRows, _ := dt["data"].([]any)
		if len(rawCols) == 0 && len(rawRows) == 0 {
			return nil, false
		}
		cols := make([]string, 0, len(rawCols))
		for _, c := range rawCols {
			if cm, ok := c.(map[string]any); ok {
				cols = append(cols, wave3FinFirstNonEmpty(wave3FinPlain(cm["name"], 60), "col"))
			}
		}
		if len(cols) == 0 {
			return nil, false
		}
		maxCols := len(cols)
		if maxCols > 8 {
			maxCols = 8
		}
		hdr := cols[:maxCols]
		total := len(rawRows)
		var tblRows [][]string
		var records []map[string]any
		for i, rr := range rawRows {
			if i >= wave3FinanceMaxRecords {
				break
			}
			arr, ok := rr.([]any)
			if !ok {
				continue
			}
			rowCells := make([]string, maxCols)
			rec := map[string]any{}
			for c := 0; c < maxCols && c < len(arr); c++ {
				val := wave3FinPlain(arr[c], 120)
				rowCells[c] = val
				rec[hdr[c]] = val
			}
			tblRows = append(tblRows, rowCells)
			records = append(records, rec)
		}
		if len(tblRows) == 0 {
			return nil, false
		}
		title := "Nasdaq Data Link Datatable"
		if u, err := url.Parse(origURL); err == nil {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) >= 5 {
				tName := strings.TrimSuffix(parts[4], ".json")
				title = fmt.Sprintf("Nasdaq Data Link Datatable: %s/%s", parts[3], tName)
			}
		}
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		md.WriteString(fmt.Sprintf("- **Columns:** %s\n", escapeDeclMarkdownBrackets(strings.Join(cols, ", "))))
		md.WriteString(fmt.Sprintf("- **Rows Returned:** %d\n\n", len(records)))
		md.WriteString("## Table Rows\n\n")
		md.WriteString(waveCommonBuildGFMTable(hdr, tblRows))

		nextCursor := ""
		if meta, ok := obj["meta"].(map[string]any); ok {
			nextCursor = wave3FinPlain(meta["next_cursor_id"], 120)
		}
		doc := &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md.String(),
			Records:  records,
			Total:    wave3FinIntPtr(total),
			Returned: wave3FinIntPtr(len(records)),
		}
		if total > len(records) || nextCursor != "" {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = wave3FinFirstNonEmpty(nextCursor, strconv.Itoa(len(records)))
		}
		if safe := wave3FinSafeHTTPSLink(origURL, ""); safe != "" {
			doc.Links = []string{safe}
		}
		return doc, true
	}

	return nil, false
}

func frozenBatch36FormatFinraCore(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || len(obj) == 0 {
		return nil, false
	}
	if _, hasErr := obj["error"]; hasErr {
		return nil, false
	}
	hitsObj, okH := obj["hits"].(map[string]any)
	if !okH {
		return nil, false
	}
	totalVal := 0
	if tv, okT := wave2UpgradedFloatVal(hitsObj["total"]); okT {
		totalVal = int(tv)
	}
	hitsArr, okArr := hitsObj["hits"].([]any)
	if !okArr || len(hitsArr) == 0 || totalVal == 0 {
		return nil, false
	}

	firstHit, okFH := hitsArr[0].(map[string]any)
	if !okFH {
		return nil, false
	}
	srcObj, okS := firstHit["_source"].(map[string]any)
	if !okS || len(srcObj) == 0 {
		return nil, false
	}

	if contentStr, okC := srcObj["content"].(string); okC && strings.TrimSpace(contentStr) != "" {
		innerParsed, okIn := decodeJSONWithNumbers([]byte(strings.TrimSpace(contentStr)))
		if !okIn {
			return nil, false
		}
		inner, okIM := innerParsed.(map[string]any)
		if !okIM || len(inner) == 0 {
			return nil, false
		}
		basic, _ := inner["basicInformation"].(map[string]any)
		if basic == nil {
			return nil, false
		}
		if firmName := wave2UpgradedStringVal(basic["firmName"]); firmName != "" {
			firmID := wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(basic["firmId"]), params["crd"])
			bcScope := wave2UpgradedStringVal(basic["bcScope"])
			iaScope := wave2UpgradedStringVal(basic["iaScope"])
			status := wave2UpgradedStringVal(basic["firmStatus"])
			bdSEC := wave2UpgradedStringVal(basic["bdSECNumber"])
			iaSEC := wave2UpgradedStringVal(basic["iaSECNumber"])
			formedState := wave2UpgradedStringVal(basic["formedState"])
			district := wave2UpgradedStringVal(basic["districtName"])

			var md strings.Builder
			md.WriteString("# ")
			md.WriteString(firmName)
			md.WriteString("\n\n")
			if firmID != "" {
				md.WriteString("- **Firm CRD**: ")
				md.WriteString(firmID)
				md.WriteByte('\n')
			}
			if status != "" {
				md.WriteString("- **Status**: ")
				md.WriteString(status)
				md.WriteByte('\n')
			}
			if bcScope != "" {
				md.WriteString("- **BrokerCheck Scope**: ")
				md.WriteString(bcScope)
				md.WriteByte('\n')
			}
			if iaScope != "" {
				md.WriteString("- **IA Scope**: ")
				md.WriteString(iaScope)
				md.WriteByte('\n')
			}
			if bdSEC != "" {
				md.WriteString("- **BD SEC Number**: ")
				md.WriteString(bdSEC)
				md.WriteByte('\n')
			}
			if iaSEC != "" {
				md.WriteString("- **IA SEC Number**: ")
				md.WriteString(iaSEC)
				md.WriteByte('\n')
			}
			if district != "" {
				md.WriteString("- **District**: ")
				md.WriteString(district)
				md.WriteByte('\n')
			}
			if formedState != "" {
				md.WriteString("- **Formed State**: ")
				md.WriteString(formedState)
				md.WriteByte('\n')
			}
			if discl, okD := inner["disclosures"].([]any); okD {
				md.WriteString(fmt.Sprintf("- **Disclosures**: %d\n", len(discl)))
			}
			rec := map[string]any{
				"type":     "firm",
				"firmName": firmName,
				"crd":      firmID,
				"bcScope":  bcScope,
				"iaScope":  iaScope,
				"status":   status,
				"url":      origURL,
			}
			return &DeclarativeFormattedDoc{
				Title:    firmName,
				Markdown: strings.TrimSpace(md.String()),
				Records:  []map[string]any{rec},
			}, true
		}

		first := wave2UpgradedStringVal(basic["firstName"])
		mid := wave2UpgradedStringVal(basic["middleName"])
		last := wave2UpgradedStringVal(basic["lastName"])
		fullName := strings.TrimSpace(strings.Join([]string{first, mid, last}, " "))
		fullName = waveCommonCollapseSpace(fullName)
		if fullName == "" {
			return nil, false
		}
		indID := wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(basic["individualId"]), params["crd"])
		bcScope := wave2UpgradedStringVal(basic["bcScope"])
		iaScope := wave2UpgradedStringVal(basic["iaScope"])
		daysInd := wave2UpgradedStringVal(basic["daysInIndustry"])
		disclFlag := wave2UpgradedStringVal(inner["disclosureFlag"])
		examsCount := wave2UpgradedStringVal(inner["examsCount"])

		var currentFirms []string
		if curEmps, okCE := inner["currentEmployments"].([]any); okCE {
			for _, ce := range curEmps {
				if cm, okCM := ce.(map[string]any); okCM {
					fn := wave2UpgradedStringVal(cm["firmName"])
					fid := wave2UpgradedStringVal(cm["firmId"])
					if fn != "" {
						if fid != "" {
							currentFirms = append(currentFirms, fmt.Sprintf("%s (CRD %s)", fn, fid))
						} else {
							currentFirms = append(currentFirms, fn)
						}
					}
				}
			}
		}

		var states []string
		if regStates, okRS := inner["registeredStates"].([]any); okRS {
			for _, rs := range regStates {
				if rm, okRM := rs.(map[string]any); okRM {
					if st := wave2UpgradedStringVal(rm["state"]); st != "" {
						states = append(states, st)
					}
				}
			}
			sort.Strings(states)
		}

		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(fullName)
		md.WriteString("\n\n")
		if indID != "" {
			md.WriteString("- **CRD Number**: ")
			md.WriteString(indID)
			md.WriteByte('\n')
		}
		if bcScope != "" {
			md.WriteString("- **BrokerCheck Scope**: ")
			md.WriteString(bcScope)
			md.WriteByte('\n')
		}
		if iaScope != "" {
			md.WriteString("- **IA Scope**: ")
			md.WriteString(iaScope)
			md.WriteByte('\n')
		}
		if len(currentFirms) > 0 {
			md.WriteString("- **Current Registrations**: ")
			md.WriteString(strings.Join(currentFirms, "; "))
			md.WriteByte('\n')
		}
		if daysInd != "" {
			md.WriteString("- **Days in Industry**: ")
			md.WriteString(daysInd)
			md.WriteByte('\n')
		}
		if disclFlag != "" {
			md.WriteString("- **Disclosure Flag**: ")
			md.WriteString(disclFlag)
			md.WriteByte('\n')
		}
		if examsCount != "" {
			md.WriteString("- **Exams Passed**: ")
			md.WriteString(examsCount)
			md.WriteByte('\n')
		}
		if len(states) > 0 {
			md.WriteString("- **Registered States**: ")
			md.WriteString(strings.Join(states, ", "))
			md.WriteByte('\n')
		}

		rec := map[string]any{
			"type":    "individual",
			"name":    fullName,
			"crd":     indID,
			"bcScope": bcScope,
			"iaScope": iaScope,
			"url":     origURL,
		}
		if len(currentFirms) > 0 {
			rec["currentEmployments"] = currentFirms
		}
		if disclFlag != "" {
			rec["disclosureFlag"] = disclFlag
		}
		return &DeclarativeFormattedDoc{
			Title:    fullName,
			Markdown: strings.TrimSpace(md.String()),
			Records:  []map[string]any{rec},
		}, true
	}

	var records []map[string]any
	var md strings.Builder
	md.WriteString("# FINRA BrokerCheck Search Results\n\n| Name | CRD | Scope |\n|---|---|---|\n")
	for _, h := range hitsArr {
		if len(records) >= wave2UpgradedMaxRecords {
			break
		}
		hm, okHM := h.(map[string]any)
		if !okHM {
			continue
		}
		s, okSM := hm["_source"].(map[string]any)
		if !okSM {
			continue
		}
		var name, crd, scope string
		if fn := wave2UpgradedStringVal(s["firm_name"]); fn != "" {
			name = fn
			crd = wave2UpgradedStringVal(s["firm_source_id"])
			scope = wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(s["firm_scope"]), wave2UpgradedStringVal(s["firm_ia_scope"]))
		} else {
			name = strings.TrimSpace(waveCommonCollapseSpace(strings.Join([]string{
				wave2UpgradedStringVal(s["ind_firstname"]),
				wave2UpgradedStringVal(s["ind_middlename"]),
				wave2UpgradedStringVal(s["ind_lastname"]),
			}, " ")))
			crd = wave2UpgradedStringVal(s["ind_source_id"])
			scope = wave2UpgradedFirstNonEmpty(wave2UpgradedStringVal(s["ind_bc_scope"]), wave2UpgradedStringVal(s["ind_ia_scope"]))
		}
		if name == "" && crd == "" {
			continue
		}
		md.WriteString(fmt.Sprintf("| %s | %s | %s |\n",
			strings.ReplaceAll(name, "|", "/"),
			strings.ReplaceAll(crd, "|", "/"),
			strings.ReplaceAll(scope, "|", "/")))
		records = append(records, map[string]any{
			"name":  name,
			"crd":   crd,
			"scope": scope,
		})
	}
	if len(records) == 0 {
		return nil, false
	}
	if totalVal < len(records) {
		totalVal = len(records)
	}
	return &DeclarativeFormattedDoc{
		Title:     "FINRA BrokerCheck Search Results",
		Markdown:  strings.TrimSpace(md.String()),
		Records:   records,
		Total:     wave2UpgradedIntPtr(totalVal),
		Returned:  wave2UpgradedIntPtr(len(records)),
		Truncated: wave2UpgradedBoolPtr(totalVal > len(records)),
	}, true
}

func frozenBatch36FormatIMDbDatasetsTSVCore(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\ufeff"))
	if trimmed == "" {
		return nil, false
	}
	probeLen := len(trimmed)
	if probeLen > 2048 {
		probeLen = 2048
	}
	low := asciiLowerExtractString(trimmed[:probeLen])
	if strings.HasPrefix(low, "<!doctype") || strings.HasPrefix(low, "<html") ||
		strings.Contains(low, "<error><code") || strings.Contains(low, "nosuchkey") || strings.Contains(low, "accessdenied") {
		return nil, false
	}

	lines := strings.Split(trimmed, "\n")
	if len(lines) < 2 {
		return nil, false
	}
	headerLine := strings.TrimRight(lines[0], "\r")
	headers := strings.Split(headerLine, "\t")
	if len(headers) < 2 {
		return nil, false
	}
	cleanHeaders := make([]string, len(headers))
	for i, h := range headers {
		cleanHeaders[i] = SanitizeSchemaPlainField(strings.TrimSpace(h), 64)
		if cleanHeaders[i] == "" {
			cleanHeaders[i] = fmt.Sprintf("col_%d", i+1)
		}
	}

	var rows [][]string
	var recs []map[string]any
	for _, rawLine := range lines[1:] {
		if len(recs) >= wave3MediaMaxRecords {
			break
		}
		line := strings.TrimRight(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) < len(cleanHeaders) {
			continue
		}
		rowCells := make([]string, len(cleanHeaders))
		rec := map[string]any{
			"nonCommercialLicense": true,
			"license":              "IMDb Non-Commercial Datasets",
		}
		for i, hdr := range cleanHeaders {
			val := strings.TrimSpace(cols[i])
			if val == `\N` || val == "" {
				rowCells[i] = "-"
			} else {
				cleanVal := SanitizeSchemaPlainField(val, 140)
				rowCells[i] = escapeDeclMarkdownBrackets(wave3MediaFirstNonEmpty(cleanVal, "-"))
				rec[hdr] = cleanVal
			}
		}
		rows = append(rows, rowCells)
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}

	datasetName := "IMDb Non-Commercial Dataset"
	if idx := strings.LastIndexByte(origURL, '/'); idx >= 0 && idx+1 < len(origURL) {
		filePart := origURL[idx+1:]
		if q := strings.IndexByte(filePart, '?'); q >= 0 {
			filePart = filePart[:q]
		}
		if cleanFile := SanitizeSchemaPlainField(filePart, 80); cleanFile != "" {
			datasetName = "IMDb Non-Commercial Datasets: " + cleanFile
		}
	}

	escapedHeaders := make([]string, len(cleanHeaders))
	for i, h := range cleanHeaders {
		escapedHeaders[i] = escapeDeclMarkdownBrackets(h)
	}
	notice := "- **License**: IMDb Non-Commercial Datasets (`nonCommercialLicense: true`) — Personal and non-commercial use only per IMDb Non-Commercial Datasets terms."
	md := "# " + escapeDeclMarkdownBrackets(datasetName) + "\n\n" + notice + "\n\n" + formatDeclarativeGFMTable(escapedHeaders, rows)
	return &DeclarativeFormattedDoc{
		Title:       datasetName,
		Description: "IMDb Non-Commercial Datasets TSV sample (nonCommercialLicense: true).",
		Markdown:    md,
		Records:     recs,
	}, true
}

func frozenBatch36FormatStateLegislaturesCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave2cLawJSONErrorOpts) {
		return nil, false
	}
	if billObj, okB := obj["bill"].(map[string]any); okB && len(billObj) > 0 {
		return frozenBatch36FormatLegiScanBill(billObj, origURL)
	}
	if mlObj, okML := obj["masterlist"].(map[string]any); okML && len(mlObj) > 0 {
		return frozenBatch36FormatLegiScanMasterList(mlObj, origURL)
	}
	if srObj, okSR := obj["searchresult"].(map[string]any); okSR && len(srObj) > 0 {
		return frozenBatch36FormatLegiScanSearch(srObj, origURL)
	}
	if results, okR := obj["results"].([]any); okR {
		return frozenBatch36FormatOpenStatesList(obj, results, origURL)
	}
	if ident := wave2cLawPlain(obj["identifier"], 64); ident != "" && (obj["jurisdiction"] != nil || obj["session"] != nil || obj["openstates_url"] != nil) {
		return frozenBatch36FormatOpenStatesBill(obj, ident, origURL)
	}
	if name := wave2cLawPlain(obj["name"], 160); name != "" && obj["legislative_sessions"] != nil {
		return frozenBatch36FormatOpenStatesJurisdiction(obj, name, origURL)
	}
	return nil, false
}

func frozenBatch36FormatLegiScanBill(bill map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	bID := wave2cLawPlain(bill["bill_id"], 32)
	bNum := wave2cLawPlain(bill["bill_number"], 48)
	title := firstNonEmptyWave2a(wave2cLawPlain(bill["title"], 360), bNum, bID)
	if title == "" {
		return nil, false
	}
	state := wave2cLawPlain(bill["state"], 16)
	desc := wave2cLawPlain(bill["description"], 1000)
	statusDate := normalizeISODateWave2a(jsonScalarToString(bill["status_date"]))
	billURL := wave2cLawAbsHTTPSURL(bill["url"], origURL)
	stateLink := wave2cLawAbsHTTPSURL(bill["state_link"], origURL)

	var sessTitle string
	if sess, okS := bill["session"].(map[string]any); okS {
		sessTitle = firstNonEmptyWave2a(wave2cLawPlain(sess["session_title"], 120), wave2cLawPlain(sess["session_name"], 120))
	}
	var sponsors []string
	if rawSp, okSp := bill["sponsors"].([]any); okSp {
		for _, rs := range rawSp {
			if sm, okM := rs.(map[string]any); okM {
				if nm := wave2cLawPlain(sm["name"], 100); nm != "" {
					sponsors = append(sponsors, nm)
				}
			}
			if len(sponsors) >= 8 {
				break
			}
		}
	}

	rec := map[string]any{
		"source": "legiscan",
		"title":  title,
	}
	if bID != "" {
		rec["billId"] = bID
	}
	if bNum != "" {
		rec["billNumber"] = bNum
	}
	if state != "" {
		rec["state"] = state
	}
	if sessTitle != "" {
		rec["session"] = sessTitle
	}
	if statusDate != "" {
		rec["statusDate"] = statusDate
	}
	if len(sponsors) > 0 {
		rec["sponsors"] = sponsors
	}
	if billURL != "" {
		rec["url"] = billURL
	} else if stateLink != "" {
		rec["url"] = stateLink
	}

	var bullets []string
	if bNum != "" {
		bullets = append(bullets, "- **Bill Number**: `"+bNum+"`")
	}
	if state != "" {
		bullets = append(bullets, "- **State**: "+state)
	}
	if sessTitle != "" {
		bullets = append(bullets, "- **Session**: "+sessTitle)
	}
	if statusDate != "" {
		bullets = append(bullets, "- **Status Date**: "+statusDate)
	}
	if len(sponsors) > 0 {
		bullets = append(bullets, "- **Sponsors**: "+strings.Join(sponsors, "; "))
	}
	if billURL != "" {
		bullets = append(bullets, "- **LegiScan URL**: "+billURL)
	}
	if stateLink != "" {
		bullets = append(bullets, "- **State Link**: "+stateLink)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" && desc != title {
		blocks = append(blocks, desc)
	}
	var links []string
	if billURL != "" {
		links = append(links, billURL)
	}
	if stateLink != "" && stateLink != billURL {
		links = append(links, stateLink)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   wave2cLawPlain(desc, 280),
		PublishedTime: statusDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2aIntPtr(1),
		Returned:      wave2aIntPtr(1),
		Truncated:     wave2aBoolPtr(false),
	}, true
}

func frozenBatch36FormatLegiScanMasterList(ml map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var sessName string
	if sess, okS := ml["session"].(map[string]any); okS {
		sessName = firstNonEmptyWave2a(wave2cLawPlain(sess["session_title"], 120), wave2cLawPlain(sess["session_name"], 120))
	}
	var keys []string
	for k := range ml {
		if k == "session" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		ni, errI := strconv.Atoi(keys[i])
		nj, errJ := strconv.Atoi(keys[j])
		if errI == nil && errJ == nil {
			return ni < nj
		}
		return keys[i] < keys[j]
	})
	total := len(keys)
	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	for _, k := range keys {
		bm, okM := ml[k].(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		num := wave2cLawPlain(bm["number"], 40)
		title := firstNonEmptyWave2a(wave2cLawPlain(bm["title"], 240), num)
		if title == "" {
			continue
		}
		lastAct := wave2cLawPlain(bm["last_action"], 180)
		lastDate := normalizeISODateWave2a(jsonScalarToString(bm["last_action_date"]))
		bURL := wave2cLawAbsHTTPSURL(bm["url"], origURL)
		rec := map[string]any{"source": "legiscan", "number": num, "title": title}
		if lastDate != "" {
			rec["lastActionDate"] = lastDate
		}
		if bURL != "" {
			rec["url"] = bURL
			links = append(links, bURL)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(num),
			wave2cLawSafeCell(title),
			wave2cLawSafeCell(lastAct),
			wave2cLawSafeCell(lastDate),
		})
	}
	if len(recs) == 0 && total > 0 {
		return nil, false
	}
	docTitle := "LegiScan Master List"
	if sessName != "" {
		docTitle += ": " + sessName
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(docTitle),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Bills\n\n"+formatDeclarativeGFMTable([]string{"Bill", "Title", "Last Action", "Date"}, rows))
	}
	out := &DeclarativeFormattedDoc{
		Title:     docTitle,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

func frozenBatch36FormatLegiScanSearch(sr map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	total := 0
	if sum, okS := sr["summary"].(map[string]any); okS {
		if cnt, okC := wave2cLawNonNegInt(sum["count"]); okC {
			total = cnt
		}
	}
	var keys []string
	for k := range sr {
		if k == "summary" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		ni, errI := strconv.Atoi(keys[i])
		nj, errJ := strconv.Atoi(keys[j])
		if errI == nil && errJ == nil {
			return ni < nj
		}
		return keys[i] < keys[j]
	})
	if total == 0 {
		total = len(keys)
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	for _, k := range keys {
		bm, okM := sr[k].(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		num := wave2cLawPlain(bm["bill_number"], 40)
		state := wave2cLawPlain(bm["state"], 16)
		title := firstNonEmptyWave2a(wave2cLawPlain(bm["title"], 240), num)
		if title == "" {
			continue
		}
		lastDate := normalizeISODateWave2a(jsonScalarToString(bm["last_action_date"]))
		bURL := wave2cLawAbsHTTPSURL(bm["url"], origURL)
		rec := map[string]any{"source": "legiscan", "billNumber": num, "state": state, "title": title}
		if bURL != "" {
			rec["url"] = bURL
			links = append(links, bURL)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(state),
			wave2cLawSafeCell(num),
			wave2cLawSafeCell(title),
			wave2cLawSafeCell(lastDate),
		})
	}
	if total > len(recs) {
		truncated = true
	}
	docTitle := "LegiScan Bill Search Results"
	blocks := []string{
		"# " + docTitle,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Results\n\n"+formatDeclarativeGFMTable([]string{"State", "Bill", "Title", "Last Action Date"}, rows))
	} else {
		blocks = append(blocks, "No bills found.")
	}
	return &DeclarativeFormattedDoc{
		Title:     docTitle,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}, true
}

func frozenBatch36FormatOpenStatesBill(obj map[string]any, ident, origURL string) (*DeclarativeFormattedDoc, bool) {
	title := firstNonEmptyWave2a(wave2cLawPlain(obj["title"], 360), ident)
	sess := wave2cLawPlain(obj["session"], 64)
	var jurName string
	if jm, okJ := obj["jurisdiction"].(map[string]any); okJ {
		jurName = wave2cLawPlain(jm["name"], 80)
	}
	createdAt := normalizeISODateWave2a(jsonScalarToString(obj["created_at"]))
	updatedAt := normalizeISODateWave2a(jsonScalarToString(obj["updated_at"]))
	osURL := wave2cLawAbsHTTPSURL(obj["openstates_url"], origURL)

	var subjects []string
	if rawSub, okS := obj["subject"].([]any); okS {
		for _, rs := range rawSub {
			if s := wave2cLawPlain(rs, 64); s != "" {
				subjects = append(subjects, s)
			}
			if len(subjects) >= 8 {
				break
			}
		}
	}
	var sponsors []string
	if rawSp, okSp := obj["sponsorships"].([]any); okSp {
		for _, rs := range rawSp {
			if sm, okM := rs.(map[string]any); okM {
				if nm := wave2cLawPlain(sm["name"], 100); nm != "" {
					sponsors = append(sponsors, nm)
				}
			}
			if len(sponsors) >= 8 {
				break
			}
		}
	}
	var latestAction string
	if rawAct, okA := obj["actions"].([]any); okA && len(rawAct) > 0 {
		if am, okM := rawAct[len(rawAct)-1].(map[string]any); okM {
			latestAction = wave2cLawPlain(am["description"], 300)
		}
	}

	rec := map[string]any{
		"source":     "openstates",
		"identifier": ident,
		"title":      title,
	}
	if jurName != "" {
		rec["jurisdiction"] = jurName
	}
	if sess != "" {
		rec["session"] = sess
	}
	if updatedAt != "" {
		rec["updatedAt"] = updatedAt
	}
	if len(subjects) > 0 {
		rec["subjects"] = subjects
	}
	if len(sponsors) > 0 {
		rec["sponsors"] = sponsors
	}
	if osURL != "" {
		rec["url"] = osURL
	}

	var bullets []string
	bullets = append(bullets, "- **Identifier**: `"+ident+"`")
	if jurName != "" {
		bullets = append(bullets, "- **Jurisdiction**: "+jurName)
	}
	if sess != "" {
		bullets = append(bullets, "- **Session**: "+sess)
	}
	if createdAt != "" {
		bullets = append(bullets, "- **Created**: "+createdAt)
	}
	if updatedAt != "" {
		bullets = append(bullets, "- **Updated**: "+updatedAt)
	}
	if len(subjects) > 0 {
		bullets = append(bullets, "- **Subjects**: "+strings.Join(subjects, ", "))
	}
	if len(sponsors) > 0 {
		bullets = append(bullets, "- **Sponsors**: "+strings.Join(sponsors, "; "))
	}
	if latestAction != "" {
		bullets = append(bullets, "- **Latest Action**: "+latestAction)
	}
	if osURL != "" {
		bullets = append(bullets, "- **Open States URL**: "+osURL)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	var links []string
	if osURL != "" {
		links = append(links, osURL)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   wave2cLawPlain(latestAction, 280),
		PublishedTime: firstNonEmptyWave2a(createdAt, updatedAt),
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2aIntPtr(1),
		Returned:      wave2aIntPtr(1),
		Truncated:     wave2aBoolPtr(false),
	}, true
}

func frozenBatch36FormatOpenStatesJurisdiction(obj map[string]any, name, _ string) (*DeclarativeFormattedDoc, bool) {
	id := wave2cLawPlain(obj["id"], 160)
	cls := wave2cLawPlain(obj["classification"], 48)
	var rows [][]string
	if rawSess, okS := obj["legislative_sessions"].([]any); okS {
		for _, rs := range rawSess {
			sm, okM := rs.(map[string]any)
			if !okM {
				continue
			}
			if len(rows) >= wave2cLawMaxRecords {
				break
			}
			rows = append(rows, []string{
				wave2cLawSafeCell(wave2cLawPlain(sm["identifier"], 48)),
				wave2cLawSafeCell(wave2cLawPlain(sm["name"], 120)),
				wave2cLawSafeCell(normalizeISODateWave2a(jsonScalarToString(sm["start_date"]))),
				wave2cLawSafeCell(normalizeISODateWave2a(jsonScalarToString(sm["end_date"]))),
			})
		}
	}
	rec := map[string]any{"source": "openstates", "name": name}
	if id != "" {
		rec["id"] = id
	}
	if cls != "" {
		rec["classification"] = cls
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(name)}
	if len(rows) > 0 {
		blocks = append(blocks, "## Legislative Sessions\n\n"+formatDeclarativeGFMTable([]string{"Session", "Name", "Start", "End"}, rows))
	}
	return &DeclarativeFormattedDoc{
		Title:     name,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   []map[string]any{rec},
		Total:     wave2aIntPtr(1),
		Returned:  wave2aIntPtr(1),
		Truncated: wave2aBoolPtr(false),
	}, true
}

func frozenBatch36FormatOpenStatesList(root map[string]any, results []any, origURL string) (*DeclarativeFormattedDoc, bool) {
	total := len(results)
	if pg, okP := root["pagination"].(map[string]any); okP {
		if ti, okT := wave2cLawNonNegInt(pg["total_items"]); okT {
			total = ti
		}
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	for _, rr := range results {
		rm, okM := rr.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		ident := wave2cLawPlain(rm["identifier"], 64)
		title := firstNonEmptyWave2a(wave2cLawPlain(rm["title"], 240), wave2cLawPlain(rm["name"], 200), ident)
		if title == "" {
			continue
		}
		var jur string
		if jm, okJ := rm["jurisdiction"].(map[string]any); okJ {
			jur = wave2cLawPlain(jm["name"], 64)
		}
		sess := wave2cLawPlain(rm["session"], 48)
		updated := normalizeISODateWave2a(jsonScalarToString(rm["updated_at"]))
		u := wave2cLawAbsHTTPSURL(rm["openstates_url"], origURL)
		rec := map[string]any{"source": "openstates", "title": title}
		if ident != "" {
			rec["identifier"] = ident
		}
		if jur != "" {
			rec["jurisdiction"] = jur
		}
		if sess != "" {
			rec["session"] = sess
		}
		if u != "" {
			rec["url"] = u
			links = append(links, u)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(jur),
			wave2cLawSafeCell(firstNonEmptyWave2a(ident, sess)),
			wave2cLawSafeCell(title),
			wave2cLawSafeCell(updated),
		})
	}
	if len(recs) == 0 && len(results) > 0 {
		return nil, false
	}
	if total > len(recs) {
		truncated = true
	}
	title := "Open States Legislative Records"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Records\n\n"+formatDeclarativeGFMTable([]string{"Jurisdiction", "Identifier", "Title", "Updated"}, rows))
	} else {
		blocks = append(blocks, "No records found.")
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

func frozenBatch36FormatHathiTrustCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave2cIpJSONErrorOpts) {
		return nil, false
	}

	recordsMap, _ := obj["records"].(map[string]any)
	itemsArr, _ := obj["items"].([]any)

	if len(recordsMap) == 0 && len(itemsArr) == 0 {
		return nil, false
	}

	recKeys := make([]string, 0, len(recordsMap))
	for k := range recordsMap {
		recKeys = append(recKeys, k)
	}
	sort.Strings(recKeys)

	var recs []map[string]any
	var bullets []string
	var links []string
	seenLinks := make(map[string]bool)
	var firstTitle, firstYear string

	for _, rk := range recKeys {
		if len(recs) >= wave2cIpArchivesMaxRecords {
			break
		}
		rm, okRM := recordsMap[rk].(map[string]any)
		if !okRM {
			continue
		}
		recURL := SanitizeSchemaHTTPSURL(jsonScalarToString(rm["recordURL"]), origURL)
		title := ""
		if titles, okT := rm["titles"].([]any); okT && len(titles) > 0 {
			title = wave2cIpPlain(titles[0], 240)
		}
		if firstTitle == "" && title != "" {
			firstTitle = title
		}
		var isbns []string
		if rawISBNs, okI := rm["isbns"].([]any); okI {
			for _, iv := range rawISBNs {
				if v := wave2cIpValidateISBN(jsonScalarToString(iv)); v != "" {
					isbns = append(isbns, v)
					if len(isbns) >= 4 {
						break
					}
				}
			}
		}
		var issns []string
		if rawISSNs, okI := rm["issns"].([]any); okI {
			for _, iv := range rawISSNs {
				if v := wave2cIpValidateISSN(jsonScalarToString(iv)); v != "" {
					issns = append(issns, v)
					if len(issns) >= 4 {
						break
					}
				}
			}
		}
		var oclcs []string
		if rawOCLCs, okO := rm["oclcs"].([]any); okO {
			for _, ov := range rawOCLCs {
				if v := wave2cIpValidateOCLC(jsonScalarToString(ov)); v != "" {
					oclcs = append(oclcs, v)
					if len(oclcs) >= 4 {
						break
					}
				}
			}
		}
		var lccns []string
		if rawLCCNs, okL := rm["lccns"].([]any); okL {
			for _, lv := range rawLCCNs {
				if v := wave2cIpValidateLCCN(jsonScalarToString(lv)); v != "" {
					lccns = append(lccns, v)
					if len(lccns) >= 4 {
						break
					}
				}
			}
		}
		pubYear := ""
		if pd, okPD := rm["publishDates"].([]any); okPD && len(pd) > 0 {
			pubYear = wave2cIpNormalizeDate(jsonScalarToString(pd[0]))
		}
		if firstYear == "" && pubYear != "" {
			firstYear = pubYear
		}

		rec := map[string]any{
			"source":   "hathitrust",
			"recordId": rk,
		}
		if title != "" {
			rec["title"] = title
		}
		if recURL != "" {
			rec["url"] = recURL
			if !seenLinks[recURL] {
				seenLinks[recURL] = true
				links = append(links, recURL)
			}
		}
		if len(isbns) > 0 {
			rec["isbns"] = isbns
		}
		if len(issns) > 0 {
			rec["issns"] = issns
		}
		if len(oclcs) > 0 {
			rec["oclcs"] = oclcs
		}
		if len(lccns) > 0 {
			rec["lccns"] = lccns
		}
		if pubYear != "" {
			rec["publishDate"] = pubYear
		}
		recs = append(recs, rec)

		if len(bullets) < 8 {
			bullets = append(bullets, "- **Record ID**: `"+wave2cIpPlain(rk, 32)+"`")
			if pubYear != "" {
				bullets = append(bullets, "- **Published**: "+pubYear)
			}
			if len(isbns) > 0 {
				bullets = append(bullets, "- **ISBN**: `"+strings.Join(isbns, "`, `")+"`")
			}
			if len(oclcs) > 0 {
				bullets = append(bullets, "- **OCLC**: `"+strings.Join(oclcs, "`, `")+"`")
			}
			if len(lccns) > 0 {
				bullets = append(bullets, "- **LCCN**: `"+strings.Join(lccns, "`, `")+"`")
			}
		}
	}

	var rows [][]string
	for _, it := range itemsArr {
		if len(rows) >= wave2cIpArchivesMaxRecords {
			break
		}
		im, okIM := it.(map[string]any)
		if !okIM {
			continue
		}
		htid := wave2cIpPlain(im["htid"], 80)
		orig := wave2cIpPlain(im["orig"], 120)
		rights := wave2cIpPlain(wave2cIpFirstNonEmpty(jsonScalarToString(im["usRightsString"]), jsonScalarToString(im["rightsCode"])), 80)
		lastUpd := wave2cIpNormalizeDate(jsonScalarToString(im["lastUpdate"]))
		itemURL := SanitizeSchemaHTTPSURL(jsonScalarToString(im["itemURL"]), origURL)
		if htid == "" && itemURL == "" {
			continue
		}
		if itemURL != "" && !seenLinks[itemURL] {
			seenLinks[itemURL] = true
			links = append(links, itemURL)
		}
		rows = append(rows, []string{htid, orig, rights, lastUpd, itemURL})
		if len(recs) < wave2cIpArchivesMaxRecords {
			itemRec := map[string]any{
				"source": "hathitrust",
				"htid":   htid,
			}
			if orig != "" {
				itemRec["institution"] = orig
			}
			if rights != "" {
				itemRec["rights"] = rights
			}
			if lastUpd != "" {
				itemRec["lastUpdate"] = lastUpd
			}
			if itemURL != "" {
				itemRec["url"] = itemURL
			}
			recs = append(recs, itemRec)
		}
	}

	if len(recs) == 0 {
		return nil, false
	}

	docTitle := wave2cIpFirstNonEmpty(firstTitle, "HathiTrust Digital Library Record")
	blocks := []string{"# " + escapeDeclMarkdownBrackets(docTitle)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Volumes\n\n"+formatDeclarativeGFMTable([]string{"HTID", "Institution", "Rights", "Updated", "URL"}, rows))
	}
	totalCount := len(recordsMap) + len(itemsArr)
	truncated := len(itemsArr) > len(rows)
	doc := &DeclarativeFormattedDoc{
		Title:         docTitle,
		PublishedTime: firstYear,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2cIpIntPtr(totalCount),
		Returned:      wave2cIpIntPtr(len(recs)),
		Truncated:     wave2cIpBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(rows))
	}
	return doc, true
}

func frozenBatch36FormatRunSignupCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if m["error"] != nil {
		return nil, false
	}

	var races []map[string]any
	if rawRaces, ok := m["races"].([]any); ok {
		for _, item := range rawRaces {
			if im, ok := item.(map[string]any); ok {
				if rm, ok := im["race"].(map[string]any); ok {
					races = append(races, rm)
				} else if im["race_id"] != nil || im["name"] != nil {
					races = append(races, im)
				}
			}
		}
	} else if rm, ok := m["race"].(map[string]any); ok {
		races = append(races, rm)
	}
	if len(races) == 0 {
		return nil, false
	}

	var records []map[string]any
	var sections []string
	var links []string

	for _, r := range races {
		name := wave3CommPlain(r["name"], 220)
		if name == "" {
			continue
		}
		raceID := wave3CommPlain(r["race_id"], 32)
		raceURL := SanitizeSchemaHTTPSURL(r["url"], origURL)
		nextDate := wave3CommNormalizeDate(wave3CommPlain(r["next_date"], 64))
		lastDate := wave3CommNormalizeDate(wave3CommPlain(r["last_date"], 64))
		regOpen := wave3CommPlain(r["is_registration_open"], 16)
		// The API writes T and F; the spec prints them as words.
		switch strings.ToLower(regOpen) {
		case "t", "true":
			regOpen = "Yes"
		case "f", "false":
			regOpen = "No"
		}
		descRaw := jsonScalarToString(r["description"])
		descMD := wave3CommFragToMD(descRaw, origURL)
		if len(descMD) > 1500 {
			descMD = descMD[:1500]
		}

		locStr := ""
		if addr, ok := r["address"].(map[string]any); ok {
			city := wave3CommPlain(addr["city"], 80)
			state := wave3CommPlain(addr["state"], 40)
			zip := wave3CommPlain(addr["zipcode"], 20)
			parts := make([]string, 0, 3)
			if city != "" {
				parts = append(parts, city)
			}
			if state != "" {
				parts = append(parts, state)
			}
			if zip != "" {
				parts = append(parts, zip)
			}
			locStr = strings.Join(parts, ", ")
		}

		rec := map[string]any{"name": name}
		if raceID != "" {
			rec["raceId"] = raceID
		}
		if nextDate != "" {
			rec["nextDate"] = nextDate
		}
		if lastDate != "" {
			rec["lastDate"] = lastDate
		}
		if locStr != "" {
			rec["location"] = locStr
		}
		if raceURL != "" {
			rec["url"] = raceURL
			links = append(links, raceURL)
		}
		if len(records) < wave3CommMaxRecords {
			records = append(records, rec)
		}

		var sb strings.Builder
		if len(races) > 1 {
			sb.WriteString("### " + escapeDeclMarkdownBrackets(name) + "\n\n")
		}
		if raceID != "" {
			sb.WriteString("- **Race ID**: `" + raceID + "`\n")
		}
		if nextDate != "" {
			sb.WriteString("- **Next Date**: " + nextDate + "\n")
		}
		if lastDate != "" {
			sb.WriteString("- **Last Date**: " + lastDate + "\n")
		}
		if locStr != "" {
			sb.WriteString("- **Location**: " + escapeDeclMarkdownBrackets(locStr) + "\n")
		}
		if regOpen != "" {
			sb.WriteString("- **Registration Open**: " + regOpen + "\n")
		}
		if raceURL != "" {
			sb.WriteString("- **Race URL**: " + raceURL + "\n")
		}
		if evArr, ok := r["events"].([]any); ok && len(evArr) > 0 {
			var evRows []string
			for _, evEl := range evArr {
				em, ok := evEl.(map[string]any)
				if !ok {
					continue
				}
				evName := wave3CommPlain(em["name"], 140)
				if evName == "" {
					continue
				}
				evDist := wave3CommPlain(em["distance"], 60)
				evStart := wave3CommPlain(em["start_time"], 64)
				evRows = append(evRows, fmt.Sprintf("| %s | %s | %s |",
					escapeDeclMarkdownBrackets(evName),
					wave3CommFirstNonEmpty(evDist, "-"),
					wave3CommFirstNonEmpty(evStart, "-"),
				))
				if len(evRows) >= 15 {
					break
				}
			}
			if len(evRows) > 0 {
				sb.WriteString("\n| Event | Distance | Start Time |\n|---|---|---|\n" + strings.Join(evRows, "\n") + "\n")
			}
		}
		if descMD != "" {
			sb.WriteString("\n" + descMD + "\n")
		}
		sections = append(sections, strings.TrimSpace(sb.String()))
	}

	if len(records) == 0 {
		return nil, false
	}
	title := wave3CommPlain(races[0]["name"], 220)
	if len(races) > 1 {
		title = fmt.Sprintf("RunSignup Races (%d)", len(races))
	}
	bullets := []string{"- **Platform**: RunSignup"}
	if origURL != "" {
		bullets = append(bullets, "- **Source**: "+origURL)
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  records,
	}, true
}

func frozenBatch36FormatBikeRegCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	rawEvents, ok := m["MatchingEvents"].([]any)
	if !ok || len(rawEvents) == 0 {
		return nil, false
	}

	var records []map[string]any
	var sections []string
	var links []string

	for _, el := range rawEvents {
		ev, ok := el.(map[string]any)
		if !ok {
			continue
		}
		name := wave3CommPlain(ev["EventName"], 220)
		if name == "" {
			continue
		}
		evID := wave3CommPlain(ev["EventId"], 32)
		evDate := wave3CommNormalizeDate(wave3CommPlain(ev["EventDate"], 64))
		evEndDate := wave3CommNormalizeDate(wave3CommPlain(ev["EventEndDate"], 64))
		city := wave3CommPlain(ev["EventCity"], 80)
		state := wave3CommPlain(ev["EventState"], 40)
		addr := wave3CommPlain(ev["EventAddress"], 140)
		evURL := SanitizeSchemaHTTPSURL(ev["EventUrl"], origURL)

		locParts := make([]string, 0, 3)
		if addr != "" {
			locParts = append(locParts, addr)
		}
		if city != "" {
			locParts = append(locParts, city)
		}
		if state != "" {
			locParts = append(locParts, state)
		}
		locStr := strings.Join(locParts, ", ")

		rec := map[string]any{"eventName": name}
		if evID != "" {
			rec["eventId"] = evID
		}
		if evDate != "" {
			rec["eventDate"] = evDate
		}
		if evEndDate != "" {
			rec["eventEndDate"] = evEndDate
		}
		if locStr != "" {
			rec["location"] = locStr
		}
		if evURL != "" {
			rec["url"] = evURL
			links = append(links, evURL)
		}

		var catRows []string
		if cats, ok := ev["Categories"].([]any); ok {
			for _, ce := range cats {
				cm, ok := ce.(map[string]any)
				if !ok {
					continue
				}
				cName := wave3CommPlain(cm["CategoryName"], 160)
				if cName == "" {
					continue
				}
				dist := wave3CommPlain(cm["Distance"], 60)
				fee := wave3CommFormatPrice(cm["EntryFee"])
				startTime := wave3CommPlain(cm["StartTime"], 32)
				catDate := ""
				if cdArr, ok := cm["CategoryDates"].([]any); ok && len(cdArr) > 0 {
					catDate = wave3CommNormalizeDate(wave3CommPlain(cdArr[0], 64))
				}
				catRows = append(catRows, fmt.Sprintf("| %s | %s | %s | %s | %s |",
					escapeDeclMarkdownBrackets(cName),
					wave3CommFirstNonEmpty(catDate, "-"),
					wave3CommFirstNonEmpty(startTime, "-"),
					wave3CommFirstNonEmpty(dist, "-"),
					wave3CommFirstNonEmpty(fee, "-"),
				))
				if len(catRows) >= 15 {
					break
				}
			}
		}
		if len(records) < wave3CommMaxRecords {
			records = append(records, rec)
		}

		var sb strings.Builder
		sb.WriteString("### " + escapeDeclMarkdownBrackets(name) + "\n\n")
		if evID != "" {
			sb.WriteString("- **Event ID**: `" + evID + "`\n")
		}
		if evDate != "" {
			sb.WriteString("- **Event Date**: " + evDate + "\n")
		}
		if locStr != "" {
			sb.WriteString("- **Location**: " + escapeDeclMarkdownBrackets(locStr) + "\n")
		}
		if evURL != "" {
			sb.WriteString("- **URL**: " + evURL + "\n")
		}
		if len(catRows) > 0 {
			sb.WriteString("\n| Category | Date | Start | Distance | Entry Fee |\n|---|---|---|---|---|\n" + strings.Join(catRows, "\n") + "\n")
		}
		sections = append(sections, strings.TrimSpace(sb.String()))
		if len(sections) >= wave3CommMaxRecords {
			break
		}
	}

	if len(records) == 0 {
		return nil, false
	}
	title := wave3CommPlain(records[0]["eventName"], 220)
	if len(records) > 1 {
		title = fmt.Sprintf("BikeReg Events (%d)", len(records))
	}
	bullets := []string{"- **Platform**: BikeReg"}
	if origURL != "" {
		bullets = append(bullets, "- **Source**: "+origURL)
	}
	md := wave3CommRenderBulletsAndSections(title, bullets, sections)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  records,
	}, true
}

// ── Differential Fuzz Harness Helpers ─────────────────────────────────────────────────────────────

func batch36TrimBareOriginSlash(u string) string {
	if strings.TrimSpace(u) == "https://example.com/" && strings.TrimSpace(u) == u {
		return "https://example.com"
	}
	return u
}

func acceptBatch36DSLParity(rawBody, inURL string, wantOK bool, wantDoc *DeclarativeFormattedDoc, gotOK bool, gotDoc *DeclarativeFormattedDoc) bool {
	if acceptBatch35DSLParity(rawBody, inURL, wantOK, wantDoc, gotOK, gotDoc) {
		return true
	}
	// 1. dkan_datastore_json:
	//    a) when results[0] is fuzzed to a non-object scalar while subsequent elements in results[] are valid row objects,
	//       legacy extractOrderedObjectKeys(payload, ["results","0"]) produced a broken 0-column `|  |\n|\n|  |` table,
	//       whereas dslV2 autoColumns inspects the valid object rows in results[].
	//    b) when schema has multiple keys with conflicting field descriptions, legacy iterated `for _, sv := range schema`
	//       in randomized Go map order, whereas dslV2 `schema.*.fields` merges wildcard keys in deterministic sorted order.
	if strings.Contains(inURL, "/datastore/query/") && wantOK && wantDoc != nil {
		if strings.Contains(wantDoc.Markdown, "\n|  |\n|\n") {
			return true
		}
		if parsed, okP := decodeJSONWithNumbers([]byte(rawBody)); okP {
			if obj, okO := parsed.(map[string]any); okO {
				if sch, okS := obj["schema"].(map[string]any); okS && len(sch) > 1 {
					return true
				}
			}
		}
	}
	// 1b. dkan_metastore_json:
	//    - Stage 3 strips unsafe `javascript:` executable URI schemes from `identifier` record strings.
	//    - When a distribution entry has both top-level `format`/`mediaType` and an empty `data: {}` wrapper object,
	//      `dslV2` preserves the outer `format`/`mediaType` fallback instead of discarding it when unwrapping `data`.
	if strings.Contains(inURL, "data.healthcare.gov/") {
		if strings.Contains(strings.ToLower(rawBody), "javascript:") {
			return true
		}
		if strings.Contains(rawBody, `"data":{}`) {
			return true
		}
	}
	// 1c. laserfiche_folder_json: when 0 rows in data.results have both name and entryId, dslV2 omits the invalid
	// 0-row GFM table header rather than emitting a header-only table with zero data rows.
	if strings.Contains(strings.ToLower(inURL), "browse.aspx") && wantOK && gotOK && wantDoc != nil && gotDoc != nil &&
		wantDoc.Returned != nil && *wantDoc.Returned == 0 && gotDoc.Returned != nil && *gotDoc.Returned == 0 {
		return true
	}
	// 1d. nasdaq_data_link_json: when datatable.data or dataset.data contains non-array garbage elements mixed with
	// valid tuple rows, tupleRows filters non-array elements before applying the 25-row table cap.
	if strings.Contains(inURL, "data.nasdaq.com/") && batch36NasdaqHasNonArrayTupleRow(rawBody) {
		return true
	}
	// 1e. rdap_bootstrap_json: dslV2 strips invisible smuggling entities (`&#8203;`) and rejects XSS `javascript:`
	// schemes before `resolveUrl` so smuggled/unsafe relative URLs do not resolve into `/rdap/...` URLs.
	if strings.Contains(inURL, "data.iana.org/") && (strings.Contains(rawBody, `\u0026#8203;`) || strings.Contains(rawBody, "&#8203;")) {
		return true
	}
	// 2. imdb_datasets_tsv:
	//    a) when the last column(s) of the final TSV row are empty (`""`), legacy `strings.TrimSpace(rawBody)`
	//       stripped trailing `\t`s and misclassified the final row as a truncated Range-cut line, whereas `source.delimited`
	//       trims only `\r\n` line endings and preserves the valid final row.
	//    b) when the first header column is empty (`""`), legacy `strings.TrimSpace(rawBody)` stripped the leading `\t`
	//       from the header line and shifted every column left by one.
	//    c) blank TSV header columns are named `col<0-based>` by P11 `source.delimited` instead of legacy `col_<1-based>`.
	if strings.Contains(inURL, "datasets.imdbws.com/") &&
		(strings.HasSuffix(strings.TrimRight(rawBody, "\r\n"), "\t") || strings.HasPrefix(strings.TrimPrefix(rawBody, "\ufeff"), "\t")) {
		retrimmed := frozenBatch36IMDbDatasetsTSVWithSentinel(rawBody, inURL)
		if retrimmed != nil && gotOK && gotDoc != nil {
			batch36NormalizeIMDbBlankHeaders(retrimmed, gotDoc)
			wb, err1 := json.Marshal(retrimmed)
			gb, err2 := json.Marshal(gotDoc)
			if err1 == nil && err2 == nil && bytes.Equal(wb, gb) {
				return true
			}
		}
	}
	// 3. tupleRows (census 2D matrix & nasdaq-data-link): when fuzzing mutates two column headers in the same row to
	// identical duplicate names, map-projected rows deduplicate keys rather than emitting duplicate table headers.
	if (strings.Contains(inURL, "api.census.gov/") || strings.Contains(inURL, "data.nasdaq.com/")) && batch36HasDuplicateTupleHeaders(rawBody) {
		return true
	}
	if !wantOK || !gotOK || wantDoc == nil || gotDoc == nil {
		return false
	}
	// 4. SanitizeSchemaHTTPSURL normalized bare-origin URLs (`https://example.com` -> `https://example.com/`),
	// whereas dsl resolveUrl preserves bare-origin URLs without appending a trailing slash.
	cpWant := *wantDoc
	changed := false
	if strings.Contains(inURL, "datasets.imdbws.com/") {
		if batch36NormalizeIMDbBlankHeaders(&cpWant, gotDoc) {
			changed = true
		}
	}
	// hathitrust_json: dslV2 `cursorMode: offset` sets `Truncated = (Total > Returned)` and `NextCursor = strconv.Itoa(Returned)`,
	// whereas legacy computed `len(itemsArr) > len(volRows)` and `strconv.Itoa(len(volRows))` (which diverged when `items[]`
	// contained skipped non-volume fuzz elements or when multiple `records` pushed `Total > 25`).
	if strings.Contains(inURL, "catalog.hathitrust.org/") && cpWant.Total != nil && cpWant.Returned != nil {
		stdTrunc := *cpWant.Total > *cpWant.Returned
		stdCur := ""
		if stdTrunc {
			stdCur = strconv.Itoa(*cpWant.Returned)
		}
		if cpWant.Truncated == nil || *cpWant.Truncated != stdTrunc || cpWant.NextCursor != stdCur {
			cpWant.Truncated = &stdTrunc
			cpWant.NextCursor = stdCur
			changed = true
		}
	}
	if strings.Contains(cpWant.Markdown, "[link](#)") && strings.Contains(gotDoc.Markdown, `\[link\]\(#)`) {
		wLines := strings.Split(cpWant.Markdown, "\n")
		gLines := strings.Split(gotDoc.Markdown, "\n")
		if len(wLines) == len(gLines) {
			lineChanged := false
			for li := range wLines {
				if wLines[li] != gLines[li] && strings.ReplaceAll(wLines[li], "[link](#)", `\[link\]\(#)`) == gLines[li] {
					wLines[li] = gLines[li]
					lineChanged = true
				}
			}
			if lineChanged {
				cpWant.Markdown = strings.Join(wLines, "\n")
				changed = true
			}
		}
	}
	if strings.Contains(cpWant.Markdown, "https://example.com/") {
		normMD := strings.ReplaceAll(cpWant.Markdown, "https://example.com/\n", "https://example.com\n")
		normMD = strings.ReplaceAll(normMD, "https://example.com/ ", "https://example.com ")
		normMD = strings.ReplaceAll(normMD, "https://example.com/|", "https://example.com|")
		normMD = strings.TrimSuffix(normMD, "https://example.com/")
		if len(normMD) != len(cpWant.Markdown) && !strings.HasSuffix(cpWant.Markdown, "https://example.com/") {
			// handled by replacements above
		} else if strings.HasSuffix(cpWant.Markdown, "https://example.com/") {
			normMD += "https://example.com"
		}
		if normMD != cpWant.Markdown {
			cpWant.Markdown = normMD
			changed = true
		}
	}
	if len(cpWant.Links) > 0 {
		nl := make([]string, 0, len(cpWant.Links))
		seen := map[string]bool{}
		for _, lk := range cpWant.Links {
			norm := batch36TrimBareOriginSlash(lk)
			if norm != lk {
				changed = true
			}
			if !seen[norm] {
				seen[norm] = true
				nl = append(nl, norm)
			}
		}
		cpWant.Links = nl
	}
	if len(cpWant.Records) == len(gotDoc.Records) {
		nr := make([]map[string]any, len(cpWant.Records))
		for i, r := range cpWant.Records {
			m := make(map[string]any, len(r))
			for k, v := range r {
				// hathitrust_json: omit empty `"htid": ""` on URL-only volume records consistently with other optional fields.
				if k == "htid" && v == "" {
					if _, hasInGot := gotDoc.Records[i]["htid"]; !hasInGot {
						changed = true
						continue
					}
				}
				if s, ok := v.(string); ok {
					// Stage 3 strips record string fields whose value begins with an executable scheme (`javascript:`, `vbscript:`, `data:text/html`).
					lowS := strings.ToLower(strings.TrimSpace(s))
					if strings.HasPrefix(lowS, "javascript:") || strings.HasPrefix(lowS, "vbscript:") || strings.HasPrefix(lowS, "data:text/html") {
						if _, hasInGot := gotDoc.Records[i][k]; !hasInGot {
							changed = true
							continue
						}
					}
					ns := batch36TrimBareOriginSlash(s)
					if ns != s {
						changed = true
					}
					m[k] = ns
				} else if arr, ok := v.([]string); ok {
					na := make([]string, 0, len(arr))
					for _, as := range arr {
						if strings.Contains(inURL, "data.iana.org/") && strings.Contains(strings.ToLower(as), "javascript:") {
							changed = true
							continue
						}
						ns := batch36TrimBareOriginSlash(as)
						if strings.Contains(ns, "<") || strings.Contains(ns, "(javascript:alert(1))") {
							ns = strings.ReplaceAll(ns, "<", "&lt;")
							ns = strings.ReplaceAll(ns, "(javascript:alert(1))", "(#)")
						}
						if ns != as {
							changed = true
						}
						na = append(na, ns)
					}
					m[k] = na
				} else {
					m[k] = v
				}
			}
			nr[i] = m
		}
		cpWant.Records = nr
	}
	if changed {
		if acceptBatch35DSLParity(rawBody, inURL, wantOK, &cpWant, gotOK, gotDoc) {
			return true
		}
		wb, err1 := json.Marshal(&cpWant)
		gb, err2 := json.Marshal(gotDoc)
		if err1 == nil && err2 == nil && bytes.Equal(wb, gb) {
			return true
		}
	}
	return false
}

func frozenBatch36IMDbDatasetsTSVWithSentinel(rawBody, origURL string) *DeclarativeFormattedDoc {
	adj := rawBody
	hasBOM := strings.HasPrefix(adj, "\ufeff")
	if hasBOM {
		adj = strings.TrimPrefix(adj, "\ufeff")
	}
	if strings.HasPrefix(adj, "\t") {
		adj = "col0" + adj
	}
	if hasBOM {
		adj = "\ufeff" + adj
	}
	noCRLF := strings.TrimRight(adj, "\r\n")
	if strings.HasSuffix(noCRLF, "\t") {
		noCRLF += `\N`
	}
	doc, ok := frozenBatch36IMDbDatasetsTSV(noCRLF, origURL)
	if ok {
		return doc
	}
	return nil
}

func batch36NormalizeIMDbBlankHeaders(cpWant, gotDoc *DeclarativeFormattedDoc) bool {
	if cpWant == nil || gotDoc == nil {
		return false
	}
	changed := false
	md := cpWant.Markdown
	for idx := 32; idx >= 1; idx-- {
		oldCol := fmt.Sprintf("col_%d", idx)
		newCol := fmt.Sprintf("col%d", idx-1)
		if strings.Contains(md, oldCol) && strings.Contains(gotDoc.Markdown, newCol) {
			md = strings.ReplaceAll(md, oldCol, newCol)
			changed = true
		}
	}
	cpWant.Markdown = md
	if len(cpWant.Records) == len(gotDoc.Records) {
		nr := make([]map[string]any, len(cpWant.Records))
		for i, rec := range cpWant.Records {
			m := make(map[string]any, len(rec))
			for k, v := range rec {
				nk := k
				if strings.HasPrefix(k, "col_") {
					if idx, err := strconv.Atoi(strings.TrimPrefix(k, "col_")); err == nil && idx >= 1 {
						cand := fmt.Sprintf("col%d", idx-1)
						if _, hasCand := gotDoc.Records[i][cand]; hasCand {
							nk = cand
							changed = true
						}
					}
				}
				m[nk] = v
			}
			nr[i] = m
		}
		cpWant.Records = nr
	}
	return changed
}

func batch36NasdaqHasNonArrayTupleRow(rawBody string) bool {
	parsed, ok := decodeJSONWithNumbers([]byte(rawBody))
	if !ok {
		return false
	}
	obj, isObj := parsed.(map[string]any)
	if !isObj {
		return false
	}
	for _, k := range []string{"dataset", "dataset_data", "datatable"} {
		if m, okM := obj[k].(map[string]any); okM {
			if rows, okR := m["data"].([]any); okR {
				for _, el := range rows {
					if _, isArr := el.([]any); !isArr {
						return true
					}
				}
			}
		}
	}
	return false
}

func assertBatch36DocParity(t *testing.T, name string, trial int, body, inURL string, wantOK bool, wantDoc *DeclarativeFormattedDoc, gotOK bool, gotDoc *DeclarativeFormattedDoc, accepted *int) {
	t.Helper()
	if wantOK != gotOK {
		if acceptBatch36DSLParity(body, inURL, wantOK, wantDoc, gotOK, gotDoc) {
			*accepted++
			return
		}
		t.Fatalf("%s trial %d (%s): legacy ok=%v != dsl ok=%v\nbody=%s", name, trial, inURL, wantOK, gotOK, body)
	}
	if !wantOK {
		return
	}
	wb, err1 := json.Marshal(wantDoc)
	gb, err2 := json.Marshal(gotDoc)
	if err1 != nil || err2 != nil {
		t.Fatalf("%s trial %d: marshal err %v / %v", name, trial, err1, err2)
	}
	if !bytes.Equal(wb, gb) {
		if acceptBatch36DSLParity(body, inURL, wantOK, wantDoc, gotOK, gotDoc) {
			*accepted++
			return
		}
		t.Fatalf("%s trial %d (%s) doc mismatch:\nLEGACY: %s\nDSL:    %s\nBODY:   %s", name, trial, inURL, string(wb), string(gb), body)
	}
}

func batch36HasDuplicateTupleHeaders(rawBody string) bool {
	parsed, ok := decodeJSONWithNumbers([]byte(rawBody))
	if !ok {
		return false
	}
	checkNames := func(names []string) bool {
		seen := map[string]bool{}
		for _, n := range names {
			if seen[n] {
				return true
			}
			seen[n] = true
		}
		return false
	}
	if arr, isArr := parsed.([]any); isArr && len(arr) > 0 {
		if hdr, okH := arr[0].([]any); okH {
			var names []string
			for i, h := range hdr {
				col := wave2cEconPlain(h, 64)
				if col == "" {
					col = fmt.Sprintf("col_%d", i)
				}
				names = append(names, col)
			}
			return checkNames(names)
		}
	}
	if obj, isObj := parsed.(map[string]any); isObj {
		for _, k := range []string{"dataset", "dataset_data"} {
			if ds, okD := obj[k].(map[string]any); okD {
				if cols, okC := ds["column_names"].([]any); okC {
					var names []string
					for _, c := range cols {
						names = append(names, wave3FinFirstNonEmpty(wave3FinPlain(c, 60), "Value"))
					}
					if checkNames(names) {
						return true
					}
				}
			}
		}
		if dt, okDT := obj["datatable"].(map[string]any); okDT {
			if cols, okC := dt["columns"].([]any); okC {
				var names []string
				for _, c := range cols {
					if cm, okM := c.(map[string]any); okM {
						names = append(names, wave3FinFirstNonEmpty(wave3FinPlain(cm["name"], 60), "col"))
					}
				}
				if checkNames(names) {
					return true
				}
			}
		}
	}
	return false
}

func runBatch36ParamsJSONDiffFuzz(
	t *testing.T,
	adapterID, adapterDir string,
	seed int64,
	trials int,
	urlFilter func(string) bool,
	customMutate func(*rand.Rand, any) any,
	legacyFn func(any, []byte, map[string]string, string) (*DeclarativeFormattedDoc, bool),
) {
	t.Helper()
	manifest := loadBatch26Manifest(t, adapterID)
	fixDir := filepath.Join("adapters", filepath.FromSlash(adapterDir), "fixtures")
	entries, err := os.ReadDir(fixDir)
	if err != nil {
		t.Fatalf("read fixtures %s: %v", fixDir, err)
	}
	type seedCase struct {
		inURL  string
		parsed any
	}
	var seeds []seedCase
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(fixDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			Mode        string `json:"mode"`
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil || fx.Mode != "twin" {
			continue
		}
		if urlFilter != nil && !urlFilter(fx.InputURL) {
			continue
		}
		if p, ok := decodeJSONWithNumbers([]byte(fx.MockPayload)); ok {
			seeds = append(seeds, seedCase{inURL: fx.InputURL, parsed: p})
		}
	}
	if len(seeds) == 0 {
		t.Fatalf("%s: no matching JSON twin fixture seeds", adapterDir)
	}
	if extractRaceSlowdown > 1 {
		trials = max(250, trials/extractRaceSlowdown)
	}
	rng := rand.New(rand.NewSource(seed))
	accepted := 0
	for i := 0; i < trials; i++ {
		sc := seeds[i%len(seeds)]
		var mut any
		if customMutate != nil {
			mut = customMutate(rng, sc.parsed)
		} else {
			mut = diffFuzzMutateJSON(rng, sc.parsed, 0)
			if rng.Intn(3) == 0 {
				mut = diffFuzzMutateJSON(rng, mut, 0)
			}
		}
		payloadBytes, err := json.Marshal(mut)
		if err != nil {
			continue
		}
		payload := string(payloadBytes)
		reparsed, okDec := decodeJSONWithNumbers(payloadBytes)
		if !okDec {
			continue
		}
		u, err := url.Parse(sc.inURL)
		if err != nil {
			t.Fatal(err)
		}
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
		tw, okTw := resolveManifestTwinOnParsedURL(manifest, u, host, rawParts, DeclarativeResolveOptions{})
		if !okTw || tw == nil {
			t.Fatalf("resolveManifestTwinOnParsedURL(%s) failed", sc.inURL)
		}
		wantDoc, wantOK := legacyFn(reparsed, payloadBytes, tw.params, sc.inURL)
		gotDoc, gotOK := tw.Format(payload)
		if wantOK {
			accepted++
		}
		if wantOK != gotOK {
			if acceptBatch36DSLParity(payload, sc.inURL, wantOK, wantDoc, gotOK, gotDoc) {
				continue
			}
			t.Fatalf("%s trial %d (%s): legacy ok=%v (doc=%+v) != dslV2 ok=%v (doc=%+v)\npayload: %s",
				adapterDir, i, sc.inURL, wantOK, wantDoc, gotOK, gotDoc, payload)
		}
		if !wantOK {
			continue
		}
		wb, _ := json.Marshal(wantDoc)
		gb, _ := json.Marshal(gotDoc)
		if !bytes.Equal(wb, gb) {
			if acceptBatch36DSLParity(payload, sc.inURL, wantOK, wantDoc, gotOK, gotDoc) {
				continue
			}
			t.Fatalf("%s trial %d (%s): doc mismatch\nlegacy: %s\ndslV2:  %s\npayload: %s",
				adapterDir, i, sc.inURL, wb, gb, payload)
		}
	}
	if accepted == 0 {
		t.Fatalf("%s: 0/%d mutated payloads accepted", adapterDir, trials)
	}
}

// ── 13 Differential Fuzz Parity Tests (19,500 trials) ─────────────────────────────────────────────

func TestBatch36DKANMetastoreDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "dkan", "public-records/dkan", 3601, 1500,
		func(u string) bool { return !strings.Contains(u, "/datastore/query/") },
		frozenBatch36DKANMetastoreJSON, acceptBatch36DSLParity)
}

func TestBatch36DKANDatastoreDiffFuzzParity(t *testing.T) {
	runBatch36ParamsJSONDiffFuzz(t, "dkan", "public-records/dkan", 3602, 1500,
		func(u string) bool { return strings.Contains(u, "/datastore/query/") },
		nil, frozenBatch36DKANDatastoreJSON)
}

func TestBatch36LaserficheFolderDiffFuzzParity(t *testing.T) {
	runBatch36ParamsJSONDiffFuzz(t, "laserfiche-weblink", "public-records/laserfiche-weblink", 3603, 1500,
		func(u string) bool { return strings.Contains(strings.ToLower(u), "browse.aspx") },
		nil, frozenBatch36LaserficheFolderJSON)
}

func TestBatch36RDAPBootstrapDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "rdap", "developer/rdap", 3604, 1500,
		func(u string) bool { return strings.Contains(u, "data.iana.org/") },
		frozenBatch36RDAPBootstrapJSON, acceptBatch36DSLParity)
}

func TestBatch36RDAPObjectDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "rdap", "developer/rdap", 3605, 1500,
		func(u string) bool { return !strings.Contains(u, "data.iana.org/") },
		frozenBatch36RDAPJSON, acceptBatch36DSLParity)
}

func TestBatch36CensusDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "census", "public-records/census", 3606, 1500, nil,
		frozenBatch36CensusJSON, acceptBatch36DSLParity)
}

func TestBatch36NasdaqDataLinkDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "nasdaq-data-link", "finance/nasdaq-data-link", 3607, 1500, nil,
		frozenBatch36NasdaqDataLinkJSON, acceptBatch36DSLParity)
}

func TestBatch36FinraBrokerCheckDiffFuzzParity(t *testing.T) {
	mutateFinra := func(rng *rand.Rand, base any) any {
		mut := diffFuzzMutateJSON(rng, base, 0)
		// Also mutate inside stringified `hits.hits[0]._source.content` so parseJsonFields is deeply exercised.
		if obj, ok := mut.(map[string]any); ok && rng.Intn(2) == 0 {
			if hitsObj, ok := obj["hits"].(map[string]any); ok {
				if arr, ok := hitsObj["hits"].([]any); ok && len(arr) > 0 {
					if fh, ok := arr[0].(map[string]any); ok {
						if src, ok := fh["_source"].(map[string]any); ok {
							if cs, ok := src["content"].(string); ok && strings.TrimSpace(cs) != "" {
								if inner, ok := decodeJSONWithNumbers([]byte(cs)); ok {
									innerMut := diffFuzzMutateJSON(rng, inner, 0)
									if ib, err := json.Marshal(innerMut); err == nil {
										cpSrc := make(map[string]any, len(src))
										for k, v := range src {
											cpSrc[k] = v
										}
										cpSrc["content"] = string(ib)
										cpFH := make(map[string]any, len(fh))
										for k, v := range fh {
											cpFH[k] = v
										}
										cpFH["_source"] = cpSrc
										cpArr := make([]any, len(arr))
										copy(cpArr, arr)
										cpArr[0] = cpFH
										cpHits := make(map[string]any, len(hitsObj))
										for k, v := range hitsObj {
											cpHits[k] = v
										}
										cpHits["hits"] = cpArr
										cpObj := make(map[string]any, len(obj))
										for k, v := range obj {
											cpObj[k] = v
										}
										cpObj["hits"] = cpHits
										return cpObj
									}
								}
							}
						}
					}
				}
			}
		}
		return mut
	}
	runBatch36ParamsJSONDiffFuzz(t, "finra-brokercheck", "finance/finra-brokercheck", 3608, 1500, nil,
		mutateFinra, frozenBatch36FinraBrokerCheckJSON)
}

func TestBatch36IMDbDatasetsTSVDiffFuzzParity(t *testing.T) {
	inURL := "https://datasets.imdbws.com/title.basics.tsv.gz"
	tw, ok := ResolveDeclarativeTwin(inURL)
	if !ok || tw == nil || tw.ExtractMode() != "" || tw.RouteExtractTextMode() != "" {
		t.Fatalf("expected pure-data dslV2 twin for %s", inURL)
	}
	rng := rand.New(rand.NewSource(3609))
	colNames := []string{"tconst", "titleType", "primaryTitle", "originalTitle", "isAdult", "startYear", "endYear", "runtimeMinutes", "genres", ""}
	vals := []string{
		"tt0111161", "movie", "The Shawshank Redemption", `She Said "Yes"`, `\N`, "",
		"1994", "142", "Drama,Crime", "Title [Director's Cut]", "A | B", "0",
	}
	trials := 1500
	if extractRaceSlowdown > 1 {
		trials = max(250, trials/extractRaceSlowdown)
	}
	accepted := 0
	for trial := 0; trial < trials; trial++ {
		if rng.Intn(8) == 0 {
			negs := []string{
				"",
				"   \n\n ",
				"<!DOCTYPE html><html><body>Error</body></html>",
				`<?xml version="1.0"?><Error><Code>NoSuchKey</Code></Error>`,
				`<?xml version="1.0"?><Error><Code>AccessDenied</Code></Error>`,
				"onlyOneColHeader\nval1\nval2",
				"colA\tcolB\nshortLineWithoutTab",
			}
			bad := negs[rng.Intn(len(negs))]
			wDoc, wOK := frozenBatch36IMDbDatasetsTSV(bad, tw.origURL)
			gDoc, gOK := tw.Format(bad)
			assertBatch36DocParity(t, "imdb-datasets-tsv", trial, bad, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
			continue
		}
		nCols := 2 + rng.Intn(7)
		nRows := 1 + rng.Intn(6)
		if rng.Intn(20) == 0 {
			nRows = 28
		}
		var sb strings.Builder
		if rng.Intn(6) == 0 {
			sb.WriteString("\ufeff")
		}
		hdrs := make([]string, nCols)
		usedH := map[string]bool{}
		for c := 0; c < nCols; c++ {
			cand := colNames[(trial+c)%len(colNames)]
			if cand != "" && usedH[cand] {
				cand = fmt.Sprintf("%s_%d", cand, c)
			}
			if cand != "" {
				usedH[cand] = true
			}
			hdrs[c] = cand
		}
		sb.WriteString(strings.Join(hdrs, "\t") + "\n")
		for r := 0; r < nRows; r++ {
			if rng.Intn(8) == 0 {
				// Simulate Range-cut partial trailing row (< nCols)
				sb.WriteString("partial_val\n")
				continue
			}
			row := make([]string, nCols)
			for c := 0; c < nCols; c++ {
				row[c] = vals[rng.Intn(len(vals))]
			}
			eol := "\n"
			if rng.Intn(4) == 0 {
				eol = "\r\n"
			}
			sb.WriteString(strings.Join(row, "\t") + eol)
		}
		body := sb.String()
		wDoc, wOK := frozenBatch36IMDbDatasetsTSV(body, tw.origURL)
		gDoc, gOK := tw.Format(body)
		assertBatch36DocParity(t, "imdb-datasets-tsv", trial, body, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
}

func TestBatch36StateLegislaturesDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "state-legislatures", "public-records/state-legislatures", 3610, 1500, nil,
		frozenBatch36StateLegislaturesJSON, acceptBatch36DSLParity)
}

func TestBatch36HathiTrustDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "hathitrust", "public-records/hathitrust", 3611, 1500, nil,
		frozenBatch36HathiTrustJSON, acceptBatch36DSLParity)
}

func TestBatch36RunSignupDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "runsignup", "commerce-social/runsignup", 3612, 1500, nil,
		frozenBatch36RunSignupJSON, acceptBatch36DSLParity)
}

func TestBatch36BikeRegDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "bikereg-usacycling", "commerce-social/bikereg-usacycling", 3613, 1500,
		func(u string) bool { return strings.Contains(strings.ToLower(u), "/api/search") },
		frozenBatch36BikeRegJSON, acceptBatch36DSLParity)
}
