package identity

// BuiltinIdentities returns a small set of internally-consistent identity profiles (User-Agent ↔
// platform ↔ TLS-profile name) for opt-in evasion rotation. Each is a real browser string; the
// platform and TLS profile are kept consistent with the UA so a detector cannot flag a mismatch
// (e.g. a Windows UA with an Apple GPU string).
//
// These are defaults only. Operators can supply their own pool via LoadEvasionConfig when more
// precise or region-matched identities are required.
func BuiltinIdentities() []Identity {
	return []Identity{
		{
			Name:           "chrome-133-win",
			UserAgent:      "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36",
			AcceptLanguage: "en-US,en;q=0.9",
			TLSProfile:     "chrome_133",
			Platform:       "Win32",
			ViewportWidth:  1920,
			ViewportHeight: 1080,
			CanvasSeed:     "chrome-133-win",
		},
		{
			Name:           "chrome-131-mac",
			UserAgent:      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
			AcceptLanguage: "en-US,en;q=0.9",
			TLSProfile:     "chrome_131",
			Platform:       "MacIntel",
			ViewportWidth:  1440,
			ViewportHeight: 900,
			CanvasSeed:     "chrome-131-mac",
		},
		{
			Name:           "firefox-135-win",
			UserAgent:      "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:135.0) Gecko/20100101 Firefox/135.0",
			AcceptLanguage: "en-US,en;q=0.9",
			TLSProfile:     "firefox_135",
			Platform:       "Win32",
			ViewportWidth:  1920,
			ViewportHeight: 1080,
			CanvasSeed:     "firefox-135-win",
		},
		{
			Name:           "firefox-135-linux",
			UserAgent:      "Mozilla/5.0 (X11; Linux x86_64; rv:135.0) Gecko/20100101 Firefox/135.0",
			AcceptLanguage: "en-US,en;q=0.9",
			TLSProfile:     "firefox_135",
			Platform:       "Linux x86_64",
			ViewportWidth:  1920,
			ViewportHeight: 1080,
			CanvasSeed:     "firefox-135-linux",
		},
		{
			Name:           "edge-133-win",
			UserAgent:      "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36 Edg/133.0.0.0",
			AcceptLanguage: "en-US,en;q=0.9",
			TLSProfile:     "edge_133",
			Platform:       "Win32",
			ViewportWidth:  1920,
			ViewportHeight: 1080,
			CanvasSeed:     "edge-133-win",
		},
		{
			Name:           "safari-17-mac",
			UserAgent:      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Safari/605.1.15",
			AcceptLanguage: "en-US,en;q=0.9",
			TLSProfile:     "safari_17",
			Platform:       "MacIntel",
			ViewportWidth:  1440,
			ViewportHeight: 900,
			CanvasSeed:     "safari-17-mac",
		},
	}
}
