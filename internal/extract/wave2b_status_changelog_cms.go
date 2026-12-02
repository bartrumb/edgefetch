package extract

import (
	"strconv"
	"strings"
	"time"
)

const (
	wave2bStatusCMSMaxRecords   = 25
	wave2bStatusCMSMaxHTMLBytes = 512 * 1024
)

var (
	reWave2bHubSpotZeroPageID = newLazyRegexp(`"page_id"\s*:\s*0\b|\bpage_id\s*:\s*0\b`)
	reWave2bBeamerIDAttr      = newLazyRegexp(`(?i)data-description-id\s*=`)
)

func formatWave2bStatusChangelogCMSJSONMode(mode string, parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch mode {
	case "status_page_pack":
		return formatStatusPagePackJSON(parsed, origURL)
	case "changelog_roadmap_json":
		return formatChangelogRoadmapJSON(parsed, origURL)
	case "headless_cms_doc":
		return formatHeadlessCMSDoc(parsed, origURL)
	case "hubspot_hubdb_json":
		return formatHubSpotHubDBJSON(parsed, origURL)
	default:
		return nil, false
	}
}

func runWave2bStatusChangelogCMSHTMLMode(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || ctx.rawHTML == "" {
		return nil
	}
	var res *DeclarativePostFetchResult
	switch mode {
	case "status_page_pack_html":
		res = runStatusPagePackHTML(ctx, extractorID)
	case "changelog_roadmap_html":
		res = runChangelogRoadmapHTML(ctx, extractorID)
	case "headless_cms_html":
		res = runHeadlessCMSHTML(ctx, extractorID)
	case "hubspot_cms_html":
		res = runHubSpotCMSHTML(ctx, extractorID)
	default:
		return nil
	}
	if res != nil && (isHelpCenterExactErrorHeading(res.Title) || waveCommonIsNegativeTitle(res.Title, &wave2bHelpCenterNegShellOpts.Title)) {
		return nil
	}
	return res
}

// -----------------------------------------------------------------------------
// #56 status-page-pack (Instatus, Better Stack, Status.io, Cachet)
// -----------------------------------------------------------------------------

func formatStatusPagePackJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, okObj := parsed.(map[string]any)
	if !okObj || waveCommonIsJSONError(obj, &wave2bJSONErrorOpts) {
		return nil, false
	}

	// 1. Better Stack JSON:API (`/index.json`)
	if dataObj, okData := obj["data"].(map[string]any); okData {
		if strings.EqualFold(jsonScalarToString(dataObj["type"]), "status_page") {
			return formatBetterStackStatusJSON(obj, dataObj, origURL)
		}
		// Cachet `/api/v1/status` (`{ "data": { "status": "...", "message": "..." } }`)
		if jsonScalarToString(dataObj["status"]) != "" || jsonScalarToString(dataObj["message"]) != "" {
			return formatCachetStatusSummaryJSON(dataObj, origURL)
		}
	}

	// 2. Status.io (`/1.0/status/{id}`) — reject if error present or result missing
	if resObj, okRes := obj["result"].(map[string]any); okRes {
		if _, hasOverall := resObj["status_overall"]; hasOverall {
			return formatStatusIOJSON(resObj, origURL)
		}
	}

	// 3. Instatus (`/summary.json`, `/v2/components.json`, `/v2/incidents.json`)
	if _, hasPage := obj["page"].(map[string]any); hasPage {
		return formatInstatusJSON(obj, origURL)
	}
	if _, hasComps := obj["components"].([]any); hasComps {
		return formatInstatusJSON(obj, origURL)
	}
	if _, hasIncs := obj["incidents"].([]any); hasIncs {
		return formatInstatusJSON(obj, origURL)
	}

	// 4. Cachet `/api/v1/components` or `/api/v1/incidents` (`{ meta, data: [...] }`)
	if dataArr, okArr := obj["data"].([]any); okArr {
		return formatCachetListJSON(dataArr, origURL)
	}

	return nil, false
}

func formatInstatusJSON(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var pageName, overallStatus string
	if pageObj, okP := obj["page"].(map[string]any); okP {
		pageName = SanitizeSchemaPlainField(jsonScalarToString(pageObj["name"]), 200)
		overallStatus = SanitizeSchemaPlainField(jsonScalarToString(pageObj["status"]), 64)
	}
	comps, _ := obj["components"].([]any)
	incs, _ := obj["incidents"].([]any)

	if pageName == "" && len(comps) == 0 && len(incs) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var compRows [][]string
	var incRows [][]string
	total := 0

	for _, rawC := range comps {
		cm, okC := rawC.(map[string]any)
		if !okC {
			continue
		}
		cname := SanitizeSchemaPlainField(jsonScalarToString(cm["name"]), 160)
		if cname == "" {
			continue
		}
		total++
		if len(recs) >= wave2bStatusCMSMaxRecords {
			continue
		}
		cstat := SanitizeSchemaPlainField(jsonScalarToString(cm["status"]), 64)
		rec := map[string]any{"type": "component", "name": cname}
		if cid := wave2aPlain(cm["id"], 64); cid != "" {
			rec["id"] = cid
		}
		if cstat != "" {
			rec["status"] = cstat
		}
		if desc := SanitizeSchemaPlainField(jsonScalarToString(cm["description"]), 240); desc != "" {
			rec["description"] = desc
		}
		recs = append(recs, rec)
		compRows = append(compRows, []string{escapeMarkdownBracketsOnlyGo(cname), firstNonEmptyWave2a(cstat, "-")})
	}

	for _, rawI := range incs {
		im, okI := rawI.(map[string]any)
		if !okI {
			continue
		}
		iname := SanitizeSchemaPlainField(jsonScalarToString(im["name"]), 200)
		if iname == "" {
			continue
		}
		total++
		if len(recs) >= wave2bStatusCMSMaxRecords {
			continue
		}
		istat := SanitizeSchemaPlainField(jsonScalarToString(im["status"]), 64)
		impact := SanitizeSchemaPlainField(jsonScalarToString(im["impact"]), 64)
		started := normalizeISODateWave2a(firstNonEmptyWave2a(jsonScalarToString(im["started"]), jsonScalarToString(im["createdAt"])))
		rec := map[string]any{"type": "incident", "name": iname}
		if iid := wave2aPlain(im["id"], 64); iid != "" {
			rec["id"] = iid
		}
		if istat != "" {
			rec["status"] = istat
		}
		if impact != "" {
			rec["impact"] = impact
		}
		if started != "" {
			rec["startedAt"] = started
		}
		recs = append(recs, rec)
		incRows = append(incRows, []string{escapeMarkdownBracketsOnlyGo(iname), firstNonEmptyWave2a(istat, "-"), firstNonEmptyWave2a(impact, "-"), firstNonEmptyWave2a(started, "-")})
	}

	if pageName == "" && len(recs) == 0 {
		return nil, false
	}

	title := pageName
	if title == "" {
		title = ExtractSlugTitleFromURL(origURL)
	}
	if title == "" {
		return nil, false
	}

	var mdParts []string
	mdParts = append(mdParts, "# "+escapeMarkdownBracketsOnlyGo(title))
	if overallStatus != "" {
		mdParts = append(mdParts, "- **Status**: "+overallStatus)
	}
	if len(compRows) > 0 {
		mdParts = append(mdParts, "## Components\n\n"+formatMarkdownTable([]string{"Component", "Status"}, compRows))
	}
	if len(incRows) > 0 {
		mdParts = append(mdParts, "## Incidents\n\n"+formatMarkdownTable([]string{"Incident", "Status", "Impact", "Started"}, incRows))
	}
	if overallStatus != "" && len(recs) == 0 {
		recs = append(recs, map[string]any{"type": "status_summary", "name": title, "status": overallStatus})
		total = 1
	}

	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(mdParts, "\n\n"),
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

func formatBetterStackStatusJSON(root, dataObj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	attrs, okA := dataObj["attributes"].(map[string]any)
	if !okA {
		return nil, false
	}
	company := SanitizeSchemaPlainField(jsonScalarToString(attrs["company_name"]), 200)
	if company == "" {
		return nil, false
	}
	aggState := SanitizeSchemaPlainField(jsonScalarToString(attrs["aggregate_state"]), 64)
	updatedAt := normalizeISODateWave2a(jsonScalarToString(attrs["updated_at"]))

	included, _ := root["included"].([]any)
	var recs []map[string]any
	var compRows [][]string
	var repRows [][]string
	total := 0

	for _, rawInc := range included {
		incMap, okM := rawInc.(map[string]any)
		if !okM {
			continue
		}
		typ := strings.ToLower(jsonScalarToString(incMap["type"]))
		incAttrs, okIA := incMap["attributes"].(map[string]any)
		if !okIA {
			continue
		}
		switch typ {
		case "status_page_resource":
			rname := SanitizeSchemaPlainField(jsonScalarToString(incAttrs["public_name"]), 160)
			if rname == "" {
				continue
			}
			total++
			if len(recs) >= wave2bStatusCMSMaxRecords {
				continue
			}
			rstat := SanitizeSchemaPlainField(jsonScalarToString(incAttrs["status"]), 64)
			rec := map[string]any{"type": "resource", "name": rname}
			if rid := wave2aPlain(incMap["id"], 64); rid != "" {
				rec["id"] = rid
			}
			if rstat != "" {
				rec["status"] = rstat
			}
			if avail, okAv := jsonValueToFloat(incAttrs["availability"]); okAv && avail >= 0 && avail <= 1 {
				rec["availability"] = avail
			}
			recs = append(recs, rec)
			compRows = append(compRows, []string{escapeMarkdownBracketsOnlyGo(rname), firstNonEmptyWave2a(rstat, "-")})
		case "status_report":
			rtitle := SanitizeSchemaPlainField(jsonScalarToString(incAttrs["title"]), 200)
			if rtitle == "" {
				continue
			}
			total++
			if len(recs) >= wave2bStatusCMSMaxRecords {
				continue
			}
			rstate := SanitizeSchemaPlainField(jsonScalarToString(incAttrs["aggregate_state"]), 64)
			startsAt := normalizeISODateWave2a(jsonScalarToString(incAttrs["starts_at"]))
			rec := map[string]any{"type": "report", "title": rtitle}
			if rid := wave2aPlain(incMap["id"], 64); rid != "" {
				rec["id"] = rid
			}
			if rstate != "" {
				rec["state"] = rstate
			}
			if startsAt != "" {
				rec["startedAt"] = startsAt
			}
			recs = append(recs, rec)
			repRows = append(repRows, []string{escapeMarkdownBracketsOnlyGo(rtitle), firstNonEmptyWave2a(rstate, "-"), firstNonEmptyWave2a(startsAt, "-")})
		}
	}

	if len(recs) == 0 && aggState != "" {
		recs = append(recs, map[string]any{"type": "status_page", "name": company, "status": aggState})
		total = 1
	}

	var mdParts []string
	mdParts = append(mdParts, "# "+escapeMarkdownBracketsOnlyGo(company)+" Status")
	var bullets []string
	if aggState != "" {
		bullets = append(bullets, "- **Aggregate State**: "+aggState)
	}
	if updatedAt != "" {
		bullets = append(bullets, "- **Updated**: "+updatedAt)
	}
	if len(bullets) > 0 {
		mdParts = append(mdParts, strings.Join(bullets, "\n"))
	}
	if len(compRows) > 0 {
		mdParts = append(mdParts, "## Resources\n\n"+formatMarkdownTable([]string{"Resource", "Status"}, compRows))
	}
	if len(repRows) > 0 {
		mdParts = append(mdParts, "## Status Reports\n\n"+formatMarkdownTable([]string{"Report", "State", "Started"}, repRows))
	}

	doc := &DeclarativeFormattedDoc{
		Title:         company,
		PublishedTime: updatedAt,
		Markdown:      strings.Join(mdParts, "\n\n"),
		Records:       recs,
		Total:         wave2aIntPtr(total),
		Returned:      wave2aIntPtr(len(recs)),
		Truncated:     wave2aBoolPtr(total > len(recs)),
	}
	if total > len(recs) {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	_ = origURL
	return doc, true
}

func formatStatusIOJSON(resObj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	overall, _ := resObj["status_overall"].(map[string]any)
	overallStatus := SanitizeSchemaPlainField(jsonScalarToString(overall["status"]), 64)
	updatedAt := normalizeISODateWave2a(jsonScalarToString(overall["updated"]))

	comps, _ := resObj["status"].([]any)
	incs, _ := resObj["incidents"].([]any)
	if overallStatus == "" && len(comps) == 0 && len(incs) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var compRows [][]string
	var incRows [][]string
	total := 0

	for _, rawC := range comps {
		cm, okC := rawC.(map[string]any)
		if !okC {
			continue
		}
		cname := SanitizeSchemaPlainField(jsonScalarToString(cm["name"]), 160)
		if cname == "" {
			continue
		}
		total++
		if len(recs) >= wave2bStatusCMSMaxRecords {
			continue
		}
		cstat := SanitizeSchemaPlainField(jsonScalarToString(cm["status"]), 64)
		rec := map[string]any{"type": "component", "name": cname}
		if cid := wave2aPlain(cm["id"], 64); cid != "" {
			rec["id"] = cid
		}
		if cstat != "" {
			rec["status"] = cstat
		}
		if code, okCode := jsonValueToFloat(cm["status_code"]); okCode && code >= 0 {
			rec["statusCode"] = int(code)
		}
		recs = append(recs, rec)
		compRows = append(compRows, []string{escapeMarkdownBracketsOnlyGo(cname), firstNonEmptyWave2a(cstat, "-")})
	}

	for _, rawI := range incs {
		im, okI := rawI.(map[string]any)
		if !okI {
			continue
		}
		iname := SanitizeSchemaPlainField(jsonScalarToString(im["name"]), 200)
		if iname == "" {
			continue
		}
		total++
		if len(recs) >= wave2bStatusCMSMaxRecords {
			continue
		}
		rec := map[string]any{"type": "incident", "name": iname}
		if iid := wave2aPlain(im["_id"], 64); iid != "" {
			rec["id"] = iid
		}
		if dt := normalizeISODateWave2a(jsonScalarToString(im["datetime_open"])); dt != "" {
			rec["startedAt"] = dt
		}
		recs = append(recs, rec)
		incRows = append(incRows, []string{escapeMarkdownBracketsOnlyGo(iname)})
	}

	title := ExtractSlugTitleFromURL(origURL)
	if title == "" {
		title = "Status.io"
	} else {
		title = title + " Status"
	}
	var mdParts []string
	mdParts = append(mdParts, "# "+escapeMarkdownBracketsOnlyGo(title))
	var bullets []string
	if overallStatus != "" {
		bullets = append(bullets, "- **Overall Status**: "+overallStatus)
	}
	if updatedAt != "" {
		bullets = append(bullets, "- **Updated**: "+updatedAt)
	}
	if len(bullets) > 0 {
		mdParts = append(mdParts, strings.Join(bullets, "\n"))
	}
	if len(compRows) > 0 {
		mdParts = append(mdParts, "## Components\n\n"+formatMarkdownTable([]string{"Component", "Status"}, compRows))
	}
	if len(incRows) > 0 {
		mdParts = append(mdParts, "## Incidents\n\n"+formatMarkdownTable([]string{"Incident"}, incRows))
	}

	doc := &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: updatedAt,
		Markdown:      strings.Join(mdParts, "\n\n"),
		Records:       recs,
		Total:         wave2aIntPtr(total),
		Returned:      wave2aIntPtr(len(recs)),
		Truncated:     wave2aBoolPtr(total > len(recs)),
	}
	if total > len(recs) {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func formatCachetStatusSummaryJSON(dataObj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	statusStr := SanitizeSchemaPlainField(jsonScalarToString(dataObj["status"]), 64)
	msg := SanitizeSchemaPlainField(jsonScalarToString(dataObj["message"]), 280)
	if statusStr == "" && msg == "" {
		return nil, false
	}
	title := ExtractSlugTitleFromURL(origURL)
	if title == "" {
		title = "Cachet Status"
	}
	var mdParts []string
	mdParts = append(mdParts, "# "+escapeMarkdownBracketsOnlyGo(title))
	var bullets []string
	if statusStr != "" {
		bullets = append(bullets, "- **Status**: "+statusStr)
	}
	if msg != "" {
		bullets = append(bullets, "- **Message**: "+escapeMarkdownBracketsOnlyGo(msg))
	}
	mdParts = append(mdParts, strings.Join(bullets, "\n"))
	rec := map[string]any{"type": "status_summary"}
	if statusStr != "" {
		rec["status"] = statusStr
	}
	if msg != "" {
		rec["message"] = msg
	}
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: strings.Join(mdParts, "\n\n"),
		Records:  []map[string]any{rec},
	}, true
}

func formatCachetListJSON(items []any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var recs []map[string]any
	var rows [][]string
	isIncidentList := false
	total := 0

	for _, raw := range items {
		m, okM := raw.(map[string]any)
		if !okM {
			continue
		}
		name := SanitizeSchemaPlainField(jsonScalarToString(m["name"]), 200)
		if name == "" {
			continue
		}
		_, hasHuman := m["human_status"]
		_, hasResolved := m["is_resolved"]
		_, hasStatusName := m["status_name"]
		if !hasHuman && !hasResolved && !hasStatusName {
			continue
		}
		if hasHuman || hasResolved {
			isIncidentList = true
		}
		total++
		if len(recs) >= wave2bStatusCMSMaxRecords {
			continue
		}
		statLabel := SanitizeSchemaPlainField(firstNonEmptyWave2a(jsonScalarToString(m["status_name"]), jsonScalarToString(m["human_status"])), 64)
		updated := normalizeCommunityDate(firstNonEmptyWave2a(jsonScalarToString(m["updated_at"]), jsonScalarToString(m["occurred_at"]), jsonScalarToString(m["created_at"])))
		rec := map[string]any{"name": name}
		if isIncidentList {
			rec["type"] = "incident"
		} else {
			rec["type"] = "component"
		}
		if idStr := wave2aPlain(m["id"], 40); idStr != "" {
			rec["id"] = idStr
		}
		if statLabel != "" {
			rec["status"] = statLabel
		}
		if updated != "" {
			rec["updatedAt"] = updated
		}
		recs = append(recs, rec)
		rows = append(rows, []string{escapeMarkdownBracketsOnlyGo(name), firstNonEmptyWave2a(statLabel, "-"), firstNonEmptyWave2a(updated, "-")})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := ExtractSlugTitleFromURL(origURL)
	if title == "" {
		title = "Status Components"
		if isIncidentList {
			title = "Status Incidents"
		}
	}
	heading := "Components"
	if isIncidentList {
		heading = "Incidents"
	}
	md := "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n## " + heading + "\n\n" + formatMarkdownTable([]string{"Name", "Status", "Updated"}, rows)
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

// statusPagePackFingerprintsLower are platform-owned markers (skin classes, status-page asset paths, platform
// element ids, "Powered by" footer links) taken from live captures of the pack's declared hosts and pinned by
// testdata/status_page_pack_*.html (TestStatusPagePackHTMLLiveCaptureFingerprints). A bare brand mention or
// outbound link (e.g. a README sponsor link to betterstack.com on a packagist.org package page), an og:title
// naming the brand, or the word "status" is never enough: universal engines see arbitrary hosts.
var statusPagePackFingerprintsLower = []string{
	// Instatus (deno.instatus.com, status.instatus.com): `<div class="skin skin-instatus">` page root and the
	// footer `href="https://instatus.com/?utm_source=status-page&amp;utm_medium=powered-by"`.
	"skin-instatus",
	"instatus.com/?utm_source=status-page",
	// Better Stack (status.betterstack.com, status.raycast.com): status-page asset path on the platform CDN and
	// the `status-page__` BEM namespace.
	"incidents.betterstack.com/assets/status_pages",
	"status-page__",
	// Status.io (status.gitlab.com): `//static.status.io/public/statuspage/...` assets and `statusio_*` element ids.
	"static.status.io/",
	"statusio_",
	// Cachet (demo.cachethq.io and self-hosted installs): footer `Powered by <a href="https://cachethq.io" ...>`.
	`powered by <a href="https://cachethq.io`,
}

// hasStatusPagePackFingerprint reports whether probe (already byte-capped by the caller) carries a hosted
// status-platform fingerprint. Single linear lowercase pass plus fixed-needle substring scans.
func hasStatusPagePackFingerprint(probe string) bool {
	lower := asciiLowerExtractString(probe)
	for _, fp := range statusPagePackFingerprintsLower {
		if strings.Contains(lower, fp) {
			return true
		}
	}
	return false
}

func runStatusPagePackHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	probe := ctx.rawHTML
	if len(probe) > 150_000 {
		probe = probe[:150_000]
	}
	// Never preempt Atlassian Statuspage (#55)
	if strings.Contains(probe, "cdn.statuspage.io") || strings.Contains(probe, "sp-container") || strings.Contains(probe, "Powered by Statuspage") {
		return nil
	}
	if !hasStatusPagePackFingerprint(probe) {
		return nil
	}
	// Reject Instatus Next.js error boundary or Status.io JSON-in-HTML errors
	if strings.Contains(probe, `id="__next_error__"`) || strings.Contains(probe, "Application error: a client-side exception") {
		return nil
	}
	if ctx.getCommunityNeg() {
		return nil
	}

	cleaned := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2bStatusCMSMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}

	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:site_name"]`, "content"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 240)
	if title == "" {
		return nil
	}

	var recs []map[string]any
	var compRows [][]string
	total := 0
	for _, sel := range []string{".component", ".component-row", ".list-group-item", ".status-page__resource"} {
		for _, el := range doc.Select(sel, 40) {
			cname := SanitizeSchemaPlainField(firstNonEmptyWave2a(el.Text(".name"), el.Text(".component-name"), el.Text("strong"), el.Text("span")), 140)
			if cname == "" {
				continue
			}
			total++
			if len(recs) >= wave2bStatusCMSMaxRecords {
				continue
			}
			cstat := SanitizeSchemaPlainField(firstNonEmptyWave2a(el.Text(".status"), el.Text(".component-status"), el.Text("small")), 64)
			rec := map[string]any{"type": "component", "name": cname}
			if cstat != "" {
				rec["status"] = cstat
			}
			recs = append(recs, rec)
			compRows = append(compRows, []string{escapeMarkdownBracketsOnlyGo(cname), firstNonEmptyWave2a(cstat, "-")})
		}
		if len(recs) > 0 {
			break
		}
	}

	banner := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text(".status-banner"),
		doc.Text(".page-status"),
		doc.Text(".alert"),
		doc.Text("h2"),
	), 200)
	if banner == "" && len(recs) == 0 {
		return nil
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"type": "status_summary", "name": title, "status": banner})
		total = 1
	}

	var mdParts []string
	mdParts = append(mdParts, "# "+escapeMarkdownBracketsOnlyGo(title))
	if banner != "" {
		mdParts = append(mdParts, "- **Status**: "+escapeMarkdownBracketsOnlyGo(banner))
	}
	if len(compRows) > 0 {
		mdParts = append(mdParts, "## Components\n\n"+formatMarkdownTable([]string{"Component", "Status"}, compRows))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(mdParts, "\n\n"),
		Records:     recs,
		Total:       wave2aIntPtr(total),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(total > len(recs)),
	}
}

// -----------------------------------------------------------------------------
// #57 changelog-roadmap-pack (Canny, Productboard, Headway, Beamer, LaunchNotes)
// -----------------------------------------------------------------------------

func formatChangelogRoadmapJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var rawItems []any
	title := ""
	switch tv := parsed.(type) {
	case []any:
		rawItems = tv
	case map[string]any:
		if waveCommonIsJSONError(tv, &wave2bJSONErrorOpts) {
			return nil, false
		}
		title = SanitizeSchemaPlainField(firstNonEmptyWave2a(jsonScalarToString(tv["title"]), jsonScalarToString(tv["name"])), 240)
		for _, k := range []string{"releases", "updates", "entries", "items", "changelogEntries", "posts"} {
			if arr, okA := tv[k].([]any); okA {
				rawItems = arr
				break
			}
		}
	default:
		return nil, false
	}
	if len(rawItems) == 0 {
		return nil, false
	}
	var recs []map[string]any
	var rows [][]string
	total := 0
	for _, item := range rawItems {
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		itTitle := SanitizeSchemaPlainField(firstNonEmptyWave2a(jsonScalarToString(m["title"]), jsonScalarToString(m["name"])), 220)
		if itTitle == "" {
			continue
		}
		total++
		if len(recs) >= wave2bStatusCMSMaxRecords {
			continue
		}
		pub := normalizeCommunityDate(firstNonEmptyWave2a(jsonScalarToString(m["publishedAt"]), jsonScalarToString(m["created"]), jsonScalarToString(m["date"])))
		cat := SanitizeSchemaPlainField(firstNonEmptyWave2a(jsonScalarToString(m["category"]), jsonScalarToString(m["status"])), 80)
		rec := map[string]any{"title": itTitle}
		if pub != "" {
			rec["publishedAt"] = pub
		}
		if cat != "" {
			rec["category"] = cat
		}
		recs = append(recs, rec)
		rows = append(rows, []string{escapeMarkdownBracketsOnlyGo(itTitle), firstNonEmptyWave2a(cat, "-"), firstNonEmptyWave2a(pub, "-")})
	}
	if len(recs) == 0 {
		return nil, false
	}
	if title == "" {
		title = firstNonEmptyWave2a(ExtractSlugTitleFromURL(origURL), "Changelog")
	}
	md := "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n" + formatMarkdownTable([]string{"Release", "Category", "Date"}, rows)
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(total > len(recs)),
	}, true
}

func formatChangelogBeamerHTML(rawBytes []byte, origURL string, htmlToMD func(frag, base string) (string, []string)) (*DeclarativeFormattedDoc, bool) {
	rawHTML := string(rawBytes)
	if len(rawHTML) > wave2bStatusCMSMaxHTMLBytes {
		rawHTML = rawHTML[:wave2bStatusCMSMaxHTMLBytes]
	}
	cleaned := stripScriptsStylesNoscriptDeclHTML(rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2bStatusCMSMaxHTMLBytes)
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
			fTitle = SanitizeSchemaPlainField(firstNonEmptyWave2a(
				f.Text(".featureTitle a"),
				f.Text(".featureTitle"),
			), 240)
		}
		contentEl := f.First(".featureContent")
		var bodyMD string
		if contentEl != nil {
			cHTML := serializeHTMLNodeExcluding(contentEl, map[string]bool{"script": true, "style": true}, nil)
			var cLinks []string
			bodyMD, cLinks = wave2aHTMLToMD(cHTML, origURL, htmlToMD)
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
		if len(recs) >= wave2bStatusCMSMaxRecords {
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
	title := firstNonEmptyWave2a(ExtractSlugTitleFromURL(origURL), "Beamer Changelog")
	md := "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n" + strings.Join(blocks, "\n\n")
	docOut := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md,
		Links:     links,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(total > len(recs)),
	}
	if total > len(recs) {
		docOut.NextCursor = strconv.Itoa(len(recs))
	}
	return docOut, true
}

// sanitizeJSUndefinedOutsideStrings converts JS `:undefined` property values to `:null`
// outside string literals so Canny's `window.__data = {...}` parses as strict JSON.
func sanitizeJSUndefinedOutsideStrings(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	inStr := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			sb.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			sb.WriteByte(c)
			continue
		}
		if c == ':' {
			sb.WriteByte(':')
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
				j++
			}
			if strings.HasPrefix(s[j:], "undefined") {
				after := j + len("undefined")
				if after == len(s) || strings.ContainsRune(",}]\r\n \t", rune(s[after])) {
					sb.WriteString("null")
					i = after - 1
					continue
				}
			}
			continue
		}
		sb.WriteByte(c)
	}
	return sb.String()
}

func runChangelogRoadmapHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	probe := ctx.rawHTML
	if len(probe) > 150_000 {
		probe = probe[:150_000]
	}

	// 1. Beamer: NEVER emit empty `.feature.mockup` skeletons!
	if strings.Contains(probe, "Powered by Beamer") || strings.Contains(probe, "getbeamer.com") ||
		strings.Contains(probe, "feature mockup") ||
		(indexFoldASCIIExtract(probe, "data-description-id") >= 0 && reWave2bBeamerIDAttr.MatchString(probe)) {
		if ctx.getCommunityNeg() {
			return nil
		}
		if formatted, ok := formatChangelogBeamerHTML([]byte(ctx.rawHTML), ctx.baseURL, ctx.htmlToMD); ok && formatted != nil {
			return &DeclarativePostFetchResult{
				ExtractorID: extractorID,
				Title:       formatted.Title,
				Markdown:    formatted.Markdown,
				Links:       formatted.Links,
				Records:     formatted.Records,
				Total:       formatted.Total,
				Returned:    formatted.Returned,
				Truncated:   formatted.Truncated,
				NextCursor:  formatted.NextCursor,
			}
		}
		return nil
	}

	// 2. Canny (`window.__data = {...}` with `:undefined` tolerance)
	if strings.Contains(probe, "window.__data") && (strings.Contains(probe, "changelogEntries") || strings.Contains(probe, "canny.io") || strings.Contains(probe, "roadmapPosts")) {
		if ctx.getCommunityNeg() {
			return nil
		}
		if res := runCannyHTML(ctx, extractorID); res != nil {
			return res
		}
	}

	// 3. Productboard Portal (`window.pbData = {...}`)
	if strings.Contains(probe, "window.pbData") || strings.Contains(probe, "portalCards") {
		if ctx.getCommunityNeg() {
			return nil
		}
		if res := runProductboardHTML(ctx, extractorID); res != nil {
			return res
		}
	}

	// 4. Headway (`schema.org/BlogPosting` + `.changelogItem`)
	if strings.Contains(probe, "changelogItem") && (strings.Contains(probe, "BlogPosting") || strings.Contains(probe, "headwayapp")) {
		if ctx.getCommunityNeg() {
			return nil
		}
		if res := runHeadwayHTML(ctx, extractorID); res != nil {
			return res
		}
	}

	// 5. LaunchNotes (`Built with LaunchNotes` / `.release.announcement`)
	if strings.Contains(probe, "Built with LaunchNotes") || strings.Contains(probe, "release announcement") || strings.Contains(probe, "launchnotes") {
		if ctx.getCommunityNeg() {
			return nil
		}
		if res := runLaunchNotesHTML(ctx, extractorID); res != nil {
			return res
		}
	}

	return nil
}

func runCannyHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	idx := strings.Index(ctx.rawHTML, "window.__data")
	if idx < 0 {
		return nil
	}
	tail := ctx.rawHTML[idx:]
	braceRel := strings.IndexByte(tail, '{')
	if braceRel < 0 || braceRel > 64 {
		return nil
	}
	rawObj, _, ok := ExtractBalancedJSONAt(tail, braceRel, 512*1024)
	if !ok {
		return nil
	}
	cleanJSON := sanitizeJSUndefinedOutsideStrings(rawObj)
	parsed, okP := decodeJSONWithNumbers([]byte(cleanJSON))
	if !okP {
		return nil
	}
	rootObj, okMap := parsed.(map[string]any)
	if !okMap {
		return nil
	}

	var recs []map[string]any
	var blocks []string
	total := 0

	if clMap, okCL := rootObj["changelogEntries"].(map[string]any); okCL {
		for _, v := range clMap {
			em, okE := v.(map[string]any)
			if !okE {
				continue
			}
			if nf, okNF := em["notFound"].(bool); okNF && nf {
				return nil
			}
			eTitle := SanitizeSchemaPlainField(jsonScalarToString(em["title"]), 240)
			if eTitle == "" {
				continue
			}
			total++
			if len(recs) >= wave2bStatusCMSMaxRecords {
				continue
			}
			pub := normalizeCommunityDate(jsonScalarToString(em["created"]))
			details := SanitizeSchemaPlainField(jsonScalarToString(em["details"]), 600)
			rec := map[string]any{"title": eTitle}
			if eid := wave2aPlain(em["_id"], 64); eid != "" {
				rec["id"] = eid
			}
			if pub != "" {
				rec["publishedAt"] = pub
			}
			if details != "" {
				rec["excerpt"] = SanitizeSchemaPlainField(details, 300)
			}
			recs = append(recs, rec)
			sec := "## " + escapeMarkdownBracketsOnlyGo(eTitle)
			if pub != "" {
				sec += "\n\n- **Published**: " + pub
			}
			if details != "" {
				sec += "\n\n" + details
			}
			blocks = append(blocks, sec)
		}
	}

	if len(recs) == 0 {
		for _, arrKey := range []string{"roadmapPosts", "posts"} {
			if arr, okA := rootObj[arrKey].([]any); okA {
				for _, item := range arr {
					pm, okPM := item.(map[string]any)
					if !okPM {
						continue
					}
					pTitle := SanitizeSchemaPlainField(jsonScalarToString(pm["title"]), 240)
					if pTitle == "" {
						continue
					}
					total++
					if len(recs) >= wave2bStatusCMSMaxRecords {
						continue
					}
					rec := map[string]any{"title": pTitle}
					if stat := wave2aPlain(pm["status"], 64); stat != "" {
						rec["status"] = stat
					}
					recs = append(recs, rec)
					blocks = append(blocks, "- **"+escapeMarkdownBracketsOnlyGo(pTitle)+"**")
				}
			}
		}
	}

	if len(recs) == 0 {
		return nil
	}

	doc := ParseHTMLDoc(stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML), wave2bStatusCMSMaxHTMLBytes)
	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		extractHelpCenterDocTitle(doc),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 240)
	if title == "" {
		title = "Canny Changelog"
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n" + strings.Join(blocks, "\n\n"),
		Records:     recs,
		Total:       wave2aIntPtr(total),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(total > len(recs)),
	}
}

func runProductboardHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	idx := strings.Index(ctx.rawHTML, "window.pbData")
	if idx < 0 {
		return nil
	}
	tail := ctx.rawHTML[idx:]
	braceRel := strings.IndexByte(tail, '{')
	if braceRel < 0 || braceRel > 64 {
		return nil
	}
	rawObj, _, ok := ExtractBalancedJSONAt(tail, braceRel, 512*1024)
	if !ok {
		return nil
	}
	parsed, okP := decodeJSONWithNumbers([]byte(rawObj))
	if !okP {
		return nil
	}
	rootObj, okM := parsed.(map[string]any)
	if !okM {
		return nil
	}

	tabNames := make(map[string]string)
	if tabs, okT := rootObj["portalTabs"].([]any); okT {
		for _, rt := range tabs {
			if tm, okTM := rt.(map[string]any); okTM {
				tid := wave2aPlain(tm["id"], 64)
				tname := SanitizeSchemaPlainField(jsonScalarToString(tm["name"]), 120)
				if tid != "" && tname != "" {
					tabNames[tid] = tname
				}
			}
		}
	}

	cards, okC := rootObj["portalCards"].([]any)
	if !okC || len(cards) == 0 {
		return nil
	}

	var recs []map[string]any
	var rows [][]string
	total := 0
	for _, rc := range cards {
		cm, okCM := rc.(map[string]any)
		if !okCM {
			continue
		}
		cname := SanitizeSchemaPlainField(jsonScalarToString(cm["name"]), 220)
		if cname == "" {
			continue
		}
		total++
		if len(recs) >= wave2bStatusCMSMaxRecords {
			continue
		}
		tabName := tabNames[wave2aPlain(cm["portalTabId"], 64)]
		descMD, _ := wave2aHTMLToMD(jsonScalarToString(cm["description"]), ctx.baseURL, ctx.htmlToMD)
		rec := map[string]any{"title": cname}
		if cid := wave2aPlain(cm["id"], 64); cid != "" {
			rec["id"] = cid
		}
		if tabName != "" {
			rec["tab"] = tabName
		}
		if descMD != "" {
			rec["excerpt"] = SanitizeSchemaPlainField(descMD, 240)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{escapeMarkdownBracketsOnlyGo(cname), firstNonEmptyWave2a(escapeMarkdownBracketsOnlyGo(tabName), "-"), firstNonEmptyWave2a(SanitizeSchemaPlainField(descMD, 160), "-")})
	}
	if len(recs) == 0 {
		return nil
	}

	portalTitle := ""
	if portals, okP := rootObj["portals"].([]any); okP && len(portals) > 0 {
		if p0, okP0 := portals[0].(map[string]any); okP0 {
			portalTitle = SanitizeSchemaPlainField(jsonScalarToString(p0["name"]), 200)
		}
	}
	doc := ParseHTMLDoc(stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML), wave2bStatusCMSMaxHTMLBytes)
	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		portalTitle,
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 240)
	if title == "" {
		title = "Productboard Portal"
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n" + formatMarkdownTable([]string{"Feature", "Tab", "Description"}, rows),
		Records:     recs,
		Total:       wave2aIntPtr(total),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(total > len(recs)),
	}
}

func runHeadwayHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML), wave2bStatusCMSMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	items := doc.Select(".changelogItem", 40)
	if len(items) == 0 {
		return nil
	}

	var recs []map[string]any
	var blocks []string
	var links []string
	seenLinks := make(map[string]bool)
	total := 0

	for _, it := range items {
		iTitle := SanitizeSchemaPlainField(firstNonEmptyWave2a(
			it.Text(`[itemprop="headline"]`),
			it.Text("h2.title"),
			it.Text("h2"),
		), 240)
		if iTitle == "" {
			continue
		}
		total++
		if len(recs) >= wave2bStatusCMSMaxRecords {
			continue
		}
		cat := SanitizeSchemaPlainField(it.Text("h3.category"), 64)
		pub := normalizeCommunityDate(firstNonEmptyWave2a(it.AttrOf("time", "datetime"), it.Text("time")))
		bodyEl := it.First(`[itemprop="articleBody"]`)
		if bodyEl == nil {
			bodyEl = it.First(".content")
		}
		var bodyMD string
		if bodyEl != nil {
			bHTML := serializeHTMLNodeExcluding(bodyEl, map[string]bool{"script": true, "style": true}, nil)
			var bLinks []string
			bodyMD, bLinks = wave2aHTMLToMD(bHTML, ctx.baseURL, ctx.htmlToMD)
			for _, lk := range bLinks {
				appendCommunityLink(&links, seenLinks, lk, ctx.baseURL)
			}
		}
		rec := map[string]any{"title": iTitle}
		if cat != "" {
			rec["category"] = cat
		}
		if pub != "" {
			rec["publishedAt"] = pub
		}
		if bodyMD != "" {
			rec["excerpt"] = SanitizeSchemaPlainField(bodyMD, 300)
		}
		recs = append(recs, rec)

		sec := "## " + escapeMarkdownBracketsOnlyGo(iTitle)
		if cat != "" || pub != "" {
			sec += "\n\n" + strings.TrimSpace(strings.Join([]string{cat, pub}, " · "))
		}
		if bodyMD != "" {
			sec += "\n\n" + strings.TrimSpace(bodyMD)
		}
		blocks = append(blocks, sec)
	}
	if len(recs) == 0 {
		return nil
	}

	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("h1"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 240)
	if title == "" {
		title = "Headway Changelog"
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n" + strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(total),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(total > len(recs)),
	}
}

func runLaunchNotesHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML), wave2bStatusCMSMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	items := doc.Select(".release.announcement", 40)
	if len(items) == 0 {
		return nil
	}

	var recs []map[string]any
	var blocks []string
	var links []string
	seenLinks := make(map[string]bool)
	total := 0

	for _, it := range items {
		iTitle := SanitizeSchemaPlainField(firstNonEmptyWave2a(
			it.Text(".announcement-title-container h2"),
			it.Text("h2"),
		), 240)
		if iTitle == "" {
			continue
		}
		total++
		if len(recs) >= wave2bStatusCMSMaxRecords {
			continue
		}
		pub := normalizeCommunityDate(firstNonEmptyWave2a(
			it.AttrOf(".announcement-date-container time", "datetime"),
			it.AttrOf("time", "datetime"),
			it.Text(".announcement-date-container"),
		))
		excEl := it.First(".announcement-excerpt-container")
		var excMD string
		if excEl != nil {
			eHTML := serializeHTMLNodeExcluding(excEl, map[string]bool{"script": true, "style": true}, nil)
			var eLinks []string
			excMD, eLinks = wave2aHTMLToMD(eHTML, ctx.baseURL, ctx.htmlToMD)
			for _, lk := range eLinks {
				appendCommunityLink(&links, seenLinks, lk, ctx.baseURL)
			}
		}
		rec := map[string]any{"title": iTitle}
		if pub != "" {
			rec["publishedAt"] = pub
		}
		if excMD != "" {
			rec["excerpt"] = SanitizeSchemaPlainField(excMD, 300)
		}
		recs = append(recs, rec)

		sec := "## " + escapeMarkdownBracketsOnlyGo(iTitle)
		if pub != "" {
			sec += "\n\n- **Published**: " + pub
		}
		if excMD != "" {
			sec += "\n\n" + strings.TrimSpace(excMD)
		}
		blocks = append(blocks, sec)
	}
	if len(recs) == 0 {
		return nil
	}

	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 240)
	if title == "" {
		title = "LaunchNotes Releases"
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n" + strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(total),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(total > len(recs)),
	}
}

// -----------------------------------------------------------------------------
// #59 headless-cms-delivery (Sanity, Storyblok, Prismic, Contentful, Builder.io, Strapi)
// STRICT SINGLE-PAGE DOC ONLY — rejects bulk/collection arrays!
// -----------------------------------------------------------------------------

func formatHeadlessCMSDoc(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, okObj := parsed.(map[string]any)
	if !okObj || waveCommonIsJSONError(obj, &wave2bJSONErrorOpts) {
		return nil, false
	}

	// 1. Contentful single Entry (reject sys.type == "Error" or "Array" bulk lists!)
	if sys, okSys := obj["sys"].(map[string]any); okSys {
		sysType := jsonScalarToString(sys["type"])
		if sysType == "Error" || sysType == "Array" {
			return nil, false
		}
		if _, hasItems := obj["items"].([]any); hasItems {
			return nil, false
		}
		if sysType == "Entry" {
			fields, _ := obj["fields"].(map[string]any)
			return buildSingleHeadlessCMSDoc("contentful", wave2aPlain(sys["id"], 120), normalizeISODateWave2a(firstNonEmptyWave2a(jsonScalarToString(sys["updatedAt"]), jsonScalarToString(sys["createdAt"]))), fields, obj, origURL)
		}
	}

	// 2. Storyblok single Story (reject `stories` bulk array!)
	if _, hasStories := obj["stories"].([]any); hasStories {
		return nil, false
	}
	if story, okStory := obj["story"].(map[string]any); okStory {
		content, _ := story["content"].(map[string]any)
		pub := normalizeISODateWave2a(firstNonEmptyWave2a(jsonScalarToString(story["published_at"]), jsonScalarToString(story["created_at"])))
		docID := firstNonEmptyWave2a(wave2aPlain(story["uuid"], 120), wave2aPlain(story["id"], 64))
		return buildSingleHeadlessCMSDoc("storyblok", docID, pub, content, story, origURL)
	}

	// 3. Prismic single document (`results` MUST have len == 1!)
	// Also covers Builder.io list wrapper only when len == 1
	if resArr, okRes := obj["results"].([]any); okRes {
		if len(resArr) != 1 {
			return nil, false
		}
		firstDoc, okF := resArr[0].(map[string]any)
		if !okF {
			return nil, false
		}
		// Prismic document shape
		if _, hasRef := obj["results_size"]; hasRef || firstDoc["first_publication_date"] != nil || firstDoc["uid"] != nil {
			dataMap, _ := firstDoc["data"].(map[string]any)
			pub := normalizeISODateWave2a(firstNonEmptyWave2a(jsonScalarToString(firstDoc["last_publication_date"]), jsonScalarToString(firstDoc["first_publication_date"])))
			return buildSingleHeadlessCMSDoc("prismic", wave2aPlain(firstDoc["id"], 120), pub, dataMap, firstDoc, origURL)
		}
		return nil, false
	}

	// 4. Sanity single-doc GROQ (`result` MUST be a single map[string]any, or 1-element slice)
	if rawResult, hasRes := obj["result"]; hasRes {
		var resDoc map[string]any
		switch tv := rawResult.(type) {
		case map[string]any:
			resDoc = tv
		case []any:
			if len(tv) != 1 {
				return nil, false
			}
			if m0, ok0 := tv[0].(map[string]any); ok0 {
				resDoc = m0
			}
		}
		if resDoc == nil {
			return nil, false
		}
		pub := normalizeISODateWave2a(firstNonEmptyWave2a(jsonScalarToString(resDoc["_updatedAt"]), jsonScalarToString(resDoc["publishedAt"]), jsonScalarToString(resDoc["_createdAt"])))
		return buildSingleHeadlessCMSDoc("sanity", wave2aPlain(resDoc["_id"], 120), pub, resDoc, resDoc, origURL)
	}

	// 5. Builder.io single entry object (`{ id, name, data: {...} }` with id/name/modelId/published at root)
	if jsonScalarToString(obj["id"]) != "" &&
		(jsonScalarToString(obj["modelId"]) != "" || jsonScalarToString(obj["published"]) != "" || jsonScalarToString(obj["lastUpdated"]) != "" || jsonScalarToString(obj["name"]) != "") {
		bFields, _ := obj["data"].(map[string]any)
		if bFields == nil {
			bFields = obj
		}
		pub := normalizeISODateWave2a(firstNonEmptyWave2a(jsonScalarToString(obj["lastUpdated"]), jsonScalarToString(obj["createdDate"])))
		return buildSingleHeadlessCMSDoc("builder-io", wave2aPlain(obj["id"], 120), pub, bFields, obj, origURL)
	}

	// 6. Strapi single document (`data` MUST be an authentic Strapi v4 or v5 map[string]any, NOT GraphQL/arbitrary!)
	if obj["errors"] != nil {
		return nil, false
	}
	if rawData, hasData := obj["data"]; hasData {
		dataMap, okDM := rawData.(map[string]any)
		if !okDM || dataMap == nil {
			return nil, false
		}
		idVal := wave2aPlain(dataMap["id"], 64)
		docIDStr, isDocIDString := dataMap["documentId"].(string)
		hasDocID := isDocIDString && strings.TrimSpace(docIDStr) != ""
		attrs, hasAttrs := dataMap["attributes"].(map[string]any)
		isStrapiV4 := idVal != "" && hasAttrs && attrs != nil
		hasV5Meta := jsonScalarToString(dataMap["createdAt"]) != "" ||
			jsonScalarToString(dataMap["updatedAt"]) != "" ||
			jsonScalarToString(dataMap["publishedAt"]) != "" ||
			jsonScalarToString(dataMap["locale"]) != ""
		isStrapiV5 := hasDocID || (idVal != "" && hasV5Meta)
		if !isStrapiV4 && !isStrapiV5 {
			return nil, false
		}
		docID := firstNonEmptyWave2a(wave2aPlain(dataMap["documentId"], 120), idVal)
		fields := dataMap
		if isStrapiV4 {
			fields = attrs
		}
		pub := normalizeISODateWave2a(firstNonEmptyWave2a(jsonScalarToString(fields["publishedAt"]), jsonScalarToString(fields["updatedAt"]), jsonScalarToString(fields["createdAt"])))
		return buildSingleHeadlessCMSDoc("strapi", docID, pub, fields, dataMap, origURL)
	}

	return nil, false
}

func buildSingleHeadlessCMSDoc(provider, docID, published string, fields, meta map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if fields == nil && meta == nil {
		return nil, false
	}
	if fields == nil {
		fields = meta
	}
	extractTitleFromMap := func(m map[string]any) string {
		if m == nil {
			return ""
		}
		for _, k := range []string{"title", "headline", "name", "heading", "label", "slug"} {
			if v, ok := m[k]; ok && v != nil {
				switch tv := v.(type) {
				case string:
					if s := SanitizeSchemaPlainField(tv, 260); s != "" {
						return s
					}
				case map[string]any:
					if cur := SanitizeSchemaPlainField(jsonScalarToString(tv["current"]), 260); cur != "" {
						return cur
					}
					if txt := SanitizeSchemaPlainField(jsonScalarToString(tv["text"]), 260); txt != "" {
						return txt
					}
				case []any:
					if len(tv) > 0 {
						if m0, ok0 := tv[0].(map[string]any); ok0 {
							if txt := SanitizeSchemaPlainField(jsonScalarToString(m0["text"]), 260); txt != "" {
								return txt
							}
						}
					}
				}
			}
		}
		return ""
	}

	title := firstNonEmptyWave2a(
		extractTitleFromMap(fields),
		extractTitleFromMap(meta),
		ExtractSlugTitleFromURL(origURL),
	)
	if title == "" {
		return nil, false
	}

	var bodyStr string
	for _, bk := range []string{"body", "content", "description", "summary", "text", "markdown", "excerpt"} {
		if v, ok := fields[bk]; ok && v != nil {
			if s, isStr := v.(string); isStr && strings.TrimSpace(s) != "" {
				bodyStr = s
				break
			}
		}
	}
	bodyMD, links := wave2aHTMLToMD(bodyStr, origURL, nil)

	var mdParts []string
	mdParts = append(mdParts, "# "+escapeMarkdownBracketsOnlyGo(title))
	var bullets []string
	bullets = append(bullets, "- **CMS Provider**: "+provider)
	if docID != "" {
		bullets = append(bullets, "- **Document ID**: "+docID)
	}
	if published != "" {
		bullets = append(bullets, "- **Published**: "+published)
	}
	mdParts = append(mdParts, strings.Join(bullets, "\n"))
	if bodyMD != "" {
		mdParts = append(mdParts, strings.TrimSpace(bodyMD))
	}

	rec := map[string]any{
		"provider": provider,
		"title":    title,
	}
	if docID != "" {
		rec["id"] = docID
	}
	if published != "" {
		rec["publishedAt"] = published
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: published,
		Markdown:      strings.Join(mdParts, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func runHeadlessCMSHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	probe := ctx.rawHTML
	if len(probe) > 150_000 {
		probe = probe[:150_000]
	}
	// Gate strictly on Headless CMS vendor markers or direct CMS vendor hosts
	hostLow := strings.ToLower(ctx.host)
	isCMSHost := hostLow == "www.sanity.io" || hostLow == "www.storyblok.com" || hostLow == "prismic.io" ||
		hostLow == "www.builder.io" || hostLow == "strapi.io" || strings.HasSuffix(hostLow, ".sanity.io") ||
		strings.HasSuffix(hostLow, ".storyblok.com") || strings.HasSuffix(hostLow, ".prismic.io")
	hasCMSMarker := strings.Contains(probe, "cdn.sanity.io") ||
		strings.Contains(probe, "apicdn.sanity.io") ||
		strings.Contains(probe, "cdn.builder.io") ||
		strings.Contains(probe, "cdn.contentful.com") ||
		strings.Contains(probe, "cdn.prismic.io") ||
		strings.Contains(probe, "a.storyblok.com")
	if !isCMSHost && !hasCMSMarker {
		return nil
	}
	if ctx.getCommunityNeg() {
		return nil
	}

	// Never leak embedded page keys or tokens! Strip scripts before DOM extraction, and read JSON-LD cleanly.
	ldArticles := extractHelpCenterJSONLDArticles(ctx.rawHTML, "TechArticle", "Article", "BlogPosting", "WebPage")
	var ldTitle, ldDesc, ldAuthor, ldDate, ldBody string
	for _, ld := range ldArticles {
		ldTitle = firstNonEmptyWave2a(ldTitle, SanitizeSchemaPlainField(firstNonEmptyWave2a(jsonScalarToString(ld["headline"]), jsonScalarToString(ld["name"])), 280))
		ldDesc = firstNonEmptyWave2a(ldDesc, SanitizeSchemaPlainField(jsonScalarToString(ld["description"]), 400))
		ldAuthor = firstNonEmptyWave2a(ldAuthor, extractJSONLDAuthorName(ld["author"]))
		ldDate = firstNonEmptyWave2a(ldDate, normalizeISODateWave2a(firstNonEmptyWave2a(jsonScalarToString(ld["dateModified"]), jsonScalarToString(ld["datePublished"]))))
		ldBody = firstNonEmptyWave2a(ldBody, jsonScalarToString(ld["articleBody"]))
	}

	doc := ParseHTMLDoc(stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML), wave2bStatusCMSMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}
	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("main h1"),
		doc.Text("article h1"),
		doc.Text("h1"),
		ldTitle,
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 280)
	if title == "" {
		return nil
	}

	var bodyMD string
	var links []string
	bodyEl := doc.First("article")
	if bodyEl == nil {
		bodyEl = doc.First("main")
	}
	if bodyEl != nil {
		bHTML := serializeHTMLNodeExcluding(bodyEl, map[string]bool{"script": true, "style": true, "nav": true, "aside": true, "footer": true}, nil)
		bodyMD, links = wave2aHTMLToMD(bHTML, ctx.baseURL, ctx.htmlToMD)
	}
	if strings.TrimSpace(bodyMD) == "" && ldBody != "" {
		bodyMD, links = wave2aHTMLToMD(ldBody, ctx.baseURL, ctx.htmlToMD)
	}
	if strings.TrimSpace(bodyMD) == "" && ldDesc != "" {
		bodyMD = ldDesc
	}
	if strings.TrimSpace(bodyMD) == "" {
		return nil
	}

	var mdParts []string
	mdParts = append(mdParts, "# "+escapeMarkdownBracketsOnlyGo(title))
	var bullets []string
	if ldAuthor != "" {
		bullets = append(bullets, "- **Author**: "+escapeMarkdownBracketsOnlyGo(ldAuthor))
	}
	if ldDate != "" {
		bullets = append(bullets, "- **Published**: "+ldDate)
	}
	if len(bullets) > 0 {
		mdParts = append(mdParts, strings.Join(bullets, "\n"))
	}
	mdParts = append(mdParts, strings.TrimSpace(bodyMD))

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   ldDesc,
		Author:        ldAuthor,
		PublishedTime: ldDate,
		Markdown:      strings.Join(mdParts, "\n\n"),
		Links:         links,
	}
}

// -----------------------------------------------------------------------------
// #60 hubspot-cms (Same-origin HubDB JSON + HubSpot CMS HTML)
// -----------------------------------------------------------------------------

func normalizeHubDBTimestamp(v any) string {
	if f, ok := jsonValueToFloat(v); ok && f > 1_000_000_000_000 {
		ms := int64(f)
		return time.UnixMilli(ms).UTC().Format(time.RFC3339)
	}
	return normalizeISODateWave2a(jsonScalarToString(v))
}

func formatHubSpotHubDBJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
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
		updated := normalizeHubDBTimestamp(rm["updatedAt"])
		if updated == "" {
			updated = normalizeHubDBTimestamp(rm["createdAt"])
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
			compactVals := make(map[string]any)
			count := 0
			for vk, vv := range vals {
				if count >= 8 {
					break
				}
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

func runHubSpotCMSHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	probe := ctx.rawHTML
	if len(probe) > 512*1024 {
		probe = probe[:512*1024]
	}
	if !strings.Contains(probe, `content="HubSpot"`) &&
		!strings.Contains(probe, `content='HubSpot'`) &&
		!strings.Contains(probe, "hsVars") &&
		!strings.Contains(probe, "hs_cos_wrapper") &&
		!strings.Contains(probe, "hubspotusercontent") {
		return nil
	}
	if ctx.getCommunityNeg() {
		return nil
	}

	// Reject HubSpot 404s where hsVars has `page_id: 0` alongside empty `<title>` or 404 markers
	headProbe := probe
	if len(headProbe) > 65536 {
		headProbe = headProbe[:65536]
	}
	rawTitle := extractTitleLinearQuick(headProbe)
	if strings.Contains(probe, "page_id") && reWave2bHubSpotZeroPageID.MatchString(probe) && (strings.TrimSpace(rawTitle) == "" || waveCommonIsNegativeTitle(rawTitle, &wave2bHelpCenterNegShellOpts.Title)) {
		return nil
	}

	ldArticles := extractHelpCenterJSONLDArticles(ctx.rawHTML, "Article", "BlogPosting", "WebPage")
	var ldAuthor, ldDate, ldDesc string
	for _, ld := range ldArticles {
		ldAuthor = firstNonEmptyWave2a(ldAuthor, extractJSONLDAuthorName(ld["author"]))
		ldDate = firstNonEmptyWave2a(ldDate, normalizeISODateWave2a(firstNonEmptyWave2a(jsonScalarToString(ld["dateModified"]), jsonScalarToString(ld["datePublished"]))))
		ldDesc = firstNonEmptyWave2a(ldDesc, SanitizeSchemaPlainField(jsonScalarToString(ld["description"]), 400))
	}

	stripped := stripScriptsStylesNoscriptDeclHTML(ctx.rawHTML)
	doc := ParseHTMLDoc(stripped, wave2bStatusCMSMaxHTMLBytes)
	if hasHelpCenterErrorHeadingInDoc(doc) {
		return nil
	}

	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		extractHelpCenterDocTitle(doc),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 280)
	if title == "" {
		return nil
	}

	var bodyEl *HTMLNode
	for _, sel := range []string{"#hs_cos_wrapper_post_body", ".hs-blog-post", "article", "main", ".hs_cos_wrapper_type_rich_text"} {
		if cand := doc.First(sel); cand != nil && !isHelpCenterErrorBodyNode(cand, sel == "main") {
			bodyEl = cand
			break
		}
	}
	if bodyEl == nil {
		return nil
	}
	bHTML := serializeHTMLNodeExcluding(bodyEl, map[string]bool{"script": true, "style": true, "nav": true, "aside": true, "footer": true}, nil)
	bodyMD, links := wave2aHTMLToMD(bHTML, ctx.baseURL, ctx.htmlToMD)
	bodyMD = strings.TrimSpace(bodyMD)
	if bodyMD == "" {
		return nil
	}

	if ldDesc == "" {
		ldDesc = SanitizeSchemaPlainField(doc.AttrOf(`meta[name="description"]`, "content"), 400)
	}

	var mdParts []string
	mdParts = append(mdParts, "# "+escapeMarkdownBracketsOnlyGo(title))
	var bullets []string
	if ldAuthor != "" {
		bullets = append(bullets, "- **Author**: "+escapeMarkdownBracketsOnlyGo(ldAuthor))
	}
	if ldDate != "" {
		bullets = append(bullets, "- **Published**: "+ldDate)
	}
	if len(bullets) > 0 {
		mdParts = append(mdParts, strings.Join(bullets, "\n"))
	}
	mdParts = append(mdParts, bodyMD)

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   ldDesc,
		Author:        ldAuthor,
		PublishedTime: ldDate,
		Markdown:      strings.Join(mdParts, "\n\n"),
		Links:         links,
	}
}
