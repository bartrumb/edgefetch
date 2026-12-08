package extract

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	stdhtml "html"
	"io"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// DSL v2 batch 27 parity: frozen copies of the deleted wave2d RSS/Atom XML, Kaggle JSON, Medium anti-XSSI JSON,
// and Ghost Content API JSON formatters (`edge_cloud_changelog_xml`, `kaggle_json`, `npr_pbs_rss_xml`,
// `newswire_rss_xml`, `newsletter_rss_xml`, `newsletter_ghost_json`, `medium_xssi_json`, `medium_json`,
// `medium_rss_xml`), verified against the live pure-data dslV2 manifests via fixture-seeded differential
// mutation fuzzing.

var (
	legacyBatch27MediaJSONErrorOpts = waveJSONErrorOpts{
		CheckDataStatus: true,
	}
	legacyBatch27MediaFinalizeOpts = waveFinalizeOpts{
		MaxRecords:        wave2dMaxRecords,
		SanitizeScrapedMD: true,
		PublishedMeta:     true,
	}
)

const legacyBatch27MaxXMLTokens = 50_000

func legacyBatch27MediaFinalize(doc *DeclarativeFormattedDoc, handled bool) (*DeclarativeFormattedDoc, bool) {
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, legacyBatch27MediaFinalizeOpts), true
}

func legacyWave2dStripMediumAntiXSSI(raw []byte) []byte {
	b := bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))
	b = bytes.TrimLeft(b, " \t\r\n")
	if bytes.HasPrefix(b, []byte("])}while(1);</x>")) {
		b = b[len("])}while(1);</x>"):]
	} else if bytes.HasPrefix(b, []byte("])}while(1);")) {
		b = b[len("])}while(1);"):]
	}
	b = bytes.TrimLeft(b, " \t\r\n")
	if len(b) == 0 || (b[0] != '{' && b[0] != '[') {
		return nil
	}
	return b
}

func legacyWave2dUnixToISO(v any) string {
	f, ok := jsonValueToFloat(v)
	if !ok || f <= 0 {
		return ""
	}
	sec := int64(f)
	if sec > 10_000_000_000 {
		sec = sec / 1000
	}
	if sec < 946684800 || sec > 4102444800 {
		return ""
	}
	return time.Unix(sec, 0).UTC().Format(time.RFC3339)
}

func legacyWave2dHTMLFragmentToPlain(frag string, maxLen int) string {
	clean := strings.TrimSpace(frag)
	if clean == "" {
		return ""
	}
	if strings.IndexByte(clean, '<') < 0 {
		return SanitizeSchemaPlainField(clean, maxLen)
	}
	if maxLen > 0 && maxLen <= 600 {
		capLen := maxLen * 32
		if capLen < 16384 {
			capLen = 16384
		}
		probe := clean
		if len(probe) > capLen {
			probe = probe[:capLen]
		}
		return SanitizeSchemaPlainField(stripTagsInlineLinear(probe), maxLen)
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

func frozenKaggleFormatJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if arr, isArr := parsed.([]any); isArr {
		if len(arr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		for _, el := range arr {
			if len(recs) >= wave2dDevMaxRecords {
				break
			}
			m, okM := el.(map[string]any)
			if !okM || waveCommonIsJSONError(m, &wave2dDevJSONErrorOpts) {
				continue
			}
			ref := wave2dDevFirstNonEmpty(wave2dDevPlain(m["ref"], 160), wave2dDevPlain(m["slug"], 160))
			title := wave2dDevFirstNonEmpty(wave2dDevPlain(m["titleNullable"], 200), wave2dDevPlain(m["title"], 200), ref)
			if title == "" {
				continue
			}
			creator := wave2dDevFirstNonEmpty(wave2dDevPlain(m["creatorNameNullable"], 120), wave2dDevPlain(m["creatorName"], 120))
			lic := wave2dDevFirstNonEmpty(wave2dDevPlain(m["licenseNameNullable"], 100), wave2dDevPlain(m["licenseName"], 100))
			itemURL := wave2dDevValidHTTPS(wave2dDevFirstNonEmpty(wave2dDevPlain(m["urlNullable"], 400), wave2dDevPlain(m["url"], 400)))
			if itemURL == "" && ref != "" {
				itemURL = "https://www.kaggle.com/datasets/" + ref
			}
			if itemURL != "" {
				links = append(links, itemURL)
			}
			rec := map[string]any{
				"source": "kaggle",
				"ref":    ref,
				"title":  title,
			}
			if creator != "" {
				rec["creator"] = creator
			}
			if lic != "" {
				rec["license"] = lic
			}
			if itemURL != "" {
				rec["url"] = itemURL
			}
			recs = append(recs, rec)
			rows = append(rows, []string{title, wave2dDevFirstNonEmpty(ref, "-"), wave2dDevFirstNonEmpty(creator, "-"), wave2dDevFirstNonEmpty(lic, "-")})
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(arr)
		truncated := total > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     "Kaggle Datasets & Resources",
			Markdown:  "# Kaggle Datasets & Resources\n\n" + formatDeclarativeGFMTable([]string{"Title", "Ref", "Creator", "License"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2dDevIntPtr(total),
			Returned:  wave2dDevIntPtr(len(recs)),
			Truncated: wave2dDevBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return legacyWave2dFinalize(doc, true)
	}

	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave2dDevJSONErrorOpts) {
		return nil, false
	}
	ref := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["ref"], 160), wave2dDevPlain(obj["slug"], 160))
	title := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["titleNullable"], 240), wave2dDevPlain(obj["title"], 240), ref)
	if title == "" {
		return nil, false
	}
	subtitle := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["subtitleNullable"], 400), wave2dDevPlain(obj["subtitle"], 400))
	desc := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["descriptionNullable"], 1500), wave2dDevPlain(obj["description"], 1500), subtitle)
	creator := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["creatorNameNullable"], 120), wave2dDevPlain(obj["creatorName"], 120))
	lic := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["licenseNameNullable"], 120), wave2dDevPlain(obj["licenseName"], 120))
	itemURL := wave2dDevValidHTTPS(wave2dDevFirstNonEmpty(wave2dDevPlain(obj["urlNullable"], 400), wave2dDevPlain(obj["url"], 400)))
	if itemURL == "" && ref != "" {
		itemURL = "https://www.kaggle.com/datasets/" + ref
	}
	pubDate := wave2dDevNormalizeDate(wave2dDevFirstNonEmpty(wave2dDevPlain(obj["lastUpdated"], 48), wave2dDevPlain(obj["creationDate"], 48)))

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if ref != "" {
		bullets = append(bullets, "- **Ref**: `"+ref+"`")
	}
	if creator != "" {
		bullets = append(bullets, "- **Creator**: "+escapeDeclMarkdownBrackets(creator))
	}
	if lic != "" {
		bullets = append(bullets, "- **License**: "+escapeDeclMarkdownBrackets(lic))
	}
	if ver, okV := jsonValueToFloat(obj["currentVersionNumber"]); okV && ver > 0 {
		bullets = append(bullets, "- **Version**: `v"+strconv.Itoa(int(ver))+"`")
	}
	if ur, okU := jsonValueToFloat(obj["usabilityRating"]); okU && ur > 0 {
		bullets = append(bullets, fmt.Sprintf("- **Usability Rating**: %.2f", ur))
	}
	if itemURL != "" {
		bullets = append(bullets, "- **URL**: "+itemURL)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source": "kaggle",
		"ref":    ref,
		"title":  title,
	}
	if creator != "" {
		rec["creator"] = creator
	}
	if lic != "" {
		rec["license"] = lic
	}
	if itemURL != "" {
		rec["url"] = itemURL
	}
	var links []string
	if itemURL != "" {
		links = append(links, itemURL)
	}
	return legacyWave2dFinalize(&DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(wave2dDevFirstNonEmpty(subtitle, desc), 300),
		Author:        creator,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}, true)
}

func frozenMediumFormatJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &legacyBatch27MediaJSONErrorOpts) {
		return nil, false
	}
	payload, _ := obj["payload"].(map[string]any)
	if payload == nil {
		payload = obj
	}
	postObj, _ := payload["value"].(map[string]any)
	if postObj == nil {
		postObj, _ = payload["post"].(map[string]any)
	}
	if postObj == nil {
		if _, hasTitle := payload["title"]; hasTitle {
			postObj = payload
		}
	}

	usersByID := map[string]string{}
	if refs, okR := payload["references"].(map[string]any); okR {
		if userMap, okU := refs["User"].(map[string]any); okU {
			for uid, uv := range userMap {
				if um, okUM := uv.(map[string]any); okUM {
					if name := wave2dPlain(um["name"], 120); name != "" {
						usersByID[uid] = name
					}
				}
			}
		}
	}

	if postObj != nil {
		title := wave2dPlain(postObj["title"], 320)
		if title == "" {
			return nil, false
		}
		author := usersByID[wave2dPlain(postObj["creatorId"], 64)]
		if author == "" {
			author = wave2dPlain(postObj["author"], 160)
		}
		pubDate := legacyWave2dUnixToISO(postObj["firstPublishedAt"])
		if pubDate == "" {
			pubDate = wave2dNormalizeDate(wave2dPlain(postObj["publishedAt"], 48))
		}
		subtitle := ""
		readTime := ""
		if virt, okV := postObj["virtuals"].(map[string]any); okV {
			subtitle = wave2dPlain(virt["subtitle"], 400)
			if rt, okRT := jsonValueToFloat(virt["readingTime"]); okRT && rt > 0 {
				readTime = fmt.Sprintf("%.1f min", rt)
			}
		}
		canonical := wave2dValidHTTPS(wave2dFirstNonEmpty(
			wave2dPlain(postObj["canonicalUrl"], 400),
			wave2dPlain(postObj["mediumUrl"], 400),
			origURL,
		))

		var paraBlocks []string
		if content, okC := postObj["content"].(map[string]any); okC {
			if bm, okBM := content["bodyModel"].(map[string]any); okBM {
				if paras, okP := bm["paragraphs"].([]any); okP {
					for i, p := range paras {
						if i >= 150 {
							break
						}
						pm, okPM := p.(map[string]any)
						if !okPM {
							continue
						}
						txt := wave2dPlain(pm["text"], 4000)
						if txt == "" {
							continue
						}
						if i == 0 && strings.EqualFold(txt, title) {
							continue
						}
						ptype := 0
						if tVal, okT := jsonValueToFloat(pm["type"]); okT {
							ptype = int(tVal)
						}
						switch ptype {
						case 3, 13:
							paraBlocks = append(paraBlocks, "## "+escapeDeclMarkdownBrackets(txt))
						case 4:
							paraBlocks = append(paraBlocks, "> "+txt)
						case 9:
							paraBlocks = append(paraBlocks, "- "+txt)
						case 10:
							paraBlocks = append(paraBlocks, "1. "+txt)
						case 8:
							paraBlocks = append(paraBlocks, "```\n"+txt+"\n```")
						default:
							paraBlocks = append(paraBlocks, txt)
						}
					}
				}
			}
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
		if readTime != "" {
			bullets = append(bullets, "- **Reading Time**: "+readTime)
		}
		if canonical != "" {
			bullets = append(bullets, "- **URL**: "+canonical)
		}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if subtitle != "" && len(paraBlocks) == 0 {
			blocks = append(blocks, subtitle)
		}
		blocks = append(blocks, paraBlocks...)

		rec := map[string]any{
			"source": "medium",
			"title":  title,
		}
		if pid := wave2dPlain(postObj["id"], 48); pid != "" {
			rec["id"] = pid
		}
		if author != "" {
			rec["author"] = author
		}
		if pubDate != "" {
			rec["publishedAt"] = pubDate
		}
		if canonical != "" {
			rec["url"] = canonical
		}
		var links []string
		if canonical != "" {
			links = []string{canonical}
		}
		return legacyBatch27MediaFinalize(&DeclarativeFormattedDoc{
			Title:         title,
			Description:   subtitle,
			Author:        author,
			PublishedTime: pubDate,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       []map[string]any{rec},
			Total:         wave2dIntPtr(1),
			Returned:      wave2dIntPtr(1),
			Truncated:     wave2dBoolPtr(false),
		}, true)
	}
	return nil, false
}

func frozenNewsletterGhostFormatJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &legacyBatch27MediaJSONErrorOpts) {
		return nil, false
	}
	posts, okP := obj["posts"].([]any)
	if !okP || len(posts) == 0 {
		return nil, false
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	var singleDoc *DeclarativeFormattedDoc

	for _, el := range posts {
		m, okM := el.(map[string]any)
		if !okM {
			continue
		}
		title := wave2dPlain(m["title"], 280)
		if title == "" {
			continue
		}
		author := ""
		if pa, okPA := m["primary_author"].(map[string]any); okPA {
			author = wave2dPlain(pa["name"], 160)
		}
		pubDate := wave2dNormalizeDate(wave2dPlain(m["published_at"], 48))
		itemURL := wave2dValidHTTPS(wave2dPlain(m["url"], 400))
		excerpt := wave2dPlain(wave2dFirstNonEmpty(wave2dPlain(m["custom_excerpt"], 400), wave2dPlain(m["excerpt"], 400)), 400)
		bodyMD := legacyWave2dHTMLFragmentToPlain(jsonScalarToString(m["html"]), 8000)

		if len(posts) == 1 {
			var blocks []string
			blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
			var bullets []string
			if author != "" {
				bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
			}
			if pubDate != "" {
				bullets = append(bullets, "- **Published**: "+pubDate)
			}
			if itemURL != "" {
				bullets = append(bullets, "- **URL**: "+itemURL)
			}
			if len(bullets) > 0 {
				blocks = append(blocks, strings.Join(bullets, "\n"))
			}
			if bodyMD != "" {
				blocks = append(blocks, bodyMD)
			} else if excerpt != "" {
				blocks = append(blocks, excerpt)
			}
			rec := map[string]any{"source": "newsletter-archives", "title": title}
			if pubDate != "" {
				rec["publishedAt"] = pubDate
			}
			if itemURL != "" {
				rec["url"] = itemURL
				links = append(links, itemURL)
			}
			singleDoc = &DeclarativeFormattedDoc{
				Title:         title,
				Description:   excerpt,
				Author:        author,
				PublishedTime: pubDate,
				Markdown:      strings.Join(blocks, "\n\n"),
				Links:         links,
				Records:       []map[string]any{rec},
				Total:         wave2dIntPtr(1),
				Returned:      wave2dIntPtr(1),
				Truncated:     wave2dBoolPtr(false),
			}
			break
		}

		if len(recs) >= wave2dMaxRecords {
			continue
		}
		rec := map[string]any{
			"source": "newsletter-archives",
			"title":  title,
		}
		if slug := wave2dPlain(m["slug"], 160); slug != "" {
			rec["slug"] = slug
		}
		if author != "" {
			rec["author"] = author
		}
		if pubDate != "" {
			rec["publishedAt"] = pubDate
		}
		if itemURL != "" {
			rec["url"] = itemURL
			links = append(links, itemURL)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{title, wave2dFirstNonEmpty(author, "-"), wave2dFirstNonEmpty(pubDate, "-"), wave2dFirstNonEmpty(itemURL, "-")})
	}
	if singleDoc != nil {
		return legacyBatch27MediaFinalize(singleDoc, true)
	}
	if len(recs) == 0 {
		return nil, false
	}
	total := len(posts)
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     "Ghost Newsletter Posts",
		Markdown:  "# Ghost Newsletter Posts\n\n" + formatDeclarativeGFMTable([]string{"Title", "Author", "Published", "URL"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave2dIntPtr(total),
		Returned:  wave2dIntPtr(len(recs)),
		Truncated: wave2dBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return legacyBatch27MediaFinalize(doc, true)
}

func frozenChangelogFeedFormatXML(rawXML, origURL string) (*DeclarativeFormattedDoc, bool) {
	clean := strings.TrimSpace(strings.TrimPrefix(stripInvisibleAndNUL(rawXML), "\ufeff"))
	if clean == "" {
		return nil, false
	}
	probe := clean
	if len(probe) > 4096 {
		probe = probe[:4096]
	}
	low := strings.ToLower(probe)
	if strings.Contains(low, "<!doctype html") || strings.Contains(low, "<html") {
		return nil, false
	}
	if !strings.Contains(low, "<rss") && !strings.Contains(low, "<feed") && !strings.Contains(low, "<channel") {
		return nil, false
	}

	type feedItem struct {
		title   string
		link    string
		pubDate string
		summary string
	}

	dec := xml.NewDecoder(strings.NewReader(clean))
	dec.Strict = false
	var stack []string
	var channelTitle, channelLink, channelDesc string
	var items []feedItem
	var cur *feedItem
	tokens := 0

	for {
		tok, err := dec.Token()
		if err == io.EOF || err != nil {
			break
		}
		tokens++
		if tokens > legacyBatch27MaxXMLTokens {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			stack = append(stack, name)
			if name == "item" || name == "entry" {
				cur = &feedItem{}
			} else if cur != nil && name == "link" {
				for _, attr := range t.Attr {
					if strings.EqualFold(attr.Name.Local, "href") && cur.link == "" {
						cur.link = wave2dDevValidHTTPS(attr.Value)
					}
				}
			} else if cur == nil && name == "link" {
				for _, attr := range t.Attr {
					if strings.EqualFold(attr.Name.Local, "href") && channelLink == "" {
						channelLink = wave2dDevValidHTTPS(attr.Value)
					}
				}
			}
		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			if (name == "item" || name == "entry") && cur != nil {
				if cur.title != "" || cur.link != "" {
					items = append(items, *cur)
				}
				cur = nil
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) == 0 {
				continue
			}
			txt := strings.TrimSpace(string(t))
			if txt == "" {
				continue
			}
			curTag := stack[len(stack)-1]
			if cur != nil {
				switch curTag {
				case "title":
					if cur.title == "" {
						cur.title = wave2dDevHTMLFragmentToPlain(txt, 260)
					}
				case "link":
					if cur.link == "" {
						cur.link = wave2dDevValidHTTPS(txt)
					}
				case "pubdate", "published", "updated", "date":
					if cur.pubDate == "" {
						cur.pubDate = wave2dDevNormalizeDate(txt)
					}
				case "description", "summary", "content", "encoded":
					if cur.summary == "" {
						cur.summary = wave2dDevHTMLFragmentToPlain(txt, 320)
					}
				}
			} else {
				switch curTag {
				case "title":
					if channelTitle == "" {
						channelTitle = wave2dDevHTMLFragmentToPlain(txt, 200)
					}
				case "link":
					if channelLink == "" {
						channelLink = wave2dDevValidHTTPS(txt)
					}
				case "description", "subtitle":
					if channelDesc == "" {
						channelDesc = wave2dDevHTMLFragmentToPlain(txt, 400)
					}
				}
			}
		}
	}
	if len(items) == 0 {
		return nil, false
	}
	if channelTitle == "" {
		channelTitle = wave2dDevFirstNonEmpty(ExtractSlugTitleFromURL(origURL), "Edge & Cloud Changelog")
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	if channelLink != "" {
		links = append(links, channelLink)
	}
	for _, it := range items {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		t := wave2dDevFirstNonEmpty(it.title, it.link)
		if t == "" {
			continue
		}
		rec := map[string]any{
			"source": "edge-cloud-changelogs",
			"title":  t,
		}
		if it.pubDate != "" {
			rec["publishedAt"] = it.pubDate
		}
		if it.link != "" {
			rec["url"] = it.link
			links = append(links, it.link)
		}
		if it.summary != "" {
			rec["summary"] = it.summary
		}
		recs = append(recs, rec)
		rows = append(rows, []string{t, wave2dDevFirstNonEmpty(it.pubDate, "-"), wave2dDevFirstNonEmpty(it.link, "-")})
	}
	if len(recs) == 0 {
		return nil, false
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(channelTitle))
	if channelDesc != "" {
		blocks = append(blocks, channelDesc)
	}
	blocks = append(blocks, formatDeclarativeGFMTable([]string{"Entry", "Published", "URL"}, rows))

	total := len(items)
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:       channelTitle,
		Description: channelDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dDevIntPtr(total),
		Returned:    wave2dDevIntPtr(len(recs)),
		Truncated:   wave2dDevBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return legacyWave2dFinalize(doc, true)
}

func frozenMediaFeedFormatXML(rawXML, origURL, sourceID string) (*DeclarativeFormattedDoc, bool) {
	clean := strings.TrimSpace(strings.TrimPrefix(stripInvisibleAndNUL(rawXML), "\ufeff"))
	if clean == "" {
		return nil, false
	}
	probe := clean
	if len(probe) > 4096 {
		probe = probe[:4096]
	}
	low := asciiLowerExtractString(probe)
	if strings.Contains(low, "<!doctype html") || strings.Contains(low, "<html") {
		return nil, false
	}
	if !strings.Contains(low, "<rss") && !strings.Contains(low, "<feed") && !strings.Contains(low, "<channel") && !strings.Contains(low, "<rdf:rdf") {
		return nil, false
	}

	type feedItem struct {
		title   string
		link    string
		pubDate string
		author  string
		summary string
	}

	dec := xml.NewDecoder(strings.NewReader(clean))
	dec.Strict = false

	var stack []string
	var channelTitle, channelLink, channelDesc string
	var items []feedItem
	totalItems := 0
	var cur *feedItem
	tokens := 0

	for {
		tok, err := dec.Token()
		if err == io.EOF || err != nil {
			break
		}
		tokens++
		if tokens > legacyBatch27MaxXMLTokens {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			stack = append(stack, name)
			if name == "item" || name == "entry" {
				cur = &feedItem{}
			} else if cur != nil && name == "link" {
				if len(items) < wave2dMaxRecords {
					for _, attr := range t.Attr {
						if strings.EqualFold(attr.Name.Local, "href") && cur.link == "" {
							cur.link = wave2dValidHTTPS(attr.Value)
						}
					}
				} else if cur.link == "" {
					for _, attr := range t.Attr {
						if strings.EqualFold(attr.Name.Local, "href") && strings.TrimSpace(attr.Value) != "" {
							cur.link = "1"
							break
						}
					}
				}
			} else if cur == nil && name == "link" {
				for _, attr := range t.Attr {
					if strings.EqualFold(attr.Name.Local, "href") && channelLink == "" {
						channelLink = wave2dValidHTTPS(attr.Value)
					}
				}
			}
		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			if (name == "item" || name == "entry") && cur != nil {
				if cur.title != "" || cur.link != "" {
					totalItems++
					if len(items) < wave2dMaxRecords {
						items = append(items, *cur)
					}
				}
				cur = nil
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) == 0 {
				continue
			}
			curTag := stack[len(stack)-1]
			if cur != nil && len(items) >= wave2dMaxRecords {
				if (curTag == "title" || curTag == "link") && len(t) > 0 {
					txt := strings.TrimSpace(string(t))
					if txt != "" {
						if curTag == "title" && cur.title == "" {
							cur.title = "1"
						} else if curTag == "link" && cur.link == "" {
							cur.link = "1"
						}
					}
				}
				continue
			}
			txt := strings.TrimSpace(string(t))
			if txt == "" {
				continue
			}
			if cur != nil {
				switch curTag {
				case "title":
					if cur.title == "" {
						cur.title = legacyWave2dHTMLFragmentToPlain(txt, 280)
					}
				case "link":
					if cur.link == "" {
						cur.link = wave2dValidHTTPS(txt)
					}
				case "pubdate", "published", "updated", "date":
					if cur.pubDate == "" {
						cur.pubDate = wave2dNormalizeDate(txt)
					}
				case "creator", "contributor", "author", "name":
					if cur.author == "" {
						cur.author = SanitizeSchemaPlainField(txt, 140)
					}
				case "description", "summary", "encoded", "content":
					if cur.summary == "" {
						cur.summary = legacyWave2dHTMLFragmentToPlain(txt, 300)
					}
				}
			} else {
				switch curTag {
				case "title":
					if channelTitle == "" {
						channelTitle = legacyWave2dHTMLFragmentToPlain(txt, 240)
					}
				case "link":
					if channelLink == "" {
						channelLink = wave2dValidHTTPS(txt)
					}
				case "description", "subtitle":
					if channelDesc == "" {
						channelDesc = legacyWave2dHTMLFragmentToPlain(txt, 400)
					}
				}
			}
		}
	}

	if len(items) == 0 {
		return nil, false
	}
	if channelTitle == "" {
		channelTitle = wave2dFirstNonEmpty(ExtractSlugTitleFromURL(origURL), sourceID+" Feed")
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	if channelLink != "" {
		links = append(links, channelLink)
	}
	for _, it := range items {
		if len(recs) >= wave2dMaxRecords {
			break
		}
		t := wave2dFirstNonEmpty(it.title, it.link)
		if t == "" {
			continue
		}
		rec := map[string]any{
			"source": sourceID,
			"title":  t,
		}
		if it.author != "" {
			rec["author"] = it.author
		}
		if it.pubDate != "" {
			rec["publishedAt"] = it.pubDate
		}
		if it.link != "" {
			rec["url"] = it.link
			links = append(links, it.link)
		}
		if it.summary != "" {
			rec["summary"] = it.summary
		}
		recs = append(recs, rec)
		rows = append(rows, []string{t, wave2dFirstNonEmpty(it.author, "-"), wave2dFirstNonEmpty(it.pubDate, "-"), wave2dFirstNonEmpty(it.link, "-")})
	}
	if len(recs) == 0 {
		return nil, false
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(channelTitle))
	if channelDesc != "" {
		blocks = append(blocks, channelDesc)
	}
	blocks = append(blocks, formatDeclarativeGFMTable([]string{"Title", "Author", "Published", "URL"}, rows))

	total := totalItems
	if total < len(recs) {
		total = len(recs)
	}
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:       channelTitle,
		Description: channelDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dIntPtr(total),
		Returned:    wave2dIntPtr(len(recs)),
		Truncated:   wave2dBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return legacyBatch27MediaFinalize(doc, true)
}

// acceptBatch27DSLStage3SecurityImprovement accounts for Stage 3's intentional security backstops:
//  1. executable URI scheme stripping (acceptDSLExecutableURISchemeSecurityImprovement), and
//  2. isSafePublicHTTPSFeedURL filtering on doc.Links (emitter.go:2516), which rejects entity-encoded
//     unsafe URL characters such as `&gt;` that legacy waveCommonFinalizeDoc's SanitizeSchemaHTTPSURL kept.
func acceptBatch27DSLStage3SecurityImprovement(payload, inURL string, wantOK bool, wantDoc *DeclarativeFormattedDoc, gotOK bool, gotDoc *DeclarativeFormattedDoc) bool {
	if acceptDSLExecutableURISchemeSecurityImprovement(payload, inURL, wantOK, wantDoc, gotOK, gotDoc) {
		return true
	}
	if !wantOK || !gotOK || wantDoc == nil || gotDoc == nil || len(wantDoc.Links) == 0 {
		return false
	}
	cp := *wantDoc
	var filtered []string
	for _, lk := range wantDoc.Links {
		if isSafePublicHTTPSFeedURL(lk) {
			filtered = append(filtered, lk)
		}
	}
	cp.Links = filtered
	if acceptDSLExecutableURISchemeSecurityImprovement(payload, inURL, true, &cp, true, gotDoc) {
		return true
	}
	wb, _ := json.Marshal(&cp)
	gb, _ := json.Marshal(gotDoc)
	return bytes.Equal(wb, gb)
}

func TestBatch27KaggleDiffFuzzParity(t *testing.T) {
	m := loadBatch26Manifest(t, "kaggle")
	runFixtureSeededJSONDiffFuzz(t, m, "developer/kaggle", 2701, 2000, frozenKaggleFormatJSON, acceptBatch27DSLStage3SecurityImprovement)
}

func TestBatch27NewsletterGhostDiffFuzzParity(t *testing.T) {
	m := loadBatch26Manifest(t, "newsletter-archives")
	files, _ := filepath.Glob(filepath.Join("adapters", "commerce-social/newsletter-archives", "fixtures", "ghost-api-*.json"))
	type seedCase struct {
		inURL  string
		parsed any
	}
	var seeds []seedCase
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatal(err)
		}
		if p, ok := decodeJSONWithNumbers([]byte(fx.MockPayload)); ok {
			seeds = append(seeds, seedCase{inURL: fx.InputURL, parsed: p})
		}
	}
	if len(seeds) == 0 {
		t.Fatal("no ghost-api fixture seeds found")
	}
	rng := rand.New(rand.NewSource(2702))
	accepted := 0
	for i := 0; i < 2000; i++ {
		sc := seeds[i%len(seeds)]
		mut := diffFuzzMutateJSON(rng, sc.parsed, 0)
		if rng.Intn(3) == 0 {
			mut = diffFuzzMutateJSON(rng, mut, 0)
		}
		payloadBytes, err := json.Marshal(mut)
		if err != nil {
			continue
		}
		reparsed, okDec := decodeJSONWithNumbers(payloadBytes)
		if !okDec {
			continue
		}
		u, _ := url.Parse(sc.inURL)
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
		tw, okTw := resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
		if !okTw || tw == nil {
			t.Fatalf("resolveManifestTwinOnParsedURL(%s) failed", sc.inURL)
		}
		payload := string(payloadBytes)
		wantDoc, wantOK := frozenNewsletterGhostFormatJSON(reparsed, sc.inURL)
		gotDoc, gotOK := tw.Format(payload)
		if wantOK {
			accepted++
		}
		if wantOK != gotOK {
			if acceptDSLExecutableURISchemeSecurityImprovement(payload, tw.FetchURL, wantOK, wantDoc, gotOK, gotDoc) {
				continue
			}
			t.Fatalf("ghost trial %d: legacy ok=%v != dslV2 ok=%v\npayload: %s", i, wantOK, gotOK, payload)
		}
		if !wantOK {
			continue
		}
		wb, _ := json.Marshal(wantDoc)
		gb, _ := json.Marshal(gotDoc)
		if !bytes.Equal(wb, gb) {
			if acceptDSLExecutableURISchemeSecurityImprovement(payload, tw.FetchURL, wantOK, wantDoc, gotOK, gotDoc) {
				continue
			}
			t.Fatalf("ghost trial %d: doc mismatch\nlegacy: %s\ndslV2:  %s\npayload: %s", i, wb, gb, payload)
		}
	}
	if accepted == 0 {
		t.Fatal("ghost: 0 mutated payloads accepted")
	}
}

func TestBatch27MediumXSSIDiffFuzzParity(t *testing.T) {
	m := loadBatch26Manifest(t, "medium")
	files := []string{
		filepath.Join("adapters", "commerce-social/medium", "fixtures", "default.json"),
		filepath.Join("adapters", "commerce-social/medium", "fixtures", "post-shortlink-xssi.json"),
		filepath.Join("adapters", "commerce-social/medium", "fixtures", "article-slug-xssi.json"),
	}
	type seedCase struct {
		inURL  string
		parsed any
	}
	var seeds []seedCase
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatal(err)
		}
		stripped := legacyWave2dStripMediumAntiXSSI([]byte(fx.MockPayload))
		if p, ok := decodeJSONWithNumbers(stripped); ok {
			seeds = append(seeds, seedCase{inURL: fx.InputURL, parsed: p})
		}
	}
	prefixes := []string{"])}while(1);</x>", "])}while(1);", "\xEF\xBB\xBF  ])}while(1);</x>\n", ""}
	rng := rand.New(rand.NewSource(2703))
	accepted := 0
	for i := 0; i < 2000; i++ {
		sc := seeds[i%len(seeds)]
		mut := diffFuzzMutateJSON(rng, sc.parsed, 0)
		if rng.Intn(3) == 0 {
			mut = diffFuzzMutateJSON(rng, mut, 0)
		}
		payloadBytes, err := json.Marshal(mut)
		if err != nil {
			continue
		}
		prefix := prefixes[rng.Intn(len(prefixes))]
		wire := prefix + string(payloadBytes)
		stripped := legacyWave2dStripMediumAntiXSSI([]byte(wire))
		var wantDoc *DeclarativeFormattedDoc
		var wantOK bool
		if len(stripped) > 0 {
			if reparsed, okDec := decodeJSONWithNumbers(stripped); okDec {
				wantDoc, wantOK = frozenMediumFormatJSON(reparsed, sc.inURL)
			}
		}
		u, _ := url.Parse(sc.inURL)
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
		tw, okTw := resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
		if !okTw || tw == nil {
			t.Fatalf("resolveManifestTwinOnParsedURL(%s) failed", sc.inURL)
		}
		gotDoc, gotOK := tw.Format(wire)
		if wantOK {
			accepted++
		}
		if wantOK != gotOK {
			if acceptDSLExecutableURISchemeSecurityImprovement(wire, tw.FetchURL, wantOK, wantDoc, gotOK, gotDoc) {
				continue
			}
			t.Fatalf("medium trial %d: legacy ok=%v != dslV2 ok=%v\nwire: %s", i, wantOK, gotOK, wire)
		}
		if !wantOK {
			continue
		}
		wb, _ := json.Marshal(wantDoc)
		gb, _ := json.Marshal(gotDoc)
		if !bytes.Equal(wb, gb) {
			if acceptDSLExecutableURISchemeSecurityImprovement(wire, tw.FetchURL, wantOK, wantDoc, gotOK, gotDoc) {
				continue
			}
			t.Fatalf("medium trial %d: doc mismatch\nlegacy: %s\ndslV2:  %s\nwire: %s", i, wb, gb, wire)
		}
	}
	if accepted == 0 {
		t.Fatal("medium: 0 mutated payloads accepted")
	}
}

func runBatch27FeedXMLDiffFuzz(t *testing.T, adapterID, inURL string, seed int64, allowRDF bool, legacyFn func(rawXML, fetchURL string) (*DeclarativeFormattedDoc, bool)) {
	t.Helper()
	m := loadBatch26Manifest(t, adapterID)
	u, _ := url.Parse(inURL)
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	tw, okTw := resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
	if !okTw || tw == nil {
		t.Fatalf("resolveManifestTwinOnParsedURL(%s) failed", inURL)
	}

	xmlEsc := func(s string) string {
		return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
	}
	rng := rand.New(rand.NewSource(seed))
	chanTitles := []string{"Platform Feed", "Release &gt; Notes [2026]", "", "   "}
	chanDescs := []string{"Weekly updates.", "Updates [v2] &gt; fast", "", "   "}
	links := []string{
		"https://example.org/post/1",
		"https://example.org",
		"http://insecure.example.org/post",
		"",
	}
	itemTitles := []string{"Launch v2.0", "Fix [Edge] &gt; Queue", "", "   "}
	authors := []string{"Jane Doe", "Team [Core]", "", "   "}
	dates := []string{"2026-11-20T12:00:00Z", "Fri, 20 Nov 2026 12:00:00 GMT", "2026-02-30T00:00:00Z", "not-a-date", ""}
	summaries := []string{"Clean text summary.", "<p>HTML <b>summary</b> body.</p>", "", "   "}

	accepted := 0
	for trial := 0; trial < 1500; trial++ {
		if trial%30 == 0 {
			bad := []string{
				"",
				"<!doctype html><html><body><rss><channel><item><title>x</title></item></channel></rss></body></html>",
				"<html><body>404</body></html>",
				"<rss><channel><title>Empty</title></channel></rss>",
			}[rng.Intn(4)]
			wDoc, wOK := legacyFn(bad, tw.FetchURL)
			gDoc, gOK := tw.Format(bad)
			if wOK != gOK {
				t.Fatalf("%s negative trial %d: legacy ok=%v (doc=%+v) != dsl ok=%v (doc=%+v)", adapterID, trial, wOK, wDoc, gOK, gDoc)
			}
			continue
		}
		maxKinds := 3
		if allowRDF {
			maxKinds = 4
		}
		kind := rng.Intn(maxKinds) // 0=rss, 1=atom, 2=bare channel, 3=rdf
		nItems := 1 + rng.Intn(5)
		if rng.Intn(15) == 0 {
			nItems = 27 + rng.Intn(4)
		}
		var sb strings.Builder
		sb.WriteString(`<?xml version="1.0" encoding="utf-8"?>`)
		ct := chanTitles[rng.Intn(len(chanTitles))]
		cd := chanDescs[rng.Intn(len(chanDescs))]
		cl := links[rng.Intn(len(links))]

		switch kind {
		case 0:
			sb.WriteString(`<rss version="2.0" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel>`)
			if ct != "" {
				sb.WriteString("<title>" + xmlEsc(ct) + "</title>")
			}
			if cl != "" {
				sb.WriteString("<link>" + xmlEsc(cl) + "</link>")
			}
			if cd != "" {
				sb.WriteString("<description>" + xmlEsc(cd) + "</description>")
			}
		case 1:
			sb.WriteString(`<feed xmlns="http://www.w3.org/2005/Atom">`)
			if ct != "" {
				sb.WriteString(`<title type="text">` + xmlEsc(ct) + "</title>")
			}
			if cl != "" {
				sb.WriteString(`<link rel="alternate" href="` + xmlEsc(cl) + `"/>`)
			}
			if cd != "" {
				sb.WriteString("<subtitle>" + xmlEsc(cd) + "</subtitle>")
			}
		case 2:
			sb.WriteString(`<channel>`)
			if ct != "" {
				sb.WriteString("<title>" + xmlEsc(ct) + "</title>")
			}
			if cl != "" {
				sb.WriteString("<link>" + xmlEsc(cl) + "</link>")
			}
		case 3:
			sb.WriteString(`<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" xmlns:dc="http://purl.org/dc/elements/1.1/"><channel>`)
			if ct != "" {
				sb.WriteString("<title>" + xmlEsc(ct) + "</title>")
			}
			if cl != "" {
				sb.WriteString("<link>" + xmlEsc(cl) + "</link>")
			}
			if cd != "" {
				sb.WriteString("<description>" + xmlEsc(cd) + "</description>")
			}
			sb.WriteString("</channel>")
		}

		itemTag := "item"
		if kind == 1 {
			itemTag = "entry"
		}
		for j := 0; j < nItems; j++ {
			sb.WriteString("<" + itemTag + ">")
			it := itemTitles[rng.Intn(len(itemTitles))]
			il := links[rng.Intn(len(links))]
			au := authors[rng.Intn(len(authors))]
			dt := dates[rng.Intn(len(dates))]
			sm := summaries[rng.Intn(len(summaries))]
			if it != "" {
				sb.WriteString("<title>" + xmlEsc(it) + "</title>")
			}
			if il != "" {
				if kind == 1 {
					sb.WriteString(`<link href="` + xmlEsc(il) + `"/>`)
				} else {
					sb.WriteString("<link>" + xmlEsc(il) + "</link>")
				}
			}
			if allowRDF && au != "" {
				if kind == 1 {
					sb.WriteString("<author><name>" + xmlEsc(au) + "</name></author>")
				} else {
					sb.WriteString("<dc:creator>" + xmlEsc(au) + "</dc:creator>")
				}
			}
			if dt != "" {
				dateTag := []string{"pubDate", "published", "updated", "dc:date"}[rng.Intn(4)]
				sb.WriteString("<" + dateTag + ">" + xmlEsc(dt) + "</" + dateTag + ">")
			}
			if sm != "" {
				if strings.Contains(sm, "<") {
					sb.WriteString("<description><![CDATA[" + sm + "]]></description>")
				} else {
					sb.WriteString("<summary>" + xmlEsc(sm) + "</summary>")
				}
			}
			sb.WriteString("</" + itemTag + ">")
		}
		switch kind {
		case 0:
			sb.WriteString("</channel></rss>")
		case 1:
			sb.WriteString("</feed>")
		case 2:
			sb.WriteString("</channel>")
		case 3:
			sb.WriteString("</rdf:RDF>")
		}

		rawXML := sb.String()
		wDoc, wOK := legacyFn(rawXML, tw.FetchURL)
		gDoc, gOK := tw.Format(rawXML)
		if wOK {
			accepted++
		}
		if wOK != gOK {
			t.Fatalf("%s trial %d: legacy ok=%v != dslV2 ok=%v\nxml: %s", adapterID, trial, wOK, gOK, rawXML)
		}
		if !wOK {
			continue
		}
		wb, _ := json.Marshal(wDoc)
		gb, _ := json.Marshal(gDoc)
		if !bytes.Equal(wb, gb) {
			if allowRDF && acceptFeedPost25NonHTTPSLinkCountConsistency(rawXML, wDoc, gDoc) {
				continue
			}
			t.Fatalf("%s trial %d: doc mismatch\nlegacy: %s\ndslV2:  %s\nxml: %s", adapterID, trial, wb, gb, rawXML)
		}
	}
	if accepted == 0 {
		t.Fatalf("%s: 0 mutated XML payloads accepted", adapterID)
	}
}

// acceptFeedPost25NonHTTPSLinkCountConsistency accounts for wave2dFormatFeedXML's streaming post-25 fast-count
// shortcut (lines 988-999), which skipped wave2dValidHTTPS on <link> tags after 25 valid items were collected and
// counted trailing items whose <title> was blank/tags-only and whose <link> was non-HTTPS (`http://...`).
// dslV2 validates `https://` uniformly across all items 1..1000 (matching wave2dDevFormatChangelogFeedXML).
func acceptFeedPost25NonHTTPSLinkCountConsistency(rawXML string, wDoc, gDoc *DeclarativeFormattedDoc) bool {
	if wDoc == nil || gDoc == nil || !strings.Contains(rawXML, "http://") {
		return false
	}
	if len(wDoc.Records) != 25 || len(gDoc.Records) != 25 || wDoc.Total == nil || gDoc.Total == nil || *wDoc.Total <= *gDoc.Total {
		return false
	}
	cpW := *wDoc
	cpW.Total = gDoc.Total
	cpW.Truncated = gDoc.Truncated
	cpW.NextCursor = gDoc.NextCursor
	wb, _ := json.Marshal(&cpW)
	gb, _ := json.Marshal(gDoc)
	return bytes.Equal(wb, gb)
}

func TestBatch27ChangelogXMLDiffFuzzParity(t *testing.T) {
	runBatch27FeedXMLDiffFuzz(t, "edge-cloud-changelogs", "https://developers.cloudflare.com/changelog/rss/d1.xml", 2704, false, frozenChangelogFeedFormatXML)
}

func TestBatch27MediaFeedsXMLDiffFuzzParity(t *testing.T) {
	runBatch27FeedXMLDiffFuzz(t, "npr-pbs", "https://feeds.npr.org/1001/rss.xml", 2705, true, func(rawXML, fetchURL string) (*DeclarativeFormattedDoc, bool) {
		return frozenMediaFeedFormatXML(rawXML, fetchURL, "npr-pbs")
	})
	runBatch27FeedXMLDiffFuzz(t, "newsletter-archives", "https://demo.ghost.io/rss/", 2706, true, func(rawXML, fetchURL string) (*DeclarativeFormattedDoc, bool) {
		return frozenMediaFeedFormatXML(rawXML, fetchURL, "newsletter-archives")
	})
	runBatch27FeedXMLDiffFuzz(t, "newswire-pack", "https://www.prnewswire.com/rss/news-releases-list.rss", 2707, true, func(rawXML, fetchURL string) (*DeclarativeFormattedDoc, bool) {
		return frozenMediaFeedFormatXML(rawXML, fetchURL, "newswire-pack")
	})
	runBatch27FeedXMLDiffFuzz(t, "medium", "https://medium.com/feed/@medium", 2708, true, func(rawXML, fetchURL string) (*DeclarativeFormattedDoc, bool) {
		return frozenMediaFeedFormatXML(rawXML, fetchURL, "medium")
	})
}
