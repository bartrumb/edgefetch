package extract

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// DSL v2 batch 31 parity: frozen copies of the 10 deleted Wave 2C / Wave 3 JSON formatters
// (epa_envirofacts_json, fema_openfema_json, ridb_json, usfs_blm_trails_json, nasa_apis_json,
// vendor_csaf_json, tvmaze_json, youtube_data_api_json, tumblr_api_json, beehiiv_api_json),
// verified against the live pure-data dslV2 manifests across 15,000 fixture-seeded
// differential JSON mutation trials.

var frozenBatch31RxISODuration = newLazyRegexp(`^P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)

func frozenBatch31FormatISODuration(raw string) string {
	s := strings.TrimSpace(raw)
	m := frozenBatch31RxISODuration.FindStringSubmatch(s)
	if len(m) == 0 {
		return s
	}
	days, _ := strconv.Atoi(m[1])
	hrs, _ := strconv.Atoi(m[2])
	mins, _ := strconv.Atoi(m[3])
	secs, _ := strconv.Atoi(m[4])
	hrs += days * 24
	if hrs > 0 {
		return fmt.Sprintf("%d:%02d:%02d (%s)", hrs, mins, secs, s)
	}
	return fmt.Sprintf("%d:%02d (%s)", mins, secs, s)
}

func frozenBatch31ExtractTumblrNPFText(post map[string]any) string {
	var parts []string
	if content, ok := post["content"].([]any); ok {
		for _, rawBlock := range content {
			if b, ok := rawBlock.(map[string]any); ok {
				if txt := wave3SocialPlain(b["text"], 800); txt != "" {
					parts = append(parts, txt)
				}
			}
		}
	}
	if trail, ok := post["trail"].([]any); ok && len(parts) == 0 {
		for _, rawTr := range trail {
			if tr, ok := rawTr.(map[string]any); ok {
				if txt := wave3SocialPlain(tr["content_raw"], 800); txt != "" {
					parts = append(parts, txt)
				} else if txt := wave3SocialPlain(tr["content"], 800); txt != "" {
					parts = append(parts, txt)
				}
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

// 1. epa_envirofacts_json (research-health/epa-envirofacts-echo)
func frozenBatch31EpaEnvirofactsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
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
			facID := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(m["tri_facility_id"], 64),
				wave2cSciencePlain(m["facility_id"], 64),
				wave2cSciencePlain(m["registry_id"], 64),
				wave2cSciencePlain(m["pgm_sys_id"], 64),
				wave2cSciencePlain(m["id"], 64),
			)
			facName := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(m["facility_name"], 200),
				wave2cSciencePlain(m["name"], 200),
				wave2cSciencePlain(m["parent_co_name"], 200),
			)
			city := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["city_name"], 80), wave2cSciencePlain(m["city"], 80))
			state := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["state_abbr"], 16), wave2cSciencePlain(m["state"], 16))
			zip := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["zip_code"], 16), wave2cSciencePlain(m["zip"], 16))
			addr := wave2cSciencePlain(m["street_address"], 160)
			if facID == "" && facName == "" {
				continue
			}
			rec := map[string]any{
				"source": "epa-envirofacts-echo",
			}
			if facID != "" {
				rec["facilityId"] = facID
			}
			if facName != "" {
				rec["facilityName"] = facName
			}
			if addr != "" {
				rec["streetAddress"] = addr
			}
			if city != "" {
				rec["city"] = city
			}
			if state != "" {
				rec["state"] = state
			}
			if zip != "" {
				rec["zip"] = zip
			}
			if lat, lon, okC := wave2cScienceValidateCoords(m["pref_latitude"], m["pref_longitude"]); okC {
				rec["lat"] = lat
				rec["lon"] = lon
			} else if lat, lon, okC2 := wave2cScienceValidateCoords(m["latitude83"], m["longitude83"]); okC2 {
				rec["lat"] = lat
				rec["lon"] = lon
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(facID, "-"),
				wave2cScienceFirstNonEmpty(facName, "-"),
				wave2cScienceFirstNonEmpty(city, "-"),
				wave2cScienceFirstNonEmpty(state, "-"),
				wave2cScienceFirstNonEmpty(zip, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "EPA Envirofacts Facilities"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d facilities", len(recs), len(arr)),
			"## Facilities\n\n" + formatDeclarativeGFMTable([]string{"Facility ID", "Facility Name", "City", "State", "ZIP"}, rows),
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
		return frozenBatch30Finalize(doc, true, wave2cScienceFinalizeOpts)
	}

	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}
	resObj, okRes := obj["Results"].(map[string]any)
	if !okRes || resObj == nil {
		return nil, false
	}
	if errVal, hasErr := resObj["Error"]; hasErr && errVal != nil {
		return nil, false
	}
	if errMsg, hasEM := resObj["ErrorMessage"]; hasEM && wave2cSciencePlain(errMsg, 100) != "" {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	if facArr, okF := resObj["Facilities"].([]any); okF && len(facArr) > 0 {
		for _, item := range facArr {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			fm, okFM := item.(map[string]any)
			if !okFM {
				continue
			}
			fid := wave2cScienceFirstNonEmpty(wave2cSciencePlain(fm["RegistryID"], 64), wave2cSciencePlain(fm["SourceID"], 64))
			fname := wave2cSciencePlain(fm["FacName"], 200)
			city := wave2cSciencePlain(fm["FacCity"], 80)
			state := wave2cSciencePlain(fm["FacState"], 16)
			zip := wave2cSciencePlain(fm["FacZip"], 16)
			if fid == "" && fname == "" {
				continue
			}
			rec := map[string]any{
				"source":       "epa-envirofacts-echo",
				"registryId":   fid,
				"facilityName": fname,
			}
			if city != "" {
				rec["city"] = city
			}
			if state != "" {
				rec["state"] = state
			}
			if zip != "" {
				rec["zip"] = zip
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(fid, "-"),
				wave2cScienceFirstNonEmpty(fname, "-"),
				wave2cScienceFirstNonEmpty(city, "-"),
				wave2cScienceFirstNonEmpty(state, "-"),
				wave2cScienceFirstNonEmpty(zip, "-"),
			})
		}
	} else if fi, okFI := resObj["FacilityInfo"].(map[string]any); okFI {
		fid := wave2cScienceFirstNonEmpty(wave2cSciencePlain(fi["RegistryID"], 64), wave2cSciencePlain(fi["SourceID"], 64))
		fname := wave2cSciencePlain(fi["FacName"], 200)
		city := wave2cSciencePlain(fi["FacCity"], 80)
		state := wave2cSciencePlain(fi["FacState"], 16)
		zip := wave2cSciencePlain(fi["FacZip"], 16)
		if fid != "" || fname != "" {
			rec := map[string]any{
				"source":       "epa-envirofacts-echo",
				"registryId":   fid,
				"facilityName": fname,
			}
			if city != "" {
				rec["city"] = city
			}
			if state != "" {
				rec["state"] = state
			}
			if zip != "" {
				rec["zip"] = zip
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(fid, "-"),
				wave2cScienceFirstNonEmpty(fname, "-"),
				wave2cScienceFirstNonEmpty(city, "-"),
				wave2cScienceFirstNonEmpty(state, "-"),
				wave2cScienceFirstNonEmpty(zip, "-"),
			})
		}
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "EPA ECHO Facility Report"
	if len(recs) == 1 {
		if fn, _ := recs[0]["facilityName"].(string); fn != "" {
			title = fn + " — EPA ECHO"
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		"## Facilities\n\n" + formatDeclarativeGFMTable([]string{"Registry ID", "Facility", "City", "State", "ZIP"}, rows),
	}
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cScienceIntPtr(len(recs)),
		Returned:  wave2cScienceIntPtr(len(recs)),
		Truncated: wave2cScienceBoolPtr(false),
	}
	return frozenBatch30Finalize(doc, true, wave2cScienceFinalizeOpts)
}

// 2. fema_openfema_json (public-records/fema-openfema)
func frozenBatch31FemaOpenFemaJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}
	if errVal, hasErr := obj["err"]; hasErr && errVal != nil {
		return nil, false
	}

	entityName := ""
	totalCount := 0
	if meta, okM := obj["metadata"].(map[string]any); okM {
		entityName = wave2cSciencePlain(meta["entityname"], 80)
		if c, okC := wave2cScienceParseFloat(meta["count"]); okC && int(c) > 0 {
			totalCount = int(c)
		}
	}

	var rowsArr []any
	if entityName != "" {
		if arr, okArr := obj[entityName].([]any); okArr {
			rowsArr = arr
		}
	}
	if len(rowsArr) == 0 {
		keys := make([]string, 0, len(obj))
		for k := range obj {
			if k != "metadata" {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			if arr, okArr := obj[k].([]any); okArr && len(arr) > 0 {
				if entityName == "" {
					entityName = k
				}
				rowsArr = arr
				break
			}
		}
	}
	if len(rowsArr) == 0 {
		return nil, false
	}
	if len(rowsArr) > totalCount {
		totalCount = len(rowsArr)
	}

	var recs []map[string]any
	var rows [][]string
	isDisasters := strings.EqualFold(entityName, "DisasterDeclarationsSummaries")

	for _, item := range rowsArr {
		if len(recs) >= wave2cScienceMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		if isDisasters || m["disasterNumber"] != nil || m["declarationTitle"] != nil {
			isDisasters = true
			declID := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["femaDeclarationString"], 48), wave2cSciencePlain(m["disasterNumber"], 32))
			state := wave2cSciencePlain(m["state"], 16)
			incType := wave2cSciencePlain(m["incidentType"], 48)
			declTitle := wave2cSciencePlain(m["declarationTitle"], 180)
			area := wave2cSciencePlain(m["designatedArea"], 120)
			declDate := wave2cScienceNormalizeDate(jsonScalarToString(m["declarationDate"]))
			if declID == "" && declTitle == "" {
				continue
			}
			rec := map[string]any{
				"source": "fema-openfema",
				"entity": wave2cScienceFirstNonEmpty(entityName, "DisasterDeclarationsSummaries"),
			}
			if declID != "" {
				rec["declaration"] = declID
			}
			if declTitle != "" {
				rec["title"] = declTitle
			}
			if state != "" {
				rec["state"] = state
			}
			if incType != "" {
				rec["incidentType"] = incType
			}
			if area != "" {
				rec["designatedArea"] = area
			}
			if declDate != "" {
				rec["declarationDate"] = declDate
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(declID, "-"),
				wave2cScienceFirstNonEmpty(state, "-"),
				wave2cScienceFirstNonEmpty(incType, "-"),
				wave2cScienceFirstNonEmpty(declTitle, "-"),
				wave2cScienceFirstNonEmpty(declDate, "-"),
			})
			continue
		}

		id := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["id"], 64), wave2cSciencePlain(m["disasterNumber"], 32))
		label := wave2cScienceFirstNonEmpty(
			wave2cSciencePlain(m["title"], 180),
			wave2cSciencePlain(m["projectTitle"], 180),
			wave2cSciencePlain(m["name"], 180),
			wave2cSciencePlain(m["incidentType"], 120),
		)
		state := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["state"], 32), wave2cSciencePlain(m["stateCode"], 16))
		dt := wave2cScienceNormalizeDate(wave2cScienceFirstNonEmpty(jsonScalarToString(m["declarationDate"]), jsonScalarToString(m["lastRefresh"])))
		if id == "" && label == "" && state == "" {
			continue
		}
		rec := map[string]any{
			"source": "fema-openfema",
			"entity": entityName,
		}
		if id != "" {
			rec["id"] = id
		}
		if label != "" {
			rec["title"] = label
		}
		if state != "" {
			rec["state"] = state
		}
		if dt != "" {
			rec["date"] = dt
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cScienceFirstNonEmpty(id, "-"),
			wave2cScienceFirstNonEmpty(label, "-"),
			wave2cScienceFirstNonEmpty(state, "-"),
			wave2cScienceFirstNonEmpty(dt, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "OpenFEMA Dataset"
	if entityName != "" {
		title = "OpenFEMA — " + entityName
	}
	headers := []string{"ID", "Title", "State", "Date"}
	if isDisasters {
		headers = []string{"Declaration", "State", "Incident", "Title", "Date"}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d records", len(recs), totalCount),
		"## Records\n\n" + formatDeclarativeGFMTable(headers, rows),
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cScienceIntPtr(totalCount),
		Returned:  wave2cScienceIntPtr(len(recs)),
		Truncated: wave2cScienceBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return frozenBatch30Finalize(doc, true, wave2cScienceFinalizeOpts)
}

// 3. ridb_json (public-records/recreation-gov-ridb)
func frozenBatch31RidbJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}
	if msg := wave2cScienceFirstNonEmpty(wave2cSciencePlain(obj["message"], 120), wave2cSciencePlain(obj["Message"], 120)); msg != "" && obj["RECDATA"] == nil && obj["FacilityID"] == nil && obj["RecAreaID"] == nil {
		return nil, false
	}

	var items []any
	totalCount := 0
	if recData, hasRecData := obj["RECDATA"].([]any); hasRecData {
		if len(recData) == 0 {
			return nil, false
		}
		items = recData
		totalCount = len(recData)
		if md, okMD := obj["METADATA"].(map[string]any); okMD {
			if res, okR := md["RESULTS"].(map[string]any); okR {
				if tc, okTC := wave2cScienceParseFloat(res["TOTAL_COUNT"]); okTC && int(tc) > totalCount {
					totalCount = int(tc)
				}
			}
		}
	} else if obj["FacilityID"] != nil || obj["RecAreaID"] != nil || obj["CampsiteID"] != nil {
		items = []any{obj}
		totalCount = 1
	} else {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, item := range items {
		if len(recs) >= wave2cScienceMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		id := wave2cScienceFirstNonEmpty(
			wave2cSciencePlain(m["FacilityID"], 32),
			wave2cSciencePlain(m["RecAreaID"], 32),
			wave2cSciencePlain(m["CampsiteID"], 32),
		)
		name := wave2cScienceFirstNonEmpty(
			wave2cSciencePlain(m["FacilityName"], 200),
			wave2cSciencePlain(m["RecAreaName"], 200),
			wave2cSciencePlain(m["CampsiteName"], 200),
		)
		kind := wave2cScienceFirstNonEmpty(
			wave2cSciencePlain(m["FacilityTypeDescription"], 64),
			wave2cSciencePlain(m["CampsiteType"], 64),
			"Recreation Area",
		)
		descRaw := wave2cScienceFirstNonEmpty(jsonScalarToString(m["FacilityDescription"]), jsonScalarToString(m["RecAreaDescription"]))
		desc := SanitizeSchemaPlainField(stripTagsInlineLinear(descRaw), 600)
		if id == "" && name == "" {
			continue
		}
		rec := map[string]any{
			"source": "recreation-gov-ridb",
			"id":     id,
			"name":   name,
			"type":   kind,
		}
		if b, okB := m["Reservable"].(bool); okB {
			rec["reservable"] = b
		}
		if lat, lon, okC := wave2cScienceValidateCoords(m["FacilityLatitude"], m["FacilityLongitude"]); okC {
			rec["lat"] = lat
			rec["lon"] = lon
		} else if lat, lon, okC2 := wave2cScienceValidateCoords(m["RecAreaLatitude"], m["RecAreaLongitude"]); okC2 {
			rec["lat"] = lat
			rec["lon"] = lon
		}
		if desc != "" && len(items) == 1 {
			rec["description"] = desc
		}
		if m["FacilityID"] != nil && id != "" {
			wave2cScienceAddLink(&links, seen, "https://www.recreation.gov/camping/campgrounds/"+url.PathEscape(id), origURL)
		}
		recs = append(recs, rec)
		resStr := "-"
		if b, okB := m["Reservable"].(bool); okB {
			if b {
				resStr = "Yes"
			} else {
				resStr = "No"
			}
		}
		rows = append(rows, []string{
			wave2cScienceFirstNonEmpty(id, "-"),
			wave2cScienceFirstNonEmpty(name, "-"),
			kind,
			resStr,
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "Recreation.gov RIDB Facilities"
	if len(recs) == 1 {
		if n, _ := recs[0]["name"].(string); n != "" {
			title = n
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d records", len(recs), totalCount),
		"## Facilities\n\n" + formatDeclarativeGFMTable([]string{"ID", "Name", "Type", "Reservable"}, rows),
	}
	if len(items) == 1 {
		if d, _ := recs[0]["description"].(string); d != "" {
			blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBrackets(d))
		}
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cScienceIntPtr(totalCount),
		Returned:  wave2cScienceIntPtr(len(recs)),
		Truncated: wave2cScienceBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return frozenBatch30Finalize(doc, true, wave2cScienceFinalizeOpts)
}

// 4. usfs_blm_trails_json (public-records/usfs-blm-trails)
func frozenBatch31UsfsBlmTrailsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}

	if features, hasFeat := obj["features"].([]any); hasFeat {
		if len(features) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, item := range features {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			fm, okFM := item.(map[string]any)
			if !okFM {
				continue
			}
			attrs, okA := fm["attributes"].(map[string]any)
			if !okA || len(attrs) == 0 {
				continue
			}
			name := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(attrs["trail_name"], 200),
				wave2cSciencePlain(attrs["TRAIL_NAME"], 200),
				wave2cSciencePlain(attrs["RecAreaName"], 200),
				wave2cSciencePlain(attrs["ROUTE_NAME"], 200),
				wave2cSciencePlain(attrs["NAME"], 200),
				wave2cSciencePlain(attrs["name"], 200),
			)
			code := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(attrs["trail_no"], 64),
				wave2cSciencePlain(attrs["TRAIL_NO"], 64),
				wave2cSciencePlain(attrs["RecAreaID"], 64),
				wave2cSciencePlain(attrs["ROUTE_ID"], 64),
				wave2cSciencePlain(attrs["OBJECTID"], 32),
			)
			kind := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(attrs["trail_type"], 80),
				wave2cSciencePlain(attrs["PLAN_ROUTE_DSGNTN"], 80),
				wave2cSciencePlain(attrs["ActivityNames"], 120),
				wave2cSciencePlain(attrs["trail_class"], 64),
			)
			admin := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(attrs["admin_org"], 80),
				wave2cSciencePlain(attrs["managing_org"], 80),
				wave2cSciencePlain(attrs["State"], 32),
				wave2cSciencePlain(attrs["ADMIN_ST"], 32),
			)
			surface := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(attrs["trail_surface"], 64),
				wave2cSciencePlain(attrs["StayLimit"], 64),
			)
			length := wave2cSciencePlain(attrs["segment_length"], 32)
			if name == "" && code == "" {
				continue
			}
			rec := map[string]any{
				"source": "usfs-blm-trails",
				"kind":   "feature",
			}
			if code != "" {
				rec["id"] = code
			}
			if name != "" {
				rec["name"] = name
			}
			if kind != "" {
				rec["classification"] = kind
			}
			if admin != "" {
				rec["admin"] = admin
			}
			if surface != "" {
				rec["surface"] = surface
			}
			if length != "" {
				if lf, okLF := wave2cScienceParseFloat(length); okLF && lf >= 0 {
					rec["lengthMiles"] = lf
				}
			}
			if geom, okG := fm["geometry"].(map[string]any); okG {
				if lat, lon, okC := wave2cScienceValidateCoords(geom["y"], geom["x"]); okC {
					rec["lat"] = lat
					rec["lon"] = lon
				}
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(code, "-"),
				wave2cScienceFirstNonEmpty(name, "-"),
				wave2cScienceFirstNonEmpty(kind, "-"),
				wave2cScienceFirstNonEmpty(admin, "-"),
				wave2cScienceFirstNonEmpty(surface, length, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "USFS / BLM Trails & Recreation Features"
		if len(recs) == 1 {
			if n, _ := recs[0]["name"].(string); n != "" {
				title = n
			}
		}
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(title),
			fmt.Sprintf("- **Returned**: %d of %d features", len(recs), len(features)),
			"## Features\n\n" + formatDeclarativeGFMTable([]string{"ID", "Name", "Type / Activities", "Admin / State", "Surface / Length"}, rows),
		}
		truncated := len(features) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2cScienceIntPtr(len(features)),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return frozenBatch30Finalize(doc, true, wave2cScienceFinalizeOpts)
	}

	layerName := wave2cScienceFirstNonEmpty(
		wave2cSciencePlain(obj["name"], 200),
		wave2cSciencePlain(obj["mapName"], 200),
		wave2cSciencePlain(obj["serviceDescription"], 200),
	)
	geomType := wave2cSciencePlain(obj["geometryType"], 64)
	fieldsArr, _ := obj["fields"].([]any)
	layersArr, _ := obj["layers"].([]any)
	if layerName == "" && len(fieldsArr) == 0 && len(layersArr) == 0 {
		return nil, false
	}

	title := wave2cScienceFirstNonEmpty(layerName, "USFS / BLM ArcGIS Service")
	var bullets []string
	if geomType != "" {
		bullets = append(bullets, "- **Geometry Type**: `"+geomType+"`")
	}
	if copyTxt := wave2cSciencePlain(obj["copyrightText"], 200); copyTxt != "" {
		bullets = append(bullets, "- **Attribution**: "+copyTxt)
	}
	if maxRec := wave2cSciencePlain(obj["maxRecordCount"], 16); maxRec != "" {
		bullets = append(bullets, "- **Max Record Count**: "+maxRec)
	}

	var recs []map[string]any
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}

	if len(fieldsArr) > 0 {
		var rows [][]string
		for _, item := range fieldsArr {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			fm, okFM := item.(map[string]any)
			if !okFM {
				continue
			}
			fn := wave2cSciencePlain(fm["name"], 80)
			fa := wave2cSciencePlain(fm["alias"], 120)
			ft := strings.TrimPrefix(wave2cSciencePlain(fm["type"], 64), "esriFieldType")
			if fn == "" {
				continue
			}
			recs = append(recs, map[string]any{
				"source": "usfs-blm-trails",
				"kind":   "field",
				"name":   fn,
				"alias":  fa,
				"type":   ft,
			})
			rows = append(rows, []string{"`" + fn + "`", wave2cScienceFirstNonEmpty(fa, "-"), wave2cScienceFirstNonEmpty(ft, "-")})
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Layer Fields\n\n"+formatDeclarativeGFMTable([]string{"Field", "Alias", "Type"}, rows))
		}
	} else if len(layersArr) > 0 {
		var rows [][]string
		for _, item := range layersArr {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			lm, okLM := item.(map[string]any)
			if !okLM {
				continue
			}
			lid := wave2cSciencePlain(lm["id"], 16)
			lname := wave2cSciencePlain(lm["name"], 160)
			if lname == "" {
				continue
			}
			recs = append(recs, map[string]any{
				"source": "usfs-blm-trails",
				"kind":   "layer",
				"id":     lid,
				"name":   lname,
			})
			rows = append(rows, []string{wave2cScienceFirstNonEmpty(lid, "0"), lname})
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Sublayers\n\n"+formatDeclarativeGFMTable([]string{"ID", "Layer"}, rows))
		}
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{
			"source": "usfs-blm-trails",
			"kind":   "service",
			"name":   title,
		})
	}
	totalItems := len(fieldsArr)
	if totalItems == 0 {
		totalItems = len(layersArr)
	}
	if totalItems == 0 {
		totalItems = len(recs)
	}
	truncated := totalItems > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cScienceIntPtr(totalItems),
		Returned:  wave2cScienceIntPtr(len(recs)),
		Truncated: wave2cScienceBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return frozenBatch30Finalize(doc, true, wave2cScienceFinalizeOpts)
}

// 5. nasa_apis_json (research-health/nasa-apis)
func frozenBatch31NasaApisJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if arr, isArr := parsed.([]any); isArr {
		if len(arr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range arr {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM || wave2cScienceIsGenericError(m) {
				continue
			}
			if ident := wave2cSciencePlain(m["identifier"], 64); ident != "" {
				caption := wave2cSciencePlain(m["caption"], 200)
				img := wave2cSciencePlain(m["image"], 120)
				dt := wave2cScienceNormalizeDate(jsonScalarToString(m["date"]))
				rec := map[string]any{
					"source":     "nasa-apis",
					"kind":       "epic",
					"identifier": ident,
				}
				if caption != "" {
					rec["caption"] = caption
				}
				if img != "" {
					rec["image"] = img
				}
				if dt != "" {
					rec["date"] = dt
				}
				recs = append(recs, rec)
				rows = append(rows, []string{ident, wave2cScienceFirstNonEmpty(dt, "-"), wave2cScienceFirstNonEmpty(img, "-"), wave2cScienceFirstNonEmpty(caption, "-")})
				continue
			}
			if title := wave2cSciencePlain(m["title"], 200); title != "" {
				dt := wave2cScienceNormalizeDate(jsonScalarToString(m["date"]))
				mediaType := wave2cSciencePlain(m["media_type"], 32)
				imgURL := SanitizeSchemaHTTPSURL(jsonScalarToString(m["url"]), origURL)
				rec := map[string]any{
					"source": "nasa-apis",
					"kind":   "apod",
					"title":  title,
				}
				if dt != "" {
					rec["date"] = dt
				}
				if mediaType != "" {
					rec["mediaType"] = mediaType
				}
				if imgURL != "" {
					rec["url"] = imgURL
					wave2cScienceAddLink(&links, seen, imgURL, origURL)
				}
				recs = append(recs, rec)
				rows = append(rows, []string{wave2cScienceFirstNonEmpty(dt, "-"), title, wave2cScienceFirstNonEmpty(mediaType, "-")})
			}
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "NASA API Imagery"
		headers := []string{"Date", "Title", "Media Type"}
		if recs[0]["kind"] == "epic" {
			title = "NASA EPIC Earth Polychromatic Imagery"
			headers = []string{"Identifier", "Date", "Image", "Caption"}
		}
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d items", len(recs), len(arr)),
			"## Items\n\n" + formatDeclarativeGFMTable(headers, rows),
		}
		truncated := len(arr) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cScienceIntPtr(len(arr)),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return frozenBatch30Finalize(doc, true, wave2cScienceFinalizeOpts)
	}

	obj, ok := parsed.(map[string]any)
	if !ok || wave2cScienceIsGenericError(obj) {
		return nil, false
	}

	if apTitle := wave2cSciencePlain(obj["title"], 240); apTitle != "" && (obj["explanation"] != nil || obj["media_type"] != nil) {
		dt := wave2cScienceNormalizeDate(jsonScalarToString(obj["date"]))
		expl := wave2cSciencePlain(obj["explanation"], 2500)
		mediaType := wave2cSciencePlain(obj["media_type"], 32)
		copyright := wave2cSciencePlain(obj["copyright"], 120)
		u := SanitizeSchemaHTTPSURL(jsonScalarToString(obj["url"]), origURL)
		hd := SanitizeSchemaHTTPSURL(jsonScalarToString(obj["hdurl"]), origURL)
		var bullets []string
		if dt != "" {
			bullets = append(bullets, "- **Date**: "+dt)
		}
		if mediaType != "" {
			bullets = append(bullets, "- **Media Type**: `"+mediaType+"`")
		}
		if copyright != "" {
			bullets = append(bullets, "- **Copyright**: "+copyright)
		}
		if u != "" {
			bullets = append(bullets, "- **URL**: "+u)
		}
		if hd != "" {
			bullets = append(bullets, "- **HD URL**: "+hd)
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(apTitle)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if expl != "" {
			blocks = append(blocks, "## Explanation\n\n"+escapeDeclMarkdownBrackets(expl))
		}
		var links []string
		seen := make(map[string]bool)
		wave2cScienceAddLink(&links, seen, u, origURL)
		wave2cScienceAddLink(&links, seen, hd, origURL)
		rec := map[string]any{
			"source": "nasa-apis",
			"kind":   "apod",
			"title":  apTitle,
		}
		if dt != "" {
			rec["date"] = dt
		}
		if mediaType != "" {
			rec["mediaType"] = mediaType
		}
		if u != "" {
			rec["url"] = u
		}
		doc := &DeclarativeFormattedDoc{
			Title:         apTitle,
			Description:   sliceRunesMax(expl, 260),
			Author:        copyright,
			PublishedTime: dt,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       []map[string]any{rec},
			Total:         wave2cScienceIntPtr(1),
			Returned:      wave2cScienceIntPtr(1),
			Truncated:     wave2cScienceBoolPtr(false),
		}
		return frozenBatch30Finalize(doc, true, wave2cScienceFinalizeOpts)
	}

	if neoMap, hasNeo := obj["near_earth_objects"].(map[string]any); hasNeo && len(neoMap) > 0 {
		dates := make([]string, 0, len(neoMap))
		for dk := range neoMap {
			dates = append(dates, dk)
		}
		sort.Strings(dates)

		totalCount := 0
		if ec, okEC := wave2cScienceParseFloat(obj["element_count"]); okEC && int(ec) > 0 {
			totalCount = int(ec)
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		counted := 0
		for _, dk := range dates {
			arr, okArr := neoMap[dk].([]any)
			if !okArr {
				continue
			}
			counted += len(arr)
			for _, item := range arr {
				if len(recs) >= wave2cScienceMaxRecords {
					continue
				}
				nm, okNM := item.(map[string]any)
				if !okNM {
					continue
				}
				nid := wave2cSciencePlain(nm["id"], 32)
				name := wave2cSciencePlain(nm["name"], 120)
				if nid == "" && name == "" {
					continue
				}
				haz := false
				if b, okB := nm["is_potentially_hazardous_asteroid"].(bool); okB {
					haz = b
				}
				magH := ""
				if mh, okMH := wave2cScienceParseFloat(nm["absolute_magnitude_h"]); okMH {
					magH = fmt.Sprintf("%.2f", mh)
				}
				missKm := ""
				appDate := wave2cScienceNormalizeDate(dk)
				if caArr, okCA := nm["close_approach_data"].([]any); okCA && len(caArr) > 0 {
					if ca0, ok0 := caArr[0].(map[string]any); ok0 {
						if ad := wave2cScienceNormalizeDate(jsonScalarToString(ca0["close_approach_date"])); ad != "" {
							appDate = ad
						}
						if md, okMD := ca0["miss_distance"].(map[string]any); okMD {
							if mk, okMK := wave2cScienceParseFloat(md["kilometers"]); okMK && mk >= 0 {
								missKm = fmt.Sprintf("%.0f km", mk)
							}
						}
					}
				}
				rec := map[string]any{
					"source":    "nasa-apis",
					"kind":      "neo",
					"id":        nid,
					"name":      name,
					"hazardous": haz,
				}
				if appDate != "" {
					rec["closeApproachDate"] = appDate
				}
				if magH != "" {
					rec["absoluteMagnitudeH"] = magH
				}
				if missKm != "" {
					rec["missDistance"] = missKm
				}
				if jpl := SanitizeSchemaHTTPSURL(jsonScalarToString(nm["nasa_jpl_url"]), origURL); jpl != "" {
					rec["url"] = jpl
					wave2cScienceAddLink(&links, seen, jpl, origURL)
				}
				recs = append(recs, rec)
				hazStr := "No"
				if haz {
					hazStr = "Yes"
				}
				rows = append(rows, []string{
					wave2cScienceFirstNonEmpty(name, nid),
					wave2cScienceFirstNonEmpty(appDate, "-"),
					wave2cScienceFirstNonEmpty(magH, "-"),
					wave2cScienceFirstNonEmpty(missKm, "-"),
					hazStr,
				})
			}
		}
		if len(recs) == 0 {
			return nil, false
		}
		if counted > totalCount {
			totalCount = counted
		}
		title := "NASA Near-Earth Objects (NeoWs)"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d objects", len(recs), totalCount),
			"## Close Approaches\n\n" + formatDeclarativeGFMTable([]string{"Object", "Approach Date", "Abs Mag (H)", "Miss Distance", "Hazardous"}, rows),
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cScienceIntPtr(totalCount),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return frozenBatch30Finalize(doc, true, wave2cScienceFinalizeOpts)
	}

	if coll, okCol := obj["collection"].(map[string]any); okCol {
		items, okItems := coll["items"].([]any)
		if !okItems || len(items) == 0 {
			return nil, false
		}
		totalCount := len(items)
		if meta, okM := coll["metadata"].(map[string]any); okM {
			if th, okTH := wave2cScienceParseFloat(meta["total_hits"]); okTH && int(th) > totalCount {
				totalCount = int(th)
			}
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range items {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			im, okIM := item.(map[string]any)
			if !okIM {
				continue
			}
			dataArr, _ := im["data"].([]any)
			if len(dataArr) == 0 {
				continue
			}
			d0, okD0 := dataArr[0].(map[string]any)
			if !okD0 {
				continue
			}
			nasaID := wave2cSciencePlain(d0["nasa_id"], 80)
			itTitle := wave2cSciencePlain(d0["title"], 200)
			mediaType := wave2cSciencePlain(d0["media_type"], 32)
			center := wave2cSciencePlain(d0["center"], 32)
			created := wave2cScienceNormalizeDate(jsonScalarToString(d0["date_created"]))
			if nasaID == "" && itTitle == "" {
				continue
			}
			rec := map[string]any{
				"source": "nasa-apis",
				"kind":   "image-library",
			}
			if nasaID != "" {
				rec["nasaId"] = nasaID
			}
			if itTitle != "" {
				rec["title"] = itTitle
			}
			if mediaType != "" {
				rec["mediaType"] = mediaType
			}
			if center != "" {
				rec["center"] = center
			}
			if created != "" {
				rec["dateCreated"] = created
			}
			if href := SanitizeSchemaHTTPSURL(jsonScalarToString(im["href"]), origURL); href != "" {
				rec["assetCollectionUrl"] = href
				wave2cScienceAddLink(&links, seen, href, origURL)
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(nasaID, "-"),
				wave2cScienceFirstNonEmpty(itTitle, "-"),
				wave2cScienceFirstNonEmpty(mediaType, "-"),
				wave2cScienceFirstNonEmpty(center, "-"),
				wave2cScienceFirstNonEmpty(created, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "NASA Image & Video Library Search"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Returned**: %d of %d results", len(recs), totalCount),
			"## Media Items\n\n" + formatDeclarativeGFMTable([]string{"NASA ID", "Title", "Type", "Center", "Date"}, rows),
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cScienceIntPtr(totalCount),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return frozenBatch30Finalize(doc, true, wave2cScienceFinalizeOpts)
	}

	return nil, false
}

// 6. vendor_csaf_json (developer/vendor-csaf)
func frozenBatch31VendorCSAFJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave3SecJSONErrOpts) {
		return nil, false
	}

	if _, hasCanon := obj["canonical_url"]; hasCanon || obj["distributions"] != nil || obj["metadata_version"] != nil {
		canon := SanitizeSchemaHTTPSURL(wave3SecStringVal(obj["canonical_url"]), origURL)
		metaVer := wave3SecPlain(obj["metadata_version"], 24)
		role := wave3SecPlain(obj["role"], 48)
		lastUpd := wave3SecNormalizeDate(wave3SecStringVal(obj["last_updated"]))
		pubMap, _ := obj["publisher"].(map[string]any)
		pubName := wave3SecPlain(pubMap["name"], 120)
		pubNS := SanitizeSchemaHTTPSURL(wave3SecStringVal(pubMap["namespace"]), origURL)
		contact := wave3SecPlain(pubMap["contact_details"], 200)

		var links []string
		seen := make(map[string]bool)
		wave3SecAddLink(&links, seen, canon, origURL)
		wave3SecAddLink(&links, seen, pubNS, origURL)

		var records []map[string]any
		var distRows [][]string
		if distArr, okD := obj["distributions"].([]any); okD {
			for _, rd := range distArr {
				if len(records) >= wave3SecMaxRecords {
					break
				}
				dm, okDM := rd.(map[string]any)
				if !okDM {
					continue
				}
				dirURL := SanitizeSchemaHTTPSURL(wave3SecStringVal(dm["directory_url"]), origURL)
				wave3SecAddLink(&links, seen, dirURL, origURL)
				rolieFeeds := 0
				if rolie, okR := dm["rolie"].(map[string]any); okR {
					if feeds, okF := rolie["feeds"].([]any); okF {
						rolieFeeds = len(feeds)
						for _, rf := range feeds {
							if fm, okFM := rf.(map[string]any); okFM {
								wave3SecAddLink(&links, seen, wave3SecStringVal(fm["url"]), origURL)
							}
						}
					}
				}
				records = append(records, map[string]any{
					"directoryUrl": dirURL,
					"rolieFeeds":   rolieFeeds,
				})
				distRows = append(distRows, []string{
					wave3SecFirstNonEmpty(dirURL, "-"),
					strconv.Itoa(rolieFeeds),
				})
			}
		}
		if canon == "" && pubName == "" && len(records) == 0 {
			return nil, false
		}
		title := "CSAF Provider Metadata"
		if pubName != "" {
			title = fmt.Sprintf("CSAF Provider Metadata — %s", pubName)
		}
		var md strings.Builder
		md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
		if metaVer != "" {
			md.WriteString("- **Metadata Version**: `" + metaVer + "`\n")
		}
		if role != "" {
			md.WriteString("- **Role**: " + role + "\n")
		}
		if lastUpd != "" {
			md.WriteString("- **Last Updated**: " + lastUpd + "\n")
		}
		if contact != "" {
			md.WriteString("- **Contact**: " + contact + "\n")
		}
		if canon != "" {
			md.WriteString("- **Canonical URL**: " + canon + "\n")
		}
		if len(distRows) > 0 {
			md.WriteString("\n## Distributions\n\n" + formatDeclarativeGFMTable([]string{"Directory URL", "ROLIE Feeds"}, distRows))
		}
		doc := &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: lastUpd,
			Markdown:      md.String(),
			Links:         links,
			Records:       records,
			Total:         wave3SecIntPtr(len(records)),
			Returned:      wave3SecIntPtr(len(records)),
		}
		return frozenBatch30Finalize(doc, true, wave3SecFinalizeOpts)
	}

	docMap, okDoc := obj["document"].(map[string]any)
	if !okDoc {
		return nil, false
	}
	csafVer := wave3SecPlain(docMap["csaf_version"], 24)
	tracking, _ := docMap["tracking"].(map[string]any)
	trackID := wave3SecPlain(tracking["id"], 80)
	docTitle := wave3SecPlain(docMap["title"], 220)
	if csafVer == "" && trackID == "" && docTitle == "" {
		return nil, false
	}
	category := wave3SecPlain(docMap["category"], 64)
	status := wave3SecPlain(tracking["status"], 32)
	relDate := wave3SecNormalizeDate(wave3SecStringVal(tracking["current_release_date"]))
	pubMap, _ := docMap["publisher"].(map[string]any)
	pubName := wave3SecPlain(pubMap["name"], 120)
	aggSevMap, _ := docMap["aggregate_severity"].(map[string]any)
	aggSev := wave3SecPlain(aggSevMap["text"], 48)

	summaryText := ""
	if notes, okN := docMap["notes"].([]any); okN {
		for _, rn := range notes {
			nm, okNM := rn.(map[string]any)
			if !okNM {
				continue
			}
			txt := wave3SecPlain(nm["text"], 1400)
			if txt != "" {
				summaryText = txt
				break
			}
		}
	}

	var links []string
	seen := make(map[string]bool)
	if refs, okR := docMap["references"].([]any); okR {
		for _, rr := range refs {
			if rm, okRM := rr.(map[string]any); okRM && len(links) < 20 {
				wave3SecAddLink(&links, seen, wave3SecStringVal(rm["url"]), origURL)
			}
		}
	}

	vulns, _ := obj["vulnerabilities"].([]any)
	var records []map[string]any
	var rows [][]string
	for _, rv := range vulns {
		if len(records) >= wave3SecMaxRecords {
			break
		}
		vm, okVM := rv.(map[string]any)
		if !okVM {
			continue
		}
		cve := strings.ToUpper(wave3SecPlain(vm["cve"], 32))
		vTitle := wave3SecPlain(vm["title"], 160)
		cweID := ""
		if cm, okC := vm["cwe"].(map[string]any); okC {
			cweID = wave3SecPlain(cm["id"], 32)
		}
		cvssScore := ""
		if scores, okS := vm["scores"].([]any); okS {
			for _, rs := range scores {
				sm, okSM := rs.(map[string]any)
				if !okSM {
					continue
				}
				if v3, okV3 := sm["cvss_v3"].(map[string]any); okV3 && cvssScore == "" {
					cvssScore = wave3SecPlain(v3["baseScore"], 16)
				}
				if v2, okV2 := sm["cvss_v2"].(map[string]any); okV2 && cvssScore == "" {
					cvssScore = wave3SecPlain(v2["baseScore"], 16)
				}
			}
		}
		records = append(records, map[string]any{
			"cve":       cve,
			"title":     vTitle,
			"cwe":       cweID,
			"cvssScore": cvssScore,
		})
		rows = append(rows, []string{
			wave3SecFirstNonEmpty(cve, "-"),
			wave3SecFirstNonEmpty(cvssScore, "-"),
			wave3SecFirstNonEmpty(cweID, "-"),
			wave3SecFirstNonEmpty(vTitle, "-"),
		})
	}
	if len(records) == 0 && trackID != "" {
		records = append(records, map[string]any{
			"trackingId": trackID,
			"title":      docTitle,
			"publisher":  pubName,
		})
	}

	title := wave3SecFirstNonEmpty(docTitle, trackID, "CSAF 2.0 Security Advisory")
	if trackID != "" && docTitle != "" && !strings.Contains(docTitle, trackID) {
		title = fmt.Sprintf("%s — %s", trackID, docTitle)
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if pubName != "" {
		md.WriteString("- **Publisher**: " + pubName + "\n")
	}
	if trackID != "" {
		md.WriteString("- **Tracking ID**: `" + trackID + "`\n")
	}
	if csafVer != "" {
		md.WriteString("- **CSAF Version**: `" + csafVer + "`\n")
	}
	if category != "" {
		md.WriteString("- **Category**: `" + category + "`\n")
	}
	if status != "" {
		md.WriteString("- **Status**: `" + status + "`\n")
	}
	if aggSev != "" {
		md.WriteString("- **Aggregate Severity**: " + aggSev + "\n")
	}
	if relDate != "" {
		md.WriteString("- **Release Date**: " + relDate + "\n")
	}
	if summaryText != "" {
		md.WriteString("\n## Summary\n\n" + summaryText + "\n")
	}
	if len(rows) > 0 {
		md.WriteString("\n## Vulnerabilities\n\n" + formatDeclarativeGFMTable([]string{"CVE", "CVSS", "CWE", "Title"}, rows))
	}

	totalVulns := len(vulns)
	if totalVulns == 0 {
		totalVulns = len(records)
	}
	doc := &DeclarativeFormattedDoc{
		Title:         title,
		Description:   SanitizeSchemaPlainField(summaryText, 300),
		PublishedTime: relDate,
		Markdown:      md.String(),
		Links:         links,
		Records:       records,
		Total:         wave3SecIntPtr(totalVulns),
		Returned:      wave3SecIntPtr(len(records)),
		Truncated:     wave3SecBoolPtr(totalVulns > len(records)),
	}
	return frozenBatch30Finalize(doc, true, wave3SecFinalizeOpts)
}

// 7. tvmaze_json (commerce-social/tvmaze)
func frozenBatch31TVmazeJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if obj, isObj := parsed.(map[string]any); isObj && waveCommonIsJSONError(obj, &wave3MediaJSONErrOpts) {
		return nil, false
	}
	if arr, isArr := parsed.([]any); isArr {
		if len(arr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, el := range arr {
			if len(recs) >= wave3MediaMaxRecords {
				break
			}
			m, okM := el.(map[string]any)
			if !okM {
				continue
			}
			target := m
			if showMap := wave3MediaNestedMap(m, "show"); showMap != nil {
				target = showMap
			}
			name := wave3MediaPlain(target["name"], 200)
			if name == "" {
				continue
			}
			idStr := wave3MediaPlain(target["id"], 24)
			premiered := wave3MediaFirstNonEmpty(wave3MediaPlain(target["premiered"], 32), wave3MediaPlain(target["airdate"], 32))
			status := wave3MediaPlain(target["status"], 48)
			itemURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(target["url"]), origURL)
			wave3MediaAddLink(&links, seen, itemURL, origURL)
			rows = append(rows, []string{
				escapeDeclMarkdownBrackets(name),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(idStr), "-"),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(premiered), "-"),
				wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(status), "-"),
			})
			rec := map[string]any{"title": name}
			if idStr != "" {
				rec["id"] = idStr
			}
			if premiered != "" {
				rec["premiered"] = premiered
			}
			if itemURL != "" {
				rec["url"] = itemURL
			}
			recs = append(recs, rec)
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "TVmaze Results"
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Name", "ID", "Date", "Status"}, rows)
		doc := &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Links:    links,
			Records:  recs,
		}
		return frozenBatch30Finalize(doc, true, wave3MediaFinalizeOpts)
	}

	obj, ok := parsed.(map[string]any)
	if !ok || obj == nil {
		return nil, false
	}
	name := wave3MediaPlain(obj["name"], 240)
	idStr := wave3MediaPlain(obj["id"], 24)
	if name == "" || idStr == "" {
		return nil, false
	}

	showType := wave3MediaPlain(obj["type"], 64)
	lang := wave3MediaPlain(obj["language"], 48)
	status := wave3MediaPlain(obj["status"], 64)
	runtime := wave3MediaPlain(obj["runtime"], 24)
	premiered := wave3MediaFirstNonEmpty(wave3MediaPlain(obj["premiered"], 32), wave3MediaPlain(obj["airdate"], 32))
	ended := wave3MediaPlain(obj["ended"], 32)
	summary := wave3MediaPlain(obj["summary"], 1800)
	var genres []string
	if gArr, okG := obj["genres"].([]any); okG {
		genres = wave3MediaJoinNamesArray(gArr, "name", 10)
	}
	rating := ""
	if rm := wave3MediaNestedMap(obj, "rating"); rm != nil {
		rating = wave3MediaPlain(rm["average"], 16)
	}
	network := ""
	if nm := wave3MediaNestedMap(obj, "network"); nm != nil {
		network = wave3MediaPlain(nm["name"], 100)
	} else if wc := wave3MediaNestedMap(obj, "webChannel"); wc != nil {
		network = wave3MediaPlain(wc["name"], 100)
	}
	imdbID := ""
	if ext := wave3MediaNestedMap(obj, "externals"); ext != nil {
		imdbID = wave3MediaPlain(ext["imdb"], 32)
	}

	var links []string
	seen := make(map[string]bool)
	pageURL := SanitizeSchemaHTTPSURL(wave3MediaStringVal(obj["url"]), origURL)
	wave3MediaAddLink(&links, seen, pageURL, origURL)

	var bullets []string
	bullets = append(bullets, "- **TVmaze ID**: "+escapeDeclMarkdownBrackets(idStr))
	if showType != "" {
		bullets = append(bullets, "- **Type**: "+escapeDeclMarkdownBrackets(showType))
	}
	if lang != "" {
		bullets = append(bullets, "- **Language**: "+escapeDeclMarkdownBrackets(lang))
	}
	if status != "" {
		bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(status))
	}
	if premiered != "" {
		bullets = append(bullets, "- **Premiered / Airdate**: "+escapeDeclMarkdownBrackets(premiered))
	}
	if ended != "" {
		bullets = append(bullets, "- **Ended**: "+escapeDeclMarkdownBrackets(ended))
	}
	if runtime != "" {
		bullets = append(bullets, "- **Runtime**: "+escapeDeclMarkdownBrackets(runtime)+" min")
	}
	if len(genres) > 0 {
		bullets = append(bullets, "- **Genres**: "+escapeDeclMarkdownBrackets(strings.Join(genres, ", ")))
	}
	if rating != "" {
		bullets = append(bullets, "- **Rating**: "+escapeDeclMarkdownBrackets(rating))
	}
	if network != "" {
		bullets = append(bullets, "- **Network**: "+escapeDeclMarkdownBrackets(network))
	}
	if imdbID != "" {
		bullets = append(bullets, "- **IMDb**: "+escapeDeclMarkdownBrackets(imdbID))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(name), strings.Join(bullets, "\n")}
	if summary != "" {
		blocks = append(blocks, "## Summary\n\n"+escapeDeclPlainTextPreservingNewlines(summary))
	}

	rec := map[string]any{
		"id":    idStr,
		"title": name,
	}
	if premiered != "" {
		rec["premiered"] = premiered
	}
	if status != "" {
		rec["status"] = status
	}
	if len(genres) > 0 {
		rec["genres"] = genres
	}
	if network != "" {
		rec["network"] = network
	}
	if imdbID != "" {
		rec["imdbId"] = imdbID
	}
	if pageURL != "" {
		rec["url"] = pageURL
	}

	if emb := wave3MediaNestedMap(obj, "_embedded"); emb != nil {
		if eps, okE := emb["episodes"].([]any); okE && len(eps) > 0 {
			var rows [][]string
			for _, re := range eps {
				if len(rows) >= wave3MediaMaxRecords {
					break
				}
				if em, okEM := re.(map[string]any); okEM {
					epName := wave3MediaPlain(em["name"], 160)
					if epName == "" {
						continue
					}
					sNum := wave3MediaPlain(em["season"], 8)
					eNum := wave3MediaPlain(em["number"], 8)
					air := wave3MediaPlain(em["airdate"], 24)
					code := fmt.Sprintf("S%sE%s", wave3MediaFirstNonEmpty(sNum, "?"), wave3MediaFirstNonEmpty(eNum, "?"))
					rows = append(rows, []string{escapeDeclMarkdownBrackets(code), escapeDeclMarkdownBrackets(epName), wave3MediaFirstNonEmpty(escapeDeclMarkdownBrackets(air), "-")})
				}
			}
			if len(rows) > 0 {
				blocks = append(blocks, "## Episodes\n\n"+formatDeclarativeGFMTable([]string{"Episode", "Title", "Airdate"}, rows))
			}
		}
	}

	doc := &DeclarativeFormattedDoc{
		Title:         name,
		Description:   sliceRunesMax(summary, 260),
		PublishedTime: premiered,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}
	return frozenBatch30Finalize(doc, true, wave3MediaFinalizeOpts)
}

// 8. youtube_data_api_json (commerce-social/youtube-data-api)
func frozenBatch31YouTubeJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, isObj := parsed.(map[string]any)
	if !isObj || waveCommonIsJSONError(obj, &wave3SocialJSONErrOpts) {
		return nil, false
	}
	items, _ := obj["items"].([]any)
	if len(items) == 0 {
		return nil, false
	}
	kind := wave3SocialPlain(obj["kind"], 80)
	nextToken := wave3SocialPlain(obj["nextPageToken"], 120)

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	type ytParsed struct {
		id           string
		itemType     string
		title        string
		channelTitle string
		channelID    string
		publishedAt  string
		description  string
		duration     string
		views        string
		likes        string
		comments     string
		subs         string
		videos       string
		itemCount    string
		customURL    string
		canonicalURL string
		tags         []string
	}
	var parsedItems []ytParsed

	for _, rawIt := range items {
		if len(parsedItems) >= wave3SocialMaxRecords {
			break
		}
		it, ok := rawIt.(map[string]any)
		if !ok {
			continue
		}
		snippet, _ := it["snippet"].(map[string]any)
		stats, _ := it["statistics"].(map[string]any)
		cd, _ := it["contentDetails"].(map[string]any)

		itemKind := wave3SocialPlain(it["kind"], 64)
		var itemID, itemType, canonURL string
		switch idVal := it["id"].(type) {
		case string:
			itemID = SanitizeSchemaPlainField(idVal, 80)
		case map[string]any:
			srKind := wave3SocialPlain(idVal["kind"], 64)
			if vid := wave3SocialPlain(idVal["videoId"], 40); vid != "" {
				itemID = vid
				itemType = "video"
				canonURL = "https://www.youtube.com/watch?v=" + url.QueryEscape(vid)
			} else if cid := wave3SocialPlain(idVal["channelId"], 40); cid != "" {
				itemID = cid
				itemType = "channel"
				canonURL = "https://www.youtube.com/channel/" + url.PathEscape(cid)
			} else if pid := wave3SocialPlain(idVal["playlistId"], 64); pid != "" {
				itemID = pid
				itemType = "playlist"
				canonURL = "https://www.youtube.com/playlist?list=" + url.QueryEscape(pid)
			} else {
				itemType = srKind
			}
		}
		if itemType == "" {
			switch {
			case strings.Contains(itemKind, "channel") || strings.Contains(kind, "channel"):
				itemType = "channel"
				if itemID != "" {
					canonURL = "https://www.youtube.com/channel/" + url.PathEscape(itemID)
				}
			case strings.Contains(itemKind, "playlist") || strings.Contains(kind, "playlist"):
				itemType = "playlist"
				if itemID != "" {
					canonURL = "https://www.youtube.com/playlist?list=" + url.QueryEscape(itemID)
				}
			default:
				itemType = "video"
				if itemID != "" {
					canonURL = "https://www.youtube.com/watch?v=" + url.QueryEscape(itemID)
				}
			}
		}

		title := wave3SocialPlain(snippet["title"], 240)
		if title == "" && itemID == "" {
			continue
		}
		chTitle := wave3SocialPlain(snippet["channelTitle"], 120)
		chID := wave3SocialPlain(snippet["channelId"], 64)
		pub := wave3SocialPlain(snippet["publishedAt"], 48)
		desc := wave3SocialPlain(snippet["description"], 2000)
		dur := ""
		if cd != nil {
			if rawDur := wave3SocialPlain(cd["duration"], 32); rawDur != "" {
				dur = rawDur
			}
		}
		views := wave3SocialPlain(stats["viewCount"], 32)
		likes := wave3SocialPlain(stats["likeCount"], 32)
		comments := wave3SocialPlain(stats["commentCount"], 32)
		subs := wave3SocialPlain(stats["subscriberCount"], 32)
		vidCount := wave3SocialPlain(stats["videoCount"], 32)
		itemCount := wave3SocialPlain(cd["itemCount"], 32)
		customURL := wave3SocialPlain(snippet["customUrl"], 80)

		var tags []string
		if rawTags, ok := snippet["tags"].([]any); ok {
			for _, tg := range rawTags {
				if len(tags) >= 12 {
					break
				}
				if ts := wave3SocialPlain(tg, 48); ts != "" {
					tags = append(tags, ts)
				}
			}
		}

		p := ytParsed{
			id:           itemID,
			itemType:     itemType,
			title:        wave3SocialFirstNonEmpty(title, itemID),
			channelTitle: chTitle,
			channelID:    chID,
			publishedAt:  pub,
			description:  desc,
			duration:     dur,
			views:        views,
			likes:        likes,
			comments:     comments,
			subs:         subs,
			videos:       vidCount,
			itemCount:    itemCount,
			customURL:    customURL,
			canonicalURL: canonURL,
			tags:         tags,
		}
		parsedItems = append(parsedItems, p)

		rec := map[string]any{"type": itemType, "title": p.title}
		if itemID != "" {
			rec["id"] = itemID
		}
		if chTitle != "" {
			rec["channelTitle"] = chTitle
		}
		if chID != "" {
			rec["channelId"] = chID
		}
		if pub != "" {
			rec["publishedAt"] = pub
		}
		if dur != "" {
			rec["duration"] = dur
		}
		if views != "" {
			rec["viewCount"] = views
		}
		if likes != "" {
			rec["likeCount"] = likes
		}
		if subs != "" {
			rec["subscriberCount"] = subs
		}
		if canonURL != "" {
			rec["url"] = canonURL
			wave3SocialAddLink(&links, seenLinks, canonURL, origURL)
		}
		recs = append(recs, rec)

		metric := "-"
		if views != "" {
			metric = views + " views"
		} else if subs != "" {
			metric = subs + " subscribers"
		} else if itemCount != "" {
			metric = itemCount + " items"
		}
		rows = append(rows, []string{
			wave3SocialTableCell(p.title, 100),
			escapeDeclMarkdownBrackets(itemType),
			wave3SocialFirstNonEmpty(wave3SocialTableCell(chTitle, 60), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(pub), "-"),
			escapeDeclMarkdownBrackets(metric),
		})
	}

	if len(parsedItems) == 0 {
		return nil, false
	}

	var totalPtr *int
	if pageInfo, ok := obj["pageInfo"].(map[string]any); ok {
		if tr, okNum := wave3SocialToInt(pageInfo["totalResults"]); okNum && tr >= 0 {
			tv := int(tr)
			totalPtr = &tv
		}
	}

	if len(parsedItems) == 1 {
		p := parsedItems[0]
		var bullets []string
		if p.id != "" {
			bullets = append(bullets, "- **ID**: "+escapeDeclMarkdownBrackets(p.id))
		}
		bullets = append(bullets, "- **Type**: "+escapeDeclMarkdownBrackets(p.itemType))
		if p.channelTitle != "" {
			bullets = append(bullets, "- **Channel**: "+escapeDeclMarkdownBrackets(p.channelTitle))
		}
		if p.customURL != "" {
			bullets = append(bullets, "- **Handle**: "+escapeDeclMarkdownBrackets(p.customURL))
		}
		if p.publishedAt != "" {
			bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(p.publishedAt))
		}
		if p.duration != "" {
			bullets = append(bullets, "- **Duration**: "+escapeDeclMarkdownBrackets(frozenBatch31FormatISODuration(p.duration)))
		}
		if p.views != "" {
			bullets = append(bullets, "- **Views**: "+escapeDeclMarkdownBrackets(p.views))
		}
		if p.likes != "" {
			bullets = append(bullets, "- **Likes**: "+escapeDeclMarkdownBrackets(p.likes))
		}
		if p.comments != "" {
			bullets = append(bullets, "- **Comments**: "+escapeDeclMarkdownBrackets(p.comments))
		}
		if p.subs != "" {
			bullets = append(bullets, "- **Subscribers**: "+escapeDeclMarkdownBrackets(p.subs))
		}
		if p.videos != "" {
			bullets = append(bullets, "- **Videos**: "+escapeDeclMarkdownBrackets(p.videos))
		}
		if p.itemCount != "" {
			bullets = append(bullets, "- **Items**: "+escapeDeclMarkdownBrackets(p.itemCount))
		}
		if len(p.tags) > 0 {
			bullets = append(bullets, "- **Tags**: "+escapeDeclMarkdownBrackets(strings.Join(p.tags, ", ")))
		}
		if p.canonicalURL != "" {
			bullets = append(bullets, "- **URL**: "+escapeDeclMarkdownBrackets(p.canonicalURL))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(p.title), strings.Join(bullets, "\n")}
		if p.description != "" {
			blocks = append(blocks, "## Description\n\n"+escapeDeclPlainTextPreservingNewlines(p.description))
		}
		doc := &DeclarativeFormattedDoc{
			Title:         p.title,
			Description:   sliceRunesMax(p.description, 260),
			Author:        p.channelTitle,
			PublishedTime: p.publishedAt,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         totalPtr,
			NextCursor:    nextToken,
		}
		return frozenBatch30Finalize(doc, true, wave3SocialFinalizeOpts)
	}

	title := "YouTube Data API Results"
	if strings.Contains(kind, "search") {
		title = "YouTube Search Results"
	} else if strings.Contains(kind, "channel") {
		title = "YouTube Channels"
	} else if strings.Contains(kind, "playlist") {
		title = "YouTube Playlists"
	}
	md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Title", "Type", "Channel", "Published", "Stats"}, rows)
	doc := &DeclarativeFormattedDoc{
		Title:      title,
		Markdown:   md,
		Links:      links,
		Records:    recs,
		Total:      totalPtr,
		NextCursor: nextToken,
	}
	return frozenBatch30Finalize(doc, true, wave3SocialFinalizeOpts)
}

// 9. tumblr_api_json (commerce-social/tumblr)
func frozenBatch31TumblrJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, isObj := parsed.(map[string]any)
	if !isObj || waveCommonIsJSONError(obj, &wave3SocialJSONErrOpts) {
		return nil, false
	}
	resp, ok := obj["response"].(map[string]any)
	if !ok || len(resp) == 0 {
		return nil, false
	}

	blog, _ := resp["blog"].(map[string]any)
	blogTitle := wave3SocialPlain(blog["title"], 200)
	blogName := wave3SocialPlain(blog["name"], 80)
	blogDesc := wave3SocialPlain(blog["description"], 1000)
	blogURL := SanitizeSchemaHTTPSURL(jsonScalarToString(blog["url"]), origURL)
	totalPosts, hasTotal := wave3SocialToInt(wave3SocialFirstNonEmpty(jsonScalarToString(resp["total_posts"]), jsonScalarToString(blog["posts"])))

	posts, _ := resp["posts"].([]any)
	if len(posts) == 0 && blogTitle == "" && blogName == "" {
		return nil, false
	}

	var links []string
	seenLinks := make(map[string]bool)
	if blogURL != "" {
		wave3SocialAddLink(&links, seenLinks, blogURL, origURL)
	}

	var recs []map[string]any
	var rows [][]string
	var singlePostMD, singleTitle, singleDate string

	for idx, rawPost := range posts {
		if len(recs) >= wave3SocialMaxRecords {
			break
		}
		p, ok := rawPost.(map[string]any)
		if !ok {
			continue
		}
		pid := wave3SocialFirstNonEmpty(wave3SocialPlain(p["id_string"], 48), wave3SocialPlain(p["id"], 48))
		pType := wave3SocialPlain(p["type"], 32)
		pBlog := wave3SocialFirstNonEmpty(wave3SocialPlain(p["blog_name"], 80), blogName)
		pDate := wave3SocialPlain(p["date"], 48)
		if pDate == "" {
			if ts, okTs := wave3SocialToInt(p["timestamp"]); okTs {
				pDate = wave3SocialFormatEpochUTC(ts)
			}
		}
		pURL := SanitizeSchemaHTTPSURL(jsonScalarToString(p["post_url"]), origURL)
		if pURL != "" {
			wave3SocialAddLink(&links, seenLinks, pURL, origURL)
		}
		pTitle := wave3SocialFirstNonEmpty(
			wave3SocialPlain(p["title"], 200),
			wave3SocialPlain(p["summary"], 200),
		)
		pBody := wave3SocialSanitizeUntrustedContent(wave3SocialFirstNonEmpty(
			jsonScalarToString(p["body"]),
			jsonScalarToString(p["caption"]),
			jsonScalarToString(p["text"]),
			frozenBatch31ExtractTumblrNPFText(p),
			jsonScalarToString(p["summary"]),
		), 2000)
		noteCount := wave3SocialPlain(p["note_count"], 24)

		var tags []string
		if rawTags, ok := p["tags"].([]any); ok {
			for _, tg := range rawTags {
				if len(tags) >= 8 {
					break
				}
				if ts := wave3SocialPlain(tg, 48); ts != "" {
					tags = append(tags, ts)
				}
			}
		}

		if pTitle == "" && pBody != "" {
			pTitle = sliceRunesMax(pBody, 90)
		}
		if pTitle == "" && pid == "" {
			continue
		}

		rec := map[string]any{"title": wave3SocialFirstNonEmpty(pTitle, "Tumblr Post "+pid)}
		if pid != "" {
			rec["id"] = pid
		}
		if pBlog != "" {
			rec["blog"] = pBlog
		}
		if pType != "" {
			rec["type"] = pType
		}
		if pDate != "" {
			rec["date"] = pDate
		}
		if noteCount != "" {
			rec["noteCount"] = noteCount
		}
		if pURL != "" {
			rec["url"] = pURL
		}
		if len(tags) > 0 {
			rec["tags"] = tags
		}
		recs = append(recs, rec)

		rows = append(rows, []string{
			wave3SocialTableCell(wave3SocialFirstNonEmpty(pTitle, pid), 90),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(pType), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(pDate), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(noteCount), "-"),
		})
		if idx == 0 {
			singleTitle = wave3SocialFirstNonEmpty(pTitle, blogTitle, pBlog)
			singleDate = pDate
			singlePostMD = pBody
		}
	}

	if len(recs) == 0 && blogTitle == "" {
		return nil, false
	}

	var totalPtr *int
	if hasTotal && totalPosts >= 0 {
		tv := int(totalPosts)
		totalPtr = &tv
	}

	if len(recs) == 1 && singlePostMD != "" {
		var bullets []string
		if blogTitle != "" || blogName != "" {
			bullets = append(bullets, "- **Blog**: "+escapeDeclMarkdownBrackets(wave3SocialFirstNonEmpty(blogTitle, blogName)))
		}
		if singleDate != "" {
			bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(singleDate))
		}
		if nc, _ := recs[0]["noteCount"].(string); nc != "" {
			bullets = append(bullets, "- **Notes**: "+escapeDeclMarkdownBrackets(nc))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(singleTitle)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(singlePostMD))
		doc := &DeclarativeFormattedDoc{
			Title:         singleTitle,
			Description:   sliceRunesMax(singlePostMD, 260),
			Author:        wave3SocialFirstNonEmpty(blogTitle, blogName),
			PublishedTime: singleDate,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         totalPtr,
		}
		return frozenBatch30Finalize(doc, true, wave3SocialFinalizeOpts)
	}

	title := wave3SocialFirstNonEmpty(blogTitle, blogName, "Tumblr Blog")
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var metaBullets []string
	if blogName != "" {
		metaBullets = append(metaBullets, "- **Blog Name**: "+escapeDeclMarkdownBrackets(blogName))
	}
	if blogURL != "" {
		metaBullets = append(metaBullets, "- **URL**: "+escapeDeclMarkdownBrackets(blogURL))
	}
	if blogDesc != "" {
		metaBullets = append(metaBullets, "- **Description**: "+escapeDeclMarkdownBrackets(blogDesc))
	}
	if len(metaBullets) > 0 {
		blocks = append(blocks, strings.Join(metaBullets, "\n"))
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Posts\n\n"+formatDeclarativeGFMTable([]string{"Post", "Type", "Date", "Notes"}, rows))
	}

	doc := &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(blogDesc, 260),
		Author:      wave3SocialFirstNonEmpty(blogTitle, blogName),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       totalPtr,
	}
	return frozenBatch30Finalize(doc, true, wave3SocialFinalizeOpts)
}

// 10. beehiiv_api_json (commerce-social/substack-notes-beehiiv)
func frozenBatch31BeehiivJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, isObj := parsed.(map[string]any)
	if !isObj || waveCommonIsJSONError(obj, &wave3SocialJSONErrOpts) {
		return nil, false
	}
	dataVal, exists := obj["data"]
	if !exists || dataVal == nil {
		return nil, false
	}

	var items []map[string]any
	switch dv := dataVal.(type) {
	case []any:
		for _, r := range dv {
			if m, ok := r.(map[string]any); ok {
				items = append(items, m)
			}
		}
	case map[string]any:
		items = append(items, dv)
	}
	if len(items) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, it := range items {
		if len(recs) >= wave3SocialMaxRecords {
			break
		}
		id := wave3SocialPlain(it["id"], 80)
		title := wave3SocialFirstNonEmpty(wave3SocialPlain(it["title"], 220), wave3SocialPlain(it["name"], 220))
		subtitle := wave3SocialPlain(it["subtitle"], 400)
		status := wave3SocialPlain(it["status"], 40)
		webURL := SanitizeSchemaHTTPSURL(jsonScalarToString(it["web_url"]), origURL)
		if webURL != "" {
			wave3SocialAddLink(&links, seenLinks, webURL, origURL)
		}
		pubDate := ""
		if pd, okPd := wave3SocialToInt(it["publish_date"]); okPd {
			pubDate = wave3SocialFormatEpochUTC(pd)
		} else if cd, okCd := wave3SocialToInt(it["created"]); okCd {
			pubDate = wave3SocialFormatEpochUTC(cd)
		}
		var authors []string
		if rawAuth, ok := it["authors"].([]any); ok {
			for _, a := range rawAuth {
				if as := wave3SocialPlain(a, 80); as != "" {
					authors = append(authors, as)
				}
			}
		}
		if title == "" && id == "" {
			continue
		}
		rec := map[string]any{"title": wave3SocialFirstNonEmpty(title, id)}
		if id != "" {
			rec["id"] = id
		}
		if subtitle != "" {
			rec["subtitle"] = subtitle
		}
		if status != "" {
			rec["status"] = status
		}
		if pubDate != "" {
			rec["publishDate"] = pubDate
		}
		if len(authors) > 0 {
			rec["authors"] = authors
		}
		if webURL != "" {
			rec["url"] = webURL
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave3SocialTableCell(wave3SocialFirstNonEmpty(title, id), 100),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(strings.Join(authors, ", ")), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(status), "-"),
			wave3SocialFirstNonEmpty(escapeDeclMarkdownBrackets(pubDate), "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	var totalPtr *int
	if tr, okTr := wave3SocialToInt(obj["total_results"]); okTr && tr >= 0 {
		tv := int(tr)
		totalPtr = &tv
	}

	if len(recs) == 1 {
		it := items[0]
		title := wave3SocialFirstNonEmpty(wave3SocialPlain(it["title"], 220), wave3SocialPlain(it["name"], 220), wave3SocialPlain(it["id"], 80))
		subtitle := wave3SocialPlain(it["subtitle"], 400)
		var contentBody string
		if cMap, ok := it["content"].(map[string]any); ok {
			if freeMap, ok := cMap["free"].(map[string]any); ok {
				contentBody = wave3SocialSanitizeUntrustedContent(wave3SocialFirstNonEmpty(jsonScalarToString(freeMap["web"]), jsonScalarToString(freeMap["email"])), 3000)
			}
		}
		if contentBody == "" {
			contentBody = subtitle
		}
		var bullets []string
		if id, _ := recs[0]["id"].(string); id != "" {
			bullets = append(bullets, "- **ID**: "+escapeDeclMarkdownBrackets(id))
		}
		if authors, ok := recs[0]["authors"].([]string); ok && len(authors) > 0 {
			bullets = append(bullets, "- **Authors**: "+escapeDeclMarkdownBrackets(strings.Join(authors, ", ")))
		}
		if pd, _ := recs[0]["publishDate"].(string); pd != "" {
			bullets = append(bullets, "- **Published**: "+escapeDeclMarkdownBrackets(pd))
		}
		if st, _ := recs[0]["status"].(string); st != "" {
			bullets = append(bullets, "- **Status**: "+escapeDeclMarkdownBrackets(st))
		}
		if u, _ := recs[0]["url"].(string); u != "" {
			bullets = append(bullets, "- **URL**: "+escapeDeclMarkdownBrackets(u))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if contentBody != "" {
			blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(contentBody))
		}
		authorStr := ""
		if authors, ok := recs[0]["authors"].([]string); ok && len(authors) > 0 {
			authorStr = strings.Join(authors, ", ")
		}
		pubStr, _ := recs[0]["publishDate"].(string)
		doc := &DeclarativeFormattedDoc{
			Title:         title,
			Description:   sliceRunesMax(wave3SocialFirstNonEmpty(subtitle, contentBody), 260),
			Author:        authorStr,
			PublishedTime: pubStr,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         totalPtr,
		}
		return frozenBatch30Finalize(doc, true, wave3SocialFinalizeOpts)
	}

	title := "Beehiiv Publication Posts"
	md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Title", "Authors", "Status", "Published"}, rows)
	doc := &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  recs,
		Total:    totalPtr,
	}
	return frozenBatch30Finalize(doc, true, wave3SocialFinalizeOpts)
}

// acceptBatch31DSLSecurityAndUnnest extends acceptBatch29DSLSecurityAndDedup with:
//  1. Stage 3's intentional executable-URI-scheme & raw-tag escaping/blocking on `doc.NextCursor` and URL bullets.
//  2. Stage 3's single-line record plain-field normalization when legacy Go stored `\n\n` inside `rec["title"]`.
//  3. Stage 2 `unnest` map-of-arrays object-row counting when `diffFuzzMutateJSON` mutates object array elements
//     into bare scalars/nulls (`fema-openfema` and `nasa-apis` NeoWs).
func acceptBatch31DSLSecurityAndUnnest(rawJSON, inURL string, wantOK bool, wantDoc *DeclarativeFormattedDoc, gotOK bool, gotDoc *DeclarativeFormattedDoc) bool {
	if acceptBatch29DSLSecurityAndDedup(rawJSON, inURL, wantOK, wantDoc, gotOK, gotDoc) {
		return true
	}
	if !wantOK || !gotOK || wantDoc == nil || gotDoc == nil {
		return false
	}
	cpWant := *wantDoc
	changed := false

	// 1a. `nextCursorPath` escapes raw HTML tags (`&lt;b>`) and blocks executable URI schemes (`javascript:...`).
	lowCursor := strings.ToLower(strings.TrimSpace(cpWant.NextCursor))
	if gotDoc.NextCursor == "" && (strings.HasPrefix(lowCursor, "javascript:") ||
		strings.HasPrefix(lowCursor, "vbscript:") ||
		strings.HasPrefix(lowCursor, "data:") ||
		strings.HasPrefix(lowCursor, "file:") ||
		strings.HasPrefix(lowCursor, "blob:")) {
		cpWant.NextCursor = ""
		changed = true
	} else if cpWant.NextCursor != gotDoc.NextCursor && strings.Contains(gotDoc.NextCursor, "&lt;") {
		cpWant.NextCursor = gotDoc.NextCursor
		changed = true
	}

	// 1b. When `resolveUrl` blocks a relative path containing smuggled `javascript:` / `%281%29` / `&#8203;` (U+200B)
	// that legacy Go rendered into a `- **<Label>**: <url>` bullet and/or `Links[]`, strip that smuggled link and bullet.
	isSmuggledURL := func(u string) bool {
		low := strings.ToLower(u)
		return strings.Contains(low, "javascript:") ||
			strings.Contains(low, "vbscript:") ||
			strings.Contains(low, "data:text/html") ||
			strings.Contains(u, "&#") ||
			strings.ContainsRune(u, '\u200b')
	}
	if len(cpWant.Links) > len(gotDoc.Links) {
		gotLinkSet := make(map[string]bool, len(gotDoc.Links))
		for _, gl := range gotDoc.Links {
			gotLinkSet[gl] = true
		}
		var keptLinks []string
		for _, wl := range cpWant.Links {
			if !gotLinkSet[wl] && isSmuggledURL(wl) {
				changed = true
				continue
			}
			keptLinks = append(keptLinks, wl)
		}
		cpWant.Links = keptLinks
	}
	if cpWant.Markdown != gotDoc.Markdown {
		var keptMD []string
		mdChanged := false
		for idx, ln := range strings.Split(cpWant.Markdown, "\n") {
			if idx == 0 && strings.HasPrefix(ln, "# ") && strings.Contains(ln, "  ") {
				collapsed := "# " + strings.Join(strings.Fields(ln[2:]), " ")
				if strings.HasPrefix(gotDoc.Markdown, collapsed+"\n") || gotDoc.Markdown == collapsed {
					keptMD = append(keptMD, collapsed)
					mdChanged = true
					continue
				}
			}
			if strings.HasPrefix(ln, "- **") && strings.Contains(ln, ": https://") && isSmuggledURL(ln) && !strings.Contains(gotDoc.Markdown, ln) {
				mdChanged = true
				continue
			}
			if strings.HasPrefix(ln, "| ") && strings.Contains(ln, "https://") && isSmuggledURL(ln) && !strings.Contains(gotDoc.Markdown, ln) {
				parts := strings.Split(ln, " | ")
				for pi, p := range parts {
					trimmedP := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(p, "| "), " |"))
					if strings.HasPrefix(trimmedP, "https://") && isSmuggledURL(trimmedP) {
						switch pi {
						case 0:
							parts[pi] = "| -"
						case len(parts) - 1:
							parts[pi] = "- |"
						default:
							parts[pi] = "-"
						}
						mdChanged = true
					}
				}
				ln = strings.Join(parts, " | ")
			}
			keptMD = append(keptMD, ln)
		}
		if mdChanged {
			cpWant.Markdown = strings.Join(keptMD, "\n")
			changed = true
		}
	}

	// 2. Stage 3 record plain-field sanitizer collapses embedded `\n` in string record fields to single spaces,
	// and `resolveUrl` omits/clears smuggled `https://...javascript:...` / `&#8203;` relative URLs in record fields.
	if len(cpWant.Records) == len(gotDoc.Records) {
		var normRecs []map[string]any
		recChanged := false
		for ri, r := range cpWant.Records {
			nr := make(map[string]any, len(r))
			gotR := gotDoc.Records[ri]
			for k, v := range r {
				if s, isS := v.(string); isS && strings.HasPrefix(s, "https://") && isSmuggledURL(s) {
					if gv, hasG := gotR[k]; !hasG {
						recChanged = true
						continue
					} else if gs, okGS := gv.(string); okGS && gs == "" {
						nr[k] = ""
						recChanged = true
						continue
					}
				}
				if s, isS := v.(string); isS && strings.ContainsAny(s, "\r\n") {
					nr[k] = SanitizeSchemaPlainField(s, 2000)
					recChanged = true
				} else {
					nr[k] = v
				}
			}
			normRecs = append(normRecs, nr)
		}
		if recChanged {
			cpWant.Records = normRecs
			changed = true
		}
	}

	// 3. Stage 2 `unnest` counts object rows when fuzzer injects bare scalars/nulls into object arrays.
	if cpWant.Total != nil && gotDoc.Total != nil && *cpWant.Total > *gotDoc.Total &&
		cpWant.Returned != nil && gotDoc.Returned != nil && *cpWant.Returned == *gotDoc.Returned {
		oldTot := *cpWant.Total
		newTot := *gotDoc.Total
		cpWant.Total = gotDoc.Total
		cpWant.Truncated = gotDoc.Truncated
		cpWant.NextCursor = gotDoc.NextCursor
		cpWant.Markdown = strings.Replace(
			cpWant.Markdown,
			fmt.Sprintf("- **Returned**: %d of %d ", *cpWant.Returned, oldTot),
			fmt.Sprintf("- **Returned**: %d of %d ", *cpWant.Returned, newTot),
			1,
		)
		changed = true
	}

	if changed && acceptBatch29DSLSecurityAndDedup(rawJSON, inURL, wantOK, &cpWant, gotOK, gotDoc) {
		return true
	}
	return false
}

func TestBatch31EpaEnvirofactsDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "epa-envirofacts-echo", "research-health/epa-envirofacts-echo", 3101, 1500, nil,
		frozenBatch31EpaEnvirofactsJSON, acceptBatch31DSLSecurityAndUnnest)
}

func TestBatch31FemaOpenFemaDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "fema-openfema", "public-records/fema-openfema", 3102, 1500, nil,
		frozenBatch31FemaOpenFemaJSON, acceptBatch31DSLSecurityAndUnnest)
}

func TestBatch31RidbDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "recreation-gov-ridb", "public-records/recreation-gov-ridb", 3103, 1500, nil,
		frozenBatch31RidbJSON, acceptBatch31DSLSecurityAndUnnest)
}

func TestBatch31UsfsBlmTrailsDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "usfs-blm-trails", "public-records/usfs-blm-trails", 3104, 1500, nil,
		frozenBatch31UsfsBlmTrailsJSON, acceptBatch31DSLSecurityAndUnnest)
}

func TestBatch31NasaApisDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "nasa-apis", "research-health/nasa-apis", 3105, 1500, nil,
		frozenBatch31NasaApisJSON, acceptBatch31DSLSecurityAndUnnest)
}

func TestBatch31VendorCSAFDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "vendor-csaf", "developer/vendor-csaf", 3106, 1500, nil,
		frozenBatch31VendorCSAFJSON, acceptBatch31DSLSecurityAndUnnest)
}

func TestBatch31TVmazeDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "tvmaze", "commerce-social/tvmaze", 3107, 1500, nil,
		frozenBatch31TVmazeJSON, acceptBatch31DSLSecurityAndUnnest)
}

func TestBatch31YouTubeDataAPIDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "youtube-data-api", "commerce-social/youtube-data-api", 3108, 1500, nil,
		frozenBatch31YouTubeJSON, acceptBatch31DSLSecurityAndUnnest)
}

func TestBatch31TumblrDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "tumblr", "commerce-social/tumblr", 3109, 1500,
		func(u string) bool { return strings.Contains(u, "api.tumblr.com") },
		frozenBatch31TumblrJSON, acceptBatch31DSLSecurityAndUnnest)
}

func TestBatch31BeehiivDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "substack-notes-beehiiv", "commerce-social/substack-notes-beehiiv", 3110, 1500,
		func(u string) bool { return strings.Contains(u, "api.beehiiv.com") },
		frozenBatch31BeehiivJSON, acceptBatch31DSLSecurityAndUnnest)
}
