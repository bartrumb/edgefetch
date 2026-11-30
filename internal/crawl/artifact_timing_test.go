package crawl

import "testing"

func TestParseArtifactServerTiming(t *testing.T) {
	got := ParseArtifactServerTiming("authz;dur=31, read;dur=2, verify;dur=1, confirm;dur=28, meta;dur=0, r2;dur=412, total;dur=474")
	want := ArtifactHubTiming{AuthzMs: 31, ReadMs: 2, VerifyMs: 1, ConfirmMs: 28, MetaMs: 0, StorageMs: 412, Storage: "r2", TotalMs: 474}
	if got == nil || *got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if ParseArtifactServerTiming("") != nil {
		t.Fatal("an older hub without Server-Timing must yield nil")
	}
	if ParseArtifactServerTiming("authz;dur=5, r2;dur=9") != nil {
		t.Fatal("a header without total must yield nil")
	}
	if g := ParseArtifactServerTiming(`total;desc="x";dur=12.7, bogus;dur=-4, cache;dur=1`); g == nil || g.TotalMs != 12 || g.Storage != "cache" || g.StorageMs != 1 {
		t.Fatalf("expected tolerant parsing, got %+v", g)
	}
}
