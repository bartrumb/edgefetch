package extract

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// DSL v2 batch 35 parity: frozen copies of the 12 migrated Wave 2C / Wave 2D / Wave 3 / Round 2
// JSON, CSV/RDB, and XML formatters (ifixit_json, threads_api_json, lemmy_json, openstreetmap_json,
// weather_gov_json, nhl_api_json, shopify_storefront_graphql_json, public_share_csv, usgs_water_rdb,
// fhfa_hpi_csv, fpds_atom_xml, dailymed_spl_xml), verified against the live pure-data dslV2 manifests
// across 18,000 differential mutation trials.

var frozenBatch35RxRDBSpec = newLazyRegexp(`^[0-9]+[sdnf](?:\s+[0-9]+[sdnf])*$`)

func frozenBatch35IFixitJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch35FormatIFixitJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3CycFinalizeOpts)
}

func frozenBatch35ThreadsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, isObj := parsed.(map[string]any)
	if !isObj || waveCommonIsJSONError(obj, &wave3SocialJSONErrOpts) {
		return nil, false
	}
	doc, ok := frozenBatch35FormatThreadsJSONCore(obj, origURL)
	return frozenBatch33Finalize(doc, ok, wave3SocialFinalizeOpts)
}

func frozenBatch35LemmyJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch35FormatLemmyJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3CommFinalizeOpts)
}

func frozenBatch35WeatherGovJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch35FormatWeatherGovJSONCore(parsed, origURL)
	return frozenBatch30Finalize(doc, ok, wave2cScienceFinalizeOpts)
}

func frozenBatch35OpenStreetMapJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch35FormatOpenStreetMapJSONCore(parsed, origURL)
	return frozenBatch30Finalize(doc, ok, wave2cScienceFinalizeOpts)
}

func frozenBatch35NHLJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch35FormatNHLJSONCore(parsed, origURL)
	return frozenBatch30Finalize(doc, ok, wave2dSportsFinalizeOpts)
}

func frozenBatch35ShopifyStorefrontJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	host := waveCommonHostOf(origURL)
	doc := frozenBatch35FormatShopifyStorefrontCore(parsed, host)
	if doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, wave2dDevFinalizeOpts), true
}

func frozenBatch35PublicShareCSV(rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return waveCommonFormatTextMode(rawBody, wave2dSportsMaxTextBytes, params, origURL, frozenBatch35FormatPublicShareCSVCore, wave2dSportsFinalizeOpts)
}

func frozenBatch35UsgsWaterRDB(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	if len(rawBody) == 0 || len(rawBody) > wave2cScienceMaxJSONBytes {
		return nil, false
	}
	doc, ok := frozenBatch35FormatUsgsWaterRDBCore(rawBody, origURL)
	return frozenBatch30Finalize(doc, ok, wave2cScienceFinalizeOpts)
}

func frozenBatch35FHFAHPICSV(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	if len(rawBody) == 0 || len(rawBody) > wave2dLocalMaxCSVBytes {
		return nil, false
	}
	doc, ok := frozenBatch35FormatFHFAHPICSVCore(rawBody, origURL)
	return frozenBatch30Finalize(doc, ok, wave2dLocalFinalizeOpts)
}

func frozenBatch35FPDSAtomXML(rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return frozenBatch35FormatFPDSAtomXMLCore(rawBody, params, origURL)
}

func frozenBatch35DailyMedSPLXML(rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if len(rawBody) == 0 || len(rawBody) > wave2cHTMaxJSONBytes {
		return nil, false
	}
	cleanRaw := strings.TrimSpace(strings.TrimPrefix(stripInvisibleAndNUL(rawBody), "\ufeff"))
	if cleanRaw == "" || cleanRaw[0] != '<' {
		return nil, false
	}
	lower := asciiLowerExtractString(wave2cHTHead(cleanRaw, 2048))
	if strings.Contains(lower, "<!doctype html") || strings.Contains(lower, "<html") {
		return nil, false
	}
	doc, ok := frozenBatch35FormatDailyMedSPLXMLCore(cleanRaw, params, origURL)
	return frozenBatch30Finalize(doc, ok, wave2cHTFinalizeOpts)
}

func frozenBatch35FormatIFixitJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}
	if errFlag, isErr := obj["error"].(bool); isErr && errFlag {
		return nil, false
	}
	if msg := wave3CycPlain(obj["message"], 200); msg != "" && obj["guideid"] == nil && obj["wikiid"] == nil {
		return nil, false
	}

	var links []string
	seenLinks := make(map[string]bool)
	canonURL := SanitizeSchemaHTTPSURL(obj["url"], origURL)
	wave3CycAddLink(&links, seenLinks, canonURL, origURL)

	// Case 1: Guide JSON (`/api/2.0/guides/{id}`)
	if obj["guideid"] != nil {
		guideID := wave3CycPlain(obj["guideid"], 32)
		title := wave3CycPlain(obj["title"], 240)
		if title == "" {
			return nil, false
		}
		subject := wave3CycPlain(obj["subject"], 160)
		category := wave3CycPlain(obj["category"], 120)
		difficulty := wave3CycPlain(obj["difficulty"], 64)
		timeReq := wave3CycPlain(obj["time_required"], 64)
		summary := wave3CycPlain(obj["summary"], 1000)
		intro := wave3CycPlain(obj["introduction_raw"], 1600)
		if intro == "" {
			intro = waveCommonCleanText(wave3CycStringVal(obj["introduction_rendered"]))
		}
		conclusion := wave3CycPlain(obj["conclusion_raw"], 1000)

		var bullets []string
		bullets = append(bullets, "- **Guide ID**: `"+guideID+"`")
		if category != "" {
			bullets = append(bullets, "- **Category**: "+category)
		}
		if subject != "" {
			bullets = append(bullets, "- **Subject**: "+subject)
		}
		if difficulty != "" {
			bullets = append(bullets, "- **Difficulty**: "+difficulty)
		}
		if timeReq != "" {
			bullets = append(bullets, "- **Time Required**: "+timeReq)
		}
		if canonURL != "" {
			bullets = append(bullets, "- **URL**: "+canonURL)
		}

		var tools []string
		if arr, okT := obj["tools"].([]any); okT {
			for _, it := range arr {
				if m, okM := it.(map[string]any); okM {
					nm := wave3CycFirstNonEmpty(wave3CycPlain(m["text"], 160), wave3CycPlain(m["title"], 160), wave3CycPlain(m["name"], 160))
					if nm != "" {
						tools = append(tools, "- "+escapeDeclMarkdownBrackets(nm))
					}
					wave3CycAddLink(&links, seenLinks, wave3CycStringVal(m["url"]), origURL)
				}
			}
		}

		var parts []string
		if arr, okP := obj["parts"].([]any); okP {
			for _, it := range arr {
				if m, okM := it.(map[string]any); okM {
					nm := wave3CycFirstNonEmpty(wave3CycPlain(m["text"], 160), wave3CycPlain(m["title"], 160), wave3CycPlain(m["name"], 160))
					if nm != "" {
						parts = append(parts, "- "+escapeDeclMarkdownBrackets(nm))
					}
					wave3CycAddLink(&links, seenLinks, wave3CycStringVal(m["url"]), origURL)
				}
			}
		}

		var stepsMD []string
		var recs []map[string]any
		if arr, okS := obj["steps"].([]any); okS {
			for idx, rawStep := range arr {
				sm, okM := rawStep.(map[string]any)
				if !okM {
					continue
				}
				stepTitle := wave3CycPlain(sm["title"], 160)
				var lineTexts []string
				if linesArr, okL := sm["lines"].([]any); okL {
					for _, rl := range linesArr {
						if lm, okLM := rl.(map[string]any); okLM {
							txt := wave3CycFirstNonEmpty(wave3CycPlain(lm["text_raw"], 600), waveCommonCleanText(wave3CycStringVal(lm["text_rendered"])))
							if txt != "" {
								lineTexts = append(lineTexts, txt)
							}
						}
					}
				}
				joined := strings.Join(lineTexts, " ")
				if stepTitle == "" && joined == "" {
					continue
				}
				stepLabel := fmt.Sprintf("Step %d", idx+1)
				if stepTitle != "" {
					stepLabel += ": " + stepTitle
				}
				if idx < wave3CycMaxRecords {
					if joined != "" {
						stepsMD = append(stepsMD, fmt.Sprintf("%d. **%s** — %s", idx+1, escapeDeclMarkdownBrackets(stepLabel), joined))
					} else {
						stepsMD = append(stepsMD, fmt.Sprintf("%d. **%s**", idx+1, escapeDeclMarkdownBrackets(stepLabel)))
					}
				}
				recs = append(recs, map[string]any{
					"guideId":    guideID,
					"stepNumber": idx + 1,
					"title":      stepTitle,
					"text":       sliceRunesMax(joined, 400),
				})
			}
		}

		blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
		if summary != "" {
			blocks = append(blocks, summary)
		}
		if intro != "" && intro != summary {
			blocks = append(blocks, "## Introduction\n\n"+intro)
		}
		if len(tools) > 0 {
			blocks = append(blocks, "## Tools\n\n"+strings.Join(tools, "\n"))
		}
		if len(parts) > 0 {
			blocks = append(blocks, "## Parts\n\n"+strings.Join(parts, "\n"))
		}
		if len(stepsMD) > 0 {
			blocks = append(blocks, "## Steps\n\n"+strings.Join(stepsMD, "\n"))
		}
		if conclusion != "" {
			blocks = append(blocks, "## Conclusion\n\n"+conclusion)
		}
		if len(recs) == 0 {
			recs = append(recs, map[string]any{
				"guideId":    guideID,
				"title":      title,
				"difficulty": difficulty,
				"time":       timeReq,
			})
		}

		return &DeclarativeFormattedDoc{
			Title:       title,
			Description: sliceRunesMax(wave3CycFirstNonEmpty(summary, intro), 260),
			Markdown:    strings.Join(blocks, "\n\n"),
			Links:       links,
			Records:     recs,
		}, true
	}

	// Case 2: Wiki JSON (`/api/2.0/wikis/{ns}/{name}`)
	if obj["wikiid"] != nil {
		wikiID := wave3CycPlain(obj["wikiid"], 32)
		ns := wave3CycPlain(obj["namespace"], 64)
		title := wave3CycFirstNonEmpty(wave3CycPlain(obj["display_title"], 240), wave3CycPlain(obj["title"], 240))
		if title == "" {
			return nil, false
		}
		desc := wave3CycPlain(obj["description"], 800)
		contentsMD := ""
		if rendered := wave3CycStringVal(obj["contents_rendered"]); rendered != "" {
			contentsMD = wave3CycFragToMD(rendered, origURL)
		}
		if contentsMD == "" {
			contentsMD = wave3CycPlain(obj["contents_raw"], 4000)
		}
		if contentsMD == "" && desc == "" {
			return nil, false
		}
		var bullets []string
		bullets = append(bullets, "- **Wiki ID**: `"+wikiID+"`")
		if ns != "" {
			bullets = append(bullets, "- **Namespace**: `"+ns+"`")
		}
		if anc, okA := obj["ancestors"].([]any); okA && len(anc) > 0 {
			var crumb []string
			for _, a := range anc {
				if s := wave3CycPlain(a, 64); s != "" {
					crumb = append(crumb, s)
				}
			}
			if len(crumb) > 0 {
				bullets = append(bullets, "- **Ancestors**: "+strings.Join(crumb, " > "))
			}
		}
		if canonURL != "" {
			bullets = append(bullets, "- **URL**: "+canonURL)
		}

		blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
		if desc != "" {
			blocks = append(blocks, desc)
		}
		if contentsMD != "" {
			blocks = append(blocks, contentsMD)
		}
		return &DeclarativeFormattedDoc{
			Title:       title,
			Description: sliceRunesMax(desc, 260),
			Markdown:    strings.Join(blocks, "\n\n"),
			Links:       links,
			Records: []map[string]any{{
				"wikiId":    wikiID,
				"namespace": ns,
				"title":     title,
			}},
		}, true
	}

	return nil, false
}

func frozenBatch35FormatThreadsJSONCore(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	// List endpoint (/v1.0/me/threads, /replies, /conversation, /keyword_search)
	if dataArr, ok := obj["data"].([]any); ok {
		if len(dataArr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seenLinks := make(map[string]bool)

		for _, rawItem := range dataArr {
			if len(recs) >= wave3SocialMaxRecords {
				break
			}
			it, ok := rawItem.(map[string]any)
			if !ok {
				continue
			}
			id := wave3SocialPlain(it["id"], 64)
			user := wave3SocialPlain(it["username"], 80)
			text := wave3SocialSanitizeUntrustedContent(jsonScalarToString(it["text"]), 600)
			mType := wave3SocialPlain(it["media_type"], 40)
			ts := wave3SocialPlain(it["timestamp"], 48)
			perm := SanitizeSchemaHTTPSURL(jsonScalarToString(it["permalink"]), origURL)
			if id == "" && text == "" && user == "" {
				continue
			}
			rec := map[string]any{}
			if id != "" {
				rec["id"] = id
			}
			if user != "" {
				rec["username"] = user
			}
			if text != "" {
				rec["text"] = text
			}
			if mType != "" {
				rec["mediaType"] = mType
			}
			if ts != "" {
				rec["timestamp"] = ts
			}
			if perm != "" {
				rec["url"] = perm
				wave3SocialAddLink(&links, seenLinks, perm, origURL)
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(user), escapeDeclMarkdownBrackets(id), "-"),
				wave3SocialFirstNonEmpty(wave3SocialTableCell(text, 160), "-"),
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(mType), "-"),
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(ts), "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		nextCur := ""
		if paging, ok := obj["paging"].(map[string]any); ok {
			if cursors, ok := paging["cursors"].(map[string]any); ok {
				nextCur = wave3SocialPlain(cursors["after"], 160)
			}
		}
		title := "Threads Posts"
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Author", "Text", "Media Type", "Timestamp"}, rows)
		return &DeclarativeFormattedDoc{
			Title:      title,
			Markdown:   md,
			Links:      links,
			Records:    recs,
			NextCursor: nextCur,
		}, true
	}

	// Single profile or thread object
	id := wave3SocialPlain(obj["id"], 64)
	username := wave3SocialPlain(obj["username"], 80)
	name := wave3SocialPlain(obj["name"], 120)
	bio := wave3SocialSanitizeUntrustedContent(jsonScalarToString(obj["threads_biography"]), 1000)
	text := wave3SocialSanitizeUntrustedContent(jsonScalarToString(obj["text"]), 2000)
	mType := wave3SocialPlain(obj["media_type"], 40)
	ts := wave3SocialPlain(obj["timestamp"], 48)
	perm := SanitizeSchemaHTTPSURL(jsonScalarToString(obj["permalink"]), origURL)
	shortcode := wave3SocialPlain(obj["shortcode"], 48)

	if id == "" && username == "" && text == "" && bio == "" {
		return nil, false
	}

	var links []string
	seenLinks := make(map[string]bool)
	if perm != "" {
		wave3SocialAddLink(&links, seenLinks, perm, origURL)
	}
	if mediaURL := SanitizeSchemaHTTPSURL(jsonScalarToString(obj["media_url"]), origURL); mediaURL != "" {
		wave3SocialAddLink(&links, seenLinks, mediaURL, origURL)
	}

	var title string
	if text != "" {
		if username != "" {
			title = "@" + username + " on Threads"
		} else {
			title = sliceRunesMax(text, 90)
		}
	} else {
		title = wave3SocialFirstNonEmpty(name, "@"+username, "Threads Profile "+id)
	}

	var bullets []string
	rec := map[string]any{}
	if id != "" {
		bullets = append(bullets, "- **ID**: "+escapeDeclMarkdownBrackets(id))
		rec["id"] = id
	}
	if username != "" {
		bullets = append(bullets, "- **Username**: @"+escapeDeclMarkdownBrackets(username))
		rec["username"] = username
	}
	if name != "" {
		bullets = append(bullets, "- **Name**: "+escapeDeclMarkdownBrackets(name))
		rec["name"] = name
	}
	if mType != "" {
		bullets = append(bullets, "- **Media Type**: "+escapeDeclMarkdownBrackets(mType))
		rec["mediaType"] = mType
	}
	if shortcode != "" {
		bullets = append(bullets, "- **Shortcode**: "+escapeDeclMarkdownBrackets(shortcode))
		rec["shortcode"] = shortcode
	}
	if ts != "" {
		bullets = append(bullets, "- **Timestamp**: "+escapeDeclMarkdownBrackets(ts))
		rec["timestamp"] = ts
	}
	if perm != "" {
		bullets = append(bullets, "- **Permalink**: "+escapeDeclMarkdownBrackets(perm))
		rec["url"] = perm
	}
	if bio != "" {
		rec["biography"] = bio
	}
	if text != "" {
		rec["text"] = text
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if text != "" {
		blocks = append(blocks, "## Post\n\n"+escapeDeclPlainTextPreservingNewlines(text))
	}
	if bio != "" {
		blocks = append(blocks, "## Biography\n\n"+escapeDeclPlainTextPreservingNewlines(bio))
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(wave3SocialFirstNonEmpty(text, bio), 260),
		Author:        wave3SocialFirstNonEmpty(name, username),
		PublishedTime: ts,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func frozenBatch35FormatLemmyJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if m["error"] != nil {
		return nil, false
	}

	// 1. Single post_view
	if pv, ok := m["post_view"].(map[string]any); ok {
		post, _ := pv["post"].(map[string]any)
		if post == nil {
			return nil, false
		}
		title := wave3CommPlain(post["name"], 260)
		if title == "" {
			return nil, false
		}
		body := strings.TrimSpace(jsonScalarToString(post["body"]))
		postURL := SanitizeSchemaHTTPSURL(post["url"], origURL)
		published := wave3CommNormalizeDate(wave3CommPlain(post["published"], 64))
		author := ""
		if cr, ok := pv["creator"].(map[string]any); ok {
			author = wave3CommFirstNonEmpty(wave3CommPlain(cr["display_name"], 80), wave3CommPlain(cr["name"], 80))
		}
		commName := ""
		if cm, ok := pv["community"].(map[string]any); ok {
			commName = wave3CommPlain(cm["name"], 80)
		}
		bullets := []string{"- **Platform**: Lemmy"}
		if commName != "" {
			bullets = append(bullets, "- **Community**: `!"+commName+"`")
		}
		if author != "" {
			bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
		}
		if published != "" {
			bullets = append(bullets, "- **Published**: "+published)
		}
		if counts, ok := pv["counts"].(map[string]any); ok {
			score := wave3CommPlain(counts["score"], 20)
			cmts := wave3CommPlain(counts["comments"], 20)
			if score != "" || cmts != "" {
				bullets = append(bullets, fmt.Sprintf("- **Engagement**: score %s, %s comments", wave3CommFirstNonEmpty(score, "0"), wave3CommFirstNonEmpty(cmts, "0")))
			}
		}
		var links []string
		if postURL != "" {
			bullets = append(bullets, "- **External Link**: "+postURL)
			links = append(links, postURL)
		}
		if origURL != "" {
			bullets = append(bullets, "- **Source**: "+origURL)
		}
		var sections []string
		if body != "" {
			sections = append(sections, body)
		}
		rec := map[string]any{"title": title}
		if commName != "" {
			rec["community"] = commName
		}
		if author != "" {
			rec["author"] = author
		}
		if published != "" {
			rec["published"] = published
		}
		md := wave3CommRenderBulletsAndSections(title, bullets, sections)
		return &DeclarativeFormattedDoc{
			Title:         title,
			Author:        author,
			PublishedTime: published,
			Markdown:      md,
			Links:         links,
			Records:       []map[string]any{rec},
		}, true
	}

	// 2. community_view
	if cv, ok := m["community_view"].(map[string]any); ok {
		comm, _ := cv["community"].(map[string]any)
		if comm == nil {
			return nil, false
		}
		cName := wave3CommPlain(comm["name"], 100)
		cTitle := wave3CommFirstNonEmpty(wave3CommPlain(comm["title"], 200), cName)
		if cTitle == "" {
			return nil, false
		}
		desc := strings.TrimSpace(jsonScalarToString(comm["description"]))
		bullets := []string{"- **Platform**: Lemmy Community"}
		if cName != "" {
			bullets = append(bullets, "- **Handle**: `!"+cName+"`")
		}
		if counts, ok := cv["counts"].(map[string]any); ok {
			subs := wave3CommPlain(counts["subscribers"], 20)
			posts := wave3CommPlain(counts["posts"], 20)
			if subs != "" {
				bullets = append(bullets, "- **Subscribers**: "+subs)
			}
			if posts != "" {
				bullets = append(bullets, "- **Posts**: "+posts)
			}
		}
		if origURL != "" {
			bullets = append(bullets, "- **Source**: "+origURL)
		}
		var sections []string
		if desc != "" {
			sections = append(sections, desc)
		}
		md := wave3CommRenderBulletsAndSections(cTitle, bullets, sections)
		return &DeclarativeFormattedDoc{
			Title:    cTitle,
			Markdown: md,
			Records:  []map[string]any{{"name": cName, "title": cTitle}},
		}, true
	}

	// 3. comments[] list
	if rawCmts, ok := m["comments"].([]any); ok && len(rawCmts) > 0 {
		var records []map[string]any
		var cLines []string
		postTitle := ""
		for _, el := range rawCmts {
			cmView, ok := el.(map[string]any)
			if !ok {
				continue
			}
			cObj, _ := cmView["comment"].(map[string]any)
			if cObj == nil {
				continue
			}
			if postTitle == "" {
				if pObj, ok := cmView["post"].(map[string]any); ok {
					postTitle = wave3CommPlain(pObj["name"], 200)
				}
			}
			content := strings.TrimSpace(jsonScalarToString(cObj["content"]))
			if content == "" {
				continue
			}
			author := ""
			if cr, ok := cmView["creator"].(map[string]any); ok {
				author = wave3CommPlain(cr["name"], 80)
			}
			pub := wave3CommNormalizeDate(wave3CommPlain(cObj["published"], 64))
			rec := map[string]any{"author": author, "content": content}
			if pub != "" {
				rec["published"] = pub
			}
			if len(records) < wave3CommMaxRecords {
				records = append(records, rec)
			}
			cLines = append(cLines, fmt.Sprintf("### %s (%s)\n\n%s",
				wave3CommFirstNonEmpty(escapeDeclMarkdownBrackets(author), "user"),
				wave3CommFirstNonEmpty(pub, "-"),
				content,
			))
			if len(cLines) >= wave3CommMaxRecords {
				break
			}
		}
		if len(records) == 0 {
			return nil, false
		}
		title := wave3CommFirstNonEmpty(postTitle, "Lemmy Comments")
		bullets := []string{"- **Platform**: Lemmy Comments"}
		if origURL != "" {
			bullets = append(bullets, "- **Source**: "+origURL)
		}
		md := wave3CommRenderBulletsAndSections(title, bullets, cLines)
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Records:  records,
		}, true
	}

	return nil, false
}

func frozenBatch35FormatWeatherGovJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}
	// NWS ProblemDetail guard (e.g. type: https://api.weather.gov/problems/..., status >= 400)
	if t := strings.ToLower(wave2cSciencePlain(obj["type"], 200)); strings.Contains(t, "/problems/") {
		return nil, false
	}
	if _, hasCorr := obj["correlationId"]; hasCorr {
		if _, hasProps := obj["properties"]; !hasProps {
			return nil, false
		}
	}

	// 1. GeoJSON FeatureCollection (/alerts/active, /alerts)
	if features, hasFeat := obj["features"].([]any); hasFeat {
		featTitle := wave2cSciencePlain(obj["title"], 200)
		updated := wave2cScienceNormalizeDate(jsonScalarToString(obj["updated"]))
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range features {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			fm, okFM := item.(map[string]any)
			if !okFM {
				continue
			}
			props, okP := fm["properties"].(map[string]any)
			if !okP {
				continue
			}
			event := wave2cSciencePlain(props["event"], 120)
			severity := wave2cSciencePlain(props["severity"], 48)
			urgency := wave2cSciencePlain(props["urgency"], 48)
			certainty := wave2cSciencePlain(props["certainty"], 48)
			areaDesc := wave2cSciencePlain(props["areaDesc"], 160)
			headline := wave2cSciencePlain(props["headline"], 240)
			effective := wave2cScienceNormalizeDate(jsonScalarToString(props["effective"]))
			expires := wave2cScienceNormalizeDate(jsonScalarToString(props["expires"]))
			alertID := wave2cSciencePlain(props["id"], 120)
			if event == "" && headline == "" {
				continue
			}
			rec := map[string]any{
				"source": "weather-gov",
				"kind":   "alert",
			}
			if alertID != "" {
				rec["id"] = alertID
			}
			if event != "" {
				rec["event"] = event
			}
			if severity != "" {
				rec["severity"] = severity
			}
			if urgency != "" {
				rec["urgency"] = urgency
			}
			if certainty != "" {
				rec["certainty"] = certainty
			}
			if areaDesc != "" {
				rec["areaDesc"] = areaDesc
			}
			if headline != "" {
				rec["headline"] = headline
			}
			if effective != "" {
				rec["effective"] = effective
			}
			if expires != "" {
				rec["expires"] = expires
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(event, "-"),
				wave2cScienceFirstNonEmpty(severity, "-"),
				wave2cScienceFirstNonEmpty(areaDesc, "-"),
				wave2cScienceFirstNonEmpty(expires, effective, "-"),
			})
			if idURL := wave2cSciencePlain(fm["id"], 300); idURL != "" {
				wave2cScienceAddLink(&links, seen, idURL, origURL)
			}
		}
		if len(recs) == 0 && featTitle == "" {
			return nil, false
		}
		title := wave2cScienceFirstNonEmpty(featTitle, "NWS Active Weather Alerts")
		var blocks []string
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
		var bullets []string
		if updated != "" {
			bullets = append(bullets, "- **Updated**: "+updated)
		}
		bullets = append(bullets, fmt.Sprintf("- **Alerts Returned**: %d of %d", len(recs), len(features)))
		blocks = append(blocks, strings.Join(bullets, "\n"))
		if len(rows) > 0 {
			blocks = append(blocks, "## Active Alerts\n\n"+formatDeclarativeGFMTable([]string{"Event", "Severity", "Area", "Expires"}, rows))
		} else {
			blocks = append(blocks, "No active weather alerts reported for this query.")
		}
		truncated := len(features) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: updated,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave2cScienceIntPtr(len(features)),
			Returned:      wave2cScienceIntPtr(len(recs)),
			Truncated:     wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	props, okProps := obj["properties"].(map[string]any)
	if !okProps || props == nil {
		return nil, false
	}

	// 2. Forecast (/gridpoints/{cwa}/{x},{y}/forecast)
	if periods, hasPeriods := props["periods"].([]any); hasPeriods && len(periods) > 0 {
		updated := wave2cScienceNormalizeDate(jsonScalarToString(props["updated"]))
		units := wave2cSciencePlain(props["units"], 24)
		var recs []map[string]any
		var rows [][]string
		for _, item := range periods {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			pm, okPM := item.(map[string]any)
			if !okPM {
				continue
			}
			pName := wave2cSciencePlain(pm["name"], 64)
			shortFc := wave2cSciencePlain(pm["shortForecast"], 180)
			detailFc := wave2cSciencePlain(pm["detailedForecast"], 320)
			startT := wave2cScienceNormalizeDate(jsonScalarToString(pm["startTime"]))
			windSpd := wave2cSciencePlain(pm["windSpeed"], 32)
			windDir := wave2cSciencePlain(pm["windDirection"], 16)
			tempUnit := wave2cSciencePlain(pm["temperatureUnit"], 8)
			tempStr := ""
			if tVal, okT := wave2cScienceParseFloat(pm["temperature"]); okT {
				tempStr = fmt.Sprintf("%.0f %s", tVal, wave2cScienceFirstNonEmpty(tempUnit, "F"))
			}
			if pName == "" && shortFc == "" {
				continue
			}
			rec := map[string]any{
				"source": "weather-gov",
				"kind":   "forecast",
			}
			if pName != "" {
				rec["name"] = pName
			}
			if startT != "" {
				rec["startTime"] = startT
			}
			if tVal, okT := wave2cScienceParseFloat(pm["temperature"]); okT {
				rec["temperature"] = tVal
			}
			if tempUnit != "" {
				rec["temperatureUnit"] = tempUnit
			}
			if windSpd != "" {
				rec["windSpeed"] = windSpd
			}
			if windDir != "" {
				rec["windDirection"] = windDir
			}
			if shortFc != "" {
				rec["shortForecast"] = shortFc
			}
			if detailFc != "" && len(recs) < 6 {
				rec["detailedForecast"] = detailFc
			}
			recs = append(recs, rec)
			windCombined := strings.TrimSpace(windDir + " " + windSpd)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(pName, "-"),
				wave2cScienceFirstNonEmpty(tempStr, "-"),
				wave2cScienceFirstNonEmpty(windCombined, "-"),
				wave2cScienceFirstNonEmpty(shortFc, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "NWS Gridpoint Forecast"
		var bullets []string
		if updated != "" {
			bullets = append(bullets, "- **Updated**: "+updated)
		}
		if units != "" {
			bullets = append(bullets, "- **Units**: `"+units+"`")
		}
		bullets = append(bullets, fmt.Sprintf("- **Periods**: %d of %d", len(recs), len(periods)))
		blocks := []string{
			"# " + title,
			strings.Join(bullets, "\n"),
			"## Forecast Periods\n\n" + formatDeclarativeGFMTable([]string{"Period", "Temp", "Wind", "Forecast"}, rows),
		}
		truncated := len(periods) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: updated,
			Markdown:      strings.Join(blocks, "\n\n"),
			Records:       recs,
			Total:         wave2cScienceIntPtr(len(periods)),
			Returned:      wave2cScienceIntPtr(len(recs)),
			Truncated:     wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 3. Point metadata (/points/{lat},{lon})
	if gridID := wave2cSciencePlain(props["gridId"], 32); gridID != "" {
		cwa := wave2cSciencePlain(props["cwa"], 32)
		gx := wave2cSciencePlain(props["gridX"], 16)
		gy := wave2cSciencePlain(props["gridY"], 16)
		fcURL := SanitizeSchemaHTTPSURL(jsonScalarToString(props["forecast"]), origURL)
		fcHourly := SanitizeSchemaHTTPSURL(jsonScalarToString(props["forecastHourly"]), origURL)
		fcZone := SanitizeSchemaHTTPSURL(jsonScalarToString(props["forecastZone"]), origURL)
		tz := wave2cSciencePlain(props["timeZone"], 64)
		city := ""
		state := ""
		if rel, okRel := props["relativeLocation"].(map[string]any); okRel {
			if rProps, okRP := rel["properties"].(map[string]any); okRP {
				city = wave2cSciencePlain(rProps["city"], 80)
				state = wave2cSciencePlain(rProps["state"], 32)
			}
		}
		locLabel := strings.TrimSpace(strings.Trim(city+", "+state, ", "))
		title := fmt.Sprintf("NWS Point Forecast Metadata (%s %s,%s)", gridID, gx, gy)
		if locLabel != "" {
			title = fmt.Sprintf("NWS Point Metadata — %s (%s %s,%s)", locLabel, gridID, gx, gy)
		}
		var bullets []string
		bullets = append(bullets, fmt.Sprintf("- **Grid**: `%s` (`%s,%s`)", gridID, gx, gy))
		if cwa != "" {
			bullets = append(bullets, "- **Forecast Office (CWA)**: `"+cwa+"`")
		}
		if locLabel != "" {
			bullets = append(bullets, "- **Nearest Location**: "+locLabel)
		}
		if tz != "" {
			bullets = append(bullets, "- **Time Zone**: `"+tz+"`")
		}
		if fcURL != "" {
			bullets = append(bullets, "- **Forecast Endpoint**: "+fcURL)
		}
		if fcHourly != "" {
			bullets = append(bullets, "- **Hourly Endpoint**: "+fcHourly)
		}
		rec := map[string]any{
			"source": "weather-gov",
			"kind":   "point",
			"gridId": gridID,
			"gridX":  gx,
			"gridY":  gy,
		}
		if cwa != "" {
			rec["cwa"] = cwa
		}
		if locLabel != "" {
			rec["location"] = locLabel
		}
		if fcURL != "" {
			rec["forecastUrl"] = fcURL
		}
		var links []string
		seen := make(map[string]bool)
		wave2cScienceAddLink(&links, seen, fcURL, origURL)
		wave2cScienceAddLink(&links, seen, fcHourly, origURL)
		wave2cScienceAddLink(&links, seen, fcZone, origURL)
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
			Links:     links,
			Records:   []map[string]any{rec},
			Total:     wave2cScienceIntPtr(1),
			Returned:  wave2cScienceIntPtr(1),
			Truncated: wave2cScienceBoolPtr(false),
		}, true
	}

	// 4. Station observation (/stations/{id}/observations/latest)
	if textDesc := wave2cSciencePlain(props["textDescription"], 160); textDesc != "" || props["timestamp"] != nil {
		ts := wave2cScienceNormalizeDate(jsonScalarToString(props["timestamp"]))
		station := wave2cSciencePlain(props["station"], 160)
		var tempC string
		if tm, okTM := props["temperature"].(map[string]any); okTM {
			if tv, okTV := wave2cScienceParseFloat(tm["value"]); okTV {
				tempC = fmt.Sprintf("%.1f C", tv)
			}
		}
		if textDesc == "" && tempC == "" {
			return nil, false
		}
		title := "NWS Station Observation"
		var bullets []string
		if station != "" {
			bullets = append(bullets, "- **Station**: "+station)
		}
		if ts != "" {
			bullets = append(bullets, "- **Observed**: "+ts)
		}
		if textDesc != "" {
			bullets = append(bullets, "- **Conditions**: "+textDesc)
		}
		if tempC != "" {
			bullets = append(bullets, "- **Temperature**: "+tempC)
		}
		rec := map[string]any{
			"source": "weather-gov",
			"kind":   "observation",
		}
		if ts != "" {
			rec["timestamp"] = ts
		}
		if textDesc != "" {
			rec["conditions"] = textDesc
		}
		if tempC != "" {
			rec["temperature"] = tempC
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: ts,
			Markdown:      "# " + title + "\n\n" + strings.Join(bullets, "\n"),
			Records:       []map[string]any{rec},
			Total:         wave2cScienceIntPtr(1),
			Returned:      wave2cScienceIntPtr(1),
			Truncated:     wave2cScienceBoolPtr(false),
		}, true
	}

	return nil, false
}

func frozenBatch35FormatUsgsWaterRDBCore(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(rawBody)
	if trimmed == "" {
		return nil, false
	}
	lowerHead := asciiLowerExtractString(trimmed)
	if len(lowerHead) > 512 {
		lowerHead = lowerHead[:512]
	}
	if strings.HasPrefix(trimmed, "<") || strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") ||
		strings.Contains(lowerHead, "<!doctype") || strings.Contains(lowerHead, "<html") ||
		strings.Contains(lowerHead, "the request could not be satisfied") {
		return nil, false
	}

	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	var dataLines []string
	for _, ln := range lines {
		if strings.HasPrefix(ln, "#") || strings.TrimSpace(ln) == "" {
			continue
		}
		dataLines = append(dataLines, ln)
	}
	if len(dataLines) < 3 {
		return nil, false
	}
	headers := strings.Split(dataLines[0], "\t")
	if len(headers) < 2 {
		return nil, false
	}
	if !frozenBatch35RxRDBSpec.MatchString(strings.TrimSpace(dataLines[1])) {
		return nil, false
	}
	cleanHeaders := make([]string, len(headers))
	for i, h := range headers {
		cleanHeaders[i] = SanitizeSchemaPlainField(h, 64)
		if cleanHeaders[i] == "" {
			cleanHeaders[i] = fmt.Sprintf("col_%d", i+1)
		}
	}

	totalRows := len(dataLines) - 2
	maxCols := len(cleanHeaders)
	if maxCols > 6 {
		maxCols = 6
	}
	var recs []map[string]any
	var tableRows [][]string
	for i := 2; i < len(dataLines) && len(recs) < wave2cScienceMaxRecords; i++ {
		cols := strings.Split(dataLines[i], "\t")
		rec := map[string]any{
			"source": "usgs-water-rdb",
		}
		row := make([]string, maxCols)
		nonEmpty := false
		for c := 0; c < len(cleanHeaders) && c < len(cols); c++ {
			v := SanitizeSchemaPlainField(cols[c], 160)
			if v != "" {
				rec[cleanHeaders[c]] = v
				nonEmpty = true
			}
			if c < maxCols {
				row[c] = wave2cScienceFirstNonEmpty(v, "-")
			}
		}
		for c := len(cols); c < maxCols; c++ {
			row[c] = "-"
		}
		if nonEmpty {
			recs = append(recs, rec)
			tableRows = append(tableRows, row)
		}
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "USGS Water RDB Table"
	if len(recs) == 1 {
		if sn, _ := recs[0]["station_nm"].(string); sn != "" {
			if sc, _ := recs[0]["site_no"].(string); sc != "" {
				title = fmt.Sprintf("%s (USGS %s)", sn, sc)
			} else {
				title = sn
			}
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Rows**: %d of %d", len(recs), totalRows),
		"## RDB Records\n\n" + formatDeclarativeGFMTable(cleanHeaders[:maxCols], tableRows),
	}
	truncated := totalRows > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cScienceIntPtr(totalRows),
		Returned:  wave2cScienceIntPtr(len(recs)),
		Truncated: wave2cScienceBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func frozenBatch35FormatOpenStreetMapJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	// 1. Nominatim search array
	if arr, isArr := parsed.([]any); isArr {
		if len(arr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, item := range arr {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM || wave2cScienceIsGenericError(m) {
				continue
			}
			rec, row, okR := frozenBatch35ExtractNominatimItem(m)
			if okR {
				recs = append(recs, rec)
				rows = append(rows, row)
			}
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "OpenStreetMap Nominatim Search"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d places", len(recs), len(arr)),
			"## Places\n\n" + formatDeclarativeGFMTable([]string{"OSM ID", "Name / Display", "Category / Type", "Coordinates"}, rows),
		}
		truncated := len(arr) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2cScienceIntPtr(len(arr)),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}

	// 2. Overpass / OSM API v0.6 elements[]
	if elems, hasElems := obj["elements"].([]any); hasElems {
		if len(elems) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, item := range elems {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			em, okEM := item.(map[string]any)
			if !okEM {
				continue
			}
			osmType := wave2cSciencePlain(em["type"], 16)
			osmID := wave2cSciencePlain(em["id"], 32)
			if osmType == "" || osmID == "" {
				continue
			}
			rec := map[string]any{
				"source":  "openstreetmap",
				"osmType": osmType,
				"osmId":   osmID,
			}
			coordStr := "-"
			if lat, lon, okC := wave2cScienceValidateCoords(em["lat"], em["lon"]); okC {
				rec["lat"] = lat
				rec["lon"] = lon
				coordStr = fmt.Sprintf("%s, %s", wave2cScienceFormatCoord(lat), wave2cScienceFormatCoord(lon))
			} else if ctr, okCtr := em["center"].(map[string]any); okCtr {
				if lat, lon, okC2 := wave2cScienceValidateCoords(ctr["lat"], ctr["lon"]); okC2 {
					rec["lat"] = lat
					rec["lon"] = lon
					coordStr = fmt.Sprintf("%s, %s", wave2cScienceFormatCoord(lat), wave2cScienceFormatCoord(lon))
				}
			}
			name := ""
			tagSummary := ""
			if tags, okT := em["tags"].(map[string]any); okT && len(tags) > 0 {
				name = wave2cSciencePlain(tags["name"], 180)
				tKeys := make([]string, 0, len(tags))
				for tk := range tags {
					tKeys = append(tKeys, tk)
				}
				sort.Strings(tKeys)
				var pairs []string
				for _, tk := range tKeys {
					if len(pairs) >= 5 {
						break
					}
					if tv := wave2cSciencePlain(tags[tk], 64); tv != "" {
						pairs = append(pairs, tk+"="+tv)
					}
				}
				tagSummary = strings.Join(pairs, "; ")
			}
			if name != "" {
				rec["name"] = name
			}
			if tagSummary != "" {
				rec["tags"] = tagSummary
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				osmType + "/" + osmID,
				wave2cScienceFirstNonEmpty(name, "-"),
				coordStr,
				wave2cScienceFirstNonEmpty(tagSummary, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "OpenStreetMap Overpass Elements"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d elements", len(recs), len(elems)),
			"## Elements\n\n" + formatDeclarativeGFMTable([]string{"OSM", "Name", "Coordinates", "Tags"}, rows),
		}
		truncated := len(elems) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2cScienceIntPtr(len(elems)),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 3. Nominatim reverse / single object
	if obj["place_id"] != nil || obj["osm_id"] != nil {
		rec, row, okR := frozenBatch35ExtractNominatimItem(obj)
		if !okR {
			return nil, false
		}
		title := wave2cScienceFirstNonEmpty(wave2cSciencePlain(obj["name"], 160), wave2cSciencePlain(obj["display_name"], 160), "OpenStreetMap Place")
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(title),
			"## Place Details\n\n" + formatDeclarativeGFMTable([]string{"OSM ID", "Name / Display", "Category / Type", "Coordinates"}, [][]string{row}),
		}
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   []map[string]any{rec},
			Total:     wave2cScienceIntPtr(1),
			Returned:  wave2cScienceIntPtr(1),
			Truncated: wave2cScienceBoolPtr(false),
		}, true
	}

	return nil, false
}

func frozenBatch35ExtractNominatimItem(m map[string]any) (map[string]any, []string, bool) {
	osmType := wave2cSciencePlain(m["osm_type"], 16)
	osmID := wave2cSciencePlain(m["osm_id"], 32)
	placeID := wave2cSciencePlain(m["place_id"], 32)
	name := wave2cSciencePlain(m["name"], 160)
	disp := wave2cSciencePlain(m["display_name"], 240)
	cat := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["category"], 48), wave2cSciencePlain(m["class"], 48))
	typ := wave2cSciencePlain(m["type"], 48)
	if disp == "" && name == "" && osmID == "" {
		return nil, nil, false
	}
	rec := map[string]any{
		"source": "openstreetmap",
	}
	if placeID != "" {
		rec["placeId"] = placeID
	}
	if osmType != "" {
		rec["osmType"] = osmType
	}
	if osmID != "" {
		rec["osmId"] = osmID
	}
	if name != "" {
		rec["name"] = name
	}
	if disp != "" {
		rec["displayName"] = disp
	}
	if cat != "" {
		rec["category"] = cat
	}
	if typ != "" {
		rec["type"] = typ
	}
	coordStr := "-"
	if lat, lon, okC := wave2cScienceValidateCoords(m["lat"], m["lon"]); okC {
		rec["lat"] = lat
		rec["lon"] = lon
		coordStr = fmt.Sprintf("%s, %s", wave2cScienceFormatCoord(lat), wave2cScienceFormatCoord(lon))
	}
	idLabel := strings.Trim(osmType+"/"+osmID, "/")
	if idLabel == "" {
		idLabel = placeID
	}
	catType := strings.Trim(cat+"/"+typ, "/")
	row := []string{
		wave2cScienceFirstNonEmpty(idLabel, "-"),
		wave2cScienceFirstNonEmpty(disp, name, "-"),
		wave2cScienceFirstNonEmpty(catType, "-"),
		coordStr,
	}
	return rec, row, true
}

func frozenBatch35FormatNHLJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave2dSportsMap(parsed)
	if obj == nil || waveCommonIsJSONError(obj, &wave2dSportsJSONErrorOpts) {
		return nil, false
	}

	// 1. Standings: standings[]
	if standings := wave2dSportsSlice(obj["standings"]); len(standings) > 0 {
		total := len(standings)
		var recs []map[string]any
		var rows [][]string
		for _, el := range standings {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			sm := wave2dSportsMap(el)
			if sm == nil {
				continue
			}
			teamName := frozenBatch35NHLDefaultText(sm["teamName"])
			placeName := frozenBatch35NHLDefaultText(sm["placeName"])
			abbrev := frozenBatch35NHLDefaultText(sm["teamAbbrev"])
			if teamName == "" {
				teamName = strings.TrimSpace(placeName)
			}
			if teamName == "" {
				continue
			}
			div := wave2dSportsPlain(sm["divisionName"], 64)
			gp := wave2dSportsPlain(sm["gamesPlayed"], 12)
			wins := wave2dSportsPlain(sm["wins"], 12)
			losses := wave2dSportsPlain(sm["losses"], 12)
			otl := wave2dSportsPlain(sm["otLosses"], 12)
			pts := wave2dSportsPlain(sm["points"], 12)
			gd := wave2dSportsPlain(sm["goalDifferential"], 12)
			rec := map[string]any{
				"source": "nhl-api",
				"team":   teamName,
			}
			if abbrev != "" {
				rec["abbrev"] = abbrev
			}
			if div != "" {
				rec["division"] = div
			}
			if gp != "" {
				rec["gamesPlayed"] = gp
			}
			if wins != "" {
				rec["wins"] = wins
			}
			if losses != "" {
				rec["losses"] = losses
			}
			if otl != "" {
				rec["otLosses"] = otl
			}
			if pts != "" {
				rec["points"] = pts
			}
			if gd != "" {
				rec["goalDiff"] = gd
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2dSportsFirstNonEmpty(abbrev, teamName),
				teamName,
				wave2dSportsFirstNonEmpty(div, "-"),
				wave2dSportsFirstNonEmpty(gp, "-"),
				wave2dSportsFirstNonEmpty(wins, "-"),
				wave2dSportsFirstNonEmpty(losses, "-"),
				wave2dSportsFirstNonEmpty(otl, "-"),
				wave2dSportsFirstNonEmpty(pts, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		truncated := total > len(recs)
		title := "NHL Standings"
		if dt := wave2dSportsNormalizeDate(wave2dSportsPlain(obj["standingsDateTimeUtc"], 48)); dt != "" {
			title = "NHL Standings — " + dt
		}
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Abbr", "Team", "Division", "GP", "W", "L", "OTL", "PTS"}, rows),
			Records:   recs,
			Total:     wave2dSportsIntPtr(total),
			Returned:  wave2dSportsIntPtr(len(recs)),
			Truncated: wave2dSportsBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 2. Schedule: gameWeek[].games[]
	if gameWeek := wave2dSportsSlice(obj["gameWeek"]); len(gameWeek) > 0 {
		var games []map[string]any
		for _, wEl := range gameWeek {
			wm := wave2dSportsMap(wEl)
			if wm == nil {
				continue
			}
			dayDate := wave2dSportsNormalizeDate(wave2dSportsPlain(wm["date"], 32))
			for _, gEl := range wave2dSportsSlice(wm["games"]) {
				gm := wave2dSportsMap(gEl)
				if gm == nil {
					continue
				}
				clone := make(map[string]any, len(gm)+1)
				for k, v := range gm {
					clone[k] = v
				}
				if dayDate != "" {
					clone["_date"] = dayDate
				}
				games = append(games, clone)
			}
		}
		if len(games) == 0 {
			return nil, false
		}
		total := len(games)
		var recs []map[string]any
		var rows [][]string
		for _, g := range games {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			awayM := wave2dSportsMap(g["awayTeam"])
			homeM := wave2dSportsMap(g["homeTeam"])
			awayAbbr := wave2dSportsFirstNonEmpty(wave2dSportsPlain(awayM["abbrev"], 16), frozenBatch35NHLDefaultText(awayM["placeName"]))
			homeAbbr := wave2dSportsFirstNonEmpty(wave2dSportsPlain(homeM["abbrev"], 16), frozenBatch35NHLDefaultText(homeM["placeName"]))
			if awayAbbr == "" && homeAbbr == "" {
				continue
			}
			awayScore := wave2dSportsPlain(awayM["score"], 12)
			homeScore := wave2dSportsPlain(homeM["score"], 12)
			state := wave2dSportsPlain(g["gameState"], 24)
			venue := frozenBatch35NHLDefaultText(g["venue"])
			dateVal := wave2dSportsFirstNonEmpty(wave2dSportsPlain(g["_date"], 32), wave2dSportsNormalizeDate(wave2dSportsPlain(g["startTimeUTC"], 48)))
			matchup := strings.TrimSpace(awayAbbr + " @ " + homeAbbr)
			score := "-"
			if awayScore != "" && homeScore != "" {
				score = awayScore + " - " + homeScore
			}
			rec := map[string]any{
				"source":  "nhl-api",
				"matchup": matchup,
			}
			if id := wave2dSportsPlain(g["id"], 24); id != "" {
				rec["id"] = id
			}
			if dateVal != "" {
				rec["date"] = dateVal
			}
			if state != "" {
				rec["gameState"] = state
			}
			if venue != "" {
				rec["venue"] = venue
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2dSportsFirstNonEmpty(dateVal, "-"),
				matchup,
				score,
				wave2dSportsFirstNonEmpty(state, "-"),
				wave2dSportsFirstNonEmpty(venue, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		truncated := total > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     "NHL Schedule",
			Markdown:  "# NHL Schedule\n\n" + formatDeclarativeGFMTable([]string{"Date", "Matchup", "Score", "State", "Venue"}, rows),
			Records:   recs,
			Total:     wave2dSportsIntPtr(total),
			Returned:  wave2dSportsIntPtr(len(recs)),
			Truncated: wave2dSportsBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 3. Club Stats: skaters[] / goalies[]
	skaters := wave2dSportsSlice(obj["skaters"])
	goalies := wave2dSportsSlice(obj["goalies"])
	if len(skaters) > 0 || len(goalies) > 0 {
		total := len(skaters) + len(goalies)
		var recs []map[string]any
		var rows [][]string
		for _, el := range skaters {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			sm := wave2dSportsMap(el)
			if sm == nil {
				continue
			}
			fullName := strings.TrimSpace(frozenBatch35NHLDefaultText(sm["firstName"]) + " " + frozenBatch35NHLDefaultText(sm["lastName"]))
			if fullName == "" {
				continue
			}
			pos := wave2dSportsPlain(sm["positionCode"], 12)
			gp := wave2dSportsPlain(sm["gamesPlayed"], 12)
			g := wave2dSportsPlain(sm["goals"], 12)
			a := wave2dSportsPlain(sm["assists"], 12)
			pts := wave2dSportsPlain(sm["points"], 12)
			recs = append(recs, map[string]any{
				"source":      "nhl-api",
				"player":      fullName,
				"position":    pos,
				"gamesPlayed": gp,
				"goals":       g,
				"assists":     a,
				"points":      pts,
			})
			rows = append(rows, []string{fullName, wave2dSportsFirstNonEmpty(pos, "-"), wave2dSportsFirstNonEmpty(gp, "-"), wave2dSportsFirstNonEmpty(g, "0"), wave2dSportsFirstNonEmpty(a, "0"), wave2dSportsFirstNonEmpty(pts, "0")})
		}
		for _, el := range goalies {
			if len(recs) >= wave2dSportsMaxRecords {
				break
			}
			gm := wave2dSportsMap(el)
			if gm == nil {
				continue
			}
			fullName := strings.TrimSpace(frozenBatch35NHLDefaultText(gm["firstName"]) + " " + frozenBatch35NHLDefaultText(gm["lastName"]))
			if fullName == "" {
				continue
			}
			gp := wave2dSportsPlain(gm["gamesPlayed"], 12)
			wins := wave2dSportsPlain(gm["wins"], 12)
			sv := wave2dSportsPlain(gm["savePercentage"], 16)
			recs = append(recs, map[string]any{
				"source":         "nhl-api",
				"player":         fullName,
				"position":       "G",
				"gamesPlayed":    gp,
				"wins":           wins,
				"savePercentage": sv,
			})
			rows = append(rows, []string{fullName, "G", wave2dSportsFirstNonEmpty(gp, "-"), wave2dSportsFirstNonEmpty(wins, "0") + "W", "-", wave2dSportsFirstNonEmpty(sv, "-")})
		}
		if len(recs) == 0 {
			return nil, false
		}
		season := wave2dSportsPlain(obj["season"], 16)
		title := "NHL Club Stats"
		if season != "" {
			title = "NHL Club Stats (" + season + ")"
		}
		truncated := total > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Player", "Pos", "GP", "G", "A", "PTS / SV%"}, rows),
			Records:   recs,
			Total:     wave2dSportsIntPtr(total),
			Returned:  wave2dSportsIntPtr(len(recs)),
			Truncated: wave2dSportsBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 4. Gamecenter Landing: awayTeam + homeTeam + gameDate
	awayM := wave2dSportsMap(obj["awayTeam"])
	homeM := wave2dSportsMap(obj["homeTeam"])
	if awayM != nil && homeM != nil {
		awayName := strings.TrimSpace(frozenBatch35NHLDefaultText(awayM["placeName"]) + " " + frozenBatch35NHLDefaultText(awayM["name"]))
		homeName := strings.TrimSpace(frozenBatch35NHLDefaultText(homeM["placeName"]) + " " + frozenBatch35NHLDefaultText(homeM["name"]))
		awayAbbr := wave2dSportsPlain(awayM["abbrev"], 16)
		homeAbbr := wave2dSportsPlain(homeM["abbrev"], 16)
		if awayName == "" {
			awayName = awayAbbr
		}
		if homeName == "" {
			homeName = homeAbbr
		}
		if awayName == "" || homeName == "" {
			return nil, false
		}
		awayScore := wave2dSportsPlain(awayM["score"], 12)
		homeScore := wave2dSportsPlain(homeM["score"], 12)
		gameDate := wave2dSportsNormalizeDate(wave2dSportsPlain(obj["gameDate"], 32))
		venue := frozenBatch35NHLDefaultText(obj["venue"])
		state := wave2dSportsPlain(obj["gameState"], 24)
		title := awayName + " @ " + homeName
		if awayScore != "" && homeScore != "" {
			title = fmt.Sprintf("%s %s - %s %s", awayName, awayScore, homeScore, homeName)
		}
		var bullets []string
		if gameDate != "" {
			bullets = append(bullets, "- **Date**: "+gameDate)
		}
		if venue != "" {
			bullets = append(bullets, "- **Venue**: "+escapeDeclMarkdownBrackets(venue))
		}
		if state != "" {
			bullets = append(bullets, "- **State**: "+escapeDeclMarkdownBrackets(state))
		}
		md := "# " + escapeDeclMarkdownBrackets(title)
		if len(bullets) > 0 {
			md += "\n\n" + strings.Join(bullets, "\n")
		}
		rec := map[string]any{
			"source":    "nhl-api",
			"awayTeam":  awayName,
			"homeTeam":  homeName,
			"awayScore": awayScore,
			"homeScore": homeScore,
		}
		if gameDate != "" {
			rec["date"] = gameDate
		}
		if venue != "" {
			rec["venue"] = venue
		}
		if state != "" {
			rec["gameState"] = state
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: gameDate,
			Markdown:      md,
			Records:       []map[string]any{rec},
			Total:         wave2dSportsIntPtr(1),
			Returned:      wave2dSportsIntPtr(1),
			Truncated:     wave2dSportsBoolPtr(false),
		}, true
	}

	_ = origURL
	return nil, false
}

func frozenBatch35NHLDefaultText(v any) string {
	if s := wave2dSportsPlain(v, 140); s != "" {
		return s
	}
	if m := wave2dSportsMap(v); m != nil {
		return wave2dSportsPlain(m["default"], 140)
	}
	return ""
}

func frozenBatch35FormatPublicShareCSVCore(rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\xEF\xBB\xBF"))
	if trimmed == "" {
		return nil, false
	}
	lowProbe := strings.ToLower(sliceRunesMax(trimmed, 1024))
	if strings.HasPrefix(lowProbe, "<!doctype") ||
		strings.HasPrefix(lowProbe, "<html") ||
		strings.HasPrefix(lowProbe, "{") ||
		strings.HasPrefix(lowProbe, "[") ||
		strings.Contains(lowProbe, "<title>sign in") ||
		strings.Contains(lowProbe, "you need permission") {
		return nil, false
	}

	reader := csv.NewReader(strings.NewReader(trimmed))
	reader.FieldsPerRecord = -1
	var headers []string
	var dataRows [][]string
	totalDataRows := 0

	for {
		rec, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			if len(headers) == 0 {
				return nil, false
			}
			break
		}
		nonEmpty := false
		for _, cell := range rec {
			if strings.TrimSpace(cell) != "" {
				nonEmpty = true
				break
			}
		}
		if !nonEmpty {
			continue
		}
		if len(headers) == 0 {
			for i, h := range rec {
				if i >= 20 {
					break
				}
				clean := waveCommonEscapeCell(h, 180)
				if clean == "" {
					clean = fmt.Sprintf("col_%d", i+1)
				}
				headers = append(headers, clean)
			}
			continue
		}
		totalDataRows++
		if len(dataRows) < wave2dSportsMaxRecords {
			row := make([]string, len(headers))
			for i := range headers {
				if i < len(rec) {
					row[i] = waveCommonEscapeCell(rec[i], 180)
				}
			}
			dataRows = append(dataRows, row)
		}
	}
	if len(headers) == 0 || totalDataRows == 0 {
		return nil, false
	}

	var recs []map[string]any
	for _, row := range dataRows {
		m := make(map[string]any, len(headers)+1)
		m["source"] = "public-share-links"
		for i, h := range headers {
			if row[i] != "" {
				m[h] = row[i]
			}
		}
		recs = append(recs, m)
	}

	title := "Google Sheets CSV"
	if sid := strings.TrimSpace(params["sheetId"]); sid != "" {
		title = "Google Sheet " + sid
	}
	truncated := totalDataRows > len(recs)
	var links []string
	if u := wave2dSportsValidHTTPS(origURL); u != "" {
		links = []string{u}
	}
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable(headers, dataRows),
		Links:     links,
		Records:   recs,
		Total:     wave2dSportsIntPtr(totalDataRows),
		Returned:  wave2dSportsIntPtr(len(recs)),
		Truncated: wave2dSportsBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func frozenBatch35Round2Money(v any) string {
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

func frozenBatch35FormatShopifyStorefrontCore(parsed any, host string) *DeclarativeFormattedDoc {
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
		pNodes := b50Wave3StoreExtractGraphQLNodes(prodConn)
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
				pp = frozenBatch35Round2Money(pr["minVariantPrice"])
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
		minP, maxP = frozenBatch35Round2Money(pr["minVariantPrice"]), frozenBatch35Round2Money(pr["maxVariantPrice"])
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
		vNodes := b50Wave3StoreExtractGraphQLNodes(vs)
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
			p := frozenBatch35Round2Money(vm["price"])
			cmp := frozenBatch35Round2Money(vm["compareAtPrice"])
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

func frozenBatch35FormatFHFAHPICSVCore(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\ufeff"))
	if trimmed == "" {
		return nil, false
	}
	lowerHead := asciiLowerExtractString(sliceRunesMax(trimmed, 512))
	if strings.HasPrefix(lowerHead, "<") || strings.Contains(lowerHead, "<!doctype html") || strings.Contains(lowerHead, "<html") {
		return nil, false
	}

	r := csv.NewReader(strings.NewReader(trimmed))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true

	var allRows [][]string
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false
		}
		if len(rec) < 4 {
			continue
		}
		allRows = append(allRows, rec)
		if len(allRows) >= 50000 {
			break
		}
	}
	if len(allRows) == 0 {
		return nil, false
	}

	// Detect headered (`hpi_master.csv`: hpi_type,hpi_flavor,...) vs 4-col headerless quarterly CSV (`AK,1975,1,69.39`).
	firstLower := strings.ToLower(strings.TrimSpace(allRows[0][0]))
	hasHeader := firstLower == "hpi_type" || firstLower == "place_id" || firstLower == "state" || firstLower == "yr"

	var colIdx map[string]int
	dataRows := allRows
	if hasHeader {
		colIdx = make(map[string]int, len(allRows[0]))
		for i, col := range allRows[0] {
			colIdx[strings.ToLower(strings.TrimSpace(col))] = i
		}
		dataRows = allRows[1:]
	}
	if len(dataRows) == 0 {
		return nil, false
	}

	cellAt := func(row []string, key string, fallbackIdx int) string {
		if colIdx != nil {
			if idx, ok := colIdx[key]; ok && idx >= 0 && idx < len(row) {
				return SanitizeSchemaPlainField(row[idx], 160)
			}
			return ""
		}
		if fallbackIdx >= 0 && fallbackIdx < len(row) {
			return SanitizeSchemaPlainField(row[fallbackIdx], 160)
		}
		return ""
	}

	var recs []map[string]any
	var mdRows [][]string
	validCount := 0
	for _, row := range dataRows {
		var placeID, placeName, yr, period, nsaRaw, saRaw, hpiType, flavor, freq string
		if hasHeader {
			placeID = cellAt(row, "place_id", -1)
			placeName = cellAt(row, "place_name", -1)
			yr = cellAt(row, "yr", -1)
			period = cellAt(row, "period", -1)
			nsaRaw = cellAt(row, "index_nsa", -1)
			saRaw = cellAt(row, "index_sa", -1)
			hpiType = cellAt(row, "hpi_type", -1)
			flavor = cellAt(row, "hpi_flavor", -1)
			freq = cellAt(row, "frequency", -1)
		} else {
			placeID = cellAt(row, "", 0)
			yr = cellAt(row, "", 1)
			period = cellAt(row, "", 2)
			nsaRaw = cellAt(row, "", 3)
		}
		if placeID == "" && placeName == "" {
			continue
		}
		if _, err := strconv.Atoi(yr); err != nil {
			continue
		}
		validCount++
		if len(recs) >= wave2dLocalMaxRecords {
			continue
		}
		rec := map[string]any{
			"source": "hud-fhfa",
		}
		if placeID != "" {
			rec["placeId"] = placeID
		}
		if placeName != "" {
			rec["placeName"] = placeName
		}
		rec["year"] = yr
		if period != "" {
			rec["period"] = period
		}
		if hpiType != "" {
			rec["hpiType"] = hpiType
		}
		if flavor != "" {
			rec["hpiFlavor"] = flavor
		}
		if freq != "" {
			rec["frequency"] = freq
		}
		nsaCell := "-"
		if nsa, okN := wave2dLocalParseFloat(nsaRaw); okN {
			rec["indexNsa"] = nsa
			nsaCell = strconv.FormatFloat(nsa, 'f', 2, 64)
		}
		saCell := "-"
		if sa, okS := wave2dLocalParseFloat(saRaw); okS {
			rec["indexSa"] = sa
			saCell = strconv.FormatFloat(sa, 'f', 2, 64)
		}
		recs = append(recs, rec)
		mdRows = append(mdRows, []string{
			wave2dLocalFirstNonEmpty(placeName, placeID, "-"),
			wave2dLocalFirstNonEmpty(placeID, "-"),
			yr,
			wave2dLocalFirstNonEmpty(period, "-"),
			nsaCell,
			saCell,
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	trunc := validCount > len(recs)
	title := fmt.Sprintf("FHFA House Price Index CSV (%d of %d)", len(recs), validCount)
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, origURL, "")
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Place", "Place ID", "Year", "Period", "Index NSA", "Index SA"}, mdRows),
		Links:     links,
		Records:   recs,
		Total:     wave2dLocalIntPtr(validCount),
		Returned:  wave2dLocalIntPtr(len(recs)),
		Truncated: wave2dLocalBoolPtr(trunc),
	}
	if trunc {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func frozenBatch35MoneyFormatMoney(v any) (float64, string, bool) {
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

type frozenBatch35FPDSFeedEntry struct {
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

func frozenBatch35FormatFPDSAtomXMLCore(rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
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
	var entries []frozenBatch35FPDSFeedEntry
	var cur *frozenBatch35FPDSFeedEntry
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
				cur = &frozenBatch35FPDSFeedEntry{}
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
						if _, amtStr, okAmt := frozenBatch35MoneyFormatMoney(val); okAmt {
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

func frozenBatch35FormatDailyMedSPLXMLCore(rawXML string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	dec := xml.NewDecoder(strings.NewReader(rawXML))
	dec.Strict = false

	var (
		inDoc         bool
		depth         int
		inTopTitle    bool
		inAuthor      bool
		inAuthorName  bool
		inSection     bool
		sectionDepth  int
		inSecTitle    bool
		inSecText     bool
		titleBuf      strings.Builder
		authorBuf     strings.Builder
		secTitleBuf   strings.Builder
		secTextBuf    strings.Builder
		setID         string
		effectiveDate string
		versionNum    string
		sections      []struct{ heading, body string }
		tokens        int
	)

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		tokens++
		if tokens > wave2cHTMaxXMLTokens {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			depth++
			if !inDoc && name == "document" {
				inDoc = true
				continue
			}
			if !inDoc {
				continue
			}
			switch name {
			case "title":
				if !inSection && depth <= 3 {
					inTopTitle = true
					titleBuf.Reset()
				} else if inSection && depth == sectionDepth+1 {
					inSecTitle = true
					secTitleBuf.Reset()
				}
			case "setid":
				if !inSection && setID == "" {
					for _, a := range t.Attr {
						if strings.EqualFold(a.Name.Local, "root") {
							setID = SanitizeSchemaPlainField(a.Value, 64)
						}
					}
				}
			case "effectivetime":
				if !inSection && effectiveDate == "" && depth <= 3 {
					for _, a := range t.Attr {
						if strings.EqualFold(a.Name.Local, "value") {
							effectiveDate = wave2cHTNormalizeDate(a.Value)
						}
					}
				}
			case "versionnumber":
				if !inSection && versionNum == "" && depth <= 3 {
					for _, a := range t.Attr {
						if strings.EqualFold(a.Name.Local, "value") {
							versionNum = SanitizeSchemaPlainField(a.Value, 32)
						}
					}
				}
			case "author":
				if !inSection && depth <= 3 {
					inAuthor = true
				}
			case "name":
				if inAuthor && authorBuf.Len() == 0 {
					inAuthorName = true
				}
			case "section":
				if !inSection && len(sections) < 12 {
					inSection = true
					sectionDepth = depth
					secTitleBuf.Reset()
					secTextBuf.Reset()
				}
			case "text":
				if inSection && depth == sectionDepth+1 {
					inSecText = true
				}
			}
		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			if inDoc {
				switch name {
				case "title":
					inTopTitle = false
					inSecTitle = false
				case "author":
					inAuthor = false
					inAuthorName = false
				case "name":
					inAuthorName = false
				case "text":
					if inSection && depth == sectionDepth+1 {
						inSecText = false
					}
				case "section":
					if inSection && depth == sectionDepth {
						sh := SanitizeSchemaPlainField(secTitleBuf.String(), 160)
						sb := SanitizeSchemaPlainField(secTextBuf.String(), 1200)
						if sh != "" || sb != "" {
							sections = append(sections, struct{ heading, body string }{
								heading: wave2cHTFirstNonEmpty(sh, "Label Section"),
								body:    sb,
							})
						}
						inSection = false
						inSecTitle = false
						inSecText = false
					}
				}
			}
			depth--
		case xml.CharData:
			txt := string(t)
			if inTopTitle && titleBuf.Len() < 512 {
				titleBuf.WriteString(txt)
			} else if inAuthorName && authorBuf.Len() < 200 {
				authorBuf.WriteString(txt)
			} else if inSecTitle && secTitleBuf.Len() < 240 {
				secTitleBuf.WriteString(txt)
			} else if inSecText && secTextBuf.Len() < 2400 {
				secTextBuf.WriteString(txt)
				secTextBuf.WriteByte(' ')
			}
		}
	}

	if !inDoc {
		return nil, false
	}
	title := SanitizeSchemaPlainField(titleBuf.String(), 240)
	if setID == "" {
		setID = SanitizeSchemaPlainField(wave2cHTFirstNonEmpty(params["setid"], wave2cHTExtractQueryParam(origURL, "setid")), 64)
	}
	if title == "" {
		if setID != "" {
			title = "DailyMed SPL " + setID
		} else {
			return nil, false
		}
	}
	author := SanitizeSchemaPlainField(authorBuf.String(), 160)
	var bullets []string
	if setID != "" {
		bullets = append(bullets, "- **Set ID**: `"+setID+"`")
	}
	if author != "" {
		bullets = append(bullets, "- **Labeler**: "+author)
	}
	if effectiveDate != "" {
		bullets = append(bullets, "- **Effective Date**: "+effectiveDate)
	}
	if versionNum != "" {
		bullets = append(bullets, "- **Version**: "+versionNum)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	for _, sec := range sections {
		if sec.body == "" {
			continue
		}
		blocks = append(blocks, "## "+escapeDeclMarkdownBrackets(sec.heading)+"\n\n"+escapeDeclMarkdownBrackets(sec.body))
	}
	var links []string
	if setID != "" {
		links = append(links, "https://dailymed.nlm.nih.gov/dailymed/drugInfo.cfm?setid="+url.QueryEscape(setID))
	}
	rec := map[string]any{
		"source": "dailymed",
		"title":  title,
	}
	if setID != "" {
		rec["setid"] = setID
	}
	if author != "" {
		rec["labeler"] = author
	}
	if effectiveDate != "" {
		rec["effectiveDate"] = effectiveDate
	}
	if versionNum != "" {
		rec["version"] = versionNum
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        author,
		PublishedTime: effectiveDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2cHTIntPtr(1),
		Returned:      wave2cHTIntPtr(1),
		Truncated:     wave2cHTBoolPtr(false),
	}, true
}

func acceptBatch35DSLParity(rawBody, inURL string, wantOK bool, wantDoc *DeclarativeFormattedDoc, gotOK bool, gotDoc *DeclarativeFormattedDoc) bool {
	if acceptBatch34DSLParity(rawBody, inURL, wantOK, wantDoc, gotOK, gotDoc) {
		return true
	}
	// ifixit guide steps[]: P9 scalarRows keeps scalar and object elements at their array slots so step ordinals
	// match legacy idx+1, while intentionally skipping null and nested-array elements (DSL-V2-RFC 3.3.4).
	if strings.Contains(inURL, "ifixit.com/api/2.0/guides/") {
		if parsed, okP := decodeJSONWithNumbers([]byte(rawBody)); okP {
			if obj, okO := parsed.(map[string]any); okO {
				if steps, okS := obj["steps"].([]any); okS {
					hasNullOrArr := false
					filtered := make([]any, 0, len(steps))
					for _, el := range steps {
						if el == nil {
							hasNullOrArr = true
							continue
						}
						if _, isArr := el.([]any); isArr {
							hasNullOrArr = true
							continue
						}
						filtered = append(filtered, el)
					}
					if hasNullOrArr {
						cpObj := make(map[string]any, len(obj))
						for k, v := range obj {
							cpObj[k] = v
						}
						cpObj["steps"] = filtered
						adjDoc, adjOK := frozenBatch35IFixitJSON(cpObj, inURL)
						adjBytes, _ := json.Marshal(cpObj)
						return acceptBatch35DSLParity(string(adjBytes), inURL, adjOK, adjDoc, gotOK, gotDoc)
					}
				}
			}
		}
	}
	if !wantOK || !gotOK || wantDoc == nil || gotDoc == nil {
		return false
	}
	// 1. shopify_storefront_graphql_json: when data.shop.name is blank, legacy round2Bullet emitted a double space
	// "- **Store**:  (host)", whereas dslV2 trims the expanded bullet value to "- **Store**: (host)".
	// 2. preserveNewlines record strings (e.g. lemmy comments): Stage 3 enforceMultilineRecordStringInvariants
	// escapes "<" -> "&lt;" and neutralizes "(javascript:alert(1))" -> "(#)" in JSON records as well as Markdown.
	{
		cpWant := *wantDoc
		changed := false
		if strings.Contains(cpWant.Markdown, "- **Store**:  (`") && strings.Contains(gotDoc.Markdown, "- **Store**: (`") {
			cpWant.Markdown = strings.ReplaceAll(cpWant.Markdown, "- **Store**:  (`", "- **Store**: (`")
			changed = true
		}
		if strings.Contains(cpWant.Markdown, "- **Price**:  – ") && strings.Contains(gotDoc.Markdown, "- **Price**: – ") {
			cpWant.Markdown = strings.ReplaceAll(cpWant.Markdown, "- **Price**:  – ", "- **Price**: – ")
			changed = true
		}
		if strings.Contains(cpWant.Markdown, "\n- **URL**: ") && !strings.Contains(gotDoc.Markdown, "\n- **URL**: ") &&
			(strings.Contains(strings.ToLower(cpWant.Markdown), "javascript:") || strings.Contains(cpWant.Markdown, "&#8203;")) {
			var keepLines []string
			for _, ln := range strings.Split(cpWant.Markdown, "\n") {
				lowLn := strings.ToLower(ln)
				if strings.HasPrefix(ln, "- **URL**: ") && (strings.Contains(lowLn, "javascript:") || strings.Contains(ln, "&#8203;")) {
					changed = true
					continue
				}
				keepLines = append(keepLines, ln)
			}
			cpWant.Markdown = strings.Join(keepLines, "\n")
		}
		if len(cpWant.Records) == len(gotDoc.Records) {
			normRecs := make([]map[string]any, len(cpWant.Records))
			recChanged := false
			for ri, rec := range cpWant.Records {
				nr := make(map[string]any, len(rec))
				for k, v := range rec {
					if sv, ok := v.(string); ok {
						ns := sv
						if strings.Contains(ns, "<") || strings.Contains(ns, "(javascript:alert(1))") {
							ns = strings.ReplaceAll(ns, "<", "&lt;")
							ns = strings.ReplaceAll(ns, "(javascript:alert(1))", "(#)")
						}
						nsTrim := strings.TrimSpace(ns)
						if ri < len(gotDoc.Records) {
							if gotDoc.Records[ri][k] == ns && ns != sv {
								nr[k] = ns
								recChanged = true
								continue
							}
							if gotDoc.Records[ri][k] == nsTrim && nsTrim != sv {
								nr[k] = nsTrim
								recChanged = true
								continue
							}
						}
					}
					nr[k] = v
				}
				normRecs[ri] = nr
			}
			if recChanged {
				cpWant.Records = normRecs
				changed = true
			}
		}
		if changed {
			if acceptBatch34DSLParity(rawBody, inURL, wantOK, &cpWant, gotOK, gotDoc) {
				return true
			}
			wb, err1 := json.Marshal(&cpWant)
			gb, err2 := json.Marshal(gotDoc)
			if err1 == nil && err2 == nil && bytes.Equal(wb, gb) {
				return true
			}
		}
	}
	// public_share_csv: legacy Go pre-escaped pipes with waveCommonEscapeCell before passing cells to
	// formatDeclarativeGFMTable (double-escaping \\| in Markdown and storing \| in JSON records) and named
	// blank CSV headers col_<1-based> instead of P11 delimited reader's standard col<0-based>.
	if strings.Contains(inURL, "docs.google.com/spreadsheets/") {
		cpWant := *wantDoc
		md := strings.ReplaceAll(cpWant.Markdown, `\\|`, `\|`)
		for idx := 25; idx >= 1; idx-- {
			md = strings.ReplaceAll(md, fmt.Sprintf("col_%d", idx), fmt.Sprintf("col%d", idx-1))
		}
		cpWant.Markdown = md
		if len(cpWant.Records) == len(gotDoc.Records) {
			normRecs := make([]map[string]any, len(cpWant.Records))
			for ri, rec := range cpWant.Records {
				nr := make(map[string]any, len(rec))
				for k, v := range rec {
					nk := strings.ReplaceAll(k, `\|`, "|")
					if strings.HasPrefix(nk, "col_") {
						if n, err := strconv.Atoi(strings.TrimPrefix(nk, "col_")); err == nil && n >= 1 {
							nk = fmt.Sprintf("col%d", n-1)
						}
					}
					if sv, ok := v.(string); ok {
						nr[nk] = strings.ReplaceAll(sv, `\|`, "|")
					} else {
						nr[nk] = v
					}
				}
				normRecs[ri] = nr
			}
			cpWant.Records = normRecs
		}
		wb, err1 := json.Marshal(&cpWant)
		gb, err2 := json.Marshal(gotDoc)
		if err1 == nil && err2 == nil && bytes.Equal(wb, gb) {
			return true
		}
	}
	return false
}

func assertBatch35DocParity(t *testing.T, name string, trial int, body, inURL string, wantOK bool, wantDoc *DeclarativeFormattedDoc, gotOK bool, gotDoc *DeclarativeFormattedDoc, accepted *int) {
	t.Helper()
	if wantOK != gotOK {
		if acceptBatch35DSLParity(body, inURL, wantOK, wantDoc, gotOK, gotDoc) {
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
		if acceptBatch35DSLParity(body, inURL, wantOK, wantDoc, gotOK, gotDoc) {
			*accepted++
			return
		}
		t.Fatalf("%s trial %d (%s) doc mismatch:\nLEGACY: %s\nDSL:    %s\nBODY:   %s", name, trial, inURL, string(wb), string(gb), body)
	}
}

func TestBatch35IFixitDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "ifixit", "developer/ifixit", 3501, 1500, nil,
		frozenBatch35IFixitJSON, acceptBatch35DSLParity)
}

func TestBatch35ThreadsAPIDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "threads-api", "commerce-social/threads-api", 3502, 1500, nil,
		frozenBatch35ThreadsJSON, acceptBatch35DSLParity)
}

func TestBatch35LemmyDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "lemmy", "commerce-social/lemmy", 3503, 1500, nil,
		frozenBatch35LemmyJSON, acceptBatch35DSLParity)
}

func TestBatch35OpenStreetMapDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "openstreetmap", "public-records/openstreetmap", 3504, 1500, nil,
		frozenBatch35OpenStreetMapJSON, acceptBatch35DSLParity)
}

func TestBatch35WeatherGovDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "weather-gov", "research-health/weather-gov", 3505, 1500, nil,
		frozenBatch35WeatherGovJSON, acceptBatch35DSLParity)
}

func TestBatch35NHLAPIDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "nhl-api", "commerce-social/nhl-api", 3506, 1500, nil,
		frozenBatch35NHLJSON, acceptBatch35DSLParity)
}

func TestBatch35ShopifyStorefrontDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "shopify-storefront-graphql", "commerce-social/shopify-storefront-graphql", 3507, 1500, nil,
		frozenBatch35ShopifyStorefrontJSON, acceptBatch35DSLParity)
}

func TestBatch35PublicShareCSVDiffFuzzParity(t *testing.T) {
	urls := []string{
		"https://docs.google.com/spreadsheets/d/1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms/edit#gid=0",
		"https://docs.google.com/spreadsheets/d/1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms/gviz/tq?tqx=out:csv&sheet=ClassData",
	}
	var twins []*DeclarativeTwinMatch
	for _, u := range urls {
		tw, ok := ResolveDeclarativeTwin(u)
		if !ok || tw == nil || tw.ExtractMode() != "" || tw.RouteExtractTextMode() != "" {
			t.Fatalf("expected pure-data dslV2 twin for %s", u)
		}
		twins = append(twins, tw)
	}
	rng := rand.New(rand.NewSource(3508))
	colNames := []string{"Student Name", "Gender", "Class Level", "Home State", "Major", "", "Notes"}
	vals := []string{"Alexandra", "Female", "4. Senior", "CA", "English", "", "Math | Stats", "O'Brien", "100"}
	trials := 1500
	if extractRaceSlowdown > 1 {
		trials = max(250, trials/extractRaceSlowdown)
	}
	accepted := 0
	for trial := 0; trial < trials; trial++ {
		tw := twins[trial%len(twins)]
		if rng.Intn(8) == 0 {
			negs := []string{
				"",
				"   \n\n  ",
				"<!doctype html><html><head><title>Sign in - Google Accounts</title></head><body>You need permission</body></html>",
				`{"error":"forbidden"}`,
				`["not","csv"]`,
				"OnlyHeader1,OnlyHeader2\n   ,   \n",
			}
			bad := negs[rng.Intn(len(negs))]
			wDoc, wOK := frozenBatch35PublicShareCSV(bad, tw.params, tw.origURL)
			gDoc, gOK := tw.Format(bad)
			assertBatch35DocParity(t, "public-share-links", trial, bad, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
			continue
		}
		nCols := 2 + rng.Intn(6)
		if rng.Intn(20) == 0 {
			nCols = 22
		}
		nRows := 1 + rng.Intn(6)
		if rng.Intn(20) == 0 {
			nRows = 28
		}
		var buf bytes.Buffer
		if rng.Intn(5) == 0 {
			buf.WriteString("\xEF\xBB\xBF")
		}
		w := csv.NewWriter(&buf)
		hdr := make([]string, nCols)
		used := map[string]bool{}
		for c := 0; c < nCols; c++ {
			cand := colNames[rng.Intn(len(colNames))]
			if cand == "" || used[cand] {
				if cand != "" {
					cand = fmt.Sprintf("%s_%d", cand, c+1)
				}
			}
			if cand != "" {
				used[cand] = true
			}
			hdr[c] = cand
		}
		_ = w.Write(hdr)
		for r := 0; r < nRows; r++ {
			if rng.Intn(6) == 0 {
				_ = w.Write(make([]string, nCols))
				continue
			}
			row := make([]string, nCols)
			for c := 0; c < nCols; c++ {
				row[c] = vals[rng.Intn(len(vals))]
			}
			_ = w.Write(row)
		}
		w.Flush()
		body := buf.String()
		wDoc, wOK := frozenBatch35PublicShareCSV(body, tw.params, tw.origURL)
		gDoc, gOK := tw.Format(body)
		assertBatch35DocParity(t, "public-share-links", trial, body, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
}

func TestBatch35USGSWaterRDBDiffFuzzParity(t *testing.T) {
	tw, ok := ResolveDeclarativeTwin("https://waterservices.usgs.gov/nwis/iv/?format=rdb&sites=01646500")
	if !ok || tw == nil || tw.ExtractMode() != "" || tw.RouteExtractTextMode() != "" {
		t.Fatalf("expected pure-data dslV2 twin for usgs-water RDB")
	}
	rng := rand.New(rand.NewSource(3509))
	trials := 1500
	if extractRaceSlowdown > 1 {
		trials = max(250, trials/extractRaceSlowdown)
	}
	stations := []string{"", "POTOMAC RIVER NEAR WASH, DC", "COLORADO RIVER AT LEES FERRY, AZ", "CREEK [NORTH]"}
	sites := []string{"", "01646500", "09380000"}
	vals := []string{"USGS", "2026-03-15 12:00", "14200", "A", "", "4.52"}
	accepted := 0
	for trial := 0; trial < trials; trial++ {
		if rng.Intn(7) == 0 {
			negs := []string{
				"",
				"# comment only\n# second comment\n",
				"<!DOCTYPE html><html><body>Error</body></html>",
				`{"error":"bad"}`,
				"agency_cd\t5s\nUSGS\n",
				"agency_cd\tsite_no\nNOT_A_SPEC_ROW\tBAD\nUSGS\t01646500\n",
			}
			bad := negs[rng.Intn(len(negs))]
			wDoc, wOK := frozenBatch35UsgsWaterRDB(bad, tw.origURL)
			gDoc, gOK := tw.Format(bad)
			assertBatch35DocParity(t, "usgs-water-rdb", trial, bad, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
			continue
		}
		var sb strings.Builder
		if rng.Intn(2) == 0 {
			sb.WriteString("# USGS NWIS RDB\n# Generated for test\n")
		}
		useSiteCols := rng.Intn(2) == 0
		var headers []string
		var specs []string
		if useSiteCols {
			headers = []string{"agency_cd", "site_no", "station_nm", "site_tp_cd", "dec_lat_va", "dec_long_va", "alt_va"}
			specs = []string{"5s", "15s", "50s", "7s", "16s", "16s", "8s"}
			nCols := 3 + rng.Intn(len(headers)-2)
			headers = headers[:nCols]
			specs = specs[:nCols]
		} else {
			headers = []string{"agency_cd", "site_no", "datetime", "tz_cd", "69908_00060", "69908_00060_cd"}
			specs = []string{"5s", "15s", "20d", "6s", "14n", "10s"}
		}
		sb.WriteString(strings.Join(headers, "\t") + "\n")
		sb.WriteString(strings.Join(specs, "\t") + "\n")
		nRows := 1 + rng.Intn(5)
		if rng.Intn(20) == 0 {
			nRows = 28
		}
		for r := 0; r < nRows; r++ {
			row := make([]string, len(headers))
			for c, h := range headers {
				switch h {
				case "station_nm":
					row[c] = stations[rng.Intn(len(stations))]
				case "site_no":
					row[c] = sites[rng.Intn(len(sites))]
				default:
					row[c] = vals[rng.Intn(len(vals))]
				}
			}
			sb.WriteString(strings.Join(row, "\t") + "\n")
		}
		body := sb.String()
		wDoc, wOK := frozenBatch35UsgsWaterRDB(body, tw.origURL)
		gDoc, gOK := tw.Format(body)
		assertBatch35DocParity(t, "usgs-water-rdb", trial, body, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
}

func TestBatch35FHFAHPICSVDiffFuzzParity(t *testing.T) {
	tw, ok := ResolveDeclarativeTwin("https://www.fhfa.gov/hpi/download/monthly/hpi_master.csv")
	if !ok || tw == nil || tw.ExtractMode() != "" || tw.RouteExtractTextMode() != "" {
		t.Fatalf("expected pure-data dslV2 twin for hud-fhfa CSV")
	}
	rng := rand.New(rand.NewSource(3510))
	trials := 1500
	if extractRaceSlowdown > 1 {
		trials = max(250, trials/extractRaceSlowdown)
	}
	places := []string{"AK", "CA", "USA", "10420", ""}
	placeNames := []string{"Alaska", "California", "United States", "Akron, OH", ""}
	years := []string{"1975", "1991", "2025", "not_a_year", ""}
	periods := []string{"1", "2", "3", "4", "12", ""}
	nums := []string{"100.00", "384.17", "291.5", "", ".", "N/A"}
	accepted := 0
	for trial := 0; trial < trials; trial++ {
		if rng.Intn(8) == 0 {
			negs := []string{
				"",
				"<!doctype html><html><body>404</body></html>",
				"a,b\n1,2\n",
				"hpi_type,hpi_flavor,frequency,level,place_name,place_id,yr,period,index_nsa,index_sa\n",
			}
			bad := negs[rng.Intn(len(negs))]
			wDoc, wOK := frozenBatch35FHFAHPICSV(bad, tw.origURL)
			gDoc, gOK := tw.Format(bad)
			assertBatch35DocParity(t, "fhfa-hpi-csv", trial, bad, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
			continue
		}
		headered := rng.Intn(2) == 0
		var buf bytes.Buffer
		if rng.Intn(5) == 0 {
			buf.WriteString("\ufeff")
		}
		cw := csv.NewWriter(&buf)
		if headered {
			_ = cw.Write([]string{"hpi_type", "hpi_flavor", "frequency", "level", "place_name", "place_id", "yr", "period", "index_nsa", "index_sa"})
		}
		nRows := 1 + rng.Intn(6)
		if rng.Intn(20) == 0 {
			nRows = 28
		}
		for r := 0; r < nRows; r++ {
			if headered {
				_ = cw.Write([]string{
					"traditional",
					"purchase-only",
					"monthly",
					"USA or Census Division",
					placeNames[rng.Intn(len(placeNames))],
					places[rng.Intn(len(places))],
					years[rng.Intn(len(years))],
					periods[rng.Intn(len(periods))],
					nums[rng.Intn(len(nums))],
					nums[rng.Intn(len(nums))],
				})
			} else {
				_ = cw.Write([]string{
					places[rng.Intn(len(places))],
					years[rng.Intn(len(years))],
					periods[rng.Intn(len(periods))],
					nums[rng.Intn(len(nums))],
				})
			}
		}
		cw.Flush()
		body := buf.String()
		wDoc, wOK := frozenBatch35FHFAHPICSV(body, tw.origURL)
		gDoc, gOK := tw.Format(body)
		assertBatch35DocParity(t, "fhfa-hpi-csv", trial, body, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
}

func TestBatch35FPDSAtomXMLDiffFuzzParity(t *testing.T) {
	urls := []string{
		"https://www.fpds.gov/ezsearch/FEEDS/ATOM?FEEDNAME=PUBLIC&q=AGENCY_CODE%3A9700",
		"https://www.fpds.gov/ezsearch/search.do?s=FPDS.GOV&indexName=awardfull&templateName=1.5.3&q=PIID%3A47QSWA26F0099",
	}
	var twins []*DeclarativeTwinMatch
	for _, u := range urls {
		tw, ok := ResolveDeclarativeTwin(u)
		if !ok || tw == nil || tw.ExtractMode() != "" || tw.RouteExtractTextMode() != "" {
			t.Fatalf("expected pure-data dslV2 twin for %s", u)
		}
		twins = append(twins, tw)
	}
	xmlEsc := func(s string) string {
		return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
	}
	rng := rand.New(rand.NewSource(3511))
	trials := 1500
	if extractRaceSlowdown > 1 {
		trials = max(250, trials/extractRaceSlowdown)
	}
	feedTitles := []string{"", "FPDS-NG Atom Feed", "Federal Awards [Public]"}
	entryTitles := []string{"", "DEFINITIVE CONTRACT PIID 47QSWA26C0001", "DELIVERY ORDER [IT SERVICES]"}
	piids := []string{"", "47QSWA26C0001", "FA8721-25-C-0009"}
	agencies := []string{"", "DEPT OF DEFENSE", "GENERAL SERVICES ADMINISTRATION"}
	amounts := []string{"", "1250000.50", "0", "-450.25", "$98,100.00", "not-money"}
	dates := []string{"", "2026-02-14", "2026-02-14 00:00:00", "2026-02-14T12:30:00Z", "02/14/2026", "bad-date"}
	summaries := []string{"", "Cloud compute support", " Hardware maintenance "}
	links := []string{"", "https://www.fpds.gov/ezsearch/search.do?q=1", "/ezsearch/detail?id=42"}
	accepted := 0
	for trial := 0; trial < trials; trial++ {
		tw := twins[trial%len(twins)]
		if rng.Intn(8) == 0 {
			negs := []string{
				"",
				"<!doctype html><html><head><title>ezSearch - Page Not Found</title></head><body>error</body></html>",
				`<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom"><title>Empty</title></feed>`,
				`<?xml version="1.0"?><rss><channel><title>Not Atom</title></channel></rss>`,
			}
			bad := negs[rng.Intn(len(negs))]
			wDoc, wOK := frozenBatch35FPDSAtomXML(bad, tw.params, tw.origURL)
			gDoc, gOK := tw.Format(bad)
			assertBatch35DocParity(t, "fpds-atom-xml", trial, bad, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
			continue
		}
		var sb strings.Builder
		sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom" xmlns:ns1="https://www.fpds.gov/FPDS">`)
		if ft := feedTitles[rng.Intn(len(feedTitles))]; ft != "" {
			sb.WriteString("<title>" + xmlEsc(ft) + "</title>")
		}
		nEntries := 1 + rng.Intn(5)
		if rng.Intn(20) == 0 {
			nEntries = 28
		}
		for i := 0; i < nEntries; i++ {
			sb.WriteString("<entry>")
			if rng.Intn(3) > 0 {
				sb.WriteString(fmt.Sprintf("<id>https://www.fpds.gov/entry/%d</id>", i+1))
			}
			if et := entryTitles[rng.Intn(len(entryTitles))]; et != "" {
				sb.WriteString("<title>" + xmlEsc(et) + "</title>")
			}
			if lk := links[rng.Intn(len(links))]; lk != "" {
				sb.WriteString(`<link rel="alternate" href="` + xmlEsc(lk) + `"/>`)
			}
			if up := dates[rng.Intn(len(dates))]; up != "" {
				sb.WriteString("<updated>" + xmlEsc(up) + "</updated>")
			}
			if sm := summaries[rng.Intn(len(summaries))]; sm != "" {
				sb.WriteString("<summary>" + xmlEsc(sm) + "</summary>")
			}
			sb.WriteString("<content type=\"application/xml\"><ns1:award>")
			if p := piids[rng.Intn(len(piids))]; p != "" {
				sb.WriteString("<ns1:awardID><ns1:awardContractID><ns1:PIID>" + xmlEsc(p) + "</ns1:PIID>")
				if ag := agencies[rng.Intn(len(agencies))]; ag != "" {
					if rng.Intn(2) == 0 {
						sb.WriteString(`<ns1:agencyID name="` + xmlEsc(ag) + `">9700</ns1:agencyID>`)
					} else {
						sb.WriteString("<ns1:agencyID>" + xmlEsc(ag) + "</ns1:agencyID>")
					}
				}
				sb.WriteString("</ns1:awardContractID></ns1:awardID>")
			}
			if sd := dates[rng.Intn(len(dates))]; sd != "" {
				sb.WriteString("<ns1:relevantContractDates><ns1:signedDate>" + xmlEsc(sd) + "</ns1:signedDate></ns1:relevantContractDates>")
			}
			if am := amounts[rng.Intn(len(amounts))]; am != "" {
				if rng.Intn(2) == 0 {
					sb.WriteString("<ns1:dollarValues><ns1:obligatedAmount>" + xmlEsc(am) + "</ns1:obligatedAmount></ns1:dollarValues>")
				} else {
					sb.WriteString("<ns1:totalDollarValues><ns1:dollarsObligated>" + xmlEsc(am) + "</ns1:dollarsObligated></ns1:totalDollarValues>")
				}
			}
			sb.WriteString("</ns1:award></content></entry>")
		}
		sb.WriteString("</feed>")
		body := sb.String()
		wDoc, wOK := frozenBatch35FPDSAtomXML(body, tw.params, tw.origURL)
		gDoc, gOK := tw.Format(body)
		assertBatch35DocParity(t, "fpds-atom-xml", trial, body, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
}

func TestBatch35DailyMedSPLXMLDiffFuzzParity(t *testing.T) {
	urls := []string{
		"https://dailymed.nlm.nih.gov/dailymed/drugInfo.cfm?setid=11111111-2222-3333-4444-555555555555",
		"https://dailymed.nlm.nih.gov/dailymed/services/v2/spls/11111111-2222-3333-4444-555555555555.xml",
	}
	var twins []*DeclarativeTwinMatch
	for _, u := range urls {
		tw, ok := ResolveDeclarativeTwin(u)
		if !ok || tw == nil || tw.ExtractMode() != "" || tw.RouteExtractTextMode() != "" {
			t.Fatalf("expected pure-data dslV2 twin for %s", u)
		}
		twins = append(twins, tw)
	}
	xmlEsc := func(s string) string {
		return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
	}
	rng := rand.New(rand.NewSource(3512))
	trials := 1500
	if extractRaceSlowdown > 1 {
		trials = max(250, trials/extractRaceSlowdown)
	}
	docTitles := []string{"", "ACETAMINOPHEN TABLETS, USP [500 MG]", "IBUPROFEN ORAL SUSPENSION"}
	setIDs := []string{"", "11111111-2222-3333-4444-555555555555", "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}
	effDates := []string{"", "20260115", "2025-11-30", "11/30/2025", "bad"}
	versions := []string{"", "1", "14"}
	labelers := []string{"", "Acme Pharma Inc.", "National Labs [US]"}
	secTitles := []string{"", "1 INDICATIONS AND USAGE", "2 DOSAGE & ADMINISTRATION", "WARNINGS [BOXED]"}
	secBodies := []string{"", "Adults: take 1 tablet every 6 hours.", "Do not exceed 4000 mg per day."}
	accepted := 0
	for trial := 0; trial < trials; trial++ {
		tw := twins[trial%len(twins)]
		if rng.Intn(8) == 0 {
			negs := []string{
				"",
				"<!doctype html><html><body>Not XML</body></html>",
				`<?xml version="1.0"?><other><title>Not SPL</title></other>`,
			}
			bad := negs[rng.Intn(len(negs))]
			wDoc, wOK := frozenBatch35DailyMedSPLXML(bad, tw.params, tw.origURL)
			gDoc, gOK := tw.Format(bad)
			assertBatch35DocParity(t, "dailymed-spl-xml", trial, bad, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
			continue
		}
		var sb strings.Builder
		sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?><document xmlns="urn:hl7-org:v3">`)
		if dt := docTitles[rng.Intn(len(docTitles))]; dt != "" {
			sb.WriteString("<title>" + xmlEsc(dt) + "</title>")
		}
		if sid := setIDs[rng.Intn(len(setIDs))]; sid != "" {
			sb.WriteString(`<setId root="` + xmlEsc(sid) + `"/>`)
		}
		if ed := effDates[rng.Intn(len(effDates))]; ed != "" {
			sb.WriteString(`<effectiveTime value="` + xmlEsc(ed) + `"/>`)
		}
		if vn := versions[rng.Intn(len(versions))]; vn != "" {
			sb.WriteString(`<versionNumber value="` + xmlEsc(vn) + `"/>`)
		}
		if lb := labelers[rng.Intn(len(labelers))]; lb != "" {
			sb.WriteString("<author><assignedEntity><representedOrganization><name>" + xmlEsc(lb) + "</name></representedOrganization></assignedEntity></author>")
		}
		nSecs := rng.Intn(5)
		if rng.Intn(20) == 0 {
			nSecs = 15
		}
		if nSecs > 0 {
			sb.WriteString("<component><structuredBody>")
			for i := 0; i < nSecs; i++ {
				sb.WriteString("<component><section>")
				if st := secTitles[rng.Intn(len(secTitles))]; st != "" {
					sb.WriteString("<title>" + xmlEsc(st) + "</title>")
				}
				if bd := secBodies[rng.Intn(len(secBodies))]; bd != "" {
					if rng.Intn(2) == 0 {
						sb.WriteString("<text><paragraph>" + xmlEsc(bd) + "</paragraph></text>")
					} else {
						sb.WriteString("<text>" + xmlEsc(bd) + "</text>")
					}
				}
				if rng.Intn(4) == 0 {
					sb.WriteString("<component><section><title>Nested Subsection</title><text>Nested body</text></section></component>")
				}
				sb.WriteString("</section></component>")
			}
			sb.WriteString("</structuredBody></component>")
		}
		sb.WriteString("</document>")
		body := sb.String()
		wDoc, wOK := frozenBatch35DailyMedSPLXML(body, tw.params, tw.origURL)
		gDoc, gOK := tw.Format(body)
		assertBatch35DocParity(t, "dailymed-spl-xml", trial, body, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
}
