package hub

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type openAPIAddresses struct {
	Servers []struct {
		URL string `json:"url"`
	} `json:"servers"`
	Components struct {
		SecuritySchemes struct {
			OAuth2Pkce struct {
				Flows struct {
					AuthorizationCode struct {
						AuthorizationURL string `json:"authorizationUrl"`
						TokenURL         string `json:"tokenUrl"`
						RefreshURL       string `json:"refreshUrl"`
					} `json:"authorizationCode"`
				} `json:"flows"`
			} `json:"oauth2Pkce"`
		} `json:"securitySchemes"`
	} `json:"components"`
}

func getJSONFromHub(t *testing.T, srv *Server, path string, prepare func(*http.Request), out any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://hub.selfhost.example"+path, nil)
	req.Host = "hub.selfhost.example"
	req.RemoteAddr = "127.0.0.1:5555"
	if prepare != nil {
		prepare(req)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		t.Fatalf("GET %s is not JSON: %v", path, err)
	}
}

// The description and the OAuth metadata come from one hub, so a client that reads both must be sent to one address.
func TestOpenAPIOriginMatchesOAuthMetadata(t *testing.T) {
	noEnv := func(string) string { return "" }
	behindTLSProxy := func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") }
	directTLS := func(r *http.Request) { r.TLS = &tls.ConnectionState{} }
	loopback := func(r *http.Request) { r.Host = "127.0.0.1:8080" }
	cases := []struct {
		name       string
		configured string
		trustProxy bool
		prepare    func(*http.Request)
		want       string
	}{
		{"trusted proxy that ends TLS", "", true, behindTLSProxy, "https://hub.selfhost.example"},
		{"untrusted forwarded header", "", false, behindTLSProxy, "http://hub.selfhost.example"},
		{"plain http by name", "", false, nil, "http://hub.selfhost.example"},
		{"direct TLS", "", false, directTLS, "https://hub.selfhost.example"},
		{"loopback", "", false, loopback, "http://127.0.0.1:8080"},
		{"configured origin wins", "HTTPS://Hub.Example.org:443/base/", true, behindTLSProxy, "https://hub.example.org"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := NewServer(Config{
				CallerToken: "caller-secret-token-0123456789ab", Getenv: noEnv, TrustProxy: tc.trustProxy,
				PublicOrigin: tc.configured, SessionSecret: "0123456789abcdef0123456789abcdef0123456789abcdef",
			})
			defer srv.Close()
			var spec openAPIAddresses
			getJSONFromHub(t, srv, "/openapi.json", tc.prepare, &spec)
			var meta struct {
				Issuer        string `json:"issuer"`
				TokenEndpoint string `json:"token_endpoint"`
				AuthEndpoint  string `json:"authorization_endpoint"`
			}
			getJSONFromHub(t, srv, "/.well-known/oauth-authorization-server", tc.prepare, &meta)

			flow := spec.Components.SecuritySchemes.OAuth2Pkce.Flows.AuthorizationCode
			if len(spec.Servers) != 1 || spec.Servers[0].URL != tc.want {
				t.Errorf("servers = %+v, want %q", spec.Servers, tc.want)
			}
			if meta.Issuer != tc.want {
				t.Errorf("OAuth issuer = %q, want %q", meta.Issuer, tc.want)
			}
			if flow.TokenURL != meta.TokenEndpoint || flow.RefreshURL != meta.TokenEndpoint {
				t.Errorf("tokenUrl %q and refreshUrl %q, want the OAuth token endpoint %q", flow.TokenURL, flow.RefreshURL, meta.TokenEndpoint)
			}
			if flow.AuthorizationURL != meta.AuthEndpoint {
				t.Errorf("authorizationUrl = %q, want the OAuth authorization endpoint %q", flow.AuthorizationURL, meta.AuthEndpoint)
			}
		})
	}
}

// A configured origin that is not an origin is dropped at start, so it cannot reach any document the hub writes.
func TestOpenAPIIgnoresConfiguredOriginThatIsNotAnOrigin(t *testing.T) {
	for _, configured := range []string{
		`https://hub.example.org"x`, "https://<script>", "https://hub.example.org:99999", "https://user:pw@hub.example.org", "ftp://hub.example.org",
	} {
		srv := NewServer(Config{CallerToken: "caller-secret-token-0123456789ab", Getenv: func(string) string { return "" }, PublicOrigin: configured})
		var spec openAPIAddresses
		getJSONFromHub(t, srv, "/openapi.json", nil, &spec)
		if len(spec.Servers) != 1 || spec.Servers[0].URL != "http://hub.selfhost.example" {
			t.Errorf("PublicOrigin %q: servers = %+v, want the request's origin", configured, spec.Servers)
		}
		_ = srv.Close()
	}
}

func TestOpenAPIForOriginWritesValidJSON(t *testing.T) {
	for origin, wantServer := range map[string]string{
		"https://hub.example.org": "https://hub.example.org",
		`https://a"b\c<d`:         `https://a"b\c<d`,
		"":                        "/",
	} {
		var spec openAPIAddresses
		if err := json.Unmarshal([]byte(openAPIForOrigin(origin)), &spec); err != nil {
			t.Fatalf("origin %q: not JSON: %v", origin, err)
		}
		if len(spec.Servers) != 1 || spec.Servers[0].URL != wantServer {
			t.Errorf("origin %q: servers = %+v, want %q", origin, spec.Servers, wantServer)
		}
		tokenURL := spec.Components.SecuritySchemes.OAuth2Pkce.Flows.AuthorizationCode.TokenURL
		if tokenURL != origin+"/oauth/token" {
			t.Errorf("origin %q: tokenUrl = %q", origin, tokenURL)
		}
	}
	if strings.Contains(openAPIForOrigin("https://hub.example.org"), publishedOpenAPIOrigin+"/oauth") {
		t.Error("the hub's description still names the published site as its OAuth server")
	}
}
