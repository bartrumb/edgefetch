package dsl

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ── Stage 2.5: Typed Deterministic Formatters (`#2`, `#5`, `#11`, `#16`) ────────────────────────

var builtinDateLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04:05.999999999",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05Z07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
	"2006-01-02",
	"2006/01/02",
	"01/02/2006",
	"1/2/2006",
	"Jan 2, 2006",
	"January 2, 2006",
	"2 Jan 2006",
	"02 Jan 2006",
	"2 January 2006",
	"02-Jan-2006",
	time.RFC1123Z,
	time.RFC1123,
	time.RFC822Z,
	time.RFC822,
	"Mon, 2 Jan 2006 15:04:05 -0700",
	"Mon, 2 Jan 2006 15:04:05 MST",
}

var layoutTokenReplacer = strings.NewReplacer(
	"%Y", "2006",
	"%m", "01",
	"%d", "02",
	"%H", "15",
	"%M", "04",
	"%S", "05",
	"%b", "Jan",
	"%B", "January",
	"YYYY", "2006",
	"MMMM", "January",
	"MMM", "Jan",
	"MM", "01",
	"DD", "02",
	"D", "2",
	"HH", "15",
	"mm", "04",
	"ss", "05",
)

func normalizeDateLayout(layout string) string {
	switch layout {
	case "", "isoDate":
		return "2006-01-02"
	case "isoDateTime":
		return "2006-01-02T15:04:05Z"
	case "humanDate", "MMM D, YYYY":
		return "Jan 2, 2006"
	case "monthYear", "MMM YYYY":
		return "Jan 2006"
	default:
		if strings.Contains(layout, "2006") || strings.Contains(layout, "Jan") || strings.Contains(layout, "15:04") {
			return layout
		}
		return layoutTokenReplacer.Replace(layout)
	}
}

// ParseNormalizedDate parses epoch numbers, `[YYYY, M, D]` arrays, ISO-8601, RFC3339, RFC1123, US slash,
// human English dates, compact `YYYYMMDD`, or explicit `inputLayouts` into a UTC `time.Time`.
func ParseNormalizedDate(raw any, inputLayouts []string, epochUnit string) (time.Time, bool) {
	if raw == nil {
		return time.Time{}, false
	}
	if arr, isArr := raw.([]any); isArr && len(arr) > 0 {
		y, okY := ValueToFloat(arr[0])
		if !okY || y < 1000 || y > 9999 {
			return time.Time{}, false
		}
		m := 1
		d := 1
		if len(arr) >= 2 {
			if mf, okM := ValueToFloat(arr[1]); okM && mf >= 1 && mf <= 12 {
				m = int(mf)
			}
		}
		if len(arr) >= 3 {
			if df, okD := ValueToFloat(arr[2]); okD && df >= 1 && df <= 31 {
				d = int(df)
			}
		}
		return time.Date(int(y), time.Month(m), d, 0, 0, 0, 0, time.UTC), true
	}

	// Numeric epoch (or pure digit string when not 8-digit YYYYMMDD)
	if _, isStr := raw.(string); !isStr {
		if f, ok := ValueToFloat(raw); ok {
			return epochFloatToUTC(f, epochUnit)
		}
	}

	s := strings.TrimSpace(ScalarToString(raw))
	if s == "" {
		return time.Time{}, false
	}

	for _, custom := range inputLayouts {
		goLayout := normalizeDateLayout(custom)
		if t, err := time.Parse(goLayout, s); err == nil {
			return t.UTC(), true
		}
	}

	// Check 8-digit compact YYYYMMDD before generic numeric epoch auto-detection.
	if len(s) == 8 && isAllASCIIDigits(s) && epochUnit == "" {
		if y, _ := strconv.Atoi(s[:4]); y >= 1800 && y <= 2200 {
			if t, err := time.Parse("20060102", s); err == nil {
				return t.UTC(), true
			}
		}
	}

	if isSignedDigitsOrDecimal(s) && (epochUnit != "" || len(s) >= 9) {
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return epochFloatToUTC(f, epochUnit)
		}
	}

	for _, layout := range builtinDateLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	// Prefix ISO-8601 fallback when trailing timezone lacks colon (`+0000`) or string has extra suffix
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		if t, err := time.Parse("2006-01-02T15:04:05-0700", s); err == nil {
			return t.UTC(), true
		}
		if len(inputLayouts) == 0 {
			if t, err := time.Parse("2006-01-02", s[:10]); err == nil {
				return t.UTC(), true
			}
		}
	}
	return time.Time{}, false
}

const maxSafeEpochMillis = 253402300799999 // 9999-12-31T23:59:59.999Z
const maxSafeEpochSecs = 253402300799      // 9999-12-31T23:59:59Z
const maxSafeFormattedInt64 = 9007199254740991.0

func safeRoundInt64(f float64) (int64, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	r := math.Round(f)
	if r < -maxSafeFormattedInt64 || r > maxSafeFormattedInt64 {
		return 0, false
	}
	return int64(r), true
}

func epochFloatToUTC(f float64, unit string) (time.Time, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return time.Time{}, false
	}
	switch unit {
	case "ms":
		if f > float64(maxSafeEpochMillis) {
			return time.Time{}, false
		}
		return time.UnixMilli(int64(f)).UTC(), true
	case "s":
		if f > float64(maxSafeEpochSecs) {
			return time.Time{}, false
		}
		sec, frac := math.Modf(f)
		return time.Unix(int64(sec), int64(frac*1e9)).UTC(), true
	default:
		if f >= 1e11 {
			if f > float64(maxSafeEpochMillis) {
				return time.Time{}, false
			}
			return time.UnixMilli(int64(f)).UTC(), true
		}
		if f > float64(maxSafeEpochSecs) {
			return time.Time{}, false
		}
		sec, frac := math.Modf(f)
		return time.Unix(int64(sec), int64(frac*1e9)).UTC(), true
	}
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isSignedDigitsOrDecimal(s string) bool {
	if s == "" {
		return false
	}
	i := 0
	if s[0] == '-' || s[0] == '+' {
		i++
	}
	if i >= len(s) {
		return false
	}
	sawDot := false
	sawDigit := false
	for ; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			sawDigit = true
		} else if s[i] == '.' && !sawDot {
			sawDot = true
		} else {
			return false
		}
	}
	return sawDigit
}

// FormatDateValue formats `raw` according to `spec`.
func FormatDateValue(raw any, spec *DateFormatSpec) string {
	var ds DateFormatSpec
	if spec != nil {
		ds = *spec
	}
	if ds.Output == DateOutputISOPassThrough {
		if out, ok := isoPassThroughDate(strings.TrimSpace(ScalarToString(raw))); ok {
			return capScalarOutput(out)
		}
		if ds.OnInvalid == "keep" {
			return capScalarOutput(strings.TrimSpace(ScalarToString(raw)))
		}
		return ""
	}
	if ds.Output == DateOutputCommunityPassThrough {
		if out, ok := communityPassThroughDate(strings.TrimSpace(ScalarToString(raw))); ok {
			return capScalarOutput(out)
		}
		if ds.OnInvalid == "keep" {
			return capScalarOutput(strings.TrimSpace(ScalarToString(raw)))
		}
		return ""
	}
	if ds.Output == "isoDateKeepTime" && len(ds.Layouts) == 0 {
		s := strings.TrimSpace(ScalarToString(raw))
		if len(s) > 10 && s[4] == '-' && s[7] == '-' {
			for _, layout := range []string{
				time.RFC3339,
				time.RFC3339Nano,
				"2006-01-02T15:04:05-0700",
				"2006-01-02T15:04:05.999999999-0700",
				"2006-01-02T15:04:05",
				"2006-01-02 15:04:05",
			} {
				if kt, err := time.Parse(layout, s); err == nil && dateWithinBounds(kt, &ds) {
					return capScalarOutput(s)
				}
			}
		}
	}
	var t time.Time
	var ok bool
	if len(ds.Layouts) > 0 {
		// DSL v2 batch 16: only the named DateLayoutTable rows, in order (date_layouts.go).
		t, ok = parseDateLayouts(raw, ds.Layouts)
	} else {
		t, ok = ParseNormalizedDate(raw, ds.InputLayouts, ds.EpochUnit)
	}
	if ok && (ds.Min != "" || ds.Max != "") && !dateWithinBounds(t, &ds) {
		ok = false
	}
	if !ok {
		if ds.OnInvalid == "keep" {
			return capScalarOutput(strings.TrimSpace(ScalarToString(raw)))
		}
		return ""
	}
	utc := t.UTC()
	if ds.Output == "isoDateOrDateTime" {
		if utc.Hour() == 0 && utc.Minute() == 0 && utc.Second() == 0 {
			return utc.Format("2006-01-02")
		}
		return utc.Format("2006-01-02T15:04:05Z")
	}
	if ds.Output == "isoDateKeepTime" {
		return utc.Format("2006-01-02")
	}
	outLayout := normalizeDateLayout(ds.Output)
	return utc.Format(outLayout)
}

var currencySymbolsByISO = map[string]string{
	"USD": "$",
	"EUR": "€",
	"GBP": "£",
	"JPY": "¥",
	"CNY": "¥",
	"KRW": "₩",
	"INR": "₹",
	"CAD": "CA$",
	"AUD": "A$",
	"NZD": "NZ$",
	"HKD": "HK$",
	"SGD": "S$",
	"MXN": "MX$",
	"BRL": "R$",
	"CHF": "CHF ",
	"SEK": "SEK ",
	"NOK": "NOK ",
	"DKK": "DKK ",
	"PLN": "PLN ",
}

func parsePriceNumberAndCurrency(raw any) (float64, string, bool) {
	if f, ok := ValueToFloat(raw); ok {
		return f, "", true
	}
	s := strings.TrimSpace(ScalarToString(raw))
	if s == "" {
		return 0, "", false
	}
	inferredCur := ""
	switch {
	case strings.HasPrefix(s, "CA$"):
		inferredCur = "CAD"
		s = strings.TrimSpace(s[3:])
	case strings.HasPrefix(s, "NZ$"):
		inferredCur = "NZD"
		s = strings.TrimSpace(s[3:])
	case strings.HasPrefix(s, "HK$"):
		inferredCur = "HKD"
		s = strings.TrimSpace(s[3:])
	case strings.HasPrefix(s, "MX$"):
		inferredCur = "MXN"
		s = strings.TrimSpace(s[3:])
	case strings.HasPrefix(s, "A$"):
		inferredCur = "AUD"
		s = strings.TrimSpace(s[2:])
	case strings.HasPrefix(s, "S$"):
		inferredCur = "SGD"
		s = strings.TrimSpace(s[2:])
	case strings.HasPrefix(s, "R$"):
		inferredCur = "BRL"
		s = strings.TrimSpace(s[2:])
	case strings.HasPrefix(s, "$"):
		inferredCur = "USD"
		s = strings.TrimSpace(s[1:])
	case strings.HasPrefix(s, "€"):
		inferredCur = "EUR"
		s = strings.TrimSpace(s[len("€"):])
	case strings.HasPrefix(s, "£"):
		inferredCur = "GBP"
		s = strings.TrimSpace(s[len("£"):])
	case strings.HasPrefix(s, "¥"):
		inferredCur = "JPY"
		s = strings.TrimSpace(s[len("¥"):])
	case strings.HasPrefix(s, "₩"):
		inferredCur = "KRW"
		s = strings.TrimSpace(s[len("₩"):])
	case strings.HasPrefix(s, "₹"):
		inferredCur = "INR"
		s = strings.TrimSpace(s[len("₹"):])
	case len(s) > 4 && isThreeUpperASCII(s[:3]) && s[3] == ' ':
		inferredCur = s[:3]
		s = strings.TrimSpace(s[4:])
	case len(s) > 4 && s[len(s)-4] == ' ' && isThreeUpperASCII(s[len(s)-3:]):
		inferredCur = s[len(s)-3:]
		s = strings.TrimSpace(s[:len(s)-4])
	}
	cleaned := strings.ReplaceAll(s, ",", "")
	cleaned = strings.ReplaceAll(cleaned, " ", "")
	f, err := strconv.ParseFloat(cleaned, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, "", false
	}
	return f, inferredCur, true
}

func isThreeUpperASCII(s string) bool {
	return len(s) == 3 &&
		s[0] >= 'A' && s[0] <= 'Z' &&
		s[1] >= 'A' && s[1] <= 'Z' &&
		s[2] >= 'A' && s[2] <= 'Z'
}

// FormatCurrencyValue formats numeric/price scalars deterministically (`$1,299.00` or `1,299.00 USD`).
func FormatCurrencyValue(raw any, spec *CurrencyFormatSpec, activeObj map[string]any, varLookup func(string) string) string {
	var cs CurrencyFormatSpec
	if spec != nil {
		cs = *spec
	}
	amount, inferredCur, ok := parsePriceNumberAndCurrency(raw)
	if !ok {
		if cs.OnInvalid == "keep" {
			return capScalarOutput(strings.TrimSpace(ScalarToString(raw)))
		}
		return ""
	}
	if cs.Scale != 0 {
		amount *= cs.Scale
	}
	if math.IsNaN(amount) || math.IsInf(amount, 0) {
		if cs.OnInvalid == "keep" {
			return capScalarOutput(strings.TrimSpace(ScalarToString(raw)))
		}
		return ""
	}

	cur := strings.TrimSpace(cs.Currency)
	if cur == "" && cs.CurrencyPath != "" && activeObj != nil {
		cur = strings.TrimSpace(ScalarToString(GetByDotPath(activeObj, cs.CurrencyPath)))
	}
	if cur == "" && cs.CurrencyVar != "" && varLookup != nil {
		cur = strings.TrimSpace(varLookup(cs.CurrencyVar))
	}
	if cur == "" {
		cur = inferredCur
	}
	if cur == "" {
		cur = "USD"
	}
	upperCur := strings.ToUpper(cur)

	if cs.Style == "free_or_iso" {
		if amount == 0 {
			return "Free"
		}
		rawTrimmed := strings.TrimSpace(ScalarToString(raw))
		if cs.Decimals == nil && cs.Scale == 0 && rawTrimmed != "" {
			return upperCur + " " + rawTrimmed
		}
	}
	if cs.Style == "compact" && (upperCur == "USD" || cur == "$") {
		return formatUSDCompact(amount)
	}

	decimals := 2
	if cs.Decimals != nil {
		decimals = *cs.Decimals
	} else if upperCur == "JPY" || upperCur == "KRW" {
		decimals = 0
	}
	if decimals < 0 {
		decimals = 0
	}
	if decimals > 8 {
		decimals = 8
	}

	sep := ","
	if cs.ThousandsSep != nil {
		sep = *cs.ThousandsSep
	}

	neg := amount < 0
	absVal := math.Abs(amount)
	formattedAbs := formatFloatWithThousands(absVal, decimals, sep)

	if cs.Style == "iso" {
		if neg {
			return "-" + formattedAbs + " " + upperCur
		}
		return formattedAbs + " " + upperCur
	}

	sym, hasSym := currencySymbolsByISO[upperCur]
	if !hasSym {
		if len(cur) <= 3 && !isThreeUpperASCII(upperCur) {
			sym = cur
		} else {
			sym = upperCur + " "
		}
	}
	if neg {
		return "-" + sym + formattedAbs
	}
	return sym + formattedAbs
}

func formatFloatWithThousands(absVal float64, decimals int, thousandsSep string) string {
	fixed := strconv.FormatFloat(absVal, 'f', decimals, 64)
	if thousandsSep == "" {
		return fixed
	}
	intPart := fixed
	fracPart := ""
	if dot := strings.IndexByte(fixed, '.'); dot >= 0 {
		intPart = fixed[:dot]
		fracPart = fixed[dot:]
	}
	if len(intPart) <= 3 {
		return fixed
	}
	var sb strings.Builder
	rem := len(intPart) % 3
	if rem > 0 {
		sb.WriteString(intPart[:rem])
		if len(intPart) > rem {
			sb.WriteString(thousandsSep)
		}
	}
	for i := rem; i < len(intPart); i += 3 {
		if i > rem {
			sb.WriteString(thousandsSep)
		}
		sb.WriteString(intPart[i : i+3])
	}
	sb.WriteString(fracPart)
	return sb.String()
}

// FormatNumberValue formats numeric scalars deterministically (`decimals`, `thousandsSep`, `scale`, `compact`).
func FormatNumberValue(raw any, spec *NumberFormatSpec) string {
	var ns NumberFormatSpec
	if spec != nil {
		ns = *spec
	}
	f, ok := ValueToFloat(raw)
	if !ok {
		// Strip commas if input is an already-comma-grouped numeric string like `"12,345"`
		s := strings.ReplaceAll(strings.TrimSpace(ScalarToString(raw)), ",", "")
		parsed, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			if ns.OnInvalid == "keep" {
				return capScalarOutput(strings.TrimSpace(ScalarToString(raw)))
			}
			return ""
		}
		f = parsed
	}
	if ns.Scale != 0 {
		f *= ns.Scale
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		if ns.OnInvalid == "keep" {
			return capScalarOutput(strings.TrimSpace(ScalarToString(raw)))
		}
		return ""
	}
	neg := f < 0
	absVal := math.Abs(f)
	compactSuffix := ""
	if ns.Compact {
		switch {
		case absVal >= 1e9:
			absVal /= 1e9
			compactSuffix = "B"
		case absVal >= 1e6:
			absVal /= 1e6
			compactSuffix = "M"
		case absVal >= 1e3:
			absVal /= 1e3
			compactSuffix = "K"
		}
	}

	var core string
	if ns.Decimals != nil {
		dec := *ns.Decimals
		if dec < 0 {
			dec = 0
		}
		if dec > 10 {
			dec = 10
		}
		core = formatFloatWithThousands(absVal, dec, ns.ThousandsSep)
	} else if ns.Compact && compactSuffix != "" {
		core = formatFloatWithThousands(absVal, 1, ns.ThousandsSep)
		core = strings.TrimSuffix(core, ".0")
	} else if absVal == math.Trunc(absVal) && absVal < 1e15 {
		core = formatFloatWithThousands(absVal, 0, ns.ThousandsSep)
	} else {
		rawStr := strconv.FormatFloat(absVal, 'f', -1, 64)
		if ns.ThousandsSep != "" {
			if dot := strings.IndexByte(rawStr, '.'); dot >= 0 {
				core = formatFloatWithThousands(0, 0, "")
				_ = core
				intVal, _ := strconv.ParseFloat(rawStr[:dot], 64)
				core = formatFloatWithThousands(intVal, 0, ns.ThousandsSep) + rawStr[dot:]
			} else {
				core = formatFloatWithThousands(absVal, 0, ns.ThousandsSep)
			}
		} else {
			core = rawStr
		}
	}

	sign := ""
	if neg && core != "0" {
		sign = "-"
	}
	return capScalarOutput(ns.Prefix + sign + core + compactSuffix + ns.Suffix)
}

// FormatBytesValue formats byte counts into IEC (`KiB`/`MiB`/`GiB`), SI (`KB`/`MB`/`GB`), or legacy human strings.
func FormatBytesValue(raw any, spec *BytesFormatSpec) string {
	var bs BytesFormatSpec
	if spec != nil {
		bs = *spec
	}
	if bs.Style == "legacy_kb_mb" {
		return formatBytesLegacyHuman(raw)
	}
	f, ok := ValueToFloat(raw)
	if !ok || f < 0 {
		switch bs.OnInvalid {
		case "keep":
			return capScalarOutput(strings.TrimSpace(ScalarToString(raw)))
		case "dash":
			return "-"
		default:
			return ""
		}
	}
	base := 1024.0
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	if bs.Base == 1000 || bs.Style == "si" {
		base = 1000.0
		units = []string{"B", "KB", "MB", "GB", "TB"}
	}
	if f < base {
		return fmt.Sprintf("%d B", int64(math.Round(f)))
	}
	dec := 1
	if bs.Decimals != nil && *bs.Decimals >= 0 && *bs.Decimals <= 6 {
		dec = *bs.Decimals
	}
	idx := 0
	val := f
	for val >= base && idx+1 < len(units) {
		val /= base
		idx++
	}
	return fmt.Sprintf("%.*f %s", dec, val, units[idx])
}

func formatBytesLegacyHuman(raw any) string {
	f, ok := ValueToFloat(raw)
	if !ok || f <= 0 {
		return "-"
	}
	if f > 1048576 {
		return fmt.Sprintf("%.1f MB", f/1048576.0)
	}
	return fmt.Sprintf("%d KB", int64(math.Round(f/1024.0)))
}

// FormatDurationValue formats seconds/milliseconds/minutes or ISO-8601 `PT1H2M3S` into `"1h 2m 3s"` or `"1:02:03"`.
func FormatDurationValue(raw any, spec *DurationFormatSpec) string {
	var ds DurationFormatSpec
	if spec != nil {
		ds = *spec
	}
	totalSec, ok := parseDurationSeconds(raw, ds.InputUnit)
	if !ok || totalSec < 0 || math.IsNaN(totalSec) || math.IsInf(totalSec, 0) || totalSec > 1e13 {
		if ds.OnInvalid == "keep" {
			return capScalarOutput(strings.TrimSpace(ScalarToString(raw)))
		}
		return ""
	}
	rounded := int64(math.Round(totalSec))
	days := rounded / 86400
	rem := rounded % 86400
	hours := rem / 3600
	rem %= 3600
	mins := rem / 60
	secs := rem % 60

	if ds.Style == "clock" {
		totH := days*24 + hours
		if totH > 0 {
			return fmt.Sprintf("%d:%02d:%02d", totH, mins, secs)
		}
		return fmt.Sprintf("%02d:%02d", mins, secs)
	}

	var parts []string
	if days > 0 {
		parts = append(parts, fmt.Sprintf("%dd", days))
	}
	if hours > 0 {
		parts = append(parts, fmt.Sprintf("%dh", hours))
	}
	if mins > 0 {
		parts = append(parts, fmt.Sprintf("%dm", mins))
	}
	if secs > 0 || len(parts) == 0 {
		parts = append(parts, fmt.Sprintf("%ds", secs))
	}
	return strings.Join(parts, " ")
}

func parseDurationSeconds(raw any, inputUnit string) (float64, bool) {
	if f, ok := ValueToFloat(raw); ok {
		switch inputUnit {
		case "ms":
			return f / 1000.0, true
		case "m":
			return f * 60.0, true
		default:
			return f, true
		}
	}
	s := strings.ToUpper(strings.TrimSpace(ScalarToString(raw)))
	if !strings.HasPrefix(s, "P") || len(s) < 3 {
		return 0, false
	}
	// Linear ISO-8601 duration parser (`P[nD][T[nH][nM][nS]]`), zero regex.
	p := 1
	inTime := false
	total := 0.0
	parsedAny := false
	for p < len(s) {
		if s[p] == 'T' {
			inTime = true
			p++
			continue
		}
		numStart := p
		for p < len(s) && ((s[p] >= '0' && s[p] <= '9') || s[p] == '.') {
			p++
		}
		if p == numStart || p >= len(s) {
			return 0, false
		}
		val, err := strconv.ParseFloat(s[numStart:p], 64)
		if err != nil {
			return 0, false
		}
		unit := s[p]
		p++
		parsedAny = true
		switch unit {
		case 'D':
			total += val * 86400.0
		case 'W':
			total += val * 7 * 86400.0
		case 'H':
			total += val * 3600.0
		case 'M':
			if inTime {
				total += val * 60.0
			} else {
				total += val * 30 * 86400.0
			}
		case 'S':
			total += val
		default:
			return 0, false
		}
	}
	return total, parsedAny
}

// FormatUnitValue formats a numeric value with a measurement unit (`50 Nm`, `360 Wh`).
func FormatUnitValue(raw any, spec *UnitFormatSpec, activeObj map[string]any, varLookup func(string) string) string {
	var us UnitFormatSpec
	if spec != nil {
		us = *spec
	}
	numStr := FormatNumberValue(raw, &NumberFormatSpec{
		Decimals:     us.Decimals,
		ThousandsSep: us.Thousands,
		Scale:        us.Scale,
		OnInvalid:    "empty",
	})
	if numStr == "" {
		if us.OnInvalid == "keep" {
			return capScalarOutput(strings.TrimSpace(ScalarToString(raw)))
		}
		return ""
	}
	unit := us.Unit
	if unit == "" && us.UnitPath != "" && activeObj != nil {
		unit = strings.TrimSpace(ScalarToString(GetByDotPath(activeObj, us.UnitPath)))
	}
	if unit == "" && us.UnitVar != "" && varLookup != nil {
		unit = strings.TrimSpace(varLookup(us.UnitVar))
	}
	if unit == "" {
		return numStr
	}
	sep := " "
	if us.Sep != nil {
		sep = *us.Sep
	}
	return capScalarOutput(numStr + sep + unit)
}

// ── Built-in v1 Shared Formatters (`int_comma`, `usd_compact`, `inverted_abstract`, etc.) ───────

func formatIntComma(n int64) string {
	neg := n < 0
	if neg {
		if n == math.MinInt64 {
			return strconv.FormatInt(n, 10)
		}
		n = -n
	}
	raw := strconv.FormatInt(n, 10)
	if len(raw) <= 3 {
		if neg {
			return "-" + raw
		}
		return raw
	}
	var sb strings.Builder
	if neg {
		sb.WriteByte('-')
	}
	rem := len(raw) % 3
	if rem > 0 {
		sb.WriteString(raw[:rem])
		if len(raw) > rem {
			sb.WriteByte(',')
		}
	}
	for i := rem; i < len(raw); i += 3 {
		if i > rem {
			sb.WriteByte(',')
		}
		sb.WriteString(raw[i : i+3])
	}
	return sb.String()
}

func formatUSDCompact(v any) string {
	num, ok := ValueToFloat(v)
	if !ok {
		return ""
	}
	abs := math.Abs(num)
	sign := ""
	if num < 0 {
		sign = "-"
	}
	if abs >= 1e9 {
		return fmt.Sprintf("%s$%.2fB", sign, abs/1e9)
	}
	if abs >= 1e6 {
		return fmt.Sprintf("%s$%.2fM", sign, abs/1e6)
	}
	if abs >= 1e3 {
		return fmt.Sprintf("%s$%s", sign, formatIntComma(int64(math.Round(abs))))
	}
	return fmt.Sprintf("%s$%.2f", sign, abs)
}

func formatUSDPerMillionTokens(v any) string {
	num, ok := ValueToFloat(v)
	if !ok || num < 0 {
		return ""
	}
	if num == 0 {
		return "$0.00 / 1M tokens"
	}
	scaled := num * 1_000_000.0
	if math.IsNaN(scaled) || math.IsInf(scaled, 0) {
		return ""
	}
	return fmt.Sprintf("$%.2f / 1M tokens", scaled)
}

func reconstructInvertedAbstract(raw any) string {
	obj, isObj := raw.(map[string]any)
	if !isObj {
		return ""
	}
	words := make([]string, 10000)
	maxIdx := -1
	entries := 0
	for _, token := range sortedMapKeys(obj) {
		posAny := obj[token]
		entries++
		if entries > 5000 {
			break
		}
		arr, isA := posAny.([]any)
		if !isA {
			continue
		}
		for _, p := range arr {
			if pf, ok := ValueToFloat(p); ok {
				idx := int(pf)
				if idx >= 0 && idx < len(words) {
					words[idx] = token
					if idx > maxIdx {
						maxIdx = idx
					}
				}
			}
		}
	}
	if maxIdx < 0 {
		return ""
	}
	var nonEmpty []string
	for i := 0; i <= maxIdx; i++ {
		if words[i] != "" {
			nonEmpty = append(nonEmpty, words[i])
		}
	}
	return strings.TrimSpace(strings.Join(nonEmpty, " "))
}

func extractGitlabBlobPlainSource(raw any) string {
	s, isS := raw.(string)
	if !isS || s == "" {
		return ""
	}
	_, preInner, _, _, ok := findLinearXMLElement(s, "pre", 0)
	if !ok {
		return ""
	}
	_, codeInner, _, _, okC := findLinearXMLElement(preInner, "code", 0)
	if !okC {
		codeInner = preInner
	}
	plain := stripTagsPreservingNewlinesLinear(codeInner)
	plain = stdhtml.UnescapeString(strings.ReplaceAll(plain, "&#x000A;", "\n"))
	plain = strings.TrimRight(strings.ReplaceAll(plain, "\r\n", "\n"), " \t\n")
	if strings.TrimSpace(plain) == "" {
		return ""
	}
	return plain
}

func cleanStackExchangeMarkdown(raw any) string {
	s, isS := raw.(string)
	if !isS || strings.TrimSpace(s) == "" {
		return ""
	}
	decoded := stdhtml.UnescapeString(strings.ReplaceAll(s, "\r\n", "\n"))
	lines := strings.Split(decoded, "\n")
	inFence := false
	for i, line := range lines {
		tr := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(tr, "```") || strings.HasPrefix(tr, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			continue
		}
		for _, tag := range []string{"<sub>", "</sub>", "<sup>", "</sup>", "<kbd>", "</kbd>"} {
			line = strings.ReplaceAll(line, tag, "")
		}
		lines[i] = line
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func lookupPubchemTocField(obj map[string]any, targetHeading string, depth int) string {
	if depth > 8 {
		return ""
	}
	secs, isA := obj["Section"].([]any)
	if !isA {
		return ""
	}
	for _, rs := range secs {
		so, okS := rs.(map[string]any)
		if !okS {
			continue
		}
		if ScalarToString(so["TOCHeading"]) == targetHeading {
			if infoArr, isI := so["Information"].([]any); isI && len(infoArr) > 0 {
				if ioObj, okIO := infoArr[0].(map[string]any); okIO {
					if valObj, okVO := ioObj["Value"].(map[string]any); okVO {
						if smArr, isSM := valObj["StringWithMarkup"].([]any); isSM && len(smArr) > 0 {
							if sm0, ok0 := smArr[0].(map[string]any); ok0 {
								if s := strings.TrimSpace(ScalarToString(sm0["String"])); s != "" {
									return s
								}
							}
						}
					}
				}
			}
		}
		if sub := lookupPubchemTocField(so, targetHeading, depth+1); sub != "" {
			return sub
		}
	}
	return ""
}

// ── Stage 2.6: Bounded Collection Operators (`maxItems <= 2000`, `maxGroups <= 50`) ─────────────

// SelectPreferWhere narrows an array value to the best matching element (`#13`).
func SelectPreferWhere(arr []any, pw *PreferWhereSpec) any {
	return SelectPreferWhereWithVars(arr, pw, nil)
}

var emptyNonNilConditionScope any = struct{}{}

// SelectPreferWhereWithVars narrows an array value to the first element matching `pw.When` or `pw.Path == pw.Equals`,
// falling back to `pw.FallbackEquals` or (when `pw.FallbackFirst` is set) `arr[0]`.
func SelectPreferWhereWithVars(arr []any, pw *PreferWhereSpec, varLookup func(string) string) any {
	if pw == nil {
		return nil
	}
	if pw.When != nil {
		for i, el := range arr {
			if i >= MaxCollectionItems {
				break
			}
			objScope := el
			if objScope == nil {
				objScope = emptyNonNilConditionScope
			}
			if evalConditionAny(*pw.When, el, objScope, varLookup, 0) {
				return el
			}
		}
		if pw.FallbackFirst && len(arr) > 0 {
			return arr[0]
		}
		return nil
	}
	if pw.Path == "" || pw.Equals == "" {
		return nil
	}
	var fallback any
	for i, el := range arr {
		if i >= MaxCollectionItems {
			break
		}
		fv := ScalarToString(GetByDotPath(el, pw.Path))
		if fv == pw.Equals {
			return el
		}
		if pw.FallbackEquals != "" && fv == pw.FallbackEquals && (fallback == nil || pw.FallbackLast) {
			fallback = el
		}
	}
	if fallback == nil && pw.FallbackFirst && len(arr) > 0 {
		return arr[0]
	}
	return fallback
}

// ApplyFilter filters bounded `[]map[string]any` items in O(n) (`#13`).
func ApplyFilter(items []map[string]any, flt *FilterSpec, params map[string]string, varLookup func(string) string) []map[string]any {
	if flt == nil || len(items) == 0 {
		return items
	}
	capLen := minInt(len(items), MaxCollectionItems)
	filtered := make([]map[string]any, 0, capLen)
	for _, it := range items[:capLen] {
		if flt.RequireField != "" {
			v := GetByDotPath(it, flt.RequireField)
			if s, isS := v.(string); isS {
				if strings.TrimSpace(s) == "" {
					continue
				}
			} else if !IsTruthy(v) {
				continue
			}
		}
		if flt.ExcludeFieldPrefix != nil {
			if strings.HasPrefix(ScalarToString(GetByDotPath(it, flt.ExcludeFieldPrefix.Field)), flt.ExcludeFieldPrefix.Prefix) {
				continue
			}
		}
		if flt.ExcludeFieldSuffixes != nil {
			sv := ScalarToString(GetByDotPath(it, flt.ExcludeFieldSuffixes.Field))
			if sv == "" {
				continue
			}
			badSuf := false
			for _, sf := range flt.ExcludeFieldSuffixes.Suffixes {
				if strings.HasSuffix(sv, sf) {
					badSuf = true
					break
				}
			}
			if badSuf {
				continue
			}
		}
		allOK := true
		for _, cond := range flt.All {
			if !EvalCondition(cond, it, it, varLookup) {
				allOK = false
				break
			}
		}
		if !allOK {
			continue
		}
		if len(flt.Any) > 0 {
			anyOK := false
			for _, cond := range flt.Any {
				if EvalCondition(cond, it, it, varLookup) {
					anyOK = true
					break
				}
			}
			if !anyOK {
				continue
			}
		}
		filtered = append(filtered, it)
	}

	if flt.TagFilterParam != nil {
		tagVal := strings.ToLower(params[flt.TagFilterParam.Param])
		if tagVal != "" && !strings.EqualFold(tagVal, flt.TagFilterParam.SkipIfEquals) {
			var subF []map[string]any
			for _, it := range filtered {
				if tArr, isT := GetByDotPath(it, flt.TagFilterParam.TagsField).([]any); isT {
					for _, t := range tArr {
						if strings.Contains(strings.ToLower(ScalarToString(t)), tagVal) {
							subF = append(subF, it)
							break
						}
					}
				}
			}
			if len(subF) > 0 {
				filtered = subF
			}
		}
	}
	return filtered
}

// ApplyStopWhere truncates items strictly before the first element matching cond (`maxItems <= 2000`).
func ApplyStopWhere(items []map[string]any, cond *ConditionSpec, varLookup func(string) string) []map[string]any {
	if cond == nil || len(items) == 0 {
		return items
	}
	capLen := minInt(len(items), MaxCollectionItems)
	for i, it := range items[:capLen] {
		if EvalCondition(*cond, it, it, varLookup) {
			return items[:i]
		}
	}
	return items[:capLen]
}

// ApplyDedupeBy deduplicates and merges items by `KeyPaths` (`#7`, `maxItems <= 2000`).
func ApplyDedupeBy(items []map[string]any, dd *DedupeSpec) []map[string]any {
	if len(items) == 0 {
		return items
	}
	capLen := minInt(len(items), MaxCollectionItems)
	if dd == nil || len(dd.KeyPaths) == 0 {
		out := make([]map[string]any, capLen)
		copy(out, items[:capLen])
		return out
	}
	sep := dd.MergeSep
	if sep == "" {
		sep = "; "
	}
	mLim := dd.MergeLimit
	if mLim <= 0 {
		mLim = 4
	}
	type mergedEntry struct {
		item  map[string]any
		texts []string
		seen  map[string]bool
		flag  bool
	}
	var order []string
	byKey := make(map[string]*mergedEntry)

	addMergedPiece := func(ent *mergedEntry, piece string) {
		p := strings.TrimSpace(piece)
		if p != "" && !ent.seen[p] {
			ent.seen[p] = true
			ent.texts = append(ent.texts, p)
		}
	}

	for _, it := range items[:capLen] {
		key := ""
		for _, kp := range dd.KeyPaths {
			key = strings.TrimSpace(ScalarToString(GetByDotPath(it, kp)))
			if key != "" {
				break
			}
		}
		if key == "" {
			continue
		}
		var priorMerged []string
		if dd.MergeTargetField != "" {
			if existing := strings.TrimSpace(ScalarToString(it[dd.MergeTargetField])); existing != "" {
				priorMerged = strings.Split(existing, sep)
			}
		}
		locPiece := ""
		for _, mp := range dd.MergeTextPaths {
			if strings.Contains(mp, "+") {
				var subP []string
				for _, f := range strings.Split(mp, "+") {
					sv := strings.TrimSpace(ScalarToString(GetByDotPath(it, strings.TrimSpace(f))))
					if sv != "" {
						subP = append(subP, sv)
					}
				}
				locPiece = strings.Join(subP, ", ")
			} else {
				locPiece = strings.TrimSpace(ScalarToString(GetByDotPath(it, mp)))
			}
			if locPiece != "" {
				break
			}
		}
		boolHit := false
		if dd.OrBoolTargetField != "" && IsTruthy(it[dd.OrBoolTargetField]) {
			boolHit = true
		}
		for _, bp := range dd.OrBoolPaths {
			if boolHit {
				break
			}
			bv := GetByDotPath(it, bp)
			if s, isS := bv.(string); isS {
				if strings.Contains(strings.ToLower(s), "remote") {
					boolHit = true
					break
				}
			} else if IsTruthy(bv) {
				boolHit = true
				break
			}
		}
		if ex, okE := byKey[key]; okE {
			for _, pm := range priorMerged {
				addMergedPiece(ex, pm)
			}
			addMergedPiece(ex, locPiece)
			if boolHit {
				ex.flag = true
			}
		} else {
			clone := make(map[string]any, len(it)+2)
			for k, v := range it {
				clone[k] = v
			}
			ent := &mergedEntry{item: clone, seen: make(map[string]bool), flag: boolHit}
			for _, pm := range priorMerged {
				addMergedPiece(ent, pm)
			}
			addMergedPiece(ent, locPiece)
			byKey[key] = ent
			order = append(order, key)
		}
	}

	out := make([]map[string]any, 0, len(order))
	for _, k := range order {
		ent := byKey[k]
		txts := ent.texts
		if len(txts) > mLim {
			txts = txts[:mLim]
		}
		if dd.MergeTargetField != "" {
			ent.item[dd.MergeTargetField] = strings.Join(txts, sep)
		}
		if dd.OrBoolTargetField != "" {
			ent.item[dd.OrBoolTargetField] = ent.flag
		}
		out = append(out, ent.item)
	}
	return out
}

// ApplySort stably sorts up to `MaxCollectionItems` (`2,000`) items in O(n log n) (`#19`).
func sortKeyRawValue(it map[string]any, sk SortKeySpec) any {
	if len(sk.Paths) > 0 {
		capP := minInt(len(sk.Paths), MaxSortKeyPaths)
		for _, p := range sk.Paths[:capP] {
			v := GetByDotPath(it, p)
			if v == nil {
				continue
			}
			switch v.(type) {
			case map[string]any, []any:
				continue
			}
			if strings.TrimSpace(ScalarToString(v)) != "" {
				return v
			}
		}
		return nil
	}
	return GetByDotPath(it, sk.Field)
}

func ApplySort(items []map[string]any, keys []SortKeySpec) []map[string]any {
	return ApplySortWithOptions(items, keys, nil, nil)
}

func ApplySortWithLookup(items []map[string]any, keys []SortKeySpec, varLookup func(string) string) []map[string]any {
	return ApplySortWithOptions(items, keys, varLookup, nil)
}

func ApplySortWithOptions(items []map[string]any, keys []SortKeySpec, varLookup func(string) string, hooks *SanitizerHooks) []map[string]any {
	if len(items) == 0 {
		return items
	}
	capLen := minInt(len(items), MaxCollectionItems)
	sorted := make([]map[string]any, capLen)
	copy(sorted, items[:capLen])
	if len(keys) == 0 || capLen <= 1 {
		return sorted
	}

	keyCap := minInt(len(keys), MaxSortKeys)
	activeKeys := keys[:keyCap]

	// Precompile any optional RE2 pattern guards once per sort key.
	patternRxs := make([]*regexp.Regexp, keyCap)
	for kIdx, sk := range activeKeys {
		if sk.Pattern != "" {
			if rx, err := compileConditionRegex(sk.Pattern, false); err == nil {
				patternRxs[kIdx] = rx
			}
		}
	}
	readStr := func(kIdx int, sk SortKeySpec, it map[string]any) string {
		s := ScalarToString(sortKeyRawValue(it, sk))
		if sk.PlainMaxChars > 0 {
			s = evalPlainFieldStep(s, sk.PlainMaxChars, hooks)
		}
		if rx := patternRxs[kIdx]; rx != nil {
			t := strings.TrimSpace(s)
			if t == "" || !rx.MatchString(t) {
				return ""
			}
			return t
		}
		return s
	}

	// Precompute parsed dates, versions, semverCore keys, explicit rank orders, and `when` predicates once per row.
	type precomputedDateMap map[int]int64
	dateCaches := make([]precomputedDateMap, keyCap)
	versionCaches := make([][]ParsedVersion, keyCap)
	semverCoreCaches := make([][]semverCoreKey, keyCap)
	orderCaches := make([][]int, keyCap)
	whenCaches := make([][]bool, keyCap)

	for kIdx, sk := range activeKeys {
		if sk.When != nil {
			wc := make([]bool, capLen)
			for i, it := range sorted {
				wc[i] = EvalCondition(*sk.When, nil, it, varLookup)
			}
			whenCaches[kIdx] = wc
			continue
		}
		if len(sk.Order) > 0 {
			ordCap := minInt(len(sk.Order), MaxSortOrderValues)
			lowerOrd := make([]string, ordCap)
			for oi, ov := range sk.Order[:ordCap] {
				lowerOrd[oi] = strings.ToLower(strings.TrimSpace(ov))
			}
			oc := make([]int, capLen)
			for i, it := range sorted {
				sv := strings.ToLower(strings.TrimSpace(readStr(kIdx, sk, it)))
				rank := ordCap
				for oi, want := range lowerOrd {
					if sv == want {
						rank = oi
						break
					}
				}
				oc[i] = rank
			}
			orderCaches[kIdx] = oc
			continue
		}
		switch sk.Type {
		case "date":
			dm := make(precomputedDateMap, capLen)
			for i, it := range sorted {
				if t, ok := ParseNormalizedDate(sortKeyRawValue(it, sk), nil, ""); ok {
					dm[i] = t.UnixMilli()
				} else {
					dm[i] = math.MinInt64
				}
			}
			dateCaches[kIdx] = dm
		case "version":
			pv := make([]ParsedVersion, capLen)
			for i, it := range sorted {
				pv[i] = ParseVersion(readStr(kIdx, sk, it))
			}
			versionCaches[kIdx] = pv
		case "semverCore":
			sc := make([]semverCoreKey, capLen)
			for i, it := range sorted {
				sc[i] = parseSemverCore(readStr(kIdx, sk, it))
			}
			semverCoreCaches[kIdx] = sc
		}
	}

	indices := make([]int, capLen)
	for i := range indices {
		indices[i] = i
	}

	sort.SliceStable(indices, func(a, b int) bool {
		ia, ib := indices[a], indices[b]
		for kIdx, sk := range activeKeys {
			desc := sk.Dir == "desc"
			if sk.When != nil {
				ba := whenCaches[kIdx][ia]
				bb := whenCaches[kIdx][ib]
				if ba != bb {
					if desc {
						return ba && !bb
					}
					return !ba && bb
				}
				continue
			}
			if oc := orderCaches[kIdx]; oc != nil {
				ra, rb := oc[ia], oc[ib]
				if ra != rb {
					if desc {
						return ra > rb
					}
					return ra < rb
				}
				continue
			}
			switch sk.Type {
			case "bool":
				ba := IsTruthy(sortKeyRawValue(sorted[ia], sk))
				bb := IsTruthy(sortKeyRawValue(sorted[ib], sk))
				if ba != bb {
					if desc {
						return ba && !bb
					}
					return !ba && bb
				}
			case "num":
				na, oka := ValueToFloat(sortKeyRawValue(sorted[ia], sk))
				nb, okb := ValueToFloat(sortKeyRawValue(sorted[ib], sk))
				if oka != okb {
					// Valid finite numbers always precede missing/NaN/Inf values regardless of asc/desc,
					// preserving strict weak ordering and stability among invalid items.
					return oka
				}
				if oka && na != nb {
					if desc {
						return na > nb
					}
					return na < nb
				}
			case "version":
				pa := versionCaches[kIdx][ia]
				pb := versionCaches[kIdx][ib]
				if pa.OK != pb.OK {
					// Parseable versions precede values that do not parse in both directions (like `num`);
					// values that do not parse tie, so they keep their input order.
					return pa.OK
				}
				if pa.OK {
					if c := CompareParsedVersions(pa, pb); c != 0 {
						if desc {
							return c > 0
						}
						return c < 0
					}
				}
			case "semverCore":
				ca := semverCoreCaches[kIdx][ia]
				cb := semverCoreCaches[kIdx][ib]
				if c := compareSemverCoreKeys(ca, cb); c != 0 {
					if desc {
						return c > 0
					}
					return c < 0
				}
			case "date":
				da := dateCaches[kIdx][ia]
				db := dateCaches[kIdx][ib]
				if da != db {
					if desc {
						return da > db
					}
					return da < db
				}
			default:
				sa := readStr(kIdx, sk, sorted[ia])
				sb := readStr(kIdx, sk, sorted[ib])
				if sa != sb {
					if desc {
						return sa > sb
					}
					return sa < sb
				}
			}
		}
		return false
	})

	out := make([]map[string]any, capLen)
	for i, origIdx := range indices {
		out[i] = sorted[origIdx]
	}
	return out
}

// ApplyReverse returns a new slice with the items in reverse order (capped at MaxCollectionItems).
func ApplyReverse(items []map[string]any) []map[string]any {
	if len(items) == 0 {
		return items
	}
	capLen := minInt(len(items), MaxCollectionItems)
	out := make([]map[string]any, capLen)
	for i := 0; i < capLen; i++ {
		out[i] = items[capLen-1-i]
	}
	return out
}

// ApplyPinFirst moves the first row matching pf.When to index 0, or places row 0 of pf.FromCollection at index 0
// while skipping rows in items with the same trimmed pf.KeyField value.
func ApplyPinFirst(items []map[string]any, rootObj map[string]any, pf *PinFirstSpec, varLookup func(string) string) []map[string]any {
	if pf == nil {
		return items
	}
	capLen := minInt(len(items), MaxCollectionItems)
	if pf.When != nil {
		if capLen <= 1 {
			return items
		}
		winIdx := -1
		for i := 0; i < capLen; i++ {
			if EvalCondition(*pf.When, nil, items[i], varLookup) {
				winIdx = i
				break
			}
		}
		if winIdx <= 0 {
			return items[:capLen]
		}
		out := make([]map[string]any, 0, capLen)
		out = append(out, items[winIdx])
		out = append(out, items[:winIdx]...)
		out = append(out, items[winIdx+1:capLen]...)
		return out
	}
	if pf.FromCollection == "" || pf.KeyField == "" {
		return items
	}
	fromArr, _ := rootObj[pf.FromCollection].([]any)
	var target map[string]any
	for _, el := range fromArr {
		if m, ok := el.(map[string]any); ok {
			target = m
			break
		}
	}
	if target == nil {
		return items
	}
	targetKey := strings.TrimSpace(ScalarToString(GetByDotPath(target, pf.KeyField)))
	out := make([]map[string]any, 0, minInt(capLen+1, MaxCollectionItems))
	out = append(out, target)
	for _, it := range items[:capLen] {
		if len(out) >= MaxCollectionItems {
			break
		}
		if targetKey != "" && strings.TrimSpace(ScalarToString(GetByDotPath(it, pf.KeyField))) == targetKey {
			continue
		}
		out = append(out, it)
	}
	return out
}

// GroupedItems holds one ordered partition produced by `ApplyGroupBy`.
type GroupedItems struct {
	Group string
	Items []map[string]any
}

// ApplyGroupBy partitions items into ordered groups (`#20`, `maxGroups <= 50`).
func ApplyGroupBy(items []map[string]any, gb *GroupBySpec) []GroupedItems {
	if gb == nil || gb.Field == "" || len(items) == 0 {
		return nil
	}
	maxGroups := gb.MaxGroups
	if maxGroups <= 0 || maxGroups > MaxGroups {
		maxGroups = MaxGroups
	}
	defaultGrp := gb.DefaultGroup
	if defaultGrp == "" && !gb.CompactHeading {
		defaultGrp = "Other"
	}
	capLen := minInt(len(items), MaxCollectionItems)

	var order []string
	byGroup := make(map[string][]map[string]any)
	for _, it := range items[:capLen] {
		g := strings.TrimSpace(ScalarToString(GetByDotPath(it, gb.Field)))
		if g == "" {
			g = defaultGrp
		}
		if _, exists := byGroup[g]; !exists {
			if len(order) >= maxGroups {
				continue
			}
			order = append(order, g)
		}
		byGroup[g] = append(byGroup[g], it)
	}

	out := make([]GroupedItems, len(order))
	for i, g := range order {
		out[i] = GroupedItems{Group: g, Items: byGroup[g]}
	}
	return out
}

// EvalCount returns the bounded length of an array (`<= 2000`).
func EvalCount(raw any) int {
	switch tv := raw.(type) {
	case []any:
		return minInt(len(tv), MaxCollectionItems)
	case []map[string]any:
		return minInt(len(tv), MaxCollectionItems)
	case []string:
		return minInt(len(tv), MaxCollectionItems)
	default:
		return 0
	}
}

// EvalSum sums numeric scalars (or `fieldPath` inside objects) across up to `MaxCollectionItems` (`2,000`) items.
func EvalSum(raw any, fieldPath string) (float64, bool) {
	var sum float64
	count := 0
	switch tv := raw.(type) {
	case []any:
		for i, el := range tv {
			if i >= MaxCollectionItems {
				break
			}
			target := el
			if fieldPath != "" {
				target = GetByDotPath(el, fieldPath)
			}
			if f, ok := ValueToFloat(target); ok {
				sum += f
				count++
			}
		}
	case []map[string]any:
		for i, el := range tv {
			if i >= MaxCollectionItems {
				break
			}
			target := any(el)
			if fieldPath != "" {
				target = GetByDotPath(el, fieldPath)
			}
			if f, ok := ValueToFloat(target); ok {
				sum += f
				count++
			}
		}
	default:
		return 0, false
	}
	if count == 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return 0, false
	}
	return sum, true
}

// ── Stage 2.7: Unified Variable & Chained Pipeline Evaluator ────────────────────────────────────

func extractObjectEntries(rootObj map[string]any, spec *ObjectEntriesSpec) ([]map[string]any, int) {
	if spec == nil {
		return nil, 0
	}
	keyField := spec.KeyField
	if keyField == "" {
		keyField = "key"
	}
	for _, p := range spec.Paths {
		m, ok := GetByDotPath(rootObj, p).(map[string]any)
		if !ok || len(m) == 0 {
			continue
		}
		keys := sortedMapKeys(m)
		totalLen := len(keys)
		capLen := minInt(len(keys), MaxCollectionItems)
		rows := make([]map[string]any, 0, capLen)
		for _, k := range keys[:capLen] {
			sub, isSub := m[k].(map[string]any)
			if !isSub {
				if spec.ValueField != "" && scalarRowValue(m[k]) {
					rows = append(rows, map[string]any{keyField: k, spec.ValueField: m[k]})
				}
				continue
			}
			cloned := make(map[string]any, len(sub)+1)
			for sk, sv := range sub {
				cloned[sk] = sv
			}
			cloned[keyField] = k
			rows = append(rows, cloned)
		}
		return rows, totalLen
	}
	return nil, 0
}

func resolveSafePublicHTTPSURL(raw, baseURL string, hooks *SanitizerHooks) string {
	t := strings.TrimSpace(raw)
	if t == "" || strings.HasPrefix(t, "#") || strings.IndexByte(t, '\\') >= 0 || strings.ContainsAny(t, " \t\r\n<>()") || (!strings.HasPrefix(t, "//") && isDangerousLinkDestination(t)) {
		return ""
	}
	if strings.HasPrefix(t, "https://") {
		if isSafePublicHTTPSURL(t, hooks) {
			return t
		}
		return ""
	}
	canonicalize := func(cand string) string {
		u, err := url.Parse(cand)
		if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil {
			return ""
		}
		port := u.Port()
		if port != "" && port != "443" {
			return ""
		}
		u.Scheme = "https"
		u.Host = strings.ToLower(u.Hostname())
		out := u.String()
		if isSafePublicHTTPSURL(out, hooks) && !strings.ContainsAny(out, " \t\r\n<>()") {
			return out
		}
		return ""
	}
	if strings.HasPrefix(t, "//") {
		if strings.HasPrefix(t, "///") {
			return ""
		}
		return canonicalize("https:" + t)
	}
	if len(t) >= 8 && strings.EqualFold(t[:8], "https://") {
		return canonicalize(t)
	}
	if baseURL != "" {
		bu, err1 := url.Parse(strings.TrimSpace(baseURL))
		ru, err2 := url.Parse(t)
		if err1 == nil && err2 == nil {
			return canonicalize(bu.ResolveReference(ru).String())
		}
	}
	return ""
}

func runCollectionPipeline(rootObj map[string]any, cp CollectionPipelineSpec, params map[string]string, varLookup func(string) string) []map[string]any {
	return runCollectionPipelineWithHooks(rootObj, cp, params, varLookup, nil)
}

func runCollectionPipelineWithHooks(rootObj map[string]any, cp CollectionPipelineSpec, params map[string]string, varLookup func(string) string, hooks *SanitizerHooks) []map[string]any {
	rows, _ := runCollectionPipelineWithTuple(rootObj, cp, params, varLookup, hooks)
	return rows
}

func runCollectionPipelineWithTuple(rootObj map[string]any, cp CollectionPipelineSpec, params map[string]string, varLookup func(string) string, hooks *SanitizerHooks) ([]map[string]any, []string) {
	var rawArr []map[string]any
	var tupleCols []string
	if cp.ParallelArrays != nil {
		rawArr = zipParallelArrays(rootObj, cp.ParallelArrays, params, MaxCollectionItems)
	} else if cp.ObjectEntries != nil {
		rawArr, _ = extractObjectEntries(rootObj, cp.ObjectEntries)
	} else if cp.ArrayPath != "" || len(cp.ArrayPaths) > 0 {
		rawArr, tupleCols = collectionSourceRowsWithTuple(rootObj, cp, hooks)
	} else if cp.FindArray != nil {
		rawArr = findArrayRows(rootObj, cp.FindArray, cp.CaseInsensitive) // PRIMITIVES-RFC P22
	} else if cp.TreeWalk != nil {
		emitStopCap := 0
		if cp.Limit > 0 && !cp.KeepLast && len(cp.Unnest) == 0 && len(cp.Concat) == 0 && cp.Join == nil &&
			cp.StopWhere == nil && cp.Filter == nil && cp.DedupeBy == nil && len(cp.Sort) == 0 && !cp.Reverse && cp.PinFirst == nil {
			emitStopCap = cp.Limit
		}
		rawArr = evalTreeWalk(rootObj, cp.TreeWalk, emitStopCap)
	}
	// P6: source -> unnest -> concat -> join -> filter -> dedupe -> sort -> limit.
	if len(cp.Unnest) > 0 {
		rawArr = applyUnnest(rawArr, cp.Unnest)
	}
	if len(cp.Concat) > 0 {
		rawArr = appendConcatRows(rawArr, rootObj, cp.Concat)
	}
	if cp.Join != nil {
		rawArr = applyCollectionJoin(rawArr, rootObj, cp.Join)
	}
	if cp.StopWhere != nil {
		rawArr = ApplyStopWhere(rawArr, cp.StopWhere, varLookup)
	}
	if cp.Filter != nil {
		rawArr = ApplyFilter(rawArr, cp.Filter, params, varLookup)
	}
	if cp.DedupeBy != nil {
		rawArr = ApplyDedupeBy(rawArr, cp.DedupeBy)
	}
	if len(cp.Sort) > 0 {
		rawArr = ApplySortWithOptions(rawArr, cp.Sort, varLookup, hooks)
	}
	if cp.Reverse {
		rawArr = ApplyReverse(rawArr)
	}
	if cp.PinFirst != nil {
		rawArr = ApplyPinFirst(rawArr, rootObj, cp.PinFirst, varLookup)
	}
	if cp.Limit > 0 && len(rawArr) > cp.Limit {
		if cp.KeepLast {
			rawArr = rawArr[len(rawArr)-cp.Limit:]
		} else {
			rawArr = rawArr[:cp.Limit]
		}
	}
	return rawArr, tupleCols
}

func runStepPipeline(initial any, steps []StepSpec, activeObj map[string]any, varLookup func(string) string, origURL string, opts ExecuteOptions) any {
	cur := initial
	stepCap := minInt(len(steps), MaxPipelineSteps)
	for i := 0; i < stepCap; i++ {
		st := steps[i]
		switch st.Op {
		case "parseJson":
			cur = ParseEmbeddedJSON(ScalarToString(cur), st.MaxBytes, st.MaxDepth)

		case "treeText":
			cur = evalTreeText(cur, st, origURL, opts)

		case "path":
			cur = GetByDotPath(cur, st.Path)

		case "resolveUrl":
			if h := opts.Sanitizer; st.Mode == "encode" && h != nil && h.ResolveEncodedHTTPSURL != nil {
				// The resolver's result passes the same public-URL gate as every other resolved link.
				cur = h.ResolveEncodedHTTPSURL(ScalarToString(cur), origURL)
			}
			cur = resolveSafePublicHTTPSURL(ScalarToString(cur), origURL, opts.Sanitizer)

		case "split":
			parts := SplitLinear(ScalarToString(cur), st.Sep, st.Limit)
			if st.Index != nil {
				idx := *st.Index
				if idx < 0 {
					idx = len(parts) + idx
				}
				if idx >= 0 && idx < len(parts) {
					cur = parts[idx]
				} else {
					cur = st.Default
				}
			} else {
				cur = parts
			}

		case "join":
			if arr, isA := cur.([]any); isA {
				var sb strings.Builder
				first := true
				for _, el := range arr[:minInt(len(arr), MaxCollectionItems)] {
					s := strings.TrimSpace(ScalarToString(el))
					if s == "" {
						continue
					}
					if !first && st.Sep != "" {
						if sb.Len()+len(st.Sep) >= MaxScalarOutputBytes {
							sb.WriteString(st.Sep[:MaxScalarOutputBytes-sb.Len()])
							break
						}
						sb.WriteString(st.Sep)
					}
					first = false
					if sb.Len()+len(s) >= MaxScalarOutputBytes {
						sb.WriteString(s[:MaxScalarOutputBytes-sb.Len()])
						break
					}
					sb.WriteString(s)
				}
				cur = capScalarOutput(sb.String())
			} else {
				cur = capScalarOutput(ScalarToString(cur))
			}

		case "replaceLiteral":
			cur = ReplaceLiteralBounded(ScalarToString(cur), st.From, st.To)

		case "trimPrefix":
			cur = TrimPrefixOp(ScalarToString(cur), st.Prefix, st.IgnoreCase)

		case "trimSuffix":
			cur = TrimSuffixOp(ScalarToString(cur), st.Suffix, st.IgnoreCase)

		case "stripFrontmatter":
			cur = capScalarOutput(stripLeadingYAMLFrontmatter(ScalarToString(cur)))

		case "truncate":
			cur = capScalarOutput(TruncateRunesUTF8(ScalarToString(cur), st.MaxChars, st.Ellipsis))

		case "case":
			cur = FormatCase(ScalarToString(cur), st.CaseMode)

		case "slugToTitle":
			cur = SlugToTitle(ScalarToString(cur))

		case "urlSlugTitle":
			cur = EvalURLSlugTitle(ScalarToString(cur), st, opts.Sanitizer)

		case "rejectNegativeTitle":
			cur = EvalRejectNegativeTitle(ScalarToString(cur), ResolveTitleStepValues(st, varLookup))

		case "cleanCompositeTitle":
			cur = EvalCleanCompositeTitle(ScalarToString(cur), ResolveTitleStepValues(st, varLookup), opts.Sanitizer)

		case "trim":
			cur = capScalarOutput(strings.TrimSpace(ScalarToString(cur)))

		case "stripTags":
			cur = capScalarOutput(stripTagsInlineLinear(ScalarToString(cur)))

		case "stripLeadingH1":
			cur = capScalarOutput(stripLeadingMarkdownH1(ScalarToString(cur)))

		case "demoteH1":
			cur = capScalarOutput(demoteLeadingMarkdownH1(ScalarToString(cur)))

		case "htmlToMd":
			convOpts := opts
			if st.NoImages && opts.HTMLToMarkdownNoImages != nil {
				convOpts.HTMLToMarkdown = opts.HTMLToMarkdownNoImages
			}
			mdOut := convertHTMLScalarToMarkdown(ScalarToString(cur), origURL, convOpts)
			if st.PublicHTTPSImagesOnly {
				mdOut = filterPublicHTTPSMarkdownImages(mdOut, opts.Sanitizer)
			}
			cur = capScalarOutput(mdOut)

		case "plainField":
			if st.Mode == "escapeMarkdown" {
				cur = capScalarOutput(evalEscapeMarkdownPlainField(ScalarToString(cur), st.MaxChars))
			} else if st.Mode == "textLines" {
				cur = capScalarOutput(evalTextLinesPlainField(ScalarToString(cur), st.MaxChars, opts.Sanitizer))
			} else if h := opts.Sanitizer; st.Mode == "richMarkdown" && h != nil && h.SanitizeRichField != nil {
				cur = capScalarOutput(h.SanitizeRichField(ScalarToString(cur), origURL, st.MaxChars))
			} else {
				cur = capScalarOutput(evalPlainFieldStep(ScalarToString(cur), st.MaxChars, opts.Sanitizer))
			}

		case "regex":
			if st.Mode == "findAll" {
				if found := evalRegexFindAll(ScalarToString(cur), st); found != nil {
					cur = found
				} else {
					cur = ""
				}
			} else {
				cur = evalRegexStep(ScalarToString(cur), st)
			}

		case "sanitizeUntrusted":
			cur = evalSanitizeUntrustedStep(ScalarToString(cur), opts.Sanitizer)

		case "math":
			cur = evalMathStep(ScalarToString(cur), st, varLookup)

		case "joinNonEmpty":
			cur = evalJoinNonEmptyStep(st, varLookup)

		case "urlEncode", "urlDecode":
			cur = evalURLEscapeStep(ScalarToString(cur), st)

		case "urlQuery":
			cur = evalURLQueryStep(ScalarToString(cur), st, varLookup)

		case "checkDigit":
			cur = evalCheckDigitStep(ScalarToString(cur), st)

		case "toInt":
			cur = evalToIntStep(ScalarToString(cur), st)

		case "coalesce":
			if strings.TrimSpace(ScalarToString(cur)) == "" {
				for _, cand := range st.Values {
					expanded := strings.TrimSpace(expandPlainTemplate(cand, varLookup))
					if expanded != "" {
						cur = capScalarOutput(expanded)
						break
					}
				}
			}

		case "lookup":
			cur = EvalLookup(ScalarToString(cur), st.Map, st.Default, st.IgnoreCase)

		case "boolMap":
			if IsTruthy(cur) {
				cur = capScalarOutput(st.TrueValue)
			} else {
				cur = capScalarOutput(st.FalseValue)
			}

		case "when":
			if st.When != nil {
				if EvalCondition(*st.When, cur, activeObj, varLookup) {
					if st.Then != "" {
						cur = capScalarOutput(expandPlainTemplate(st.Then, varLookup))
					}
				} else {
					cur = capScalarOutput(expandPlainTemplate(st.Else, varLookup))
				}
			}

		case "formatDate":
			cur = FormatDateValue(cur, st.Date)

		case "formatCurrency":
			cur = FormatCurrencyValue(cur, st.Currency, activeObj, varLookup)

		case "formatNumber":
			cur = FormatNumberValue(cur, st.Number)

		case "formatBytes":
			cur = FormatBytesValue(cur, st.Bytes)

		case "formatDuration":
			cur = FormatDurationValue(cur, st.Duration)

		case "formatUnit":
			cur = FormatUnitValue(cur, st.Unit, activeObj, varLookup)

		case "count":
			target := cur
			if st.Path != "" {
				target = GetByDotPath(activeObj, st.Path)
			}
			if target == nil {
				cur = ""
			} else {
				cur = strconv.Itoa(EvalCount(target))
			}

		case "sum":
			target := cur
			if st.Path != "" && activeObj != nil {
				if _, isArr := cur.([]any); !isArr {
					target = activeObj
				}
			}
			if sumVal, ok := EvalSum(target, st.Path); ok {
				if sumVal == math.Trunc(sumVal) && math.Abs(sumVal) < 1e15 {
					cur = strconv.FormatInt(int64(sumVal), 10)
				} else {
					cur = strconv.FormatFloat(sumVal, 'f', -1, 64)
				}
			} else {
				cur = ""
			}

		case "max", "min":
			cur = EvalAggregate(cur, st)
		}
	}
	return cur
}

func convertHTMLScalarToMarkdown(s, origURL string, opts ExecuteOptions) string {
	if strings.TrimSpace(s) == "" {
		return ""
	}
	if opts.HTMLToMarkdown != nil {
		if strings.IndexByte(s, '<') < 0 && strings.IndexByte(s, '&') < 0 {
			return strings.TrimSpace(sanitizeMarkdownBody(s, opts.Sanitizer))
		}
		md, _ := opts.HTMLToMarkdown(s, origURL)
		if strings.TrimSpace(md) != "" {
			return strings.TrimSpace(md)
		}
	}
	return stripTagsInlineLinear(stripScriptsStylesNoscriptLinear(s))
}

// varKeepsFanOutList reports whether a var consumes a P5 `[*]` fan-out as the whole list: `join`
// (and `linksVars` over such a var), P4 `each`, and the list aggregations `count`, `sum`, `max` and `min`.
// Every other var takes the first non-empty fan-out value.
func varKeepsFanOutList(spec VarSpec) bool {
	if spec.Join != "" || spec.Each != nil || spec.PreferWhere != nil {
		return true
	}
	if len(spec.Steps) == 0 {
		return false
	}
	op := spec.Steps[0].Op
	return op == "count" || op == "sum" || IsAggregateOp(op)
}

// varStepsTakeRawValue reports whether the var's first step reads the raw selected path value instead of
// its formatted string: parseJson, path, count, sum, and max / min without `each` (with `each`, max / min
// read the element results; see evalEachValue).
func varStepsTakeRawValue(spec VarSpec) bool {
	if len(spec.Steps) == 0 {
		return false
	}
	switch op := spec.Steps[0].Op; op {
	case "parseJson", "count", "sum", "path", "treeText":
		return true
	default:
		return IsAggregateOp(op) && spec.Each == nil
	}
}

// varHasFanOutPath reports whether any of the var's `paths` contains a P5 `[*]` fan-out.
func varHasFanOutPath(spec VarSpec) bool {
	for _, p := range spec.Paths {
		if PathHasFanOut(p) {
			return true
		}
	}
	return false
}

func formatExtractedValue(raw any, spec VarSpec, varLookup func(string) string, origURL string, opts ExecuteOptions) string {
	if raw == nil {
		return ""
	}
	if spec.PreferWhere != nil {
		arr, isArr := raw.([]any)
		if !isArr {
			return ""
		}
		picked := SelectPreferWhereWithVars(arr, spec.PreferWhere, varLookup)
		if picked == nil {
			return ""
		}
		raw = picked
		if spec.SubField != "" {
			raw = GetByDotPath(picked, spec.SubField)
			spec.SubField = ""
		}
		spec.PreferWhere = nil
		if raw == nil {
			return ""
		}
	}

	switch spec.Format {
	case "raw_scalar":
		if jn, isJN := raw.(json.Number); isJN {
			return jn.String()
		}
		return ScalarToString(raw)
	case "int_comma":
		if f, ok := ValueToFloat(raw); ok {
			if n, okI := safeRoundInt64(f); okI {
				return formatIntComma(n)
			}
			zeroDec := 0
			return FormatNumberValue(f, &NumberFormatSpec{Decimals: &zeroDec, ThousandsSep: ","})
		}
		return ""
	case "usd_compact":
		return formatUSDCompact(raw)
	case "usd_per_million_tokens":
		return formatUSDPerMillionTokens(raw)
	case "date_parts":
		if t, ok := ParseNormalizedDate(raw, nil, ""); ok {
			arr, _ := raw.([]any)
			if len(arr) == 1 {
				return strconv.Itoa(t.Year())
			}
			if len(arr) == 2 {
				return fmt.Sprintf("%d-%02d", t.Year(), int(t.Month()))
			}
			parts := make([]string, 0, len(arr))
			for idx, el := range arr {
				f, okF := ValueToFloat(el)
				if !okF {
					continue
				}
				n := int64(f)
				if idx == 0 {
					parts = append(parts, strconv.FormatInt(n, 10))
				} else {
					parts = append(parts, fmt.Sprintf("%02d", n))
				}
			}
			return strings.Join(parts, "-")
		}
		return ""
	case "array_len":
		if arr, isA := raw.([]any); isA {
			return strconv.Itoa(len(arr))
		}
		return ""
	case "array_len_comma":
		if arr, isA := raw.([]any); isA {
			return formatIntComma(int64(len(arr)))
		}
		return ""
	case "object_keys":
		obj, isO := raw.(map[string]any)
		if !isO || len(obj) == 0 {
			return ""
		}
		keys := sortedMapKeys(obj)
		if spec.Limit > 0 && len(keys) > spec.Limit {
			keys = keys[:spec.Limit]
		} else if len(keys) > 200 {
			keys = keys[:200]
		}
		if spec.ItemWrap != "" {
			for i, k := range keys {
				cleanK := k
				if spec.ItemWrap == "`" {
					cleanK = sanitizeInlineCodeVal(cleanK)
				}
				keys[i] = spec.ItemWrap + cleanK + spec.ItemWrap
			}
		} else if strings.Contains(spec.Join, "`") {
			for i, k := range keys {
				keys[i] = sanitizeInlineCodeVal(k)
			}
		}
		sep := spec.Join
		if sep == "" {
			sep = ", "
		}
		return strings.Join(keys, sep)
	case "epoch_sec_date":
		if f, ok := ValueToFloat(raw); ok && f > 0 {
			if t, okT := epochFloatToUTC(f, "s"); okT {
				return t.Format("2006-01-02")
			}
		}
		return ""
	case "epoch_ms_date":
		if f, ok := ValueToFloat(raw); ok && f > 0 {
			if t, okT := epochFloatToUTC(f, "ms"); okT {
				return t.Format("2006-01-02")
			}
		}
		return ""
	case "bytes_human":
		return formatBytesLegacyHuman(raw)
	case "inverted_abstract":
		return reconstructInvertedAbstract(raw)
	case "gitlab_blob_html":
		return extractGitlabBlobPlainSource(raw)
	case "html_to_md":
		return convertHTMLScalarToMarkdown(ScalarToString(raw), origURL, opts)
	case "se_markdown":
		return cleanStackExchangeMarkdown(raw)
	case "fiscal_mmdd":
		s := strings.TrimSpace(ScalarToString(raw))
		if len(s) == 4 {
			return s[:2] + "/" + s[2:]
		}
		return ""
	}

	if arr, isArr := raw.([]any); isArr {
		lim := spec.Limit
		if lim <= 0 {
			if spec.DomObjectScalar {
				lim = 20
			} else {
				lim = 500
			}
		} else if lim > 500 {
			lim = 500
		}
		if lim > len(arr) {
			lim = len(arr)
		}
		var items []string
		for _, el := range arr[:lim] {
			itemStr := ""
			if spec.SubFieldsJoin != nil {
				if obj, okObj := el.(map[string]any); okObj {
					var subParts []string
					for _, sf := range spec.SubFieldsJoin.Fields {
						if sv := strings.TrimSpace(ScalarToString(obj[sf])); sv != "" {
							subParts = append(subParts, sv)
						}
					}
					if len(subParts) > 0 {
						itemStr = strings.Join(subParts, spec.SubFieldsJoin.Sep)
					} else if spec.SubFieldsJoin.FallbackField != "" {
						itemStr = ScalarToString(obj[spec.SubFieldsJoin.FallbackField])
					}
				}
			} else if spec.SubField != "" {
				if obj, okObj := el.(map[string]any); okObj {
					itemStr = ScalarToString(GetByDotPath(obj, spec.SubField))
				}
			} else if spec.DomObjectScalar {
				if obj, okObj := el.(map[string]any); okObj {
					itemStr = ScalarToString(obj["name"])
					if itemStr == "" {
						itemStr = ScalarToString(obj["value"])
					}
				} else {
					itemStr = ScalarToString(el)
				}
			} else {
				itemStr = ScalarToString(el)
			}
			if itemStr != "" {
				if spec.ItemWrap != "" {
					cleanItem := itemStr
					if spec.ItemWrap == "`" {
						cleanItem = sanitizeInlineCodeVal(cleanItem)
					}
					itemStr = spec.ItemWrap + cleanItem + spec.ItemWrap
				} else if strings.Contains(spec.Join, "`") {
					itemStr = sanitizeInlineCodeVal(itemStr)
				}
				items = append(items, itemStr)
			}
		}
		if len(items) == 0 {
			return ""
		}
		if spec.Join != "" {
			return strings.Join(items, spec.Join)
		}
		if spec.DefaultArrayJoin != "" {
			return strings.Join(items, spec.DefaultArrayJoin)
		}
		return items[0]
	}

	return ScalarToString(raw)
}

func evalStage2Var(
	varName string,
	spec VarSpec,
	activeObj map[string]any,
	isRootObj bool,
	s1 *stage1Result,
	orderedKeysFor func(string) []string,
	varLookup func(string) string,
	isComposedParent func(string) bool,
	isPlainTextParent func(string) bool,
	origURL string,
	opts ExecuteOptions,
) (val string, composed bool, plainText bool) {
	plainText = spec.Format == "plain_text"
	composed = spec.MarkdownFormatted

	if spec.CollectLinks && isRootObj && s1 != nil && opts.HTMLToMarkdown != nil {
		// opts is a copy: wrap the converter so this var's HTML-to-Markdown call also reports its links.
		inner := opts.HTMLToMarkdown
		opts.HTMLToMarkdown = func(frag, base string) (string, []string) {
			md, links := inner(frag, base)
			if strings.TrimSpace(md) != "" {
				s1.varLinks = append(s1.varLinks, links...)
			}
			return md, links
		}
	}

	whenBlocked := false
	if len(spec.WhenVars) > 0 || len(spec.WhenAnyVars) > 0 {
		allPresent := true
		for _, w := range spec.WhenVars {
			if varLookup(w) == "" {
				allPresent = false
				break
			}
		}
		anyPresent := len(spec.WhenAnyVars) == 0
		for _, w := range spec.WhenAnyVars {
			if varLookup(w) != "" {
				anyPresent = true
				break
			}
		}
		if !allPresent || !anyPresent {
			whenBlocked = true
		}
	}

	if whenBlocked {
		if spec.FallbackVar != "" {
			val = varLookup(spec.FallbackVar)
			if isComposedParent != nil && isComposedParent(spec.FallbackVar) {
				composed = true
			}
			if isPlainTextParent != nil && isPlainTextParent(spec.FallbackVar) {
				plainText = true
			}
		}
	} else if spec.RegexSplit != nil {
		// P33: the split parts are the `each` element list (validation requires `each`).
		if spec.Each != nil {
			got, comp := evalEachValue(evalRegexSplit(*spec.RegexSplit, varLookup), spec, varLookup, origURL, opts)
			if comp && got != "" {
				composed = true
			}
			val = got
		}
	} else if spec.LenOf != "" {
		lv := GetByDotPath(activeObj, spec.LenOf)
		if lv == nil && spec.CaseInsensitive {
			lv = GetByDotPathFold(activeObj, spec.LenOf)
		}
		if len(spec.PathTypes) == 0 || jsonTypeListed(lv, spec.PathTypes) {
			val = lenOfValue(lv)
		}
	} else if spec.Literal != "" {
		val = spec.Literal
	} else if spec.Template != "" {
		if spec.SafeMarkdownTpl && (strings.Contains(spec.Template, "`") || strings.Contains(spec.Template, "](")) {
			val = expandSafeMarkdownTemplate(spec.Template, varLookup, isComposedParent)
			composed = true
		} else {
			val = expandPlainTemplate(spec.Template, varLookup)
			if strings.HasPrefix(spec.Template, "{") && strings.HasSuffix(spec.Template, "}") && strings.Count(spec.Template, "{") == 1 {
				innerK := spec.Template[1 : len(spec.Template)-1]
				if isComposedParent != nil && isComposedParent(innerK) {
					composed = true
				}
				if isPlainTextParent != nil && isPlainTextParent(innerK) {
					plainText = true
				}
			}
		}
	} else if len(spec.CoalesceVars) > 0 {
		for _, cv := range spec.CoalesceVars {
			if got := varLookup(cv); got != "" {
				val = got
				if isComposedParent != nil && isComposedParent(cv) {
					composed = true
				}
				if isRootObj && varName != "" && s1 != nil && s1.htmlCtx != nil && s1.htmlCtx.bodyLinksByVar[cv] != nil {
					s1.htmlCtx.bodyLinksByVar[varName] = s1.htmlCtx.bodyLinksByVar[cv] // the links of a body chosen from several
				}
				break
			}
		}
	} else if spec.Format == "bool_map" {
		truthy := false
		for _, p := range spec.Paths {
			raw := GetByDotPath(activeObj, p)
			if s, isS := raw.(string); isS && strings.HasSuffix(p, "exports") {
				if strings.Contains(s, "types") {
					truthy = true
					break
				}
			} else if IsTruthy(raw) {
				truthy = true
				break
			}
		}
		if truthy {
			val = spec.TrueValue
		} else {
			val = spec.FalseValue
		}
	} else if spec.Format == "pubchem_toc" && spec.TocHeading != "" {
		val = lookupPubchemTocField(activeObj, spec.TocHeading, 0)
	} else if spec.NestedSubValues != nil {
		nsv := spec.NestedSubValues
		if outer, isA := GetByDotPath(activeObj, nsv.ArrayPath).([]any); isA {
			excl := make(map[string]bool, len(nsv.ExcludeValues))
			for _, ev := range nsv.ExcludeValues {
				excl[ev] = true
			}
			seenV := make(map[string]bool)
			var collected []string
			maxLim := nsv.Limit
			if maxLim <= 0 {
				maxLim = 30
			}
			for i, w := range outer {
				if i >= 100 || len(collected) >= maxLim {
					break
				}
				wo, okW := w.(map[string]any)
				if !okW {
					continue
				}
				inner, isI := GetByDotPath(wo, nsv.SubArrayField).([]any)
				if !isI {
					continue
				}
				for j, d := range inner {
					if j >= 50 || len(collected) >= maxLim {
						break
					}
					do, okD := d.(map[string]any)
					if !okD {
						continue
					}
					sv := strings.TrimSpace(ScalarToString(GetByDotPath(do, nsv.ValueField)))
					if sv != "" && !excl[sv] && !seenV[sv] {
						seenV[sv] = true
						collected = append(collected, sv)
					}
				}
			}
			joinSep := nsv.Join
			if joinSep == "" {
				joinSep = ", "
			}
			val = strings.Join(collected, joinSep)
		}
	} else if spec.FindInArrayLang != nil {
		fl := spec.FindInArrayLang
		if arr, isA := GetByDotPath(activeObj, fl.ArrayPath).([]any); isA {
			var fallback string
			for i, el := range arr {
				if i >= MaxCollectionItems {
					break
				}
				eo, okE := el.(map[string]any)
				if !okE {
					continue
				}
				vv := ScalarToString(eo[fl.ValueField])
				if vv != "" && fallback == "" {
					fallback = vv
				}
				if ScalarToString(eo[fl.LangField]) == fl.LangValue && vv != "" {
					val = vv
					break
				}
			}
			if val == "" {
				val = fallback
			}
		}
	} else if spec.DynamicKeyPath != nil {
		keyVal := varLookup(spec.DynamicKeyPath.KeyVar)
		if keyVal != "" {
			if baseObj, okBase := GetByDotPath(activeObj, spec.DynamicKeyPath.Base).(map[string]any); okBase {
				entry := baseObj[keyVal]
				if entry != nil {
					if spec.DynamicKeyPath.SubPath != "" {
						if entryObj, okEntry := entry.(map[string]any); okEntry {
							entry = GetByDotPath(entryObj, spec.DynamicKeyPath.SubPath)
						} else {
							entry = nil
						}
					}
					val = formatExtractedValue(entry, spec, varLookup, origURL, opts)
				}
			}
		}
	} else {
		// 1. Standard JSON/Map paths (when Steps begins with non-scalar ops like parseJson/count/sum, pass raw value directly!)
		// selectValue renders one selected raw value: P4 `each` maps it per element, otherwise the
		// classic array/scalar projection in formatExtractedValue applies.
		selectValue := func(raw any, fs VarSpec) string {
			if spec.Each != nil {
				got, comp := evalEachValue(raw, spec, varLookup, origURL, opts)
				if comp && got != "" {
					composed = true
				}
				return got
			}
			return formatExtractedValue(raw, fs, varLookup, origURL, opts)
		}
		var rawSelected any
		hasRawSelected := false
		if len(spec.FirstMatchingObjectKey) > 0 {
			for _, candKey := range spec.FirstMatchingObjectKey {
				if m, isM := GetByDotPath(activeObj, candKey).(map[string]any); isM && len(m) > 0 {
					val = candKey
					break
				}
			}
		}
		// P15: with caseInsensitive, a second pass retries every path with case-insensitive keys.
		pathPasses := 1
		if spec.CaseInsensitive {
			pathPasses = 2
		}
		for pass := 0; pass < pathPasses && val == "" && !hasRawSelected && len(spec.Paths) > 0; pass++ {
			getPath := GetByDotPath
			if pass == 1 {
				getPath = GetByDotPathFold
			}
			for _, p := range spec.Paths {
				raw := getPath(activeObj, p)
				if raw != nil && PathHasFanOut(p) && !varKeepsFanOutList(spec) {
					raw = FirstNonEmptyPathValue(raw) // P5: a fan-out in `paths` yields its first non-empty value
				}
				if raw == nil {
					continue
				}
				if len(spec.PathTypes) > 0 && !jsonTypeListed(raw, spec.PathTypes) {
					continue
				}
				if varStepsTakeRawValue(spec) {
					if spec.Steps[0].Op == "treeText" && evalTreeText(raw, spec.Steps[0], origURL, opts) == "" {
						continue
					}
					rawSelected = raw
					hasRawSelected = true
					break
				}
				if spec.FirstNonMatchingKey != "" && orderedKeysFor != nil {
					keys := orderedKeysFor(p)
					for _, k := range keys {
						if !strings.Contains(k, spec.FirstNonMatchingKey) {
							val = k
							break
						}
					}
					if val == "" && len(keys) > 0 {
						val = keys[0]
					}
					if val != "" {
						break
					}
					continue
				}
				formatted := selectValue(raw, spec)
				if (spec.Trim || spec.Format == "trim") && strings.TrimSpace(formatted) == "" {
					continue
				}
				if spec.ExcludeEquals != "" && formatted == spec.ExcludeEquals {
					continue
				}
				if spec.EqualsVar != "" {
					wantEq := varLookup(spec.EqualsVar)
					if wantEq == "" || formatted != wantEq {
						continue
					}
				}
				if formatted != "" {
					val = formatted
					break
				}
			}
		}
		if val == "" && !hasRawSelected && len(spec.QueryParams) > 0 && origURL != "" {
			if u, err := url.Parse(strings.TrimSpace(origURL)); err == nil {
				q := u.Query()
				for _, qk := range spec.QueryParams {
					if qv := strings.TrimSpace(q.Get(qk)); qv != "" {
						val = qv
						break
					}
				}
			}
		}
		if val == "" && !hasRawSelected && spec.URLPathSegment != nil && origURL != "" {
			if u, err := url.Parse(strings.TrimSpace(origURL)); err == nil {
				trimmedPath := strings.Trim(u.Path, "/")
				if trimmedPath != "" {
					parts := strings.Split(trimmedPath, "/")
					segIdx := *spec.URLPathSegment
					if segIdx < 0 {
						segIdx = len(parts) + segIdx
					}
					if segIdx >= 0 && segIdx < len(parts) {
						val = strings.TrimSpace(parts[segIdx])
					}
				}
			}
		}

		// 2. HTML DOM / Meta / JSON-LD / Embedded selectors when `s1.htmlCtx != nil`
		if val == "" && !hasRawSelected && s1 != nil && s1.htmlCtx != nil {
			hctx := s1.htmlCtx
			domSpec := spec
			domSpec.DomObjectScalar = true
			if domSpec.DefaultArrayJoin == "" {
				domSpec.DefaultArrayJoin = ", "
			}

			if val == "" && hctx.embeddedObj != nil && len(spec.EmbeddedPaths) > 0 {
				for _, ep := range spec.EmbeddedPaths {
					got := strings.TrimSpace(selectValue(GetByDotPath(hctx.embeddedObj, ep), domSpec))
					if got != "" {
						val = got
						break
					}
				}
			}
			if val == "" && hctx.ldObj != nil && len(spec.JSONLdPaths) > 0 && len(spec.CSSHTMLToMd) == 0 {
				for _, lp := range spec.JSONLdPaths {
					got := strings.TrimSpace(selectValue(GetByDotPath(hctx.ldObj, lp), domSpec))
					if got != "" {
						val = got
						break
					}
				}
			}
			if val == "" && spec.AllMetaKey != "" {
				all := extractAllMetaContentsLinear(hctx.rawHTML, spec.AllMetaKey)
				lim := spec.Limit
				if lim <= 0 {
					lim = 20
				}
				if len(all) > lim {
					all = all[:lim]
				}
				if len(all) > 0 {
					sep := spec.Join
					if sep == "" {
						sep = ", "
					}
					val = strings.Join(all, sep)
				}
			}
			if val == "" && len(spec.MetaKeys) > 0 {
				for _, mk := range spec.MetaKeys {
					got := hctx.metaContent(mk)
					if got != "" && spec.StripRegexSuffix != "" {
						if re := getCachedLinearRegex(spec.StripRegexSuffix); re != nil {
							if loc := re.FindStringIndex(got); loc != nil {
								got = strings.TrimSpace(got[:loc[0]])
							}
						}
					}
					if got != "" {
						val = got
						break
					}
				}
			}
			if val == "" && len(spec.CSSText) > 0 {
				doc := hctx.getDoc()
				for _, sel := range spec.CSSText {
					var got string
					if sel == ":scope" {
						got = doc.text()
					} else {
						got = doc.text(sel)
					}
					if got != "" {
						val = got
						break
					}
				}
			}
			if val == "" && spec.CSSAttr != nil {
				doc := hctx.getDoc()
				val = strings.TrimSpace(doc.attrOf(spec.CSSAttr.Selector, spec.CSSAttr.Attr))
			}
			if val == "" && spec.CSSAllText != nil {
				doc := hctx.getDoc()
				ca := spec.CSSAllText
				selLim := ca.Limit
				if selLim <= 0 {
					selLim = 50
				}
				nodes := doc.selectNodes(ca.Selector, selLim)
				dedupe := ca.Dedupe == nil || *ca.Dedupe
				seenTxt := make(map[string]bool)
				var list []string
				for _, nd := range nodes {
					txt := nd.text()
					if txt == "" {
						continue
					}
					if dedupe {
						if seenTxt[txt] {
							continue
						}
						seenTxt[txt] = true
					}
					list = append(list, txt)
				}
				if spec.Limit > 0 && len(list) > spec.Limit {
					list = list[:spec.Limit]
				}
				if len(list) > 0 {
					sep := ca.Join
					if sep == "" {
						sep = ", "
					}
					val = strings.Join(list, sep)
				}
			}
			cssHTMLToMd := spec.CSSHTMLToMd
			if val == "" && spec.MainContentMd {
				if opts.ExtractMainMarkdownNoImages == nil {
					cssHTMLToMd = []string{"main", "article", "body"}
				} else if md, lnks := opts.ExtractMainMarkdownNoImages(hctx.rawHTML, hctx.baseURL); strings.TrimSpace(md) != "" {
					val = strings.TrimSpace(md)
					composed = true
					if isRootObj && varName != "" {
						hctx.bodyLinksByVar[varName] = lnks
					}
				}
			}
			if val == "" && len(cssHTMLToMd) > 0 {
				doc := hctx.getDoc()
				conv := hctx.htmlToMD
				if spec.CSSHTMLToMdNoImages && opts.HTMLToMarkdownNoImages != nil {
					conv = opts.HTMLToMarkdownNoImages // P29: images dropped, full scraped-Markdown sanitizer
				}
				for _, sel := range cssHTMLToMd {
					inner := doc.innerHTMLExcluding(sel, spec.CSSHTMLToMdExclude)
					if strings.TrimSpace(inner) != "" {
						if conv != nil {
							md, lnks := conv(inner, hctx.baseURL)
							mdTrim := strings.TrimSpace(md)
							if mdTrim != "" {
								val = mdTrim
								composed = true
								if isRootObj && varName != "" {
									hctx.bodyLinksByVar[varName] = lnks
								}
								break
							}
						} else if plain := stripTagsInlineLinear(inner); plain != "" {
							val = plain
							break
						}
					}
				}
				if val == "" && hctx.ldObj != nil && len(spec.JSONLdPaths) > 0 {
					for _, lp := range spec.JSONLdPaths {
						if rawFrag, isS := GetByDotPath(hctx.ldObj, lp).(string); isS && strings.TrimSpace(rawFrag) != "" {
							if hctx.htmlToMD != nil {
								md, lnks := hctx.htmlToMD(rawFrag, hctx.baseURL)
								mdTrim := strings.TrimSpace(md)
								if mdTrim != "" {
									val = mdTrim
									composed = true
									if isRootObj && varName != "" {
										hctx.bodyLinksByVar[varName] = lnks
									}
									break
								}
							} else if plain := stripTagsInlineLinear(rawFrag); plain != "" {
								val = plain
								break
							}
						}
					}
				}
			} else if val == "" && hctx.ldObj != nil && len(spec.JSONLdPaths) > 0 {
				for _, lp := range spec.JSONLdPaths {
					got := strings.TrimSpace(selectValue(GetByDotPath(hctx.ldObj, lp), domSpec))
					if got != "" {
						val = got
						break
					}
				}
			}
			if val == "" && spec.RegexExtract != nil {
				rx := spec.RegexExtract
				if getCachedLinearRegex(rx.Pattern) != nil {
					var corpus string
					if rx.Source == "doc_text_and_img_alts" {
						doc := hctx.getDoc()
						imgs := doc.selectNodes("img[alt]", 80)
						alts := make([]string, 0, len(imgs))
						for _, im := range imgs {
							alts = append(alts, im.attrOrEmpty("alt"))
						}
						corpus = doc.text() + " " + strings.Join(alts, " ")
					} else if rx.Source == "probe" {
						// P29: the raw body's first 64 KiB (scripts and attributes included), as the guards see it.
						corpus = hctx.rawHTML
						if len(corpus) > 65536 {
							corpus = corpus[:65536]
						}
					} else if rx.Source == "raw" {
						// P29: the whole raw body (bounded by MaxHTMLBytes); RE2 keeps the scan linear.
						corpus = hctx.rawHTML
						if len(corpus) > MaxHTMLBytes {
							corpus = corpus[:MaxHTMLBytes]
						}
					} else {
						ch := hctx.getCleanHTML()
						if len(ch) > 200_000 {
							ch = ch[:200_000]
						}
						corpus = ch
					}
					if grp, okGrp := evalCachedLinearRegexSubmatch(rx.Pattern, corpus, rx.Group); okGrp {
						switch rx.Transform {
						case "upper":
							val = strings.ToUpper(grp)
						case "lower":
							val = strings.ToLower(grp)
						default:
							val = grp
						}
					}
				}
			}
		}

		if len(spec.Steps) > 0 {
			var stepIn any = val
			if hasRawSelected {
				stepIn = rawSelected
			} else if val == "" && len(spec.Paths) == 0 && spec.CSSText == nil && spec.CSSAttr == nil && spec.MetaKeys == nil {
				stepIn = activeObj
			}
			stepOut := runStepPipeline(stepIn, spec.Steps, activeObj, varLookup, origURL, opts)
			val = ScalarToString(stepOut)
			for _, st := range spec.Steps {
				if st.Op == "htmlToMd" || (st.Op == "treeText" && st.Mode == "editorjs") || (st.Op == "plainField" && st.Mode != "") {
					composed = true
				}
			}
		}
	}

	if val == "" {
		if spec.FallbackVar != "" && spec.Template == "" {
			val = varLookup(spec.FallbackVar)
			if isComposedParent != nil && isComposedParent(spec.FallbackVar) {
				composed = true
			}
		}
		if val == "" && spec.FallbackTemplate != "" {
			val = expandPlainTemplate(spec.FallbackTemplate, varLookup)
		}
		if val == "" && spec.Default != "" {
			val = spec.Default
		}
	}

	if spec.StripPrefix != "" {
		if spec.StripIgnoreCase {
			if len(val) >= len(spec.StripPrefix) && strings.EqualFold(val[:len(spec.StripPrefix)], spec.StripPrefix) {
				val = strings.TrimSpace(val[len(spec.StripPrefix):])
			}
		} else if strings.HasPrefix(val, spec.StripPrefix) {
			val = val[len(spec.StripPrefix):]
		}
	}
	if spec.StripSuffix != "" {
		if spec.StripIgnoreCase {
			if len(val) >= len(spec.StripSuffix) && strings.EqualFold(val[len(val)-len(spec.StripSuffix):], spec.StripSuffix) {
				val = strings.TrimSpace(val[:len(val)-len(spec.StripSuffix)])
			}
		} else if strings.HasSuffix(val, spec.StripSuffix) {
			val = val[:len(val)-len(spec.StripSuffix)]
		}
	}
	if spec.HasReplace && val != "" {
		val = ReplaceLiteralBounded(val, spec.ReplaceFrom, spec.ReplaceTo)
	}
	if spec.StripFrontmatter && val != "" {
		val = stripLeadingYAMLFrontmatter(val)
	}

	switch spec.Format {
	case "trim":
		val = strings.TrimSpace(val)
	case "strip_tags":
		val = stripTagsInlineLinear(val)
	case "strip_leading_h1":
		val = stripLeadingMarkdownH1(val)
	case "demote_h1":
		val = demoteLeadingMarkdownH1(val)
	case "jats_abstract":
		cleaned := stripTagsInlineLinear(val)
		if len(cleaned) >= 9 && strings.EqualFold(cleaned[:8], "abstract") && (cleaned[8] == ' ' || cleaned[8] == '\t') {
			cleaned = strings.TrimSpace(cleaned[9:])
		}
		val = cleaned
	case "free_or_currency":
		if val != "" {
			cur := "USD"
			if spec.CurrencyVar != "" {
				if cv := varLookup(spec.CurrencyVar); cv != "" {
					cur = cv
				}
			}
			if f, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil && f == 0 {
				val = "Free"
			} else {
				val = cur + " " + val
			}
		}
	case "html_to_md", "se_markdown":
		composed = true
	}

	// If Steps were supplied ON TOP of a template/literal/fallback branch, run them here when not already run above.
	if len(spec.Steps) > 0 && (!whenBlocked || val != "") && (spec.LenOf != "" || spec.Literal != "" || spec.Template != "" || len(spec.CoalesceVars) > 0 || spec.RegexSplit != nil || whenBlocked) {
		val = ScalarToString(runStepPipeline(val, spec.Steps, activeObj, varLookup, origURL, opts))
		for _, st := range spec.Steps {
			if st.Op == "htmlToMd" || (st.Op == "treeText" && st.Mode == "editorjs") || (st.Op == "plainField" && st.Mode != "") {
				composed = true
			}
		}
	}

	if spec.Trim {
		val = strings.TrimSpace(val)
	}
	if spec.Upper {
		val = strings.ToUpper(val)
	}
	if spec.Lower {
		val = strings.ToLower(val)
	}
	val = stripInvisibleSmugglingChars(val)
	if spec.MinLen > 0 && len(val) < spec.MinLen {
		return "", false, false
	}
	if spec.RequireHTTPS && !strings.HasPrefix(val, "https://") {
		val = ""
	}
	if spec.RequireHTTPPrefix && !strings.HasPrefix(val, "http://") && !strings.HasPrefix(val, "https://") {
		val = ""
	}
	if spec.SliceMax > 0 && val != "" {
		val = sliceUTF16UnitsMax(val, spec.SliceMax)
	}
	val = capScalarOutput(val)
	if val != "" && (spec.ItemWrap == "`" || strings.Contains(spec.Join, "`")) {
		composed = true
	}
	return val, composed, plainText
}
