package hub

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// TestResolvePreFetchTwinRangeGzip: the IMDb dataset twin asks for a byte range, so the origin answers 206 with the
// first part of a .tsv.gz file. The Go hub must send the manifest's Range header, accept the 206, and gunzip the
// prefix to whole rows, as the Worker hub does.
func TestResolvePreFetchTwinRangeGzip(t *testing.T) {
	var tsv strings.Builder
	tsv.WriteString("tconst\taverageRating\tnumVotes\n")
	for i := 0; i < 4000; i++ {
		tsv.WriteString("tt" + strings.Repeat("0", 7-len(strconv.Itoa(i))) + strconv.Itoa(i) + "\t7.1\t" + strconv.Itoa(100+i) + "\n")
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte(tsv.String()))
	_ = zw.Close()
	prefix := gz.Bytes()[:gz.Len()/2] // a Range reply: the stream has no end

	const page = "https://datasets.imdbws.com/title.ratings.tsv.gz"
	var sent crawl.Request
	fetch := func(_ context.Context, call crawl.FetchCall) (crawl.FetchReply, string, error) {
		sent = call.Requests[0]
		status := http.StatusOK
		body := gz.Bytes()
		if sent.Headers["Range"] != "" {
			status, body = http.StatusPartialContent, prefix
		}
		return crawl.FetchReply{Results: []crawl.Result{{
			URL: sent.URL, FinalURL: sent.URL, Status: status, Outcome: classify.OutcomeOK,
			Body: base64.StdEncoding.EncodeToString(body), BodyEncoding: "base64",
		}}}, "fake", nil
	}
	doc, ok := ResolvePreFetchTwin(context.Background(), page, nil, fetch, nil)
	if sent.Headers["Range"] != "bytes=0-262143" {
		t.Fatalf("the twin request must carry the manifest's Range header, got %v", sent.Headers)
	}
	if !ok || doc.AdapterID != "imdb-datasets" {
		t.Fatalf("expected the IMDb twin to serve the 206 prefix: ok=%v doc=%+v", ok, doc)
	}
	if !strings.Contains(doc.Markdown, "tt0000001") {
		t.Fatalf("expected decoded rows, got %q", doc.Markdown)
	}

	if twinStatusOK(http.StatusPartialContent, nil) {
		t.Fatal("a 206 without a Range request must be rejected")
	}
}
