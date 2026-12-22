package trackerlist

import (
	"fmt"
	"strings"
	"testing"
)

func TestAnswerCheckHandles304(t *testing.T) {
	next, notMod, err := (Answer{Status: 304, HasCached: true}).Check()
	if err != nil || next != "" || !notMod {
		t.Fatalf("304 with cache: got (%q, %v, %v), want (\"\", true, nil)", next, notMod, err)
	}
	if _, notMod, err := (Answer{Status: 304, HasCached: false}).Check(); err == nil || notMod {
		t.Fatalf("304 without cache: expected error, got notMod=%v err=%v", notMod, err)
	}
}

func TestPollDueAndFinalizeMeta(t *testing.T) {
	if !PollDue(0, 1000) {
		t.Fatal("lastAttemptAt=0 must be due")
	}
	if PollDue(1000, 1000+MinPollIntervalMs-1) {
		t.Fatal("poll before MinPollIntervalMs must not be due")
	}
	if !PollDue(1000, 1000+MinPollIntervalMs) {
		t.Fatal("poll at MinPollIntervalMs must be due")
	}

	sha := strings.Repeat("a", 64)
	meta, updated := FinalizeMeta("202604010000", "Wed, 01 Apr 2026 00:00:00 GMT", "fallback", `"etag1"`, strings.ToUpper(sha), 12345, 5000, 5010, "202604010000", sha)
	if updated {
		t.Fatal("expected updated=false when version and sha match")
	}
	if meta.LastModified == nil || *meta.LastModified != "Wed, 01 Apr 2026 00:00:00 GMT" {
		t.Fatalf("LastModified = %v", meta.LastModified)
	}
	if meta.ETag == nil || *meta.ETag != `"etag1"` || meta.SHA256 != sha {
		t.Fatalf("meta = %+v", meta)
	}
	if meta.SourceURL != SourceURL || meta.LicenseURL != LicenseURL {
		t.Fatalf("urls = (%q, %q)", meta.SourceURL, meta.LicenseURL)
	}

	_, updated = FinalizeMeta("202604020000", "", "list-lm", "", sha, 12345, 5000, 5010, "202604010000", sha)
	if !updated {
		t.Fatal("expected updated=true when version changes")
	}
}

func TestValidateStoredMeta(t *testing.T) {
	var b strings.Builder
	for i := range MinHosts {
		fmt.Fprintf(&b, "t%d.example\n", i)
	}
	hosts := b.String()
	sha := strings.Repeat("b", 64)
	rawMeta := fmt.Sprintf(`{"version":"202604010000","sha256":"%s","fetchedAt":100,"rawParsedHostCount":5005}`, sha)

	meta, err := ValidateStoredMeta(rawMeta, strings.ToUpper(sha), hosts)
	if err != nil {
		t.Fatalf("ValidateStoredMeta valid: %v", err)
	}
	if meta.HostCount != MinHosts || meta.SHA256 != sha || meta.SourceURL != SourceURL {
		t.Fatalf("meta = %+v", meta)
	}
	if _, err := ValidateStoredMeta(rawMeta, strings.Repeat("c", 64), hosts); err == nil {
		t.Fatal("expected sha256 mismatch error")
	}
	if _, err := ValidateStoredMeta(`{bad`, sha, hosts); err == nil {
		t.Fatal("expected bad JSON error")
	}
	if _, err := ValidateStoredMeta("", sha, hosts); err == nil {
		t.Fatal("expected empty meta JSON error")
	}
	upperMeta := fmt.Sprintf(`{"version":"202604010000","sha256":"%s","fetchedAt":100,"rawParsedHostCount":5005}`, strings.ToUpper(sha))
	metaUpper, err := ValidateStoredMeta(upperMeta, sha, hosts)
	if err != nil {
		t.Fatalf("ValidateStoredMeta uppercase meta.sha256: %v", err)
	}
	if metaUpper.SHA256 != sha {
		t.Fatalf("normalized sha256 = %q, want %q", metaUpper.SHA256, sha)
	}
}
