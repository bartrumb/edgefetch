package dsl

import (
	"strings"
	"testing"
)

func TestStage3SanitizerStripsZeroWidthAndBidiFromRecordsAndMeta(t *testing.T) {
	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Emit: EmitSpec{
			TitleTemplate: "{title}",
			Bullets: []BulletSpec{
				{Label: "SKU", Template: "{sku}"},
			},
			RecordFields: map[string]string{
				"title": "{title}",
				"sku":   "{sku}",
			},
		},
	}

	// Untrusted JSON containing zero-width space (U+200B), RLO bidi override (U+202E),
	// LRI/PDI bidi isolates (U+2066/U+2069), Unicode Tag 'A' (U+E0041), and C0 control (0x07),
	// intentionally WITHOUT '<', '\n', or '](' so the ASCII fast-path is exercised.
	payload := `{"title":"Clean\u200BTitle\u202Egpj.exe","sku":"SKU-\u2066SECRET\u2069-\u0007` + "\U000E0041" + `"}`

	// Verify BOTH default standalone Stage 3 sanitizer (Sanitizer: nil) AND fail-closed backstop
	// when a caller passes a custom no-op SanitizeMeta hook.
	for _, tc := range []struct {
		name  string
		hooks *SanitizerHooks
	}{
		{name: "standalone_nil_hooks", hooks: nil},
		{name: "custom_noop_meta_hook", hooks: &SanitizerHooks{SanitizeMeta: func(s string) string { return s }}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc, ok := Execute(spec, Input{
				Body: payload,
				URL:  "https://example.com/item/1",
			}, ExecuteOptions{
				Sanitizer: tc.hooks,
			})
			if !ok || doc == nil {
				t.Fatal("expected Execute to succeed")
			}

			forbidden := []string{"\u200B", "\u202E", "\u2066", "\u2069", "\x07", "\U000E0041"}
			for _, bad := range forbidden {
				if strings.Contains(doc.Title, bad) {
					t.Fatalf("doc.Title leaked smuggling/control sequence %q: %q", bad, doc.Title)
				}
				if strings.Contains(doc.Markdown, bad) {
					t.Fatalf("doc.Markdown leaked smuggling/control sequence %q: %q", bad, doc.Markdown)
				}
				if len(doc.Records) == 0 {
					t.Fatal("expected emitted record")
				}
				for rk, rv := range doc.Records[0] {
					if sv, isS := rv.(string); isS && strings.Contains(sv, bad) {
						t.Fatalf("doc.Records[0][%q] leaked smuggling/control sequence %q: %q", rk, bad, sv)
					}
				}
			}
		})
	}
}
