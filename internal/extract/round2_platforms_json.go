package extract

import (
	"encoding/json"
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

// round2RowsDoc renders generic tabular API rows (DKAN datastore / Opendatasoft records).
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

// ── #215 Opendatasoft Explore API v2.1 ─────────────────────────────────────────────────────────

func round2FormatODSDataset(parsed any, host string) *DeclarativeFormattedDoc {
	obj, ok := parsed.(map[string]any)
	if !ok || round2IsGenericError(obj) {
		return nil
	}
	id := round2Plain(obj["dataset_id"], 160)
	metas, _ := obj["metas"].(map[string]any)
	def, _ := metas["default"].(map[string]any)
	if id == "" || def == nil {
		results, hasList := obj["results"].([]any)
		if !hasList || len(results) == 0 {
			return nil
		}
		var recs []map[string]any
		var sb strings.Builder
		totalF, _ := jsonValueToFloat(obj["total_count"])
		total := max(int(totalF), len(results))
		title := host + " Opendatasoft catalog"
		sb.WriteString("# " + round2Inline(title) + "\n\n")
		round2Bullet(&sb, "Portal", "`"+host+"` (Opendatasoft)")
		round2Bullet(&sb, "Datasets", round2Countf("%d total (showing %d)", total, min(len(results), round2MaxRecords)))
		sb.WriteString("\n")
		round2TableHeader(&sb, []string{"Dataset", "Dataset ID", "Publisher", "Modified"})
		for _, el := range results {
			if len(recs) >= round2MaxRecords {
				break
			}
			dm, ok := el.(map[string]any)
			if !ok {
				continue
			}
			did := round2Plain(dm["dataset_id"], 160)
			dmetas, _ := dm["metas"].(map[string]any)
			ddef, _ := dmetas["default"].(map[string]any)
			if did == "" || ddef == nil {
				continue
			}
			dt := round2Plain(ddef["title"], 240)
			if dt == "" {
				dt = did
			}
			dp := round2Plain(ddef["publisher"], 160)
			dmMod := round2Plain(ddef["modified"], 40)
			round2TableRow(&sb, []string{round2Cell(dt), "`" + did + "`", round2Cell(dp), round2Cell(sliceRunesMax(dmMod, 10))})
			rec := map[string]any{"datasetId": did, "title": dt}
			if dp != "" {
				rec["publisher"] = dp
			}
			if dmMod != "" {
				rec["modified"] = dmMod
			}
			recs = append(recs, rec)
		}
		if len(recs) == 0 {
			return nil
		}
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  sb.String(),
			Records:   recs,
			Total:     round2Total(total),
			Returned:  round2Total(len(recs)),
			Truncated: wave2dDevBoolPtr(total > len(recs)),
		}
	}
	title := round2Plain(def["title"], 300)
	if title == "" {
		title = id
	}
	desc := round2Plain(def["description"], 4000)
	pub := round2Plain(def["publisher"], 200)
	mod := round2Plain(def["modified"], 40)
	var sb strings.Builder
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	round2Bullet(&sb, "Portal", "`"+host+"` (Opendatasoft)")
	round2Bullet(&sb, "Dataset ID", "`"+id+"`")
	round2Bullet(&sb, "Publisher", round2Inline(pub))
	round2Bullet(&sb, "License", round2Inline(round2Plain(def["license"], 200)))
	round2Bullet(&sb, "Modified", mod)
	if n, ok := jsonValueToFloat(def["records_count"]); ok {
		round2Bullet(&sb, "Records", round2Countf("%d", int64(n)))
	}
	round2Bullet(&sb, "Themes", round2Inline(strings.Join(round2StringList(def["theme"], 10), ", ")))
	round2Bullet(&sb, "Keywords", round2Inline(strings.Join(round2StringList(def["keyword"], 15), ", ")))
	recordsURL := "https://" + host + "/api/explore/v2.1/catalog/datasets/" + url.PathEscape(id) + "/records?limit=20"
	exportURL := "https://" + host + "/api/explore/v2.1/catalog/datasets/" + url.PathEscape(id) + "/exports/csv"
	round2Bullet(&sb, "Records API", "`"+recordsURL+"`")
	round2Bullet(&sb, "CSV Export", "`"+exportURL+"`")
	if desc != "" {
		sb.WriteString("\n## Description\n\n" + round2Inline(desc) + "\n")
	}
	var fieldRecs []map[string]any
	if fields, ok := obj["fields"].([]any); ok && len(fields) > 0 {
		sb.WriteString("\n## Fields\n\n")
		round2TableHeader(&sb, []string{"Name", "Label", "Type", "Description"})
		for _, el := range fields {
			fm, ok := el.(map[string]any)
			if !ok || len(fieldRecs) >= 60 {
				continue
			}
			name := round2Plain(fm["name"], 120)
			if name == "" {
				continue
			}
			label := round2Plain(fm["label"], 160)
			typ := round2Plain(fm["type"], 40)
			fd := round2Plain(fm["description"], 200)
			round2TableRow(&sb, []string{"`" + name + "`", round2Cell(label), round2Cell(typ), round2Cell(fd)})
			fieldRecs = append(fieldRecs, map[string]any{"name": name, "label": label, "type": typ})
		}
	}
	rec := map[string]any{"datasetId": id, "title": title, "recordsUrl": recordsURL, "fields": fieldRecs}
	if pub != "" {
		rec["publisher"] = pub
	}
	if mod != "" {
		rec["modified"] = mod
	}
	return &DeclarativeFormattedDoc{Title: title, Description: sliceRunesMax(desc, 300), Author: pub, PublishedTime: mod,
		Markdown: sb.String(), Links: []string{recordsURL, exportURL}, Records: []map[string]any{rec}, Total: round2Total(1), Returned: round2Total(1)}
}

func round2FormatODSRecords(parsed any, payload []byte, host string, params map[string]string) *DeclarativeFormattedDoc {
	obj, ok := parsed.(map[string]any)
	if !ok || round2IsGenericError(obj) {
		return nil
	}
	results, ok := obj["results"].([]any)
	if !ok {
		return nil
	}
	total, _ := jsonValueToFloat(obj["total_count"])
	cols := extractOrderedObjectKeys(payload, []string{"results", "0"})
	return round2RowsDoc("Opendatasoft", host, params["datasetId"], results, cols, nil, int(total))
}

// ── #228 Oracle Taleo career section REST search ──────────────────────────────────────────────

func round2FormatTaleo(parsed any, host string, params map[string]string) *DeclarativeFormattedDoc {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil
	}
	reqs, ok := obj["requisitionList"].([]any)
	if !ok {
		return nil
	}
	if unavailable, _ := obj["careerSectionUnAvailable"].(bool); unavailable {
		return nil
	}
	if len(reqs) == 0 {
		return nil
	}
	total := len(reqs)
	if paging, ok := obj["pagingData"].(map[string]any); ok {
		if n, ok := jsonValueToFloat(paging["totalCount"]); ok && int(n) > total {
			total = int(n)
		}
	}
	section := params["section"]
	org := strings.SplitN(host, ".", 2)[0]
	var recs []map[string]any
	var links []string
	var sb strings.Builder
	title := "Taleo jobs — " + org
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	round2Bullet(&sb, "Career Section", "`"+host+"`")
	round2Bullet(&sb, "Open Requisitions", round2Countf("%d total (showing %d)", total, min(len(reqs), round2MaxRecords)))
	sb.WriteString("\n")
	round2TableHeader(&sb, []string{"Title", "Location", "Posted", "Job ID"})
	for _, el := range reqs {
		m, ok := el.(map[string]any)
		if !ok || len(recs) >= round2MaxRecords {
			continue
		}
		col, _ := m["column"].([]any)
		if len(col) == 0 {
			continue
		}
		jobTitle := round2Plain(col[0], 200)
		if jobTitle == "" {
			continue
		}
		loc := ""
		if len(col) > 1 {
			raw := jsonScalarToString(col[1])
			var locs []string
			if json.Unmarshal([]byte(raw), &locs) == nil {
				clean := make([]string, 0, len(locs))
				for _, l := range locs {
					if s := SanitizeSchemaPlainField(l, 120); s != "" {
						clean = append(clean, s)
					}
				}
				loc = strings.Join(clean, "; ")
			} else {
				loc = SanitizeSchemaPlainField(raw, 200)
			}
		}
		posted := ""
		if len(col) > 2 {
			posted = round2Plain(col[2], 40)
		}
		contest := round2Plain(m["contestNo"], 40)
		jobID := round2Plain(m["jobId"], 40)
		rec := map[string]any{"title": jobTitle, "jobId": jobID, "contestNo": contest}
		if loc != "" {
			rec["location"] = loc
		}
		if posted != "" {
			rec["postedDate"] = posted
		}
		cell := round2Cell(jobTitle)
		if section != "" && contest != "" {
			href := "https://" + host + "/careersection/" + url.PathEscape(section) + "/jobdetail.ftl?job=" + url.QueryEscape(contest) + "&lang=en"
			rec["url"] = href
			links = append(links, href)
			cell = round2Link(jobTitle, href)
		}
		round2TableRow(&sb, []string{cell, round2Cell(loc), round2Cell(posted), "`" + contest + "`"})
		recs = append(recs, rec)
	}
	if len(recs) == 0 && len(reqs) > 0 {
		return nil
	}
	if len(recs) == 0 {
		sb.WriteString("\nNo open requisitions matched this search.\n")
	}
	return &DeclarativeFormattedDoc{Title: title, Markdown: sb.String(), Links: links, Records: recs,
		Total: round2Total(total), Returned: round2Total(len(recs)), Truncated: wave2dDevBoolPtr(total > len(recs))}
}

// ── #262 Shopify Storefront API (tokenless) ───────────────────────────────────────────────────

func round2Money(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	amt := round2Plain(m["amount"], 30)
	cur := round2Plain(m["currencyCode"], 8)
	if amt == "" {
		return ""
	}
	if f, ok := jsonValueToFloat(amt); ok {
		amt = round2Countf("%.2f", f)
	}
	return strings.TrimSpace(amt + " " + cur)
}

func round2FormatShopifyStorefront(parsed any, host string) *DeclarativeFormattedDoc {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil
	}
	if _, hasErr := obj["errors"]; hasErr {
		return nil
	}
	data, _ := obj["data"].(map[string]any)
	prod, _ := data["product"].(map[string]any)
	if prod == nil {
		prodConn, _ := data["products"].(map[string]any)
		colTitle := ""
		if prodConn == nil {
			if col, ok := data["collection"].(map[string]any); ok {
				colTitle = round2Plain(col["title"], 200)
				prodConn, _ = col["products"].(map[string]any)
			}
		}
		if prodConn == nil {
			return nil
		}
		pNodes := wave3StoreExtractGraphQLNodes(prodConn)
		if len(pNodes) == 0 {
			return nil
		}
		var recs []map[string]any
		var links []string
		var sb strings.Builder
		docTitle := "Shopify Storefront Catalog"
		if colTitle != "" {
			docTitle = colTitle + " — Storefront Catalog"
		}
		sb.WriteString("# " + round2Inline(docTitle) + "\n\n")
		round2Bullet(&sb, "Store", "`"+host+"`")
		sb.WriteString("\n")
		round2TableHeader(&sb, []string{"Product", "Vendor", "Price", "Handle"})
		for _, p := range pNodes {
			if len(recs) >= round2MaxRecords {
				break
			}
			pt := round2Plain(p["title"], 200)
			if pt == "" {
				continue
			}
			ph := round2Plain(p["handle"], 160)
			pv := round2Plain(p["vendor"], 120)
			pu := wave2dDevValidHTTPS(jsonScalarToString(p["onlineStoreUrl"]))
			if pu == "" && ph != "" && host != "" {
				pu = "https://" + host + "/products/" + url.PathEscape(ph)
			}
			pp := ""
			if pr, ok := p["priceRange"].(map[string]any); ok {
				pp = round2Money(pr["minVariantPrice"])
			}
			if pu != "" {
				links = append(links, pu)
			}
			round2TableRow(&sb, []string{round2Link(pt, pu), round2Cell(pv), round2Cell(pp), round2Cell(ph)})
			rec := map[string]any{"title": pt, "handle": ph}
			if pv != "" {
				rec["vendor"] = pv
			}
			if pp != "" {
				rec["price"] = pp
			}
			if pu != "" {
				rec["url"] = pu
			}
			recs = append(recs, rec)
		}
		if len(recs) == 0 {
			return nil
		}
		return &DeclarativeFormattedDoc{Title: docTitle, Markdown: sb.String(), Links: links, Records: recs,
			Total: round2Total(len(pNodes)), Returned: round2Total(len(recs)), Truncated: wave2dDevBoolPtr(len(pNodes) > len(recs))}
	}
	title := round2Plain(prod["title"], 300)
	if title == "" {
		return nil
	}
	shop := ""
	if s, ok := data["shop"].(map[string]any); ok {
		shop = round2Plain(s["name"], 160)
	}
	vendor := round2Plain(prod["vendor"], 160)
	desc := round2Plain(prod["description"], 4000)
	storeURL := wave2dDevValidHTTPS(jsonScalarToString(prod["onlineStoreUrl"]))
	if storeURL == "" {
		if h := round2Plain(prod["handle"], 160); h != "" && host != "" {
			storeURL = "https://" + host + "/products/" + url.PathEscape(h)
		}
	}
	var minP, maxP string
	if pr, ok := prod["priceRange"].(map[string]any); ok {
		minP, maxP = round2Money(pr["minVariantPrice"]), round2Money(pr["maxVariantPrice"])
	}
	avail, _ := prod["availableForSale"].(bool)
	var sb strings.Builder
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	round2Bullet(&sb, "Store", round2Inline(shop)+" (`"+host+"`)")
	round2Bullet(&sb, "Vendor", round2Inline(vendor))
	round2Bullet(&sb, "Product Type", round2Inline(round2Plain(prod["productType"], 160)))
	price := minP
	if maxP != "" && maxP != minP {
		price = minP + " – " + maxP
	}
	round2Bullet(&sb, "Price", price)
	if avail {
		round2Bullet(&sb, "Available", "yes")
	} else {
		round2Bullet(&sb, "Available", "no")
	}
	if storeURL != "" {
		round2Bullet(&sb, "Product Page", round2Link(title, storeURL))
	}
	var optNames []string
	if opts, ok := prod["options"].([]any); ok {
		for _, o := range opts {
			om, _ := o.(map[string]any)
			name := round2Plain(om["name"], 80)
			var vals []string
			if ov, ok := om["optionValues"].([]any); ok {
				for _, v := range ov {
					if s := round2Text(v, 80); s != "" && len(vals) < 25 {
						vals = append(vals, s)
					}
				}
			} else {
				vals = round2StringList(om["values"], 25)
			}
			if name != "" {
				optNames = append(optNames, name+": "+strings.Join(vals, ", "))
			}
		}
	}
	round2Bullet(&sb, "Options", round2Inline(strings.Join(optNames, "; ")))
	var collections []string
	if cs, ok := prod["collections"].(map[string]any); ok {
		if nodes, ok := cs["nodes"].([]any); ok {
			for _, n := range nodes {
				nm, _ := n.(map[string]any)
				if s := round2Plain(nm["title"], 120); s != "" && len(collections) < 20 {
					collections = append(collections, s)
				}
			}
		}
	}
	round2Bullet(&sb, "Collections", round2Inline(strings.Join(collections, ", ")))
	if desc != "" {
		sb.WriteString("\n## Description\n\n" + round2Inline(desc) + "\n")
	}
	var variants []map[string]any
	if vs, ok := prod["variants"].(map[string]any); ok {
		vNodes := wave3StoreExtractGraphQLNodes(vs)
		if len(vNodes) > 0 {
			sb.WriteString("\n## Variants\n\n")
			round2TableHeader(&sb, []string{"Variant", "SKU", "Price", "Compare At", "Available"})
		}
		for _, vm := range vNodes {
			if len(variants) >= round2MaxRecords {
				continue
			}
			vt := round2Plain(vm["title"], 160)
			sku := round2Plain(vm["sku"], 80)
			p := round2Money(vm["price"])
			cmp := round2Money(vm["compareAtPrice"])
			va, _ := vm["availableForSale"].(bool)
			availS := "no"
			if va {
				availS = "yes"
			}
			round2TableRow(&sb, []string{round2Cell(vt), round2Cell(sku), round2Cell(p), round2Cell(cmp), availS})
			rec := map[string]any{"product": title, "variant": vt, "sku": sku, "price": p, "availableForSale": va,
				"variantId": round2Plain(vm["id"], 80)}
			if cmp != "" {
				rec["compareAtPrice"] = cmp
			}
			if storeURL != "" {
				rec["url"] = storeURL
			}
			variants = append(variants, rec)
		}
	}
	var links []string
	if storeURL != "" {
		links = append(links, storeURL)
	}
	return &DeclarativeFormattedDoc{Title: title, Description: sliceRunesMax(desc, 300), Author: vendor, Markdown: sb.String(),
		Links: links, Records: variants, Total: round2Total(len(variants)), Returned: round2Total(len(variants))}
}
