package extract

import (
	"fmt"
	"strings"
	"testing"
)

func TestWithoutRepeatedBlocksNormalizesMarkdownAndDropsLinkSpam(t *testing.T) {
	siteMD := "# Widget\n\n- **Widget** supports [fast sync](https://example.com/sync) across devices."
	pageMD := strings.Join([]string{
		"Widget supports fast sync across devices.",
		"[Home](/) · [Pricing](/pricing) · [Docs](/docs) · [Sign in](/login)",
		"Read the [manual](https://example.com/manual) when setting up your device for the first time.",
	}, "\n\n")
	got := withoutRepeatedBlocks(pageMD, siteMD)
	if strings.Contains(got, "Widget supports fast sync") {
		t.Errorf("reformatted duplicate block survived:\n%s", got)
	}
	if strings.Contains(got, "Pricing") {
		t.Errorf("link-heavy nav block survived:\n%s", got)
	}
	if !strings.Contains(got, "setting up your device") {
		t.Errorf("prose paragraph with single citation link was dropped:\n%s", got)
	}
}

func TestPruneHighLinkDensityBlocksHandlesNestedDivs(t *testing.T) {
	article := strings.Repeat("<p>Bicycles with hydraulic disc brakes offer reliable stopping power in wet mountain weather conditions every season.</p>", 14)
	nestedFooter := `<div class="footer-links"><div class="footer-col">` +
		`<a href="/a">About</a> <a href="/b">Press</a> <a href="/c">Careers</a> ` +
		`<a href="/d">Terms</a> <a href="/e">Privacy</a> <a href="/f">Support</a>` +
		`</div></div>`
	html := `<html><body><main>` + article + `</main>` + nestedFooter + `</body></html>`
	got := pruneHighLinkDensityBlocks(html)
	if strings.Contains(got, "footer-links") || strings.Contains(got, "footer-col") || strings.Contains(got, "Careers") {
		t.Fatalf("nested clutter div was not pruned:\n%s", got)
	}
	if !strings.Contains(got, "hydraulic disc brakes") {
		t.Fatalf("article content was lost")
	}
}

func TestHydrationRecordsLargeListBulletFallbackAndExactCursor(t *testing.T) {
	items := make([]any, 550)
	for i := range items {
		items[i] = map[string]any{
			"title": fmt.Sprintf("Documentation Entry Number %d", i+1),
			"url":   fmt.Sprintf("https://example.com/docs/%d", i+1),
		}
	}
	root := map[string]any{
		"items":      items,
		"nextCursor": "tok=a&amp;b=2",
	}
	res := distillRecords(root, "https://example.com/", 50)
	if res == nil {
		t.Fatalf("expected >500-item catalog to be distilled")
	}
	if len(res.records) != 50 || !res.truncated || !res.hasTotal || res.total != 550 {
		t.Fatalf("unexpected paging metadata: returned=%d truncated=%v hasTotal=%v total=%d", len(res.records), res.truncated, res.hasTotal, res.total)
	}
	if res.nextCursor != "tok=a&amp;b=2" {
		t.Fatalf("nextCursor was mutated: %q", res.nextCursor)
	}
	if strings.Contains(res.markdown, "| Details |") || !strings.Contains(res.markdown, "- [Documentation Entry Number 1](https://example.com/docs/1)") {
		t.Fatalf("expected bulleted link list instead of degenerate Details table:\n%s", res.markdown)
	}

	// Cursor containing a backtick must be rejected so it cannot break out of inline code formatting.
	badRoot := map[string]any{
		"items":      items[:12],
		"nextCursor": "bad`cursor",
	}
	if bad := distillRecords(badRoot, "https://example.com/", 12); bad == nil || bad.nextCursor != "" {
		t.Fatalf("backtick cursor should be rejected, got %+v", bad)
	}
}

func TestSanitizeSchemaRichMarkdownWordEllipsis(t *testing.T) {
	got := SanitizeSchemaRichMarkdown("Giant sequoias grow very tall in the Sierra Nevada mountains", "https://example.com/", nil, 28)
	if !strings.HasSuffix(got, "…") || strings.Contains(got, "tall i") {
		t.Fatalf("expected word-boundary ellipsis, got %q", got)
	}
}
