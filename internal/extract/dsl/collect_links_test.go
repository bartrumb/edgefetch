package dsl

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// collectLinksSpec renders one HTML body var (format or step variant) and an extra linksVars URL.
func collectLinksSpec(t *testing.T, bodyVar string) Spec {
	t.Helper()
	raw := `{
		"source": {"kind": "json"},
		"vars": {
			"title": {"paths": ["title"]},
			"body": ` + bodyVar + `,
			"home": {"paths": ["home"]}
		},
		"emit": {
			"titleTemplate": "{title}",
			"sections": [{"heading": "Body", "textVar": "body"}],
			"linksVars": ["home"]
		}
	}`
	var spec Spec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	return spec
}

// fakeHTMLToMD stands in for the runtime's ExtractHTMLDocumentFull hook and reports a fixed link list.
func fakeHTMLToMD(md string, links ...string) HTMLToMarkdownFunc {
	return func(_, _ string) (string, []string) { return md, links }
}

func TestCollectLinksEmitsConvertedHTMLLinks(t *testing.T) {
	body := `{"title":"Page","body":"<p>See <a href=\"https://a.example/x\">x</a></p>","home":"https://home.example/"}`
	unsafe := fakeHTMLToMD("See [x](https://a.example/x)",
		"https://a.example/x",
		"http://insecure.example/",    // not https: dropped by the link gate
		"javascript:alert(1)",         // dropped
		"https://a.example/x",         // duplicate: dropped
		"https://b.example/has space", // whitespace: dropped
		"https://home.example/",       // also a linksVars URL: kept once, in collectLinks position
		"https://c.example/y",
	)
	cases := []struct {
		name    string
		bodyVar string
		opts    ExecuteOptions
		want    []string
	}{
		{
			name:    "format html_to_md",
			bodyVar: `{"paths": ["body"], "format": "html_to_md", "markdownFormatted": true, "collectLinks": true}`,
			opts:    ExecuteOptions{HTMLToMarkdown: unsafe},
			want:    []string{"https://a.example/x", "https://home.example/", "https://c.example/y"},
		},
		{
			name:    "htmlToMd step",
			bodyVar: `{"paths": ["body"], "steps": [{"op": "htmlToMd"}], "markdownFormatted": true, "collectLinks": true}`,
			opts:    ExecuteOptions{HTMLToMarkdown: unsafe},
			want:    []string{"https://a.example/x", "https://home.example/", "https://c.example/y"},
		},
		{
			name:    "off by default",
			bodyVar: `{"paths": ["body"], "format": "html_to_md", "markdownFormatted": true}`,
			opts:    ExecuteOptions{HTMLToMarkdown: unsafe},
			want:    []string{"https://home.example/"},
		},
		{
			name:    "empty conversion keeps no links",
			bodyVar: `{"paths": ["body"], "format": "html_to_md", "markdownFormatted": true, "collectLinks": true}`,
			opts:    ExecuteOptions{HTMLToMarkdown: fakeHTMLToMD("  ", "https://a.example/x")},
			want:    []string{"https://home.example/"},
		},
		{
			name:    "no converter wired",
			bodyVar: `{"paths": ["body"], "format": "html_to_md", "markdownFormatted": true, "collectLinks": true}`,
			opts:    ExecuteOptions{},
			want:    []string{"https://home.example/"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, ok := Execute(collectLinksSpec(t, tc.bodyVar), Input{Body: body, URL: "https://site.example/page"}, tc.opts)
			if !ok {
				t.Fatal("Execute failed")
			}
			if !reflect.DeepEqual(doc.Links, tc.want) {
				t.Fatalf("links = %q, want %q", doc.Links, tc.want)
			}
		})
	}
}

func TestCollectLinksCapsAtMaxEmittedLinks(t *testing.T) {
	links := make([]string, 0, MaxEmittedLinks+20)
	for i := 0; i < MaxEmittedLinks+20; i++ {
		links = append(links, "https://many.example/"+strings.Repeat("a", i+1))
	}
	spec := collectLinksSpec(t, `{"paths": ["body"], "format": "html_to_md", "markdownFormatted": true, "collectLinks": true}`)
	doc, ok := Execute(spec, Input{Body: `{"title":"T","body":"<p>x</p>"}`, URL: "https://site.example/"},
		ExecuteOptions{HTMLToMarkdown: fakeHTMLToMD("x", links...)})
	if !ok {
		t.Fatal("Execute failed")
	}
	if len(doc.Links) != MaxEmittedLinks {
		t.Fatalf("got %d links, want cap %d", len(doc.Links), MaxEmittedLinks)
	}
}

// Top-level vars are evaluated in sorted name order, so links from several collectLinks vars come out in var-name
// order (each var's own links in document order), regardless of where the vars are rendered.
func TestCollectLinksOrderFollowsSortedVarNames(t *testing.T) {
	raw := `{
		"source": {"kind": "json"},
		"vars": {
			"title": {"paths": ["title"]},
			"zBody": {"paths": ["z"], "format": "html_to_md", "markdownFormatted": true, "collectLinks": true},
			"aBody": {"paths": ["a"], "format": "html_to_md", "markdownFormatted": true, "collectLinks": true}
		},
		"emit": {
			"titleTemplate": "{title}",
			"sections": [{"heading": "Z", "textVar": "zBody"}, {"heading": "A", "textVar": "aBody"}]
		}
	}`
	var spec Spec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	conv := func(frag, _ string) (string, []string) {
		if strings.Contains(frag, "zzz") {
			return "z", []string{"https://z.example/1", "https://z.example/2"}
		}
		return "a", []string{"https://a.example/1"}
	}
	doc, ok := Execute(spec, Input{Body: `{"title":"T","z":"<p>zzz</p>","a":"<p>aaa</p>"}`, URL: "https://site.example/"},
		ExecuteOptions{HTMLToMarkdown: conv})
	if !ok {
		t.Fatal("Execute failed")
	}
	want := []string{"https://a.example/1", "https://z.example/1", "https://z.example/2"}
	if !reflect.DeepEqual(doc.Links, want) {
		t.Fatalf("links = %q, want %q", doc.Links, want)
	}
}
