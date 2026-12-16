package browser

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNormalizeBrowserChoice(t *testing.T) {
	for in, want := range map[string]string{"": "", "auto": "", "Chrome": "chrome", "msedge": "edge", " opera ": "opera", "google-chrome": "chrome"} {
		got, err := NormalizeBrowserChoice(in)
		if err != nil || got != want {
			t.Fatalf("NormalizeBrowserChoice(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"firefox", "mozilla", "safari", "netscape"} {
		if _, err := NormalizeBrowserChoice(bad); err == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
	if _, err := NormalizeBrowserChoice("firefox"); err == nil || !strings.Contains(err.Error(), "Chromium-based") {
		t.Fatalf("firefox error should explain why: %v", err)
	}
}

// TestSelectBrowserPrefersChoice: with chromium and chrome both on PATH, auto picks chromium (the long-standing order)
// and EDGEFETCH_BROWSER=chrome picks chrome; a choice that is not installed falls back and says so.
func TestSelectBrowserPrefersChoice(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake executables on PATH need a Unix-like OS")
	}
	dir := t.TempDir()
	for _, name := range []string{"chromium", "google-chrome"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("EDGEFETCH_CHROME_BIN", "")
	t.Setenv("HOME", dir)
	reset := func() { browserPrefMu.Lock(); browserPref = nil; browserPrefMu.Unlock() }
	t.Cleanup(reset)

	t.Setenv(BrowserEnv, "")
	if got := filepath.Base(SelectBrowser().Path); got != "chromium" {
		t.Fatalf("auto picked %q, want chromium", got)
	}
	t.Setenv(BrowserEnv, "chrome")
	if sel := SelectBrowser(); filepath.Base(sel.Path) != "google-chrome" || sel.PreferredMissing {
		t.Fatalf("chrome choice picked %+v", sel)
	}
	if err := SetBrowserPreference("vivaldi"); err != nil {
		t.Fatal(err)
	}
	if sel := SelectBrowser(); !sel.PreferredMissing || filepath.Base(sel.Path) != "chromium" || sel.Preferred != "vivaldi" {
		t.Fatalf("a missing choice must fall back to auto and say so: %+v", sel)
	}
	reset()
	if err := SetBrowserPreference("firefox"); err == nil {
		t.Fatal("--browser=firefox must be rejected")
	}
}
