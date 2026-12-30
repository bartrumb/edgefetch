package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

func TestStdioFetchEmptyResultsDoesNotPanic(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	c, silent := stdioTestCrawler(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, context.Canceled
	}))
	defer func() { _ = c.Close() }()

	resp, isErr, errMsg := executeStdioFetchTool(
		ctx, 1, false,
		json.RawMessage(`{"url":"https://example.com/a","respectRobots":false}`),
		nil, http.Header{}, c, cliDeps{allow: allowAllTestURLs, getenv: func(string) string { return "" }}, silent, nil,
	)
	if !isErr {
		t.Fatalf("expected error on canceled fetch, got isErr=false resp=%+v", resp)
	}
	if errMsg == "" {
		t.Fatalf("expected non-empty error message, got empty")
	}
}

func TestInstallMCPRejectsNullJSONAndUnknownFlags(t *testing.T) {
	tmp := t.TempDir()
	nullCfg := filepath.Join(tmp, "null-config.json")
	if err := os.WriteFile(nullCfg, []byte("null\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	rc := runInstallMCPWithDeps(
		[]string{"--config=" + nullCfg, "--exe=/opt/edgefetch"},
		strings.NewReader(""), &out, &errBuf, cliDeps{getenv: func(string) string { return "" }},
	)
	if rc != 0 {
		t.Fatalf("expected rc=0 skipping null config without panic, got rc=%d err=%q", rc, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "invalid JSON") {
		t.Fatalf("expected invalid JSON skip message on null config, got %q", errBuf.String())
	}
	raw, _ := os.ReadFile(nullCfg)
	if strings.TrimSpace(string(raw)) != "null" {
		t.Fatalf("expected null config file left untouched, got %q", string(raw))
	}

	// Unknown flags must return exit code 2 across init, serve, desktop, install-service, and bug-report.
	deps := cliDeps{getenv: func(string) string { return "" }}
	for name, fn := range map[string]func() int{
		"init": func() int {
			errBuf.Reset()
			return runInstallMCPWithDeps([]string{"--bogus-flag"}, strings.NewReader(""), &out, &errBuf, deps)
		},
		"serve": func() int {
			errBuf.Reset()
			return runServeModeWithDeps(context.Background(), []string{"--bogus-flag"}, &out, &errBuf, deps)
		},
		"desktop": func() int {
			errBuf.Reset()
			return runDesktopModeWithDeps(context.Background(), []string{"--bogus-flag"}, &out, &errBuf, deps)
		},
		"install-service": func() int {
			errBuf.Reset()
			return runInstallService([]string{"--bogus-flag"}, &out, &errBuf)
		},
		"bug-report": func() int {
			errBuf.Reset()
			return runBugReportCLI(context.Background(), []string{"--bogus-flag"}, &out, &errBuf, deps)
		},
	} {
		if got := fn(); got != 2 {
			t.Errorf("%s: expected exit code 2 for unknown flag, got %d (stderr=%q)", name, got, errBuf.String())
		}
		if !strings.Contains(errBuf.String(), "unknown") {
			t.Errorf("%s: expected unknown flag message on stderr, got %q", name, errBuf.String())
		}
	}
}

func TestAgentPrivateControlFailsClosedUntilHubResolves(t *testing.T) {
	failLookup := true
	ctrl := newAgentPrivateControlWithLookup([]string{"https://hub.example.internal:8443"}, func(context.Context, string, string) ([]netip.Addr, error) {
		if failLookup {
			return nil, errors.New("dns unreachable")
		}
		return []netip.Addr{netip.MustParseAddr("10.0.0.50")}, nil
	})
	if err := ctrl("tcp", "10.0.0.99:8443", nil); err == nil || !strings.Contains(err.Error(), `unable to resolve coordination hub "hub.example.internal:8443"`) {
		t.Fatalf("expected fail-closed error when hub has never resolved, got %v", err)
	}
	failLookup = false
	if err := ctrl("tcp", "10.0.0.99:8443", nil); err != nil {
		t.Fatalf("expected non-hub target allowed after hub resolves, got %v", err)
	}
	if err := ctrl("tcp", "10.0.0.50:8443", nil); err == nil {
		t.Fatal("expected resolved hub IP to remain blocked")
	}
}

func TestScrapeBareURLPreservesSingleDashAndPositionalModes(t *testing.T) {
	cases := [][]string{
		{"-mode=agent"},
		{"-mode", "agent"},
		{"--mode", "server"},
		{"--mode"},
		{"agent"},
		{"server"},
		{"hub"},
		{"controller"},
	}
	for _, args := range cases {
		got, err := scrapeBareURL(args)
		if err != nil {
			t.Errorf("scrapeBareURL(%v) unexpected error: %v", args, err)
			continue
		}
		if !slices.Equal(got, args) {
			t.Errorf("scrapeBareURL(%v) = %v, want unchanged %v", args, got, args)
		}
	}
}

func TestMCPStdioReturnsErrorOnStdinReadFailure(t *testing.T) {
	var out, errBuf bytes.Buffer
	deps := cliDeps{
		allow:     allowAllTestURLs,
		getenv:    func(string) string { return "" },
		transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("unused") }),
	}
	rc := runMCPStdio(context.Background(), errReader{err: errors.New("broken pipe")}, &out, &errBuf, deps)
	if rc != 1 {
		t.Fatalf("expected rc=1 on stdin read error, got %d", rc)
	}
	if !strings.Contains(errBuf.String(), "stdin read error") {
		t.Fatalf("expected stdin read error on stderr, got %q", errBuf.String())
	}

	// Oversized line exceeding scanner 2 MiB max token must also return rc=1.
	errBuf.Reset()
	huge := strings.Repeat("a", (2<<20)+1024) + "\n"
	rc = runMCPStdio(context.Background(), strings.NewReader(huge), &out, &errBuf, deps)
	if rc != 1 || !strings.Contains(errBuf.String(), "stdin read error") {
		t.Fatalf("expected rc=1 and stdin read error on oversized frame, got rc=%d err=%q", rc, errBuf.String())
	}
}

func TestMapAndCrawlCLISkipNonOKAndEmitEmptyJSONArraysAndCheckAllow(t *testing.T) {
	// Map: 404 body contains links that must NOT be extracted; empty result encodes "links": [] (not null).
	mapTR := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/robots.txt" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       io.NopCloser(strings.NewReader("User-agent: *\nAllow: /\n")),
				Request:    r,
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{"Content-Type": []string{"text/html"}},
			Body:       io.NopCloser(strings.NewReader(`<html><body>Not found <a href="https://example.com/secret-from-404">x</a></body></html>`)),
			Request:    r,
		}, nil
	})
	var out, errBuf bytes.Buffer
	rc := runMapCLI(context.Background(), []string{"--json", "https://example.com/"}, &out, &errBuf, cliDeps{
		transport: mapTR,
		allow:     allowAllTestURLs,
		getenv:    func(string) string { return "" },
	})
	if rc != 1 {
		t.Fatalf("expected rc=1 when all map fetches 404, got %d", rc)
	}
	if strings.Contains(out.String(), "secret-from-404") {
		t.Fatalf("map must skip non-OK outcomes, got %s", out.String())
	}
	if !strings.Contains(out.String(), `"links": []`) {
		t.Fatalf("expected empty JSON array for links, got %s", out.String())
	}

	// Crawl: root page links to a disallowed URL (userinfo) and an allowed URL; disallowed link must be skipped instead of aborting batch.
	var fetchedPaths []string
	crawlTR := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		fetchedPaths = append(fetchedPaths, r.URL.Path)
		if r.URL.Path == "/robots.txt" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       io.NopCloser(strings.NewReader("User-agent: *\nAllow: /\n")),
				Request:    r,
			}, nil
		}
		body := `<html><body><h1>Root</h1><a href="https://example.com/forbidden">blocked</a><a href="https://example.com/allowed">ok</a></body></html>`
		if r.URL.Path == "/allowed" {
			body = `<html><body><h1>Allowed</h1><p>Content here.</p></body></html>`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/html"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    r,
		}, nil
	})
	out.Reset()
	errBuf.Reset()
	rc = runCrawlCLI(context.Background(), []string{"--json", "--limit=5", "--max-depth=1", "https://example.com/"}, &out, &errBuf, cliDeps{
		transport: crawlTR,
		allow: func(u *url.URL) error {
			if u.Path == "/forbidden" {
				return errors.New("disallowed path")
			}
			return nil
		},
		getenv: func(string) string { return "" },
	})
	if rc != 0 {
		t.Fatalf("expected crawl rc=0 skipping disallowed link, got rc=%d err=%q", rc, errBuf.String())
	}
	if slices.Contains(fetchedPaths, "/forbidden") {
		t.Fatalf("crawl must not fetch disallowed link /forbidden, fetched=%v", fetchedPaths)
	}
	if !slices.Contains(fetchedPaths, "/allowed") {
		t.Fatalf("crawl must still fetch allowed link /allowed, fetched=%v", fetchedPaths)
	}

	// Crawl with zero fetched pages (canceled context) emits "pages": [] rather than null.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	out.Reset()
	_ = runCrawlCLI(canceledCtx, []string{"--json", "https://example.com/"}, &out, &errBuf, cliDeps{
		transport: crawlTR,
		allow:     allowAllTestURLs,
		getenv:    func(string) string { return "" },
	})
	if !strings.Contains(out.String(), `"pages": []`) {
		t.Fatalf("expected empty JSON array for pages, got %s", out.String())
	}
}

func TestInstallServiceValidatesPortExeEscapingAndAppData(t *testing.T) {
	var out, errBuf bytes.Buffer

	for _, badPort := range []string{"0", "65536", "-1", "abc"} {
		errBuf.Reset()
		if rc := runInstallService([]string{"--dry-run", "--os=linux", "--exe=/opt/ef", "--port=" + badPort}, &out, &errBuf); rc != 2 {
			t.Errorf("port %q: want rc=2, got %d (stderr=%q)", badPort, rc, errBuf.String())
		}
	}

	for _, badExe := range []string{"/opt/ef\nExecStart=/bin/sh", "/opt/ef\rbad", "/opt/ef\x00bad"} {
		errBuf.Reset()
		if rc := runInstallService([]string{"--dry-run", "--os=linux", "--exe=" + badExe}, &out, &errBuf); rc != 2 {
			t.Errorf("exe %q: want rc=2, got %d", badExe, rc)
		}
	}

	// macOS plist XML-escapes special characters in exePath.
	out.Reset()
	errBuf.Reset()
	if rc := runInstallService([]string{"--dry-run", "--os=darwin", "--exe=/opt/A&B<1>/ef", "--port=8787"}, &out, &errBuf); rc != 0 {
		t.Fatalf("darwin dry-run failed: rc=%d err=%q", rc, errBuf.String())
	}
	if !strings.Contains(out.String(), "<string>/opt/A&amp;B&lt;1&gt;/ef</string>") {
		t.Fatalf("expected XML-escaped exe path in darwin plist, got:\n%s", out.String())
	}

	// Linux systemd unit quotes ExecStart.
	out.Reset()
	errBuf.Reset()
	if rc := runInstallService([]string{"--dry-run", "--os=linux", "--exe=/opt/my tools/edgefetch", "--port=8787"}, &out, &errBuf); rc != 0 {
		t.Fatalf("linux dry-run failed: rc=%d err=%q", rc, errBuf.String())
	}
	if !strings.Contains(out.String(), `ExecStart="/opt/my tools/edgefetch" desktop --no-open --port=8787`) {
		t.Fatalf("expected quoted ExecStart in systemd unit, got:\n%s", out.String())
	}

	// Windows non-dry-run fails closed when APPDATA is empty.
	t.Setenv("APPDATA", "")
	out.Reset()
	errBuf.Reset()
	if rc := runInstallService([]string{"--os=windows", "--exe=/opt/ef", "--port=8787"}, &out, &errBuf); rc != 1 {
		t.Fatalf("expected rc=1 when APPDATA is empty for windows install-service, got %d (err=%q)", rc, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "APPDATA") {
		t.Fatalf("expected APPDATA error message, got %q", errBuf.String())
	}
}
