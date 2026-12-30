package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/docformat"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/hub"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/otlp"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/priv"
	"github.com/bartrumb/edgefetch/v2/internal/socks5"
)

type cliDeps struct {
	getenv          func(string) string
	transport       http.RoundTripper
	allow           func(*url.URL) error
	haPath          string
	stdin           io.Reader
	stdinIsTTY      *bool
	updateAPIBase   string
	updateCachePath string
	// proxy is the optional SOCKS5 egress proxy (--proxy= / EDGEFETCH_PROXY_URL); proxyResolved marks it parsed.
	proxy         *socks5.Proxy
	proxyResolved bool
}

func isOneShotCLI(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "version", "--version", "-v",
		"doctor", "--doctor",
		"update",
		"scrape",
		"map",
		"crawl",
		"adapter-where",
		"mcp",
		"init",
		"install-mcp",
		"install-service",
		"keygen-bot-auth",
		"bug-report",
		"serve",
		"desktop",
		"help", "--help", "-h":
		return true
	}
	return isMCPModeFlag(args)
}

// oneShotCommands are the subcommands a person types. suggestCommand picks from them.
var oneShotCommands = []string{
	"scrape", "map", "crawl", "mcp", "init", "serve", "desktop", "doctor", "update", "version", "help",
	"adapter-where", "bug-report", "install-mcp", "install-service", "keygen-bot-auth",
}

// bareURL reports whether arg is a page address, and gives it the https scheme (edgefetch example.com).
func bareURL(arg string) (string, bool) {
	if strings.HasPrefix(arg, "https://") {
		return arg, true
	}
	arg = strings.TrimPrefix(arg, "http://")
	host, _, _ := strings.Cut(arg, "/")
	if u, err := url.Parse("https://" + arg); err != nil || u.Host != host || u.User != nil {
		return "", false
	}
	if dot := strings.LastIndexByte(host, '.'); dot <= 0 || dot == len(host)-1 || strings.ContainsAny(host, " _") {
		return "", false
	}
	return "https://" + arg, true
}

// unknownCommandMessage says that arg is no command and names the one that was probably meant.
func unknownCommandMessage(arg string) string {
	msg := fmt.Sprintf("edgefetch: unknown command %q\n", arg)
	best, distance := "", 3
	for _, c := range oneShotCommands {
		if d := editDistance(strings.ToLower(arg), c); d < distance && d < len(c) {
			best, distance = c, d
		}
	}
	if best != "" {
		msg += fmt.Sprintf("Did you mean \"edgefetch %s\"?\n", best)
	}
	return msg + "Run \"edgefetch help\" to see all commands.\n"
}

// editDistance is the number of single-character edits between a and b.
func editDistance(a, b string) int {
	if len(a) > 32 {
		return len(a)
	}
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		prev := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			prev, row[j] = row[j], min(row[j]+1, row[j-1]+1, prev+cost)
		}
	}
	return row[len(b)]
}

func runOneShotCLI(ctx context.Context, args []string, stdout, stderr io.Writer, deps cliDeps) int {
	var lockPaths []string
	if deps.haPath != "" {
		lockPaths = []string{deps.haPath}
	}
	if err := priv.LockDownSecretPathsStrict(lockPaths...); err != nil {
		_, _ = fmt.Fprintf(stderr, "secret lockdown failed: %v\n", err)
		return 1
	}
	if deps.getenv == nil {
		deps.getenv = os.Getenv
	}
	args, proxyFlag := splitProxyFlag(args)
	if err := deps.resolveProxy(proxyFlag); err != nil {
		_, _ = fmt.Fprintf(stderr, "edgefetch: %v\n", err)
		return 2
	}
	if deps.transport == nil {
		tr := newCrawlTransport(30*time.Second, 2)
		configureOriginHTTPProtocol(tr, originHTTP2Enabled(deps.getenv))
		applyEgressProxy(tr, deps.proxy, false, nil)
		deps.transport = tr
	}
	if deps.allow == nil {
		deps.allow = crawl.PublicHTTPS
	}
	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}
	stdin := deps.stdin
	if stdin == nil {
		stdin = os.Stdin
	}

	if isOneShotSubcommand(args[0]) && wantsSubcommandHelp(args[1:]) {
		// `edgefetch init --help` used to run init (writing agent configs); help must never have side effects.
		printUsage(stdout)
		return 0
	}

	switch args[0] {
	case "help", "--help", "-h":
		printUsage(stdout)
		return 0
	case "version", "--version", "-v":
		return runVersion(args[1:], stdout)
	case "doctor", "--doctor":
		return runDoctor(args[1:], stdout, stderr, deps)
	case "update":
		return runUpdateCLI(ctx, args[1:], stdout, stderr, deps)
	case "scrape":
		return runScrapeCLI(ctx, args[1:], stdout, stderr, deps)
	case "map":
		return runMapCLI(ctx, args[1:], stdout, stderr, deps)
	case "crawl":
		return runCrawlCLI(ctx, args[1:], stdout, stderr, deps)
	case "adapter-where":
		return runAdapterWhereCLI(args[1:], stdout, stderr)
	case "mcp":
		stopUpdateCheck := startOptInMCPUpdateNotice(ctx, stderr, deps)
		defer stopUpdateCheck()
		return runMCPStdio(ctx, stdin, stdout, stderr, deps)
	case "init", "install-mcp":
		return runInstallMCPWithDeps(args[1:], stdin, stdout, stderr, deps)
	case "install-service":
		return runInstallService(args[1:], stdout, stderr)
	case "keygen-bot-auth":
		return runKeygenBotAuth(args[1:], stdout, stderr)
	case "bug-report":
		return runBugReportCLI(ctx, args[1:], stdout, stderr, deps)
	case "serve":
		return runServeModeWithDeps(ctx, args[1:], stdout, stderr, deps)
	case "desktop":
		return runDesktopModeWithDeps(ctx, args[1:], stdout, stderr, deps)
	default:
		if isMCPModeFlag(args) {
			stopUpdateCheck := startOptInMCPUpdateNotice(ctx, stderr, deps)
			defer stopUpdateCheck()
			return runMCPStdio(ctx, stdin, stdout, stderr, deps)
		}
		_, _ = fmt.Fprint(stderr, unknownCommandMessage(args[0]))
		return 2
	}
}

// isOneShotSubcommand reports whether arg names a subcommand dispatched by runOneShotCLI.
func isOneShotSubcommand(arg string) bool {
	switch arg {
	case "doctor", "--doctor", "update", "scrape", "map", "crawl", "adapter-where", "mcp", "init", "install-mcp",
		"install-service", "keygen-bot-auth", "bug-report", "serve", "desktop", "version":
		return true
	}
	return false
}

// wantsSubcommandHelp reports whether a subcommand's arguments ask for help (`-h`, `--help`, `-help`) before any `--`.
func wantsSubcommandHelp(args []string) bool {
	for _, a := range args {
		switch a {
		case "--":
			return false
		case "-h", "--help", "-help":
			return true
		}
	}
	return false
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintf(w, `EdgeFetch %s: read web pages as clean Markdown

Try it:
  edgefetch https://example.com

Commands:
  edgefetch scrape [flags] <url>         Read one page as Markdown, or as JSON with --json
  edgefetch map [flags] <url>            List the pages of a site
  edgefetch crawl [flags] <url>          Read many pages of a site (--out=./pages saves them as files)
  edgefetch init [--agent=all] [--dry-run]
                                         Add EdgeFetch to Claude Code, Claude Desktop, Cursor, Windsurf, Gemini and Codex
  edgefetch mcp                          Run as an MCP server over stdio, without ports or tokens
  edgefetch doctor [--json]              Check what is installed and what is missing
  edgefetch update [--check] [--version vX.Y.Z] [--allow-downgrade]
                                         Update this program after checking its signature
  edgefetch version [--json]             Show the version
  edgefetch adapter-where [--json] <url|name>
                                         Show which site adapter reads a URL
  edgefetch bug-report [--render] [url]  Collect details for a bug report, without secrets

Servers:
  edgefetch serve [--port=3002]          API on this computer only, compatible with Firecrawl /v1 and /v2
  edgefetch desktop [--port=8787]        Setup page for your MCP apps, opened in the browser
  edgefetch --mode=server                API with a token, for other computers
  edgefetch --mode=hub                   Hub that hands out work to nodes, with /v1/scrape and /mcp
  edgefetch --mode=agent                 Node that works for a hub
  edgefetch --mode=hub,agent             Hub and node in one

Scrape Flags:
  --json               Emit structured crawl.Result JSON (status, httptrace timing, llms.txt, markdown)
  --render             Render JavaScript in sandboxed headless Chromium (requires Chromium in PATH)
  --query=<text>       BM25 passage rerank against <text>
  --max-chars=<n>      Truncate output Markdown to <n> characters
  --max-pages=<n>      Read up to <n> pages of a PDF (default 60, at most 500)
  --timeout-ms=<n>     Per-request timeout in milliseconds (default: 30000)

Environment Variables (Agent & MCP Modes):
  EDGEFETCH_HUB_URL       Cloudflare Hub origin or wss:// endpoint (e.g. https://edgefetch.example.com)
  EDGEFETCH_AGENT_TOKEN   Shared secret (>= 24 characters) that the hub knows as AGENT_TOKEN, or under this site's name in AGENT_TOKENS
  EDGEFETCH_SITE_ID       Unique lowercase node identifier (e.g. site-mac-mini-1)
  EDGEFETCH_MAX_JOBS      Jobs an agent runs at once, 1-4 (default 3, less when GOMEMLIMIT is under 384 MiB).
                          Also --max-jobs=<n>. 1 runs jobs one after another.
  EDGEFETCH_CHECK_UPDATES Opt-in (=1) 24h background update notice on stderr in 'edgefetch mcp' (default: off)
  EDGEFETCH_MAX_FEED_BYTES  Largest site feed a node streams to temp disk for its adapters (default 256 MiB, max 1 GiB)
  EDGEFETCH_PROXY_URL     Optional SOCKS5 egress proxy for crawl fetches: socks5://[user:pass@]host:port
                          (local DNS, SSRF-checked) or socks5h://... (proxy resolves DNS). Also --proxy=<url>.

Rendering (any mode):
  --browser=<name>        Installed browser that renders JavaScript pages: auto (default), chrome, chromium, edge,
                          brave, opera or vivaldi. Also EDGEFETCH_BROWSER. A chosen browser that is not installed
                          falls back to auto with a warning. EDGEFETCH_CHROME_BIN=<path> overrides both. Firefox is
                          not supported: rendering uses the Chrome DevTools Protocol.

Diagnostics (any mode):
  --adapter-diagnostics   Log when a site adapter refuses a page or returns no records (JSON lines on stderr).
                          Also EDGEFETCH_ADAPTER_DIAGNOSTICS=1. Default: off.
`, agent.Version)
}

func runVersion(args []string, stdout io.Writer) int {
	chromeBin := browser.FindChromeBinary()
	hasPDF := extract.HasPDFToText()
	caps := []string{"http2-v1", "scrape-v2", "llms-v1"}
	if chromeBin != "" {
		caps = append(caps, "browser-v1", "interact-v1")
	}
	if hasPDF {
		caps = append(caps, "pdf-v1")
	} else {
		caps = append(caps, "pdf-lite-v1")
	}

	if hasFlag(args, "--json") {
		payload := map[string]any{
			"version":      agent.Version,
			"goVersion":    runtime.Version(),
			"os":           runtime.GOOS,
			"arch":         runtime.GOARCH,
			"capabilities": caps,
			"chromium":     chromeBin != "",
			"pdftotext":    hasPDF,
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(payload)
		return 0
	}

	_, _ = fmt.Fprintf(stdout, "edgefetch %s (%s %s/%s) capabilities=%s\n",
		agent.Version, runtime.Version(), runtime.GOOS, runtime.GOARCH, strings.Join(caps, ","))
	return 0
}

type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "ok", "optional", "fail"
	Detail string `json:"detail"`
}

func runDoctor(args []string, stdout, stderr io.Writer, deps cliDeps) int {
	var checks []doctorCheck
	failed := false

	// 1. Verify dial-time SSRF guard invariants.
	ssrfOK := !politeness.IsPublicIP(net.ParseIP("127.0.0.1")) &&
		!politeness.IsPublicIP(net.ParseIP("192.168.1.1")) &&
		!politeness.IsPublicIP(net.ParseIP("100.64.0.1")) &&
		!politeness.IsPublicIP(net.ParseIP("169.254.169.254")) &&
		!politeness.IsPublicIP(net.ParseIP("::ffff:127.0.0.1")) &&
		!politeness.IsPublicIP(net.ParseIP("64:ff9b::7f00:1")) &&
		politeness.IsPublicIP(net.ParseIP("93.184.216.34")) &&
		politeness.IsPublicIP(net.ParseIP("2606:4700:4700::1111"))
	if ssrfOK {
		checks = append(checks, doctorCheck{
			Name:   "ssrf_guard",
			Status: "ok",
			Detail: "Dial-time netip SSRF filter blocks loopback/RFC1918/CGNAT/link-local/NAT64 and permits public unicast",
		})
	} else {
		failed = true
		checks = append(checks, doctorCheck{
			Name:   "ssrf_guard",
			Status: "fail",
			Detail: "politeness.IsPublicIP self-test failed",
		})
	}

	// 2. Verify loopback SSRF CONNECT proxy listener.
	proxy, proxyErr := browser.NewSSRFProxy(crawl.PublicHTTPS, func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("doctor probe")
	})
	if proxyErr != nil {
		failed = true
		checks = append(checks, doctorCheck{
			Name:   "ssrf_connect_proxy",
			Status: "fail",
			Detail: proxyErr.Error(),
		})
	} else {
		addr := proxy.Addr()
		_ = proxy.Close()
		checks = append(checks, doctorCheck{
			Name:   "ssrf_connect_proxy",
			Status: "ok",
			Detail: "Loopback CONNECT proxy bound cleanly on " + addr,
		})
	}

	// 3. Optional headless Chromium binary check.
	if sel := browser.SelectBrowser(); sel.Path != "" {
		detail := sel.Path + " (browser-v1 + interact-v1 enabled)"
		if sel.PreferredMissing {
			detail += "; the chosen browser " + sel.Preferred + " is not installed"
		}
		checks = append(checks, doctorCheck{
			Name:   "chromium",
			Status: "ok",
			Detail: detail,
		})
	} else {
		detail := "not installed (HTTP/1.1 + Markdown + pure-Go PDF active; use ghcr.io/bartrumb/edgefetch-agent:latest for JS rendering)"
		if sel.PreferredMissing {
			detail = "the chosen browser " + sel.Preferred + " is not installed; " + detail
		}
		checks = append(checks, doctorCheck{
			Name:   "chromium",
			Status: "optional",
			Detail: detail,
		})
	}

	// 4. Optional Poppler pdftotext binary check.
	if extract.HasPDFToText() {
		checks = append(checks, doctorCheck{
			Name:   "pdftotext",
			Status: "ok",
			Detail: "poppler pdftotext found in PATH (pdf-v1 layout streaming enabled)",
		})
	} else {
		checks = append(checks, doctorCheck{
			Name:   "pdftotext",
			Status: "optional",
			Detail: "not installed; the built-in PDF reader is used",
		})
	}

	// 5. Optional Hub configuration check when env or HAOS options file is present.
	hasHubEnv := strings.TrimSpace(deps.getenv("EDGEFETCH_HUB_URL")) != "" ||
		strings.TrimSpace(deps.getenv("EDGEFETCH_HUB_URLS")) != "" ||
		strings.TrimSpace(deps.getenv("CRAWLER_HUB_URL")) != "" ||
		strings.TrimSpace(deps.getenv("CRAWLER_HUB_URLS")) != ""
	hasHAFile := false
	if deps.haPath != "" {
		if _, err := os.Stat(deps.haPath); err == nil {
			hasHAFile = true
		}
	}
	if hasHubEnv || hasHAFile {
		addonOpts, hasAddon, addonErr := agent.LoadAddonOptions(deps.haPath)
		if !hasHubEnv && hasHAFile && addonErr == nil && hasAddon && addonOpts.Mode == "hub" {
			if utf8.RuneCountInString(strings.TrimSpace(addonOpts.CallerKey)) < agent.MinTokenLength {
				failed = true
				checks = append(checks, doctorCheck{
					Name:   "hub_config",
					Status: "fail",
					Detail: fmt.Sprintf("caller_key is required in hub mode and must be at least %d characters", agent.MinTokenLength),
				})
			} else if err := crawl.ValidateUserAgent(addonOpts.UserAgent); err != nil {
				failed = true
				checks = append(checks, doctorCheck{
					Name:   "hub_config",
					Status: "fail",
					Detail: err.Error(),
				})
			} else {
				checks = append(checks, doctorCheck{
					Name:   "hub_config",
					Status: "ok",
					Detail: "mode=hub data_dir=/data/hub",
				})
			}
		} else {
			cfg, err := agent.LoadConfigFrom(deps.haPath, deps.getenv)
			if err != nil {
				failed = true
				checks = append(checks, doctorCheck{
					Name:   "agent_config",
					Status: "fail",
					Detail: err.Error(),
				})
			} else {
				checks = append(checks, doctorCheck{
					Name:   "agent_config",
					Status: "ok",
					Detail: fmt.Sprintf("site=%s hub=%s", cfg.SiteID, cfg.HubURL),
				})
			}
		}
	}

	if hasFlag(args, "--json") {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"ok":      !failed,
			"version": agent.Version,
			"checks":  checks,
		})
	} else {
		for _, c := range checks {
			tag := "[OK]      "
			switch c.Status {
			case "optional":
				tag = "[OPTIONAL]"
			case "fail":
				tag = "[FAIL]    "
			}
			_, _ = fmt.Fprintf(stdout, "%s %-20s %s\n", tag, c.Name, c.Detail)
		}
	}

	if failed {
		_, _ = fmt.Fprintln(stderr, "doctor found failing checks")
		return 1
	}
	return 0
}

// cliUserAgent is the configured User-Agent, or the default one when none is set or the setting is not valid.
func cliUserAgent(getenv func(string) string) string {
	ua := firstNonEmpty(getenv("EDGEFETCH_USER_AGENT"), getenv("CRAWLER_USER_AGENT"), crawl.DefaultUserAgent)
	if crawl.ValidateUserAgent(ua) != nil {
		return crawl.DefaultUserAgent
	}
	return ua
}

// joinFlagValues rewrites "--name value" to "--name=value" for the named flags, so that both spellings work. A flag that
// is last, or is followed by another flag, stays as it is.
func joinFlagValues(args []string, names ...string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if slices.Contains(names, args[i]) && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			out = append(out, args[i]+"="+args[i+1])
			i++
			continue
		}
		out = append(out, args[i])
	}
	return out
}

func runScrapeCLI(ctx context.Context, args []string, stdout, stderr io.Writer, deps cliDeps) int {
	args = joinFlagValues(args, "--query", "--max-chars", "--max-pages", "--timeout-ms")
	var (
		jsonOut   bool
		render    bool
		query     string
		maxChars  int
		maxPages  int
		timeoutMs = 30_000
		targetURL string
	)

	for _, a := range args {
		switch {
		case a == "--json":
			jsonOut = true
		case a == "--render":
			render = true
		case strings.HasPrefix(a, "--query="):
			query = strings.TrimSpace(strings.TrimPrefix(a, "--query="))
		case strings.HasPrefix(a, "--max-chars="):
			v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(a, "--max-chars=")))
			if err != nil || v < 0 {
				_, _ = fmt.Fprintf(stderr, "invalid --max-chars value %q\n", a)
				return 2
			}
			maxChars = v
		case strings.HasPrefix(a, "--max-pages="):
			v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(a, "--max-pages=")))
			if err != nil || v < 1 || v > 500 {
				_, _ = fmt.Fprintf(stderr, "invalid --max-pages value %q (1 to 500)\n", a)
				return 2
			}
			maxPages = v
		case strings.HasPrefix(a, "--timeout-ms="):
			v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(a, "--timeout-ms=")))
			if err != nil || v <= 0 {
				_, _ = fmt.Fprintf(stderr, "invalid --timeout-ms value %q\n", a)
				return 2
			}
			timeoutMs = v
		case strings.HasPrefix(a, "-"):
			_, _ = fmt.Fprintf(stderr, "unknown scrape flag %q (try 'edgefetch help')\n", a)
			return 2
		default:
			if targetURL != "" {
				_, _ = fmt.Fprintln(stderr, "scrape accepts exactly one URL")
				return 2
			}
			targetURL = strings.TrimSpace(a)
		}
	}

	if targetURL == "" {
		_, _ = fmt.Fprintln(stderr, "usage: edgefetch scrape [--json] [--render] [--query=...] <https://url>")
		return 2
	}
	targetURL = standaloneScrapeURL(targetURL)

	ua := firstNonEmpty(deps.getenv("EDGEFETCH_USER_AGENT"), deps.getenv("CRAWLER_USER_AGENT"), crawl.DefaultUserAgent)
	if err := crawl.ValidateUserAgent(ua); err != nil {
		_, _ = fmt.Fprintf(stderr, "invalid user_agent: %v\n", err)
		return 2
	}

	silentLog := slog.New(slog.NewJSONHandler(io.Discard, nil))
	crawler := crawl.NewCrawler(deps.transport, deps.allow, ua, silentLog)
	attachBrowserEgress(crawler, deps.proxy)
	otelExp := otel.NewExporterFromEnv(deps.getenv, "edgefetch-cli", agent.Version, newHubTransport())
	crawler.SetOtelExporter(otelExp)
	defer func() { _ = crawler.Close() }()

	kind := classify.KindScrape
	renderMode := "off"
	if render {
		kind = classify.KindRender
		renderMode = "always"
	}

	call := crawl.FetchCall{
		MaxSeconds: (timeoutMs / 1000) + 15,
		Options: crawl.Options{
			TimeoutMs:     timeoutMs,
			Concurrency:   1,
			RespectRobots: crawl.Bool(true),
			DiscoverLlms:  crawl.Bool(true),
		},
		Requests: []crawl.Request{
			{
				ID:              "cli-1",
				URL:             targetURL,
				MaxPages:        maxPages,
				Kind:            kind,
				Formats:         []string{"markdown", "links"},
				OnlyMainContent: crawl.Bool(true),
				DiscoverLlms:    crawl.Bool(true),
				Query:           query,
				RenderMode:      renderMode,
			},
		},
	}

	if code, problem, ok := crawl.ValidateCallWithCrawler(crawler, call, deps.allow); !ok {
		_, _ = fmt.Fprintf(stderr, "%s: %s\n", code, problem)
		return 2
	}

	var traceHdr http.Header
	if otelExp != nil {
		tc := otel.ExtractOrNew(nil)
		traceHdr = http.Header{}
		otel.InjectHeaders(traceHdr, tc, tc.SpanID)
	}
	res, twinOK := crawl.Result{}, false
	var failedTwin *hub.PreFetchTwinDoc
	if !render {
		res, twinOK, failedTwin = tryStandaloneTwinScrape(ctx, "cli-1", targetURL, query, crawler, deps.allow, otelExp)
	}
	if !twinOK {
		reply := crawl.ExecuteCallWithTrace(ctx, crawler, call, traceHdr, silentLog, nil)
		if len(reply.Results) == 0 {
			_, _ = fmt.Fprintln(stderr, "scrape produced no result")
			return 1
		}
		res = reply.Results[0]
	}
	formatStandaloneDataDoc(&res)
	sanitizeStandaloneCrawlResult(&res)
	if !twinOK {
		applyStandaloneAdapterUnavailable(&res, failedTwin)
	}
	if maxChars > 0 && len(res.Markdown) > maxChars {
		sliced, _ := extract.SliceMarkdown(res.Markdown, 0, maxChars)
		res.Markdown = sliced
	}
	isNon2xx := res.Status != 0 && (res.Status < 200 || res.Status >= 300)
	isEmptyMD := res.Outcome == classify.OutcomeOK && !isNon2xx && strings.TrimSpace(res.Markdown) == ""

	if jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		if res.Outcome != classify.OutcomeOK || isNon2xx || isEmptyMD {
			return 1
		}
		return 0
	}

	if res.Outcome != classify.OutcomeOK || isNon2xx || isEmptyMD {
		if isEmptyMD && res.Outcome == classify.OutcomeOK && !isNon2xx {
			_, _ = fmt.Fprintln(stderr, firstNonEmpty(thinPageNote(res, render), "The page has no text."))
			return 1
		}
		msg := res.Problem
		if msg == "" {
			switch {
			case isNon2xx:
				msg = fmt.Sprintf("non_2xx_status status=%d", res.Status)
			case isEmptyMD:
				msg = "empty_content"
			default:
				msg = fmt.Sprintf("outcome=%s status=%d", res.Outcome, res.Status)
			}
		}
		_, _ = fmt.Fprintf(stderr, "scrape failed (%s): %s\n", res.Outcome, msg)
		if hint := failureHint(res, render); hint != "" {
			_, _ = fmt.Fprintln(stderr, hint)
		}
		return 1
	}

	out := withTitle(res.Title, res.Markdown)
	if out == "" {
		out = res.Text
	}
	if out == "" {
		out = res.Body
	}
	thin := thinPageNote(res, render)
	if out = strings.TrimSpace(out); out == "" {
		_, _ = fmt.Fprintln(stderr, firstNonEmpty(thin, "The page has no text."))
		return 1
	}
	_, _ = fmt.Fprintln(stdout, out)
	if thin != "" {
		_, _ = fmt.Fprintln(stderr, "note: "+thin)
	}
	if res.SourceTruncated {
		_, _ = fmt.Fprintf(stderr, "note: the page has %.1f MiB, and only its first %d MiB were read\n", float64(res.Bytes)/(1<<20), extract.MaxHTMLBytes>>20)
	}
	return 0
}

// withTitle puts the page title above Markdown that has no top-level heading, so that plain output names the page.
func withTitle(title, markdown string) string {
	title = extract.SanitizePlainMetadataText(title, 300)
	if title == "" || markdown == "" || strings.Contains("\n"+markdown, "\n# ") {
		return markdown
	}
	return "# " + title + "\n\n" + markdown
}

// thinPageNote says that a web page came with next to no text, as pages do that JavaScript fills in.
func thinPageNote(res crawl.Result, rendered bool) string {
	const fewWords, smallPage = 40, 5000
	words := len(strings.Fields(res.Markdown))
	if res.ExtractorID != "" || !strings.Contains(res.ContentType, "html") || words >= fewWords ||
		res.Bytes == 0 || (words > 0 && res.Bytes < smallPage) {
		return ""
	}
	if rendered {
		return "The page has almost no text, even after its scripts ran."
	}
	return "The page has almost no text without JavaScript. Try again with --render."
}

// failureHint explains in plain words why a page could not be read, and what can be done about it.
func failureHint(res crawl.Result, rendered bool) string {
	switch {
	case strings.Contains(res.Problem, "robots_unreachable"):
		if info := classify.RefineBlockedInfoMap(classify.RefineBlockedMapInput{
			URL:     firstNonEmpty(res.FinalURL, res.URL),
			Outcome: string(res.Outcome),
			Problem: res.Problem,
			Status:  res.Status,
		}); info != nil {
			if sug, _ := info["suggestion"].(string); sug != "" {
				return "The site's robots.txt could not be read: " + sug
			}
		}
		return "The site's robots.txt could not be read, so EdgeFetch does not know whether it may read this page. Try again later."
	case strings.Contains(res.Problem, "robots.txt"):
		return "The site asks automated readers not to read this page, and EdgeFetch follows that. Look for an API or a feed of the site."
	}
	switch res.Outcome {
	case classify.OutcomeChallenge:
		return "The site answered with a bot check. EdgeFetch does not try to get past those. Look for an API or a feed of the site."
	case classify.OutcomeStop:
		return "The site refused the request. EdgeFetch does not try to get around that. Look for an API or a feed of the site."
	case classify.OutcomeRateLimited:
		return "The site asks for fewer requests. Wait a while and try again."
	case classify.OutcomePaymentRequired:
		return "The site wants payment for this page."
	case classify.OutcomeDNSNotFound:
		return "Check the address for a typo."
	case classify.OutcomeError:
		if res.Status >= 500 {
			return "The site answered with a server error. Some sites do that to every automated request, so trying again may not help."
		}
	case classify.OutcomeSkip:
		if !rendered {
			return "The page may need JavaScript. Try again with --render."
		}
	}
	return ""
}

func formatStandaloneDataDoc(res *crawl.Result) {
	if res == nil || res.Outcome != classify.OutcomeOK || strings.TrimSpace(res.Markdown) != "" || res.Body == "" || res.BodyEncoding == "base64" {
		return
	}
	if docformat.LooksLikeHTML(res.Body, res.ContentType) {
		return
	}
	doc := docformat.Render(docformat.Input{
		Body:        res.Body,
		ContentType: res.ContentType,
		URL:         firstNonEmpty(res.FinalURL, res.URL),
	})
	if doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return
	}
	res.Markdown = extract.SanitizeScrapedMarkdown(doc.Markdown)
	res.Title = firstNonEmpty(res.Title, doc.Title)
	res.Description = firstNonEmpty(res.Description, doc.Description)
	if len(res.Links) == 0 && len(doc.Links) > 0 {
		res.Links = doc.Links
	}
}

func sanitizeStandaloneCrawlResult(res *crawl.Result) {
	if res == nil || res.Markdown == "" {
		return
	}
	baseURL := res.FinalURL
	if baseURL == "" {
		baseURL = res.URL
	}
	isRawOriginOrCompanion := res.ContentSource == "origin-markdown" ||
		(res.Llms != nil && res.Llms.UsedCompanionMd) ||
		strings.Contains(strings.ToLower(res.ContentType), "text/plain") ||
		extract.IsRawMarkdownTextReply(baseURL, res.ContentType)
	if !isRawOriginOrCompanion {
		return
	}
	title, description, body := extract.OriginMarkdown(res.Markdown)
	if res.Title == "" {
		res.Title = title
	}
	if res.Description == "" {
		res.Description = description
	}
	res.Markdown = extract.SanitizeMarkdown(body, baseURL)
}

func runKeygenBotAuth(args []string, stdout, stderr io.Writer) int {
	kp, err := botauth.GenerateKeyPair()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "keygen-bot-auth failed: %v\n", err)
		return 1
	}
	if hasFlag(args, "--json") {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(kp)
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "# RFC 9421 Web Bot Auth (Ed25519) Keypair — set BOT_SIGNING_PRIVATE_KEY on your hub\n")
	_, _ = fmt.Fprintf(stdout, "BOT_SIGNING_PRIVATE_KEY=%s\n", kp.PrivateKeySeedB64URL)
	_, _ = fmt.Fprintf(stdout, "BOT_SIGNING_PUBLIC_KEY=%s\n", kp.PublicKeyB64URL)
	_, _ = fmt.Fprintf(stdout, "BOT_KEY_ID=%s\n", kp.KeyID)
	return 0
}

func isSameOrSubdomain(host, base string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	b := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(base)), ".")
	if h == "" || b == "" {
		return false
	}
	return h == b || strings.HasSuffix(h, "."+b)
}

func runMapCLI(ctx context.Context, args []string, stdout, stderr io.Writer, deps cliDeps) int {
	args = joinFlagValues(args, "--search", "--limit")
	var (
		jsonOut         bool
		includeExternal bool
		search          string
		limit           = 100
		targetURL       string
	)
	for _, a := range args {
		switch {
		case a == "--json":
			jsonOut = true
		case a == "--include-external":
			includeExternal = true
		case strings.HasPrefix(a, "--search="):
			search = strings.TrimSpace(strings.TrimPrefix(a, "--search="))
		case strings.HasPrefix(a, "--limit="):
			v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(a, "--limit=")))
			if err != nil || v <= 0 {
				_, _ = fmt.Fprintf(stderr, "invalid --limit value %q\n", a)
				return 2
			}
			limit = v
		case strings.HasPrefix(a, "-"):
			_, _ = fmt.Fprintf(stderr, "unknown map flag %q\n", a)
			return 2
		default:
			if targetURL != "" {
				_, _ = fmt.Fprintln(stderr, "map accepts exactly one URL")
				return 2
			}
			targetURL = strings.TrimSpace(a)
		}
	}
	if targetURL == "" {
		_, _ = fmt.Fprintln(stderr, "usage: edgefetch map [--json] [--include-external] [--search=...] [--limit=100] <https://url>")
		return 2
	}
	if limit > 1000 {
		limit = 1000
	}
	parsedU, err := url.Parse(targetURL)
	if err != nil || deps.allow(parsedU) != nil {
		_, _ = fmt.Fprintf(stderr, "invalid_url: %s\n", targetURL)
		return 2
	}

	ua := cliUserAgent(deps.getenv)
	silentLog := slog.New(slog.NewJSONHandler(io.Discard, nil))
	crawler := crawl.NewCrawler(deps.transport, deps.allow, ua, silentLog)
	attachBrowserEgress(crawler, deps.proxy)
	otelExp := otel.NewExporterFromEnv(deps.getenv, "edgefetch-cli", agent.Version, newHubTransport())
	crawler.SetOtelExporter(otelExp)
	defer func() { _ = crawler.Close() }()

	origin := parsedU.Scheme + "://" + parsedU.Host
	call := crawl.FetchCall{
		MaxSeconds: 30,
		Options:    crawl.Options{Concurrency: 2, IncludeBody: true, RespectRobots: crawl.Bool(true)},
		Requests: []crawl.Request{
			{ID: "llms", URL: origin + "/llms.txt", Kind: classify.KindText, Accept: "text/plain"},
			{ID: "sitemap", URL: origin + "/sitemap.xml", Kind: classify.KindText, Accept: "application/xml"},
			{ID: "home", URL: targetURL, Kind: classify.KindScrape, Formats: []string{"links"}},
		},
	}
	if code, msg, ok := crawl.ValidateCallWithCrawler(crawler, call, deps.allow); !ok {
		_, _ = fmt.Fprintf(stderr, "%s: %s\n", code, msg)
		return 2
	}
	rep := crawl.ExecuteCall(ctx, crawler, call, silentLog)
	seen := map[string]struct{}{}
	links := []string{}
	filterLower := strings.ToLower(search)
	targetHost := parsedU.Hostname()
	addCand := func(cand string) {
		cand = strings.TrimSpace(cand)
		if !strings.HasPrefix(cand, "https://") || len(links) >= limit {
			return
		}
		if !includeExternal {
			cu, err := url.Parse(cand)
			if err != nil || !isSameOrSubdomain(cu.Hostname(), targetHost) {
				return
			}
		}
		if filterLower != "" && !strings.Contains(strings.ToLower(cand), filterLower) {
			return
		}
		if _, exists := seen[cand]; !exists {
			seen[cand] = struct{}{}
			links = append(links, cand)
		}
	}
	for _, r := range rep.Results {
		if r.Outcome != classify.OutcomeOK {
			continue
		}
		for _, l := range r.Links {
			addCand(l)
		}
		for _, m := range reSitemapLocURL.FindAllStringSubmatch(r.Body, 1000) {
			if len(m) > 1 {
				addCand(m[1])
			}
		}
		for _, m := range reMarkdownHTTPURL.FindAllStringSubmatch(r.Body, 1000) {
			if len(m) > 1 {
				addCand(m[1])
			}
		}
	}

	exit := exitFailedUnlessOneOK(rep.Results)
	if exit != 0 {
		_, _ = fmt.Fprintf(stderr, "could not read %s\n", targetURL)
	}
	if jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{"ok": exit == 0, "url": origin, "total": len(links), "links": links})
		return exit
	}
	for _, l := range links {
		_, _ = fmt.Fprintln(stdout, l)
	}
	return exit
}

// exitFailedUnlessOneOK is the exit code of a command that reads several pages: 1 when it could read none of them.
func exitFailedUnlessOneOK(results []crawl.Result) int {
	if slices.ContainsFunc(results, func(r crawl.Result) bool { return r.Outcome == classify.OutcomeOK }) {
		return 0
	}
	return 1
}

func slugifyURLForFilename(rawURL string, idx int) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Sprintf("page-%03d.md", idx)
	}
	clean := strings.Trim(u.Path, "/")
	if clean == "" {
		clean = "index"
	}
	var b strings.Builder
	for _, r := range clean {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > 80 {
		slug = slug[:80]
	}
	if slug == "" {
		slug = fmt.Sprintf("page-%03d", idx)
	}
	return fmt.Sprintf("%03d-%s.md", idx, slug)
}

func runCrawlCLI(ctx context.Context, args []string, stdout, stderr io.Writer, deps cliDeps) int {
	args = joinFlagValues(args, "--limit", "--max-depth", "--out")
	var (
		jsonOut   bool
		render    bool
		limit     = 20
		maxDepth  = 2
		outDir    string
		targetURL string
	)
	for _, a := range args {
		switch {
		case a == "--json":
			jsonOut = true
		case a == "--render":
			render = true
		case strings.HasPrefix(a, "--limit="):
			v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(a, "--limit=")))
			if err != nil || v <= 0 {
				_, _ = fmt.Fprintf(stderr, "invalid --limit value %q\n", a)
				return 2
			}
			limit = v
		case strings.HasPrefix(a, "--max-depth="):
			v, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(a, "--max-depth=")))
			if err != nil || v < 0 {
				_, _ = fmt.Fprintf(stderr, "invalid --max-depth value %q\n", a)
				return 2
			}
			maxDepth = v
		case strings.HasPrefix(a, "--out="):
			outDir = strings.TrimSpace(strings.TrimPrefix(a, "--out="))
		case strings.HasPrefix(a, "-"):
			_, _ = fmt.Fprintf(stderr, "unknown crawl flag %q\n", a)
			return 2
		default:
			if targetURL != "" {
				_, _ = fmt.Fprintln(stderr, "crawl accepts exactly one root URL")
				return 2
			}
			targetURL = strings.TrimSpace(a)
		}
	}
	if targetURL == "" {
		_, _ = fmt.Fprintln(stderr, "usage: edgefetch crawl [--json] [--limit=20] [--max-depth=2] [--out=./pages] [--render] <https://url>")
		return 2
	}
	if limit > 100 {
		limit = 100
	}
	if maxDepth > 5 {
		maxDepth = 5
	}
	rootParsed, err := url.Parse(targetURL)
	if err != nil || deps.allow(rootParsed) != nil {
		_, _ = fmt.Fprintf(stderr, "invalid_url: %s\n", targetURL)
		return 2
	}
	if outDir != "" {
		if mkErr := os.MkdirAll(outDir, 0o755); mkErr != nil {
			_, _ = fmt.Fprintf(stderr, "mkdir %s: %v\n", outDir, mkErr)
			return 1
		}
	}

	ua := cliUserAgent(deps.getenv)
	silentLog := slog.New(slog.NewJSONHandler(io.Discard, nil))
	crawler := crawl.NewCrawler(deps.transport, deps.allow, ua, silentLog)
	attachBrowserEgress(crawler, deps.proxy)
	otelExp := otel.NewExporterFromEnv(deps.getenv, "edgefetch-cli", agent.Version, newHubTransport())
	crawler.SetOtelExporter(otelExp)
	defer func() { _ = crawler.Close() }()

	kind := classify.KindScrape
	renderMode := "off"
	if render {
		kind = classify.KindRender
		renderMode = "always"
	}

	visited := map[string]bool{rootParsed.String(): true}
	frontier := []string{rootParsed.String()}
	pages := []crawl.Result{}

	// Breadth first, in calls of at most 10 pages.
	for depth := 0; depth <= maxDepth && len(frontier) > 0; depth++ {
		var nextFrontier []string
		for len(frontier) > 0 && len(pages) < limit && ctx.Err() == nil {
			n := min(len(frontier), limit-len(pages), 10)
			wave := frontier[:n]
			frontier = frontier[n:]
			reqs := make([]crawl.Request, 0, n)
			for i, u := range wave {
				reqs = append(reqs, crawl.Request{
					ID:              fmt.Sprintf("c-%d-%d", depth, i),
					URL:             u,
					Kind:            kind,
					Formats:         []string{"markdown", "links"},
					OnlyMainContent: crawl.Bool(true),
					RenderMode:      renderMode,
				})
			}
			call := crawl.FetchCall{
				MaxSeconds: 60,
				Options:    crawl.Options{Concurrency: 2, RespectRobots: crawl.Bool(true), PauseMs: 1000, PauseJitterMs: 200},
				Requests:   reqs,
			}
			if code, msg, ok := crawl.ValidateCallWithCrawler(crawler, call, deps.allow); !ok {
				_, _ = fmt.Fprintf(stderr, "%s: %s\n", code, msg)
				break
			}
			rep := crawl.ExecuteCall(ctx, crawler, call, silentLog)
			for _, r := range rep.Results {
				formatStandaloneDataDoc(&r)
				sanitizeStandaloneCrawlResult(&r)
				pages = append(pages, r)
				if r.Outcome != classify.OutcomeOK || (r.Status != 0 && (r.Status < 200 || r.Status >= 300)) {
					continue
				}
				if outDir != "" && r.Markdown != "" {
					fname := filepath.Join(outDir, slugifyURLForFilename(r.URL, len(pages)))
					doc := fmt.Sprintf("---\nurl: %q\ntitle: %q\nstatus: %d\n---\n\n%s\n", r.URL, r.Title, r.Status, strings.TrimSpace(r.Markdown))
					if err := os.WriteFile(fname, []byte(doc), 0o644); err != nil {
						_, _ = fmt.Fprintf(stderr, "write %s: %v\n", fname, err)
						return 1
					}
				}
				if depth == maxDepth {
					continue
				}
				for _, lnk := range r.Links {
					lu, lErr := url.Parse(lnk)
					if lErr != nil || lu.Scheme != "https" || !strings.EqualFold(lu.Hostname(), rootParsed.Hostname()) {
						continue
					}
					lu.Fragment = ""
					if deps.allow(lu) != nil {
						continue
					}
					clean := lu.String()
					if !visited[clean] && len(visited) < limit*3 {
						visited[clean] = true
						nextFrontier = append(nextFrontier, clean)
					}
				}
			}
		}
		frontier = nextFrontier
	}
	exit := exitFailedUnlessOneOK(pages)

	if jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{"ok": exit == 0, "rootUrl": rootParsed.String(), "fetched": len(pages), "pages": pages})
		return exit
	}
	for _, p := range pages {
		_, _ = fmt.Fprintf(stdout, "[%s %d] %s (%d chars)\n", p.Outcome, p.Status, p.URL, len(p.Markdown))
	}
	if outDir != "" {
		_, _ = fmt.Fprintf(stdout, "Saved Markdown pages to %s\n", outDir)
	}
	return exit
}

func sanitizeURLForBugReport(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "<invalid-url>"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func runBugReportCLI(ctx context.Context, args []string, stdout, stderr io.Writer, deps cliDeps) int {
	if bad := findUnknownFlag(args, []string{"--render", "--json"}, nil); bad != "" {
		_, _ = fmt.Fprintf(stderr, "unknown bug-report flag %q (try 'edgefetch help')\n", bad)
		return 2
	}
	wantRender := hasFlag(args, "--render")
	wantJSON := hasFlag(args, "--json")

	targetURL := ""
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			targetURL = strings.TrimSpace(a)
			break
		}
	}

	chromeBin := browser.FindChromeBinary()
	hasPDF := extract.HasPDFToText()
	caps := []string{"http2-v1", "scrape-v2", "llms-v1"}
	if chromeBin != "" {
		caps = append(caps, "browser-v1", "interact-v1")
	}
	if hasPDF {
		caps = append(caps, "pdf-v1")
	} else {
		caps = append(caps, "pdf-lite-v1")
	}

	// Record boolean-only presence of configuration keys without inspecting or printing secret values.
	envKeys := []string{
		"EDGEFETCH_HUB_URL",
		"EDGEFETCH_HUB_URLS",
		"EDGEFETCH_AGENT_TOKEN",
		"EDGEFETCH_SERVER_TOKEN",
		"OTEL_EXPORTER_OTLP_ENDPOINT",
		"EDGEFETCH_OTEL_STDOUT",
	}
	envPresence := make(map[string]string, len(envKeys))
	for _, k := range envKeys {
		if strings.TrimSpace(deps.getenv(k)) != "" {
			envPresence[k] = "set (redacted)"
		} else {
			envPresence[k] = "unset"
		}
	}

	tc := otel.ExtractOrNew(nil)
	traceparent := otel.FormatTraceparent(tc)
	var spans []otel.Span
	var probeSummary map[string]any
	safeTarget := ""

	if targetURL != "" {
		parsed, pErr := url.Parse(targetURL)
		if pErr != nil {
			_, _ = fmt.Fprintf(stderr, "invalid URL: %s\n", crawl.RedactEmbeddedURLs(pErr.Error()))
			return 2
		}
		if aErr := deps.allow(parsed); aErr != nil {
			_, _ = fmt.Fprintf(stderr, "URL rejected by SSRF guard: %s\n", crawl.RedactEmbeddedURLs(aErr.Error()))
			return 2
		}
		safeTarget = sanitizeURLForBugReport(targetURL)

		silentLog := slog.New(slog.NewJSONHandler(io.Discard, nil))
		crawler := crawl.NewCrawler(deps.transport, deps.allow, crawl.DefaultUserAgent, silentLog)
		defer func() { _ = crawler.Close() }()
		attachBrowserEgress(crawler, deps.proxy)

		kind := classify.KindScrape
		renderMode := "auto"
		if wantRender {
			kind = classify.KindRender
			renderMode = "always"
		}

		spanStart := time.Now()
		rep := crawl.ExecuteCall(ctx, crawler, crawl.FetchCall{
			MaxSeconds: 45,
			Options:    crawl.Options{Concurrency: 1, RespectRobots: crawl.Bool(true), TimeoutMs: 30000},
			Requests: []crawl.Request{
				{
					ID:              "bug-report-1",
					URL:             targetURL,
					Kind:            kind,
					Formats:         []string{"markdown"},
					OnlyMainContent: crawl.Bool(true),
					RenderMode:      renderMode,
				},
			},
		}, silentLog)
		spanEnd := time.Now()

		if len(rep.Results) > 0 {
			r := rep.Results[0]
			wafVendor := ""
			if r.WAF != nil {
				wafVendor = r.WAF.Vendor
			}
			attrs := map[string]any{
				"url.full":                  safeTarget,
				"http.response.status_code": r.Status,
				"edgefetch.kind":            string(r.Kind),
				"edgefetch.outcome":         string(r.Outcome),
				"edgefetch.rendered":        r.Rendered,
				"edgefetch.bytes":           r.Bytes,
				"edgefetch.markdown_chars":  len(r.Markdown),
				"edgefetch.dns_ms":          r.Timing.DNSMs,
				"edgefetch.connect_ms":      r.Timing.ConnectMs,
				"edgefetch.tls_ms":          r.Timing.TLSMs,
				"edgefetch.ttfb_ms":         r.Timing.TTFBMs,
				"edgefetch.robots_ms":       r.Timing.RobotsMs,
				"edgefetch.duration_ms":     r.DurationMs,
				"network.protocol.name":     r.Timing.Proto,
			}
			if wafVendor != "" {
				attrs["edgefetch.waf.vendor"] = wafVendor
			}
			safeProblem := crawl.RedactEmbeddedURLs(r.Problem)
			spans = append(spans, otel.Span{
				TraceID:      tc.TraceID,
				SpanID:       tc.SpanID,
				Name:         "edgefetch.bug_report.scrape",
				Kind:         3,
				Start:        spanStart,
				End:          spanEnd,
				StatusOK:     r.Outcome == classify.OutcomeOK,
				ErrorMessage: safeProblem,
				Attributes:   attrs,
			})
			probeSummary = map[string]any{
				"sanitizedUrl":  safeTarget,
				"outcome":       r.Outcome,
				"status":        r.Status,
				"contentType":   r.ContentType,
				"rendered":      r.Rendered,
				"bytes":         r.Bytes,
				"markdownChars": len(r.Markdown),
				"wafVendor":     wafVendor,
				"problem":       safeProblem,
				"timing": map[string]any{
					"dnsMs":      r.Timing.DNSMs,
					"connectMs":  r.Timing.ConnectMs,
					"tlsMs":      r.Timing.TLSMs,
					"ttfbMs":     r.Timing.TTFBMs,
					"robotsMs":   r.Timing.RobotsMs,
					"durationMs": r.DurationMs,
					"proto":      r.Timing.Proto,
					"reused":     r.Timing.Reused,
				},
			}
		}
	} else {
		now := time.Now()
		spans = append(spans, otel.Span{
			TraceID:  tc.TraceID,
			SpanID:   tc.SpanID,
			Name:     "edgefetch.bug_report.environment",
			Kind:     1,
			Start:    now,
			End:      now,
			StatusOK: true,
			Attributes: map[string]any{
				"host.os":   runtime.GOOS,
				"host.arch": runtime.GOARCH,
			},
		})
	}

	for i := range spans {
		spans[i] = otlp.Redact(spans[i])
	}
	otlpBytes, _ := otlp.Body("edgefetch-cli", agent.Version, spans)
	var prettyOTLP any
	_ = json.Unmarshal(otlpBytes, &prettyOTLP)
	prettyOTLPBytes, _ := json.MarshalIndent(prettyOTLP, "", "  ")

	if wantJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"version":      agent.Version,
			"goVersion":    runtime.Version(),
			"os":           runtime.GOOS,
			"arch":         runtime.GOARCH,
			"capabilities": caps,
			"traceparent":  traceparent,
			"envPresence":  envPresence,
			"probe":        probeSummary,
			"otlp":         prettyOTLP,
		})
		return 0
	}

	_, _ = fmt.Fprintf(stdout, "### EdgeFetch Diagnostic Bundle (Sanitized — Safe for Public GitHub Issues)\n\n")
	_, _ = fmt.Fprintf(stdout, "- **Version:** `v%s` (`%s` `%s/%s`)\n", agent.Version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
	_, _ = fmt.Fprintf(stdout, "- **Capabilities:** `%s`\n", strings.Join(caps, ", "))
	_, _ = fmt.Fprintf(stdout, "- **W3C Traceparent:** `%s`\n", traceparent)
	_, _ = fmt.Fprintf(stdout, "- **Config Presence (values redacted):** `HUB_URL=%s`, `AGENT_TOKEN=%s`, `OTEL_ENDPOINT=%s`\n",
		envPresence["EDGEFETCH_HUB_URL"], envPresence["EDGEFETCH_AGENT_TOKEN"], envPresence["OTEL_EXPORTER_OTLP_ENDPOINT"])
	if probeSummary != nil {
		probeJSON, _ := json.MarshalIndent(probeSummary, "", "  ")
		_, _ = fmt.Fprintf(stdout, "\n#### Sanitized Probe Summary (`%s`)\n```json\n%s\n```\n", safeTarget, string(probeJSON))
	}
	_, _ = fmt.Fprintf(stdout, "\n<details>\n<summary>OpenTelemetry OTLP/JSON Trace Span (Sanitized)</summary>\n\n```json\n%s\n```\n</details>\n", string(prettyOTLPBytes))
	return 0
}

func runAdapterWhereCLI(args []string, stdout, stderr io.Writer) int {
	wantJSON := false
	repoRoot := ""
	var allowPageKey *bool
	target := ""

	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json":
			wantJSON = true
		case a == "--no-page-key":
			f := false
			allowPageKey = &f
		case strings.HasPrefix(a, "--repo-root="):
			repoRoot = strings.TrimSpace(strings.TrimPrefix(a, "--repo-root="))
		case a == "--repo-root" && i+1 < len(args):
			i++
			repoRoot = strings.TrimSpace(args[i])
		case strings.HasPrefix(a, "-"):
			_, _ = fmt.Fprintf(stderr, "adapter-where: unknown flag %q\n", a)
			return 2
		default:
			if target == "" {
				target = a
			} else {
				_, _ = fmt.Fprintf(stderr, "adapter-where: unexpected extra argument %q\n", a)
				return 2
			}
		}
	}

	if strings.TrimSpace(target) == "" {
		_, _ = fmt.Fprintln(stderr, "usage: edgefetch adapter-where [--json] [--no-page-key] [--repo-root=<dir>] <https://url | adapter-id | formatter-name>")
		return 2
	}

	rep, err := extract.WhereAdapter(target, extract.AdapterWhereOptions{
		AllowPageKeyTwins: allowPageKey,
		RepoRoot:          repoRoot,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "adapter-where: %v\n", err)
		return 1
	}

	if wantJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		return 0
	}

	_, _ = io.WriteString(stdout, extract.FormatAdapterWhereText(rep))
	return 0
}
