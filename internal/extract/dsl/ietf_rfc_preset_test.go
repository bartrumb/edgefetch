package dsl

import (
	"strings"
	"testing"
)

func TestIETFRFCPresetDropsEscapedRootTags(t *testing.T) {
	md := "# RFC 9309: Robots Exclusion Protocol\n\n" +
		"The Robots Exclusion Protocol defines rules for crawlers reading public hosts.\n" +
		"Email: author@example.com\n" +
		"&lt;/html>\n" +
		"&lt;/body&gt;\n"
	doc := runCleanPresetHTML("ietf_rfc", &htmlReadContext{
		rawHTML:        `<html><head><title>RFC 9309: Robots Exclusion Protocol</title></head><body><p>Body</p></body></html>`,
		currentMD:      md,
		currentMDReady: true,
	}, "", ExecuteOptions{})
	if doc == nil {
		t.Fatal("expected non-nil ietf_rfc document")
	}
	for _, bad := range []string{"</html>", "&lt;/html>", "&lt;/body&gt;"} {
		if strings.Contains(doc.Markdown, bad) {
			t.Fatalf("ietf_rfc preset retained trailing root tag %q:\n%s", bad, doc.Markdown)
		}
	}
	if !strings.Contains(doc.Markdown, "Email: author@example.com") {
		t.Fatalf("ietf_rfc preset dropped body line:\n%s", doc.Markdown)
	}
}
