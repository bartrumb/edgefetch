package hub

import (
	_ "embed"
	"net/http"
	"strconv"
)

// EdgeFetch raven brand icons, served unauthenticated by `edgefetch --mode=hub` so browsers (admin pages,
// launchpad) and MCP clients (serverInfo.icons) can render them. assets/*.png is the single source of truth:
// the Cloudflare Worker's hub/src/favicon-assets.ts is generated from these exact bytes by
// hub/scripts/generate-favicon-assets.mjs, and a hub test pins the two copies together.
var (
	//go:embed assets/favicon-32.png
	faviconPNG []byte
	//go:embed assets/apple-touch-icon-180.png
	appleTouchIconPNG []byte
)

// faviconCacheControl lets browsers keep the icon for a day without making a rotated icon stick forever.
const faviconCacheControl = "public, max-age=86400"

// faviconForPath returns the icon bytes for a public icon path, or nil when the path is not an icon route.
// /favicon.ico is served as PNG bytes (every current browser accepts a PNG favicon at that path).
func faviconForPath(path string) []byte {
	switch path {
	case "/favicon.ico", "/favicon.png":
		return faviconPNG
	case "/apple-touch-icon.png":
		return appleTouchIconPNG
	}
	return nil
}

func serveFavicon(w http.ResponseWriter, r *http.Request, body []byte) {
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("Cache-Control", faviconCacheControl)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}
