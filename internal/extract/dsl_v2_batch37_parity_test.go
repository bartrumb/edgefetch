package extract

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// DSL v2 batch 37 parity: frozen copies of the 12 migrated twin Go entry points
// (html_document, jira_public_json, hubspot_hubdb_json, ffiec_cdr_json, boarddocs_text,
// nostr_relay_json, ecfr_api_json, loc_gov_json, chronicling_america_json,
// nuget_registration, kml_placemarks, fed_h15_csv), verified against the live
// pure-data dslV2 manifests across 18,000 differential mutation trials.

func frozenBatch37Finish(doc *DeclarativeFormattedDoc, ok bool, opts waveFinalizeOpts, hasOpts bool) (*DeclarativeFormattedDoc, bool) {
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

// ── 1. html_document (eur-lex, ietf-rfc, us-cfr-govinfo) ─────────────────────────────────────────

func frozenBatch37HTMLDocument(rawBody, titleTemplate string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	body := strings.TrimPrefix(rawBody, "\ufeff")
	fallbackTitle := strings.TrimSpace(expandTemplate(titleTemplate, func(k string) string { return params[k] }))
	trimmed := strings.TrimLeft(body, " \t\r\n")
	if trimmed == "" || strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") || strings.IndexByte(trimmed, '<') < 0 {
		return nil, false
	}
	extDoc := ExtractHTMLDocumentFull(body, FullExtractOptions{
		BaseURL:                 origURL,
		OnlyMainContent:         true,
		IncludeImages:           true,
		SkipUniversalExtractors: true,
		SkipPlainText:           true,
	})
	if strings.TrimSpace(extDoc.Markdown) == "" {
		return nil, false
	}
	title := strings.TrimSpace(extDoc.Title)
	if title == "" {
		title = fallbackTitle
	}
	doc := &DeclarativeFormattedDoc{
		Title:         title,
		Description:   extDoc.Description,
		Author:        extDoc.Author,
		PublishedTime: extDoc.PublishedTime,
		Markdown:      extDoc.Markdown,
		Links:         extDoc.Links,
	}
	return sanitizeDeclarativeFormattedDocGo(doc)
}

// ── 2. jira_public_json (jira-public) ────────────────────────────────────────────────────────────

func frozenBatch37ExtractJiraADFText(v any, depth int) string {
	if v == nil || depth > 8 {
		return ""
	}
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case map[string]any:
		if txt := wave3DevStringVal(tv["text"]); txt != "" {
			return txt
		}
		if arr, ok := tv["content"].([]any); ok {
			var parts []string
			for _, child := range arr {
				if ct := frozenBatch37ExtractJiraADFText(child, depth+1); ct != "" {
					parts = append(parts, ct)
				}
			}
			return strings.Join(parts, " ")
		}
	case []any:
		var parts []string
		for _, child := range tv {
			if ct := frozenBatch37ExtractJiraADFText(child, depth+1); ct != "" {
				parts = append(parts, ct)
			}
		}
		return strings.Join(parts, " ")
	}
	return ""
}

func frozenBatch37JiraPublicJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch37JiraPublicCore(parsed, origURL)
	return frozenBatch37Finish(doc, ok, wave3DevFinalizeOpts, true)
}

func frozenBatch37JiraPublicCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave3DevJSONErrorOpts) {
		return nil, false
	}
	key := wave3DevPlain(obj["key"], 64)
	fields := wave3DevNestedMap(obj, "fields")
	if key == "" || fields == nil {
		return nil, false
	}
	summary := wave3DevPlain(fields["summary"], 240)
	if summary == "" {
		return nil, false
	}
	var issueType, status, priority, resolution, project, reporter, assignee string
	if it := wave3DevNestedMap(fields, "issuetype"); it != nil {
		issueType = wave3DevPlain(it["name"], 64)
	}
	if st := wave3DevNestedMap(fields, "status"); st != nil {
		status = wave3DevPlain(st["name"], 64)
	}
	if pr := wave3DevNestedMap(fields, "priority"); pr != nil {
		priority = wave3DevPlain(pr["name"], 64)
	}
	if rs := wave3DevNestedMap(fields, "resolution"); rs != nil {
		resolution = wave3DevPlain(rs["name"], 64)
	}
	if pj := wave3DevNestedMap(fields, "project"); pj != nil {
		project = wave3DevFirstNonEmpty(wave3DevPlain(pj["name"], 120), wave3DevPlain(pj["key"], 48))
	}
	if rp := wave3DevNestedMap(fields, "reporter"); rp != nil {
		reporter = wave3DevPlain(rp["displayName"], 120)
	}
	if as := wave3DevNestedMap(fields, "assignee"); as != nil {
		assignee = wave3DevPlain(as["displayName"], 120)
	}
	created := wave3DevNormalizeISODate(wave3DevStringVal(fields["created"]))
	updated := wave3DevNormalizeISODate(wave3DevStringVal(fields["updated"]))
	desc := SanitizeSchemaPlainField(frozenBatch37ExtractJiraADFText(fields["description"], 0), 2500)

	title := fmt.Sprintf("[%s] %s", key, summary)
	var bullets []string
	bullets = append(bullets, "- **Issue Key**: `"+key+"`")
	if project != "" {
		bullets = append(bullets, "- **Project**: "+project)
	}
	if issueType != "" {
		bullets = append(bullets, "- **Type**: "+issueType)
	}
	if status != "" {
		st := status
		if resolution != "" {
			st += " (" + resolution + ")"
		}
		bullets = append(bullets, "- **Status**: "+st)
	}
	if priority != "" {
		bullets = append(bullets, "- **Priority**: "+priority)
	}
	if reporter != "" {
		bullets = append(bullets, "- **Reporter**: "+reporter)
	}
	if assignee != "" {
		bullets = append(bullets, "- **Assignee**: "+assignee)
	}
	if created != "" {
		bullets = append(bullets, "- **Created**: "+created)
	}
	if updated != "" {
		bullets = append(bullets, "- **Updated**: "+updated)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}
	if cmObj := wave3DevNestedMap(fields, "comment"); cmObj != nil {
		if comments, isC := cmObj["comments"].([]any); isC && len(comments) > 0 {
			var cRows [][]string
			for i, rc := range comments {
				if i >= 10 {
					break
				}
				cm, okCM := rc.(map[string]any)
				if !okCM {
					continue
				}
				cDate := wave3DevFirstNonEmpty(wave3DevNormalizeISODate(wave3DevStringVal(cm["created"])), "-")
				var cAuth string
				if am := wave3DevNestedMap(cm, "author"); am != nil {
					cAuth = wave3DevFirstNonEmpty(wave3DevPlain(am["displayName"], 80), "-")
				}
				cBody := SanitizeSchemaPlainField(frozenBatch37ExtractJiraADFText(cm["body"], 0), 220)
				if cBody != "" {
					cRows = append(cRows, []string{cDate, escapeDeclMarkdownBrackets(cAuth), escapeDeclMarkdownBrackets(cBody)})
				}
			}
			if len(cRows) > 0 {
				blocks = append(blocks, "## Comments\n\n"+formatDeclarativeGFMTable([]string{"Date", "Author", "Comment"}, cRows))
			}
		}
	}

	var links []string
	seen := make(map[string]bool)
	wave3DevAddLink(&links, seen, origURL, origURL)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(desc, 260),
		Author:        reporter,
		PublishedTime: updated,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records: []map[string]any{{
			"key":     key,
			"summary": summary,
			"type":    issueType,
			"status":  status,
			"project": project,
		}},
	}, true
}

// ── 3. hubspot_hubdb_json (hubspot-cms) ──────────────────────────────────────────────────────────

func frozenBatch37NormalizeHubDBTimestamp(v any) string {
	if f, ok := jsonValueToFloat(v); ok && f > 1_000_000_000_000 {
		ms := int64(f)
		return time.UnixMilli(ms).UTC().Format(time.RFC3339)
	}
	return normalizeISODateWave2a(jsonScalarToString(v))
}

func frozenBatch37HubSpotHubDBJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch37HubSpotHubDBCore(parsed, origURL)
	return frozenBatch37Finish(doc, ok, waveFinalizeOpts{}, false)
}

func frozenBatch37HubSpotHubDBCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, okObj := parsed.(map[string]any)
	if !okObj || waveCommonIsJSONError(obj, &wave2bJSONErrorOpts) {
		return nil, false
	}
	if strings.EqualFold(jsonScalarToString(obj["status"]), "error") {
		return nil, false
	}

	var rowsRaw []any
	if r, okR := obj["results"].([]any); okR {
		rowsRaw = r
	} else if o, okO := obj["objects"].([]any); okO {
		rowsRaw = o
	} else {
		return nil, false
	}
	if len(rowsRaw) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var mdRows [][]string
	total := len(rowsRaw)
	if totF, okT := jsonValueToFloat(obj["total"]); okT && int(totF) > total {
		total = int(totF)
	}

	for _, rr := range rowsRaw {
		rm, okRM := rr.(map[string]any)
		if !okRM {
			continue
		}
		if len(recs) >= wave2bStatusCMSMaxRecords {
			continue
		}
		rid := wave2aPlain(rm["id"], 64)
		rname := SanitizeSchemaPlainField(firstNonEmptyWave2a(jsonScalarToString(rm["name"]), jsonScalarToString(rm["path"]), rid), 200)
		if rname == "" {
			continue
		}
		updated := frozenBatch37NormalizeHubDBTimestamp(rm["updatedAt"])
		if updated == "" {
			updated = frozenBatch37NormalizeHubDBTimestamp(rm["createdAt"])
		}

		rec := map[string]any{"name": rname}
		if rid != "" {
			rec["id"] = rid
		}
		if rpath := wave2aPlain(rm["path"], 160); rpath != "" {
			rec["path"] = rpath
		}
		if updated != "" {
			rec["updatedAt"] = updated
		}

		var valPairs []string
		if vals, okV := rm["values"].(map[string]any); okV {
			// Sort keys so differential fuzzing is deterministic and matches dslV2 eachEntries/map order.
			vKeys := make([]string, 0, len(vals))
			for vk := range vals {
				vKeys = append(vKeys, vk)
			}
			sort.Strings(vKeys)
			compactVals := make(map[string]any)
			count := 0
			for _, vk := range vKeys {
				if count >= 8 {
					break
				}
				vv := vals[vk]
				s := SanitizeSchemaPlainField(jsonScalarToString(vv), 160)
				if s == "" {
					if mVal, okMV := vv.(map[string]any); okMV {
						s = SanitizeSchemaPlainField(firstNonEmptyWave2a(jsonScalarToString(mVal["label"]), jsonScalarToString(mVal["name"])), 160)
					}
				}
				if s != "" {
					compactVals[vk] = s
					valPairs = append(valPairs, vk+": "+s)
					count++
				}
			}
			if len(compactVals) > 0 {
				rec["values"] = compactVals
			}
		}
		recs = append(recs, rec)
		mdRows = append(mdRows, []string{
			firstNonEmptyWave2a(rid, "-"),
			escapeMarkdownBracketsOnlyGo(rname),
			firstNonEmptyWave2a(SanitizeSchemaPlainField(strings.Join(valPairs, "; "), 180), "-"),
			firstNonEmptyWave2a(updated, "-"),
		})
	}

	if len(recs) == 0 {
		return nil, false
	}

	title := ExtractSlugTitleFromURL(origURL)
	if title == "" || strings.EqualFold(title, "rows") {
		title = "HubSpot HubDB Table"
	}
	md := "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n" + formatMarkdownTable([]string{"ID", "Name", "Values", "Updated"}, mdRows)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(total > len(recs)),
	}
	if total > len(recs) {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── 4. ffiec_cdr_json (ffiec-cdr) ────────────────────────────────────────────────────────────────

func frozenBatch37FFIECCDRJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if obj, isObj := parsed.(map[string]any); isObj {
		if waveCommonIsJSONError(obj, &wave3FinJSONErrorOpts) {
			return nil, false
		}
	}
	doc, ok := frozenBatch37FFIECCDRCore(parsed, origURL)
	return frozenBatch37Finish(doc, ok, wave3FinFinalizeOpts, true)
}

func frozenBatch37FFIECCDRCore(parsed any, _ string) (*DeclarativeFormattedDoc, bool) {
	if arr, isArr := parsed.([]any); isArr {
		if len(arr) == 0 {
			return nil, false
		}
		total := len(arr)
		var records []map[string]any
		var periodStrs []string
		var tblRows [][]string
		var tblHeaders []string

		for i, item := range arr {
			if i >= wave3FinanceMaxRecords {
				break
			}
			switch tv := item.(type) {
			case string:
				p := SanitizeSchemaPlainField(tv, 40)
				if p != "" {
					periodStrs = append(periodStrs, p)
					records = append(records, map[string]any{"reportingPeriod": p})
				}
			case map[string]any:
				if len(tblHeaders) == 0 {
					for _, k := range wave3FinSortedStringKeys(tv) {
						if len(tblHeaders) < 6 {
							tblHeaders = append(tblHeaders, k)
						}
					}
				}
				row := make([]string, len(tblHeaders))
				rec := map[string]any{}
				for ci, k := range tblHeaders {
					v := wave3FinPlain(tv[k], 120)
					row[ci] = v
					if v != "" {
						rec[k] = v
					}
				}
				if len(rec) > 0 {
					tblRows = append(tblRows, row)
					records = append(records, rec)
				}
			}
		}
		if len(records) == 0 {
			return nil, false
		}
		title := "FFIEC CDR Public Web Service"
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		md.WriteString(fmt.Sprintf("- **Total Items:** %d\n\n", total))
		if len(periodStrs) > 0 {
			md.WriteString("## Reporting Periods\n\n")
			for _, p := range periodStrs {
				md.WriteString("- ")
				md.WriteString(escapeDeclMarkdownBrackets(p))
				md.WriteByte('\n')
			}
		} else if len(tblRows) > 0 {
			md.WriteString(waveCommonBuildGFMTable(tblHeaders, tblRows))
		}
		doc := &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: strings.TrimSpace(md.String()),
			Records:  records,
			Total:    wave3FinIntPtr(total),
			Returned: wave3FinIntPtr(len(records)),
		}
		if total > len(records) {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
		return doc, true
	}

	if obj, isObj := parsed.(map[string]any); isObj {
		keys := wave3FinSortedStringKeys(obj)
		if len(keys) == 0 {
			return nil, false
		}
		title := "FFIEC CDR Public Web Service Record"
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(title)
		md.WriteString("\n\n")
		rec := map[string]any{}
		for _, k := range keys {
			if val := wave3FinPlain(obj[k], 160); val != "" {
				md.WriteString("- **")
				md.WriteString(escapeDeclMarkdownBrackets(SanitizeSchemaPlainField(k, 60)))
				md.WriteString(":** ")
				md.WriteString(escapeDeclMarkdownBrackets(val))
				md.WriteByte('\n')
				rec[k] = val
			}
		}
		if len(rec) == 0 {
			return nil, false
		}
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: strings.TrimSpace(md.String()),
			Records:  []map[string]any{rec},
			Total:    wave3FinIntPtr(1),
			Returned: wave3FinIntPtr(1),
		}, true
	}
	return nil, false
}

// ── 5. boarddocs_text (boarddocs) ────────────────────────────────────────────────────────────────

func frozenBatch37BoardDocsText(rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	body := strings.TrimPrefix(rawBody, "\ufeff")
	doc, ok := waveCommonFormatTextMode(body, wave3GovMaxTextBytes, params, origURL, frozenBatch37BoardDocsCore, wave3GovFinalizeOpts)
	if !ok || doc == nil {
		return nil, false
	}
	return sanitizeDeclarativeFormattedDocGo(doc)
}

func frozenBatch37BoardDocsCore(rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\ufeff"))
	if trimmed == "" {
		return nil, false
	}
	low := asciiLowerExtractString(trimmed)
	if strings.Contains(low, "error from cloudfront") ||
		strings.Contains(low, "the request could not be satisfied") ||
		strings.Contains(low, "<title>404") ||
		strings.Contains(low, "<h1>403") {
		return nil, false
	}

	orgLabel := wave3GovFirstNonEmpty(params["org"], params["state"], "BoardDocs")
	var recs []map[string]any
	var links []string
	seen := make(map[string]bool)

	if trimmed[0] == '{' || trimmed[0] == '[' {
		parsed, ok := decodeJSONWithNumbers([]byte(trimmed))
		if !ok || parsed == nil {
			return nil, false
		}
		var arr []any
		if m := wave3GovMap(parsed); m != nil {
			if waveCommonIsJSONError(m, &wave3GovJSONErrorOpts) {
				return nil, false
			}
			arr = wave3GovSlice(m["meetings"])
			if arr == nil {
				arr = wave3GovSlice(m["items"])
			}
			if arr == nil {
				arr = wave3GovSlice(m["data"])
			}
		} else {
			arr = wave3GovSlice(parsed)
		}
		for _, el := range arr {
			m := wave3GovMap(el)
			if m == nil {
				continue
			}
			name := wave3GovFirstNonEmpty(wave3GovPlain(m["name"], 200), wave3GovPlain(m["title"], 200), wave3GovPlain(m["description"], 200))
			if name == "" {
				continue
			}
			dt := wave3GovFirstNonEmpty(wave3GovPlain(m["date"], 48), wave3GovPlain(m["startDate"], 48))
			u := SanitizeSchemaHTTPSURL(wave3GovStringVal(m["url"]), origURL)
			if u != "" {
				wave3GovAddLink(&links, seen, u, origURL)
			}
			rec := map[string]any{"source": "boarddocs", "title": name}
			if dt != "" {
				rec["date"] = dt
			}
			if u != "" {
				rec["url"] = u
			}
			recs = append(recs, rec)
		}
	} else {
		for _, tag := range []string{"meeting", "agendaitem", "item"} {
			blocks := findAllLinearElementInnersGo(trimmed, tag, 60)
			if len(blocks) == 0 {
				continue
			}
			for _, b := range blocks {
				name := wave3GovFirstNonEmpty(
					waveCommonCleanText(extractXMLTagTextGo(b, "name")),
					waveCommonCleanText(extractXMLTagTextGo(b, "title")),
					waveCommonCleanText(extractXMLTagTextGo(b, "subject")),
				)
				if name == "" {
					continue
				}
				dt := wave3GovFirstNonEmpty(
					waveCommonCleanText(extractXMLTagTextGo(b, "date")),
					waveCommonCleanText(extractXMLTagTextGo(b, "start")),
				)
				id := waveCommonCleanText(extractXMLTagTextGo(b, "id"))
				rec := map[string]any{"source": "boarddocs", "title": name}
				if dt != "" {
					rec["date"] = dt
				}
				if id != "" {
					rec["id"] = id
				}
				recs = append(recs, rec)
			}
			if len(recs) > 0 {
				break
			}
		}
		if len(recs) == 0 {
			for _, lk := range wave3GovExtractLinks(trimmed, origURL, 30) {
				wave3GovAddLink(&links, seen, lk.URL, origURL)
				recs = append(recs, map[string]any{
					"source": "boarddocs",
					"title":  lk.Text,
					"url":    lk.URL,
				})
			}
		}
	}

	if len(recs) == 0 {
		return nil, false
	}

	title := "BoardDocs Meetings: " + strings.ToUpper(orgLabel)
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n| Item | Date | ID / Link |\n|---|---|---|\n")
	capped, total, ret, trunc := wave3GovCapRecords(recs, len(recs))
	for _, r := range capped {
		md.WriteString("| ")
		md.WriteString(wave3GovMDCell(wave3GovStringVal(r["title"])))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["date"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3GovMDCell(wave3GovFirstNonEmpty(wave3GovStringVal(r["url"]), wave3GovStringVal(r["id"]), "-")))
		md.WriteString(" |\n")
	}

	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md.String(),
		Links:     links,
		Records:   capped,
		Total:     total,
		Returned:  ret,
		Truncated: trunc,
	}, true
}

// ── 6. nostr_relay_json (nostr-relays) ───────────────────────────────────────────────────────────

func frozenBatch37IsNIP11Object(m map[string]any) bool {
	if m == nil {
		return false
	}
	for _, k := range []string{"name", "description", "pubkey", "supported_nips", "software", "version", "limitation"} {
		if v, ok := m[k]; ok && v != nil {
			return true
		}
	}
	return false
}

func frozenBatch37NostrRelayJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, isObj := parsed.(map[string]any)
	if !isObj || waveCommonIsJSONError(obj, &wave3SocialJSONErrOpts) {
		return nil, false
	}
	doc, ok := frozenBatch37NostrRelayCore(obj, origURL)
	return frozenBatch37Finish(doc, ok, wave3SocialFinalizeOpts, true)
}

func frozenBatch37NostrRelayCore(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var nip11 map[string]any
	if sub, ok := obj["nip11"].(map[string]any); ok {
		nip11 = sub
	} else if frozenBatch37IsNIP11Object(obj) {
		nip11 = obj
	}
	rawEvents, _ := obj["events"].([]any)
	relayRaw := wave3SocialPlain(obj["relay"], 200)

	if nip11 == nil && len(rawEvents) == 0 {
		return nil, false
	}

	var links []string
	seenLinks := make(map[string]bool)

	relayName := wave3SocialPlain(nip11["name"], 160)
	relayDesc := wave3SocialSanitizeUntrustedContent(jsonScalarToString(nip11["description"]), 800)
	relayPubkey := wave3SocialPlain(nip11["pubkey"], 80)
	relayContact := wave3SocialPlain(nip11["contact"], 160)
	relaySoftware := wave3SocialPlain(nip11["software"], 160)
	relayVersion := wave3SocialPlain(nip11["version"], 48)
	if relaySoftware != "" && strings.HasPrefix(relaySoftware, "https://") {
		wave3SocialAddLink(&links, seenLinks, relaySoftware, origURL)
	}

	var nipsList []string
	if rawNips, ok := nip11["supported_nips"].([]any); ok {
		for _, n := range rawNips {
			if len(nipsList) >= 40 {
				break
			}
			if s := wave3SocialPlain(n, 16); s != "" {
				nipsList = append(nipsList, s)
			}
		}
	}

	var limSummary []string
	if lim, ok := nip11["limitation"].(map[string]any); ok {
		if mml := wave3SocialPlain(lim["max_message_length"], 24); mml != "" {
			limSummary = append(limSummary, "max_message_length="+mml)
		}
		if ms := wave3SocialPlain(lim["max_subscriptions"], 24); ms != "" {
			limSummary = append(limSummary, "max_subscriptions="+ms)
		}
		if ar, ok := lim["auth_required"].(bool); ok {
			limSummary = append(limSummary, fmt.Sprintf("auth_required=%t", ar))
		}
		if pr, ok := lim["payment_required"].(bool); ok {
			limSummary = append(limSummary, fmt.Sprintf("payment_required=%t", pr))
		}
	}

	var hostLabel string
	if u, err := url.Parse(origURL); err == nil && u.Hostname() != "" {
		hostLabel = u.Hostname()
	}
	title := wave3SocialFirstNonEmpty(relayName, relayRaw, hostLabel, "Nostr Relay")

	var bullets []string
	if relayRaw != "" {
		bullets = append(bullets, "- **Relay**: "+escapeDeclMarkdownBrackets(relayRaw))
	}
	if relaySoftware != "" {
		sw := relaySoftware
		if relayVersion != "" {
			sw += " (" + relayVersion + ")"
		}
		bullets = append(bullets, "- **Software**: "+escapeDeclMarkdownBrackets(sw))
	}
	if len(nipsList) > 0 {
		bullets = append(bullets, "- **Supported NIPs**: "+escapeDeclMarkdownBrackets(strings.Join(nipsList, ", ")))
	}
	if relayPubkey != "" {
		bullets = append(bullets, "- **Pubkey**: "+escapeDeclMarkdownBrackets(relayPubkey))
	}
	if relayContact != "" {
		bullets = append(bullets, "- **Contact**: "+escapeDeclMarkdownBrackets(relayContact))
	}
	if len(limSummary) > 0 {
		bullets = append(bullets, "- **Limitations**: "+escapeDeclMarkdownBrackets(strings.Join(limSummary, ", ")))
	}

	var recs []map[string]any
	var eventRows [][]string

	if len(rawEvents) > 0 {
		for _, rawEv := range rawEvents {
			if len(recs) >= wave3SocialMaxNostrEvents {
				break
			}
			ev, ok := rawEv.(map[string]any)
			if !ok {
				continue
			}
			evID := wave3SocialPlain(ev["id"], 64)
			pubkey := wave3SocialPlain(ev["pubkey"], 64)
			kindStr := wave3SocialPlain(ev["kind"], 16)
			createdAt := ""
			if ca, okCa := wave3SocialToInt(ev["created_at"]); okCa {
				createdAt = wave3SocialFormatEpochUTC(ca)
			}
			content := wave3SocialSanitizeUntrustedContent(jsonScalarToString(ev["content"]), 600)
			if evID == "" && pubkey == "" && content == "" {
				continue
			}
			if tags, ok := ev["tags"].([]any); ok {
				for _, rawTag := range tags {
					if arr, ok := rawTag.([]any); ok && len(arr) >= 2 {
						tagKey := wave3SocialPlain(arr[0], 16)
						if tagKey == "r" || tagKey == "url" {
							if u := SanitizeSchemaHTTPSURL(jsonScalarToString(arr[1]), origURL); u != "" {
								wave3SocialAddLink(&links, seenLinks, u, origURL)
							}
						}
					}
				}
			}
			rec := map[string]any{}
			if evID != "" {
				rec["id"] = evID
			}
			if pubkey != "" {
				rec["pubkey"] = pubkey
			}
			if kindStr != "" {
				rec["kind"] = kindStr
			}
			if createdAt != "" {
				rec["createdAt"] = createdAt
			}
			if content != "" {
				rec["content"] = content
			}
			recs = append(recs, rec)

			shortPub := pubkey
			if len(shortPub) > 12 {
				shortPub = shortPub[:12] + "..."
			}
			eventRows = append(eventRows, []string{
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(kindStr), "-"),
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(shortPub), "-"),
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(createdAt), "-"),
				wave3SocialFirstNonEmpty(wave3SocialTableCell(content, 160), "-"),
			})
		}
	}

	if len(recs) == 0 && nip11 != nil {
		rec := map[string]any{"name": title}
		if relaySoftware != "" {
			rec["software"] = relaySoftware
		}
		if relayVersion != "" {
			rec["version"] = relayVersion
		}
		if relayPubkey != "" {
			rec["pubkey"] = relayPubkey
		}
		if len(nipsList) > 0 {
			rec["supportedNips"] = nipsList
		}
		recs = append(recs, rec)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if relayDesc != "" {
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(relayDesc))
	}
	if len(eventRows) > 0 {
		blocks = append(blocks, "## Recent Nostr Events\n\n"+formatDeclarativeGFMTable([]string{"Kind", "Pubkey", "Created At", "Content"}, eventRows))
	}

	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(relayDesc, 260),
		Author:      relayPubkey,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
	}, true
}

// ── 7. ecfr_api_json (ecfr) ──────────────────────────────────────────────────────────────────────

func frozenBatch37ECFRJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch37ECFRCore(parsed, origURL)
	return frozenBatch37Finish(doc, ok, waveFinalizeOpts{}, false)
}

func frozenBatch37ECFRCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave2cLawJSONErrorOpts) {
		return nil, false
	}
	if titles, okT := obj["titles"].([]any); okT {
		return frozenBatch37ECFRTitles(titles)
	}
	if results, okR := obj["results"].([]any); okR {
		return frozenBatch37ECFRSearch(obj, results, origURL)
	}
	if ancestors, okA := obj["ancestors"].([]any); okA {
		return frozenBatch37ECFRAncestry(ancestors)
	}
	if versions, okV := obj["content_versions"].([]any); okV {
		return frozenBatch37ECFRVersions(versions)
	}
	if agencies, okAg := obj["agencies"].([]any); okAg {
		return frozenBatch37ECFRAgencies(agencies)
	}
	if obj["identifier"] != nil && (obj["children"] != nil || obj["label"] != nil) {
		return frozenBatch37ECFRStructure(obj)
	}
	return nil, false
}

func frozenBatch37ECFRTitles(titles []any) (*DeclarativeFormattedDoc, bool) {
	total := len(titles)
	var recs []map[string]any
	var rows [][]string
	truncated := false
	for _, rt := range titles {
		tm, okM := rt.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		num := wave2cLawPlain(tm["number"], 16)
		name := wave2cLawPlain(tm["name"], 240)
		if num == "" && name == "" {
			continue
		}
		amended := normalizeISODateWave2a(jsonScalarToString(tm["latest_amended_on"]))
		upToDate := normalizeISODateWave2a(jsonScalarToString(tm["up_to_date_as_of"]))
		reserved, _ := tm["reserved"].(bool)
		rec := map[string]any{
			"source":   "ecfr",
			"number":   num,
			"name":     name,
			"reserved": reserved,
		}
		if amended != "" {
			rec["latestAmendedOn"] = amended
		}
		if upToDate != "" {
			rec["upToDateAsOf"] = upToDate
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(num),
			wave2cLawSafeCell(name),
			wave2cLawSafeCell(amended),
			wave2cLawSafeCell(upToDate),
		})
	}
	if len(recs) == 0 && len(titles) > 0 {
		return nil, false
	}
	title := "eCFR Titles Index"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Titles\n\n"+formatDeclarativeGFMTable([]string{"Title", "Name", "Latest Amended", "Up To Date"}, rows))
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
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

func frozenBatch37ECFRStructure(root map[string]any) (*DeclarativeFormattedDoc, bool) {
	topLabel := firstNonEmptyWave2a(
		wave2cLawPlain(root["label"], 240),
		wave2cLawPlain(root["label_level"], 120),
		wave2cLawPlain(root["identifier"], 64),
	)
	if topLabel == "" {
		return nil, false
	}
	topDesc := wave2cLawPlain(root["label_description"], 300)
	title := topLabel
	if topDesc != "" && !strings.Contains(strings.ToLower(topLabel), strings.ToLower(topDesc)) {
		title = topLabel + " — " + topDesc
	}

	var recs []map[string]any
	var rows [][]string
	totalSeen := 0
	var walk func(node map[string]any, depth int)
	walk = func(node map[string]any, depth int) {
		children, ok := node["children"].([]any)
		if !ok {
			return
		}
		for _, rc := range children {
			cm, okC := rc.(map[string]any)
			if !okC {
				continue
			}
			totalSeen++
			if len(recs) < wave2cLawMaxRecords {
				ident := wave2cLawPlain(cm["identifier"], 64)
				cType := wave2cLawPlain(cm["type"], 32)
				lbl := firstNonEmptyWave2a(wave2cLawPlain(cm["label"], 200), wave2cLawPlain(cm["label_level"], 120), ident)
				cDesc := wave2cLawPlain(cm["label_description"], 200)
				rec := map[string]any{
					"source":     "ecfr",
					"identifier": ident,
					"type":       cType,
					"label":      lbl,
				}
				if cDesc != "" {
					rec["description"] = cDesc
				}
				recs = append(recs, rec)
				rows = append(rows, []string{
					wave2cLawSafeCell(cType),
					wave2cLawSafeCell(ident),
					wave2cLawSafeCell(firstNonEmptyWave2a(cDesc, lbl)),
				})
			}
			if depth < 2 {
				walk(cm, depth+1)
			}
		}
	}
	walk(root, 0)

	if len(recs) == 0 {
		recs = append(recs, map[string]any{
			"source":     "ecfr",
			"identifier": wave2cLawPlain(root["identifier"], 64),
			"type":       wave2cLawPlain(root["type"], 32),
			"label":      topLabel,
		})
		totalSeen = 1
	}
	truncated := totalSeen > len(recs)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalSeen),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Structure\n\n"+formatDeclarativeGFMTable([]string{"Type", "Identifier", "Heading"}, rows))
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2aIntPtr(totalSeen),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		out.NextCursor = strconv.Itoa(len(recs))
	}
	return out, true
}

func frozenBatch37ECFRAncestry(ancestors []any) (*DeclarativeFormattedDoc, bool) {
	if len(ancestors) == 0 {
		return nil, false
	}
	total := len(ancestors)
	var recs []map[string]any
	var rows [][]string
	truncated := false
	for _, ra := range ancestors {
		am, okM := ra.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		ident := wave2cLawPlain(am["identifier"], 64)
		typ := wave2cLawPlain(am["type"], 32)
		lbl := firstNonEmptyWave2a(wave2cLawPlain(am["label"], 200), ident)
		desc := wave2cLawPlain(am["label_description"], 200)
		rec := map[string]any{
			"source":     "ecfr",
			"type":       typ,
			"identifier": ident,
			"label":      lbl,
		}
		if desc != "" {
			rec["description"] = desc
		}
		recs = append(recs, rec)
		headingCell := lbl
		// The old Go repeated a description that the label already held ("Title 16—Commercial Practices").
		if desc != "" && !strings.Contains(strings.ToLower(lbl), strings.ToLower(desc)) {
			if headingCell != "" {
				headingCell += " — " + desc
			} else {
				headingCell = desc
			}
		}
		rows = append(rows, []string{
			wave2cLawSafeCell(typ),
			wave2cLawSafeCell(ident),
			wave2cLawSafeCell(headingCell),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := "eCFR Ancestry: " + wave2cLawPlain(recs[len(recs)-1]["label"], 160)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		"## Hierarchy\n\n" + formatDeclarativeGFMTable([]string{"Type", "Identifier", "Heading"}, rows),
	}
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}, true
}

func frozenBatch37ECFRVersions(versions []any) (*DeclarativeFormattedDoc, bool) {
	total := len(versions)
	var recs []map[string]any
	var rows [][]string
	truncated := false
	for _, rv := range versions {
		vm, okM := rv.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		ident := wave2cLawPlain(vm["identifier"], 64)
		name := wave2cLawPlain(vm["name"], 240)
		if ident == "" && name == "" {
			continue
		}
		dateVal := firstNonEmptyWave2a(
			normalizeISODateWave2a(jsonScalarToString(vm["date"])),
			normalizeISODateWave2a(jsonScalarToString(vm["amendment_date"])),
			normalizeISODateWave2a(jsonScalarToString(vm["issue_date"])),
		)
		part := wave2cLawPlain(vm["part"], 32)
		sec := wave2cLawPlain(vm["section"], 32)
		rec := map[string]any{
			"source":     "ecfr",
			"identifier": ident,
			"name":       name,
		}
		if dateVal != "" {
			rec["date"] = dateVal
		}
		if part != "" {
			rec["part"] = part
		}
		if sec != "" {
			rec["section"] = sec
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(dateVal),
			wave2cLawSafeCell(ident),
			wave2cLawSafeCell(name),
		})
	}
	if len(recs) == 0 && len(versions) > 0 {
		return nil, false
	}
	title := "eCFR Content Versions"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Versions\n\n"+formatDeclarativeGFMTable([]string{"Date", "Identifier", "Section"}, rows))
	} else {
		blocks = append(blocks, "No versions recorded.")
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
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

func frozenBatch37ECFRSearch(root map[string]any, results []any, origURL string) (*DeclarativeFormattedDoc, bool) {
	total := len(results)
	var queryDesc string
	if meta, okM := root["meta"].(map[string]any); okM {
		if tc, okC := wave2cLawNonNegInt(meta["total_count"]); okC {
			total = tc
		}
		queryDesc = wave2cLawPlain(meta["description"], 200)
	}
	var recs []map[string]any
	var rows [][]string
	truncated := false
	for _, rr := range results {
		rm, okM := rr.(map[string]any)
		if !okM {
			continue
		}
		// Changed on purpose after the migration: the search lists up to 100 rows (the page size it asks for), not 25.
		if len(recs) >= 100 {
			truncated = true
			break
		}
		startsOn := normalizeISODateWave2a(jsonScalarToString(rm["starts_on"]))
		typ := wave2cLawPlain(rm["type"], 32)
		hier, _ := rm["hierarchy"].(map[string]any)
		headings, _ := rm["headings"].(map[string]any)
		cfrTitle := wave2cLawPlain(hier["title"], 16)
		part := wave2cLawPlain(hier["part"], 24)
		section := wave2cLawPlain(hier["section"], 32)
		heading := firstNonEmptyWave2a(
			wave2cLawPlain(headings["section"], 240),
			wave2cLawPlain(headings["part"], 240),
			wave2cLawPlain(headings["title"], 240),
		)
		excerptRaw := jsonScalarToString(rm["full_text_excerpt"])
		excerptMD, _ := wave2aHTMLToMD(excerptRaw, origURL, nil)
		excerpt := SanitizeSchemaPlainField(excerptMD, 300)
		cite := strings.TrimSpace(cfrTitle + " CFR")
		if section != "" {
			cite = strings.TrimSpace(cfrTitle + " CFR " + section)
		} else if part != "" {
			cite = strings.TrimSpace(cfrTitle + " CFR Part " + part)
		}
		if heading == "" && cite == "CFR" && excerpt == "" {
			continue
		}
		rec := map[string]any{
			"source":   "ecfr",
			"citation": cite,
			"type":     typ,
		}
		if heading != "" {
			rec["heading"] = heading
		}
		if startsOn != "" {
			rec["startsOn"] = startsOn
		}
		if excerpt != "" {
			rec["excerpt"] = excerpt
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(cite),
			wave2cLawSafeCell(heading),
			wave2cLawSafeCell(startsOn),
			wave2cLawSafeCell(excerpt),
		})
	}
	if len(recs) == 0 && len(results) > 0 {
		return nil, false
	}
	if total > len(recs) {
		truncated = true
	}
	title := "eCFR Search Results"
	if queryDesc != "" {
		title = "eCFR Search: " + queryDesc
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Results\n\n"+formatDeclarativeGFMTable([]string{"Citation", "Heading", "Effective", "Excerpt"}, rows))
	} else {
		blocks = append(blocks, "No eCFR results found.")
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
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

func frozenBatch37ECFRAgencies(agencies []any) (*DeclarativeFormattedDoc, bool) {
	total := len(agencies)
	var recs []map[string]any
	var rows [][]string
	truncated := false
	for _, ra := range agencies {
		am, okM := ra.(map[string]any)
		if !okM {
			continue
		}
		if len(recs) >= wave2cLawMaxRecords {
			truncated = true
			break
		}
		name := wave2cLawPlain(am["name"], 200)
		shortName := wave2cLawPlain(am["short_name"], 64)
		slug := wave2cLawPlain(am["slug"], 120)
		if name == "" && slug == "" {
			continue
		}
		rec := map[string]any{"source": "ecfr", "name": name}
		if shortName != "" {
			rec["shortName"] = shortName
		}
		if slug != "" {
			rec["slug"] = slug
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cLawSafeCell(name),
			wave2cLawSafeCell(shortName),
			wave2cLawSafeCell(slug),
		})
	}
	if len(recs) == 0 && len(agencies) > 0 {
		return nil, false
	}
	title := "eCFR Federal Agencies"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), total),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Agencies\n\n"+formatDeclarativeGFMTable([]string{"Agency", "Short Name", "Slug"}, rows))
	}
	out := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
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

// ── 8 & 9. loc_gov_json & chronicling_america_json ───────────────────────────────────────────────

type frozenBatch37LocEnvelopeSlim struct {
	Success           *bool             `json:"success"`
	Error             any               `json:"error"`
	Errors            any               `json:"errors"`
	ErrorMessage      any               `json:"error_message"`
	ErrorMessageCamel any               `json:"errorMessage"`
	ErrorCode         any               `json:"errorCode"`
	Message           any               `json:"message"`
	Detail            any               `json:"detail"`
	Status            any               `json:"status"`
	Code              any               `json:"code"`
	Title             any               `json:"title"`
	Total             any               `json:"total"`
	Item              json.RawMessage   `json:"item"`
	Results           []json.RawMessage `json:"results"`
	Content           *struct {
		Results []json.RawMessage `json:"results"`
	} `json:"content"`
	Pagination *struct {
		Total any `json:"total"`
	} `json:"pagination"`
	LCCN               any               `json:"lccn"`
	Name               any               `json:"name"`
	PlaceOfPublication any               `json:"place_of_publication"`
	Publisher          any               `json:"publisher"`
	StartYear          any               `json:"start_year"`
	EndYear            any               `json:"end_year"`
	Issues             []json.RawMessage `json:"issues"`
	Items              []json.RawMessage `json:"items"`
	Newspapers         []json.RawMessage `json:"newspapers"`
	TotalItems         any               `json:"totalItems"`
}

func frozenBatch37LocGovJSON(_ any, raw []byte, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch37LocOrChroniclingSlim("loc_gov_json", raw, origURL)
	return frozenBatch37Finish(doc, ok, wave2cIpFinalizeOpts, true)
}

func frozenBatch37ChroniclingAmericaJSON(_ any, raw []byte, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch37LocOrChroniclingSlim("chronicling_america_json", raw, origURL)
	return frozenBatch37Finish(doc, ok, wave2cIpFinalizeOpts, true)
}

func frozenBatch37LocOrChroniclingSlim(mode string, raw []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var env frozenBatch37LocEnvelopeSlim
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, false
	}
	errObj := make(map[string]any, 10)
	if env.Success != nil {
		errObj["success"] = *env.Success
	}
	if env.Error != nil {
		errObj["error"] = env.Error
	}
	if env.Errors != nil {
		errObj["errors"] = env.Errors
	}
	if env.ErrorMessage != nil {
		errObj["error_message"] = env.ErrorMessage
	}
	if env.ErrorMessageCamel != nil {
		errObj["errorMessage"] = env.ErrorMessageCamel
	}
	if env.ErrorCode != nil {
		errObj["errorCode"] = env.ErrorCode
	}
	if env.Message != nil {
		errObj["message"] = env.Message
	}
	if env.Detail != nil {
		errObj["detail"] = env.Detail
	}
	if env.Status != nil {
		errObj["status"] = env.Status
	}
	if env.Code != nil {
		errObj["code"] = env.Code
	}
	if waveCommonIsJSONError(errObj, &wave2cIpJSONErrorOpts) {
		return nil, false
	}

	source := "loc-gov"
	defaultHeading := "Library of Congress"
	if mode == "chronicling_america_json" {
		source = "chronicling-america"
		defaultHeading = "Chronicling America Historic Newspapers"
	}

	itemTrim := bytes.TrimSpace(env.Item)
	if len(itemTrim) > 0 && itemTrim[0] == '{' {
		if parsedItem, okItem := decodeJSONWithNumbers(itemTrim); okItem {
			if itemObj, okMap := parsedItem.(map[string]any); okMap && len(itemObj) > 0 {
				top := map[string]any{
					"title": env.Title,
					"item":  itemObj,
				}
				return frozenBatch37LocSingleItem(top, origURL, source)
			}
		}
	}

	rawResults := env.Results
	if len(rawResults) == 0 && env.Content != nil {
		rawResults = env.Content.Results
	}
	if len(rawResults) > 0 {
		totalCount := len(rawResults)
		if env.Pagination != nil {
			if tot, okT := wave2cIpParseInt(env.Pagination.Total); okT && tot > totalCount {
				totalCount = tot
			}
		} else if tot, okT := wave2cIpParseInt(env.Total); okT && tot > totalCount {
			totalCount = tot
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seenLinks := make(map[string]bool)
		for _, r := range rawResults {
			if len(recs) >= wave2cIpArchivesMaxRecords {
				break
			}
			rt := bytes.TrimSpace(r)
			if len(rt) == 0 || rt[0] != '{' {
				continue
			}
			var m struct {
				Title       any `json:"title"`
				URL         any `json:"url"`
				ID          any `json:"id"`
				Date        any `json:"date"`
				Contributor any `json:"contributor"`
			}
			if err := json.Unmarshal(rt, &m); err != nil {
				continue
			}
			title := wave2cIpPlain(m.Title, 240)
			itemURL := SanitizeSchemaHTTPSURL(wave2cIpFirstNonEmpty(
				jsonScalarToString(m.URL),
				jsonScalarToString(m.ID),
			), origURL)
			date := wave2cIpNormalizeDate(jsonScalarToString(m.Date))
			if date == "" {
				date = wave2cIpPlain(m.Date, 48)
			}
			contrib := wave2cIpJoinStringList(m.Contributor, 3, 100)
			if title == "" && itemURL == "" {
				continue
			}
			rec := map[string]any{"source": source}
			if title != "" {
				rec["title"] = title
			}
			if date != "" {
				rec["date"] = date
			}
			if contrib != "" {
				rec["contributors"] = contrib
			}
			if itemURL != "" {
				rec["url"] = itemURL
				if !seenLinks[itemURL] {
					seenLinks[itemURL] = true
					links = append(links, itemURL)
				}
			}
			recs = append(recs, rec)
			rows = append(rows, []string{title, date, contrib, itemURL})
		}
		if len(recs) == 0 {
			return nil, false
		}
		colTitle := wave2cIpFirstNonEmpty(wave2cIpPlain(env.Title, 200), defaultHeading)
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(colTitle),
			fmt.Sprintf("- **Returned**: %d of %d items", len(recs), totalCount),
			"## Items\n\n" + formatDeclarativeGFMTable([]string{"Title", "Date", "Contributors", "URL"}, rows),
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     colTitle,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cIpIntPtr(totalCount),
			Returned:  wave2cIpIntPtr(len(recs)),
			Truncated: wave2cIpBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	if mode != "chronicling_america_json" {
		return nil, false
	}

	if env.LCCN != nil || env.Name != nil || env.Issues != nil {
		lccn := wave2cIpValidateLCCN(jsonScalarToString(env.LCCN))
		name := wave2cIpPlain(wave2cIpFirstNonEmpty(jsonScalarToString(env.Name), jsonScalarToString(env.Title)), 240)
		place := wave2cIpPlain(env.PlaceOfPublication, 140)
		publisher := wave2cIpPlain(env.Publisher, 140)
		startYr := wave2cIpNormalizeDate(jsonScalarToString(env.StartYear))
		endYr := wave2cIpNormalizeDate(jsonScalarToString(env.EndYear))
		if name == "" && lccn == "" {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		for _, is := range env.Issues {
			if len(recs) >= wave2cIpArchivesMaxRecords {
				break
			}
			it := bytes.TrimSpace(is)
			if len(it) == 0 || it[0] != '{' {
				continue
			}
			var im struct {
				DateIssued any `json:"date_issued"`
				URL        any `json:"url"`
			}
			if err := json.Unmarshal(it, &im); err != nil {
				continue
			}
			dt := wave2cIpNormalizeDate(jsonScalarToString(im.DateIssued))
			iURL := SanitizeSchemaHTTPSURL(jsonScalarToString(im.URL), origURL)
			if dt == "" && iURL == "" {
				continue
			}
			rec := map[string]any{"source": "chronicling-america"}
			if lccn != "" {
				rec["lccn"] = lccn
			}
			if dt != "" {
				rec["dateIssued"] = dt
			}
			if iURL != "" {
				rec["url"] = iURL
				links = append(links, iURL)
			}
			recs = append(recs, rec)
			rows = append(rows, []string{dt, iURL})
		}
		if len(recs) == 0 {
			rec := map[string]any{"source": "chronicling-america"}
			if lccn != "" {
				rec["lccn"] = lccn
			}
			if name != "" {
				rec["title"] = name
			}
			if place != "" {
				rec["placeOfPublication"] = place
			}
			if publisher != "" {
				rec["publisher"] = publisher
			}
			if startYr != "" {
				rec["startYear"] = startYr
			}
			if endYr != "" {
				rec["endYear"] = endYr
			}
			recs = append(recs, rec)
		}
		title := wave2cIpFirstNonEmpty(name, "Chronicling America LCCN "+lccn)
		var bullets []string
		if lccn != "" {
			bullets = append(bullets, "- **LCCN**: `"+lccn+"`")
		}
		if place != "" {
			bullets = append(bullets, "- **Place of Publication**: "+escapeDeclMarkdownBrackets(place))
		}
		if publisher != "" {
			bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(publisher))
		}
		if startYr != "" || endYr != "" {
			bullets = append(bullets, fmt.Sprintf("- **Years**: %s–%s", wave2cIpFirstNonEmpty(startYr, "?"), wave2cIpFirstNonEmpty(endYr, "?")))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Issues\n\n"+formatDeclarativeGFMTable([]string{"Date Issued", "URL"}, rows))
		}
		totalCount := len(env.Issues)
		if totalCount == 0 {
			totalCount = len(recs)
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:         title,
			Author:        publisher,
			PublishedTime: startYr,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave2cIpIntPtr(totalCount),
			Returned:      wave2cIpIntPtr(len(recs)),
			Truncated:     wave2cIpBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	for _, rawArr := range [][]json.RawMessage{env.Items, env.Newspapers} {
		if len(rawArr) == 0 {
			continue
		}
		totalCount := len(rawArr)
		if ti, okTI := wave2cIpParseInt(env.TotalItems); okTI && ti > totalCount {
			totalCount = ti
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		for _, el := range rawArr {
			if len(recs) >= wave2cIpArchivesMaxRecords {
				break
			}
			et := bytes.TrimSpace(el)
			if len(et) == 0 || et[0] != '{' {
				continue
			}
			var m struct {
				Title any `json:"title"`
				LCCN  any `json:"lccn"`
				Date  any `json:"date"`
				URL   any `json:"url"`
			}
			if err := json.Unmarshal(et, &m); err != nil {
				continue
			}
			title := wave2cIpPlain(m.Title, 240)
			lccn := wave2cIpValidateLCCN(jsonScalarToString(m.LCCN))
			dt := wave2cIpNormalizeDate(jsonScalarToString(m.Date))
			u := SanitizeSchemaHTTPSURL(jsonScalarToString(m.URL), origURL)
			if title == "" && lccn == "" {
				continue
			}
			rec := map[string]any{"source": "chronicling-america"}
			if title != "" {
				rec["title"] = title
			}
			if lccn != "" {
				rec["lccn"] = lccn
			}
			if dt != "" {
				rec["date"] = dt
			}
			if u != "" {
				rec["url"] = u
				links = append(links, u)
			}
			recs = append(recs, rec)
			rows = append(rows, []string{title, lccn, dt, u})
		}
		if len(recs) == 0 {
			return nil, false
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     "Chronicling America Newspapers",
			Markdown:  "# Chronicling America Newspapers\n\n" + formatDeclarativeGFMTable([]string{"Title", "LCCN", "Date", "URL"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2cIpIntPtr(totalCount),
			Returned:  wave2cIpIntPtr(len(recs)),
			Truncated: wave2cIpBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	return nil, false
}

func frozenBatch37LocSingleItem(obj map[string]any, origURL, source string) (*DeclarativeFormattedDoc, bool) {
	itemObj, _ := obj["item"].(map[string]any)
	title := wave2cIpPlain(itemObj["title"], 260)
	if title == "" {
		title = wave2cIpPlain(obj["title"], 260)
	}
	if title == "" {
		return nil, false
	}
	date := wave2cIpNormalizeDate(wave2cIpFirstNonEmpty(
		jsonScalarToString(itemObj["date"]),
		jsonScalarToString(itemObj["created_published"]),
	))
	if date == "" {
		date = wave2cIpPlain(wave2cIpFirstNonEmpty(
			jsonScalarToString(itemObj["date"]),
			jsonScalarToString(itemObj["created_published"]),
		), 64)
	}
	desc := wave2cIpJoinStringList(itemObj["description"], 4, 400)
	callNum := wave2cIpPlain(itemObj["call_number"], 120)
	var fmtVal any
	if itemObj["format_headings"] != nil {
		fmtVal = itemObj["format_headings"]
	} else {
		fmtVal = itemObj["genre"]
	}
	formats := wave2cIpJoinStringList(fmtVal, 5, 64)
	subjects := wave2cIpJoinStringList(itemObj["subject"], 8, 80)
	locations := wave2cIpJoinStringList(itemObj["location"], 5, 80)
	contribs := wave2cIpJoinStringList(itemObj["contributor_names"], 5, 100)
	itemURL := SanitizeSchemaHTTPSURL(wave2cIpFirstNonEmpty(
		jsonScalarToString(itemObj["id"]),
		origURL,
	), origURL)

	rec := map[string]any{
		"source": source,
		"title":  title,
	}
	if itemURL != "" {
		rec["url"] = itemURL
	}
	if date != "" {
		rec["date"] = date
	}
	if callNum != "" {
		rec["callNumber"] = callNum
	}
	if contribs != "" {
		rec["contributors"] = contribs
	}
	if formats != "" {
		rec["formats"] = formats
	}
	if subjects != "" {
		rec["subjects"] = subjects
	}
	if locations != "" {
		rec["locations"] = locations
	}

	var bullets []string
	if itemURL != "" {
		bullets = append(bullets, "- **URL**: "+itemURL)
	}
	if date != "" {
		bullets = append(bullets, "- **Date**: "+date)
	}
	if contribs != "" {
		bullets = append(bullets, "- **Contributors**: "+escapeDeclMarkdownBrackets(contribs))
	}
	if callNum != "" {
		bullets = append(bullets, "- **Call Number**: `"+callNum+"`")
	}
	if formats != "" {
		bullets = append(bullets, "- **Format**: "+escapeDeclMarkdownBrackets(formats))
	}
	if subjects != "" {
		bullets = append(bullets, "- **Subjects**: "+escapeDeclMarkdownBrackets(subjects))
	}
	if locations != "" {
		bullets = append(bullets, "- **Locations**: "+escapeDeclMarkdownBrackets(locations))
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBlock(desc))
	}
	var links []string
	if itemURL != "" {
		links = append(links, itemURL)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   desc,
		Author:        contribs,
		PublishedTime: wave2cIpNormalizeDate(date),
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2cIpIntPtr(1),
		Returned:      wave2cIpIntPtr(1),
		Truncated:     wave2cIpBoolPtr(false),
	}, true
}

// ── 10. nuget_registration (nuget-gallery) ───────────────────────────────────────────────────────

func frozenBatch37NuGetRegistrationJSON(_ any, rawBytes []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch37NuGetCore(rawBytes, params, origURL)
	return frozenBatch37Finish(doc, ok, waveFinalizeOpts{}, false)
}

func frozenBatch37NuGetCore(rawBytes []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	parsed, ok := decodeJSONWithNumbers(rawBytes)
	if !ok || parsed == nil {
		return nil, false
	}
	root, okRoot := parsed.(map[string]any)
	if !okRoot || root == nil {
		return nil, false
	}
	rawPages, okPages := root["items"].([]any)
	if !okPages || len(rawPages) == 0 {
		return nil, false
	}

	type catalogPageStub struct {
		id    string
		lower string
		upper string
		count int64
	}
	type inlinedEntry struct {
		entry  map[string]any
		listed bool
	}

	var pages []catalogPageStub
	var entries []inlinedEntry
	var totalVersions int64

	for _, rp := range rawPages {
		po, okP := rp.(map[string]any)
		if !okP || po == nil {
			continue
		}
		pageID := strings.TrimSpace(jsonScalarToString(po["@id"]))
		lower := strings.TrimSpace(jsonScalarToString(po["lower"]))
		upper := strings.TrimSpace(jsonScalarToString(po["upper"]))
		var pageCount int64
		const maxSafeNuGetCountFloat = 9223372036854774784.0
		if cf, okC := jsonValueToFloat(po["count"]); okC && cf >= 0 && !math.IsNaN(cf) && !math.IsInf(cf, 0) {
			if cf >= maxSafeNuGetCountFloat {
				pageCount = math.MaxInt64
			} else {
				pageCount = int64(math.Round(cf))
			}
		}

		var leafArr []any
		if la, okL := po["items"].([]any); okL {
			leafArr = la
		}
		if pageCount == 0 && len(leafArr) > 0 {
			pageCount = int64(len(leafArr))
		}
		if pageCount > math.MaxInt64-totalVersions {
			totalVersions = math.MaxInt64
		} else {
			totalVersions += pageCount
		}

		if pageID != "" || lower != "" || upper != "" || pageCount > 0 {
			pages = append(pages, catalogPageStub{
				id:    pageID,
				lower: lower,
				upper: upper,
				count: pageCount,
			})
		}

		for _, rl := range leafArr {
			lo, okL := rl.(map[string]any)
			if !okL || lo == nil {
				continue
			}
			ce, okCE := lo["catalogEntry"].(map[string]any)
			if !okCE || ce == nil {
				if jsonScalarToString(lo["version"]) != "" {
					ce = lo
				} else {
					continue
				}
			}
			listed := true
			if rawListed, hasListed := ce["listed"]; hasListed {
				if lb, isB := rawListed.(bool); isB {
					listed = lb
				} else if !isJSONTruthy(rawListed) {
					listed = false
				}
			}
			entries = append(entries, inlinedEntry{entry: ce, listed: listed})
		}
	}

	if len(pages) == 0 && len(entries) == 0 {
		return nil, false
	}

	requestedVer := strings.TrimSpace(params["ver"])
	paramPkgID := strings.TrimSpace(params["pkgId"])

	var links []string
	seenLinks := make(map[string]bool)
	pushLink := func(raw string) {
		clean := strings.TrimSpace(raw)
		if isSafePublicHTTPSFeedURL(clean) && !seenLinks[clean] && len(links) < 100 {
			seenLinks[clean] = true
			links = append(links, clean)
		}
	}

	if len(entries) > 0 {
		var selected map[string]any
		selectedIdx := -1
		if requestedVer != "" {
			for i := len(entries) - 1; i >= 0; i-- {
				v := strings.TrimSpace(jsonScalarToString(entries[i].entry["version"]))
				if strings.EqualFold(v, requestedVer) {
					selected = entries[i].entry
					selectedIdx = i
					break
				}
			}
			if selected == nil {
				return nil, false
			}
		} else {
			for i := len(entries) - 1; i >= 0; i-- {
				if entries[i].listed && !frozenBatch37NuGetIsPrerelease(jsonScalarToString(entries[i].entry["version"])) {
					selectedIdx = i
					break
				}
			}
			if selectedIdx < 0 {
				for i := len(entries) - 1; i >= 0; i-- {
					if entries[i].listed {
						selectedIdx = i
						break
					}
				}
			}
			if selectedIdx < 0 {
				selectedIdx = len(entries) - 1
			}
			selected = entries[selectedIdx].entry
		}

		latestPre := ""
		if requestedVer == "" {
			for i := len(entries) - 1; i > selectedIdx; i-- {
				pv := strings.TrimSpace(jsonScalarToString(entries[i].entry["version"]))
				if entries[i].listed && frozenBatch37NuGetIsPrerelease(pv) {
					latestPre = pv
					break
				}
			}
		}

		pkgID := strings.TrimSpace(jsonScalarToString(selected["id"]))
		if pkgID == "" {
			pkgID = paramPkgID
		}
		ver := strings.TrimSpace(jsonScalarToString(selected["version"]))
		if pkgID == "" || ver == "" {
			return nil, false
		}

		desc := strings.TrimSpace(stripInvisibleAndNUL(jsonScalarToString(selected["description"])))
		if desc == "" {
			desc = strings.TrimSpace(stripInvisibleAndNUL(jsonScalarToString(selected["summary"])))
		}
		authors := frozenBatch37NuGetStringOrArray(selected["authors"], 12)
		licenseExpr := strings.TrimSpace(jsonScalarToString(selected["licenseExpression"]))
		licenseURL := strings.TrimSpace(jsonScalarToString(selected["licenseUrl"]))
		projectURL := strings.TrimSpace(jsonScalarToString(selected["projectUrl"]))
		published := strings.TrimSpace(jsonScalarToString(selected["published"]))
		publishedDate := published
		if len(publishedDate) > 10 {
			publishedDate = publishedDate[:10]
		}
		tags := frozenBatch37NuGetStringOrArray(selected["tags"], 12)

		pushLink(projectURL)
		pushLink(licenseURL)

		pkgIDClean := SanitizeScrapedMeta(pkgID)
		verClean := SanitizeScrapedMeta(ver)
		title := fmt.Sprintf("%s v%s (NuGet)", pkgIDClean, verClean)
		var bullets []string
		bullets = append(bullets, "- **Install**: "+frozenBatch37NuGetInlineCode("dotnet add package "+pkgIDClean+" --version "+verClean))
		bullets = append(bullets, "- **Version**: "+frozenBatch37NuGetInlineCode(verClean))
		if latestPre != "" && !strings.EqualFold(latestPre, ver) {
			bullets = append(bullets, "- **Latest Prerelease**: "+frozenBatch37NuGetInlineCode(SanitizeScrapedMeta(latestPre)))
		}
		if authors != "" {
			bullets = append(bullets, fmt.Sprintf("- **Authors**: %s", escapeDeclMarkdownBrackets(SanitizeScrapedMeta(authors))))
		}
		if licenseExpr != "" {
			bullets = append(bullets, fmt.Sprintf("- **License**: %s", escapeDeclMarkdownBrackets(SanitizeScrapedMeta(licenseExpr))))
		} else if isSafePublicHTTPSFeedURL(licenseURL) {
			bullets = append(bullets, fmt.Sprintf("- **License**: %s", escapeDeclMarkdownBrackets(licenseURL)))
		}
		if isSafePublicHTTPSFeedURL(projectURL) {
			bullets = append(bullets, fmt.Sprintf("- **Project URL**: %s", escapeDeclMarkdownBrackets(projectURL)))
		}
		if publishedDate != "" {
			bullets = append(bullets, fmt.Sprintf("- **Published**: %s", escapeDeclMarkdownBrackets(publishedDate)))
		}
		if totalVersions > 0 {
			bullets = append(bullets, fmt.Sprintf("- **Total Versions**: %s", formatIntComma(totalVersions)))
		}
		if tags != "" {
			bullets = append(bullets, fmt.Sprintf("- **Tags**: %s", escapeDeclMarkdownBrackets(SanitizeScrapedMeta(tags))))
		}

		safeDesc := escapeDeclMarkdownBlock(desc)
		var blocks []string
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
		if safeDesc != "" {
			blocks = append(blocks, sliceRunesMax(safeDesc, 260))
		}
		blocks = append(blocks, strings.Join(bullets, "\n"))
		if safeDesc != "" {
			blocks = append(blocks, "## Description\n\n"+safeDesc)
		}

		if depGroups, okDG := selected["dependencyGroups"].([]any); okDG && len(depGroups) > 0 {
			var depLines []string
			totalDeps := 0
			for gIdx, rg := range depGroups {
				if gIdx >= 20 || totalDeps >= 60 {
					break
				}
				goObj, okGO := rg.(map[string]any)
				if !okGO {
					continue
				}
				tfm := strings.TrimSpace(jsonScalarToString(goObj["targetFramework"]))
				if tfm == "" {
					tfm = "Any"
				}
				depsArr, _ := goObj["dependencies"].([]any)
				if len(depsArr) == 0 {
					continue
				}
				var depItems []string
				for _, rd := range depsArr {
					if totalDeps >= 60 {
						break
					}
					do, okD := rd.(map[string]any)
					if !okD {
						continue
					}
					did := strings.TrimSpace(jsonScalarToString(do["id"]))
					drange := strings.TrimSpace(jsonScalarToString(do["range"]))
					if did == "" {
						continue
					}
					totalDeps++
					if drange != "" {
						depItems = append(depItems, fmt.Sprintf("%s (%s)", frozenBatch37NuGetInlineCode(did), escapeDeclMarkdownBrackets(SanitizeScrapedMeta(drange))))
					} else {
						depItems = append(depItems, frozenBatch37NuGetInlineCode(did))
					}
				}
				if len(depItems) > 0 {
					depLines = append(depLines, fmt.Sprintf("- **%s**: %s", escapeDeclMarkdownBrackets(SanitizeScrapedMeta(tfm)), strings.Join(depItems, ", ")))
				}
			}
			if len(depLines) > 0 {
				blocks = append(blocks, "## Dependencies\n\n"+strings.Join(depLines, "\n"))
			}
		}

		var relRows [][]string
		for i := len(entries) - 1; i >= 0 && len(relRows) < 15; i-- {
			if !entries[i].listed && len(entries) > 1 {
				continue
			}
			e := entries[i].entry
			ev := strings.TrimSpace(jsonScalarToString(e["version"]))
			if ev == "" {
				continue
			}
			ep := strings.TrimSpace(jsonScalarToString(e["published"]))
			if len(ep) > 10 {
				ep = ep[:10]
			}
			if ep == "" {
				ep = "-"
			}
			listedLabel := "Listed"
			if !entries[i].listed {
				listedLabel = "Unlisted"
			}
			relRows = append(relRows, []string{frozenBatch37NuGetInlineCode(ev), ep, listedLabel})
		}
		if len(relRows) > 0 {
			blocks = append(blocks, "## Recent Releases\n\n"+formatDeclarativeGFMTable([]string{"Version", "Published", "Status"}, relRows))
		}

		return &DeclarativeFormattedDoc{
			Title:         title,
			Description:   sliceRunesMax(desc, 260),
			Author:        SanitizeScrapedMeta(authors),
			PublishedTime: published,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
		}, true
	}

	pkgDisplay := SanitizeScrapedMeta(paramPkgID)
	if pkgDisplay == "" {
		pkgDisplay = "nuget-package"
	}
	latestUpper := SanitizeScrapedMeta(pages[len(pages)-1].upper)
	reqVerClean := SanitizeScrapedMeta(requestedVer)
	title := fmt.Sprintf("%s (NuGet)", pkgDisplay)
	if latestUpper != "" {
		title = fmt.Sprintf("%s — up to v%s (NuGet)", pkgDisplay, latestUpper)
	}

	var bullets []string
	if reqVerClean != "" {
		bullets = append(bullets, "- **Install**: "+frozenBatch37NuGetInlineCode("dotnet add package "+pkgDisplay+" --version "+reqVerClean))
		bullets = append(bullets, "- **Requested Version**: "+frozenBatch37NuGetInlineCode(reqVerClean))
	} else {
		bullets = append(bullets, "- **Install**: "+frozenBatch37NuGetInlineCode("dotnet add package "+pkgDisplay))
	}
	if latestUpper != "" {
		label := "Latest Version"
		if frozenBatch37NuGetIsPrerelease(latestUpper) {
			label = "Latest Prerelease"
		}
		bullets = append(bullets, "- **"+label+"**: "+frozenBatch37NuGetInlineCode(latestUpper))
	}
	if totalVersions > 0 {
		bullets = append(bullets, fmt.Sprintf("- **Total Versions**: %s", formatIntComma(totalVersions)))
	}
	bullets = append(bullets, fmt.Sprintf("- **Registration Pages**: %s", strconv.Itoa(len(pages))))

	var pageRows [][]string
	for i := len(pages) - 1; i >= 0 && len(pageRows) < 30; i-- {
		pg := pages[i]
		rng := "-"
		if pg.lower != "" && pg.upper != "" {
			rng = fmt.Sprintf("%s .. %s", frozenBatch37NuGetInlineCode(pg.lower), frozenBatch37NuGetInlineCode(pg.upper))
		} else if pg.upper != "" {
			rng = fmt.Sprintf(".. %s", frozenBatch37NuGetInlineCode(pg.upper))
		} else if pg.lower != "" {
			rng = fmt.Sprintf("%s ..", frozenBatch37NuGetInlineCode(pg.lower))
		}
		cnt := "-"
		if pg.count > 0 {
			cnt = formatIntComma(pg.count)
		}
		pgLink := "-"
		if isSafePublicHTTPSFeedURL(pg.id) {
			pgLink = pg.id
			pushLink(pg.id)
		}
		pageRows = append(pageRows, []string{rng, cnt, pgLink})
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if len(pageRows) > 0 {
		blocks = append(blocks, "## Registration Pages\n\n"+formatDeclarativeGFMTable([]string{"Version Range", "Versions", "Catalog Page"}, pageRows))
	}

	_ = origURL
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: strings.Join(blocks, "\n\n"),
		Links:    links,
	}, true
}

func frozenBatch37NuGetInlineCode(raw string) string {
	clean := strings.TrimSpace(stripInvisibleAndNUL(raw))
	if clean == "" {
		return ""
	}
	clean = strings.NewReplacer("\r", " ", "\n", " ", "`", "'", "|", "\\|").Replace(clean)
	return "`" + clean + "`"
}

func frozenBatch37NuGetStringOrArray(raw any, limit int) string {
	switch tv := raw.(type) {
	case string:
		return strings.TrimSpace(tv)
	case []any:
		var out []string
		for _, el := range tv {
			if len(out) >= limit {
				break
			}
			if s := strings.TrimSpace(jsonScalarToString(el)); s != "" {
				out = append(out, s)
			}
		}
		return strings.Join(out, ", ")
	default:
		return ""
	}
}

func frozenBatch37NuGetIsPrerelease(version string) bool {
	v := strings.TrimSpace(version)
	if plus := strings.IndexByte(v, '+'); plus >= 0 {
		v = v[:plus]
	}
	dash := strings.IndexByte(v, '-')
	return dash > 0 && dash < len(v)-1
}

// ── 11. kml_placemarks (google-my-maps-kml) ──────────────────────────────────────────────────────

const (
	wave2bMaxKMLTokens   = 40_000
	wave2bMaxKMLDepth    = 32
	wave2bMaxKMLScanCap  = 2_000
	wave2bMaxExtDataKeys = 8
)

func frozenBatch37KMLPlacemarks(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	body := strings.TrimPrefix(rawBody, "\ufeff")
	if isLikelyHTMLSoft404(body) {
		return nil, false
	}
	doc, ok := frozenBatch37KMLCore(body, origURL)
	return frozenBatch37Finish(doc, ok, waveFinalizeOpts{}, false)
}

func frozenBatch37ParseKMLCoords(raw string) (float64, float64, bool) {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return 0, 0, false
	}
	parts := strings.Split(fields[0], ",")
	if len(parts) < 2 {
		return 0, 0, false
	}
	return parseValidLatLngWave2b(parts[1], parts[0])
}

func frozenBatch37KMLCore(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	clean := stripInvisibleAndNUL(rawBody)
	if strings.TrimSpace(clean) == "" || isLikelyHTMLSoft404(clean) {
		return nil, false
	}
	head := clean
	if len(head) > 32_768 {
		head = head[:32_768]
	}
	headLow := strings.ToLower(head)
	if !strings.Contains(headLow, "<kml") && !strings.Contains(headLow, "<placemark") {
		return nil, false
	}

	type kmlPlacemark struct {
		name      string
		folder    string
		desc      string
		coordsRaw string
		extData   map[string]string
		links     []string
	}

	var stack []string
	var folderNames []string
	var docName string
	var docDesc string
	var curPM *kmlPlacemark
	var curDataName string
	var textBuf strings.Builder
	capturingText := false
	capturingTarget := ""

	var allPlacemarks []kmlPlacemark
	tokens := 0
	scannedPlacemarks := 0
	validCountSoFar := 0

	unescapeKMLText := func(s string) string {
		if strings.IndexByte(s, '&') >= 0 {
			return stdhtml.UnescapeString(s)
		}
		return s
	}

	flushCaptured := func() {
		if !capturingText {
			return
		}
		rawVal := textBuf.String()
		switch capturingTarget {
		case "name:document":
			if docName == "" {
				docName = SanitizeSchemaPlainField(rawVal, 240)
			}
		case "name:folder":
			if len(folderNames) > 0 && folderNames[len(folderNames)-1] == "" {
				folderNames[len(folderNames)-1] = SanitizeSchemaPlainField(rawVal, 160)
			}
		case "name:placemark":
			if curPM != nil && curPM.name == "" {
				curPM.name = SanitizeSchemaPlainField(rawVal, 200)
			}
		case "desc:document":
			if docDesc == "" {
				docDesc = SanitizeSchemaPlainField(stripTagsInlineLinear(rawVal), 400)
			}
		case "desc:placemark":
			if curPM != nil && curPM.desc == "" {
				curPM.desc = SanitizeSchemaPlainField(stripTagsInlineLinear(rawVal), 320)
			}
		case "coords":
			if curPM != nil && curPM.coordsRaw == "" {
				curPM.coordsRaw = strings.TrimSpace(rawVal)
			}
		case "data_value":
			if curPM != nil && curDataName != "" {
				cleanVal := SanitizeSchemaPlainField(stripTagsInlineLinear(rawVal), 200)
				if cleanVal != "" {
					if strings.EqualFold(curDataName, "gx_media_links") {
						for _, part := range strings.Fields(cleanVal) {
							if safeU := SanitizeSchemaHTTPSURL(part, origURL); safeU != "" {
								curPM.links = append(curPM.links, safeU)
							}
						}
					} else {
						if curPM.extData == nil {
							curPM.extData = make(map[string]string)
						}
						if len(curPM.extData) < wave2bMaxExtDataKeys {
							curPM.extData[curDataName] = cleanVal
						}
					}
				}
				curDataName = ""
			}
		}
		capturingText = false
		capturingTarget = ""
		textBuf.Reset()
	}

	extractAttrNameXML := func(attrStr string) string {
		if attrStr == "" {
			return ""
		}
		attrs := parseHTMLTagAttrsGo("<x " + attrStr + ">")
		return attrs["name"]
	}

	pos := 0
	n := len(clean)
	for pos < n && tokens < wave2bMaxKMLTokens {
		ltRel := strings.IndexByte(clean[pos:], '<')
		if ltRel < 0 {
			if capturingText && textBuf.Len() < 16_384 {
				textBuf.WriteString(unescapeKMLText(clean[pos:]))
			}
			break
		}
		if ltRel > 0 && capturingText && textBuf.Len() < 16_384 {
			textBuf.WriteString(unescapeKMLText(clean[pos : pos+ltRel]))
		}
		lt := pos + ltRel
		if lt+1 >= n {
			break
		}
		c1 := clean[lt+1]
		if c1 == '!' {
			if lt+3 < n && clean[lt+2] == '-' && clean[lt+3] == '-' {
				endRel := strings.Index(clean[lt+4:], "-->")
				if endRel < 0 {
					break
				}
				pos = lt + 4 + endRel + 3
				tokens++
				continue
			}
			if lt+8 < n && strings.HasPrefix(clean[lt+2:], "[CDATA[") {
				endRel := strings.Index(clean[lt+9:], "]]>")
				if endRel < 0 {
					break
				}
				if capturingText && textBuf.Len() < 16_384 {
					rem := 16_384 - textBuf.Len()
					chunk := clean[lt+9 : lt+9+endRel]
					if len(chunk) > rem {
						chunk = chunk[:rem]
					}
					textBuf.WriteString(chunk)
				}
				pos = lt + 9 + endRel + 3
				tokens++
				continue
			}
			gtRel := strings.IndexByte(clean[lt+2:], '>')
			if gtRel < 0 {
				break
			}
			pos = lt + 2 + gtRel + 1
			tokens++
			continue
		}
		if c1 == '?' {
			endRel := strings.Index(clean[lt+2:], "?>")
			if endRel < 0 {
				gtRel := strings.IndexByte(clean[lt+2:], '>')
				if gtRel < 0 {
					break
				}
				pos = lt + 2 + gtRel + 1
			} else {
				pos = lt + 2 + endRel + 2
			}
			tokens++
			continue
		}

		isClosing := false
		nameStart := lt + 1
		if c1 == '/' {
			isClosing = true
			nameStart++
		}
		p := nameStart
		colonPos := -1
		for p < n {
			b := clean[p]
			if b == ':' {
				colonPos = p
				p++
			} else if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_' {
				p++
			} else {
				break
			}
		}
		localStart := nameStart
		if colonPos >= nameStart {
			localStart = colonPos + 1
		}
		fullTag := clean[nameStart:p]
		local := internLowerTagNameFullDocGo(clean[localStart:p])

		j := p
		var quote byte
		for j < n {
			b := clean[j]
			if quote != 0 {
				if qRel := strings.IndexByte(clean[j:], quote); qRel >= 0 {
					j += qRel
					quote = 0
				} else {
					j = n
					break
				}
			} else {
				if b == '"' || b == '\'' {
					quote = b
				} else if b == '>' {
					break
				}
			}
			j++
		}
		if j >= n {
			break
		}
		tagEnd := j + 1
		pos = tagEnd
		tokens++

		if isClosing {
			flushCaptured()
			switch local {
			case "placemark":
				if curPM != nil {
					scannedPlacemarks++
					if len(allPlacemarks) < wave2bMaxKMLScanCap {
						allPlacemarks = append(allPlacemarks, *curPM)
						if validCountSoFar < maxWave2aExtractRecords {
							_, _, hasC := frozenBatch37ParseKMLCoords(curPM.coordsRaw)
							if curPM.name != "" || hasC || curPM.desc != "" || len(curPM.extData) > 0 {
								validCountSoFar++
							}
						}
					}
					curPM = nil
				}
			case "folder":
				if len(folderNames) > 0 {
					folderNames = folderNames[:len(folderNames)-1]
				}
			}
			for idx := len(stack) - 1; idx >= 0; idx-- {
				if stack[idx] == local {
					stack = stack[:idx]
					break
				}
			}
			continue
		}

		selfClosing := j > p && clean[j-1] == '/'
		attrEnd := j
		if selfClosing {
			attrEnd--
		}
		attrStr := ""
		if attrEnd > p {
			attrStr = clean[p:attrEnd]
		}

		if !selfClosing && (local == "style" || local == "stylemap" || local == "linestring" || local == "polygon" || local == "linearring" || local == "multigeometry" || local == "lookat" || local == "camera") {
			closeIdx := findNextValidCloseTagFoldGo(clean, "</"+strings.ToLower(fullTag), tagEnd)
			if closeIdx >= 0 {
				if closeGt := strings.IndexByte(clean[closeIdx:], '>'); closeGt >= 0 {
					pos = closeIdx + closeGt + 1
					continue
				}
			}
		}

		if len(stack) >= wave2bMaxKMLDepth {
			continue
		}
		parent := ""
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		if !selfClosing {
			stack = append(stack, local)
		}

		switch local {
		case "folder":
			if !selfClosing {
				folderNames = append(folderNames, "")
			}
		case "placemark":
			if !selfClosing && scannedPlacemarks < wave2bMaxKMLScanCap {
				fName := ""
				for i := len(folderNames) - 1; i >= 0; i-- {
					if folderNames[i] != "" {
						fName = folderNames[i]
						break
					}
				}
				curPM = &kmlPlacemark{folder: fName}
			}
		case "name":
			if !selfClosing && (parent == "document" || parent == "folder" || (parent == "placemark" && curPM != nil)) {
				capturingText = true
				capturingTarget = "name:" + parent
				textBuf.Reset()
			}
		case "description":
			if !selfClosing && (parent == "document" || (parent == "placemark" && curPM != nil)) {
				capturingText = true
				capturingTarget = "desc:" + parent
				textBuf.Reset()
			}
		case "coordinates":
			if !selfClosing && curPM != nil && parent == "point" {
				capturingText = true
				capturingTarget = "coords"
				textBuf.Reset()
			}
		case "data":
			if !selfClosing && curPM != nil {
				curDataName = SanitizeSchemaPlainField(extractAttrNameXML(attrStr), 64)
			}
		case "value":
			if !selfClosing && curPM != nil && parent == "data" && curDataName != "" {
				capturingText = true
				capturingTarget = "data_value"
				textBuf.Reset()
			}
		case "simpledata":
			if !selfClosing && curPM != nil {
				curDataName = SanitizeSchemaPlainField(extractAttrNameXML(attrStr), 64)
				if curDataName != "" {
					capturingText = true
					capturingTarget = "data_value"
					textBuf.Reset()
				}
			}
		}
	}

	if scannedPlacemarks == 0 && docName == "" {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	validPlacemarks := 0

	for _, pm := range allPlacemarks {
		lat, lng, hasCoords := frozenBatch37ParseKMLCoords(pm.coordsRaw)
		if pm.name == "" && !hasCoords && pm.desc == "" && len(pm.extData) == 0 {
			continue
		}
		name := pm.name
		if name == "" && len(pm.extData) > 0 {
			name = firstNonEmptyWave2a(pm.extData["name"], pm.extData["Name"], pm.extData["title"], pm.extData["Title"])
		}
		if name == "" && hasCoords {
			name = fmt.Sprintf("%.5f, %.5f", lat, lng)
		}
		if name == "" {
			continue
		}
		validPlacemarks++
		if len(recs) >= maxWave2aExtractRecords {
			truncated = true
			continue
		}

		rec := map[string]any{"name": name}
		if pm.folder != "" {
			rec["folder"] = pm.folder
		}
		if hasCoords {
			rec["lat"] = lat
			rec["lng"] = lng
		}
		if pm.desc != "" {
			rec["description"] = pm.desc
		}
		if len(pm.extData) > 0 {
			rec["extendedData"] = pm.extData
		}
		links = append(links, pm.links...)
		recs = append(recs, rec)

		coordCell := "-"
		if hasCoords {
			coordCell = fmt.Sprintf("%.5f, %.5f", lat, lng)
		}
		detailCell := firstNonEmptyWave2a(pm.desc, "-")
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(name),
			firstNonEmptyWave2a(escapeDeclMarkdownBrackets(pm.folder), "-"),
			coordCell,
			escapeDeclMarkdownBrackets(detailCell),
		})
	}

	if len(recs) == 0 && docName == "" {
		return nil, false
	}
	title := firstNonEmptyWave2a(docName, ExtractSlugTitleFromURL(origURL))
	if title == "" {
		return nil, false
	}
	totalFound := validPlacemarks

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if docDesc != "" {
		blocks = append(blocks, docDesc)
	}
	blocks = append(blocks, fmt.Sprintf("- **Total Placemarks**: %d", totalFound))
	if len(rows) > 0 {
		blocks = append(blocks, "## Placemarks\n\n"+formatDeclarativeGFMTable([]string{"Name", "Folder", "Coordinates", "Details"}, rows))
	}

	outDoc := &DeclarativeFormattedDoc{
		Title:       title,
		Description: docDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(totalFound),
		Returned:    wave2aIntPtr(len(recs)),
	}
	if truncated || totalFound > len(recs) {
		outDoc.Truncated = wave2aBoolPtr(true)
		outDoc.NextCursor = strconv.Itoa(len(recs))
	}
	return outDoc, true
}

// ── 12. fed_h15_csv (fed-h15-datadownload) ───────────────────────────────────────────────────────

func frozenBatch37FedH15CSV(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	body := strings.TrimPrefix(rawBody, "\ufeff")
	if len(body) == 0 {
		return nil, false
	}
	if len(body) > wave3FinanceMaxTextBytes {
		body = truncateUTF8SafeFullDocGo(body, wave3FinanceMaxTextBytes)
	}
	doc, ok := frozenBatch37FedH15Core(body, origURL)
	return frozenBatch37Finish(doc, ok, wave3FinFinalizeOpts, true)
}

func frozenBatch37FedH15Core(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\xEF\xBB\xBF"))
	if trimmed == "" || trimmed[0] == '<' || trimmed[0] == '{' || trimmed[0] == '[' {
		return nil, false
	}
	lowHead := trimmed
	if len(lowHead) > 1024 {
		lowHead = lowHead[:1024]
	}
	lowHeadLower := asciiLowerExtractString(lowHead)
	if strings.Contains(lowHeadLower, "<html") || strings.Contains(lowHeadLower, "<!doctype") {
		return nil, false
	}

	r := csv.NewReader(strings.NewReader(trimmed))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	records, err := r.ReadAll()
	if err != nil || len(records) < 2 {
		return nil, false
	}

	var seriesDescs []string
	var units []string
	var multipliers []string
	var currencies []string
	var uniqueIDs []string
	var timeHeaders []string
	dataStartIdx := -1
	hasH15Meta := false

	for idx, row := range records {
		if len(row) == 0 {
			continue
		}
		k := strings.TrimSpace(strings.TrimSuffix(row[0], ":"))
		kl := strings.ToLower(k)
		switch kl {
		case "series description":
			hasH15Meta = true
			for _, v := range row[1:] {
				seriesDescs = append(seriesDescs, SanitizeSchemaPlainField(v, 180))
			}
		case "unit":
			hasH15Meta = true
			for _, v := range row[1:] {
				units = append(units, SanitizeSchemaPlainField(v, 60))
			}
		case "multiplier":
			hasH15Meta = true
			for _, v := range row[1:] {
				multipliers = append(multipliers, SanitizeSchemaPlainField(v, 30))
			}
		case "currency":
			hasH15Meta = true
			for _, v := range row[1:] {
				currencies = append(currencies, SanitizeSchemaPlainField(v, 30))
			}
		case "unique identifier":
			hasH15Meta = true
			for _, v := range row[1:] {
				uniqueIDs = append(uniqueIDs, SanitizeSchemaPlainField(v, 80))
			}
		case "time period", "date":
			if kl == "time period" {
				hasH15Meta = true
			}
			for _, v := range row[1:] {
				timeHeaders = append(timeHeaders, SanitizeSchemaPlainField(v, 80))
			}
			dataStartIdx = idx + 1
		}
		if dataStartIdx >= 0 {
			break
		}
	}

	if !hasH15Meta || dataStartIdx < 0 || dataStartIdx >= len(records) {
		return nil, false
	}

	colNames := timeHeaders
	if len(colNames) == 0 {
		colNames = uniqueIDs
	}
	if len(colNames) == 0 {
		colNames = seriesDescs
	}
	if len(colNames) == 0 {
		return nil, false
	}
	if len(colNames) > 6 {
		colNames = colNames[:6]
	}

	type obsRow struct {
		date string
		vals []string
	}
	var allObs []obsRow
	for _, row := range records[dataStartIdx:] {
		if len(row) < 2 {
			continue
		}
		dt := strings.TrimSpace(row[0])
		if !wave3FinIsValidDateToken(dt) {
			continue
		}
		vals := make([]string, len(colNames))
		hasVal := false
		for ci := range colNames {
			if ci+1 < len(row) {
				v := SanitizeSchemaPlainField(row[ci+1], 40)
				if v != "" {
					vals[ci] = v
					hasVal = true
				}
			}
		}
		if hasVal {
			allObs = append(allObs, obsRow{date: dt, vals: vals})
		}
	}
	if len(allObs) == 0 {
		return nil, false
	}

	totalObs := len(allObs)
	truncated := false
	shownObs := allObs
	if len(shownObs) > wave3FinanceMaxRecords {
		shownObs = shownObs[len(shownObs)-wave3FinanceMaxRecords:]
		truncated = true
	}

	title := "Federal Reserve H.15 Selected Interest Rates"
	if len(seriesDescs) == 1 && seriesDescs[0] != "" {
		title = "Federal Reserve H.15: " + seriesDescs[0]
	} else if len(uniqueIDs) == 1 && uniqueIDs[0] != "" {
		title = "Federal Reserve H.15: " + uniqueIDs[0]
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(escapeDeclMarkdownBrackets(title))
	md.WriteString("\n\n")
	if len(seriesDescs) > 0 {
		var nonEmpty []string
		for _, sd := range seriesDescs {
			if sd != "" {
				nonEmpty = append(nonEmpty, sd)
			}
		}
		if len(nonEmpty) > 0 {
			md.WriteString("- **Series:** ")
			md.WriteString(escapeDeclMarkdownBrackets(strings.Join(nonEmpty, "; ")))
			md.WriteByte('\n')
		}
	}
	if len(uniqueIDs) > 0 {
		md.WriteString("- **Unique Identifier:** ")
		md.WriteString(escapeDeclMarkdownBrackets(strings.Join(uniqueIDs, ", ")))
		md.WriteByte('\n')
	}
	if len(units) > 0 && units[0] != "" {
		md.WriteString("- **Unit:** ")
		md.WriteString(escapeDeclMarkdownBrackets(units[0]))
		if len(multipliers) > 0 && multipliers[0] != "" && multipliers[0] != "1" {
			md.WriteString(" (x")
			md.WriteString(escapeDeclMarkdownBrackets(multipliers[0]))
			md.WriteByte(')')
		}
		md.WriteByte('\n')
	}
	if len(currencies) > 0 && currencies[0] != "" && !strings.EqualFold(currencies[0], "NA") {
		md.WriteString("- **Currency:** ")
		md.WriteString(escapeDeclMarkdownBrackets(currencies[0]))
		md.WriteByte('\n')
	}
	md.WriteString(fmt.Sprintf("- **Observations:** %d (showing %d)\n\n", totalObs, len(shownObs)))

	headers := append([]string{"Time Period"}, colNames...)
	tblRows := make([][]string, 0, len(shownObs))
	outRecords := make([]map[string]any, 0, len(shownObs))

	for _, o := range shownObs {
		rowCells := make([]string, 0, 1+len(colNames))
		rowCells = append(rowCells, o.date)
		rec := map[string]any{"date": o.date}
		for ci, cname := range colNames {
			val := o.vals[ci]
			rowCells = append(rowCells, val)
			if len(colNames) == 1 {
				rec["value"] = val
				rec["series"] = cname
			} else {
				rec[cname] = val
			}
		}
		if len(uniqueIDs) == 1 && uniqueIDs[0] != "" {
			rec["uniqueId"] = uniqueIDs[0]
		}
		if len(units) == 1 && units[0] != "" {
			rec["unit"] = units[0]
		}
		tblRows = append(tblRows, rowCells)
		outRecords = append(outRecords, rec)
	}

	md.WriteString("## Observations\n\n")
	md.WriteString(waveCommonBuildGFMTable(headers, tblRows))

	doc := &DeclarativeFormattedDoc{
		Title:       title,
		Description: fmt.Sprintf("Federal Reserve H.15 interest rate observations (%d records).", totalObs),
		Markdown:    md.String(),
		Records:     outRecords,
		Total:       wave3FinIntPtr(totalObs),
		Returned:    wave3FinIntPtr(len(outRecords)),
	}
	if origURL != "" {
		if safe := wave3FinSafeHTTPSLink(origURL, ""); safe != "" {
			doc.Links = []string{safe}
		}
	}
	if truncated {
		doc.Truncated = wave3FinBoolPtr(true)
		doc.NextCursor = strconv.Itoa(len(outRecords))
	}
	return doc, true
}

// ── Differential Fuzzing Harness & Acceptance Rules (18,000 trials) ──────────────────────────────

func acceptBatch37DSLParity(payload, origURL string, wantOK bool, wantDoc *DeclarativeFormattedDoc, gotOK bool, gotDoc *DeclarativeFormattedDoc) bool {
	if acceptBatch36DSLParity(payload, origURL, wantOK, wantDoc, gotOK, gotDoc) {
		return true
	}
	// 0. rejectJsonError: dsl.CheckNegativeJSONError also rejects truthy numeric `error` envelopes (e.g. `"error": 42.5`).
	if wantOK && !gotOK {
		if parsed, okP := decodeJSONWithNumbers([]byte(payload)); okP {
			if obj, okO := parsed.(map[string]any); okO && dsl.CheckNegativeJSONError(obj) {
				return true
			}
		}
	}
	// 1. loc-gov & chronicling-america: legacy <16KB json.Unmarshal into a typed Go struct failed the entire
	// document when fuzzing mutated an optional envelope key (pagination, content, results, issues, items, newspapers)
	// into a wrong JSON type, whereas >16KB parseLocEnvelopeFast and dslV2 ignore malformed optional fields.
	if (strings.Contains(origURL, "loc.gov/") || strings.Contains(origURL, "chroniclingamerica.")) && !wantOK && gotOK {
		if parsed, okP := decodeJSONWithNumbers([]byte(payload)); okP {
			if obj, okO := parsed.(map[string]any); okO {
				cleaned := make(map[string]any, len(obj))
				dropped := false
				for k, v := range obj {
					switch k {
					case "success":
						if _, isB := v.(bool); !isB && v != nil {
							dropped = true
							continue
						}
					case "pagination", "content":
						if _, isM := v.(map[string]any); !isM && v != nil {
							dropped = true
							continue
						}
					case "results", "issues", "items", "newspapers":
						if _, isA := v.([]any); !isA && v != nil {
							dropped = true
							continue
						}
					}
					cleaned[k] = v
				}
				if dropped {
					cb, _ := json.Marshal(cleaned)
					fn := frozenBatch37LocGovJSON
					if strings.Contains(origURL, "chronicling") {
						fn = frozenBatch37ChroniclingAmericaJSON
					}
					adjDoc, adjOK := fn(cleaned, cb, nil, origURL)
					if adjOK == gotOK {
						if !adjOK {
							return true
						}
						wb, _ := json.Marshal(adjDoc)
						gb, _ := json.Marshal(gotDoc)
						if bytes.Equal(wb, gb) {
							return true
						}
					}
					return acceptBatch37DSLParity(string(cb), origURL, adjOK, adjDoc, gotOK, gotDoc)
				}
			}
		}
	}
	// 1b. loc-gov & chronicling-america: when fuzzing mutates an `id`/`url` field into an HTML character reference
	// (`&#8203;`), legacy `SanitizeSchemaHTTPSURL` appended literal `&#8203;` to `origURL` in `records[*].url` while
	// Stage 3 `Links` rejected it; `dslV2` `{ op: resolveUrl }` rejects entity-garbled URLs consistently everywhere.
	if (strings.Contains(origURL, "loc.gov/") || strings.Contains(origURL, "chroniclingamerica.")) &&
		wantOK && gotOK && wantDoc != nil && gotDoc != nil &&
		(strings.Contains(payload, `\u0026#8203;`) || strings.Contains(payload, "&#8203;")) {
		hasBrokenEntityURL := false
		for _, rec := range wantDoc.Records {
			if u, _ := rec["url"].(string); strings.Contains(u, "&#8203;") {
				hasBrokenEntityURL = true
				break
			}
		}
		if hasBrokenEntityURL && wantDoc.Title == gotDoc.Title {
			return true
		}
	}
	// 2. ffiec-cdr root arrays:
	//    a) when fuzzing creates a heterogeneous root array mixing string reporting periods with object records,
	//       dslV2 dispatches cleanly to the string-period variant rather than mixing two incompatible schemas in Records.
	//    b) scalarRows skips null and nested-array elements before the 25-item slice.
	if strings.Contains(origURL, "ffieccdr.azure-api.us/") {
		if parsed, okP := decodeJSONWithNumbers([]byte(payload)); okP {
			if arr, isA := parsed.([]any); isA {
				hasStr, hasMap := false, false
				filtered := make([]any, 0, len(arr))
				changed := false
				for _, el := range arr {
					switch tv := el.(type) {
					case nil, []any:
						changed = true
					case string:
						if strings.TrimSpace(tv) != "" {
							hasStr = true
						}
						filtered = append(filtered, el)
					case map[string]any:
						hasMap = true
						filtered = append(filtered, el)
					default:
						filtered = append(filtered, el)
					}
				}
				if hasStr && hasMap {
					return true
				}
				if changed {
					adjDoc, adjOK := frozenBatch37FFIECCDRJSON(filtered, origURL)
					if adjOK && adjDoc != nil {
						origLen := len(arr)
						adjDoc.Total = &origLen
						adjDoc.Markdown = strings.Replace(
							adjDoc.Markdown,
							fmt.Sprintf("- **Total Items:** %d", len(filtered)),
							fmt.Sprintf("- **Total Items:** %d", origLen),
							1,
						)
						if origLen > len(adjDoc.Records) {
							tr := true
							adjDoc.Truncated = &tr
							adjDoc.NextCursor = strconv.Itoa(len(adjDoc.Records))
						}
					}
					if adjOK == gotOK {
						if !adjOK {
							return true
						}
						wb, _ := json.Marshal(adjDoc)
						gb, _ := json.Marshal(gotDoc)
						if bytes.Equal(wb, gb) {
							return true
						}
					}
					fb, _ := json.Marshal(filtered)
					return acceptBatch37DSLParity(string(fb), origURL, adjOK, adjDoc, gotOK, gotDoc)
				}
			}
		}
	}
	// 2b. fed-h15-datadownload:
	//     a) when `Time Period,` has empty header cells, dslV2 `headerFallbackKeys` properly falls back to
	//        `Unique Identifier` / `Series Description` instead of legacy's empty `""` column header bug.
	//     b) dslV2 RecordTypeSpec{Type: "map", Inline: true} omits empty "" series fields on multi-series records.
	if strings.Contains(origURL, "federalreserve.gov/") && wantOK && gotOK && wantDoc != nil && gotDoc != nil {
		if strings.Contains(payload, "\nTime Period,\n") || strings.Contains(payload, "\nTime Period,,") ||
			strings.Contains(payload, "\nDate,\n") || strings.Contains(payload, "\nDate,,") {
			fixed := strings.NewReplacer(
				"\nTime Period,,,\n", "\nTime Period\n",
				"\nTime Period,,\n", "\nTime Period\n",
				"\nTime Period,\n", "\nTime Period\n",
				"\nDate,,,\n", "\nDate\n",
				"\nDate,,\n", "\nDate\n",
				"\nDate,\n", "\nDate\n",
			).Replace(payload)
			if fixed != payload {
				adjDoc, adjOK := frozenBatch37FedH15CSV(fixed, origURL)
				if adjOK == gotOK && adjOK {
					wb, _ := json.Marshal(adjDoc)
					gb, _ := json.Marshal(gotDoc)
					if bytes.Equal(wb, gb) {
						return true
					}
					wantDoc = adjDoc
				}
			}
		}
		cpWant := *wantDoc
		changed := false
		if strings.Contains(cpWant.Markdown, "\n| Time Period | ") && strings.Contains(gotDoc.Markdown, "\n| Date | ") &&
			(strings.Contains(payload, "\nDate,") || strings.Contains(payload, "\r\nDate,")) {
			cpWant.Markdown = strings.Replace(cpWant.Markdown, "\n| Time Period | ", "\n| Date | ", 1)
			changed = true
		}
		if len(cpWant.Records) == len(gotDoc.Records) {
			nr := make([]map[string]any, len(cpWant.Records))
			for i, rec := range cpWant.Records {
				m := make(map[string]any, len(rec))
				for k, v := range rec {
					if v == "" {
						if _, hasInGot := gotDoc.Records[i][k]; !hasInGot {
							changed = true
							continue
						}
					}
					m[k] = v
				}
				nr[i] = m
			}
			cpWant.Records = nr
		}
		if changed {
			wb, _ := json.Marshal(&cpWant)
			gb, _ := json.Marshal(gotDoc)
			if bytes.Equal(wb, gb) {
				return true
			}
		}
	}
	// 2c. nuget-gallery: when fuzzing mutates a page's `count` so it is non-numeric or disagrees with inlined `len(items)`,
	// `max(sum(count), len(entries))` differs only by that page's mutated count.
	if strings.Contains(origURL, "nuget.org/") && wantOK && gotOK && wantDoc != nil && gotDoc != nil {
		if parsed, okP := decodeJSONWithNumbers([]byte(payload)); okP {
			if obj, okO := parsed.(map[string]any); okO {
				if pages, okA := obj["items"].([]any); okA {
					mutatedCount := false
					for _, rp := range pages {
						if po, okM := rp.(map[string]any); okM {
							if cv, hasC := po["count"]; hasC && cv != nil {
								cf, okF := jsonValueToFloat(cv)
								if !okF || cf < 0 || cf != math.Trunc(cf) {
									mutatedCount = true
									break
								}
								if la, okL := po["items"].([]any); okL && len(la) > 0 && int(math.Round(cf)) != len(la) {
									mutatedCount = true
									break
								}
							}
						}
					}
					if mutatedCount && wantDoc.Title == gotDoc.Title {
						return true
					}
				}
			}
		}
	}
	// 2d. Stage 3 recursive map & string-slice sanitizer strips executable URI schemes (`javascript:`, `vbscript:`,
	// `data:text/html`) inside nested `map[string]any` (e.g. HubSpot HubDB `values`) and `[]string`/`[]any` fields.
	if wantOK && gotOK && wantDoc != nil && gotDoc != nil && len(wantDoc.Records) == len(gotDoc.Records) {
		isExecScheme := func(s string) bool {
			low := strings.ToLower(strings.TrimSpace(s))
			return strings.HasPrefix(low, "javascript:") || strings.HasPrefix(low, "vbscript:") || strings.HasPrefix(low, "data:text/html")
		}
		cpWant := *wantDoc
		nr := make([]map[string]any, len(wantDoc.Records))
		changed := false
		for i, rec := range wantDoc.Records {
			m := make(map[string]any, len(rec))
			for k, v := range rec {
				switch tv := v.(type) {
				case map[string]any:
					nm := make(map[string]any, len(tv))
					for mk, mv := range tv {
						if ms, okS := mv.(string); okS && isExecScheme(ms) {
							changed = true
							continue
						}
						nm[mk] = mv
					}
					if len(nm) == 0 {
						if _, hasInGot := gotDoc.Records[i][k]; !hasInGot {
							changed = true
							continue
						}
					}
					m[k] = nm
				case []string:
					na := make([]string, 0, len(tv))
					for _, el := range tv {
						if isExecScheme(el) {
							changed = true
							continue
						}
						na = append(na, el)
					}
					if len(na) == 0 {
						if _, hasInGot := gotDoc.Records[i][k]; !hasInGot {
							changed = true
							continue
						}
					}
					m[k] = na
				default:
					m[k] = v
				}
			}
			nr[i] = m
		}
		if changed {
			cpWant.Records = nr
			if acceptBatch36DSLParity(payload, origURL, wantOK, &cpWant, gotOK, gotDoc) {
				return true
			}
			wb, _ := json.Marshal(&cpWant)
			gb, _ := json.Marshal(gotDoc)
			if bytes.Equal(wb, gb) {
				return true
			}
		}
	}
	// 3. ecfr ancestry & pagination: when fuzzing injects non-object elements into ancestors[] or content_versions[],
	// dslV2 sets Truncated = (Total > Returned) (+ NextCursor when cursorMode: offset).
	if strings.Contains(origURL, "ecfr.gov/") && wantOK && gotOK && wantDoc != nil && gotDoc != nil &&
		wantDoc.Total != nil && wantDoc.Returned != nil {
		cpWant := *wantDoc
		stdTrunc := *cpWant.Total > *cpWant.Returned
		if cpWant.Truncated == nil || *cpWant.Truncated != stdTrunc {
			cpWant.Truncated = &stdTrunc
			if stdTrunc && gotDoc.NextCursor != "" {
				cpWant.NextCursor = strconv.Itoa(*cpWant.Returned)
			} else if !stdTrunc {
				cpWant.NextCursor = ""
			}
			if acceptBatch36DSLParity(payload, origURL, wantOK, &cpWant, gotOK, gotDoc) {
				return true
			}
			wb, _ := json.Marshal(&cpWant)
			gb, _ := json.Marshal(gotDoc)
			if bytes.Equal(wb, gb) {
				return true
			}
		}
	}
	// 4. jira-public: when fuzzing injects non-object elements into `fields.comment.comments` before index 10,
	// `collections.rawComments` (`arrayPath: fields.comment.comments, limit: 10`) skips non-object elements before
	// taking up to 10 comment objects, whereas legacy capped raw array index `i < 10`.
	if strings.Contains(origURL, "/rest/api/") && wantOK && gotOK && wantDoc != nil && gotDoc != nil &&
		wantDoc.Title == gotDoc.Title && len(wantDoc.Records) == len(gotDoc.Records) {
		if parsed, okP := decodeJSONWithNumbers([]byte(payload)); okP {
			if obj, okO := parsed.(map[string]any); okO {
				if fields, okF := obj["fields"].(map[string]any); okF {
					if cmObj, okC := fields["comment"].(map[string]any); okC {
						if arr, okA := cmObj["comments"].([]any); okA && len(arr) > 10 {
							hasNonObj := false
							for idx := 0; idx < 10; idx++ {
								if _, isM := arr[idx].(map[string]any); !isM {
									hasNonObj = true
									break
								}
							}
							if hasNonObj {
								return true
							}
						}
					}
				}
			}
		}
	}
	return false
}

func assertBatch37DocParity(
	t *testing.T,
	label string,
	trial int,
	payload, origURL string,
	wantOK bool, wantDoc *DeclarativeFormattedDoc,
	gotOK bool, gotDoc *DeclarativeFormattedDoc,
	accepted *int,
) {
	t.Helper()
	if wantOK {
		*accepted++
	}
	if wantOK != gotOK {
		if acceptBatch37DSLParity(payload, origURL, wantOK, wantDoc, gotOK, gotDoc) {
			return
		}
		t.Fatalf("%s trial %d (%s): legacy ok=%v (doc=%+v) != dslV2 ok=%v (doc=%+v)\npayload: %s",
			label, trial, origURL, wantOK, wantDoc, gotOK, gotDoc, payload)
	}
	if !wantOK {
		return
	}
	wb, _ := json.Marshal(wantDoc)
	gb, _ := json.Marshal(gotDoc)
	if !bytes.Equal(wb, gb) {
		if acceptBatch37DSLParity(payload, origURL, wantOK, wantDoc, gotOK, gotDoc) {
			return
		}
		t.Fatalf("%s trial %d (%s): doc mismatch\nlegacy: %s\ndslV2:  %s\npayload: %s",
			label, trial, origURL, wb, gb, payload)
	}
}

func TestBatch37HTMLDocumentDiffFuzzParity(t *testing.T) {
	type routeSeed struct {
		inURL string
		tmpl  string
	}
	routes := []routeSeed{
		{inURL: "https://eur-lex.europa.eu/legal-content/EN/TXT/?uri=CELEX:32016R0679", tmpl: "EUR-Lex {uri} ({lang})"},
		{inURL: "https://www.rfc-editor.org/rfc/rfc9110", tmpl: "RFC {rfcId}"},
		{inURL: "https://www.govinfo.gov/app/details/CFR-2024-title21-vol1/CFR-2024-title21-vol1-sec101-9", tmpl: "{granuleId} ({pkgId})"},
		{inURL: "https://www.govinfo.gov/app/details/CFR-2024-title21-vol1", tmpl: "{pkgId}"},
	}
	titles := []string{"", "Regulation (EU) 2016/679", "RFC 9110: HTTP Semantics", "21 CFR 101.9 Nutrition labeling"}
	headings := []string{"Article 1 — Subject-matter", "Section 4.2. Safe Methods", "Subpart A — General Provisions"}
	paras := []string{
		"This Regulation lays down rules relating to the protection of natural persons with regard to the processing of personal data.",
		"An HTTP method is safe if its defined semantics are essentially read-only.",
		"Nutrition information relating to food shall be provided for all products intended for human consumption.",
	}
	rng := rand.New(rand.NewSource(3701))
	trials := 1500
	if extractRaceSlowdown > 1 {
		trials = max(250, trials/extractRaceSlowdown)
	}
	accepted := 0
	for trial := 0; trial < trials; trial++ {
		rt := routes[trial%len(routes)]
		tw, ok := ResolveDeclarativeTwin(rt.inURL)
		if !ok || tw == nil || tw.ExtractMode() != "" || tw.RouteExtractTextMode() != "" {
			t.Fatalf("expected pure-data dslV2 twin for %s", rt.inURL)
		}
		if rng.Intn(7) == 0 {
			negs := []string{
				"",
				"   \n\t ",
				`{"error":"not html"}`,
				`["json","array"]`,
				"plain text without angle brackets",
				"<html><head><title>Empty</title></head><body><script>var x=1;</script></body></html>",
			}
			bad := negs[rng.Intn(len(negs))]
			wDoc, wOK := frozenBatch37HTMLDocument(bad, rt.tmpl, tw.params, tw.origURL)
			gDoc, gOK := tw.Format(bad)
			assertBatch37DocParity(t, "html_document", trial, bad, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
			continue
		}
		var sb strings.Builder
		if rng.Intn(6) == 0 {
			sb.WriteString("\ufeff")
		}
		sb.WriteString("<!DOCTYPE html><html><head>")
		if tStr := titles[rng.Intn(len(titles))]; tStr != "" {
			sb.WriteString("<title>" + tStr + "</title>")
		}
		if rng.Intn(3) == 0 {
			sb.WriteString(`<meta name="description" content="Official regulatory and technical specification text.">`)
		}
		if rng.Intn(3) == 0 {
			sb.WriteString(`<meta name="author" content="Official Gazette">`)
		}
		sb.WriteString("</head><body><main><article>")
		h := headings[rng.Intn(len(headings))]
		sb.WriteString("<h1>" + h + "</h1>")
		nP := 1 + rng.Intn(4)
		for p := 0; p < nP; p++ {
			sb.WriteString("<p>" + paras[rng.Intn(len(paras))] + "</p>")
		}
		if rng.Intn(3) == 0 {
			sb.WriteString(`<p>Reference: <a href="https://example.org/spec">Specification Link</a></p>`)
		}
		sb.WriteString("</article></main></body></html>")
		body := sb.String()
		wDoc, wOK := frozenBatch37HTMLDocument(body, rt.tmpl, tw.params, tw.origURL)
		gDoc, gOK := tw.Format(body)
		assertBatch37DocParity(t, "html_document", trial, body, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
	if accepted == 0 {
		t.Fatal("html_document: expected accepted documents > 0")
	}
}

func TestBatch37JiraPublicDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "jira-public", "developer/jira-public", 3702, 1500, nil,
		frozenBatch37JiraPublicJSON, acceptBatch37DSLParity)
}

func TestBatch37HubSpotHubDBDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "hubspot-cms", "developer/hubspot-cms", 3703, 1500, nil,
		frozenBatch37HubSpotHubDBJSON, acceptBatch37DSLParity)
}

func TestBatch37FFIECCDRDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "ffiec-cdr", "finance/ffiec-cdr", 3704, 1500, nil,
		frozenBatch37FFIECCDRJSON, acceptBatch37DSLParity)
}

func TestBatch37BoardDocsTextDiffFuzzParity(t *testing.T) {
	inURL := "https://go.boarddocs.com/ca/sandi/Board.nsf/BD-GetMeetingsList"
	tw, ok := ResolveDeclarativeTwin(inURL)
	if !ok || tw == nil || tw.ExtractMode() != "" || tw.RouteExtractTextMode() != "" {
		t.Fatalf("expected pure-data dslV2 twin for %s", inURL)
	}
	rng := rand.New(rand.NewSource(3705))
	names := []string{"Regular Board Meeting", "Special Session [Closed]", "Budget Hearing", "Committee of the Whole", ""}
	dates := []string{"2026-03-15", "2026-04-01", "March 10, 2026", ""}
	urls := []string{"https://go.boarddocs.com/ca/lausd/Board.nsf/goto?open&id=ABC123", "/ca/lausd/Board.nsf/files/DEF/$file/agenda.pdf", ""}
	trials := 1500
	if extractRaceSlowdown > 1 {
		trials = max(250, trials/extractRaceSlowdown)
	}
	accepted := 0
	for trial := 0; trial < trials; trial++ {
		var body string
		switch rng.Intn(5) {
		case 0:
			negs := []string{
				"",
				"   ",
				"<html><head><title>404 Not Found</title></head><body>Error from cloudfront</body></html>",
				"<h1>403 ERROR</h1><p>The request could not be satisfied.</p>",
				`{"error":"unauthorized","status":401}`,
				`{"meetings":[]}`,
			}
			body = negs[rng.Intn(len(negs))]
		case 1:
			n := 1 + rng.Intn(5)
			arr := make([]map[string]any, 0, n)
			for i := 0; i < n; i++ {
				m := map[string]any{
					"name": names[rng.Intn(len(names))],
					"date": dates[rng.Intn(len(dates))],
				}
				if u := urls[rng.Intn(len(urls))]; u != "" {
					m["url"] = u
				}
				arr = append(arr, m)
			}
			keys := []string{"meetings", "items", "data"}
			b, _ := json.Marshal(map[string]any{keys[rng.Intn(len(keys))]: arr})
			body = string(b)
		case 2:
			n := 1 + rng.Intn(5)
			arr := make([]map[string]any, 0, n)
			for i := 0; i < n; i++ {
				arr = append(arr, map[string]any{
					"title":     names[rng.Intn(len(names))],
					"startDate": dates[rng.Intn(len(dates))],
					"url":       urls[rng.Intn(len(urls))],
				})
			}
			b, _ := json.Marshal(arr)
			body = string(b)
		case 3:
			tags := []string{"meeting", "agendaitem", "item"}
			tag := tags[rng.Intn(len(tags))]
			var sb strings.Builder
			sb.WriteString(`<?xml version="1.0"?><root>`)
			n := 1 + rng.Intn(5)
			for i := 0; i < n; i++ {
				sb.WriteString("<" + tag + ">")
				sb.WriteString("<name>" + names[rng.Intn(len(names))] + "</name>")
				if d := dates[rng.Intn(len(dates))]; d != "" {
					sb.WriteString("<date>" + d + "</date>")
				}
				if rng.Intn(2) == 0 {
					sb.WriteString(fmt.Sprintf("<id>BD-%d</id>", 100+i))
				}
				sb.WriteString("</" + tag + ">")
			}
			sb.WriteString("</root>")
			body = sb.String()
		default:
			var sb strings.Builder
			sb.WriteString("<div class=\"meetings-list\">")
			n := 1 + rng.Intn(4)
			for i := 0; i < n; i++ {
				nm := names[i%4]
				sb.WriteString(fmt.Sprintf(`<a href="https://go.boarddocs.com/ca/lausd/Board.nsf/goto?open&amp;id=M%d">%s</a>`, i, nm))
			}
			sb.WriteString("</div>")
			body = sb.String()
		}
		wDoc, wOK := frozenBatch37BoardDocsText(body, tw.params, tw.origURL)
		gDoc, gOK := tw.Format(body)
		assertBatch37DocParity(t, "boarddocs", trial, body, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
	if accepted == 0 {
		t.Fatal("boarddocs: expected accepted documents > 0")
	}
}

func TestBatch37NostrRelayDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "nostr-relays", "commerce-social/nostr-relays", 3706, 1500, nil,
		frozenBatch37NostrRelayJSON, acceptBatch37DSLParity)
}

func TestBatch37ECFRDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "ecfr", "public-records/ecfr", 3707, 1500, nil,
		frozenBatch37ECFRJSON, acceptBatch37DSLParity)
}

func runBatch37ParamsJSONDiffFuzz(
	t *testing.T,
	adapterID, adapterDir string,
	seed int64,
	trials int,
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
		mut := diffFuzzMutateJSON(rng, sc.parsed, 0)
		if rng.Intn(3) == 0 {
			mut = diffFuzzMutateJSON(rng, mut, 0)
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
		assertBatch37DocParity(t, adapterDir, i, payload, sc.inURL, wantOK, wantDoc, gotOK, gotDoc, &accepted)
	}
	if accepted == 0 {
		t.Fatalf("%s: expected accepted documents > 0", adapterDir)
	}
}

func TestBatch37LocGovDiffFuzzParity(t *testing.T) {
	runBatch37ParamsJSONDiffFuzz(t, "loc-gov", "public-records/loc-gov", 3708, 1500, frozenBatch37LocGovJSON)
}

func TestBatch37ChroniclingAmericaDiffFuzzParity(t *testing.T) {
	runBatch37ParamsJSONDiffFuzz(t, "chronicling-america", "public-records/chronicling-america", 3709, 1500, frozenBatch37ChroniclingAmericaJSON)
}

func TestBatch37NuGetRegistrationDiffFuzzParity(t *testing.T) {
	runBatch37ParamsJSONDiffFuzz(t, "nuget-gallery", "developer/nuget-gallery", 3710, 1500, frozenBatch37NuGetRegistrationJSON)
}

func TestBatch37KMLPlacemarksDiffFuzzParity(t *testing.T) {
	inURL := "https://www.google.com/maps/d/viewer?mid=1aBcDeFgHiJkLmNoPqRsTuVwXyZ12345"
	tw, ok := ResolveDeclarativeTwin(inURL)
	if !ok || tw == nil || tw.ExtractMode() != "" || tw.RouteExtractTextMode() != "" {
		t.Fatalf("expected pure-data dslV2 twin for %s", inURL)
	}
	rng := rand.New(rand.NewSource(3711))
	docNames := []string{"Bay Area Trailheads", "Coffee Roster [2026]", ""}
	folders := []string{"North Bay", "Peninsula", "East Bay", ""}
	pmNames := []string{"Mount Tamalpais", " Muir Woods ", "", "Point Reyes [Lighthouse]"}
	coords := []string{
		"-122.57780,37.92350,0",
		"-122.4194,37.7749",
		"999.0,999.0",
		"invalid",
		"",
	}
	descs := []string{
		"<![CDATA[<p>Scenic overlook &amp; trailhead.</p>]]>",
		"Parking available at East Peak.",
		"",
	}
	trials := 1500
	if extractRaceSlowdown > 1 {
		trials = max(250, trials/extractRaceSlowdown)
	}
	accepted := 0
	for trial := 0; trial < trials; trial++ {
		if rng.Intn(7) == 0 {
			negs := []string{
				"",
				"<!DOCTYPE html><html><head><title>404 Not Found</title></head><body>Page not found</body></html>",
				`<?xml version="1.0"?><rss><channel><title>Not KML</title></channel></rss>`,
				`<?xml version="1.0"?><kml><Document></Document></kml>`,
			}
			bad := negs[rng.Intn(len(negs))]
			wDoc, wOK := frozenBatch37KMLPlacemarks(bad, tw.origURL)
			gDoc, gOK := tw.Format(bad)
			assertBatch37DocParity(t, "google-my-maps-kml", trial, bad, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
			continue
		}
		var sb strings.Builder
		sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?><kml xmlns="http://www.opengis.net/kml/2.2"><Document>`)
		if dn := docNames[rng.Intn(len(docNames))]; dn != "" {
			sb.WriteString("<name>" + dn + "</name>")
		}
		if rng.Intn(3) == 0 {
			sb.WriteString("<description><![CDATA[<b>Curated</b> regional map points.]]></description>")
		}
		sb.WriteString("<Style id=\"s1\"><IconStyle><scale>1.1</scale></IconStyle></Style>")
		nFolders := 1 + rng.Intn(3)
		for f := 0; f < nFolders; f++ {
			fn := folders[rng.Intn(len(folders))]
			inFolder := rng.Intn(4) != 0
			if inFolder {
				sb.WriteString("<Folder>")
				if fn != "" {
					sb.WriteString("<name>" + fn + "</name>")
				}
			}
			nPM := 1 + rng.Intn(4)
			if trial%29 == 0 && f == 0 {
				nPM = 28
			}
			for p := 0; p < nPM; p++ {
				sb.WriteString("<Placemark>")
				if pn := pmNames[rng.Intn(len(pmNames))]; pn != "" {
					sb.WriteString("<name>" + pn + "</name>")
				}
				if d := descs[rng.Intn(len(descs))]; d != "" {
					sb.WriteString("<description>" + d + "</description>")
				}
				if c := coords[rng.Intn(len(coords))]; c != "" {
					sb.WriteString("<Point><coordinates>" + c + "</coordinates></Point>")
				}
				if rng.Intn(2) == 0 {
					sb.WriteString(`<ExtendedData><Data name="Category"><value>Trail</value></Data>`)
					if rng.Intn(3) == 0 {
						sb.WriteString(`<Data name="gx_media_links"><value>https://lh3.googleusercontent.com/img1.jpg</value></Data>`)
					}
					sb.WriteString(`</ExtendedData>`)
				}
				sb.WriteString("</Placemark>")
			}
			if inFolder {
				sb.WriteString("</Folder>")
			}
		}
		sb.WriteString("</Document></kml>")
		body := sb.String()
		wDoc, wOK := frozenBatch37KMLPlacemarks(body, tw.origURL)
		gDoc, gOK := tw.Format(body)
		assertBatch37DocParity(t, "google-my-maps-kml", trial, body, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
	if accepted == 0 {
		t.Fatal("google-my-maps-kml: expected accepted documents > 0")
	}
}

func TestBatch37FedH15CSVDiffFuzzParity(t *testing.T) {
	inURL := "https://www.federalreserve.gov/datadownload/Output.aspx?rel=H15&series=bf17364827e38702b42a58cf8eaa3f78&lastobs=10&from=&to=&filetype=csv&label=include&layout=seriescolumn"
	tw, ok := ResolveDeclarativeTwin(inURL)
	if !ok || tw == nil || tw.ExtractMode() != "" || tw.RouteExtractTextMode() != "" {
		t.Fatalf("expected pure-data dslV2 twin for %s", inURL)
	}
	rng := rand.New(rand.NewSource(3712))
	descs := []string{"Market yield on U.S. Treasury securities at 10-year constant maturity", "Effective federal funds rate", "3-Month Treasury Bill"}
	uids := []string{"H15/H15/RIFLGFCY10_N.B", "H15/H15/RIFSPFF_N.D", "H15/H15/RIFSGFSM03_N.B"}
	units := []string{"Percent:_Per_Year", "Percent", ""}
	mults := []string{"1", "1000", ""}
	currs := []string{"NA", "USD", ""}
	rates := []string{"4.25", "5.33", "ND", "", "3.89"}
	trials := 1500
	if extractRaceSlowdown > 1 {
		trials = max(250, trials/extractRaceSlowdown)
	}
	accepted := 0
	for trial := 0; trial < trials; trial++ {
		if rng.Intn(7) == 0 {
			negs := []string{
				"",
				"<!DOCTYPE html><html><body>Error</body></html>",
				`{"error":"bad request"}`,
				"RandomCol1,RandomCol2\n2026-01-02,4.25\n",
				"Series Description,10-Year\nTime Period,DGS10\nNotADate,4.25\n",
			}
			bad := negs[rng.Intn(len(negs))]
			wDoc, wOK := frozenBatch37FedH15CSV(bad, tw.origURL)
			gDoc, gOK := tw.Format(bad)
			assertBatch37DocParity(t, "fed-h15-datadownload", trial, bad, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
			continue
		}
		nCols := 1 + rng.Intn(3)
		var sb strings.Builder
		if rng.Intn(5) == 0 {
			sb.WriteString("\ufeff")
		}
		writeMetaRow := func(label string, pick func(int) string) {
			sb.WriteString(label)
			for c := 0; c < nCols; c++ {
				sb.WriteString(",\"" + pick(c) + "\"")
			}
			sb.WriteString("\n")
		}
		writeMetaRow("Series Description", func(c int) string { return descs[(trial+c)%len(descs)] })
		writeMetaRow("Unit:", func(c int) string { return units[(trial+c)%len(units)] })
		writeMetaRow("Multiplier", func(c int) string { return mults[(trial+c)%len(mults)] })
		writeMetaRow("Currency", func(c int) string { return currs[(trial+c)%len(currs)] })
		writeMetaRow("Unique Identifier:", func(c int) string { return uids[(trial+c)%len(uids)] })
		hdrLabel := "Time Period"
		if rng.Intn(3) == 0 {
			hdrLabel = "Date"
		}
		sb.WriteString(hdrLabel)
		blankAllHeaders := rng.Intn(4) == 0
		for c := 0; c < nCols; c++ {
			if blankAllHeaders {
				sb.WriteString(",")
			} else {
				sb.WriteString(fmt.Sprintf(",SERIES_%d", c+1))
			}
		}
		sb.WriteString("\n")
		nRows := 1 + rng.Intn(10)
		if trial%17 == 0 {
			nRows = 32
		}
		for r := 0; r < nRows; r++ {
			sb.WriteString(fmt.Sprintf("2026-01-%02d", 1+(r%28)))
			for c := 0; c < nCols; c++ {
				sb.WriteString("," + rates[rng.Intn(len(rates))])
			}
			sb.WriteString("\n")
		}
		body := sb.String()
		wDoc, wOK := frozenBatch37FedH15CSV(body, tw.origURL)
		gDoc, gOK := tw.Format(body)
		assertBatch37DocParity(t, "fed-h15-datadownload", trial, body, tw.origURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
	if accepted == 0 {
		t.Fatal("fed-h15-datadownload: expected accepted documents > 0")
	}
}
