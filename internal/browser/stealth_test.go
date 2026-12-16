package browser

import (
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/identity"
)

func TestStealthScriptDeterministic(t *testing.T) {
	id := identity.Identity{
		Name:           "win-chrome-133",
		UserAgent:      "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36",
		AcceptLanguage: "en-US,en;q=0.9",
		Platform:       "Win32",
		ViewportWidth:  1920,
		ViewportHeight: 1080,
		CanvasSeed:     "seed-1",
	}
	a := StealthScript(id)
	b := StealthScript(id)
	if a != b {
		t.Fatalf("StealthScript must be deterministic per identity; got differing output")
	}
	if a == "" {
		t.Fatalf("expected non-empty stealth script")
	}
	// Different seeds must yield different injected values.
	other := id
	other.CanvasSeed = "seed-2"
	if StealthScript(other) == a {
		t.Fatalf("different canvas seeds must produce different scripts")
	}
}

func TestStealthScriptEscapesSeedAndPlatform(t *testing.T) {
	// A seed/platform containing a quote/backslash must not break out of the JS string literal.
	id := identity.Identity{
		Name:       "x",
		Platform:   `Win32"; alert(1); //`,
		CanvasSeed: `a"b\c` + "\n",
	}
	script := StealthScript(id)
	// The injected platform's inner quote must be escaped so it cannot terminate the string.
	if !strings.Contains(script, `Win32\"; alert(1)`) {
		t.Fatalf("platform quote not escaped: %q", script)
	}
	// A bare `";` closing the literal must never appear.
	if strings.Contains(script, `Win32";`) {
		t.Fatalf("platform value broke out of the string literal: %q", script)
	}
	// Seed quote and backslash must be escaped.
	if !strings.Contains(script, `a\"b\\c`) {
		t.Fatalf("expected escaped seed, got: %q", script)
	}
}

func TestStealthScriptEmptyIdentity(t *testing.T) {
	if StealthScript(identity.Identity{}) != "" {
		t.Fatalf("empty identity must yield empty script (skip injection)")
	}
}

func TestStealthScriptContainsCoreEvasions(t *testing.T) {
	id := identity.Identity{Name: "x", Platform: "MacIntel"}
	script := StealthScript(id)
	for _, needle := range []string{
		`navigator`, `webdriver`,
		`window.chrome`,
		`CanvasRenderingContext2D.prototype.getImageData`,
		`measureText`,
		`37445`, // UNMASKED_VENDOR_WEBGL
		`screen`,
	} {
		if !strings.Contains(script, needle) {
			t.Fatalf("stealth script missing %q", needle)
		}
	}
}

func TestJSStringQuoting(t *testing.T) {
	cases := map[string]string{
		"":            `""`,
		"abc":         `"abc"`,
		`a"b`:         `"a\"b"`,
		`a\b`:         `"a\\b"`,
		"line\nbreak": `"line\nbreak"`,
	}
	for in, want := range cases {
		if got := jsString(in); got != want {
			t.Fatalf("jsString(%q) = %s, want %s", in, got, want)
		}
	}
}
