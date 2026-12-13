package extract

import (
	"net/url"
	"strings"
)

// ── #201 CivicPlus CivicEngage AgendaCenter ───────────────────────────────────────────────────

// ── #221 CourseLeaf catalog course pages ─────────────────────────────────────────────────────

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
