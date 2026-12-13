package crawl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

type fakeSetStore struct {
	err  error
	got  string
	uses int
}

func (f *fakeSetStore) StoreSet(_ context.Context, _, contentType string, body io.Reader) (*artifactset.Summary, string, error) {
	f.uses++
	b, _ := io.ReadAll(body)
	if f.got = string(b); f.err != nil {
		return nil, "", f.err
	}
	return &artifactset.Summary{ID: "set:test", ContentType: contentType, Bytes: len(b)}, f.got[:10], nil
}

func ndjson(n int) string {
	var sb strings.Builder
	for i := range n {
		fmt.Fprintf(&sb, "{\"id\":%d,\"name\":\"Row %d\"}\n", i, i)
	}
	return sb.String()
}

func TestStoreLargeKeepsTextOverByteCap(t *testing.T) {
	big := ndjson(8000)
	const pageURL = "https://data.example.com/export"
	for name, tc := range map[string]struct {
		status      int
		contentType string
		header      [2]string
		body        string
		url         string
		kind        classify.Kind
		off         bool
		storeErr    error
		want        classify.Outcome
		stored      bool
	}{
		"ndjson":                 {contentType: "application/x-ndjson", body: big, stored: true},
		"json with charset":      {contentType: "application/json; charset=utf-8", body: big, stored: true},
		"vendor xml":             {contentType: "application/atom+xml", body: big, stored: true},
		"csv scrape":             {contentType: "text/csv", body: big, kind: classify.KindScrape, stored: true},
		"untyped by name":        {contentType: "application/octet-stream", body: big, url: pageURL + ".jsonl", stored: true},
		"untyped without a name": {contentType: "application/octet-stream", body: big, want: classify.OutcomeTooLarge},
		"not asked for":          {contentType: "text/csv", body: big, off: true, want: classify.OutcomeTooLarge},
		"store fails":            {contentType: "text/csv", body: big, storeErr: errors.New("hub said no"), want: classify.OutcomeTooLarge},
		"small body":             {contentType: "application/json", body: "{}", kind: classify.KindJSON},
		"html":                   {contentType: "text/html", body: big, want: classify.OutcomeTooLarge},
		"html called text":       {contentType: "text/plain", body: "\n<!DOCTYPE html><title>x</title>" + big, want: classify.OutcomeTooLarge},
		"binary":                 {contentType: "text/plain", body: "PK\x00\x01" + big, want: classify.OutcomeTooLarge},
		"image":                  {contentType: "image/png", body: big, want: classify.OutcomeTooLarge},
		"raw bytes asked for":    {contentType: "text/csv", body: big, kind: classify.KindBinary, want: classify.OutcomeTooLarge},
		"error page":             {status: 500, contentType: "text/plain", body: big, want: classify.OutcomeError},
		"forbidden":              {status: 403, contentType: "text/plain", body: big, want: classify.OutcomeError},
		"mitigated by the CDN":   {contentType: "application/json", header: [2]string{"Cf-Mitigated", "challenge"}, body: big, want: classify.OutcomeChallenge},
		"partial content":        {status: 206, contentType: "text/csv", body: big, want: classify.OutcomeTooLarge},
		"a block page as 200":    {contentType: "text/plain", header: [2]string{"X-Px-Blocked", "1"}, body: big, want: classify.OutcomeTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			c := feedCrawlerWith(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				if tc.header[0] != "" {
					w.Header().Set(tc.header[0], tc.header[1])
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, _ = io.WriteString(w, tc.body)
			})
			store := &fakeSetStore{err: tc.storeErr}
			if tc.url == "" {
				tc.url = pageURL
			}
			res := c.Run(WithSetStore(context.Background(), store), []Request{{ID: "f", URL: tc.url, Kind: tc.kind, StoreLarge: !tc.off}},
				Options{PauseMs: 1, MaxBytes: 64 << 10, IncludeBody: true})[0]
			if tc.want == "" {
				tc.want = classify.OutcomeOK
			}
			if res.Outcome != tc.want || (res.ArtifactSet != nil) != tc.stored {
				t.Fatalf("outcome=%s problem=%q set=%+v", res.Outcome, res.Problem, res.ArtifactSet)
			}
			if tc.stored && (store.got != tc.body || !res.Truncated || res.Body != tc.body[:10] || res.Bytes != len(tc.body)) {
				t.Fatalf("stored %d of %d bytes, result %+v", len(store.got), len(tc.body), res)
			}
			if !tc.stored && tc.storeErr == nil && store.uses != 0 {
				t.Fatal("the body was stored")
			}
			if left, _ := filepath.Glob(filepath.Join(os.Getenv("TMPDIR"), "edgefetch-feed-*")); len(left) != 0 {
				t.Fatalf("temp files left behind: %v", left)
			}
		})
	}
}

// A feed an adapter finishes keeps its document whether or not the raw feed could be stored.
func TestStoreLargeBesideSiteDoc(t *testing.T) {
	feed := ashbyFeed(400)
	for _, storeErr := range []error{nil, errors.New("quota")} {
		store := &fakeSetStore{err: storeErr}
		res := feedCrawler(t, http.StatusOK, feed).Run(WithSetStore(context.Background(), store), []Request{{
			ID: "f", URL: ashbyFeedURL, Kind: classify.KindJSON, StoreLarge: true, SiteDoc: &SiteDocSpec{PageURL: "https://jobs.ashbyhq.com/acme", Source: "ats"},
		}}, Options{PauseMs: 1, MaxBytes: 64 << 10, IncludeBody: true})[0]
		if res.Outcome != classify.OutcomeOK || len(res.SiteDoc) == 0 || res.Truncated || (res.ArtifactSet != nil) != (storeErr == nil) || store.got != feed {
			t.Fatalf("err=%v outcome=%s doc=%d set=%+v", storeErr, res.Outcome, len(res.SiteDoc), res.ArtifactSet)
		}
	}
}
