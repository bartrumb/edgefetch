package mcpfed

import (
	"strings"
	"testing"
	"time"
)

func TestPulseMCPAnchorsLinearOnUnclosedAndComments(t *testing.T) {
	// 1. Unclosed quote inside an HTML comment must never swallow subsequent server cards.
	commentHTML := `<!-- broken="unclosed > comment --> <div data-x="<a href='/servers/fake'>Fake</a>"></div>` +
		`<a href="/servers/real-server"><h3>Real Server</h3><p>Clean description</p></a>`
	anchors := extractPulseMCPAnchors(commentHTML, 10)
	if len(anchors) != 1 || anchors[0][0] != "real-server" {
		t.Fatalf("expected only real-server after HTML comment & attr, got %+v", anchors)
	}

	// 2. Adversarial 2 MiB buffer of 65,000 unclosed `<a href="/servers/x">` tags must run in linear time (<100ms).
	var b strings.Builder
	b.Grow(65000 * 30)
	for i := 0; i < 65000; i++ {
		b.WriteString(`<a href="/servers/unclosed">x`)
	}
	payload := b.String()
	start := time.Now()
	got := extractPulseMCPAnchors(payload, 50)
	elapsed := time.Since(start)
	if len(got) != 0 {
		t.Fatalf("expected 0 closed anchors, got %d", len(got))
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("extractPulseMCPAnchors took %v on 65,000 unclosed <a> tags (expected linear <200ms)", elapsed)
	}
}

func TestPulseMCPCardSplitsTitleAndDescription(t *testing.T) {
	html := `<html><body><a href="/servers/microsoft-playwright">
      <div class="relative flex flex-col">
        <div class="flex-grow">
          <div class="flex items-center gap-3 mb-2">
            <h3 class="text-20">Playwright Browser Automation</h3>
          </div>
          <p class="text-14 text-gray-500">github.com/microsoft</p>
          <p class="text-15 text-pulse-black">Enables web browser control for navigating websites, capturing page snapshots, and interacting with elements.</p>
        </div>
        <!-- Bottom stats section -->
        <div class="mt-6 pt-4 border-t border-gray-200">
          <p>Verified · 100k downloads</p>
        </div>
      </div>
    </a></body></html>`
	entries, err := ParsePulseMCPRegistryPayload(html, "")
	if err != nil {
		t.Fatalf("ParsePulseMCPRegistryPayload error: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
	got := entries[0]
	if got.Title != "Playwright Browser Automation" {
		t.Fatalf("Title = %q, want %q", got.Title, "Playwright Browser Automation")
	}
	wantDesc := "Enables web browser control for navigating websites, capturing page snapshots, and interacting with elements."
	if got.Description != wantDesc {
		t.Fatalf("Description = %q, want %q", got.Description, wantDesc)
	}
}

func TestPulseMCPCardSkipsBareDomainSubtitle(t *testing.T) {
	html := `<html><body><a href="/servers/prisma-postgres">
      <div class="relative flex flex-col">
        <div class="flex-grow">
          <div class="flex items-center gap-3 mb-2">
            <h3 class="text-20">Prisma Postgres</h3>
          </div>
          <p class="text-14 text-gray-500 mb-3 break-words">prisma.io</p>
          <p class="text-15 text-pulse-black leading-relaxed">Integrates with Prisma Postgres databases for schema migrations, database creation, backup management, connection...</p>
        </div>
        <!-- Bottom stats section -->
        <div class="mt-6 pt-4 border-t border-gray-200">
          <p>18.5k</p>
        </div>
      </div>
    </a></body></html>`
	entries, err := ParsePulseMCPRegistryPayload(html, "")
	if err != nil {
		t.Fatalf("ParsePulseMCPRegistryPayload error: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
	got := entries[0]
	if got.Title != "Prisma Postgres" {
		t.Fatalf("Title = %q, want %q", got.Title, "Prisma Postgres")
	}
	wantDesc := "Integrates with Prisma Postgres databases for schema migrations, database creation, backup management, connection..."
	if got.Description != wantDesc {
		t.Fatalf("Description = %q, want %q", got.Description, wantDesc)
	}
}

func TestPulseMCPAndOfficialRejectUnexpectedPayloads(t *testing.T) {
	// Markdown-for-Agents text has no HTML anchors or tags and must return an error, not silent empty ok.
	if _, err := ParsePulseMCPRegistryPayload("# PulseMCP\n[Prisma Postgres](/servers/prisma-postgres)", ""); err == nil {
		t.Fatal("expected error for Markdown-for-Agents PulseMCP payload")
	}
	// JSON error objects missing "servers" must fail cleanly instead of returning empty ok.
	if _, err := ParseOfficialRegistryPayload([]byte(`{"error":"rate_limited"}`), ""); err == nil {
		t.Fatal("expected error for Official Registry error JSON object")
	}
	if _, err := ParsePulseMCPRegistryPayload(`{"error":"rate_limited"}`, ""); err == nil {
		t.Fatal("expected error for PulseMCP error JSON object")
	}
}
