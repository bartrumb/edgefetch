package hub

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/bartrumb/edgefetch/v2/docs"
)

// Both stores must answer a content and format choice the same way: the page is labelled with the form that was
// served, a Markdown copy is only offered for Markdown, and a value that names no form is refused.
func TestArtifactReadLabelsThePageWithTheFormServed(t *testing.T) {
	const md = "# Hello\n\n```js\nlet a = 1;\nlet b = 2;\nlet c = 3;\n```\n\nBody text after"
	const raw = "<html><body><h1>Hello</h1></body></html>"

	mem := newRouteTestEnv(t, nil).handler
	disk := NewServer(Config{CallerToken: "caller-secret-token-0123456789ab", DataDir: t.TempDir()})
	defer func() { _ = disk.Close() }()

	type want struct {
		status              int
		format, errCode     string
		fallbackForMarkdown bool
	}
	cases := []struct {
		content, format string
		onMarkdown      want
		onRaw           want
	}{
		{"", "", want{status: 200, format: "markdown"}, want{status: 200, format: "raw"}},
		{"", "json", want{status: 200, format: "markdown"}, want{status: 200, format: "raw"}},
		{"", "text", want{status: 200, format: "markdown"}, want{status: 200, format: "raw"}},
		{"", "raw", want{status: 200, format: "raw"}, want{status: 200, format: "raw"}},
		{"", "markdown", want{status: 200, format: "markdown"}, want{status: 200, format: "raw", fallbackForMarkdown: true}},
		{"raw", "json", want{status: 200, format: "raw"}, want{status: 200, format: "raw"}},
		{"raw", "markdown", want{status: 200, format: "raw"}, want{status: 200, format: "raw"}},
		{"markdown", "raw", want{status: 200, format: "markdown"}, want{status: 200, format: "raw", fallbackForMarkdown: true}},
		{"RAW", "", want{status: 400, errCode: "invalid_content"}, want{status: 400, errCode: "invalid_content"}},
		{"json", "", want{status: 400, errCode: "invalid_content"}, want{status: 400, errCode: "invalid_content"}},
		{"text", "markdown", want{status: 400, errCode: "invalid_content"}, want{status: 400, errCode: "invalid_content"}},
		{"", "RAW", want{status: 400, errCode: "invalid_format"}, want{status: 400, errCode: "invalid_format"}},
		{"", "html", want{status: 400, errCode: "invalid_format"}, want{status: 400, errCode: "invalid_format"}},
	}
	for _, store := range []struct {
		name    string
		handler *RouteHandler
	}{{"memory", mem}, {"disk", disk.routes}} {
		mdID := store.handler.persistArtifact(t.Context(), md, "owner", "public")
		rawID := store.handler.persistRawArtifact(t.Context(), raw, "owner", "public")
		for _, tc := range cases {
			for _, art := range []struct {
				kind, id string
				want     want
			}{{"markdown", mdID, tc.onMarkdown}, {"raw", rawID, tc.onRaw}} {
				q := url.Values{"offset": {"0"}, "limit": {"40"}}
				if tc.content != "" {
					q.Set("content", tc.content)
				}
				if tc.format != "" {
					q.Set("format", tc.format)
				}
				name := store.name + "/" + art.kind + "?content=" + tc.content + "&format=" + tc.format
				rec, out := doJSONReq(t, store.handler, http.MethodGet, "/v1/artifacts/"+art.id+"?"+q.Encode(), nil, nil, nil)
				if rec.Code != art.want.status {
					t.Errorf("%s: status %d, want %d (%v)", name, rec.Code, art.want.status, out)
					continue
				}
				if art.want.status != http.StatusOK {
					if out["error"] != art.want.errCode || out["message"] == "" || out["ok"] != false {
						t.Errorf("%s: body %v, want error %s with a message", name, out, art.want.errCode)
					}
					continue
				}
				if out["format"] != art.want.format {
					t.Errorf("%s: format %v, want %s", name, out["format"], art.want.format)
				}
				if _, hasMarkdown := out["markdown"]; hasMarkdown != (art.want.format == "markdown") {
					t.Errorf("%s: markdown key present=%v for a %s page", name, hasMarkdown, art.want.format)
				}
				if out["blobSha256"] != art.id || out["artifactId"] != art.id {
					t.Errorf("%s: blobSha256=%v artifactId=%v, want %s in both", name, out["blobSha256"], out["artifactId"], art.id)
				}
				if got := out["formatFallback"] == "raw_no_derived_markdown" && out["requestedFormat"] == "markdown"; got != art.want.fallbackForMarkdown {
					t.Errorf("%s: fallback note present=%v, want %v (%v)", name, got, art.want.fallbackForMarkdown, out)
				}
			}
		}
	}
}

func TestArtifactSearchRefusesUnknownFormat(t *testing.T) {
	h := newRouteTestEnv(t, nil).handler
	id := h.persistArtifact(t.Context(), "# Hello\n\nneedle here", "owner", "public")
	rec, out := doJSONReq(t, h, http.MethodGet, "/v1/artifacts/"+id+"/search?q=needle&format=yaml", nil, nil, nil)
	if rec.Code != http.StatusBadRequest || out["error"] != "invalid_format" {
		t.Fatalf("status %d body %v, want 400 invalid_format", rec.Code, out)
	}
}

// The description of GET /v1/artifacts/{blobSha256} must list what the hub accepts and what it answers with.
func TestArtifactReadMatchesItsOpenAPIDescription(t *testing.T) {
	var spec struct {
		Paths map[string]struct {
			Get struct {
				Parameters []struct {
					Name, In string
					Schema   struct{ Enum []string }
				}
			}
		}
		Components struct {
			Schemas map[string]struct{ Required []string }
		}
	}
	if err := json.Unmarshal(docs.OpenAPI, &spec); err != nil {
		t.Fatal(err)
	}
	h := newRouteTestEnv(t, nil).handler
	id := h.persistArtifact(t.Context(), "# Hello\n\nBody text", "owner", "public")

	declared := map[string][]string{}
	for _, p := range spec.Paths["/v1/artifacts/{blobSha256}"].Get.Parameters {
		if p.In == "query" {
			declared[p.Name] = p.Schema.Enum
		}
	}
	if !slices.Equal(declared["content"], []string{"raw", "markdown"}) || !slices.Equal(declared["format"], []string{"json", "text", "raw", "markdown", "image"}) {
		t.Fatalf("declared content=%v format=%v", declared["content"], declared["format"])
	}
	for _, name := range []string{"content", "format"} {
		for _, value := range declared[name] {
			rec, out := doJSONReq(t, h, http.MethodGet, "/v1/artifacts/"+id+"?"+name+"="+value, nil, nil, nil)
			if name == "format" && value == "image" {
				if rec.Code != http.StatusBadRequest || out["error"] != "invalid_format" {
					t.Errorf("self-hosted hub format=image answered %d %v, want 400 invalid_format", rec.Code, out)
				}
				continue
			}
			if rec.Code != http.StatusOK {
				t.Errorf("%s=%s is declared but answered %d %v", name, value, rec.Code, out)
			}
		}
	}
	_, page := doJSONReq(t, h, http.MethodGet, "/v1/artifacts/"+id+"?content=raw&format=json", nil, nil, nil)
	required := spec.Components.Schemas["ArtifactPageResponse"].Required
	if len(required) == 0 {
		t.Fatal("ArtifactPageResponse declares no required fields")
	}
	for _, key := range required {
		if _, ok := page[key]; !ok {
			t.Errorf("the page lacks %q, which ArtifactPageResponse requires: %v", key, page)
		}
	}
}
