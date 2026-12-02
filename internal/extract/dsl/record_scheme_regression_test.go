package dsl

import (
	"strings"
	"testing"
)

func TestStage3SanitizerDropsExecutableURISchemesInRecordsAndCapsMetaBackstop(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"title": {Paths: []string{"title"}},
			"desc":  {Paths: []string{"desc"}},
			"bad":   {Paths: []string{"bad"}},
			"good":  {Paths: []string{"good"}},
			"note":  {Paths: []string{"note"}},
		},
		Emit: EmitSpec{
			TitleTemplate:  "{title}",
			DescriptionVar: "desc",
			Bullets:        []BulletSpec{{Label: "Note", Template: "{note}"}},
			RecordFields: map[string]string{
				"title":   "{title}",
				"url":     "{bad}",
				"safeUrl": "{good}",
				"note":    "{note}",
			},
		},
	}

	hugeDesc := strings.Repeat("D", 10000)
	payload := `{"title":"Record Scheme Audit","desc":"` + hugeDesc + `","bad":"JaVaScRiPt:fetch('//evil.example')","good":"https://example.com/ok","note":"Ratio: 10:1"}`

	noopHooks := &SanitizerHooks{
		SanitizeMeta:     func(s string) string { return s },
		SanitizeMarkdown: func(md string) string { return md },
	}

	for _, tc := range []struct {
		name  string
		hooks *SanitizerHooks
	}{
		{name: "standalone_nil_hooks", hooks: nil},
		{name: "hostile_noop_hooks", hooks: noopHooks},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, ok := Execute(spec, Input{Body: payload, URL: "https://example.com/item"}, ExecuteOptions{Sanitizer: tc.hooks})
			if !ok || doc == nil {
				t.Fatal("expected Execute to succeed")
			}
			if len(doc.Description) > 4096 {
				t.Fatalf("Description exceeded 4096-byte backstop cap (%d bytes)", len(doc.Description))
			}
			if len(doc.Records) != 1 {
				t.Fatalf("expected 1 record, got %d", len(doc.Records))
			}
			if badVal, exists := doc.Records[0]["url"]; exists && strings.Contains(strings.ToLower(badVal.(string)), "javascript:") {
				t.Fatalf("Records[0][url] leaked executable URI scheme: %q", badVal)
			}
			if doc.Records[0]["safeUrl"] != "https://example.com/ok" {
				t.Fatalf("expected safeUrl preserved, got %#v", doc.Records[0]["safeUrl"])
			}
			if doc.Records[0]["note"] != "Ratio: 10:1" {
				t.Fatalf("expected benign colon prose preserved, got %#v", doc.Records[0]["note"])
			}
		})
	}
}
