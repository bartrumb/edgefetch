package extract

import (
	"net/url"
	"sort"
	"strings"
)

// ── #214 DKAN (data.medicaid.gov and other DKAN 2 portals) ────────────────────────────────────

func round2DKANDataset(m map[string]any, host string) (map[string]any, string) {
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

func round2FormatDKANMetastore(parsed any, host string) *DeclarativeFormattedDoc {
	var sb strings.Builder
	switch t := parsed.(type) {
	case map[string]any:
		if round2IsGenericError(t) {
			return nil
		}
		rec, formats := round2DKANDataset(t, host)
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
			if rec, f := round2DKANDataset(m, host); rec != nil && len(recs) < round2MaxRecords {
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

func round2FormatDKANDatastore(parsed any, payload []byte, host string, params map[string]string) *DeclarativeFormattedDoc {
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
	return round2RowsDoc("DKAN datastore", host, params["datasetId"], results, cols, labels, int(count))
}

// round2RowsDoc renders generic tabular API rows (DKAN datastore). The Opendatasoft records twin renders the same
// table from its dslV2 spec (DSL v2 batch 18).
func round2RowsDoc(kind, host, datasetID string, results []any, cols []string, labels map[string]string, total int) *DeclarativeFormattedDoc {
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
