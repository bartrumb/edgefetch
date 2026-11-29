package extract

import (
	"net/url"
	"strings"
)

// round2CleanTitleSuffix trims a trailing '.' that CourseLeaf/Acalog-style catalogs append to labels.
func round2CleanTitleSuffix(s string) string {
	return strings.TrimSpace(strings.TrimRight(strings.TrimSpace(s), "."))
}

// ── #201 CivicPlus CivicEngage AgendaCenter ───────────────────────────────────────────────────

func round2IsCivicPlus(rawHTML string) bool {
	if !round2HasFold(rawHTML, "civicplus", "civicengage", "data-cprole", "/agendacenter/viewfile/") {
		return false
	}
	return round2HasFold(rawHTML, "catagendarow", "/documentcenter/view/", "/civicalerts.aspx")
}

func round2RunCivicPlusDocsOrAlerts(doc *HTMLDoc, base *url.URL, site, extractorID string) *DeclarativePostFetchResult {
	pathLower := strings.ToLower(base.Path)
	isDocCenter := strings.HasPrefix(pathLower, "/documentcenter")
	isAlerts := strings.HasPrefix(pathLower, "/civicalerts.aspx")
	if !isDocCenter && !isAlerts {
		return nil
	}
	var links []string
	var recs []map[string]any
	seen := map[string]bool{}
	for _, a := range doc.Select("a[href]", 400) {
		if len(recs) >= round2MaxRecords {
			break
		}
		rawHref := a.AttrOrEmpty("href")
		hrefLower := strings.ToLower(rawHref)
		if isDocCenter && !strings.Contains(hrefLower, "/documentcenter/view/") {
			continue
		}
		if isAlerts && (!strings.Contains(hrefLower, "/civicalerts.aspx") || !strings.Contains(hrefLower, "aid=")) {
			continue
		}
		abs := round2Abs(base, rawHref)
		label := SanitizeSchemaPlainField(a.Text(), 260)
		if abs == "" || label == "" || seen[abs] {
			continue
		}
		seen[abs] = true
		kind := "Document"
		if isAlerts {
			kind = "Alert"
		}
		links = append(links, abs)
		recs = append(recs, map[string]any{
			"title":    label,
			"url":      abs,
			"category": kind,
		})
	}
	if len(recs) == 0 {
		return nil
	}
	title := "Document Center"
	moduleLabel := "CivicPlus CivicEngage DocumentCenter"
	colHeader := "Document"
	if isAlerts {
		title = "CivicAlerts"
		moduleLabel = "CivicPlus CivicEngage CivicAlerts"
		colHeader = "Alert"
	}
	if h1 := SanitizeSchemaPlainField(doc.Text("h1"), 160); h1 != "" {
		title = h1
	} else if site != "" {
		title += " — " + site
	}
	var sb strings.Builder
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	round2Bullet(&sb, "Platform", moduleLabel+" (`"+base.Hostname()+"`)")
	round2Bullet(&sb, "Items", round2Countf("%d", len(recs)))
	sb.WriteString("\n")
	round2TableHeader(&sb, []string{colHeader, "Link"})
	for _, r := range recs {
		t := r["title"].(string)
		u := r["url"].(string)
		round2TableRow(&sb, []string{round2Cell(t), round2Link("View", u)})
	}
	return &DeclarativePostFetchResult{
		ExtractorID:  extractorID,
		Title:        title,
		Markdown:     sb.String(),
		Links:        links,
		ReplaceLinks: true,
		Records:      recs,
		Total:        round2Total(len(recs)),
		Returned:     round2Total(len(recs)),
		Truncated:    wave2dDevBoolPtr(false),
	}
}

func round2RunCivicPlusAgenda(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	if !round2IsCivicPlus(rawHTML) {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, round2MaxHTMLBytes)
	site := ""
	if t := doc.Text("title"); t != "" {
		parts := strings.Split(t, "•")
		if len(parts) >= 2 {
			site = SanitizeSchemaPlainField(parts[1], 120)
		}
	}
	type row struct{ category, date, posted, title, agenda, minutes, packet, html string }
	var rows []row
	categories := doc.Select("div.listing", 200)
	if len(categories) == 0 {
		categories = []*HTMLNode{&doc.HTMLNode}
	}
	for _, cat := range categories {
		catName := SanitizeSchemaPlainField(cat.Text("h2"), 160)
		for _, tr := range cat.Select("tr.catAgendaRow", 500) {
			if len(rows) >= round2MaxRecords*4 {
				break
			}
			r := row{category: catName}
			if strong := tr.First("h3 strong"); strong != nil {
				r.date = SanitizeSchemaPlainField(strings.TrimPrefix(strong.AttrOrEmpty("aria-label"), "Agenda for "), 60)
				if r.date == "" {
					r.date = SanitizeSchemaPlainField(strong.Text(), 60)
				}
			}
			if h3 := SanitizeSchemaPlainField(tr.Text("h3"), 200); h3 != "" {
				if i := strings.Index(h3, "Posted "); i >= 0 {
					r.posted = strings.TrimSpace(h3[i+len("Posted "):])
				}
			}
			if a := tr.First("p a"); a != nil {
				r.title = SanitizeSchemaPlainField(a.Text(), 300)
				href := round2Abs(base, a.AttrOrEmpty("href"))
				if strings.Contains(href, "html=true") {
					r.html = href
				} else {
					r.agenda = href
				}
			}
			if a := tr.First("td.minutes a"); a != nil {
				r.minutes = round2Abs(base, a.AttrOrEmpty("href"))
			}
			for _, a := range tr.Select("td.downloads a", 20) {
				href := round2Abs(base, a.AttrOrEmpty("href"))
				switch strings.ToLower(SanitizeSchemaPlainField(a.Text(), 40)) {
				case "pdf", "agenda":
					r.agenda = href
				case "packet":
					r.packet = href
				case "html":
					r.html = href
				}
			}
			if r.title == "" && r.date == "" {
				continue
			}
			rows = append(rows, r)
		}
	}
	if len(rows) == 0 {
		return round2RunCivicPlusDocsOrAlerts(doc, base, site, extractorID)
	}
	title := "Agenda Center"
	if site != "" {
		title += " — " + site
	}
	var sb strings.Builder
	var links []string
	var recs []map[string]any
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	round2Bullet(&sb, "Platform", "CivicPlus CivicEngage AgendaCenter (`"+base.Hostname()+"`)")
	round2Bullet(&sb, "Meetings", round2Countf("%d", len(rows)))
	cur := "\x00"
	for _, r := range rows {
		if len(recs) >= round2MaxRecords {
			break
		}
		if r.category != cur {
			cur = r.category
			heading := r.category
			if heading == "" {
				heading = "Agendas"
			}
			sb.WriteString("\n## " + round2Inline(heading) + "\n\n")
			round2TableHeader(&sb, []string{"Meeting Date", "Agenda", "Minutes", "Packet", "Posted"})
		}
		agendaHref := r.agenda
		if agendaHref == "" {
			agendaHref = r.html
		}
		minutesCell, packetCell := "-", "-"
		if r.minutes != "" {
			minutesCell = round2Link("Minutes", r.minutes)
			links = append(links, r.minutes)
		}
		if r.packet != "" {
			packetCell = round2Link("Packet", r.packet)
		}
		if agendaHref != "" {
			links = append(links, agendaHref)
		}
		round2TableRow(&sb, []string{round2Cell(r.date), round2Link(r.title, agendaHref), minutesCell, packetCell, round2Cell(r.posted)})
		rec := map[string]any{"category": r.category, "meetingDate": r.date, "title": r.title}
		for k, v := range map[string]string{"agendaUrl": r.agenda, "agendaHtmlUrl": r.html, "minutesUrl": r.minutes, "packetUrl": r.packet, "posted": r.posted} {
			if v != "" {
				rec[k] = v
			}
		}
		recs = append(recs, rec)
	}
	return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: title, Markdown: sb.String(), Links: links,
		ReplaceLinks: true, Records: recs, Total: round2Total(len(rows)), Returned: round2Total(len(recs)),
		Truncated: wave2dDevBoolPtr(len(rows) > len(recs))}
}

// ── #221 CourseLeaf catalog course pages ─────────────────────────────────────────────────────

func round2IsCourseLeaf(rawHTML string) bool {
	return round2HasFold(rawHTML, `class="courseblock`) &&
		round2HasFold(rawHTML, "courseleaf", "courseblocktitle", "detail-code")
}

func round2RunCourseLeaf(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	if !round2IsCourseLeaf(rawHTML) {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, round2MaxHTMLBytes)
	pageTitle := SanitizeSchemaPlainField(doc.Text("h1"), 200)
	if pageTitle == "" {
		pageTitle = SanitizeSchemaPlainField(strings.SplitN(doc.Text("title"), "<", 2)[0], 200)
	}
	blocks := doc.Select("div.courseblock", 1000)
	var recs []map[string]any
	var sb strings.Builder
	for _, b := range blocks {
		if len(recs) >= round2MaxRecords*2 {
			break
		}
		code := round2CleanTitleSuffix(SanitizeSchemaPlainField(b.Text(".detail-code"), 40))
		title := round2CleanTitleSuffix(SanitizeSchemaPlainField(b.Text(".detail-title"), 240))
		hours := round2CleanTitleSuffix(SanitizeSchemaPlainField(b.Text(".detail-hours"), 60))
		if code == "" {
			// Classic CourseLeaf: <p class="courseblocktitle"><strong>ACCT 2010. Title. 3 Credit Hours.</strong></p>
			full := SanitizeSchemaPlainField(b.Text(".courseblocktitle"), 300)
			parts := strings.Split(full, ".")
			var keep []string
			for _, p := range parts {
				if t := strings.TrimSpace(p); t != "" {
					keep = append(keep, t)
				}
			}
			if len(keep) >= 1 {
				code = keep[0]
			}
			if len(keep) >= 2 {
				title = keep[1]
			}
			if len(keep) >= 3 {
				hours = strings.Join(keep[2:], ". ")
			}
		}
		if code == "" || title == "" {
			continue
		}
		desc := SanitizeSchemaPlainField(b.Text(".courseblockextra"), 2000)
		if desc == "" {
			desc = SanitizeSchemaPlainField(b.Text(".courseblockdesc"), 2000)
		}
		rec := map[string]any{"code": code, "title": title}
		if hours != "" {
			rec["credits"] = hours
		}
		if desc != "" {
			rec["description"] = desc
		}
		var extras []string
		for _, sp := range b.Select("span.text", 30) {
			label := strings.TrimRight(SanitizeSchemaPlainField(sp.Text(".label"), 80), ": ")
			if label == "" {
				continue
			}
			full := SanitizeSchemaPlainField(sp.Text(), 600)
			val := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(full, label), ":"))
			val = strings.TrimSpace(strings.TrimRight(val, "."))
			if val == "" {
				continue
			}
			key := strings.ToLower(label)
			switch {
			case strings.HasPrefix(key, "requisite") || strings.HasPrefix(key, "prereq"):
				rec["requisites"] = val
			case strings.HasPrefix(key, "grading"):
				rec["grading"] = val
			}
			extras = append(extras, label+": "+val)
		}
		if len(extras) > 0 {
			rec["details"] = extras
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil
	}
	if pageTitle == "" {
		pageTitle = "Course Catalog"
	}
	sb.WriteString("# " + round2Inline(pageTitle) + "\n\n")
	round2Bullet(&sb, "Catalog", "CourseLeaf (`"+base.Hostname()+"`)")
	round2Bullet(&sb, "Courses", round2Countf("%d", len(recs)))
	for _, r := range recs {
		sb.WriteString("\n## " + round2Inline(r["code"].(string)+" — "+r["title"].(string)) + "\n\n")
		if v, ok := r["credits"].(string); ok {
			round2Bullet(&sb, "Credits", round2Inline(v))
		}
		if v, ok := r["requisites"].(string); ok {
			round2Bullet(&sb, "Requisites", round2Inline(v))
		}
		if v, ok := r["grading"].(string); ok {
			round2Bullet(&sb, "Grading", round2Inline(v))
		}
		if v, ok := r["description"].(string); ok {
			sb.WriteString("\n" + round2Inline(v) + "\n")
		}
	}
	return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: pageTitle, Markdown: sb.String(), Records: recs,
		Total: round2Total(len(blocks)), Returned: round2Total(len(recs)), Truncated: wave2dDevBoolPtr(len(blocks) > len(recs))}
}

// ── #242 ChamberMaster / GrowthZone member directories ───────────────────────────────────────

func round2IsChamberMaster(rawHTML string) bool {
	return (round2HasFold(rawHTML, "gz-") && round2HasFold(rawHTML, "chambermaster", "growthzone", "mni.hit.")) ||
		round2HasFold(rawHTML, `class="gz-card`, `class='gz-card`, `class="gz-list-card`, `class="gz-results-card`) ||
		round2HasFold(rawHTML, "mn-content", "mn-module-content", "mn-directory-list")
}

func round2ChamberAddress(n *HTMLNode) string {
	var parts []string
	for _, sel := range []string{".gz-street-address", ".gz-address-city", "[itemprop=addressRegion]", "[itemprop=postalCode]"} {
		if v := SanitizeSchemaPlainField(n.Text(sel), 160); v != "" {
			parts = append(parts, v)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	if len(parts) >= 2 {
		return parts[0] + ", " + strings.Join(parts[1:], " ")
	}
	return parts[0]
}

func round2RunChamberMaster(rawHTML string, base *url.URL, extractorID string) *DeclarativePostFetchResult {
	if !round2IsChamberMaster(rawHTML) {
		return nil
	}
	if strings.HasPrefix(strings.ToLower(base.Path), "/login") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, round2MaxHTMLBytes)
	// Member detail page.
	if h1 := doc.First("h1.gz-pagetitle"); h1 != nil {
		name := SanitizeSchemaPlainField(h1.Text(), 200)
		if name == "" {
			return nil
		}
		rec := map[string]any{"name": name}
		var cats []string
		for _, c := range doc.Select(".gz-details-categories .gz-cat", 20) {
			if v := SanitizeSchemaPlainField(c.Text(), 120); v != "" {
				cats = append(cats, v)
			}
		}
		addr := round2ChamberAddress(&doc.HTMLNode)
		phone := SanitizeSchemaPlainField(doc.Text("[itemprop=telephone]"), 40)
		website := round2Abs(base, doc.AttrOf("a[itemprop=url]", "href"))
		hours := ""
		if hp := doc.Select(".gz-details-hours p", 4); len(hp) >= 2 {
			hours = SanitizeSchemaPlainField(hp[1].Text(), 400)
		}
		about := SanitizeSchemaPlainField(doc.Text(".gz-details-about p"), 3000)
		var social []string
		for _, a := range doc.Select(".gz-card-social a", 10) {
			if href := round2Abs(base, a.AttrOrEmpty("href")); href != "" {
				social = append(social, href)
			}
		}
		var sb strings.Builder
		sb.WriteString("# " + round2Inline(name) + "\n\n")
		round2Bullet(&sb, "Categories", round2Inline(strings.Join(cats, ", ")))
		round2Bullet(&sb, "Address", round2Inline(addr))
		round2Bullet(&sb, "Phone", round2Inline(phone))
		if website != "" {
			round2Bullet(&sb, "Website", round2Link(website, website))
		}
		round2Bullet(&sb, "Hours", round2Inline(hours))
		round2Bullet(&sb, "Directory", "ChamberMaster / GrowthZone (`"+base.Hostname()+"`)")
		if about != "" {
			sb.WriteString("\n## About\n\n" + round2Inline(about) + "\n")
		}
		for k, v := range map[string]string{"address": addr, "phone": phone, "website": website, "hours": hours, "about": about} {
			if v != "" {
				rec[k] = v
			}
		}
		if len(cats) > 0 {
			rec["categories"] = cats
		}
		if len(social) > 0 {
			rec["social"] = social
		}
		links := append([]string{}, social...)
		if website != "" {
			links = append([]string{website}, links...)
		}
		return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: name, Description: sliceRunesMax(about, 300),
			Markdown: sb.String(), Links: links, Records: []map[string]any{rec}, Total: round2Total(1), Returned: round2Total(1)}
	}
	// Directory / category listing.
	cards := doc.Select("div.gz-results-card", 1000)
	var recs []map[string]any
	var links []string
	for _, c := range cards {
		if len(recs) >= round2MaxRecords {
			break
		}
		a := c.First(".gz-card-title a")
		if a == nil {
			continue
		}
		name := SanitizeSchemaPlainField(a.Text(), 200)
		if name == "" {
			continue
		}
		rec := map[string]any{"name": name}
		if href := round2Abs(base, a.AttrOrEmpty("href")); href != "" {
			rec["url"] = href
			links = append(links, href)
		}
		if v := round2ChamberAddress(c); v != "" {
			rec["address"] = v
		}
		if v := SanitizeSchemaPlainField(c.Text(".gz-card-phone"), 40); v != "" {
			rec["phone"] = v
		}
		if v := round2Abs(base, c.AttrOf(".gz-card-website a", "href")); v != "" {
			rec["website"] = v
		}
		if v := SanitizeSchemaPlainField(c.AttrOrEmpty("data-memid"), 20); v != "" {
			rec["memberId"] = v
		}
		if v := SanitizeSchemaPlainField(c.AttrOrEmpty("data-gz-wp"), 40); v != "" {
			rec["membershipLevel"] = v
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		for _, sel := range []string{"div.mn-listing", "div.mn-event", "div.gz-events-card", "div.gz-card"} {
			for _, m := range doc.Select(sel, 100) {
				if len(recs) >= round2MaxRecords {
					break
				}
				a := m.First("a[href]")
				if a == nil {
					continue
				}
				name := SanitizeSchemaPlainField(a.Text(), 200)
				if name == "" {
					continue
				}
				rec := map[string]any{"name": name}
				if href := round2Abs(base, a.AttrOrEmpty("href")); href != "" {
					rec["url"] = href
					links = append(links, href)
				}
				if summary := SanitizeSchemaPlainField(m.Text("p"), 240); summary != "" {
					rec["address"] = summary
				}
				recs = append(recs, rec)
			}
		}
	}
	if len(recs) == 0 {
		return nil
	}
	title := SanitizeSchemaPlainField(doc.Text("title"), 200)
	if title == "" {
		title = "Member Directory"
	}
	var sb strings.Builder
	sb.WriteString("# " + round2Inline(title) + "\n\n")
	round2Bullet(&sb, "Directory", "ChamberMaster / GrowthZone (`"+base.Hostname()+"`)")
	round2Bullet(&sb, "Members", round2Countf("%d (showing %d)", len(cards), len(recs)))
	sb.WriteString("\n")
	round2TableHeader(&sb, []string{"Member", "Address", "Phone", "Website"})
	for _, r := range recs {
		name, _ := r["name"].(string)
		u, _ := r["url"].(string)
		addr, _ := r["address"].(string)
		phone, _ := r["phone"].(string)
		web, _ := r["website"].(string)
		webCell := "-"
		if web != "" {
			webCell = round2Link("Website", web)
		}
		round2TableRow(&sb, []string{round2Link(name, u), round2Cell(addr), round2Cell(phone), webCell})
	}
	return &DeclarativePostFetchResult{ExtractorID: extractorID, Title: title, Markdown: sb.String(), Links: links, ReplaceLinks: true,
		Records: recs, Total: round2Total(len(cards)), Returned: round2Total(len(recs)), Truncated: wave2dDevBoolPtr(len(cards) > len(recs))}
}
