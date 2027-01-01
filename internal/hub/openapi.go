package hub

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/docs"
	"github.com/bartrumb/edgefetch/v2/internal/agent"
)

const defaultGoOpenAPIOrigin = "https://edgefetch.dev"

var reStrictOpenAPIHost = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*|\[::1\])(?::[1-9]\d{0,4})?$`)

func sanitizeGoOpenAPIOriginWithConfigured(r *http.Request, configuredOrigin string) string {
	if orig := strings.TrimRight(strings.TrimSpace(configuredOrigin), "/"); orig != "" {
		if u, err := url.Parse(orig); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil {
			return u.Scheme + "://" + u.Host
		}
	}
	rawHost := strings.ToLower(strings.TrimSpace(r.Host))
	if rawHost == "" && r.URL != nil {
		rawHost = strings.ToLower(strings.TrimSpace(r.URL.Host))
	}
	if rawHost == "" || !reStrictOpenAPIHost.MatchString(rawHost) {
		return defaultGoOpenAPIOrigin
	}
	hostPart, _, splitErr := net.SplitHostPort(rawHost)
	if splitErr != nil {
		hostPart = rawHost
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if !isLoopbackHostnameOnly(hostPart) {
		return defaultGoOpenAPIOrigin
	}
	u, err := url.Parse(scheme + "://" + rawHost)
	if err != nil || u.Host == "" || u.User != nil {
		return defaultGoOpenAPIOrigin
	}
	return u.Scheme + "://" + u.Host
}

func resolveGoOpenAPIContentType(acceptHeader string) string {
	accept := strings.ToLower(acceptHeader)
	oaIdx := strings.Index(accept, "application/openapi+json")
	if oaIdx >= 0 {
		jsonIdx := strings.Index(accept, "application/json")
		if jsonIdx < 0 || oaIdx < jsonIdx {
			return "application/openapi+json; charset=utf-8"
		}
	}
	return "application/json; charset=utf-8"
}

// cloudflareOnlyPaths are the operations in docs/openapi.json that only the Cloudflare hub serves.
var cloudflareOnlyPaths = []string{"/v1/mcp/catalog", "/v1/mcp/shared"}

const openAPIOriginPlaceholder = "https://origin.invalid"

// hubOpenAPITemplate is docs/openapi.json with this hub's version and operations and a placeholder address.
var hubOpenAPITemplate = sync.OnceValue(func() string {
	var spec map[string]any
	if err := json.Unmarshal(docs.OpenAPI, &spec); err != nil {
		panic("docs/openapi.json: " + err.Error())
	}
	spec["info"].(map[string]any)["version"] = agent.Version
	spec["servers"] = []any{map[string]any{"url": openAPIOriginPlaceholder, "description": "This hub"}}
	paths := spec["paths"].(map[string]any)
	for _, p := range cloudflareOnlyPaths {
		delete(paths, p)
	}
	schemes := spec["components"].(map[string]any)["securitySchemes"].(map[string]any)
	flow := schemes["oauth2Pkce"].(map[string]any)["flows"].(map[string]any)["authorizationCode"].(map[string]any)
	for _, key := range []string{"authorizationUrl", "tokenUrl", "refreshUrl"} {
		flow[key] = strings.Replace(flow[key].(string), defaultGoOpenAPIOrigin, openAPIOriginPlaceholder, 1)
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(spec); err != nil {
		panic("docs/openapi.json: " + err.Error())
	}
	return b.String()
})

func (s *Server) handleOpenAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Accept, Authorization, Content-Type, X-API-Key")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	if r.Method == http.MethodOptions {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD, OPTIONS")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}

	origin := sanitizeGoOpenAPIOriginWithConfigured(r, firstNonEmpty(s.configuredOrigin, s.cfg.PublicOrigin))
	body := strings.ReplaceAll(hubOpenAPITemplate(), openAPIOriginPlaceholder, origin)

	w.Header().Set("Content-Type", resolveGoOpenAPIContentType(r.Header.Get("Accept")))
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("Vary", "Accept")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, body)
	}
}
