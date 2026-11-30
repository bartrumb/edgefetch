package extract

import "testing"

func TestWaybackRawSnapshotURL(t *testing.T) {
	rewrites := map[string]string{
		"https://web.archive.org/web/20200101000000/https://example.com/":             "https://web.archive.org/web/20200101000000id_/https://example.com/",
		"https://web.archive.org/web/2020/https://example.com/docs?page=2":            "https://web.archive.org/web/2020id_/https://example.com/docs?page=2",
		"https://WEB.archive.org/web/20190101000000if_/http://example.com/a%20b.html": "https://web.archive.org/web/20190101000000id_/http://example.com/a%20b.html",
		"https://web.archive.org/web/20190101000000fw_/https:/example.com/":           "https://web.archive.org/web/20190101000000id_/https:/example.com/",
	}
	for in, want := range rewrites {
		got, ok := WaybackRawSnapshotURL(in)
		if !ok || got != want {
			t.Errorf("WaybackRawSnapshotURL(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{
		"https://web.archive.org/web/20200101000000id_/https://example.com/",      // already raw
		"https://web.archive.org/web/20200101000000im_/https://example.com/a.png", // asset mode
		"https://web.archive.org/web/20200101000000js_/https://example.com/a.js",
		"https://web.archive.org/web/*/https://example.com/*", // calendar / search
		"https://web.archive.org/web/2020*/example.com",
		"https://web.archive.org/web/20200101000000/example.com/",          // archived part not absolute
		"https://web.archive.org/web/123456789012345/https://example.com/", // >14 digits
		"https://web.archive.org/save/https://example.com/",
		"https://web.archive.org/web/20200101000000/",
		"https://archive.org/web/20200101000000/https://example.com/",
		"http://web.archive.org/web/20200101000000/https://example.com/",
		"https://user@web.archive.org/web/20200101000000/https://example.com/",
		"https://web.archive.org:8443/web/20200101000000/https://example.com/",
		"https://example.com/web/20200101000000/https://example.com/",
	} {
		if got, ok := WaybackRawSnapshotURL(in); ok {
			t.Errorf("WaybackRawSnapshotURL(%q) rewrote to %q; want no rewrite", in, got)
		}
	}
}
