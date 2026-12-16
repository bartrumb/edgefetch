package extract

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

const (
	wave3SocialMaxJSONBytes   = maxSiteJSONBytes
	wave3SocialMaxNostrEvents = 20
)

var wave3SocialJSONErrOpts = waveJSONErrorOpts{
	IgnoreErrorsWhenDataPres: true,
	CustomCheck: func(obj map[string]any) bool {
		if len(obj) == 0 {
			return true
		}
		if errVal, ok := obj["error"]; ok && errVal != nil {
			if _, hasItems := obj["items"]; !hasItems {
				if _, hasData := obj["data"]; !hasData {
					return true
				}
			}
		}
		if errs, ok := obj["errors"].([]any); ok && len(errs) > 0 {
			if dataVal, hasData := obj["data"]; !hasData || dataVal == nil {
				return true
			}
		}
		if meta, ok := obj["meta"].(map[string]any); ok {
			if st, okNum := wave3SocialToInt(meta["status"]); okNum && st >= 400 {
				return true
			}
		}
		if ec := strings.TrimSpace(jsonScalarToString(obj["errCode"])); ec != "" {
			return true
		}
		if st, okNum := wave3SocialToInt(obj["status"]); okNum && st >= 400 {
			return true
		}
		if code, okNum := wave3SocialToInt(obj["code"]); okNum && code >= 400 {
			if _, hasData := obj["data"]; !hasData {
				return true
			}
		}
		if msg := strings.TrimSpace(jsonScalarToString(obj["message"])); msg != "" && len(obj) <= 3 {
			if _, hasName := obj["name"]; !hasName {
				if _, hasData := obj["data"]; !hasData {
					return true
				}
			}
		}
		return false
	},
}

// registerBuiltinHTMLModesWave3SocialCreator registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3SocialCreator() {
	registerWave3SocialCreatorHTMLModes()
}

// RegisterWave3SocialCreatorHTMLModes registers all Category T Open Social & Creator HTML modes lazily.
func RegisterWave3SocialCreatorHTMLModes() {
	registerWave3SocialCreatorHTMLModes()
}

func registerWave3SocialCreatorHTMLModes() {
	for _, mode := range []string{
		"threads_html",
		"farcaster_html",
		"product_hunt_html",
		"patreon_public_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3SocialCreatorRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3SocialCreatorHTMLMode reports whether mode is one of the 7 Category T HTML modes (#394-#400).
func IsWave3SocialCreatorHTMLMode(mode string) bool {
	switch mode {
	case "threads_html",
		"farcaster_html",
		"product_hunt_html",
		"patreon_public_html":
		return true
	default:
		return false
	}
}

// IsWave3SocialCreatorJSONMode reports whether mode is one of the 7 Category T JSON modes (#393-#399).
func IsWave3SocialCreatorJSONMode(mode string) bool {
	switch mode {
	case "youtube_data_api_json",
		"threads_api_json",
		"tumblr_api_json",
		"farcaster_hub_json",
		"nostr_relay_json",
		"product_hunt_json",
		"beehiiv_api_json":
		return true
	default:
		return false
	}
}

func wave3SocialDefaultExtractorID(mode string) string {
	switch mode {
	case "youtube_data_api_json":
		return "youtube-data-api"
	case "threads_api_json", "threads_html":
		return "threads-api"
	case "tumblr_api_json":
		return "tumblr"
	case "farcaster_hub_json", "farcaster_html":
		return "farcaster-hub"
	case "nostr_relay_json":
		return "nostr-relays"
	case "product_hunt_json", "product_hunt_html":
		return "product-hunt"
	case "beehiiv_api_json":
		return "substack-notes-beehiiv"
	case "patreon_public_html":
		return "patreon-public"
	default:
		return ""
	}
}

// Wave3SocialCreatorRunHTML executes a Category T HTML extractor and returns DeclarativePostFetchResult.
func Wave3SocialCreatorRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	switch mode {
	case "threads_html", "farcaster_html", "product_hunt_html", "patreon_public_html":
		// Migrated to the adapter's `mode: dsl_v2` htmlRoute (DSL v2 batches 47 and 54); the mode name stays as a dispatcher.
		if extractorID == "" {
			extractorID = wave3SocialDefaultExtractorID(mode)
		}
		return dispatchLegacyHTMLModeToDSLV2(wave3SocialDefaultExtractorID(mode), rawHTML, baseURL, nil, extractorID)
	}
	return nil
}

// RunWave3SocialCreatorHTMLMode executes a Category T HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3SocialCreatorHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3SocialCreatorRunHTML(mode, rawHTML, baseURL, wave3SocialDefaultExtractorID(mode))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	res = sanitizePostFetchResultDeclHTML(res)
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3SocialCreatorJSONDoc formats a Category T JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3SocialCreatorJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3SocialCreatorJSONMode(mode) || len(raw) == 0 || len(raw) > wave3SocialMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	// DSL v2 batches 31, 33 & 35: these six social/creator twin modes run their adapters' pure-data dslV2 specs; keep the
	// legacy mode names compiled in so signed packs and older manifests that say `uses: legacy/<mode>` keep validating.
	switch mode {
	case "youtube_data_api_json":
		return formatAdapterDSLV2CompanionJSON("youtube-data-api", trimmed, origURL)
	case "tumblr_api_json":
		return formatAdapterDSLV2CompanionJSON("tumblr", trimmed, origURL)
	case "beehiiv_api_json":
		return formatAdapterDSLV2CompanionJSON("substack-notes-beehiiv", trimmed, origURL)
	case "farcaster_hub_json":
		return formatAdapterDSLV2CompanionJSON("farcaster-hub", trimmed, origURL)
	case "product_hunt_json":
		return formatAdapterDSLV2CompanionJSON("product-hunt", trimmed, origURL)
	case "threads_api_json":
		return formatAdapterDSLV2CompanionJSON("threads-api", trimmed, origURL)
	case "nostr_relay_json":
		// DSL v2 batch 37: commerce-social/nostr-relays is 100% pure-data dslV2 (NIP-11 metadata & NIP-01 frame envelopes).
		return formatAdapterDSLV2CompanionJSON("nostr-relays", trimmed, origURL)
	}
	return nil, false
}

// FormatWave3SocialCreatorJSONMode formats a Category T JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3SocialCreatorJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3SocialCreatorJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Prefilters & Shared Hygiene Helpers ──────────────────────────────────────────────────────────

func wave3SocialToInt(v any) (int64, bool) {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i, true
		}
		if f, err := x.Float64(); err == nil {
			return int64(f), true
		}
	case float64:
		return int64(x), true
	case int64:
		return x, true
	case int:
		return int64(x), true
	case string:
		t := strings.TrimSpace(x)
		if t != "" {
			if i, err := strconv.ParseInt(t, 10, 64); err == nil {
				return i, true
			}
		}
	}
	return 0, false
}

// ── #397 Nostr Relays (NIP-11 + NIP-01 Envelope) & njump.me (`nostr_relay_json` / `nostr_njump_html`) ──

// NostrNIP01Plan holds the Go-validated read-only NIP-01 REQ/CLOSE frames and relay endpoints for a Nostr URL.
type NostrNIP01Plan struct {
	Enabled    bool   `json:"enabled"`
	OK         bool   `json:"ok"`
	Reason     string `json:"reason,omitempty"`
	NIP11URL   string `json:"nip11Url,omitempty"`
	WSSURL     string `json:"wssUrl,omitempty"`
	SubID      string `json:"subId,omitempty"`
	ReqFrame   string `json:"reqFrame,omitempty"`
	CloseFrame string `json:"closeFrame,omitempty"`
	MaxEvents  int    `json:"maxEvents,omitempty"`
}

func isHex64LowerGo(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < 64; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isDigitsOnlyGo(s string, maxLen int) bool {
	if len(s) == 0 || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// PrepareNostrNIP01 parses and validates a Nostr relay URL for bounded read-only NIP-01 WebSocket REQ querying.
func PrepareNostrNIP01(rawURL, selfHost, subID string, maxEvents int) NostrNIP01Plan {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return NostrNIP01Plan{OK: false, Reason: "invalid_url"}
	}
	q := u.Query()
	nip01Val := strings.ToLower(strings.TrimSpace(q.Get("nip01")))
	_, hasKinds := q["kinds"]
	_, hasAuthors := q["authors"]
	_, hasIDs := q["ids"]
	enabled := nip01Val == "1" || nip01Val == "true" || hasKinds || hasAuthors || hasIDs

	if strings.ToLower(u.Scheme) != "https" {
		return NostrNIP01Plan{Enabled: enabled, OK: false, Reason: "nostr_requires_https"}
	}
	if port := u.Port(); port != "" && port != "443" {
		return NostrNIP01Plan{Enabled: enabled, OK: false, Reason: "nostr_port_443_only"}
	}
	if u.User != nil {
		return NostrNIP01Plan{Enabled: enabled, OK: false, Reason: "nostr_credentials_forbidden"}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if !isSafePublicHostnameWithSelfSchemaGo(host, selfHost) {
		return NostrNIP01Plan{Enabled: enabled, OK: false, Reason: "ssrf_blocked"}
	}
	clampMax := maxEvents
	if clampMax < 1 {
		clampMax = 20
	} else if clampMax > 20 {
		clampMax = 20
	}
	var kinds []int
	if rawKinds := q.Get("kinds"); rawKinds != "" {
		seenK := make(map[int]bool)
		for _, part := range strings.Split(rawKinds, ",") {
			trimmed := strings.TrimSpace(part)
			if !isDigitsOnlyGo(trimmed, 5) {
				continue
			}
			n, pErr := strconv.Atoi(trimmed)
			if pErr == nil && n >= 0 && n <= 65535 && !seenK[n] {
				seenK[n] = true
				kinds = append(kinds, n)
				if len(kinds) >= 10 {
					break
				}
			}
		}
	}
	var authors []string
	if rawAuthors := q.Get("authors"); rawAuthors != "" {
		seenA := make(map[string]bool)
		for _, part := range strings.Split(rawAuthors, ",") {
			trimmed := strings.ToLower(strings.TrimSpace(part))
			if isHex64LowerGo(trimmed) && !seenA[trimmed] {
				seenA[trimmed] = true
				authors = append(authors, trimmed)
				if len(authors) >= 10 {
					break
				}
			}
		}
	}
	var ids []string
	if rawIDs := q.Get("ids"); rawIDs != "" {
		seenI := make(map[string]bool)
		for _, part := range strings.Split(rawIDs, ",") {
			trimmed := strings.ToLower(strings.TrimSpace(part))
			if isHex64LowerGo(trimmed) && !seenI[trimmed] {
				seenI[trimmed] = true
				ids = append(ids, trimmed)
				if len(ids) >= 20 {
					break
				}
			}
		}
	}
	limit := 20
	if rawLimit := strings.TrimSpace(q.Get("limit")); isDigitsOnlyGo(rawLimit, 4) {
		if parsed, lErr := strconv.Atoi(rawLimit); lErr == nil && parsed >= 1 && parsed < limit {
			limit = parsed
		}
	}
	if clampMax < limit {
		limit = clampMax
	}
	if len(kinds) == 0 && len(authors) == 0 && len(ids) == 0 {
		kinds = []int{1}
	}
	filter := map[string]any{"limit": limit}
	if len(kinds) > 0 {
		filter["kinds"] = kinds
	}
	if len(authors) > 0 {
		filter["authors"] = authors
	}
	if len(ids) > 0 {
		filter["ids"] = ids
	}
	cleanSub := strings.TrimSpace(subID)
	if cleanSub == "" {
		cleanSub = "ef-nostr"
	}
	reqBytes, _ := json.Marshal([]any{"REQ", cleanSub, filter})
	closeBytes, _ := json.Marshal([]any{"CLOSE", cleanSub})
	return NostrNIP01Plan{
		Enabled:    enabled,
		OK:         true,
		NIP11URL:   "https://" + host + "/",
		WSSURL:     "wss://" + host + "/",
		SubID:      cleanSub,
		ReqFrame:   string(reqBytes),
		CloseFrame: string(closeBytes),
		MaxEvents:  clampMax,
	}
}

// ParseNostrNIP01Frames extracts validated NIP-01 EVENT objects matching subID from raw WebSocket frames.
func ParseNostrNIP01Frames(subID string, frames []string, maxEvents int) []any {
	capEv := maxEvents
	if capEv <= 0 || capEv > wave3SocialMaxNostrEvents {
		capEv = wave3SocialMaxNostrEvents
	}
	events := make([]any, 0, len(frames))
	for _, raw := range frames {
		if len(events) >= capEv {
			break
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || trimmed[0] != '[' {
			continue
		}
		var arr []any
		if err := json.Unmarshal([]byte(trimmed), &arr); err != nil || len(arr) < 3 {
			continue
		}
		kind, _ := arr[0].(string)
		frameSub, _ := arr[1].(string)
		if kind != "EVENT" || (subID != "" && frameSub != subID) {
			continue
		}
		if evObj, ok := arr[2].(map[string]any); ok && evObj != nil {
			events = append(events, evObj)
		}
	}
	return events
}

// FormatNostrNIP01Frames parses optional NIP-11 relay metadata + raw NIP-01 WebSocket frames into a sanitized DeclarativeFormattedDoc.
func FormatNostrNIP01Frames(origURL, relayURL, subID, nip11Raw string, frames []string, maxEvents int) (*DeclarativeFormattedDoc, bool) {
	var nip11Obj map[string]any
	if trimmed := strings.TrimSpace(nip11Raw); trimmed != "" && trimmed[0] == '{' {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil && parsed != nil {
			nip11Obj = parsed
		}
	}
	events := ParseNostrNIP01Frames(subID, frames, maxEvents)
	env := map[string]any{
		"relay":  relayURL,
		"events": events,
	}
	if nip11Obj != nil {
		env["nip11"] = nip11Obj
	}
	envBytes, err := json.Marshal(env)
	if err != nil {
		return nil, false
	}
	return formatAdapterDSLV2CompanionJSON("nostr-relays", envBytes, origURL)
}

// ── #400 Patreon Public Creator & Post Pages (`patreon_public_html`) ─────────────────────────────
