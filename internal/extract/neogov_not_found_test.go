package extract

import "testing"

// Captured from www.schooljobs.com on 2026-12-15 for an agency key that does not exist (HTTP 200, text/xml, 132 bytes).
const neogovInvalidAgencyBody = "\xef\xbb\xbf<?xml version=\"1.0\" encoding=\"utf-8\"?>\r\n<Error>Invalid agency or RSS feed not enabled, please specify a valid agency key.</Error>"

func TestNeogovInvalidAgencyFeedIsAFinalNotFound(t *testing.T) {
	tw, ok := ResolveDeclarativeTwin("https://www.schooljobs.com/careers/lausd")
	if !ok || tw.AdapterID != "neogov" {
		t.Fatalf("expected the neogov twin, got ok=%v match=%+v", ok, tw)
	}
	if want := "https://www.schooljobs.com/SearchEngine/JobsFeed?agency=lausd"; tw.FetchURL != want {
		t.Fatalf("fetch %q, want %q", tw.FetchURL, want)
	}
	nt := tw.NotFoundText()
	if !IsTwinNotFoundAnswer(200, neogovInvalidAgencyBody, nt) {
		t.Fatalf("an invalid agency must be a final not-found answer (notFoundText=%q)", nt)
	}
	feed := `<?xml version="1.0"?><rss><channel><title>Jobs</title><item><title>Teacher</title></item></channel></rss>`
	if IsTwinNotFoundAnswer(200, feed, nt) {
		t.Fatal("a real feed is not a not-found answer")
	}
}
