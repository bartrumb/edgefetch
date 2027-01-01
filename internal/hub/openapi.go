package hub

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/docs"
	"github.com/bartrumb/edgefetch/v2/internal/agent"
)

// publishedOpenAPIOrigin is the address docs/openapi.json is written with. A hub never serves it as its own.
const publishedOpenAPIOrigin = "https://edgefetch.dev"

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
		flow[key] = strings.Replace(flow[key].(string), publishedOpenAPIOrigin, openAPIOriginPlaceholder, 1)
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

// openAPIForOrigin is the hub's description with origin as its address. Callers pass the origin the request was
// resolved to, so the description and the OAuth metadata of one hub name the same address. Without an origin the
// addresses are relative to wherever the description was fetched from.
func openAPIForOrigin(origin string) string {
	tmpl := hubOpenAPITemplate()
	if origin == "" {
		tmpl = strings.ReplaceAll(tmpl, `"`+openAPIOriginPlaceholder+`"`, `"/"`)
		return strings.ReplaceAll(tmpl, openAPIOriginPlaceholder, "")
	}
	quoted, err := json.Marshal(origin)
	if err != nil {
		return openAPIForOrigin("")
	}
	return strings.ReplaceAll(tmpl, openAPIOriginPlaceholder, string(quoted[1:len(quoted)-1]))
}

func (s *Server) handleOpenAPI(w http.ResponseWriter, r *http.Request, origin string) {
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

	body := openAPIForOrigin(origin)

	w.Header().Set("Content-Type", resolveGoOpenAPIContentType(r.Header.Get("Accept")))
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("Vary", "Accept")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, body)
	}
}
