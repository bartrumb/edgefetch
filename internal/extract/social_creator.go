package extract

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

const socialMaxNostrEvents = 20

// ── Nostr Relays (NIP-11 + NIP-01 Envelope) & njump.me (`nostr_relay_json` / `nostr_njump_html`) ──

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
	if capEv <= 0 || capEv > socialMaxNostrEvents {
		capEv = socialMaxNostrEvents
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
	return formatWithFirstJSONRoute("nostr-relays", string(envBytes), origURL)
}
