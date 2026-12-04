package extract

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The recorded Qwen2.5-Coder model card has two fences that directly follow a paragraph line ("...the following
// error:" then ``` and "...to enable YaRN:" then ```json). The fail-closed sanitizer (R11-S1/S3) trusts a fence only
// after a blank line, so without the huggingface reader's `blankLineBeforeFences` option both came out as escaped
// \`\`\` text with their code bodies treated as prose.
func TestHuggingFaceCardFencesAfterParagraphsAreTrusted(t *testing.T) {
	raw, err := os.ReadFile("adapters/genai/huggingface/fixtures/default.json")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var fx struct {
		InputURL    string `json:"inputUrl"`
		MockPayload string `json:"mockPayload"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	tm, ok := ResolveDeclarativeTwin(fx.InputURL)
	if !ok || tm == nil || tm.AdapterID != "huggingface" {
		t.Fatalf("ResolveDeclarativeTwin(%s) = %+v, %v", fx.InputURL, tm, ok)
	}
	doc, ok := tm.Format(fx.MockPayload)
	if !ok || doc == nil {
		t.Fatal("Format returned no document")
	}
	md := SanitizeScrapedMarkdown(doc.Markdown)
	if strings.Contains(md, "\\`\\`\\`") {
		t.Fatalf("escaped fence left in sanitized card:\n%s", excerptAround(md, "\\`\\`\\`"))
	}
	for _, want := range []string{
		"the following error:\n\n```\nKeyError: 'qwen2'\n```",
		"to enable YaRN:\n\n```json\n{",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("missing trusted fence %q in sanitized card:\n%s", want, excerptAround(md, strings.SplitN(want, "\n", 2)[0]))
		}
	}
}

func excerptAround(s, needle string) string {
	i := strings.Index(s, needle)
	if i < 0 {
		if len(s) > 600 {
			return s[:600]
		}
		return s
	}
	lo, hi := i-200, i+400
	if lo < 0 {
		lo = 0
	}
	if hi > len(s) {
		hi = len(s)
	}
	return s[lo:hi]
}
