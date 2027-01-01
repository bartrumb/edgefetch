package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func startTestServerMode(t *testing.T, args []string) (baseURL string, shutdown func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan net.Addr, 1)
	done := make(chan int, 1)

	deps := mainDeps{
		getenv:                  func(string) string { return "" },
		unsetenv:                func(string) error { return nil },
		haPath:                  t.TempDir() + "/missing-options.json",
		lockDownSecrets:         func(...string) error { return nil },
		dropRoot:                func() error { return nil },
		verifySecretsUnreadable: func(string) error { return nil },
		onListen:                func(a net.Addr) { ready <- a },
	}

	sr := &serverRun{
		deps:  deps,
		args:  args,
		modes: runtimeModes{server: true},
		hubTr: newHubTransport(),
		log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	go func() {
		done <- sr.run(ctx)
	}()

	var addr net.Addr
	select {
	case addr = <-ready:
	case code := <-done:
		cancel()
		t.Fatalf("serverRun exited early with code %d", code)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("timed out waiting for serverRun to listen")
	}
	return "http://" + addr.String(), func() {
		cancel()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for serverRun to shut down")
		}
	}
}

func testServerClient() *http.Client {
	return &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}
}

func TestServerModeLoopbackEnforcesPortAndBrowserGuards(t *testing.T) {
	baseURL, stop := startTestServerMode(t, []string{"--mode=server", "--addr=127.0.0.1:0"})
	defer stop()

	client := testServerClient()
	defer client.CloseIdleConnections()

	// /healthz returns 200.
	resp, err := client.Get(baseURL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz = %d, want 200", resp.StatusCode)
	}

	post := func(host, origin, sfs, ct string) int {
		req, err := http.NewRequest(http.MethodPost, baseURL+"/fetch", strings.NewReader(`{"requests":[{"id":"1","url":"http://127.0.0.1/x","kind":"feed"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		if host != "" {
			req.Host = host
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if sfs != "" {
			req.Header.Set("Sec-Fetch-Site", sfs)
		}
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		r, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		return r.StatusCode
	}

	if got := post("rebind.site.example:8080", "", "", "application/json"); got != http.StatusForbidden {
		t.Fatalf("non-loopback Host = %d, want 403", got)
	}
	if got := post("127.0.0.1:9", "", "", "application/json"); got != http.StatusForbidden {
		t.Fatalf("mismatched loopback port = %d, want 403", got)
	}
	if got := post("", "https://site.example", "", "application/json"); got != http.StatusForbidden {
		t.Fatalf("cross-origin Origin = %d, want 403", got)
	}
	if got := post("", "", "cross-site", "application/json"); got != http.StatusForbidden {
		t.Fatalf("Sec-Fetch-Site: cross-site = %d, want 403", got)
	}
	if got := post("", "", "", "text/plain"); got != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain POST = %d, want 415", got)
	}
	// Matching bound loopback Host + JSON reaches ValidateCall (400 bad_url on loopback target).
	if got := post("", "", "", "application/json"); got != http.StatusBadRequest {
		t.Fatalf("valid loopback JSON POST = %d, want 400 bad_url", got)
	}
}

func TestServerModeAllowUnauthenticatedSupportsContainerHostAndBlocksBrowserHeaders(t *testing.T) {
	baseURL, stop := startTestServerMode(t, []string{"--mode=server", "--addr=127.0.0.1:0", "--allow-unauthenticated"})
	defer stop()

	client := testServerClient()
	defer client.CloseIdleConnections()

	post := func(host, origin, sfs, ct string) int {
		req, err := http.NewRequest(http.MethodPost, baseURL+"/fetch", strings.NewReader(`{"requests":[{"id":"1","url":"http://127.0.0.1/x","kind":"feed"}]}`))
		if err != nil {
			t.Fatal(err)
		}
		if host != "" {
			req.Host = host
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if sfs != "" {
			req.Header.Set("Sec-Fetch-Site", sfs)
		}
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		r, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		return r.StatusCode
	}

	// Container service Host + JSON reaches call validation.
	if got := post("edgefetch:8080", "", "", "application/json"); got != http.StatusBadRequest {
		t.Fatalf("container Host JSON POST = %d, want 400 bad_url", got)
	}
	// Browser headers remain blocked.
	if got := post("edgefetch:8080", "https://site.example", "", "application/json"); got != http.StatusForbidden {
		t.Fatalf("container Origin POST = %d, want 403", got)
	}
	if got := post("edgefetch:8080", "", "cross-site", "application/json"); got != http.StatusForbidden {
		t.Fatalf("container Sec-Fetch-Site POST = %d, want 403", got)
	}
	if got := post("edgefetch:8080", "", "", "text/plain"); got != http.StatusUnsupportedMediaType {
		t.Fatalf("container text/plain POST = %d, want 415", got)
	}
}

func TestHubRefusesToStartWithPublicOriginThatIsNotAnOrigin(t *testing.T) {
	read := func(value string, hub bool) (*serverRun, bool, string) {
		var logged strings.Builder
		sr := &serverRun{
			deps:  mainDeps{getenv: func(k string) string { return map[string]string{"EDGEFETCH_PUBLIC_ORIGIN": value}[k] }},
			modes: runtimeModes{hub: hub},
			log:   slog.New(slog.NewTextHandler(&logged, nil)),
		}
		return sr, sr.readPublicOrigin(), logged.String()
	}
	for _, bad := range []string{`https://hub.example.org"x`, "https://<script>", "https://hub.example.org:99999", "https://user:pw@hub.example.org", "ftp://hub.example.org", "hub.example.org"} {
		if _, ok, logged := read(bad, true); ok || !strings.Contains(logged, "hub_public_origin_config") {
			t.Errorf("EDGEFETCH_PUBLIC_ORIGIN=%q: accepted=%v log=%q, want a refused start that names the setting", bad, ok, logged)
		}
	}
	for value, want := range map[string]string{
		"":                                    "",
		" HTTPS://Hub.Example.org:443/base/ ": "https://hub.example.org",
		"http://127.0.0.1:8787":               "http://127.0.0.1:8787",
	} {
		if sr, ok, _ := read(value, true); !ok || sr.publicOrigin != want {
			t.Errorf("EDGEFETCH_PUBLIC_ORIGIN=%q: accepted=%v origin=%q, want %q", value, ok, sr.publicOrigin, want)
		}
	}
	if _, ok, _ := read("not an origin", false); !ok {
		t.Error("a crawl server does not use the setting and must not refuse to start over it")
	}
}
