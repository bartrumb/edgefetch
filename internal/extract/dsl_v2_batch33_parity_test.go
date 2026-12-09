package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// DSL v2 batch 33 parity: frozen copies of the 11 deleted Wave 3 JSON formatters
// (dol_enforcement_json, tmdb_json, farcaster_hub_json, product_hunt_json,
// semantic_scholar_json, unpaywall_json, core_ac_json, nasa_ads_json,
// gs1_us_json, upcitemdb_json, barcodelookup_json), verified against the live
// pure-data dslV2 manifests across 16,500 fixture-seeded differential mutation trials.

func frozenBatch33Finalize(doc *DeclarativeFormattedDoc, ok bool, opts waveFinalizeOpts) (*DeclarativeFormattedDoc, bool) {
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, opts), true
}

func frozenBatch33DOLJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch33FormatDOLJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3K1FinalizeOpts)
}

func frozenBatch33TMDBJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if obj, isObj := parsed.(map[string]any); isObj && waveCommonIsJSONError(obj, &wave3MediaJSONErrOpts) {
		return nil, false
	}
	doc, ok := frozenBatch33FormatTMDBJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3MediaFinalizeOpts)
}

func frozenBatch33FarcasterJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, isObj := parsed.(map[string]any)
	if !isObj || waveCommonIsJSONError(obj, &wave3SocialJSONErrOpts) {
		return nil, false
	}
	doc, ok := frozenBatch33FormatFarcasterJSONCore(obj, origURL)
	return frozenBatch33Finalize(doc, ok, wave3SocialFinalizeOpts)
}

func frozenBatch33ProductHuntJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, isObj := parsed.(map[string]any)
	if !isObj || waveCommonIsJSONError(obj, &wave3SocialJSONErrOpts) {
		return nil, false
	}
	doc, ok := frozenBatch33FormatProductHuntJSONCore(obj, origURL)
	return frozenBatch33Finalize(doc, ok, wave3SocialFinalizeOpts)
}

func frozenBatch33SemanticScholarJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch33FormatSemanticScholarJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3ScholarlyFinalizeOpts)
}

func frozenBatch33UnpaywallJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch33FormatUnpaywallJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3ScholarlyFinalizeOpts)
}

func frozenBatch33CoreACJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch33FormatCoreACJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3ScholarlyFinalizeOpts)
}

func frozenBatch33NASAADSJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch33FormatNASAADSJSONCore(parsed, origURL)
	return frozenBatch33Finalize(doc, ok, wave3ScholarlyFinalizeOpts)
}

func frozenBatch33GS1USJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch33FormatGS1USJSONCore(parsed, nil, origURL)
	return frozenBatch33Finalize(doc, ok, wave3GTINFinalizeOpts)
}

func frozenBatch33UPCItemDBJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch33FormatUPCItemDBJSONCore(parsed, nil, origURL)
	return frozenBatch33Finalize(doc, ok, wave3GTINFinalizeOpts)
}

func frozenBatch33BarcodeLookupJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := frozenBatch33FormatBarcodeLookupJSONCore(parsed, nil, origURL)
	return frozenBatch33Finalize(doc, ok, wave3GTINFinalizeOpts)
}

func acceptBatch33DSLParity(rawJSON, inURL string, wantOK bool, wantDoc *DeclarativeFormattedDoc, gotOK bool, gotDoc *DeclarativeFormattedDoc) bool {
	if acceptBatch32DSLParity(rawJSON, inURL, wantOK, wantDoc, gotOK, gotDoc) {
		return true
	}
	if !wantOK || !gotOK || wantDoc == nil || gotDoc == nil {
		return false
	}
	// Legacy formatters resolved relative `"&#8203;"` URLs against `origURL` (emitting a smuggled
	// `/&#8203;` record URL that `waveCommonFinalizeDoc` then stripped from `doc.Links`), whereas
	// `dslV2` strips invisible smuggling entities before `resolveUrl` and falls back to the canonical
	// HTTPS entity URL (adding that clean canonical URL to both `Records` and `Links`).
	if len(wantDoc.Records) == len(gotDoc.Records) && (strings.Contains(rawJSON, `\u0026#8203;`) || strings.Contains(rawJSON, "&#8203;")) {
		cpWant := *wantDoc
		normRecs := make([]map[string]any, len(cpWant.Records))
		var fallbackLinks []string
		changed := false
		for i, r := range cpWant.Records {
			nr := make(map[string]any, len(r))
			for k, v := range r {
				nr[k] = v
			}
			if i < len(gotDoc.Records) {
				if wu, okW := nr["url"].(string); okW && strings.HasSuffix(wu, "&#8203;") {
					if gu, okG := gotDoc.Records[i]["url"].(string); okG && strings.HasPrefix(gu, "https://") && !strings.Contains(gu, "&#8203;") {
						nr["url"] = gu
						fallbackLinks = append(fallbackLinks, strings.ReplaceAll(gu, " ", "%20"))
						changed = true
					}
				}
			}
			normRecs[i] = nr
		}
		if strings.Contains(cpWant.Markdown, "&#8203;") && !strings.Contains(gotDoc.Markdown, "&#8203;") {
			wantLines := strings.Split(cpWant.Markdown, "\n")
			gotLines := strings.Split(gotDoc.Markdown, "\n")
			if len(wantLines) == len(gotLines) {
				for li := range wantLines {
					if strings.HasPrefix(wantLines[li], "- **Semantic Scholar URL**: ") && strings.HasSuffix(wantLines[li], "&#8203;") &&
						strings.HasPrefix(gotLines[li], "- **Semantic Scholar URL**: https://www.semanticscholar.org/paper/") {
						gu := strings.TrimPrefix(gotLines[li], "- **Semantic Scholar URL**: ")
						wantLines[li] = gotLines[li]
						fallbackLinks = append(fallbackLinks, strings.ReplaceAll(gu, " ", "%20"))
						changed = true
					}
				}
				if changed {
					cpWant.Markdown = strings.Join(wantLines, "\n")
				}
			}
		}
		if changed {
			cpWant.Records = normRecs
			dedupeLinks := func(in []string) []string {
				seen := make(map[string]bool, len(in))
				var out []string
				for _, u := range in {
					if u != "" && !seen[u] {
						seen[u] = true
						out = append(out, u)
					}
				}
				return out
			}
			for _, candidateLinks := range [][]string{
				dedupeLinks(append(append([]string(nil), cpWant.Links...), fallbackLinks...)),
				dedupeLinks(append(append([]string(nil), fallbackLinks...), cpWant.Links...)),
			} {
				tryWant := cpWant
				tryWant.Links = candidateLinks
				if acceptBatch32DSLParity(rawJSON, inURL, wantOK, &tryWant, gotOK, gotDoc) {
					return true
				}
				wb, err1 := json.Marshal(&tryWant)
				gb, err2 := json.Marshal(gotDoc)
				if err1 == nil && err2 == nil && bytes.Equal(wb, gb) {
					return true
				}
			}
		}
	}
	return false
}

func frozenBatch33FormatDOLJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var rawItems []any
	totalCount := 0
	if obj := waveCommonAsMap(parsed); obj != nil {
		if waveCommonIsJSONError(obj, &wave3K1JSONErrOpts) {
			return nil, false
		}
		if d := wave3K1Slice(obj["data"]); d != nil {
			rawItems = d
		} else if r := wave3K1Slice(obj["results"]); r != nil {
			rawItems = r
		} else if len(obj) > 0 {
			rawItems = []any{obj}
		}
		if t, ok := wave3K1FloatVal(obj["count"]); ok && t > 0 {
			totalCount = int(t)
		} else if t, ok := wave3K1FloatVal(obj["total"]); ok && t > 0 {
			totalCount = int(t)
		}
	} else if arr := wave3K1Slice(parsed); arr != nil {
		rawItems = arr
	}
	if len(rawItems) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var latestDate string
	isOSHA := strings.Contains(strings.ToLower(origURL), "/osha/")

	for _, el := range rawItems {
		m := waveCommonAsMap(el)
		if m == nil {
			continue
		}
		caseID := wave3K1Plain(wave3K1FirstNonEmpty(
			wave3K1StringVal(m["case_id"]),
			wave3K1StringVal(m["activity_nr"]),
			wave3K1StringVal(m["inspection_nr"]),
			wave3K1StringVal(m["id"]),
		), 48)
		entity := wave3K1Plain(wave3K1FirstNonEmpty(
			wave3K1StringVal(m["trade_nm"]),
			wave3K1StringVal(m["legal_name"]),
			wave3K1StringVal(m["estab_name"]),
			wave3K1StringVal(m["establishment_name"]),
			wave3K1StringVal(m["name"]),
		), 140)
		city := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["city_nm"]), wave3K1StringVal(m["site_city"]), wave3K1StringVal(m["city"])), 64)
		state := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["st_cd"]), wave3K1StringVal(m["site_state"]), wave3K1StringVal(m["state"])), 16)
		naics := wave3K1Plain(wave3K1FirstNonEmpty(wave3K1StringVal(m["naics_code_description"]), wave3K1StringVal(m["naics_cd"]), wave3K1StringVal(m["naics_code"])), 120)
		dateStr := wave3K1PickISODate(wave3K1FirstNonEmpty(
			wave3K1StringVal(m["findings_end_date"]),
			wave3K1StringVal(m["findings_start_date"]),
			wave3K1StringVal(m["close_case_date"]),
			wave3K1StringVal(m["open_date"]),
			wave3K1StringVal(m["load_dt"]),
		))
		if dateStr != "" && dateStr > latestDate {
			latestDate = dateStr
		}
		if caseID == "" && entity == "" {
			continue
		}
		rec := map[string]any{
			"source": "dol-enforcement",
		}
		if caseID != "" {
			rec["caseId"] = caseID
		}
		if entity != "" {
			rec["entity"] = entity
		}
		if city != "" || state != "" {
			rec["location"] = strings.Trim(city+", "+state, ", ")
		}
		if naics != "" {
			rec["industry"] = naics
		}
		if dateStr != "" {
			rec["date"] = dateStr
		}
		if amt, ok := wave3K1FloatVal(m["bw_atp_amt"]); ok {
			rec["backWagesUsd"] = amt
		}
		if cmp, ok := wave3K1FloatVal(m["cmp_assd_cnt"]); ok {
			rec["civilPenaltyUsd"] = cmp
		}
		if pen, ok := wave3K1FloatVal(m["total_current_penalty"]); ok {
			rec["currentPenaltyUsd"] = pen
		}
		if vcnt, ok := wave3K1FloatVal(m["flsa_violtn_cnt"]); ok {
			rec["flsaViolations"] = int(vcnt)
		}
		if inst, ok := wave3K1FloatVal(m["nr_instances"]); ok {
			rec["instances"] = int(inst)
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}
	if totalCount < len(recs) {
		totalCount = len(recs)
	}
	capped, totalPtr, retPtr, truncPtr := wave3K1CapRecords(recs, totalCount)

	title := "DOL WHD Enforcement Records"
	if isOSHA {
		title = "DOL OSHA Inspection Records"
	}
	if len(capped) == 1 {
		if ent := wave3K1StringVal(capped[0]["entity"]); ent != "" {
			title += ": " + ent
		}
	}

	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(title)
	md.WriteString("\n\n- **Source**: U.S. Department of Labor Open Data API (`apiprod.dol.gov`)\n")
	if latestDate != "" {
		md.WriteString("- **Latest Record Date**: ")
		md.WriteString(latestDate)
		md.WriteByte('\n')
	}
	md.WriteString("\n| Case / Activity | Entity | Location | Date | Penalty / Back Wages |\n|---|---|---|---|---|\n")
	for _, r := range capped {
		amt := "-"
		if bw, ok := wave3K1FloatVal(r["backWagesUsd"]); ok {
			amt = "$" + strconv.FormatFloat(bw, 'f', 2, 64) + " back wages"
		} else if pen, ok := wave3K1FloatVal(r["currentPenaltyUsd"]); ok {
			amt = "$" + strconv.FormatFloat(pen, 'f', 2, 64) + " penalty"
		} else if cmp, ok := wave3K1FloatVal(r["civilPenaltyUsd"]); ok {
			amt = "$" + strconv.FormatFloat(cmp, 'f', 2, 64) + " CMP"
		}
		md.WriteString("| `")
		md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["caseId"]), "-")))
		md.WriteString("` | ")
		md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["entity"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["location"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3K1MDCell(wave3K1FirstNonEmpty(wave3K1StringVal(r["date"]), "-")))
		md.WriteString(" | ")
		md.WriteString(wave3K1MDCell(amt))
		md.WriteString(" |\n")
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   "U.S. Department of Labor enforcement records (" + strconv.Itoa(len(capped)) + " shown).",
		PublishedTime: latestDate,
		Markdown:      md.String(),
		Records:       capped,
		Total:         totalPtr,
		Returned:      retPtr,
		Truncated:     truncPtr,
	}, true
}

func frozenBatch33FormatTMDBJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}

	// Search / list results (`results[]`)
	if results, hasRes := obj["results"].([]any); hasRes {
		if len(results) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, item := range results {
			if len(recs) >= wave3MediaMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			name := wave3MediaFirstNonEmpty(wave3MediaPlain(m["title"], 200), wave3MediaPlain(m["name"], 200))
			if name == "" {
				continue
			}
			idStr := wave3MediaPlain(m["id"], 24)
			mediaType := wave3MediaFirstNonEmpty(wave3MediaPlain(m["media_type"], 32), "item")
			relDate := wave3MediaFirstNonEmpty(wave3MediaPlain(m["release_date"], 32), wave3MediaPlain(m["first_air_date"], 32))
			vote := wave3MediaPlain(m["vote_average"], 16)
			rows = append(rows, []string{
				escapeDeclMarkdownBrackets(name),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(idStr), "-"),
				escapeDeclMarkdownBrackets(mediaType),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(relDate), "-"),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(vote), "-"),
			})
			rec := map[string]any{"title": name}
			if idStr != "" {
				rec["id"] = idStr
			}
			if relDate != "" {
				rec["releaseDate"] = relDate
			}
			if vote != "" {
				rec["voteAverage"] = vote
			}
			recs = append(recs, rec)
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "TMDB Search Results"
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Title", "ID", "Type", "Date", "Rating"}, rows)
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Records:  recs,
		}, true
	}

	title := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["title"], 240), wave3MediaPlain(obj["name"], 240))
	idStr := wave3MediaPlain(obj["id"], 24)
	if title == "" || idStr == "" {
		return nil, false
	}
	origTitle := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["original_title"], 240), wave3MediaPlain(obj["original_name"], 240))
	tagline := wave3MediaPlain(obj["tagline"], 240)
	relDate := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["release_date"], 32), wave3MediaPlain(obj["first_air_date"], 32), wave3MediaPlain(obj["birthday"], 32))
	status := wave3MediaPlain(obj["status"], 64)
	runtime := wave3MediaPlain(obj["runtime"], 24)
	if runtime == "" {
		if ert, okE := obj["episode_run_time"].([]any); okE && len(ert) > 0 {
			runtime = wave3MediaPlain(ert[0], 24)
		}
	}
	seasons := wave3MediaPlain(obj["number_of_seasons"], 16)
	episodes := wave3MediaPlain(obj["number_of_episodes"], 16)
	voteAvg := wave3MediaPlain(obj["vote_average"], 16)
	voteCnt := wave3MediaPlain(obj["vote_count"], 16)
	imdbID := wave3MediaPlain(obj["imdb_id"], 32)
	knownFor := wave3MediaPlain(obj["known_for_department"], 80)
	placeOfBirth := wave3MediaPlain(obj["place_of_birth"], 140)
	overview := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["overview"], 2000), wave3MediaPlain(obj["biography"], 2000))

	var genres []string
	if gArr, okG := obj["genres"].([]any); okG {
		genres = wave3MediaJoinNamesArray(gArr, "name", 10)
	}
	var networks []string
	if nArr, okN := obj["networks"].([]any); okN {
		networks = wave3MediaJoinNamesArray(nArr, "name", 8)
	}

	var bullets []string
	bullets = append(bullets, "- **TMDB ID**: "+escapeDeclMarkdownBrackets(idStr))
	if origTitle != "" && origTitle != title {
		bullets = append(bullets, "- **Original Title**: "+escapeDeclMarkdownBrackets(origTitle))
	}
	if tagline != "" {
		bullets = append(bullets, "- **Tagline**: "+escapeDeclMarkdownBrackets(tagline))
	}
	if relDate != "" {
		bullets = append(bullets, "- **Date**: "+escapeDeclMarkdownBrackets(relDate))
	}
	if runtime != "" {
		bullets = append(bullets, "- **Runtime**: "+escapeDeclMarkdownBrackets(runtime)+" min")
	}
	if seasons != "" {
		bullets = append(bullets, "- **Seasons / Episodes**: "+escapeDeclMarkdownBrackets(seasons)+" / "+wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(episodes), "-"))
	}
	if len(genres) > 0 {
		bullets = append(bullets, "- **Genres**: "+escapeDeclMarkdownBrackets(strings.Join(genres, ", ")))
	}
	if len(networks) > 0 {
		bullets = append(bullets, "- **Networks**: "+escapeDeclMarkdownBrackets(strings.Join(networks, ", ")))
	}
	if voteAvg != "" {
		ratingDisp := voteAvg
		if voteCnt != "" {
			ratingDisp += fmt.Sprintf(" (%s votes)", voteCnt)
		}
		bullets = append(bullets, "- **Rating**: "+escapeDeclMarkdownBrackets(ratingDisp))
	}
	if status != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
	}
	if imdbID != "" {
		bullets = append(bullets, "- **IMDb ID**: "+escapeDeclMarkdownBrackets(imdbID))
	}
	if knownFor != "" {
		bullets = append(bullets, "- **Known For**: "+escapeDeclMarkdownBrackets(knownFor))
	}
	if placeOfBirth != "" {
		bullets = append(bullets, "- **Place of Birth**: "+escapeDeclMarkdownBrackets(placeOfBirth))
	}

	var links []string
	seen := make(map[string]bool)
	if hp := SanitizeSchemaHTTPSURL(wave3MediaStringVal(obj["homepage"]), origURL); hp != "" {
		wave3MediaAddLink(&links, seen, hp, origURL)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
	if overview != "" {
		blocks = append(blocks, "## Overview\n\n"+escapeDeclPlainTextPreservingNewlines(overview))
	}
	if parts, okP := obj["parts"].([]any); okP && len(parts) > 0 {
		var rows [][]string
		for _, rp := range parts {
			if len(rows) >= wave3MediaMaxRecords {
				break
			}
			if pm, okPM := rp.(map[string]any); okPM {
				pt := wave3MediaPlain(pm["title"], 180)
				if pt != "" {
					rows = append(rows, []string{
						escapeDeclMarkdownBrackets(pt),
						wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(wave3MediaPlain(pm["release_date"], 24)), "-"),
						wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(wave3MediaPlain(pm["vote_average"], 16)), "-"),
					})
				}
			}
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Parts\n\n"+formatDeclarativeGFMTable([]string{"Title", "Release Date", "Rating"}, rows))
		}
	}

	rec := map[string]any{
		"id":    idStr,
		"title": title,
	}
	if relDate != "" {
		rec["releaseDate"] = relDate
	}
	if len(genres) > 0 {
		rec["genres"] = genres
	}
	if voteAvg != "" {
		rec["voteAverage"] = voteAvg
	}
	if imdbID != "" {
		rec["imdbId"] = imdbID
	}
	if status != "" {
		rec["status"] = status
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(overview, 260),
		PublishedTime: relDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func frozenBatch33FormatFarcasterTS(raw any) string {
	v, ok := wave3SocialToInt(raw)
	if !ok || v <= 0 {
		return ""
	}
	// Hubble timestamps use Farcaster epoch (seconds since 2021-01-01T00:00:00Z = 1609459200).
	// Fnames / Unix timestamps are already >= 1500000000.
	if v < 1_000_000_000 {
		v += 1609459200
	}
	return wave3SocialFormatEpochUTC(v)
}

func frozenBatch33FormatFarcasterJSONCore(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	// 1. fnames.farcaster.xyz/transfers
	if transfers, ok := obj["transfers"].([]any); ok {
		if len(transfers) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, rawTr := range transfers {
			if len(recs) >= wave3SocialMaxRecords {
				break
			}
			tr, ok := rawTr.(map[string]any)
			if !ok {
				continue
			}
			uname := wave3SocialPlain(tr["username"], 80)
			owner := wave3SocialPlain(tr["owner"], 64)
			toFid := wave3SocialPlain(tr["to"], 32)
			ts := frozenBatch33FormatFarcasterTS(tr["timestamp"])
			id := wave3SocialPlain(tr["id"], 32)
			if uname == "" && toFid == "" {
				continue
			}
			rec := map[string]any{"username": uname}
			if id != "" {
				rec["id"] = id
			}
			if toFid != "" {
				rec["fid"] = toFid
			}
			if owner != "" {
				rec["owner"] = owner
			}
			if ts != "" {
				rec["timestamp"] = ts
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(uname), "-"),
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(toFid), "-"),
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(owner), "-"),
				wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(ts), "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "Farcaster Name Transfers"
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Username", "FID", "Owner", "Timestamp"}, rows)
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Records:  recs,
		}, true
	}

	// 2. Hubble messages[] or single Message object (data + hash)
	var messages []any
	if arr, ok := obj["messages"].([]any); ok {
		messages = arr
	} else if _, hasData := obj["data"].(map[string]any); hasData {
		messages = []any{obj}
	}
	if len(messages) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, rawMsg := range messages {
		if len(recs) >= wave3SocialMaxRecords {
			break
		}
		msg, ok := rawMsg.(map[string]any)
		if !ok {
			continue
		}
		data, _ := msg["data"].(map[string]any)
		if data == nil {
			continue
		}
		hash := wave3SocialPlain(msg["hash"], 80)
		fid := wave3SocialPlain(data["fid"], 32)
		msgType := wave3SocialPlain(data["type"], 64)
		ts := frozenBatch33FormatFarcasterTS(data["timestamp"])

		var text, fieldType string
		if castBody, ok := data["castAddBody"].(map[string]any); ok {
			text = wave3SocialSanitizeUntrustedContent(jsonScalarToString(castBody["text"]), 600)
			fieldType = "cast"
			if embeds, ok := castBody["embeds"].([]any); ok {
				for _, e := range embeds {
					if em, ok := e.(map[string]any); ok {
						if eu := SanitizeSchemaHTTPSURL(jsonScalarToString(em["url"]), origURL); eu != "" {
							wave3SocialAddLink(&links, seenLinks, eu, origURL)
						}
					}
				}
			}
		} else if udBody, ok := data["userDataBody"].(map[string]any); ok {
			fieldType = wave3SocialPlain(udBody["type"], 64)
			text = wave3SocialSanitizeUntrustedContent(jsonScalarToString(udBody["value"]), 600)
		}
		if text == "" && hash == "" {
			continue
		}
		rec := map[string]any{"fid": fid}
		if hash != "" {
			rec["hash"] = hash
		}
		if msgType != "" {
			rec["type"] = msgType
		}
		if fieldType != "" {
			rec["kind"] = fieldType
		}
		if text != "" {
			rec["value"] = text
		}
		if ts != "" {
			rec["timestamp"] = ts
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(fid), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(fieldType), escapeDeclMarkdownBrackets(msgType), "-"),
			wave3SocialFirstNonEmpty(wave3SocialTableCell(text, 160), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(ts), "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	nextCur := wave3SocialPlain(obj["nextPageToken"], 160)
	title := "Farcaster Hub Messages"
	if len(recs) == 1 {
		if fid, _ := recs[0]["fid"].(string); fid != "" {
			title = "Farcaster FID " + fid
		}
	}
	md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"FID", "Kind", "Content", "Timestamp"}, rows)
	return &DeclarativeFormattedDoc{
		Title:      title,
		Markdown:   md,
		Links:      links,
		Records:    recs,
		NextCursor: nextCur,
	}, true
}

func frozenBatch33FormatProductHuntJSONCore(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	data, ok := obj["data"].(map[string]any)
	if !ok || len(data) == 0 {
		return nil, false
	}

	var nodes []map[string]any
	if post, ok := data["post"].(map[string]any); ok {
		nodes = append(nodes, post)
	} else if posts, ok := data["posts"].(map[string]any); ok {
		if edges, ok := posts["edges"].([]any); ok {
			for _, re := range edges {
				if em, ok := re.(map[string]any); ok {
					if node, ok := em["node"].(map[string]any); ok {
						nodes = append(nodes, node)
					}
				}
			}
		} else if nl, ok := posts["nodes"].([]any); ok {
			for _, rn := range nl {
				if nm, ok := rn.(map[string]any); ok {
					nodes = append(nodes, nm)
				}
			}
		}
	}
	if len(nodes) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, n := range nodes {
		if len(recs) >= wave3SocialMaxRecords {
			break
		}
		id := wave3SocialPlain(n["id"], 48)
		name := wave3SocialPlain(n["name"], 200)
		tagline := wave3SocialPlain(n["tagline"], 280)
		desc := wave3SocialPlain(n["description"], 1800)
		votes := wave3SocialPlain(n["votesCount"], 24)
		comments := wave3SocialPlain(n["commentsCount"], 24)
		createdAt := wave3SocialPlain(n["createdAt"], 48)
		phURL := SanitizeSchemaHTTPSURL(jsonScalarToString(n["url"]), origURL)
		siteURL := SanitizeSchemaHTTPSURL(jsonScalarToString(n["website"]), origURL)
		if name == "" {
			continue
		}
		if phURL != "" {
			wave3SocialAddLink(&links, seenLinks, phURL, origURL)
		}
		if siteURL != "" {
			wave3SocialAddLink(&links, seenLinks, siteURL, origURL)
		}

		var topics []string
		if topMap, ok := n["topics"].(map[string]any); ok {
			if edges, ok := topMap["edges"].([]any); ok {
				for _, te := range edges {
					if tem, ok := te.(map[string]any); ok {
						if tn, ok := tem["node"].(map[string]any); ok {
							if nm := wave3SocialPlain(tn["name"], 60); nm != "" {
								topics = append(topics, nm)
							}
						}
					}
				}
			}
		}
		var makers []string
		if rawMakers, ok := n["makers"].([]any); ok {
			for _, rm := range rawMakers {
				if mm, ok := rm.(map[string]any); ok {
					if mn := wave3SocialFirstNonEmpty(wave3SocialPlain(mm["name"], 80), wave3SocialPlain(mm["username"], 80)); mn != "" {
						makers = append(makers, mn)
					}
				}
			}
		}

		rec := map[string]any{"name": name}
		if id != "" {
			rec["id"] = id
		}
		if tagline != "" {
			rec["tagline"] = tagline
		}
		if desc != "" {
			rec["description"] = sliceRunesMax(desc, 400)
		}
		if votes != "" {
			rec["votesCount"] = votes
		}
		if comments != "" {
			rec["commentsCount"] = comments
		}
		if createdAt != "" {
			rec["createdAt"] = createdAt
		}
		if phURL != "" {
			rec["url"] = phURL
		}
		if siteURL != "" {
			rec["website"] = siteURL
		}
		if len(topics) > 0 {
			rec["topics"] = topics
		}
		if len(makers) > 0 {
			rec["makers"] = makers
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave3SocialTableCell(name, 80),
			wave3SocialFirstNonEmpty(wave3SocialTableCell(tagline, 120), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(votes), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(strings.Join(topics, ", ")), "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	if len(recs) == 1 {
		n := nodes[0]
		name := wave3SocialPlain(n["name"], 200)
		tagline := wave3SocialPlain(n["tagline"], 280)
		desc := wave3SocialPlain(n["description"], 1800)
		votes := wave3SocialPlain(n["votesCount"], 24)
		comments := wave3SocialPlain(n["commentsCount"], 24)
		createdAt := wave3SocialPlain(n["createdAt"], 48)

		var bullets []string
		if tagline != "" {
			bullets = append(bullets, "- **Tagline**: "+escapeDeclMarkdownBrackets(tagline))
		}
		if votes != "" {
			bullets = append(bullets, "- **Votes**: "+escapeDeclMarkdownBrackets(votes))
		}
		if comments != "" {
			bullets = append(bullets, "- **Comments**: "+escapeDeclMarkdownBrackets(comments))
		}
		if createdAt != "" {
			bullets = append(bullets, "- **Launched**: "+escapeDeclMarkdownBrackets(createdAt))
		}
		if makers, ok := recs[0]["makers"].([]string); ok && len(makers) > 0 {
			bullets = append(bullets, "- **Makers**: "+escapeDeclMarkdownBrackets(strings.Join(makers, ", ")))
		}
		if topics, ok := recs[0]["topics"].([]string); ok && len(topics) > 0 {
			bullets = append(bullets, "- **Topics**: "+escapeDeclMarkdownBrackets(strings.Join(topics, ", ")))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(name)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+escapeDeclPlainTextPreservingNewlines(desc))
		}
		return &DeclarativeFormattedDoc{
			Title:         name,
			Description:   sliceRunesMax(wave3SocialFirstNonEmpty(tagline, desc), 260),
			PublishedTime: createdAt,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
		}, true
	}

	title := "Product Hunt Launches"
	md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Product", "Tagline", "Votes", "Topics"}, rows)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  recs,
	}, true
}

func frozenBatch33FormatSemanticScholarJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(m, &wave3ScholarlyJSONErrOpts) {
		return nil, false
	}

	// Search/batch list (`data: [...]`)
	if dataArr, okD := m["data"].([]any); okD {
		if len(dataArr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, it := range dataArr {
			if len(recs) >= wave3ScholarlyMaxRecords {
				break
			}
			pm, okPM := it.(map[string]any)
			if !okPM {
				continue
			}
			title := wave3ScholarlyPlain(pm["title"], 260)
			if title == "" {
				continue
			}
			pid := wave3ScholarlyPlain(pm["paperId"], 64)
			year := wave3ScholarlyPlain(pm["year"], 8)
			venue := wave3ScholarlyPlain(pm["venue"], 120)
			citCount := wave3ScholarlyPlain(pm["citationCount"], 16)
			paperURL := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(pm["url"]), origURL)
			if paperURL == "" && pid != "" {
				paperURL = "https://www.semanticscholar.org/paper/" + pid
			}
			wave3ScholarlyAddLink(&links, seen, paperURL, origURL)
			doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(wave3ScholarlyValAt(pm, "externalIds", "DOI")))
			rec := map[string]any{
				"source": "semantic-scholar",
				"title":  title,
			}
			if pid != "" {
				rec["paperId"] = pid
			}
			if year != "" {
				rec["year"] = year
			}
			if venue != "" {
				rec["venue"] = venue
			}
			if doi != "" {
				rec["doi"] = doi
				wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
			}
			if citCount != "" {
				rec["citationCount"] = citCount
			}
			if paperURL != "" {
				rec["url"] = paperURL
			}
			recs = append(recs, rec)
			rows = append(rows, []string{title, year, venue, citCount, doi})
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(recs)
		if t, okT := wave3ScholarlyFloatVal(m["total"]); okT && int(t) > total {
			total = int(t)
		}
		md := "# Semantic Scholar Papers\n\n" + formatDeclarativeGFMTable([]string{"Title", "Year", "Venue", "Citations", "DOI"}, rows)
		return &DeclarativeFormattedDoc{
			Title:     "Semantic Scholar Papers",
			Markdown:  md,
			Links:     links,
			Records:   recs,
			Total:     wave3ScholarlyIntPtr(total),
			Returned:  wave3ScholarlyIntPtr(len(recs)),
			Truncated: wave3ScholarlyBoolPtr(total > len(recs)),
		}, true
	}

	// Author object (`authorId` + `name`)
	if authorName := wave3ScholarlyPlain(m["name"], 200); authorName != "" && wave3ScholarlyPlain(m["authorId"], 48) != "" {
		aid := wave3ScholarlyPlain(m["authorId"], 48)
		affils := wave3ScholarlyJoinStrings(m["affiliations"], 6)
		paperCount := wave3ScholarlyPlain(m["paperCount"], 16)
		citCount := wave3ScholarlyPlain(m["citationCount"], 16)
		hIndex := wave3ScholarlyPlain(m["hIndex"], 16)
		homepage := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(m["homepage"]), origURL)
		authorURL := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(m["url"]), origURL)
		if authorURL == "" {
			authorURL = "https://www.semanticscholar.org/author/" + aid
		}
		var bullets []string
		bullets = append(bullets, "- **Author ID**: `"+aid+"`")
		if len(affils) > 0 {
			bullets = append(bullets, "- **Affiliations**: "+strings.Join(affils, ", "))
		}
		if paperCount != "" {
			bullets = append(bullets, "- **Papers**: "+paperCount)
		}
		if citCount != "" {
			bullets = append(bullets, "- **Citations**: "+citCount)
		}
		if hIndex != "" {
			bullets = append(bullets, "- **h-index**: "+hIndex)
		}
		if homepage != "" {
			bullets = append(bullets, "- **Homepage**: "+homepage)
		}
		var links []string
		seen := make(map[string]bool)
		wave3ScholarlyAddLink(&links, seen, authorURL, origURL)
		wave3ScholarlyAddLink(&links, seen, homepage, origURL)
		rec := map[string]any{
			"source":   "semantic-scholar",
			"authorId": aid,
			"name":     authorName,
			"url":      authorURL,
		}
		if len(affils) > 0 {
			rec["affiliations"] = affils
		}
		if paperCount != "" {
			rec["paperCount"] = paperCount
		}
		if citCount != "" {
			rec["citationCount"] = citCount
		}
		if hIndex != "" {
			rec["hIndex"] = hIndex
		}
		return &DeclarativeFormattedDoc{
			Title:    authorName,
			Author:   authorName,
			Markdown: "# " + escapeDeclMarkdownBrackets(authorName) + "\n\n" + strings.Join(bullets, "\n"),
			Links:    links,
			Records:  []map[string]any{rec},
			Total:    wave3ScholarlyIntPtr(1),
			Returned: wave3ScholarlyIntPtr(1),
		}, true
	}

	// Single paper object
	title := wave3ScholarlyPlain(m["title"], 300)
	if title == "" {
		return nil, false
	}
	pid := wave3ScholarlyPlain(m["paperId"], 64)
	year := wave3ScholarlyPlain(m["year"], 8)
	pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(m["publicationDate"]))
	if pubDate == "" {
		pubDate = year
	}
	venue := wave3ScholarlyFirstNonEmpty(
		wave3ScholarlyPlain(wave3ScholarlyValAt(m, "publicationVenue", "name"), 140),
		wave3ScholarlyPlain(m["venue"], 140),
	)
	abstract := wave3ScholarlyPlain(m["abstract"], 4000)
	citCount := wave3ScholarlyPlain(m["citationCount"], 16)
	refCount := wave3ScholarlyPlain(m["referenceCount"], 16)
	infCit := wave3ScholarlyPlain(m["influentialCitationCount"], 16)
	oaPdf := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(wave3ScholarlyValAt(m, "openAccessPdf", "url")), origURL)
	paperURL := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(m["url"]), origURL)
	if paperURL == "" && pid != "" {
		paperURL = "https://www.semanticscholar.org/paper/" + pid
	}

	var authors []string
	if aArr, okA := m["authors"].([]any); okA {
		for _, av := range aArr {
			if len(authors) >= 16 {
				break
			}
			if am, okAM := av.(map[string]any); okAM {
				if name := wave3ScholarlyPlain(am["name"], 100); name != "" {
					authors = append(authors, name)
				}
			}
		}
	}
	authorsStr := strings.Join(authors, ", ")
	authorsShort := authorsStr
	if len(authors) > 4 {
		authorsShort = strings.Join(authors[:4], ", ")
	}

	doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(wave3ScholarlyValAt(m, "externalIds", "DOI")))
	arxivID := wave3ScholarlyPlain(wave3ScholarlyValAt(m, "externalIds", "ArXiv"), 48)
	pmid := wave3ScholarlyPlain(wave3ScholarlyValAt(m, "externalIds", "PubMed"), 32)

	var bullets []string
	if pid != "" {
		bullets = append(bullets, "- **Paper ID**: `"+pid+"`")
	}
	if authorsStr != "" {
		bullets = append(bullets, "- **Authors**: "+authorsStr)
	}
	if venue != "" {
		bullets = append(bullets, "- **Venue**: "+venue)
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if doi != "" {
		bullets = append(bullets, "- **DOI**: `"+doi+"`")
	}
	if arxivID != "" {
		bullets = append(bullets, "- **arXiv**: `"+arxivID+"`")
	}
	if pmid != "" {
		bullets = append(bullets, "- **PubMed ID**: `"+pmid+"`")
	}
	if citCount != "" {
		bullets = append(bullets, "- **Citations**: "+citCount)
	}
	if infCit != "" {
		bullets = append(bullets, "- **Influential Citations**: "+infCit)
	}
	if refCount != "" {
		bullets = append(bullets, "- **References**: "+refCount)
	}
	if oaPdf != "" {
		bullets = append(bullets, "- **Open Access PDF**: "+oaPdf)
	}
	if paperURL != "" {
		bullets = append(bullets, "- **Semantic Scholar URL**: "+paperURL)
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if abstract != "" {
		blocks = append(blocks, "## Abstract\n\n"+abstract)
	}

	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, paperURL, origURL)
	wave3ScholarlyAddLink(&links, seen, oaPdf, origURL)
	if doi != "" {
		wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
	}

	rec := map[string]any{
		"source": "semantic-scholar",
		"title":  title,
	}
	if pid != "" {
		rec["paperId"] = pid
	}
	if len(authors) > 0 {
		rec["authors"] = authors
	}
	if venue != "" {
		rec["venue"] = venue
	}
	if pubDate != "" {
		rec["publishedDate"] = pubDate
	}
	if doi != "" {
		rec["doi"] = doi
	}
	if arxivID != "" {
		rec["arxivId"] = arxivID
	}
	if oaPdf != "" {
		rec["openAccessPdf"] = oaPdf
	}
	if citCount != "" {
		rec["citationCount"] = citCount
	}

	desc := abstract
	desc = wave3ScholarlyTruncateDesc(desc)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   desc,
		Author:        authorsShort,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3ScholarlyIntPtr(1),
		Returned:      wave3ScholarlyIntPtr(1),
	}, true
}

func frozenBatch33FormatUnpaywallJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(m, &wave3ScholarlyJSONErrOpts) {
		return nil, false
	}
	// Search response (`results: [{response: {...}}]`)
	if resArr, okR := m["results"].([]any); okR {
		if len(resArr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range resArr {
			if len(recs) >= wave3ScholarlyMaxRecords {
				break
			}
			im, okIM := item.(map[string]any)
			if !okIM {
				continue
			}
			if inner, okIn := im["response"].(map[string]any); okIn {
				im = inner
			}
			doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(im["doi"]))
			title := wave3ScholarlyPlain(im["title"], 260)
			if doi == "" && title == "" {
				continue
			}
			if title == "" {
				title = doi
			}
			oaStatus := wave3ScholarlyPlain(im["oa_status"], 32)
			journal := wave3ScholarlyPlain(im["journal_name"], 120)
			bestURL := SanitizeSchemaHTTPSURL(wave3ScholarlyFirstNonEmpty(
				wave3ScholarlyStringVal(wave3ScholarlyValAt(im, "best_oa_location", "url_for_pdf")),
				wave3ScholarlyStringVal(wave3ScholarlyValAt(im, "best_oa_location", "url")),
			), origURL)
			wave3ScholarlyAddLink(&links, seen, bestURL, origURL)
			if doi != "" {
				wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
			}
			rec := map[string]any{
				"source":   "unpaywall",
				"title":    title,
				"doi":      doi,
				"oaStatus": oaStatus,
			}
			if journal != "" {
				rec["journal"] = journal
			}
			if bestURL != "" {
				rec["bestOaUrl"] = bestURL
			}
			recs = append(recs, rec)
			rows = append(rows, []string{title, doi, oaStatus, journal})
		}
		if len(recs) == 0 {
			return nil, false
		}
		md := "# Unpaywall Search Results\n\n" + formatDeclarativeGFMTable([]string{"Title", "DOI", "OA Status", "Journal"}, rows)
		return &DeclarativeFormattedDoc{
			Title:    "Unpaywall Search Results",
			Markdown: md,
			Links:    links,
			Records:  recs,
			Total:    wave3ScholarlyIntPtr(len(recs)),
			Returned: wave3ScholarlyIntPtr(len(recs)),
		}, true
	}

	doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(m["doi"]))
	title := wave3ScholarlyPlain(m["title"], 300)
	if doi == "" || title == "" {
		return nil, false
	}
	isOA := "false"
	if b, okB := m["is_oa"].(bool); okB && b {
		isOA = "true"
	}
	oaStatus := wave3ScholarlyPlain(m["oa_status"], 32)
	journal := wave3ScholarlyPlain(m["journal_name"], 160)
	publisher := wave3ScholarlyPlain(m["publisher"], 140)
	pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyStringVal(m["published_date"]))
	if pubDate == "" {
		pubDate = wave3ScholarlyPlain(m["year"], 8)
	}
	genre := wave3ScholarlyPlain(m["genre"], 48)

	var authors []string
	if zArr, okZ := m["z_authors"].([]any); okZ {
		for _, av := range zArr {
			if len(authors) >= 16 {
				break
			}
			am, okAM := av.(map[string]any)
			if !okAM {
				continue
			}
			given := wave3ScholarlyPlain(am["given"], 60)
			family := wave3ScholarlyPlain(am["family"], 60)
			full := strings.TrimSpace(given + " " + family)
			if full == "" {
				full = wave3ScholarlyPlain(am["raw_author_name"], 100)
			}
			if full != "" {
				authors = append(authors, full)
			}
		}
	}
	authorsStr := strings.Join(authors, ", ")
	authorsShort := authorsStr
	if len(authors) > 4 {
		authorsShort = strings.Join(authors[:4], ", ")
	}

	bestLoc := wave3ScholarlyMapAt(m, "best_oa_location")
	bestURL := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(bestLoc["url"]), origURL)
	bestPDF := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(bestLoc["url_for_pdf"]), origURL)
	bestLicense := wave3ScholarlyPlain(bestLoc["license"], 64)
	bestHostType := wave3ScholarlyPlain(bestLoc["host_type"], 48)
	bestVersion := wave3ScholarlyPlain(bestLoc["version"], 48)

	var bullets []string
	bullets = append(bullets, "- **DOI**: `"+doi+"`")
	bullets = append(bullets, "- **Open Access**: "+isOA)
	if oaStatus != "" {
		bullets = append(bullets, "- **OA Status**: "+oaStatus)
	}
	if authorsStr != "" {
		bullets = append(bullets, "- **Authors**: "+authorsStr)
	}
	if journal != "" {
		bullets = append(bullets, "- **Journal**: "+journal)
	}
	if publisher != "" {
		bullets = append(bullets, "- **Publisher**: "+publisher)
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if genre != "" {
		bullets = append(bullets, "- **Type**: "+genre)
	}
	if bestPDF != "" {
		bullets = append(bullets, "- **Best OA PDF**: "+bestPDF)
	}
	if bestURL != "" {
		bullets = append(bullets, "- **Best OA Landing URL**: "+bestURL)
	}
	if bestLicense != "" {
		bullets = append(bullets, "- **License**: "+bestLicense)
	}
	if bestHostType != "" {
		bullets = append(bullets, "- **Host Type**: "+bestHostType)
	}
	if bestVersion != "" {
		bullets = append(bullets, "- **Version**: "+bestVersion)
	}

	var oaRows [][]string
	if locs, okL := m["oa_locations"].([]any); okL {
		for _, lv := range locs {
			if len(oaRows) >= 12 {
				break
			}
			lm, okLM := lv.(map[string]any)
			if !okLM {
				continue
			}
			lu := SanitizeSchemaHTTPSURL(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(lm["url_for_pdf"]), wave3ScholarlyStringVal(lm["url"])), origURL)
			if lu == "" {
				continue
			}
			oaRows = append(oaRows, []string{
				wave3ScholarlyPlain(lm["host_type"], 40),
				wave3ScholarlyPlain(lm["version"], 40),
				wave3ScholarlyPlain(lm["license"], 40),
				lu,
			})
		}
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if len(oaRows) > 0 {
		blocks = append(blocks, "## Open Access Locations\n\n"+formatDeclarativeGFMTable([]string{"Host Type", "Version", "License", "URL"}, oaRows))
	}

	var links []string
	seen := make(map[string]bool)
	wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
	wave3ScholarlyAddLink(&links, seen, bestPDF, origURL)
	wave3ScholarlyAddLink(&links, seen, bestURL, origURL)

	rec := map[string]any{
		"source":   "unpaywall",
		"doi":      doi,
		"title":    title,
		"isOa":     isOA == "true",
		"oaStatus": oaStatus,
	}
	if journal != "" {
		rec["journalName"] = journal
	}
	if pubDate != "" {
		rec["publishedDate"] = pubDate
	}
	if bestPDF != "" {
		rec["bestOaPdf"] = bestPDF
	}
	if bestURL != "" {
		rec["bestOaUrl"] = bestURL
	}
	if bestLicense != "" {
		rec["license"] = bestLicense
	}
	if len(authors) > 0 {
		rec["authors"] = authors
	}

	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        authorsShort,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3ScholarlyIntPtr(1),
		Returned:      wave3ScholarlyIntPtr(1),
	}, true
}

func frozenBatch33FormatCoreACJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(m, &wave3ScholarlyJSONErrOpts) {
		return nil, false
	}

	// Search endpoint (`results: [...]`)
	if resArr, okR := m["results"].([]any); okR {
		if len(resArr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, it := range resArr {
			if len(recs) >= wave3ScholarlyMaxRecords {
				break
			}
			wm, okWM := it.(map[string]any)
			if !okWM {
				continue
			}
			title := wave3ScholarlyPlain(wm["title"], 260)
			if title == "" {
				continue
			}
			id := wave3ScholarlyPlain(wm["id"], 32)
			year := wave3ScholarlyPlain(wm["yearPublished"], 8)
			doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(wm["doi"]))
			dl := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(wm["downloadUrl"]), origURL)
			wave3ScholarlyAddLink(&links, seen, dl, origURL)
			if id != "" {
				wave3ScholarlyAddLink(&links, seen, "https://core.ac.uk/works/"+id, origURL)
			}
			rec := map[string]any{
				"source": "core-ac",
				"title":  title,
			}
			if id != "" {
				rec["id"] = id
			}
			if year != "" {
				rec["yearPublished"] = year
			}
			if doi != "" {
				rec["doi"] = doi
			}
			if dl != "" {
				rec["downloadUrl"] = dl
			}
			recs = append(recs, rec)
			rows = append(rows, []string{id, title, year, doi})
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(recs)
		if t, okT := wave3ScholarlyFloatVal(m["totalHits"]); okT && int(t) > total {
			total = int(t)
		}
		return &DeclarativeFormattedDoc{
			Title:     "CORE Scholarly Works Search",
			Markdown:  "# CORE Scholarly Works Search\n\n" + formatDeclarativeGFMTable([]string{"CORE ID", "Title", "Year", "DOI"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave3ScholarlyIntPtr(total),
			Returned:  wave3ScholarlyIntPtr(len(recs)),
			Truncated: wave3ScholarlyBoolPtr(total > len(recs)),
		}, true
	}

	// Single work object
	title := wave3ScholarlyPlain(m["title"], 300)
	if title == "" {
		return nil, false
	}
	id := wave3ScholarlyPlain(m["id"], 32)
	doi := wave3ScholarlyNormalizeDOI(wave3ScholarlyStringVal(m["doi"]))
	pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(m["publishedDate"]), wave3ScholarlyStringVal(m["yearPublished"])))
	publisher := wave3ScholarlyPlain(m["publisher"], 140)
	abstract := wave3ScholarlyPlain(m["abstract"], 4000)
	dl := SanitizeSchemaHTTPSURL(wave3ScholarlyStringVal(m["downloadUrl"]), origURL)

	var authors []string
	if aArr, okA := m["authors"].([]any); okA {
		for _, av := range aArr {
			if len(authors) >= 16 {
				break
			}
			switch tv := av.(type) {
			case string:
				if name := wave3ScholarlyPlain(tv, 100); name != "" {
					authors = append(authors, name)
				}
			case map[string]any:
				if name := wave3ScholarlyPlain(tv["name"], 100); name != "" {
					authors = append(authors, name)
				}
			}
		}
	}
	authorsStr := strings.Join(authors, ", ")
	authorsShort := authorsStr
	if len(authors) > 4 {
		authorsShort = strings.Join(authors[:4], ", ")
	}

	var links []string
	seen := make(map[string]bool)
	if id != "" {
		wave3ScholarlyAddLink(&links, seen, "https://core.ac.uk/works/"+id, origURL)
	}
	wave3ScholarlyAddLink(&links, seen, dl, origURL)
	if sft, okS := m["sourceFulltextUrls"].([]any); okS {
		for _, su := range sft {
			wave3ScholarlyAddLink(&links, seen, wave3ScholarlyStringVal(su), origURL)
		}
	}
	if doi != "" {
		wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
	}

	var bullets []string
	if id != "" {
		bullets = append(bullets, "- **CORE ID**: `"+id+"`")
	}
	if authorsStr != "" {
		bullets = append(bullets, "- **Authors**: "+authorsStr)
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if publisher != "" {
		bullets = append(bullets, "- **Publisher**: "+publisher)
	}
	if doi != "" {
		bullets = append(bullets, "- **DOI**: `"+doi+"`")
	}
	if dl != "" {
		bullets = append(bullets, "- **Full Text PDF**: "+dl)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if abstract != "" {
		blocks = append(blocks, "## Abstract\n\n"+abstract)
	}

	rec := map[string]any{
		"source": "core-ac",
		"title":  title,
	}
	if id != "" {
		rec["id"] = id
	}
	if doi != "" {
		rec["doi"] = doi
	}
	if pubDate != "" {
		rec["publishedDate"] = pubDate
	}
	if dl != "" {
		rec["downloadUrl"] = dl
	}
	if len(authors) > 0 {
		rec["authors"] = authors
	}

	desc := abstract
	desc = wave3ScholarlyTruncateDesc(desc)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   desc,
		Author:        authorsShort,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave3ScholarlyIntPtr(1),
		Returned:      wave3ScholarlyIntPtr(1),
	}, true
}

func frozenBatch33FormatNASAADSJSONCore(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	m, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(m, &wave3ScholarlyJSONErrOpts) {
		return nil, false
	}
	resp := wave3ScholarlyMapAt(m, "response")
	if resp == nil {
		return nil, false
	}
	docs, okD := resp["docs"].([]any)
	if !okD || len(docs) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, dv := range docs {
		if len(recs) >= wave3ScholarlyMaxRecords {
			break
		}
		dm, okDM := dv.(map[string]any)
		if !okDM {
			continue
		}
		bibcode := wave3ScholarlyPlain(dm["bibcode"], 48)
		titles := wave3ScholarlyJoinStrings(dm["title"], 2)
		title := ""
		if len(titles) > 0 {
			title = titles[0]
		} else {
			title = wave3ScholarlyPlain(dm["title"], 260)
		}
		if title == "" && bibcode == "" {
			continue
		}
		if title == "" {
			title = bibcode
		}
		authors := wave3ScholarlyJoinStrings(dm["author"], 12)
		pub := wave3ScholarlyPlain(dm["pub"], 120)
		pubDate := wave3ScholarlyNormalizeDate(wave3ScholarlyFirstNonEmpty(wave3ScholarlyStringVal(dm["pubdate"]), wave3ScholarlyStringVal(dm["year"])))
		citCount := wave3ScholarlyPlain(dm["citation_count"], 16)
		abstract := wave3ScholarlyPlain(dm["abstract"], 3000)
		dois := wave3ScholarlyJoinStrings(dm["doi"], 2)
		doi := ""
		if len(dois) > 0 {
			doi = wave3ScholarlyNormalizeDOI(dois[0])
		}
		absURL := ""
		if bibcode != "" {
			absURL = "https://ui.adsabs.harvard.edu/abs/" + url.PathEscape(bibcode) + "/abstract"
			wave3ScholarlyAddLink(&links, seen, absURL, origURL)
		}
		if doi != "" {
			wave3ScholarlyAddLink(&links, seen, "https://doi.org/"+doi, origURL)
		}

		rec := map[string]any{
			"source":  "nasa-ads",
			"bibcode": bibcode,
			"title":   title,
		}
		if len(authors) > 0 {
			rec["authors"] = authors
		}
		if pub != "" {
			rec["publication"] = pub
		}
		if pubDate != "" {
			rec["publishedDate"] = pubDate
		}
		if citCount != "" {
			rec["citationCount"] = citCount
		}
		if doi != "" {
			rec["doi"] = doi
		}
		if abstract != "" {
			rec["abstract"] = abstract
		}
		if absURL != "" {
			rec["url"] = absURL
		}
		recs = append(recs, rec)
		rows = append(rows, []string{bibcode, title, pubDate, citCount, doi})
	}
	if len(recs) == 0 {
		return nil, false
	}

	total := len(recs)
	if f, okF := wave3ScholarlyFloatVal(resp["numFound"]); okF && int(f) > total {
		total = int(f)
	}

	if len(recs) == 1 {
		r := recs[0]
		title := wave3ScholarlyStringVal(r["title"])
		var bullets []string
		if b := wave3ScholarlyStringVal(r["bibcode"]); b != "" {
			bullets = append(bullets, "- **Bibcode**: `"+b+"`")
		}
		if a, okA := r["authors"].([]string); okA && len(a) > 0 {
			bullets = append(bullets, "- **Authors**: "+strings.Join(a, ", "))
		}
		if p := wave3ScholarlyStringVal(r["publication"]); p != "" {
			bullets = append(bullets, "- **Publication**: "+p)
		}
		if pd := wave3ScholarlyStringVal(r["publishedDate"]); pd != "" {
			bullets = append(bullets, "- **Published**: "+pd)
		}
		if d := wave3ScholarlyStringVal(r["doi"]); d != "" {
			bullets = append(bullets, "- **DOI**: `"+d+"`")
		}
		if cc := wave3ScholarlyStringVal(r["citationCount"]); cc != "" {
			bullets = append(bullets, "- **Citations**: "+cc)
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		abs := wave3ScholarlyStringVal(r["abstract"])
		if abs != "" {
			blocks = append(blocks, "## Abstract\n\n"+abs)
		}
		desc := abs
		desc = wave3ScholarlyTruncateDesc(desc)
		authShort := ""
		if a, okA := r["authors"].([]string); okA && len(a) > 0 {
			if len(a) > 4 {
				authShort = strings.Join(a[:4], ", ")
			} else {
				authShort = strings.Join(a, ", ")
			}
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			Description:   desc,
			Author:        authShort,
			PublishedTime: wave3ScholarlyStringVal(r["publishedDate"]),
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave3ScholarlyIntPtr(total),
			Returned:      wave3ScholarlyIntPtr(1),
		}, true
	}

	return &DeclarativeFormattedDoc{
		Title:     "NASA ADS Search Results",
		Markdown:  "# NASA ADS Search Results\n\n" + formatDeclarativeGFMTable([]string{"Bibcode", "Title", "Date", "Citations", "DOI"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave3ScholarlyIntPtr(total),
		Returned:  wave3ScholarlyIntPtr(len(recs)),
		Truncated: wave3ScholarlyBoolPtr(total > len(recs)),
	}, true
}

func frozenBatch33FormatGS1USJSONCore(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	var rawItems []any
	var rootObj map[string]any
	switch t := parsed.(type) {
	case map[string]any:
		if waveCommonIsJSONError(t, &wave3GTINJSONErrorOpts) {
			return nil, false
		}
		rootObj = t
		for _, k := range []string{"gtins", "items", "results", "data", "records"} {
			if arr, ok := t[k].([]any); ok && len(arr) > 0 {
				rawItems = arr
				break
			}
		}
		if len(rawItems) == 0 {
			rawItems = []any{t}
		}
	case []any:
		if len(t) == 0 {
			return nil, false
		}
		rawItems = t
	default:
		return nil, false
	}

	reqGTIN := wave3GTINValidStrict(wave3GTINFirstNonEmpty(params["gtin"], wave3GTINExtractQueryParam(origURL, "gtin", "GTIN")))
	var records []map[string]any
	var rows [][]string

	for _, item := range rawItems {
		if len(records) >= wave3GTINMaxRecords {
			break
		}
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		gtinList := wave3GTINCollectStrictGTINs(m["gtin"], m["gtin14"], m["gtin13"], m["gtin12"], m["gtin8"], m["upc"], m["ean"])
		gtin := ""
		if len(gtinList) > 0 {
			gtin = gtinList[0]
		} else if reqGTIN != "" {
			gtin = reqGTIN
		}

		company := wave3GTINFirstNonEmpty(
			wave3GTINPlain(m["companyName"], 180),
			wave3GTINPlain(m["licenseeName"], 180),
			wave3GTINPlain(m["brandOwner"], 180),
			wave3GTINPlain(m["partyName"], 180),
			wave3GTINPlain(wave3GTINNestedMap(m, "licensee")["name"], 180),
		)
		gln := wave3GTINValidStrict(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["gln"]), wave3GTINStringVal(m["informationProviderGln"])))
		prefix := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["gs1CompanyPrefix"]), wave3GTINStringVal(m["companyPrefix"])), 40)
		brand := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["brandName"]), wave3GTINStringVal(m["brand"])), 140)
		desc := wave3GTINPlain(wave3GTINFirstNonEmpty(
			wave3GTINStringVal(m["productDescription"]),
			wave3GTINStringVal(m["gtinName"]),
			wave3GTINStringVal(m["description"]),
			wave3GTINStringVal(m["title"]),
		), 260)
		status := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["gtinStatus"]), wave3GTINStringVal(m["status"])), 64)
		gpc := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["gpcCategoryName"]), wave3GTINStringVal(m["gpcCategoryCode"])), 120)
		country := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(m["targetMarket"]), wave3GTINStringVal(m["countryCode"])), 48)

		if gtin == "" && company == "" && gln == "" && desc == "" {
			continue
		}

		rec := map[string]any{}
		if gtin != "" {
			rec["gtin"] = gtin
		}
		if company != "" {
			rec["companyName"] = company
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if gln != "" {
			rec["gln"] = gln
		}
		if prefix != "" {
			rec["companyPrefix"] = prefix
		}
		if status != "" {
			rec["status"] = status
		}
		if gpc != "" {
			rec["gpcCategory"] = gpc
		}
		if desc != "" {
			rec["description"] = desc
		}
		if country != "" {
			rec["country"] = country
		}
		records = append(records, rec)
		rows = append(rows, []string{
			wave3GTINFirstNonEmpty(gtin, "-"),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(company, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(brand, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(status, "-")),
			escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(desc, gpc, "-")),
		})
	}

	if len(records) == 0 {
		return nil, false
	}

	first := records[0]
	title := "GS1 US Data Hub"
	if g := wave3GTINStringVal(first["gtin"]); g != "" {
		title = "GS1 US Data Hub: GTIN " + g
	} else if c := wave3GTINStringVal(first["companyName"]); c != "" {
		title = "GS1 US Data Hub: " + c
	}

	var bullets []string
	if g := wave3GTINStringVal(first["gtin"]); g != "" {
		bullets = append(bullets, "- **GTIN**: `"+g+"`")
	}
	if c := wave3GTINStringVal(first["companyName"]); c != "" {
		bullets = append(bullets, "- **Company / Licensee**: "+escapeDeclMarkdownBrackets(c))
	}
	if b := wave3GTINStringVal(first["brand"]); b != "" {
		bullets = append(bullets, "- **Brand**: "+escapeDeclMarkdownBrackets(b))
	}
	if gln := wave3GTINStringVal(first["gln"]); gln != "" {
		bullets = append(bullets, "- **GLN**: `"+gln+"`")
	}
	if p := wave3GTINStringVal(first["companyPrefix"]); p != "" {
		bullets = append(bullets, "- **GS1 Company Prefix**: `"+sanitizeDeclInlineCodeVal(p)+"`")
	}
	if st := wave3GTINStringVal(first["status"]); st != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(st))
	}
	if gpc := wave3GTINStringVal(first["gpcCategory"]); gpc != "" {
		bullets = append(bullets, "- **GPC Category**: "+escapeDeclMarkdownBrackets(gpc))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(rows) > 1 || (rootObj != nil && len(rawItems) > 1) {
		blocks = append(blocks, "## GS1 Records\n\n"+formatDeclarativeGFMTable([]string{"GTIN", "Licensee", "Brand", "Status", "Description"}, rows))
	} else if d := wave3GTINStringVal(first["description"]); d != "" {
		blocks = append(blocks, "## Product Description\n\n"+escapeDeclMarkdownBlock(d))
	}

	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: wave3GTINPlain(first["description"], 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     records,
	}, true
}

func frozenBatch33FormatUPCItemDBJSONCore(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave3GTINJSONErrorOpts) {
		return nil, false
	}
	code := strings.ToUpper(wave3GTINStringVal(obj["code"]))
	if code != "" && code != "OK" {
		return nil, false
	}
	items, okItems := obj["items"].([]any)
	if !okItems || len(items) == 0 {
		return nil, false
	}

	reqUPC := wave3GTINValidStrict(wave3GTINFirstNonEmpty(params["upc"], wave3GTINExtractQueryParam(origURL, "upc", "ean", "gtin")))
	var records []map[string]any
	var offerRows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, itAny := range items {
		if len(records) >= wave3GTINMaxRecords {
			break
		}
		it, okIt := itAny.(map[string]any)
		if !okIt {
			continue
		}
		gtins := wave3GTINCollectStrictGTINs(it["ean"], it["upc"], it["gtin"], reqUPC)
		gtin := ""
		if len(gtins) > 0 {
			gtin = gtins[0]
		}
		title := wave3GTINPlain(it["title"], 240)
		brand := wave3GTINPlain(it["brand"], 140)
		model := wave3GTINPlain(it["model"], 120)
		category := wave3GTINPlain(it["category"], 180)
		desc := wave3GTINPlain(it["description"], 1200)
		asin := wave3GTINPlain(it["asin"], 32)
		if title == "" && gtin == "" {
			continue
		}

		rec := map[string]any{}
		if title != "" {
			rec["title"] = title
		}
		if gtin != "" {
			rec["gtin"] = gtin
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if model != "" {
			rec["model"] = model
		}
		if category != "" {
			rec["category"] = category
		}
		if asin != "" {
			rec["asin"] = asin
		}
		if desc != "" {
			rec["description"] = sliceRunesMax(desc, 260)
		}
		if lowP, okLow := wave3GTINFloatVal(it["lowest_recorded_price"]); okLow && lowP > 0 {
			rec["lowestPrice"] = fmt.Sprintf("%.2f", lowP)
		}
		if highP, okHigh := wave3GTINFloatVal(it["highest_recorded_price"]); okHigh && highP > 0 {
			rec["highestPrice"] = fmt.Sprintf("%.2f", highP)
		}
		records = append(records, rec)

		if offers, okOff := it["offers"].([]any); okOff {
			for _, offAny := range offers {
				if len(offerRows) >= 15 {
					break
				}
				off, okO := offAny.(map[string]any)
				if !okO {
					continue
				}
				merchant := wave3GTINPlain(off["merchant"], 100)
				cur := wave3GTINPlain(off["currency"], 8)
				if cur == "" {
					cur = "USD"
				}
				priceStr := "-"
				if p, okP := wave3GTINFloatVal(off["price"]); okP && p > 0 {
					priceStr = fmt.Sprintf("%.2f %s", p, cur)
				}
				cond := wave3GTINPlain(off["condition"], 48)
				wave3GTINAddLink(&links, seenLinks, wave3GTINStringVal(off["link"]), origURL)
				if merchant != "" {
					offerRows = append(offerRows, []string{
						escapeDeclMarkdownBrackets(merchant),
						escapeDeclMarkdownBrackets(priceStr),
						escapeDeclMarkdownBrackets(wave3GTINFirstNonEmpty(cond, "-")),
					})
				}
			}
		}
	}

	if len(records) == 0 {
		return nil, false
	}

	first := records[0]
	title := wave3GTINFirstNonEmpty(wave3GTINStringVal(first["title"]), "UPCitemdb Product")
	var bullets []string
	if g := wave3GTINStringVal(first["gtin"]); g != "" {
		bullets = append(bullets, "- **GTIN**: `"+g+"`")
	}
	if b := wave3GTINStringVal(first["brand"]); b != "" {
		bullets = append(bullets, "- **Brand**: "+escapeDeclMarkdownBrackets(b))
	}
	if m := wave3GTINStringVal(first["model"]); m != "" {
		bullets = append(bullets, "- **Model**: "+escapeDeclMarkdownBrackets(m))
	}
	if c := wave3GTINStringVal(first["category"]); c != "" {
		bullets = append(bullets, "- **Category**: "+escapeDeclMarkdownBrackets(c))
	}
	if lp := wave3GTINStringVal(first["lowestPrice"]); lp != "" {
		hp := wave3GTINStringVal(first["highestPrice"])
		if hp != "" && hp != lp {
			bullets = append(bullets, fmt.Sprintf("- **Recorded Price Range**: $%s - $%s", lp, hp))
		} else {
			bullets = append(bullets, fmt.Sprintf("- **Lowest Recorded Price**: $%s", lp))
		}
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	firstItemDesc := ""
	if firstMap, okFM := items[0].(map[string]any); okFM {
		firstItemDesc = wave3GTINPlain(firstMap["description"], 1200)
	}
	if firstItemDesc != "" {
		blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBlock(firstItemDesc))
	}
	if len(offerRows) > 0 {
		blocks = append(blocks, "## Merchant Offers\n\n"+formatDeclarativeGFMTable([]string{"Merchant", "Price", "Condition"}, offerRows))
	}

	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(firstItemDesc, 260),
		Author:      wave3GTINStringVal(first["brand"]),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     records,
	}, true
}

func frozenBatch33FormatBarcodeLookupJSONCore(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave3GTINJSONErrorOpts) {
		return nil, false
	}
	prods, okProds := obj["products"].([]any)
	if !okProds || len(prods) == 0 {
		return nil, false
	}

	reqBarcode := wave3GTINValidStrict(wave3GTINFirstNonEmpty(params["barcode"], wave3GTINExtractQueryParam(origURL, "barcode", "upc", "gtin")))
	var records []map[string]any
	var storeRows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, pAny := range prods {
		if len(records) >= wave3GTINMaxRecords {
			break
		}
		p, okP := pAny.(map[string]any)
		if !okP {
			continue
		}
		gtins := wave3GTINCollectStrictGTINs(p["barcode_number"], reqBarcode)
		gtin := ""
		if len(gtins) > 0 {
			gtin = gtins[0]
		}
		title := wave3GTINFirstNonEmpty(wave3GTINPlain(p["title"], 240), wave3GTINPlain(p["product_name"], 240))
		brand := wave3GTINFirstNonEmpty(wave3GTINPlain(p["brand"], 140), wave3GTINPlain(p["manufacturer"], 140))
		mpn := wave3GTINPlain(p["mpn"], 120)
		model := wave3GTINPlain(p["model"], 120)
		category := wave3GTINPlain(p["category"], 180)
		formats := wave3GTINPlain(p["barcode_formats"], 160)
		if title == "" && gtin == "" {
			continue
		}

		rec := map[string]any{}
		if title != "" {
			rec["title"] = title
		}
		if gtin != "" {
			rec["gtin"] = gtin
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if mpn != "" {
			rec["mpn"] = mpn
		}
		if model != "" {
			rec["model"] = model
		}
		if category != "" {
			rec["category"] = category
		}
		if formats != "" {
			rec["barcodeFormats"] = formats
		}
		records = append(records, rec)

		if stores, okSt := p["stores"].([]any); okSt {
			for _, stAny := range stores {
				if len(storeRows) >= 15 {
					break
				}
				st, okS := stAny.(map[string]any)
				if !okS {
					continue
				}
				stName := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(st["name"]), wave3GTINStringVal(st["store_name"])), 100)
				cur := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(st["currency"]), wave3GTINStringVal(st["currency_symbol"])), 8)
				price := wave3GTINPlain(wave3GTINFirstNonEmpty(wave3GTINStringVal(st["price"]), wave3GTINStringVal(st["store_price"])), 32)
				wave3GTINAddLink(&links, seenLinks, wave3GTINStringVal(st["link"]), origURL)
				if stName != "" {
					storeRows = append(storeRows, []string{
						escapeDeclMarkdownBrackets(stName),
						escapeDeclMarkdownBrackets(strings.TrimSpace(price + " " + cur)),
					})
				}
			}
		}
	}

	if len(records) == 0 {
		return nil, false
	}

	first := records[0]
	title := wave3GTINFirstNonEmpty(wave3GTINStringVal(first["title"]), "Barcode Lookup Product")
	var bullets []string
	if g := wave3GTINStringVal(first["gtin"]); g != "" {
		bullets = append(bullets, "- **GTIN**: `"+g+"`")
	}
	if f := wave3GTINStringVal(first["barcodeFormats"]); f != "" {
		bullets = append(bullets, "- **Barcode Formats**: "+escapeDeclMarkdownBrackets(f))
	}
	if b := wave3GTINStringVal(first["brand"]); b != "" {
		bullets = append(bullets, "- **Brand**: "+escapeDeclMarkdownBrackets(b))
	}
	if mpn := wave3GTINStringVal(first["mpn"]); mpn != "" {
		bullets = append(bullets, "- **MPN**: `"+sanitizeDeclInlineCodeVal(mpn)+"`")
	}
	if c := wave3GTINStringVal(first["category"]); c != "" {
		bullets = append(bullets, "- **Category**: "+escapeDeclMarkdownBrackets(c))
	}

	firstDesc := ""
	if p0, ok0 := prods[0].(map[string]any); ok0 {
		firstDesc = wave3GTINPlain(p0["description"], 1200)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if firstDesc != "" {
		blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBlock(firstDesc))
	}
	if len(storeRows) > 0 {
		blocks = append(blocks, "## Store Pricing\n\n"+formatDeclarativeGFMTable([]string{"Store", "Price"}, storeRows))
	}

	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(firstDesc, 260),
		Author:      wave3GTINStringVal(first["brand"]),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     records,
	}, true
}

func TestBatch33DOLEnforcementDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "dol-enforcement", "public-records/dol-enforcement", 3301, 1500, nil,
		frozenBatch33DOLJSON, acceptBatch33DSLParity)
}

func TestBatch33TMDBDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "tmdb", "commerce-social/tmdb", 3302, 1500, nil,
		frozenBatch33TMDBJSON, acceptBatch33DSLParity)
}

func TestBatch33FarcasterHubDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "farcaster-hub", "commerce-social/farcaster-hub", 3303, 1500, nil,
		frozenBatch33FarcasterJSON, acceptBatch33DSLParity)
}

func TestBatch33ProductHuntDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "product-hunt", "commerce-social/product-hunt", 3304, 1500, nil,
		frozenBatch33ProductHuntJSON, acceptBatch33DSLParity)
}

func TestBatch33SemanticScholarDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "semantic-scholar", "research-health/semantic-scholar", 3305, 1500, nil,
		frozenBatch33SemanticScholarJSON, acceptBatch33DSLParity)
}

func TestBatch33UnpaywallDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "unpaywall", "research-health/unpaywall", 3306, 1500, nil,
		frozenBatch33UnpaywallJSON, acceptBatch33DSLParity)
}

func TestBatch33CoreACDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "core-ac", "research-health/core-ac", 3307, 1500, nil,
		frozenBatch33CoreACJSON, acceptBatch33DSLParity)
}

func TestBatch33NASAADSDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "nasa-ads", "research-health/nasa-ads", 3308, 1500, nil,
		frozenBatch33NASAADSJSON, acceptBatch33DSLParity)
}

func TestBatch33GS1USDataHubDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "gs1-us-datahub", "commerce-social/gs1-us-datahub", 3309, 1500, nil,
		frozenBatch33GS1USJSON, acceptBatch33DSLParity)
}

func TestBatch33UPCItemDBDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "upcitemdb-barcodelookup", "commerce-social/upcitemdb-barcodelookup", 3310, 1500,
		func(u string) bool { return strings.Contains(u, "upcitemdb.com") },
		frozenBatch33UPCItemDBJSON, acceptBatch33DSLParity)
}

func TestBatch33BarcodeLookupDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "upcitemdb-barcodelookup", "commerce-social/upcitemdb-barcodelookup", 3311, 1500,
		func(u string) bool { return strings.Contains(u, "barcodelookup.com") },
		frozenBatch33BarcodeLookupJSON, acceptBatch33DSLParity)
}
