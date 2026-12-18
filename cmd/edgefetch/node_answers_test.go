package main

// What a node answers when the Cloudflare hub sends it a request. Each request in testdata/node_answers/requests.json
// goes through newLocalHubRelay, the code a node runs for it, against the pages in the same file. The answers must be
// those in answers.json. After an intended change, rewrite them with
//
//	EDGEFETCH_UPDATE_GOLDEN=1 go test ./cmd/edgefetch/ -run TestNodeAnswers
//
// and review the difference: callers see these answers.

import (
	"bytes"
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

type nodeRequest struct {
	Name   string          `json:"name"`
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body,omitempty"`
	View   string          `json:"view,omitempty"`
	// OCRReply is what the PDF OCR service answers. Without it, the node has no such service.
	OCRReply json.RawMessage `json:"ocrReply,omitempty"`
}

type recordedSite struct {
	Status      int    `json:"status,omitempty"`
	ContentType string `json:"contentType"`
	Body        string `json:"body"`
	NoDNS       bool   `json:"noDNS,omitempty"` // the host name does not exist
}

type answerCorpus struct {
	VolatileKeys []string                `json:"volatileKeys"`
	Sites        map[string]recordedSite `json:"sites"`
	Cases        []nodeRequest           `json:"cases"`
}

type nodeAnswer struct {
	Status      int    `json:"status"`
	ContentType string `json:"contentType"`
	Body        any    `json:"body"`
}

type siteTransport func(*http.Request) (*http.Response, error)

func (f siteTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

var answersDir = filepath.Join("testdata", "node_answers")

func readAnswersJSON(t *testing.T, name string, v any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(answersDir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
}

func TestNodeAnswers(t *testing.T) {
	var corpus answerCorpus
	readAnswersJSON(t, "requests.json", &corpus)
	update := os.Getenv("EDGEFETCH_UPDATE_GOLDEN") == "1"
	var recorded struct {
		Answers map[string]nodeAnswer `json:"answers"`
	}
	if !update {
		readAnswersJSON(t, "answers.json", &recorded)
	}

	tr := siteTransport(func(r *http.Request) (*http.Response, error) {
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

	answers := map[string]nodeAnswer{}
	for _, c := range corpus.Cases {
		if _, twice := answers[c.Name]; twice {
			t.Fatalf("%s: two requests have this name", c.Name)
		}
		got := askTestNode(t, tr, log, c, volatile)
		answers[c.Name] = got
		if update {
			continue
		}
		want, ok := recorded.Answers[c.Name]
		if !ok {
			t.Errorf("%s: no answer is recorded", c.Name)
			continue
		}
		if diffs := diffAnswers(want, got); len(diffs) > 0 {
			t.Errorf("%s:\n  %s", c.Name, strings.Join(diffs, "\n  "))
		}
	}
	if update {
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(map[string]any{"about": "Written by cmd/edgefetch/node_answers_test.go from requests.json. Do not edit by hand.", "answers": answers}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(answersDir, "answers.json"), out.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	for name := range recorded.Answers {
		if _, ok := answers[name]; !ok {
			t.Errorf("%s: an answer is recorded, but requests.json has no such request", name)
		}
	}
}

func askTestNode(t *testing.T, tr http.RoundTripper, log *slog.Logger, c nodeRequest, volatile map[string]bool) nodeAnswer {
	t.Helper()
	ocrURL, ocrToken := "", ""
	if len(c.OCRReply) > 0 {
		ocr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(c.OCRReply)
		}))
		defer ocr.Close()
		ocrURL, ocrToken = ocr.URL, "test-ocr-token"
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
		return nodeAnswer{Status: status, ContentType: "application/json", Body: maskVolatile(map[string]any{"ok": false, "error": code}, volatile)}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res := relay(ctx, req)
	raw, _ := base64.StdEncoding.DecodeString(res.BodyB64)
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(res.Headers["content-type"], ";", 2)[0]))
	return nodeAnswer{Status: res.Status, ContentType: ct, Body: maskVolatile(answerView(c.View, parseAnswerBody(string(raw), ct)), volatile)}
}

func parseAnswerBody(text, contentType string) any {
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "event:") || strings.HasPrefix(trimmed, "data:") {
		for _, line := range strings.Split(trimmed, "\n") {
			if strings.HasPrefix(line, "data:") {
				return parseAnswerBody(line[5:], "application/json")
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

func answerView(view string, body any) any {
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
				content = append(content, parseAnswerBody(s, ""))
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

var answerIDPattern = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|[0-9a-f]{16,}`)

func maskVolatile(v any, volatile map[string]bool) any {
	switch x := v.(type) {
	case string:
		return answerIDPattern.ReplaceAllString(x, "<id>")
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = maskVolatile(e, volatile)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			if volatile[k] {
				out[k] = "<volatile>"
			} else {
				out[k] = maskVolatile(e, volatile)
			}
		}
		return out
	}
	return v
}

// diffAnswers lists how got differs from want, one line for each difference.
func diffAnswers(want, got nodeAnswer) []string {
	var out []string
	if want.Status != got.Status {
		out = append(out, fmt.Sprintf("status: want %d, got %d", want.Status, got.Status))
	}
	if want.ContentType != got.ContentType {
		out = append(out, fmt.Sprintf("content-type: want %q, got %q", want.ContentType, got.ContentType))
	}
	diffAnswerValue("$", want.Body, got.Body, &out)
	sort.Strings(out)
	return out
}

func jsonKind(v any) string {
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

func jsonShort(v any) string {
	b, _ := json.Marshal(v)
	s := string(b)
	if len(s) > 80 {
		s = s[:77] + "..."
	}
	return s
}

func diffAnswerValue(path string, want, got any, out *[]string) {
	wk, gk := jsonKind(want), jsonKind(got)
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
			diffAnswerValue(path+"."+k, wv, gv, out)
		}
		for k := range g {
			if _, ok := w[k]; !ok {
				*out = append(*out, fmt.Sprintf("extra %s.%s", path, k))
			}
		}
	case []any:
		g := got.([]any)
		if allScalars(w) && allScalars(g) {
			// Lists of strings or numbers (links, tool names, operations) compare as sets, then by order.
			ws, gs := scalarStrings(w), scalarStrings(g)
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
			diffAnswerValue(fmt.Sprintf("%s[%d]", path, i), w[i], g[i], out)
		}
	default:
		if !reflect.DeepEqual(want, got) {
			*out = append(*out, fmt.Sprintf("value %s: want %s, got %s", path, jsonShort(want), jsonShort(got)))
		}
	}
}

func allScalars(xs []any) bool {
	for _, x := range xs {
		switch x.(type) {
		case string, float64, bool, nil:
		default:
			return false
		}
	}
	return true
}

func scalarStrings(xs []any) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = jsonShort(x)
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
