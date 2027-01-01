package artifactpage

import (
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

func TestReadID(t *testing.T) {
	sha := strings.Repeat("ab", 32)
	for id, want := range map[string]Kind{sha: Body, " " + strings.ToUpper(sha) + " ": Body, "md:" + sha: Markdown, "set:" + sha: Set} {
		if kind, got, ok := ReadID(id); kind != want || got != sha || !ok {
			t.Errorf("ReadID(%q) = %v %q %v", id, kind, got, ok)
		}
	}
	for _, id := range []string{"", "not-a-sha", "md:", "set:" + sha[1:], "raw:" + sha, "../" + sha} {
		if _, _, ok := ReadID(id); ok {
			t.Errorf("ReadID(%q) must be refused", id)
		}
	}
}

func TestLimit(t *testing.T) {
	for asked, want := range map[int]int{0: 65_536, -5: 1, 10: 10, 1 << 30: 1 << 20} {
		if got := Limit(asked); got != want {
			t.Errorf("Limit(%d) = %d, want %d", asked, got, want)
		}
	}
}

// Pages of any size join to the whole text, in bytes as in UTF-16 units.
func TestPagesJoin(t *testing.T) {
	const text = "a\u00e9\U0001F600b\u20ac\U0001F600\U0001F600z"
	units := utf16.Encode([]rune(text))
	for limit := 1; limit <= len(text)+1; limit++ {
		var bytes, u16 strings.Builder
		for p, next := (Page{}), new(0); next != nil; next = p.Next {
			p = Cut(len(text), *next, limit, func(i int) bool { return !utf8.RuneStart(text[i]) })
			if p.Start != *next || p.End <= p.Start || !utf8.ValidString(text[p.Start:p.End]) {
				t.Fatalf("limit %d: page %+v", limit, p)
			}
			bytes.WriteString(text[p.Start:p.End])
		}
		for p, next := (Page{}), new(0); next != nil; next = p.Next {
			p = Cut(len(units), *next, limit, func(i int) bool { return units[i] >= 0xdc00 && units[i] < 0xe000 })
			if p.Start != *next || p.End <= p.Start {
				t.Fatalf("limit %d: page %+v", limit, p)
			}
			u16.WriteString(string(utf16.Decode(units[p.Start:p.End])))
		}
		if bytes.String() != text || u16.String() != text {
			t.Fatalf("limit %d: %q, %q", limit, bytes.String(), u16.String())
		}
	}
}

func TestCutOutsideTheText(t *testing.T) {
	never := func(int) bool { return false }
	if p := Cut(10, 99, 5, never); p.Start != 10 || p.End != 10 || p.Next != nil {
		t.Errorf("%+v", p)
	}
	if p := Cut(10, -3, 5, never); p.Start != 0 || p.End != 5 || *p.Next != 5 {
		t.Errorf("%+v", p)
	}
	if p := Cut(0, 0, 5, never); p.Start != 0 || p.End != 0 || p.Next != nil {
		t.Errorf("%+v", p)
	}
	// An offset inside a character gives the whole character.
	if p := Cut(4, 2, 1, func(i int) bool { return i%4 != 0 }); p.Start != 0 || p.End != 4 {
		t.Errorf("%+v", p)
	}
}

func TestOpenHTTPAndDownloadHeaders(t *testing.T) {
	sha := strings.Repeat("a", 64)
	if noBucket := OpenHTTP(HTTPRequest{BlobSHA256: sha, HasBucket: false, UserID: "gh_9"}); noBucket.OK || noBucket.Status != 503 || !noBucket.IsPrivate || noBucket.Body["visibility"] != "private" {
		t.Fatalf("noBucket=%+v", noBucket)
	}
	if badID := OpenHTTP(HTTPRequest{BlobSHA256: "MD:" + sha, HasBucket: true}); badID.OK || badID.Status != 400 || badID.Body["error"] != "invalid_blob_sha256" {
		t.Fatalf("badID=%+v", badID)
	}
	plan := OpenHTTP(HTTPRequest{
		BlobSHA256: "md:" + sha,
		Query:      map[string]string{"content": "markdown", "format": "json", "retention": "stored", "offset": "10", "limit": "50"},
		Accept:     "text/plain",
		UserID:     "owner",
		HasBucket:  true,
	})
	if !plan.OK || plan.Format != "markdown" || plan.Retention != "stored" || !plan.WantsJSON || plan.Offset == nil || *plan.Offset != 10 || plan.Limit == nil || *plan.Limit != 50 {
		t.Fatalf("plan=%+v", plan)
	}
	rawPlan := OpenHTTP(HTTPRequest{
		BlobSHA256: "md:" + sha,
		Query:      map[string]string{"format": "raw"},
		Accept:     "application/json",
		UserID:     "owner",
		HasBucket:  true,
	})
	if !rawPlan.OK || rawPlan.Format != "raw" || !rawPlan.WantsJSON {
		t.Fatalf("rawPlan=%+v", rawPlan)
	}
	contentRawPlan := OpenHTTP(HTTPRequest{
		BlobSHA256: "md:" + sha,
		Query:      map[string]string{"content": "raw", "format": "json"},
		UserID:     "owner",
		HasBucket:  true,
	})
	if !contentRawPlan.OK || contentRawPlan.Format != "raw" || !contentRawPlan.WantsJSON {
		t.Fatalf("contentRawPlan=%+v", contentRawPlan)
	}
	next := 60
	hdrs := DownloadHeaders(DownloadHeadersInput{
		BlobSHA256: "md:" + sha, CacheControl: "private, no-store", TotalBytes: 120, TotalChars: 100, HasMore: true, SourceTruncated: true, NextOffset: &next,
	})
	if hdrs["content-security-policy"] != "sandbox" || hdrs["x-artifact-next-offset"] != "60" || hdrs["x-artifact-source-truncated"] != "true" || !strings.Contains(hdrs["content-disposition"], `filename="md-`+sha[:13]+`.txt"`) {
		t.Fatalf("hdrs=%+v", hdrs)
	}
}

func TestReadContentChoice(t *testing.T) {
	for _, tc := range []struct {
		content, format string
		form            string
		json            bool
	}{
		{"", "", "", false},
		{"", "text", "", false},
		{"", "json", "", true},
		{"", "raw", "raw", false},
		{"", "markdown", "markdown", false},
		{"raw", "json", "raw", true},
		{"markdown", "json", "markdown", true},
		{"raw", "markdown", "raw", false},
		{"markdown", "raw", "markdown", false},
		{" raw ", " json ", "raw", true},
	} {
		got, refusal := ReadContentChoice(tc.content, tc.format)
		if refusal != nil || got.Form != tc.form || got.JSON != tc.json {
			t.Errorf("content=%q format=%q: %+v refusal=%v, want form %q json %v", tc.content, tc.format, got, refusal, tc.form, tc.json)
		}
	}
	for _, tc := range []struct{ content, format, code string }{
		{"json", "", "invalid_content"},
		{"RAW", "", "invalid_content"},
		{"text", "markdown", "invalid_content"},
		{"", "RAW", "invalid_format"},
		{"", "html", "invalid_format"},
		{"raw", "yaml", "invalid_format"},
	} {
		if _, refusal := ReadContentChoice(tc.content, tc.format); refusal == nil || refusal.Code != tc.code || refusal.Status != 400 {
			t.Errorf("content=%q format=%q: refusal=%+v, want 400 %s", tc.content, tc.format, refusal, tc.code)
		}
	}
}

func TestOpenHTTPRefusesUnknownContentAndFormat(t *testing.T) {
	sha := strings.Repeat("a", 64)
	for query, code := range map[string]map[string]string{
		"invalid_content": {"content": "RAW", "format": "json"},
		"invalid_format":  {"format": "yaml"},
	} {
		plan := OpenHTTP(HTTPRequest{BlobSHA256: sha, Query: code, UserID: "gh_9", HasBucket: true})
		if plan.OK || plan.Status != 400 || plan.Body["error"] != query || plan.Body["message"] == "" || plan.Body["visibility"] != "private" {
			t.Errorf("query %v: plan=%+v, want a private 400 %s with a message", code, plan, query)
		}
	}
	if plan := OpenHTTP(HTTPRequest{BlobSHA256: sha, Query: map[string]string{"format": "text"}, HasBucket: true}); !plan.OK || plan.Format != "" || plan.WantsJSON {
		t.Errorf("format=text plan=%+v, want the stored form as text", plan)
	}
}

func TestStoredForm(t *testing.T) {
	for in, want := range map[string]string{"raw": "raw", " Markdown ": "markdown", "json": "", "image": "", "": ""} {
		if got := StoredForm(in); got != want {
			t.Errorf("StoredForm(%q) = %q, want %q", in, got, want)
		}
	}
}
