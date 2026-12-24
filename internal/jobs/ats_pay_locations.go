package jobs

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
)

var (
	reAshbySalaryCompType = newLazyRegexp(`(?i)salary|base|cash`)
	reAshbyOrgHead        = newLazyRegexp(`"organizationName"\s*:\s*"((?:\\.|[^"\\])*)"`)
	reGHJunkLoc           = newLazyRegexp(`(?i)^(?:n/a|none|null|undefined|tbd|-)$`)
	reGHMetaLocName       = newLazyRegexp(`(?i)^(?:job\s+posting\s+location|hiring\s+location|work\s+location|office\s+location|location|locations|country|countries|region)$`)
	reGHMetaPayName       = newLazyRegexp(`(?i)salary|compensation|pay|wage|remuneration|base`)

	reWorkdayHost       = newLazyRegexp(`(?i)^([a-z0-9-]+)\.(?:wd\d+\.)?myworkday(?:jobs|site)\.com$`)
	reLocaleSegment     = newLazyRegexp(`^[a-z]{2}(?:-[A-Za-z]{2,4})?$`)
	reWorkdaySiteIdent  = newLazyRegexp(`^[A-Za-z0-9_.-]{1,120}$`)
	reGHSlugIdent       = newLazyRegexp(`^[A-Za-z0-9_-]+$`)
	reDigitsOnly        = newLazyRegexp(`^\d+$`)
	reLeverSlugIdent    = newLazyRegexp(`^[A-Za-z0-9_.-]+$`)
	reLeverJobID        = newLazyRegexp(`(?i)^[0-9a-f-]{20,40}$`)
	reWorkableSlugIdent = newLazyRegexp(`^[A-Za-z0-9_-]{1,80}$`)
	reWorkableJobCode   = newLazyRegexp(`^[A-Za-z0-9_-]{4,24}$`)
	reRipplingJobUUID   = newLazyRegexp(`^[A-Za-z0-9_-]{6,64}$`)
)

// SalvagedAshbyBoard holds complete job objects salvaged linearly from a truncated Ashby job-board JSON payload.
type SalvagedAshbyBoard struct {
	Salvaged         bool             `json:"salvaged"`
	OrganizationName string           `json:"organizationName,omitempty"`
	Jobs             []map[string]any `json:"jobs"`
}

// SalvageAshbyBoardFromTruncatedJSON scans a truncated `posting-api/job-board/{org}` JSON response in O(N) time
// and recovers all complete job objects before truncation.
func SalvageAshbyBoardFromTruncatedJSON(raw string) *SalvagedAshbyBoard {
	jobsKeyIdx := strings.Index(raw, `"jobs"`)
	if jobsKeyIdx < 0 {
		return nil
	}
	organizationName := ""
	headSlice := raw
	if len(headSlice) > 4096 {
		headSlice = headSlice[:4096]
	}
	if m := reAshbyOrgHead.FindStringSubmatch(headSlice); len(m) >= 2 && m[1] != "" {
		var unq string
		if err := json.Unmarshal([]byte(`"`+m[1]+`"`), &unq); err == nil {
			organizationName = unq
		} else {
			organizationName = m[1]
		}
	}

	pos := jobsKeyIdx + 6
	for pos < len(raw) && (raw[pos] == ' ' || raw[pos] == '\t' || raw[pos] == '\r' || raw[pos] == '\n') {
		pos++
	}
	if pos >= len(raw) || raw[pos] != ':' {
		return nil
	}
	pos++
	for pos < len(raw) && (raw[pos] == ' ' || raw[pos] == '\t' || raw[pos] == '\r' || raw[pos] == '\n') {
		pos++
	}
	if pos >= len(raw) || raw[pos] != '[' {
		return nil
	}
	pos++

	var jobs []map[string]any
	inString := false
	escaped := false
	depth := 0
	objStart := -1

	for i := pos; i < len(raw); i++ {
		ch := raw[i]
		if inString {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			continue
		}
		switch ch {
		case '{':
			if depth == 0 {
				objStart = i
			}
			depth++
		case '}':
			if depth > 0 {
				depth--
				if depth == 0 && objStart >= 0 {
					if parsed, ok := SafeJSONParse(raw[objStart : i+1]).(map[string]any); ok && parsed != nil {
						jobs = append(jobs, parsed)
						if len(jobs) >= 5_000 {
							i = len(raw)
						}
					}
					objStart = -1
				}
			}
		case ']':
			if depth == 0 {
				i = len(raw)
			}
		}
	}

	if len(jobs) == 0 {
		return nil
	}
	return &SalvagedAshbyBoard{
		Salvaged:         true,
		OrganizationName: organizationName,
		Jobs:             jobs,
	}
}

func extractAshbyLocations(job map[string]any) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, 4)
	pushLoc := func(raw string) {
		clean := SanitizeJobFieldPlain(raw, 180)
		if clean == "" {
			return
		}
		key := strings.ToLower(clean)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, clean)
	}
	pushPostal := func(addrContainer any) {
		addrObj, ok := addrContainer.(map[string]any)
		if !ok || addrObj == nil {
			return
		}
		postal := addrObj
		if pa, okPa := addrObj["postalAddress"].(map[string]any); okPa && pa != nil {
			postal = pa
		}
		var parts []string
		for _, k := range []string{"addressLocality", "addressRegion", "addressCountry"} {
			if s, okS := postal[k].(string); okS && strings.TrimSpace(s) != "" {
				parts = append(parts, strings.TrimSpace(s))
			}
		}
		if len(parts) > 0 {
			pushLoc(strings.Join(parts, ", "))
		}
	}

	if loc, ok := job["location"].(string); ok {
		pushLoc(loc)
	}
	pushPostal(job["address"])

	if secArr, ok := job["secondaryLocations"].([]any); ok {
		for _, item := range secArr {
			switch s := item.(type) {
			case string:
				pushLoc(s)
			case map[string]any:
				if loc, okL := s["location"].(string); okL {
					pushLoc(loc)
				}
				pushPostal(s["address"])
			}
		}
	}
	return DeduplicateJobLocations(out)
}

func parseAshbyPay(job map[string]any, descText string) *NormalizedPay {
	if comp, ok := job["compensation"].(map[string]any); ok && comp != nil {
		var components []map[string]any
		if scArr, okS := comp["summaryComponents"].([]any); okS {
			for _, it := range scArr {
				if m, okM := it.(map[string]any); okM {
					components = append(components, m)
				}
			}
		}
		if tiers, okT := comp["compensationTiers"].([]any); okT && len(tiers) > 0 {
			if firstTier, okF := tiers[0].(map[string]any); okF {
				if tcArr, okC := firstTier["components"].([]any); okC {
					for _, it := range tcArr {
						if m, okM := it.(map[string]any); okM {
							components = append(components, m)
						}
					}
				}
			}
		}
		var salaryComp map[string]any
		for _, c := range components {
			lbl := firstNonEmpty(anyString(c["compensationType"]), anyString(c["summary"]), anyString(c["title"]))
			if reAshbySalaryCompType.MatchString(lbl) {
				salaryComp = c
				break
			}
		}
		if salaryComp == nil && len(components) > 0 {
			salaryComp = components[0]
		}
		if salaryComp != nil {
			currency := "USD"
			currencyAssumed := true
			if cc, okC := salaryComp["currencyCode"].(string); okC && strings.TrimSpace(cc) != "" {
				currency = strings.ToUpper(strings.TrimSpace(cc))
				currencyAssumed = false
			}
			period := NormalizePeriod(firstNonEmpty(anyString(salaryComp["interval"]), anyString(salaryComp["period"]), "year"))
			var rawMin, rawMax *float64
			if mv, okM := salaryComp["minValue"].(float64); okM {
				rawMin = &mv
			}
			if xv, okX := salaryComp["maxValue"].(float64); okX {
				rawMax = &xv
			}
			minVal := ScaleShorthandAnnualAmount(rawMin, period)
			maxVal := ScaleShorthandAnnualAmount(rawMax, period)
			if minVal != nil || maxVal != nil {
				effMax := maxVal
				if effMax == nil {
					effMax = minVal
				}
				tierSum, _ := comp["compensationTierSummary"].(string)
				summaryLabel := anyString(salaryComp["compensationType"]) + " " + tierSum
				return &NormalizedPay{
					Min:             minVal,
					Max:             effMax,
					Currency:        currency,
					Period:          period,
					Basis:           InferPayBasis(summaryLabel),
					Raw:             tierSum,
					currencyAssumed: currencyAssumed,
				}
			}
		}
		if tierSum, okS := comp["compensationTierSummary"].(string); okS && tierSum != "" {
			if fromSummary := ParsePayFromText(tierSum); fromSummary != nil {
				return fromSummary
			}
		}
	}
	return ParsePayFromText(descText)
}

func extractGreenhouseLocations(job map[string]any) []string {
	out := make([]string, 0, 4)
	seen := make(map[string]bool)
	addLoc := func(raw any) {
		s, ok := raw.(string)
		if !ok || len(out) >= 12 {
			return
		}
		preDecoded := DecodeEntitiesBasic(sliceUTF16Max(s, 240))
		twice := preDecoded
		if strings.IndexByte(preDecoded, '&') >= 0 {
			twice = DecodeEntitiesBasic(preDecoded)
		}
		cleaned := SanitizeJobFieldPlain(twice, 180)
		if cleaned == "" || reGHJunkLoc.MatchString(cleaned) {
			return
		}
		key := strings.ToLower(cleaned)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, cleaned)
	}

	if locObj, ok := job["location"].(map[string]any); ok && locObj != nil {
		addLoc(locObj["name"])
	}
	if offices, ok := job["offices"].([]any); ok {
		for i := 0; i < len(offices) && i < 12; i++ {
			if off, okO := offices[i].(map[string]any); okO && off != nil {
				addLoc(off["name"])
				addLoc(off["location"])
			}
		}
	}
	if metadata, ok := job["metadata"].([]any); ok {
		for i := 0; i < len(metadata) && i < 16; i++ {
			m, okM := metadata[i].(map[string]any)
			if !okM || m == nil {
				continue
			}
			mName, _ := m["name"].(string)
			if len(mName) > 64 {
				continue
			}
			mName = strings.TrimSpace(mName)
			if !reGHMetaLocName.MatchString(mName) {
				continue
			}
			if valArr, okA := m["value"].([]any); okA {
				for j := 0; j < len(valArr) && j < 8; j++ {
					addLoc(valArr[j])
				}
			} else {
				addLoc(m["value"])
			}
		}
	}
	return DeduplicateJobLocations(out)
}

// usStateNameToAbbr maps full US state names to 2-letter postal abbreviations for location deduplication.
var usStateNameToAbbr = map[string]string{
	"alabama": "al", "alaska": "ak", "arizona": "az", "arkansas": "ar", "california": "ca",
	"colorado": "co", "connecticut": "ct", "delaware": "de", "district of columbia": "dc",
	"florida": "fl", "georgia": "ga", "hawaii": "hi", "idaho": "id", "illinois": "il",
	"indiana": "in", "iowa": "ia", "kansas": "ks", "kentucky": "ky", "louisiana": "la",
	"maine": "me", "maryland": "md", "massachusetts": "ma", "michigan": "mi", "minnesota": "mn",
	"mississippi": "ms", "missouri": "mo", "montana": "mt", "nebraska": "ne", "nevada": "nv",
	"new hampshire": "nh", "new jersey": "nj", "new mexico": "nm", "new york": "ny",
	"north carolina": "nc", "north dakota": "nd", "ohio": "oh", "oklahoma": "ok", "oregon": "or",
	"pennsylvania": "pa", "rhode island": "ri", "south carolina": "sc", "south dakota": "sd",
	"tennessee": "tn", "texas": "tx", "utah": "ut", "vermont": "vt", "virginia": "va",
	"washington": "wa", "west virginia": "wv", "wisconsin": "wi", "wyoming": "wy",
}

func normalizeLocationPart(raw string) string {
	p := strings.ToLower(strings.Join(strings.Fields(raw), " "))
	switch p {
	case "us", "u.s.", "u.s.a.", "usa", "united states of america":
		return "united states"
	case "uk", "u.k.", "great britain":
		return "united kingdom"
	}
	if abbr, ok := usStateNameToAbbr[p]; ok {
		return abbr
	}
	return p
}

func isOrderedPartSubsequence(sub, full []string) bool {
	if len(sub) == 0 || len(sub) > len(full) {
		return false
	}
	si := 0
	for fi := 0; fi < len(full) && si < len(sub); fi++ {
		if full[fi] == sub[si] {
			si++
		}
	}
	return si == len(sub)
}

// DeduplicateJobLocations collapses equivalent location labels (such as "Austin, TX", "Austin, US",
// and "Austin, TX, United States") while keeping the fuller label in the earliest slot and preserving order.
func DeduplicateJobLocations(locs []string) []string {
	type locEntry struct {
		label string
		parts []string
		multi bool
	}
	var entries []locEntry
	for _, raw := range locs {
		clean := strings.Join(strings.Fields(raw), " ")
		if clean == "" {
			continue
		}
		multi := strings.ContainsAny(clean, "|;")
		var parts []string
		if !multi {
			for _, seg := range strings.Split(clean, ",") {
				if np := normalizeLocationPart(seg); np != "" {
					parts = append(parts, np)
				}
			}
			// Collapse exact self-repetition like "New York City, NY, New York City, NY".
			if h := len(parts) / 2; h > 1 && len(parts)%2 == 0 && slices.Equal(parts[:h], parts[h:]) {
				rawSegs := strings.Split(clean, ",")
				if len(rawSegs) == len(parts) {
					clean = strings.TrimSpace(strings.Join(rawSegs[:h], ","))
				}
				parts = parts[:h]
			}
		}
		dup := false
		for i, existing := range entries {
			if strings.EqualFold(existing.label, clean) {
				dup = true
				break
			}
			if multi || existing.multi || len(parts) == 0 || len(existing.parts) == 0 {
				continue
			}
			// Same single place in shorter/longer form: only collapse when the leading locality matches
			// (so "Austin, TX" and "Austin, US" collapse into "Austin, TX, United States",
			// while standalone country chips like "United States" stay distinct from "Austin, TX, United States"
			// unless they are identical).
			if parts[0] == existing.parts[0] {
				if isOrderedPartSubsequence(parts, existing.parts) {
					if len(parts) == len(existing.parts) && len(clean) > len(existing.label) {
						entries[i] = locEntry{label: clean, parts: parts}
					}
					dup = true
					break
				}
				if isOrderedPartSubsequence(existing.parts, parts) {
					entries[i] = locEntry{label: clean, parts: parts}
					// Drop any later entries subsumed by the upgraded fuller label.
					kept := entries[:i+1]
					for _, later := range entries[i+1:] {
						if !later.multi && len(later.parts) > 0 && later.parts[0] == parts[0] && isOrderedPartSubsequence(later.parts, parts) {
							continue
						}
						kept = append(kept, later)
					}
					entries = kept
					dup = true
					break
				}
			}
		}
		if !dup {
			entries = append(entries, locEntry{label: clean, parts: parts, multi: multi})
		}
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.label)
	}
	return out
}

// joinDistinctPlaces joins up to limit location labels with ", ", naming each place once. Greenhouse boards list a
// job's location, then its offices, and these overlap: the location may hold several places ("San Francisco, CA |
// Seattle, WA"), and an office may be a shorter or longer form of one ("IE" or "Dublin, County Dublin, IE").
func joinDistinctPlaces(labels []string, limit int) string {
	type place struct {
		label int
		shown string
		parts []string // lower-cased, split on commas
	}
	contains := func(have, parts []string) bool {
		for i := 0; i+len(parts) <= len(have); i++ {
			if slices.Equal(have[i:i+len(parts)], parts) {
				return true
			}
		}
		return false
	}
	var places []place
	count := 0 // labels that added a place
	for li, label := range labels {
		added := false
		for _, raw := range strings.FieldsFunc(label, func(r rune) bool { return r == '|' || r == ';' }) {
			var shown, parts []string
			for _, p := range strings.Split(raw, ",") {
				if p = strings.Join(strings.Fields(p), " "); p != "" {
					shown, parts = append(shown, p), append(parts, strings.ToLower(p))
				}
			}
			// One label can repeat itself: "New York City, NY, New York City, NY".
			if h := len(parts) / 2; h > 1 && len(parts)%2 == 0 && slices.Equal(parts[:h], parts[h:]) {
				shown, parts = shown[:h], parts[:h]
			}
			if len(parts) == 0 || slices.ContainsFunc(places, func(p place) bool { return contains(p.parts, parts) }) {
				continue
			}
			next := place{li, strings.Join(shown, ", "), parts}
			if i := slices.IndexFunc(places, func(p place) bool { return contains(parts, p.parts) }); i >= 0 {
				next.label = places[i].label // a fuller form of a place already listed takes its position
				places[i] = next
				continue
			}
			if !added && count >= limit {
				break
			}
			if !added {
				added, count = true, count+1
			}
			places = append(places, next)
		}
	}
	var sb strings.Builder
	for i, p := range places {
		if i > 0 {
			if places[i-1].label == p.label {
				sb.WriteString(" | ")
			} else {
				sb.WriteString(", ")
			}
		}
		sb.WriteString(p.shown)
	}
	return sb.String()
}

func parseCentsValue(v any) *float64 {
	var raw float64
	switch x := v.(type) {
	case float64:
		raw = x
	case string:
		p, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return nil
		}
		raw = p
	default:
		return nil
	}
	if math.IsNaN(raw) || math.IsInf(raw, 0) || raw <= 0 {
		return nil
	}
	r := math.Round(raw / 100.0)
	return &r
}

func parseGreenhousePay(job map[string]any, extraProse string) *NormalizedPay {
	if payRanges, ok := job["pay_input_ranges"].([]any); ok && len(payRanges) > 0 {
		if pr, okP := payRanges[0].(map[string]any); okP && pr != nil {
			cur := "USD"
			currencyAssumed := true
			if ct, okC := pr["currency_type"].(string); okC && strings.TrimSpace(ct) != "" {
				cur = strings.ToUpper(strings.TrimSpace(ct))
				currencyAssumed = false
			}
			minCents := parseCentsValue(pr["min_cents"])
			maxCents := parseCentsValue(pr["max_cents"])
			if minCents != nil || maxCents != nil {
				effMin := minCents
				if effMin == nil {
					effMin = maxCents
				}
				effMax := maxCents
				if effMax == nil {
					effMax = minCents
				}
				return &NormalizedPay{
					Min:             effMin,
					Max:             effMax,
					Currency:        cur,
					Period:          PayPeriodYear,
					Basis:           InferPayBasis(anyString(pr["title"]) + " " + anyString(pr["blurb"])),
					currencyAssumed: currencyAssumed,
				}
			}
		}
	}

	if metadata, ok := job["metadata"].([]any); ok {
		for _, item := range metadata {
			m, okM := item.(map[string]any)
			if !okM || m == nil {
				continue
			}
			mName, _ := m["name"].(string)
			if !reGHMetaPayName.MatchString(mName) {
				continue
			}
			mVal := ""
			switch mv := m["value"].(type) {
			case []any:
				parts := make([]string, 0, len(mv))
				for _, p := range mv {
					parts = append(parts, anyString(p))
				}
				mVal = strings.Join(parts, " ")
			case string:
				mVal = mv
			}
			if mVal != "" {
				if fromMeta := ParsePayFromText(mName + ": " + mVal); fromMeta != nil {
					return fromMeta
				}
			}
		}
	}

	rawContent, _ := job["content"].(string)
	plainContent := ""
	if rawContent != "" {
		decoded := DecodeEntitiesBasic(DecodeEntitiesBasic(sliceUTF16Max(rawContent, 48_000)))
		plainContent = StripTagsPlain(decoded)
	}
	combined := plainContent
	if extraProse != "" {
		combined = plainContent + " " + extraProse
	}
	if strings.TrimSpace(combined) == "" {
		return nil
	}
	return ParsePayFromText(combined)
}

func parseLeverPay(job map[string]any, extraProse string) *NormalizedPay {
	if salObj, ok := job["salaryRange"].(map[string]any); ok && salObj != nil {
		period := NormalizePeriod(firstNonEmpty(anyString(salObj["interval"]), "year"))
		rawMin := parseNumericSalField(salObj["min"])
		rawMax := parseNumericSalField(salObj["max"])
		minVal := ScaleShorthandAnnualAmount(rawMin, period)
		maxVal := ScaleShorthandAnnualAmount(rawMax, period)
		if minVal != nil || maxVal != nil {
			effMin := minVal
			if effMin == nil {
				effMin = maxVal
			}
			effMax := maxVal
			if effMax == nil {
				effMax = minVal
			}
			cur := "USD"
			currencyAssumed := true
			if cStr, okC := salObj["currency"].(string); okC && strings.TrimSpace(cStr) != "" {
				cur = strings.ToUpper(strings.TrimSpace(cStr))
				currencyAssumed = false
			}
			salDesc := firstNonEmpty(anyString(job["salaryDescriptionPlain"]), anyString(job["salaryDescription"]))
			return &NormalizedPay{
				Min:             effMin,
				Max:             effMax,
				Currency:        cur,
				Period:          period,
				Basis:           InferPayBasis(salDesc),
				currencyAssumed: currencyAssumed,
			}
		}
	}

	var textChunks []string
	for _, field := range []string{"salaryDescriptionPlain", "salaryDescription", "descriptionPlain", "additionalPlain"} {
		if v, ok := job[field].(string); ok && strings.TrimSpace(v) != "" {
			textChunks = append(textChunks, StripTagsPlain(sliceUTF16Max(v, 32_000)))
		}
	}
	if lists, ok := job["lists"].([]any); ok {
		for _, it := range lists {
			if lst, okL := it.(map[string]any); okL && lst != nil {
				lText, _ := lst["text"].(string)
				lContent := ""
				if lc, okC := lst["content"].(string); okC {
					lContent = StripTagsPlain(sliceUTF16Max(lc, 16_000))
				}
				if lText != "" || lContent != "" {
					textChunks = append(textChunks, lText+" "+lContent)
				}
			}
		}
	}
	if strings.TrimSpace(anyString(job["descriptionPlain"])) == "" {
		if desc, ok := job["description"].(string); ok && desc != "" {
			textChunks = append(textChunks, StripTagsPlain(sliceUTF16Max(desc, 32_000)))
		}
	}
	if strings.TrimSpace(anyString(job["additionalPlain"])) == "" {
		if add, ok := job["additional"].(string); ok && add != "" {
			textChunks = append(textChunks, StripTagsPlain(sliceUTF16Max(add, 32_000)))
		}
	}
	if extraProse != "" {
		textChunks = append(textChunks, extraProse)
	}
	combined := strings.Join(textChunks, "\n")
	if combined == "" {
		return nil
	}
	return ParsePayFromText(combined)
}

func parseRipplingPay(item map[string]any, extraProse string) *NormalizedPay {
	payDetails := item["payRangeDetails"]
	if payDetails == nil {
		payDetails = item["payRange"]
	}
	if payDetails == nil {
		payDetails = item["compensation"]
	}
	var candidate map[string]any
	switch pd := payDetails.(type) {
	case []any:
		if len(pd) > 0 {
			candidate, _ = pd[0].(map[string]any)
		}
	case map[string]any:
		candidate = pd
	}
	if candidate != nil {
		period := NormalizePeriod(firstNonEmpty(anyString(candidate["frequency"]), anyString(candidate["interval"]), anyString(candidate["period"]), "year"))
		rawMin := parseNumericSalField(firstNonNil(candidate["min"], candidate["minValue"], candidate["minAmount"]))
		rawMax := parseNumericSalField(firstNonNil(candidate["max"], candidate["maxValue"], candidate["maxAmount"]))
		minVal := ScaleShorthandAnnualAmount(rawMin, period)
		maxVal := ScaleShorthandAnnualAmount(rawMax, period)
		if minVal != nil || maxVal != nil {
			effMin := minVal
			if effMin == nil {
				effMin = maxVal
			}
			effMax := maxVal
			if effMax == nil {
				effMax = minVal
			}
			cur := "USD"
			currencyAssumed := true
			if c1, ok := candidate["currency"].(string); ok && strings.TrimSpace(c1) != "" {
				cur = strings.ToUpper(strings.TrimSpace(c1))
				currencyAssumed = false
			} else if c2, ok := candidate["currencyCode"].(string); ok && strings.TrimSpace(c2) != "" {
				cur = strings.ToUpper(strings.TrimSpace(c2))
				currencyAssumed = false
			}
			return &NormalizedPay{
				Min:             effMin,
				Max:             effMax,
				Currency:        cur,
				Period:          period,
				Basis:           PayBasisBase,
				currencyAssumed: currencyAssumed,
			}
		}
	}
	if extraProse != "" {
		return ParsePayFromText(extraProse)
	}
	return nil
}

func firstNonNil(vals ...any) any {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}
