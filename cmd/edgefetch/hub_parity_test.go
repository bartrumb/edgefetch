package main

// Hub parity, node side (docs/HUB-NODE-PROCESSING-PLAN.md).
//
// With NODE_PROCESSING=on the Cloudflare hub forwards a request to a node, and the node answers it with
// newLocalHubRelay: the full Go hub, in-process. This test sends every case of the shared corpus
// (hub/test/fixtures/hub-parity/corpus.json) through newLocalHubRelay against the corpus's fixture sites and compares
// each answer with golden.json, which hub/test/hub-parity.test.ts records from the Cloudflare hub.
//
// Every difference is pinned in gaps.json. The test fails when a new difference appears, and also when a pinned one
// disappears, so the list only ever shrinks on purpose. Parity is complete when gaps.json is empty.
// Refresh gaps.json with EDGEFETCH_PARITY_UPDATE=1 after reviewing the differences.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

type parityCase struct {
	Name   string          `json:"name"`
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body,omitempty"`
	View   string          `json:"view,omitempty"`
	// OCRReply is what the PDF OCR service answers. Without it, the hub has no such service.
	OCRReply json.RawMessage `json:"ocrReply,omitempty"`
}

type paritySite struct {
	Status      int    `json:"status,omitempty"`
	ContentType string `json:"contentType"`
	Body        string `json:"body"`
	NoDNS       bool   `json:"noDNS,omitempty"` // the host name does not exist
}

type parityCorpus struct {
	VolatileKeys []string              `json:"volatileKeys"`
	Sites        map[string]paritySite `json:"sites"`
	Cases        []parityCase          `json:"cases"`
}

type parityRecord struct {
	Status      int    `json:"status"`
	ContentType string `json:"contentType"`
	Body        any    `json:"body"`
}

type parityRoundTrip func(*http.Request) (*http.Response, error)

func (f parityRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

var parityDir = filepath.Join("..", "..", "hub", "test", "fixtures", "hub-parity")

func readParityJSON(t *testing.T, name string, v any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(parityDir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
}

func TestHubParityWithCloudflareHub(t *testing.T) {
	var corpus parityCorpus
	readParityJSON(t, "corpus.json", &corpus)
	var golden struct {
		Cases map[string]parityRecord `json:"cases"`
	}
	readParityJSON(t, "golden.json", &golden)

	tr := parityRoundTrip(func(r *http.Request) (*http.Response, error) {
		site, ok := corpus.Sites[r.URL.String()]
		if !ok {
			return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(strings.NewReader("not found")), Request: r}, nil
		}
		if site.NoDNS {
			return nil, &net.DNSError{Err: "no such host", Name: r.URL.Hostname(), IsNotFound: true}
		}
		status := site.Status
		if status == 0 {
			status = http.StatusOK
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {site.ContentType}}, Body: io.NopCloser(strings.NewReader(site.Body)), Request: r}, nil
	})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	volatile := map[string]bool{}
	for _, k := range corpus.VolatileKeys {
		volatile[k] = true
	}

	gaps := map[string][]string{}
	answers := map[string]parityRecord{}
	for _, c := range corpus.Cases {
		want, ok := golden.Cases[c.Name]
		if !ok {
			t.Fatalf("%s: not in golden.json; regenerate it with hub/test/hub-parity.test.ts", c.Name)
		}
		got := runParityCase(t, tr, log, c, volatile)
		answers[c.Name] = got
		want.Body, got.Body = withoutBodyHash(want.Body), withoutBodyHash(got.Body)
		if diffs := diffParityRecord(want, got); len(diffs) > 0 {
			gaps[c.Name] = diffs
		}
	}
	// EDGEFETCH_PARITY_DUMP=<file> writes the node's full answers in golden.json's shape, to compare by eye.
	if dump := os.Getenv("EDGEFETCH_PARITY_DUMP"); dump != "" {
		out, _ := json.MarshalIndent(map[string]any{"cases": answers}, "", "  ")
		if err := os.WriteFile(dump, append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var pinned struct {
		Gaps    map[string][]string `json:"gaps"`
		Reasons map[string]string   `json:"reasons"`
	}
	readParityJSON(t, "gaps.json", &pinned)

	if os.Getenv("EDGEFETCH_PARITY_UPDATE") == "1" {
		reasons := map[string]string{}
		for name := range gaps {
			reasons[name] = pinned.Reasons[name]
		}
		out, _ := json.MarshalIndent(map[string]any{
			"about": "Differences between the node's answers (cmd/edgefetch/hub_parity_test.go) and the Cloudflare hub's (golden.json). The gaps are generated. Write by hand only why each case differs, in reasons. Phase 2 is done when this is empty.",
			"gaps":  gaps, "reasons": reasons,
		}, "", "  ")
		if err := os.WriteFile(filepath.Join(parityDir, "gaps.json"), append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	for name := range pinned.Gaps {
		if strings.TrimSpace(pinned.Reasons[name]) == "" {
			t.Errorf("%s: say in gaps.json (reasons) why the answers differ", name)
		}
	}
	names := map[string]bool{}
	for k := range gaps {
		names[k] = true
	}
	for k := range pinned.Gaps {
		names[k] = true
	}
	keys := make([]string, 0, len(names))
	for k := range names {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, name := range keys {
		if reflect.DeepEqual(gaps[name], pinned.Gaps[name]) {
			continue
		}
		added, removed := setDifference(gaps[name], pinned.Gaps[name]), setDifference(pinned.Gaps[name], gaps[name])
		t.Errorf("%s: parity changed.\n  new differences: %q\n  no longer different: %q\nReview, then refresh with EDGEFETCH_PARITY_UPDATE=1.", name, added, removed)
	}
}

func runParityCase(t *testing.T, tr http.RoundTripper, log *slog.Logger, c parityCase, volatile map[string]bool) parityRecord {
	t.Helper()
	ocrURL, ocrToken := "", ""
	if len(c.OCRReply) > 0 {
		ocr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(c.OCRReply)
		}))
		defer ocr.Close()
		ocrURL, ocrToken = ocr.URL, "parity-ocr-token"
	}
	t.Setenv("PDF_OCR_URL", ocrURL)
	t.Setenv("PDF_OCR_TOKEN", ocrToken)
	// A fresh node per case, so caches from one case never answer another.
	crawler := crawl.NewCrawler(tr, crawl.PublicHTTPS, crawl.DefaultUserAgent, log)
	crawler.SetRenderer(nil) // the answers must not depend on a browser on this machine
	crawler.Sleep = func(context.Context, time.Duration) error { return nil }
	defer func() { _ = crawler.Close() }()
	relay := newLocalHubRelay(crawler, crawl.PublicHTTPS, log)

	req := agent.RelayRequest{Method: c.Method, Path: c.Path, Headers: map[string]string{"accept": "application/json, text/event-stream"}}
	if len(c.Body) > 0 {
		req.Headers["content-type"] = "application/json"
		req.BodyB64 = base64.StdEncoding.EncodeToString(c.Body)
	}
	// The node validates a relayed request exactly like this before answering it (internal/agent).
	if status, code := agent.ValidateRelayRequest(&req); status != 0 {
		return parityRecord{Status: status, ContentType: "application/json", Body: maskParity(map[string]any{"ok": false, "error": code}, volatile)}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res := relay(ctx, req)
	raw, _ := base64.StdEncoding.DecodeString(res.BodyB64)
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(res.Headers["content-type"], ";", 2)[0]))
	return parityRecord{Status: res.Status, ContentType: ct, Body: maskParity(applyParityView(c.View, parseParityBody(string(raw), ct)), volatile)}
}

// parseParityBody, applyParityView and maskParity mirror the normalization in hub/test/hub-parity.test.ts.
func parseParityBody(text, contentType string) any {
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "event:") || strings.HasPrefix(trimmed, "data:") {
		for _, line := range strings.Split(trimmed, "\n") {
			if strings.HasPrefix(line, "data:") {
				return parseParityBody(line[5:], "application/json")
			}
		}
	}
	if strings.Contains(contentType, "json") || strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var v any
		if err := json.Unmarshal([]byte(trimmed), &v); err == nil {
			return v
		}
	}
	return text
}

func applyParityView(view string, body any) any {
	obj, _ := body.(map[string]any)
	result, _ := obj["result"].(map[string]any)
	switch view {
	case "mcp-tool-names":
		names := []any{}
		tools, _ := result["tools"].([]any)
		for _, tl := range tools {
			if m, ok := tl.(map[string]any); ok {
				names = append(names, m["name"])
			}
		}
		sort.Slice(names, func(i, j int) bool { return fmt.Sprint(names[i]) < fmt.Sprint(names[j]) })
		return names
	case "mcp-call":
		if e, ok := obj["error"]; ok && e != nil {
			return map[string]any{"error": e}
		}
		content := []any{}
		items, _ := result["content"].([]any)
		for _, it := range items {
			m, _ := it.(map[string]any)
			if m["type"] == "text" {
				s, _ := m["text"].(string)
				content = append(content, parseParityBody(s, ""))
			} else {
				content = append(content, map[string]any{"type": m["type"]})
			}
		}
		isErr, _ := result["isError"].(bool)
		return map[string]any{"isError": isErr, "content": content}
	case "openapi-operations":
		ops := []any{}
		paths, _ := obj["paths"].(map[string]any)
		for p, item := range paths {
			m, _ := item.(map[string]any)
			for _, method := range []string{"get", "post", "put", "patch", "delete"} {
				if m[method] != nil {
					ops = append(ops, strings.ToUpper(method)+" "+p)
				}
			}
		}
		sort.Slice(ops, func(i, j int) bool { return ops[i].(string) < ops[j].(string) })
		return ops
	}
	return body
}

var parityIDPattern = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|[0-9a-f]{16,}`)

func maskParity(v any, volatile map[string]bool) any {
	switch x := v.(type) {
	case string:
		return parityIDPattern.ReplaceAllString(x, "<id>")
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = maskParity(e, volatile)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			if volatile[k] {
				out[k] = "<volatile>"
			} else {
				out[k] = maskParity(e, volatile)
			}
		}
		return out
	}
	return v
}

// withoutBodyHash drops contentSha256, the hash of the page as it was fetched. A node always sends it. The Cloudflare hub
// sends it only when it has a bucket, and the recording has none.
func withoutBodyHash(v any) any {
	switch x := v.(type) {
	case []any:
		for i := range x {
			x[i] = withoutBodyHash(x[i])
		}
	case map[string]any:
		delete(x, "contentSha256")
		for k := range x {
			x[k] = withoutBodyHash(x[k])
		}
	}
	return v
}

// diffParityRecord lists how got differs from want, as stable one-line strings sorted for pinning.
func diffParityRecord(want, got parityRecord) []string {
	var out []string
	if want.Status != got.Status {
		out = append(out, fmt.Sprintf("status: want %d, got %d", want.Status, got.Status))
	}
	if want.ContentType != got.ContentType {
		out = append(out, fmt.Sprintf("content-type: want %q, got %q", want.ContentType, got.ContentType))
	}
	diffParityValue("$", want.Body, got.Body, &out)
	sort.Strings(out)
	return out
}

func parityKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	}
	return fmt.Sprintf("%T", v)
}

func parityShort(v any) string {
	b, _ := json.Marshal(v)
	s := string(b)
	if len(s) > 80 {
		s = s[:77] + "..."
	}
	return s
}

func diffParityValue(path string, want, got any, out *[]string) {
	wk, gk := parityKind(want), parityKind(got)
	if wk != gk {
		*out = append(*out, fmt.Sprintf("type %s: want %s, got %s", path, wk, gk))
		return
	}
	switch w := want.(type) {
	case map[string]any:
		g := got.(map[string]any)
		for k, wv := range w {
			gv, ok := g[k]
			if !ok {
				*out = append(*out, fmt.Sprintf("missing %s.%s", path, k))
				continue
			}
			diffParityValue(path+"."+k, wv, gv, out)
		}
		for k := range g {
			if _, ok := w[k]; !ok {
				*out = append(*out, fmt.Sprintf("extra %s.%s", path, k))
			}
		}
	case []any:
		g := got.([]any)
		if allParityScalars(w) && allParityScalars(g) {
			// Lists of strings or numbers (links, tool names, operations) compare as sets, then by order.
			ws, gs := parityScalarStrings(w), parityScalarStrings(g)
			for _, m := range setDifference(ws, gs) {
				*out = append(*out, fmt.Sprintf("missing %s[] %s", path, m))
			}
			for _, e := range setDifference(gs, ws) {
				*out = append(*out, fmt.Sprintf("extra %s[] %s", path, e))
			}
			if len(setDifference(ws, gs)) == 0 && len(setDifference(gs, ws)) == 0 && !reflect.DeepEqual(ws, gs) {
				*out = append(*out, fmt.Sprintf("order %s", path))
			}
			return
		}
		if len(w) != len(g) {
			*out = append(*out, fmt.Sprintf("length %s: want %d, got %d", path, len(w), len(g)))
		}
		for i := 0; i < len(w) && i < len(g); i++ {
			diffParityValue(fmt.Sprintf("%s[%d]", path, i), w[i], g[i], out)
		}
	default:
		if !reflect.DeepEqual(want, got) {
			*out = append(*out, fmt.Sprintf("value %s: want %s, got %s", path, parityShort(want), parityShort(got)))
		}
	}
}

func allParityScalars(xs []any) bool {
	for _, x := range xs {
		switch x.(type) {
		case string, float64, bool, nil:
		default:
			return false
		}
	}
	return true
}

func parityScalarStrings(xs []any) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = parityShort(x)
	}
	return out
}

// setDifference returns the elements of a not in b, sorted.
func setDifference(a, b []string) []string {
	in := map[string]bool{}
	for _, s := range b {
		in[s] = true
	}
	var out []string
	for _, s := range a {
		if !in[s] {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}
