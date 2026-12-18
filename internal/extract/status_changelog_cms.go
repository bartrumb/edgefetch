package extract

import (
	"strconv"
	"strings"
)

const (
	statusCMSMaxRecords   = 25
	statusCMSMaxHTMLBytes = 512 * 1024
)

var (
	reHubSpotZeroPageID = newLazyRegexp(`"page_id"\s*:\s*0\b|\bpage_id\s*:\s*0\b`)
	reBeamerIDAttr      = newLazyRegexp(`(?i)data-description-id\s*=`)
)

// -----------------------------------------------------------------------------
// #57 changelog-roadmap-pack (Canny, Productboard, Headway, Beamer, LaunchNotes)
// -----------------------------------------------------------------------------

func formatChangelogBeamerHTML(rawBytes []byte, origURL string, htmlToMD func(frag, base string) (string, []string)) (*DeclarativeFormattedDoc, bool) {
	rawHTML := string(rawBytes)
	if len(rawHTML) > statusCMSMaxHTMLBytes {
		rawHTML = rawHTML[:statusCMSMaxHTMLBytes]
	}
	cleaned := stripScriptsStylesNoscriptDeclHTML(rawHTML)
	doc := ParseHTMLDoc(cleaned, statusCMSMaxHTMLBytes)
	features := doc.Select(".feature", 40)
	if len(features) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var blocks []string
	var links []string
	seenLinks := make(map[string]bool)
	total := 0

	for _, f := range features {
		if cls, okCls := f.Attr("class"); okCls {
			isMockup := false
			for _, tok := range strings.Fields(cls) {
				if tok == "mockup" {
					isMockup = true
					break
				}
			}
			if isMockup {
				continue
			}
		}
		fTitle := ""
		if dtAttr, okDT := f.Attr("data-post-title"); okDT {
			fTitle = SanitizeSchemaPlainField(dtAttr, 240)
		}
		if fTitle == "" {
			fTitle = SanitizeSchemaPlainField(firstNonEmpty(
				f.Text(".featureTitle a"),
				f.Text(".featureTitle"),
			), 240)
		}
		contentEl := f.First(".featureContent")
		var bodyMD string
		if contentEl != nil {
			cHTML := serializeHTMLNodeExcluding(contentEl, map[string]bool{"script": true, "style": true}, nil)
			var cLinks []string
			bodyMD, cLinks = convertHTMLFragment(cHTML, origURL, htmlToMD)
			for _, lk := range cLinks {
				appendCommunityLink(&links, seenLinks, lk, origURL)
			}
		}
		if fTitle == "" && strings.TrimSpace(bodyMD) == "" {
			continue
		}
		if fTitle == "" {
			fTitle = "Changelog Update"
		}
		total++
		if len(recs) >= statusCMSMaxRecords {
			continue
		}
		cat := SanitizeSchemaPlainField(f.Text(".featureDate .category"), 64)
		rawDate := SanitizeSchemaPlainField(f.Text(".featureDate span"), 64)
		pubDate := normalizeCommunityDate(rawDate)

		rec := map[string]any{"title": fTitle}
		if pid, okID := f.Attr("data-description-id"); okID {
			if cleanID := SanitizeSchemaPlainField(pid, 48); cleanID != "" {
				rec["id"] = cleanID
			}
		}
		if cat != "" {
			rec["category"] = cat
		}
		if pubDate != "" {
			rec["publishedAt"] = pubDate
		}
		if bodyMD != "" {
			rec["excerpt"] = SanitizeSchemaPlainField(bodyMD, 300)
		}
		recs = append(recs, rec)

		var secParts []string
		secParts = append(secParts, "## "+escapeMarkdownBracketsOnlyGo(fTitle))
		var metaBits []string
		if cat != "" {
			metaBits = append(metaBits, "**"+escapeMarkdownBracketsOnlyGo(cat)+"**")
		}
		if pubDate != "" {
			metaBits = append(metaBits, pubDate)
		} else if rawDate != "" {
			metaBits = append(metaBits, SanitizeSchemaPlainField(rawDate, 48))
		}
		if len(metaBits) > 0 {
			secParts = append(secParts, strings.Join(metaBits, " · "))
		}
		if bodyMD != "" {
			secParts = append(secParts, strings.TrimSpace(bodyMD))
		}
		blocks = append(blocks, strings.Join(secParts, "\n\n"))
	}

	if len(recs) == 0 {
		return nil, false
	}
	title := firstNonEmpty(ExtractSlugTitleFromURL(origURL), "Beamer Changelog")
	md := "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n" + strings.Join(blocks, "\n\n")
	docOut := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md,
		Links:     links,
		Records:   recs,
		Total:     newInt(total),
		Returned:  newInt(len(recs)),
		Truncated: newBool(total > len(recs)),
	}
	if total > len(recs) {
		docOut.NextCursor = strconv.Itoa(len(recs))
	}
	return docOut, true
}

// -----------------------------------------------------------------------------
// #60 hubspot-cms (HubSpot CMS HTML; HubDB JSON twins migrated to pure-data dslV2 in batch 37)
// -----------------------------------------------------------------------------
