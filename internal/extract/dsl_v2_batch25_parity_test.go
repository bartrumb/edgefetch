package extract

import (
	"fmt"
	"math/rand"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// Frozen copy of ExtractSlugTitleFromURL (wave2a_extractors.go) to prove byte parity with dsl.EvalURLSlugTitle.
func frozenExtractSlugTitleFromURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := len(parts) - 1; i >= 0; i-- {
		seg := strings.TrimSpace(parts[i])
		if seg == "" {
			continue
		}
		if decoded, dErr := url.PathUnescape(seg); dErr == nil {
			seg = decoded
		}
		low := strings.ToLower(seg)
		for _, ext := range []string{".html", ".htm", ".json", ".xml"} {
			if strings.HasSuffix(low, ext) {
				seg = seg[:len(seg)-len(ext)]
				low = strings.ToLower(seg)
				break
			}
		}
		if seg == "" || low == "all" || low == "query" || low == "search" || low == "summary" || low == "reviews" || low == "locations" || low == "stores" || low == "entities" || low == "api" || low == "v1" || low == "v2" || low == "v3" || low == "pub" || low == "products" || low == "catalog" || low == "indexes" || low == "ccstore" || low == "occ" || low == "wcs" || low == "resources" {
			continue
		}
		if len(seg) >= 3 && strings.ContainsAny(seg, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			clean := strings.ReplaceAll(strings.ReplaceAll(seg, "-", " "), "_", " ")
			if s := SanitizeSchemaPlainField(clean, 160); s != "" {
				return s
			}
		}
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if h != "" {
		return h
	}
	return ""
}

var frozenASPNetRx = regexp.MustCompile(`^/Date\((-?\d+)([+-]\d{4})?\)/$`)

// Frozen copy of wave3CommNormalizeDate (wave3_community.go) to prove byte parity with formatDate communityPassThrough.
func frozenWave3CommNormalizeDate(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "/Date(") {
		m := frozenASPNetRx.FindStringSubmatch(s)
		if len(m) < 2 {
			return ""
		}
		ms, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			return ""
		}
		loc := time.UTC
		if len(m) >= 3 && m[2] != "" {
			if len(m[2]) != 5 {
				return ""
			}
			sign := 1
			if m[2][0] == '-' {
				sign = -1
			}
			hh, errH := strconv.Atoi(m[2][1:3])
			mm, errM := strconv.Atoi(m[2][3:5])
			if errH != nil || errM != nil || hh > 14 || mm > 59 {
				return ""
			}
			loc = time.FixedZone("TZ", sign*(hh*3600+mm*60))
		}
		t := time.UnixMilli(ms).In(loc)
		if t.Year() < 1970 || t.Year() > 2035 {
			return ""
		}
		if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
			return t.Format("2006-01-02")
		}
		return t.Format(time.RFC3339)
	}
	if ymd, ok := waveCommonMatchISODatePrefix(s, false); ok {
		return ymd
	}
	if mm, dd, yyyy, hhmm, ok := waveCommonParseUSSlashDate(s, true); ok {
		mo, errMo := strconv.Atoi(mm)
		dy, errDy := strconv.Atoi(dd)
		yr, errYr := strconv.Atoi(yyyy)
		if errMo == nil && errDy == nil && errYr == nil && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			iso := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if hhmm != "" {
				return iso + " " + hhmm
			}
			return iso
		}
	}
	return ""
}

func TestBatch25URLSlugTitleMatchesLegacy(t *testing.T) {
	hooks := &dsl.SanitizerHooks{SanitizePlainField: dslPlainFieldHookGo}
	st := dsl.StepSpec{Op: "urlSlugTitle"}
	rng := rand.New(rand.NewSource(2501))
	segPool := []string{
		"api", "v1", "v2", "v3", "search", "all", "query", "summary", "reviews",
		"locations", "stores", "entities", "pub", "products", "catalog", "indexes",
		"ccstore", "occ", "wcs", "resources",
		"2560737", "99", "ab", "td-p", "ba-p",
		"PKCE-Best-Practices", "Regional_Transit-Plan", "OAuth%20Token-Guide.html",
		"dataset-report.JSON", "feed_items.xml", "page.HTM",
	}
	hosts := []string{"community.qlik.com", "Example.ORG.", "lancasteronline.com", "api.data.gov"}

	for i := 0; i < 10_000; i++ {
		h := hosts[rng.Intn(len(hosts))]
		nSegs := rng.Intn(6)
		segs := make([]string, nSegs)
		for j := 0; j < nSegs; j++ {
			segs[j] = segPool[rng.Intn(len(segPool))]
		}
		u := "https://" + h + "/" + strings.Join(segs, "/")
		if rng.Intn(3) == 0 {
			u += "?f=json&page=1"
		}
		want := frozenExtractSlugTitleFromURL(u)
		got := dsl.EvalURLSlugTitle(u, st, hooks)
		if got != want {
			t.Fatalf("iter %d URL %q: got %q, want %q", i, u, got, want)
		}
	}
}

func TestBatch25CommunityDateMatchesLegacy(t *testing.T) {
	spec := &dsl.DateFormatSpec{Output: dsl.DateOutputCommunityPassThrough}
	rng := rand.New(rand.NewSource(2502))
	tzPool := []string{"", "+0000", "-0400", "+0530", "+1400", "+1500", "-0499", "+9999"}

	for i := 0; i < 20_000; i++ {
		var raw string
		switch rng.Intn(5) {
		case 0:
			ms := rng.Int63n(3_000_000_000_000) - 200_000_000_000
			if rng.Intn(4) == 0 {
				ms = (ms / 86_400_000) * 86_400_000
			}
			raw = fmt.Sprintf("/Date(%d%s)/", ms, tzPool[rng.Intn(len(tzPool))])
		case 1:
			yr := 1965 + rng.Intn(80)
			mo := rng.Intn(15)
			dy := rng.Intn(35)
			switch rng.Intn(3) {
			case 0:
				raw = fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			case 1:
				raw = fmt.Sprintf("%04d-%02d-%02dT%02d:%02d:%02dZ", yr, mo, dy, rng.Intn(25), rng.Intn(62), rng.Intn(62))
			default:
				raw = fmt.Sprintf("%04d-%02d-%02d %02d:%02d extra", yr, mo, dy, rng.Intn(25), rng.Intn(62))
			}
		case 2:
			yr := 1990 + rng.Intn(50)
			mo := rng.Intn(15)
			dy := rng.Intn(35)
			if rng.Intn(2) == 0 {
				raw = fmt.Sprintf("%d/%d/%04d", mo, dy, yr)
			} else {
				raw = fmt.Sprintf("%d/%d/%04d %d:%02d", mo, dy, yr, rng.Intn(25), rng.Intn(62))
			}
		case 3:
			raw = "  " + fmt.Sprintf("/Date(%d)/", rng.Int63n(2_000_000_000_000)) + " "
		default:
			raw = "invalid-" + strconv.Itoa(rng.Intn(1000))
		}
		clean := SanitizeSchemaPlainField(raw, 64)
		want := frozenWave3CommNormalizeDate(clean)
		got := dsl.FormatDateValue(clean, spec)
		if got != want {
			t.Fatalf("iter %d input %q (clean %q): got %q, want %q", i, raw, clean, got, want)
		}
	}
}

func FuzzBatch25CommunityDateParity(f *testing.F) {
	for _, s := range []string{
		"/Date(1751328000000-0400)/",
		"/Date(1751328000000)/",
		"/Date(-86400000)/",
		"/Date(2524608000000)/",
		"2026-11-29T00:01:36.133Z",
		"11/28/2026 14:30",
		"5/4/2026",
		"",
	} {
		f.Add(s)
	}
	spec := &dsl.DateFormatSpec{Output: dsl.DateOutputCommunityPassThrough}
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 512 {
			return
		}
		clean := SanitizeSchemaPlainField(raw, 64)
		want := frozenWave3CommNormalizeDate(clean)
		got := dsl.FormatDateValue(clean, spec)
		if got != want {
			t.Fatalf("raw=%q clean=%q: got %q, want %q", raw, clean, got, want)
		}
	})
}
