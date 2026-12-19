package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/hubpages"
)

var pngMagic = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

func TestGoHubFaviconRoutesArePublicPNGs(t *testing.T) {
	srv := NewServer(Config{
		CallerToken: "caller-secret-token-0123456789ab",
		AgentToken:  "agent-shared-token-0123456789abc",
	})
	defer srv.Close()
	ts := httptest.NewServer(srv)
	defer ts.Close()

	if len(faviconPNG) == 0 || len(faviconPNG) > 4096 || len(appleTouchIconPNG) == 0 || len(appleTouchIconPNG) > 16384 {
		t.Fatalf("embedded icons must be non-empty and small: favicon=%d apple=%d", len(faviconPNG), len(appleTouchIconPNG))
	}

	for path, want := range map[string][]byte{
		"/favicon.ico":          faviconPNG,
		"/favicon.png":          faviconPNG,
		"/apple-touch-icon.png": appleTouchIconPNG,
	} {
		// No Authorization header: icon routes sit before the caller-token gate.
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status %d", path, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
			t.Fatalf("GET %s: content-type %q", path, ct)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "public, max-age=86400" {
			t.Fatalf("GET %s: cache-control %q", path, cc)
		}
		if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("GET %s: missing nosniff security header", path)
		}
		if !bytes.HasPrefix(body, pngMagic) || !bytes.Equal(body, want) {
			t.Fatalf("GET %s: body is not the embedded PNG (%d bytes)", path, len(body))
		}
		if cl := resp.Header.Get("Content-Length"); cl != strconv.Itoa(len(want)) {
			t.Fatalf("GET %s: content-length %q", path, cl)
		}

		head, err := http.Head(ts.URL + path)
		if err != nil {
			t.Fatalf("HEAD %s: %v", path, err)
		}
		hb, _ := io.ReadAll(head.Body)
		_ = head.Body.Close()
		if head.StatusCode != http.StatusOK || head.Header.Get("Content-Type") != "image/png" || len(hb) != 0 {
			t.Fatalf("HEAD %s: status %d ct %q body %d", path, head.StatusCode, head.Header.Get("Content-Type"), len(hb))
		}
	}

	// Non-GET/HEAD methods and neighbouring paths stay behind the normal auth gate.
	post, err := http.Post(ts.URL+"/favicon.ico", "text/plain", strings.NewReader("x"))
	if err != nil {
		t.Fatalf("POST /favicon.ico: %v", err)
	}
	_ = post.Body.Close()
	if post.StatusCode != http.StatusUnauthorized {
		t.Fatalf("POST /favicon.ico must not be public, got %d", post.StatusCode)
	}
	gif, err := http.Get(ts.URL + "/favicon.gif")
	if err != nil {
		t.Fatalf("GET /favicon.gif: %v", err)
	}
	_ = gif.Body.Close()
	if gif.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /favicon.gif must not be public, got %d", gif.StatusCode)
	}
}

func TestGoHubHTMLPagesLinkFavicon(t *testing.T) {
	for _, want := range []string{
		`<link rel="icon" type="image/png" href="/favicon.png">`,
		`<link rel="apple-touch-icon" href="/apple-touch-icon.png">`,
	} {
		if !strings.Contains(hubpages.Login(hubpages.LoginParams{}), want) {
			t.Fatalf("sign-in page missing %s", want)
		}
	}

	// Tokenless desktop launchpad (GET /).
	srv := NewServer(Config{AgentToken: "agent-shared-token-0123456789abc"})
	defer srv.Close()
	rec := httptest.NewRecorder()
	srv.serveDesktopLaunchpad(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8787/", nil))
	html := rec.Body.String()
	if !strings.Contains(html, `<link rel="icon" type="image/png" href="/favicon.png">`) ||
		!strings.Contains(html, `<link rel="apple-touch-icon" href="/apple-touch-icon.png">`) {
		t.Fatalf("launchpad must link both icons:\n%s", html[:min(len(html), 600)])
	}
}

func TestGoHubMCPServerInfoIcons(t *testing.T) {
	srv := NewServer(Config{
		CallerToken: "caller-secret-token-0123456789ab",
		AgentToken:  "agent-shared-token-0123456789abc",
	})
	defer srv.Close()
	ts := httptest.NewServer(srv)
	defer ts.Close()

	call := func(method string, params map[string]any, hdr map[string]string) map[string]any {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer caller-secret-token-0123456789ab")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out struct {
			Result map[string]any `json:"result"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || out.Result == nil {
			t.Fatalf("%s: status %d, bad body %s", method, resp.StatusCode, raw)
		}
		return out.Result
	}
	wantIcons := []any{map[string]any{"src": ts.URL + "/favicon.png", "mimeType": "image/png", "sizes": []any{"32x32"}}}

	modern := call("initialize", map[string]any{"protocolVersion": "2026-07-28"}, nil)
	info, _ := modern["serverInfo"].(map[string]any)
	if !reflect.DeepEqual(info["icons"], wantIcons) {
		t.Fatalf("2026-07-28 initialize serverInfo.icons = %#v, want %#v", info["icons"], wantIcons)
	}

	legacy := call("initialize", map[string]any{"protocolVersion": "2025-06-18"}, nil)
	linfo, _ := legacy["serverInfo"].(map[string]any)
	if _, has := linfo["icons"]; has || linfo["name"] != "edgefetch-go-hub" {
		t.Fatalf("2025-06-18 initialize must keep the pre-icons serverInfo shape, got %#v", linfo)
	}

	disc := call("server/discover", map[string]any{}, nil)
	meta, _ := disc["_meta"].(map[string]any)
	dinfo, _ := meta["io.modelcontextprotocol/serverInfo"].(map[string]any)
	if !reflect.DeepEqual(dinfo["icons"], wantIcons) {
		t.Fatalf("server/discover serverInfo.icons = %#v, want %#v", dinfo["icons"], wantIcons)
	}

	if got := mcpServerInfo("", true); got["icons"] != nil {
		t.Fatalf("no origin must mean no icons, got %#v", got)
	}
}
