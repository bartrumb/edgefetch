package socks5_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/socks5"
	"github.com/bartrumb/edgefetch/v2/internal/socks5/socks5test"
)

const (
	testUser = "proxyuser-7f3a"
	testPass = "s3cr3t-Pa55word-91c2"
)

// allowAll is a TargetControl that lets loopback test origins through, so relay mechanics can be tested apart
// from the SSRF policy (which has its own tests below with the default RejectNonPublicPeer).
func allowAll(string, string, syscall.RawConn) error { return nil }

func mustParse(t *testing.T, raw string) *socks5.Proxy {
	t.Helper()
	p, err := socks5.Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return p
}

func originServer(t *testing.T) (*httptest.Server, int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello via "+r.Host)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	return srv, port
}

func get(t *testing.T, d *socks5.Dialer, rawURL string) (string, error) {
	t.Helper()
	tr := &http.Transport{Proxy: nil, DialContext: d.DialContext, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

func TestParse(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw, addr, scheme string
		remote, auth      bool
	}{
		{"socks5://proxy.lan:1081", "proxy.lan:1081", "socks5", false, false},
		{"SOCKS5H://proxy.lan", "proxy.lan:1080", "socks5h", true, false},
		{"socks5h://u:p@127.0.0.1:9050/", "127.0.0.1:9050", "socks5h", true, true},
		{"socks5://u@[::1]:1080", "[::1]:1080", "socks5", false, true},
		{"  socks5://10.0.0.2:1080  ", "10.0.0.2:1080", "socks5", false, false},
	}
	for _, tc := range cases {
		p := mustParse(t, tc.raw)
		if p.Addr() != tc.addr || p.Scheme() != tc.scheme || p.RemoteDNS() != tc.remote || p.HasAuth() != tc.auth {
			t.Errorf("Parse(%q) = addr %q scheme %q remote %v auth %v", tc.raw, p.Addr(), p.Scheme(), p.RemoteDNS(), p.HasAuth())
		}
	}

	long := strings.Repeat("x", 256)
	for _, bad := range []string{
		"",
		"proxy.lan:1080",
		"http://" + testUser + ":" + testPass + "@proxy.lan:8080",
		"https://proxy.lan",
		"socks4://proxy.lan",
		"socks5://" + testUser + ":" + testPass + "@proxy.lan:99999",
		"socks5://" + testUser + ":" + testPass + "@proxy.lan:",
		"socks5://" + testUser + ":" + testPass + "@proxy.lan:1080/path",
		"socks5://" + testUser + ":" + testPass + "@proxy.lan:1080?x=1",
		"socks5://" + testUser + ":" + testPass + "@proxy.lan:1080#frag",
		"socks5://" + testUser + ":" + testPass + "@:1080",
		"socks5://:" + testPass + "@proxy.lan:1080",
		"socks5://" + long + ":" + testPass + "@proxy.lan",
		"socks5://" + testUser + ":" + testPass + "@proxy lan:1080",
		"socks5://" + testUser + ":" + testPass + "%zz@proxy.lan",
	} {
		_, err := socks5.Parse(bad)
		if err == nil {
			t.Errorf("Parse(%q) accepted an invalid proxy URL", bad)
			continue
		}
		if strings.Contains(err.Error(), testPass) || strings.Contains(err.Error(), testUser) {
			t.Errorf("SECURITY: Parse error leaks credentials: %v", err)
		}
	}
}

func TestCredentialRedaction(t *testing.T) {
	t.Parallel()
	p := mustParse(t, "socks5h://"+testUser+":"+testPass+"@proxy.lan:1080")
	if got, want := p.Redacted(), "socks5h://***:***@proxy.lan:1080"; got != want {
		t.Fatalf("Redacted() = %q, want %q", got, want)
	}
	var logBuf bytes.Buffer
	slog.New(slog.NewJSONHandler(&logBuf, nil)).Info("cfg", slog.Any("proxy", p), slog.Any("value", *p))
	rendered := []string{
		p.String(),
		fmt.Sprint(p), fmt.Sprintf("%v|%+v|%#v|%s", p, p, p, p),
		fmt.Sprintf("%v|%+v|%#v|%s", *p, *p, *p, *p),
		fmt.Errorf("wrapped: %v", p).Error(),
		logBuf.String(),
	}
	for _, s := range rendered {
		if strings.Contains(s, testPass) || strings.Contains(s, testUser) {
			t.Fatalf("SECURITY: credentials leaked in %q", s)
		}
		if !strings.Contains(s, "proxy.lan:1080") {
			t.Fatalf("redacted form lost the proxy address: %q", s)
		}
	}
}

func TestConnectLocalDNSSendsCheckedIP(t *testing.T) {
	t.Parallel()
	srv := &socks5test.Server{}
	srv.Start(t)
	_, port := originServer(t)
	lookups := 0
	d := socks5.NewDialer(mustParse(t, "socks5://"+srv.Addr()), socks5.Options{
		TargetControl: allowAll,
		LookupNetIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
			lookups++
			if host != "origin.example" {
				return nil, fmt.Errorf("unexpected lookup %q", host)
			}
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
	})
	body, err := get(t, d, "http://origin.example:"+strconv.Itoa(port)+"/")
	if err != nil {
		t.Fatalf("GET through proxy: %v", err)
	}
	if !strings.Contains(body, "hello via origin.example") {
		t.Fatalf("unexpected body %q (Host header must keep the original name)", body)
	}
	reqs := srv.Requests()
	if lookups != 1 || len(reqs) != 1 || reqs[0].Domain || reqs[0].Host != "127.0.0.1" || reqs[0].Port != port {
		t.Fatalf("socks5 must resolve locally and CONNECT to the checked IP; lookups=%d requests=%+v", lookups, reqs)
	}
}

func TestConnectRemoteDNSSendsHostname(t *testing.T) {
	t.Parallel()
	srv := &socks5test.Server{Hosts: map[string]string{"origin.example": "127.0.0.1"}}
	srv.Start(t)
	_, port := originServer(t)
	d := socks5.NewDialer(mustParse(t, "socks5h://"+srv.Addr()), socks5.Options{
		TargetControl: allowAll,
		LookupNetIP: func(context.Context, string, string) ([]netip.Addr, error) {
			t.Error("socks5h must never resolve target hostnames locally")
			return nil, errors.New("no local DNS")
		},
	})
	body, err := get(t, d, "http://origin.example:"+strconv.Itoa(port)+"/")
	if err != nil {
		t.Fatalf("GET through socks5h proxy: %v", err)
	}
	if !strings.Contains(body, "hello via origin.example") {
		t.Fatalf("unexpected body %q", body)
	}
	reqs := srv.Requests()
	if len(reqs) != 1 || !reqs[0].Domain || reqs[0].Host != "origin.example" {
		t.Fatalf("socks5h must send ATYP DOMAINNAME; got %+v", reqs)
	}
}

func TestUsernamePasswordAuth(t *testing.T) {
	t.Parallel()
	srv := &socks5test.Server{User: testUser, Pass: testPass}
	srv.Start(t)
	_, port := originServer(t)
	target := "http://127.0.0.1:" + strconv.Itoa(port) + "/"

	ok := socks5.NewDialer(mustParse(t, "socks5://"+testUser+":"+testPass+"@"+srv.Addr()), socks5.Options{TargetControl: allowAll})
	if _, err := get(t, ok, target); err != nil {
		t.Fatalf("authenticated GET: %v", err)
	}

	wrong := socks5.NewDialer(mustParse(t, "socks5://"+testUser+":wrong-"+testPass+"@"+srv.Addr()), socks5.Options{TargetControl: allowAll})
	_, err := get(t, wrong, target)
	if err == nil || !strings.Contains(err.Error(), "proxy authentication failed") {
		t.Fatalf("wrong password: want authentication failure, got %v", err)
	}
	if strings.Contains(err.Error(), testPass) || strings.Contains(err.Error(), testUser) {
		t.Fatalf("SECURITY: auth error leaks credentials: %v", err)
	}
	if srv.AuthFailures() != 1 {
		t.Fatalf("server saw %d auth failures, want 1", srv.AuthFailures())
	}

	anon := socks5.NewDialer(mustParse(t, "socks5://"+srv.Addr()), socks5.Options{TargetControl: allowAll})
	if _, err := get(t, anon, target); err == nil || !strings.Contains(err.Error(), "requires authentication") {
		t.Fatalf("missing credentials: want 'requires authentication', got %v", err)
	}
}

// TestSSRFRejectsPrivateTargetsBeforeProxy checks the default public-only policy: no private, loopback, link-local
// or metadata target is ever handed to the proxy, while the proxy itself is on loopback and still reachable.
func TestSSRFRejectsPrivateTargetsBeforeProxy(t *testing.T) {
	t.Parallel()
	srv := &socks5test.Server{Reply: 0x05} // never relay; only record what was requested
	srv.Start(t)

	resolveTo := map[string][]string{
		"rebind.example":   {"127.0.0.1"},
		"lan.example":      {"192.168.1.10", "10.0.0.5"},
		"metadata.example": {"169.254.169.254"},
		"v6.example":       {"::1", "fd00::1"},
		"mapped.example":   {"::ffff:127.0.0.1"},
		"mixed.example":    {"10.0.0.1", "93.184.215.14"},
	}
	lookup := func(_ context.Context, _, host string) ([]netip.Addr, error) {
		var out []netip.Addr
		for _, s := range resolveTo[host] {
			out = append(out, netip.MustParseAddr(s))
		}
		return out, nil
	}
	strict := socks5.NewDialer(mustParse(t, "socks5://"+srv.Addr()), socks5.Options{LookupNetIP: lookup})
	strictRemote := socks5.NewDialer(mustParse(t, "socks5h://"+srv.Addr()), socks5.Options{LookupNetIP: lookup})
	ctx := context.Background()

	for _, target := range []string{
		"rebind.example:443", "lan.example:443", "metadata.example:80", "v6.example:443", "mapped.example:443",
		"127.0.0.1:443", "10.1.2.3:443", "[::1]:443", "169.254.169.254:80", "[::ffff:192.168.0.1]:443", "0.0.0.0:443",
	} {
		if _, err := strict.DialContext(ctx, "tcp", target); !errors.Is(err, politeness.ErrNonPublicPeer) {
			t.Errorf("socks5 %s: want ErrNonPublicPeer, got %v", target, err)
		}
	}
	for _, target := range []string{"127.0.0.1:443", "[fd00::1]:443", "169.254.169.254:80", "100.64.0.1:443"} {
		if _, err := strictRemote.DialContext(ctx, "tcp", target); !errors.Is(err, politeness.ErrNonPublicPeer) {
			t.Errorf("socks5h IP literal %s: want ErrNonPublicPeer, got %v", target, err)
		}
	}
	for _, target := range []string{
		"localhost:443", "printer.local:443", "metadata.google.internal:80", "router.home.arpa:443",
		"intranet:443", "app.localhost:443", "nas.lan:443",
	} {
		if _, err := strictRemote.DialContext(ctx, "tcp", target); !errors.Is(err, socks5.ErrLocalHostname) {
			t.Errorf("socks5h %s: want ErrLocalHostname, got %v", target, err)
		}
	}
	if n := srv.Accepts(); n != 0 {
		t.Fatalf("SECURITY: %d connection(s) reached the proxy for rejected targets: %+v", n, srv.Requests())
	}

	// A hostname with mixed answers is tunnelled to the public address only.
	if _, err := strict.DialContext(ctx, "tcp", "mixed.example:443"); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("mixed.example: want the proxy's refusal, got %v", err)
	}
	reqs := srv.Requests()
	if len(reqs) != 1 || reqs[0].Domain || reqs[0].Host != "93.184.215.14" {
		t.Fatalf("SECURITY: mixed resolution must send only the public IP; got %+v", reqs)
	}
}

func TestRefusesTunnelToProxyItself(t *testing.T) {
	t.Parallel()
	srv := &socks5test.Server{}
	srv.Start(t)
	d := socks5.NewDialer(mustParse(t, "socks5h://"+srv.Addr()), socks5.Options{TargetControl: allowAll})
	if _, err := d.DialContext(context.Background(), "tcp", srv.Addr()); err == nil || !strings.Contains(err.Error(), "proxy's own address") {
		t.Fatalf("want refusal to tunnel to the proxy itself, got %v", err)
	}
	if srv.Accepts() != 0 {
		t.Fatal("proxy must not be contacted")
	}
}

func TestProxyReplyAndProtocolErrors(t *testing.T) {
	t.Parallel()
	srv := &socks5test.Server{Reply: 0x02}
	srv.Start(t)
	d := socks5.NewDialer(mustParse(t, "socks5://"+srv.Addr()), socks5.Options{TargetControl: allowAll})
	if _, err := d.DialContext(context.Background(), "tcp", "93.184.215.14:443"); err == nil || !strings.Contains(err.Error(), "not allowed by ruleset") {
		t.Fatalf("want ruleset refusal, got %v", err)
	}
	if _, err := d.DialContext(context.Background(), "udp", "93.184.215.14:53"); err == nil {
		t.Fatal("udp must be refused")
	}
	if _, err := d.DialContext(context.Background(), "tcp", "93.184.215.14:0"); err == nil {
		t.Fatal("port 0 must be refused")
	}
}

func TestHandshakeHonoursTimeoutAndCancel(t *testing.T) {
	t.Parallel()
	srv := &socks5test.Server{Stall: true}
	srv.Start(t)
	d := socks5.NewDialer(mustParse(t, "socks5://"+srv.Addr()), socks5.Options{TargetControl: allowAll, HandshakeTimeout: 150 * time.Millisecond})
	start := time.Now()
	_, err := d.DialContext(context.Background(), "tcp", "93.184.215.14:443")
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("want handshake timeout, got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("handshake timeout not enforced")
	}

	slow := socks5.NewDialer(mustParse(t, "socks5://"+srv.Addr()), socks5.Options{TargetControl: allowAll, HandshakeTimeout: time.Minute})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := slow.DialContext(ctx, "tcp", "93.184.215.14:443"); !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}
