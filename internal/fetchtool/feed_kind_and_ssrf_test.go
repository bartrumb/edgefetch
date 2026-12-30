package fetchtool

import (
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

func TestFeedKindXMLAndSSRFDiagnostics(t *testing.T) {
	// 1. Explicit kind:"feed" on RSS/Atom/XML URLs routes to text with an XML Accept header.
	for _, u := range []string{
		"https://blog.cloudflare.com/rss/",
		"https://www.rfc-editor.org/rfcrss.xml",
		"https://example.com/feed.atom",
	} {
		plan := NewPlan(Call{Args: map[string]any{"url": u, "kind": "feed"}}, now)
		if plan.Problem != "" || len(plan.Requests) != 1 {
			t.Fatalf("%s: unexpected plan %+v", u, plan)
		}
		if plan.Requests[0].Kind != "text" || !isXMLAccept(plan.Requests[0].Accept) {
			t.Fatalf("%s: expected kind=text with XML accept, got kind=%q accept=%q", u, plan.Requests[0].Kind, plan.Requests[0].Accept)
		}
	}

	// 2. SSRF diagnostics surface safe phase & addressClass (zero raw IP digits) and httpStatus 403 on single fetch_url.
	cls := classify.SSRFAddressClass("dial tcp 10.0.0.5:443: non-public peer blocked")
	if cls != "private_rfc1918" {
		t.Fatalf("SSRFAddressClass = %q, want private_rfc1918", cls)
	}
	if cls2 := classify.SSRFAddressClass("dial tcp 100.64.1.2:443: non-public peer blocked"); cls2 != "cgnat" {
		t.Fatalf("SSRFAddressClass(cgnat) = %q, want cgnat", cls2)
	}
	ssrfReply := Plan{IncludeBody: true, InlineChars: 100}.Finish(200, []Result{{
		ID:                  "mcp-1",
		URL:                 "https://blocked.example/",
		Outcome:             "blocked_ssrf",
		BlockedReason:       "ssrf",
		BlockedPhase:        "robots",
		BlockedAddressClass: "private_rfc1918",
		Status:              0,
	}}, nil, now)
	if !ssrfReply.IsError || ssrfReply.Fields["httpStatus"] != 403 || ssrfReply.Fields["error"] != "ssrf" || ssrfReply.Fields["retryable"] != false {
		t.Fatalf("unexpected SSRF single reply fields: %+v", ssrfReply)
	}
	blk, _ := ssrfReply.Fields["blocked"].(map[string]any)
	if blk["phase"] != "robots" || blk["addressClass"] != "private_rfc1918" {
		t.Fatalf("expected phase=robots addressClass=private_rfc1918 in blocked, got %+v", blk)
	}

	// 3. Single fetch_url with includeBody:false emits bodyOmitted:true, hasMore:true (when body exists), top-level etag, and nextCall.
	noBody := Plan{Batch: false, IncludeBody: false, InlineChars: 100}.Finish(200, []Result{{
		ID:      "mcp-1",
		URL:     "https://example.com/rfc.txt",
		Status:  200,
		Outcome: "ok",
		ETag:    `"7c9fc097e78bd883e559172c885e074c"`,
		Bytes:   502941,
		Artifact: struct {
			BlobSHA256 string `json:"blobSha256"`
		}{BlobSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	}}, nil, now)
	c0 := noBody.Changes[0]
	if c0["bodyOmitted"] != true || c0["hasMore"] != true || c0["offset"] != 0 || c0["nextOffset"] != 0 {
		t.Fatalf("expected bodyOmitted=true hasMore=true offset=0 nextOffset=0 on single includeBody:false with bytes, got %+v", c0)
	}
	if nc, _ := noBody.Fields["nextCall"].(map[string]any); nc == nil || nc["tool"] != "read_artifact" {
		t.Fatalf("expected top-level nextCall on single includeBody:false, got %+v", noBody.Fields)
	}
	if noBody.Fields["etag"] != `"7c9fc097e78bd883e559172c885e074c"` {
		t.Fatalf("expected top-level etag hoisted from Result.ETag, got %+v", noBody.Fields)
	}

	// 3b. Single fetch_url with includeBody:false on a 0-byte reply emits bodyOmitted:true, hasMore:false, and no nextCall.
	emptyNoBody := Plan{Batch: false, IncludeBody: false, InlineChars: 100}.Finish(200, []Result{{
		ID:      "mcp-1",
		URL:     "https://example.com/empty",
		Status:  204,
		Outcome: "ok",
		Bytes:   0,
	}}, nil, now)
	ce := emptyNoBody.Changes[0]
	if ce["bodyOmitted"] != true || ce["hasMore"] != false || ce["nextCall"] != nil {
		t.Fatalf("expected bodyOmitted=true hasMore=false nextCall=nil on 0-byte includeBody:false, got %+v", ce)
	}

	// 3c. Single fetch_url with Result.ETag (and no Headers.etag) hoists top-level etag on normal 200 fetch.
	directETag := Plan{Batch: false, IncludeBody: true, InlineChars: 800}.Finish(200, []Result{{
		ID:         "mcp-1",
		URL:        "https://www.rfc-editor.org/rfc/rfc9110.txt",
		Status:     200,
		Outcome:    "ok",
		ETag:       `"7c9fc097e78bd883e559172c885e074c"`,
		Bytes:      502941,
		BodyLength: 502907,
		Artifact: struct {
			BlobSHA256 string `json:"blobSha256"`
		}{BlobSHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
	}}, nil, now)
	if directETag.Fields["etag"] != `"7c9fc097e78bd883e559172c885e074c"` || directETag.Fields["originStatus"] != 200 {
		t.Fatalf("expected top-level etag and originStatus=200 from Result.ETag, got %+v", directETag.Fields)
	}

	// 4. 304 conditional revalidation surfaces originStatus:304, revalidated:true, and etag at top level.
	reval := Plan{Batch: false, IncludeBody: true, InlineChars: 100}.Finish(200, []Result{{
		ID:      "mcp-1",
		URL:     "https://example.com/rfc.txt",
		Status:  304,
		Outcome: "skip",
		Headers: []byte(`{"etag":"\"abc123\""}`),
	}}, nil, now)
	if reval.Fields["originStatus"] != 304 || reval.Fields["revalidated"] != true || reval.Fields["etag"] != `"abc123"` {
		t.Fatalf("expected originStatus=304 revalidated=true etag, got %+v", reval.Fields)
	}

	// 5. Pre-dispatch non-public URL rejections populate structured blocked.{phase, addressClass} with zero raw IP digits.
	for _, tc := range []struct {
		url, self, wantClass string
	}{
		{"https://127.0.0.1/secret", "", "loopback"},
		{"https://10.0.0.5/internal", "", "private"},
		{"https://169.254.169.254/latest/meta-data/", "", "link_local"},
		{"https://metadata.google.internal/", "", "link_local"},
		{"https://100.64.1.2/", "", "cgnat"},
		{"https://hub.example.com/", "hub.example.com", "self"},
		{"https://printer.local/", "", "non_public"},
	} {
		p := NewPlan(Call{Args: map[string]any{"url": tc.url}, SelfHost: tc.self}, now)
		if !p.IsError || p.Answer == nil {
			t.Fatalf("%s: expected error plan, got %+v", tc.url, p)
		}
		blk, _ := p.Answer["blocked"].(map[string]any)
		if blk["phase"] != "target" || blk["addressClass"] != tc.wantClass {
			t.Errorf("%s: blocked=%+v, want phase=target addressClass=%q", tc.url, blk, tc.wantClass)
		}
	}
}
