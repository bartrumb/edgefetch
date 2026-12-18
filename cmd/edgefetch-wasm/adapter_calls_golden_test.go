package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// testdata/adapter_calls holds questions about adapters and their answers: which API stands behind a URL, the rules for a
// site, which redirects of an API are trusted, and the text made from a reply or a page. The inputs are the odd cases
// that adapter fixtures do not have: URLs an adapter must leave alone, cut or hostile pages, and several extractors
// that claim one page. After an intended change, rewrite the answers and read the diff:
//
//	UPDATE_ADAPTER_CALLS=1 go test ./cmd/edgefetch-wasm -run TestAdapterCallGoldens

type adapterCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
	// Raw is the page or reply that goes with the call, and Markdown the text already made from it.
	Raw      *string         `json:"raw,omitempty"`
	Markdown string          `json:"markdown,omitempty"`
	Want     json.RawMessage `json:"want"`
}

// adapterCallArgs are the arguments of every call below, each using the fields it needs.
type adapterCallArgs struct {
	AdapterID           string            `json:"adapterId"`
	BaseURL             string            `json:"baseUrl"`
	FallbackDescription string            `json:"fallbackDescription"`
	FallbackTitle       string            `json:"fallbackTitle"`
	FinalURL            string            `json:"finalUrl"`
	InitialFetchURL     string            `json:"initialFetchUrl"`
	AllowPageKeyTwins   *bool             `json:"allowPageKeyTwins"`
	Mode                string            `json:"mode"`
	OrigURL             string            `json:"origUrl"`
	Raw                 any               `json:"raw"`
	ResponseHeaders     map[string]string `json:"responseHeaders"`
	SelfHost            string            `json:"selfHost"`
	TwinID              string            `json:"twinId"`
	URL                 string            `json:"url"`
}

func runAdapterCall(op string, c adapterCall) (json.RawMessage, error) {
	var a adapterCallArgs
	if err := json.Unmarshal(c.Args, &a); err != nil {
		return nil, err
	}
	raw := ""
	if c.Raw != nil {
		raw = *c.Raw
	}
	var resp any
	switch op {
	case "commerce_format_wave2a_mode":
		if a.Mode != "vtex_product" {
			return nil, fmt.Errorf("no store adapter for %q", a.Mode)
		}
		resp = map[string]any{"doc": catalog.FormatStoreTwin("vtex", raw, a.OrigURL)}
	case "extract_structured_product":
		resp = map[string]any{"product": extract.ExtractStructuredProduct(raw, a.FinalURL, a.FallbackTitle, a.FallbackDescription)}
	case "resolve_twin":
		resp = resolvedTwin(a)
	case "is_safe_twin_url":
		resp = map[string]any{"ok": extract.IsSafeDeclarativeTwinURL(a.URL)}
	case "sanitize_schema_url":
		resp = map[string]any{"out": extract.SanitizeSchemaHTTPSURL(a.Raw, a.BaseURL)}
	case "manifest_format_twin":
		resp = map[string]any{"ok": false}
		m := extract.LookupBuiltInManifest(a.AdapterID)
		opts := extract.DeclarativeResolveOptions{AllowPageKeyTwins: a.AllowPageKeyTwins, ResponseHeaders: a.ResponseHeaders}
		if doc, ok := extract.FormatTwinOnValidatedManifestWithOptions(m, a.URL, raw, a.OrigURL, opts); ok && doc != nil {
			resp = map[string]any{"ok": true, "doc": doc}
		}
	case "post_extract_html":
		resp = map[string]any{"ok": false}
		if res, ok := extract.ApplyDeclarativeHTMLExtractorLazy(raw, a.BaseURL, c.Markdown, nil, false, defaultHTMLToMD); ok && res != nil {
			resp = map[string]any{"ok": true, "result": res}
		}
	case "validate_twin_redirect":
		trusted, errorPage := extract.ValidateTwinRedirectFull(a.TwinID, a.InitialFetchURL, a.FinalURL, a.SelfHost)
		resp = map[string]any{"valid": trusted, "trusted": trusted, "errorPage": errorPage}
	default:
		req, err := json.Marshal(map[string]any{"op": op, "payload": c.Args})
		if err != nil {
			return nil, err
		}
		if resp, err = dispatchWasmRPC(req); err != nil {
			resp = map[string]any{"error": err.Error()}
		}
	}
	return marshalAdapterCallJSON(resp, "")
}

// resolvedTwin describes the request an adapter makes for a page.
func resolvedTwin(a adapterCallArgs) map[string]any {
	m, ok := extract.ResolveDeclarativeTwinWithOptions(a.URL, extract.DeclarativeResolveOptions{AllowPageKeyTwins: a.AllowPageKeyTwins})
	if !ok || m == nil {
		return map[string]any{"matched": false}
	}
	out := map[string]any{
		"matched":              true,
		"id":                   m.ID,
		"adapterId":            m.AdapterID,
		"fetchUrl":             m.FetchURL,
		"kind":                 string(m.Kind),
		"accept":               m.Accept,
		"rawAccept":            m.RawAccept(),
		"maxBytes":             m.EffectiveMaxBytes(),
		"requiresPageKeyOptIn": m.RequiresPageKeyOptIn,
		"authMode":             m.AuthMode,
		"userAgentProfile":     m.UserAgentProfile,
		"minIntervalMs":        m.MinIntervalMs,
		"maxCacheTtlMs":        m.MaxCacheTtlMs,
		"maxConcurrent":        m.MaxConcurrent,
		"strictRobots":         m.StrictRobots,
		"allowTruncatedStream": m.AllowTruncatedStream(),
	}
	if m.FallbackFetchURL != "" {
		out["fallbackFetchUrl"] = m.FallbackFetchURL
	}
	if t := m.NotFoundText(); t != "" {
		out["notFoundText"] = t
	}
	if m.CompanionURL != "" {
		out["companion"] = map[string]any{
			"fetchUrl":  m.CompanionURL,
			"intoField": m.CompanionField,
			"accept":    m.CompanionAccept,
			"maxBytes":  m.CompanionMaxBytes,
		}
	}
	if m.Method != "" {
		out["method"] = m.Method
	}
	if m.RequestBody != "" {
		out["requestBody"] = m.RequestBody
	}
	if m.ContentType != "" {
		out["contentType"] = m.ContentType
	}
	if len(m.Headers) > 0 {
		out["headers"] = m.Headers
	}
	return out
}

func marshalAdapterCallJSON(v any, indent string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indent)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func TestAdapterCallGoldens(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "adapter_calls", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no golden files: %v", err)
	}
	update := os.Getenv("UPDATE_ADAPTER_CALLS") != ""
	for _, file := range files {
		op := strings.TrimSuffix(filepath.Base(file), ".json")
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var calls []adapterCall
		if err := json.Unmarshal(data, &calls); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		for i, c := range calls {
			t.Run(fmt.Sprintf("%s/%s", op, c.Name), func(t *testing.T) {
				got, err := runAdapterCall(op, c)
				if err != nil {
					t.Fatal(err)
				}
				if update {
					calls[i].Want = got
					return
				}
				var want bytes.Buffer
				if err := json.Compact(&want, c.Want); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want.Bytes()) {
					t.Errorf("got  %s\nwant %s", got, want.Bytes())
				}
			})
		}
		if update {
			out, err := marshalAdapterCallJSON(calls, " ")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, append(out, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}
