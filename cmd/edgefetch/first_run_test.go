package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func runFirstRun(t *testing.T, goos string, env map[string]string, args ...string) (rc int, stdout, stderr string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	rc = runMain(context.Background(), append([]string{"edgefetch"}, args...), &out, &errBuf, mainDeps{
		goos:       goos,
		getenv:     func(k string) string { return env[k] },
		haPath:     filepath.Join(t.TempDir(), "options.json"),
		runDesktop: func(context.Context, []string, io.Writer, io.Writer) int { return 0 },
	})
	return rc, out.String(), errBuf.String()
}

func TestNoArgumentsShowsHelp(t *testing.T) {
	rc, stdout, stderr := runFirstRun(t, "linux", nil)
	if rc != 2 || !strings.Contains(stderr, "edgefetch https://example.com") || stdout != "" {
		t.Errorf("rc=%d stdout=%q stderr=%q", rc, stdout, stderr)
	}
	// Settings in the environment still start a server; this one refuses to listen without a token.
	rc, stdout, stderr = runFirstRun(t, "linux", map[string]string{"EDGEFETCH_MODE": "server"})
	if rc != 2 || strings.Contains(stderr, "Commands:") || !strings.Contains(stdout, "server_security_config") {
		t.Errorf("with EDGEFETCH_MODE: rc=%d stdout=%q stderr=%q", rc, stdout, stderr)
	}
}

func TestUnknownCommandNamesTheRightOne(t *testing.T) {
	for arg, want := range map[string]string{
		"scrap":     `Did you mean "edgefetch scrape"?`,
		"craw":      `Did you mean "edgefetch crawl"?`,
		"docter":    `Did you mean "edgefetch doctor"?`,
		"blueprint": `unknown command "blueprint"`,
		"a_b.com":   `unknown command "a_b.com"`,
	} {
		rc, stdout, stderr := runFirstRun(t, "linux", nil, arg)
		if rc != 2 || stdout != "" || !strings.Contains(stderr, want) || !strings.Contains(stderr, "edgefetch help") {
			t.Errorf("%s: rc=%d stdout=%q stderr=%q", arg, rc, stdout, stderr)
		}
	}
	if msg := unknownCommandMessage("blueprint"); strings.Contains(msg, "Did you mean") {
		t.Errorf("an unrelated word got a suggestion: %q", msg)
	}
}

func TestBareURL(t *testing.T) {
	for arg, want := range map[string]string{
		"https://example.com/a?b=c": "https://example.com/a?b=c",
		"http://example.com":        "https://example.com",
		"example.com":               "https://example.com",
		"docs.example.com/a/b?c=d":  "https://docs.example.com/a/b?c=d",
		"example.com:8443/a":        "https://example.com:8443/a",
		"scrape":                    "",
		"example.":                  "",
		".com":                      "",
		"user@example.com":          "",
		"my file.txt":               "",
		"":                          "",
	} {
		if got, ok := bareURL(arg); got != want || ok != (want != "") {
			t.Errorf("bareURL(%q) = %q, %v; want %q", arg, got, ok, want)
		}
	}
}

// A URL without a command is scraped, with its flags. The unknown flag shows that the scrape command got them.
func TestURLWithoutCommandIsScraped(t *testing.T) {
	for _, args := range [][]string{{"example.com", "--nope"}, {"--nope", "https://example.com"}} {
		rc, stdout, stderr := runFirstRun(t, "linux", nil, args...)
		if rc != 2 || stdout != "" || !strings.Contains(stderr, `unknown scrape flag "--nope"`) {
			t.Errorf("%v: rc=%d stdout=%q stderr=%q", args, rc, stdout, stderr)
		}
	}
}

func TestFailureHint(t *testing.T) {
	for _, tc := range []struct {
		res      crawl.Result
		rendered bool
		want     string
	}{
		{crawl.Result{Outcome: classify.OutcomeError, Problem: "robots.txt disallowed /r/golang/"}, false, "asks automated readers not to"},
		{crawl.Result{Outcome: classify.OutcomeStop, Problem: "robots_unreachable: /robots.txt returned HTTP 503"}, false, "could not be read"},
		{crawl.Result{Outcome: classify.OutcomeStop, Status: 403}, false, "refused the request"},
		{crawl.Result{Outcome: classify.OutcomeChallenge, Status: 403}, false, "bot check"},
		{crawl.Result{Outcome: classify.OutcomeError, Status: 500}, false, "server error"},
		{crawl.Result{Outcome: classify.OutcomeSkip}, false, "--render"},
		{crawl.Result{Outcome: classify.OutcomeSkip}, true, ""},
		{crawl.Result{Outcome: classify.OutcomeNotFound, Status: 404}, false, ""},
	} {
		if got := failureHint(tc.res, tc.rendered); (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("failureHint(%s, %q, %d) = %q, want %q", tc.res.Outcome, tc.res.Problem, tc.res.Status, got, tc.want)
		}
	}
}

func TestJoinFlagValuesAcceptsBothSpellings(t *testing.T) {
	got := joinFlagValues([]string{"--json", "--query", "two words", "https://example.com", "--max-chars", "--render", "--query"},
		"--query", "--max-chars")
	want := []string{"--json", "--query=two words", "https://example.com", "--max-chars", "--render", "--query"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestWithTitle(t *testing.T) {
	for _, c := range []struct{ title, markdown, want string }{
		{"Example Domain", "Some text.", "# Example Domain\n\nSome text."},
		{"Page | Site", "# Page\n\nText", "# Page\n\nText"},
		{"Page | Site", "Intro\n\n# Page", "Intro\n\n# Page"},
		{"Page", "## Part", "# Page\n\n## Part"},
		{"", "Text", "Text"},
		{"Page", "", ""},
	} {
		if got := withTitle(c.title, c.markdown); got != c.want {
			t.Errorf("withTitle(%q, %q) = %q, want %q", c.title, c.markdown, got, c.want)
		}
	}
}

func TestInitDryRunShowsOnlyOurEntry(t *testing.T) {
	config := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(config, []byte(`{"mcpServers":{"other":{"env":{"API_KEY":"do-not-print"}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	if rc := runInstallMCP([]string{"--config=" + config, "--exe=/bin/edgefetch", "--dry-run"}, &out, &errBuf); rc != 0 {
		t.Fatalf("rc=%d stderr=%q", rc, errBuf.String())
	}
	if got := out.String(); strings.Contains(got, "do-not-print") || !strings.Contains(got, "would add to "+config) || !strings.Contains(got, `"/bin/edgefetch"`) {
		t.Errorf("dry run printed %q", got)
	}
}

func TestThinPageNote(t *testing.T) {
	page := func(markdown string, size int) crawl.Result {
		return crawl.Result{Outcome: classify.OutcomeOK, ContentType: "text/html", Markdown: markdown, Bytes: size}
	}
	fromAdapter := page("# A short record", 90_000)
	fromAdapter.ExtractorID = "some-adapter"
	for _, c := range []struct {
		name     string
		res      crawl.Result
		rendered bool
		want     string
	}{
		{"empty shell", page("", 1700), false, "--render"},
		{"nothing at all", page("", 0), false, ""},
		{"loading text in a large page", page("Loading", 90_000), false, "--render"},
		{"rendered and still empty", page("", 1700), true, "even after"},
		{"short page that is really short", page("Example Domain. For use in documents.", 1256), false, ""},
		{"normal page", page(strings.Repeat("word ", 400), 90_000), false, ""},
		{"short answer of an adapter", fromAdapter, false, ""},
	} {
		if got := thinPageNote(c.res, c.rendered); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
