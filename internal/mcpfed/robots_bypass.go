package mcpfed

import (
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// Owner-managed robots_bypass_hosts validation, IDNA canonicalization, startup+admin merging, and host matching.
//
// Invariants:
//   - Strictly external public domain names ONLY — never bypasses SSRF or private/LAN network restrictions.
//   - Maximum 64 Admin Console hosts (MaxRobotsBypassHosts).
//   - Strictly rejects wildcards (*) in Admin Console, URL schemes/paths/queries/fragments/credentials, ports (:8080),
//     whitespace, control/smuggling characters, ALL IP literals (private, loopback, link-local, ULA, Supervisor, CGNAT,
//     or public), single-label internal hostnames (localhost, supervisor, homeassistant, hassio, intranet), internal/LAN
//     suffixes (.local, .home.arpa, .lan, .internal, .localdomain, .corp, .home, .arpa, .onion), bare TLDs / public
//     suffixes, PSL PRIVATE DOMAINS shared-hosting suffixes (e.g. github.io, myshopify.com), and strict_robots hosts.
//   - Effective allowlist = union(immutable startup env/add-on hosts, mutable Admin Console hosts).

const (
	// MaxRobotsBypassHosts caps the number of dynamic hosts configurable via the Hub Admin Console.
	MaxRobotsBypassHosts = 64
	// MaxRobotsBypassHostLen is the RFC 1035 maximum DNS hostname length.
	MaxRobotsBypassHostLen = 253
	// RobotsBypassSettingKey is the persistent key in Go Hub hubstore and Cloudflare DO/D1 hub_settings.
	RobotsBypassSettingKey = "robots_bypass_hosts"
)

// RobotsBypassError describes a structured 400 validation error for /admin/settings/robots-bypass.
type RobotsBypassError struct {
	Status  int    `json:"status"`
	Error   string `json:"error"`
	Message string `json:"message"`
}

// StoredRobotsBypassRecord is the JSON value persisted under RobotsBypassSettingKey.
type StoredRobotsBypassRecord struct {
	Hosts     []string `json:"hosts"`
	UpdatedAt int64    `json:"updatedAt,omitempty"`
	UpdatedBy string   `json:"updatedBy,omitempty"`
}

// RobotsBypassView summarizes immutable startup hosts, mutable Admin Console hosts, and their effective union.
type RobotsBypassView struct {
	Hosts          []string `json:"hosts"`
	EnvHosts       []string `json:"envHosts"`
	AdminHosts     []string `json:"adminHosts"`
	EffectiveHosts []string `json:"effectiveHosts"`
	MaxHosts       int      `json:"maxHosts"`
	UpdatedAt      int64    `json:"updatedAt,omitempty"`
	UpdatedBy      string   `json:"updatedBy,omitempty"`
}

// RobotsBypassCallDecision is the result of evaluating a FetchCall JSON payload against effective robots_bypass_hosts.
type RobotsBypassCallDecision struct {
	OK            bool     `json:"ok"`
	Error         string   `json:"error,omitempty"`
	Message       string   `json:"message,omitempty"`
	BypassedHosts []string `json:"bypassedHosts"`
}

var disallowedBypassSuffixes = []string{
	".localhost",
	".localhost.localdomain",
	".localdomain",
	".local",
	".home.arpa",
	".arpa",
	".internal",
	".intranet",
	".corp",
	".lan",
	".home",
	".onion",
	".invalid",
	".nip.io",
	".sslip.io",
	".xip.io",
	".localtest.me",
	".lvh.me",
	".vcap.me",
	".traefik.me",
	".1u.ms",
	".rebind.network",
}

var disallowedBypassExact = map[string]bool{
	"none":                       true,
	"[]":                         true,
	"localhost":                  true,
	"ip6-localhost":              true,
	"ip6-loopback":               true,
	"supervisor":                 true,
	"homeassistant":              true,
	"hassio":                     true,
	"intranet":                   true,
	"host.docker.internal":       true,
	"localhost.localdomain":      true,
	"localdomain":                true,
	"local":                      true,
	"home.arpa":                  true,
	"arpa":                       true,
	"internal":                   true,
	"corp":                       true,
	"lan":                        true,
	"home":                       true,
	"onion":                      true,
	"invalid":                    true,
	"nip.io":                     true,
	"sslip.io":                   true,
	"xip.io":                     true,
	"localtest.me":               true,
	"lvh.me":                     true,
	"vcap.me":                    true,
	"traefik.me":                 true,
	"1u.ms":                      true,
	"rebind.network":             true,
	"metadata.goog":              true,
	"metadata.google.internal":   true,
	"instance-data.ec2.internal": true,
}

func hasWhitespaceOrControl(s string) bool {
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && w == 1 {
			return true
		}
		if r <= 0x20 || r == 0x7F || unicode.IsSpace(r) || unicode.IsControl(r) || isMCPSmugglingRune(r) {
			return true
		}
		i += w
	}
	return false
}

// RFC 3492 Punycode parameters for IDNA label canonicalization without external dependencies.
const (
	punyBase        = 36
	punyTMin        = 1
	punyTMax        = 26
	punySkew        = 38
	punyDamp        = 700
	punyInitialBias = 72
	punyInitialN    = 0x80
)

func punyAdaptBias(delta, numPoints int, firstTime bool) int {
	if firstTime {
		delta /= punyDamp
	} else {
		delta /= 2
	}
	delta += delta / numPoints
	k := 0
	for delta > ((punyBase-punyTMin)*punyTMax)/2 {
		delta /= punyBase - punyTMin
		k += punyBase
	}
	return k + (((punyBase - punyTMin + 1) * delta) / (delta + punySkew))
}

func punyEncodeDigit(d int) byte {
	if d < 26 {
		return byte('a' + d)
	}
	return byte('0' + (d - 26))
}

func punyDecodeDigit(b byte) (int, bool) {
	switch {
	case b >= 'a' && b <= 'z':
		return int(b - 'a'), true
	case b >= 'A' && b <= 'Z':
		return int(b - 'A'), true
	case b >= '0' && b <= '9':
		return int(b-'0') + 26, true
	default:
		return 0, false
	}
}

func encodePunycode(runes []rune) (string, bool) {
	var out strings.Builder
	basicCount := 0
	for _, r := range runes {
		if r < 0x80 {
			out.WriteByte(byte(r))
			basicCount++
		}
	}
	h := basicCount
	if basicCount > 0 {
		out.WriteByte('-')
	}
	n := punyInitialN
	delta := 0
	bias := punyInitialBias
	for h < len(runes) {
		m := math.MaxInt32
		for _, r := range runes {
			if int(r) >= n && int(r) < m {
				m = int(r)
			}
		}
		if m-n > (math.MaxInt32-delta)/(h+1) {
			return "", false
		}
		delta += (m - n) * (h + 1)
		n = m
		for _, r := range runes {
			if int(r) < n {
				delta++
				if delta <= 0 {
					return "", false
				}
			}
			if int(r) == n {
				q := delta
				for k := punyBase; ; k += punyBase {
					t := k - bias
					if t < punyTMin {
						t = punyTMin
					} else if t > punyTMax {
						t = punyTMax
					}
					if q < t {
						break
					}
					out.WriteByte(punyEncodeDigit(t + ((q - t) % (punyBase - t))))
					q = (q - t) / (punyBase - t)
				}
				out.WriteByte(punyEncodeDigit(q))
				bias = punyAdaptBias(delta, h+1, h == basicCount)
				delta = 0
				h++
			}
		}
		delta++
		n++
	}
	return "xn--" + out.String(), true
}

func isValidIDNARune(r rune) bool {
	if r < 0x80 {
		return (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-'
	}
	if r == 0xFFFD || isMCPSmugglingRune(r) {
		return false
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

func verifyPunycodeBody(encoded string) bool {
	if encoded == "" {
		return false
	}
	sep := strings.LastIndexByte(encoded, '-')
	var out []rune
	idx := 0
	if sep >= 0 {
		for i := 0; i < sep; i++ {
			b := encoded[i]
			if !((b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '-') {
				return false
			}
			out = append(out, rune(b))
		}
		idx = sep + 1
	}
	n := punyInitialN
	i := 0
	bias := punyInitialBias
	for idx < len(encoded) {
		oldi := i
		w := 1
		for k := punyBase; ; k += punyBase {
			if idx >= len(encoded) {
				return false
			}
			digit, ok := punyDecodeDigit(encoded[idx])
			idx++
			if !ok {
				return false
			}
			if digit > (math.MaxInt32-i)/w {
				return false
			}
			i += digit * w
			t := k - bias
			if t < punyTMin {
				t = punyTMin
			} else if t > punyTMax {
				t = punyTMax
			}
			if digit < t {
				break
			}
			if w > math.MaxInt32/(punyBase-t) {
				return false
			}
			w *= punyBase - t
		}
		outLen := len(out) + 1
		bias = punyAdaptBias(i-oldi, outLen, oldi == 0)
		if i/outLen > math.MaxInt32-n {
			return false
		}
		n += i / outLen
		i %= outLen
		if n < 0x80 || n > unicode.MaxRune || !isValidIDNARune(rune(n)) {
			return false
		}
		out = append(out, 0)
		copy(out[i+1:], out[i:])
		out[i] = rune(n)
		i++
	}
	return len(out) > 0 && out[0] != '-' && out[len(out)-1] != '-'
}

func canonicalizeDNSLabel(rawLabel string) (string, bool) {
	if rawLabel == "" {
		return "", false
	}
	hasNonASCII := false
	for i := 0; i < len(rawLabel); i++ {
		if rawLabel[i] >= 0x80 {
			hasNonASCII = true
			break
		}
	}
	if !hasNonASCII {
		lower := strings.ToLower(rawLabel)
		if len(lower) > 63 || lower[0] == '-' || lower[len(lower)-1] == '-' {
			return "", false
		}
		for i := 0; i < len(lower); i++ {
			c := lower[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return "", false
			}
		}
		if strings.HasPrefix(lower, "xn--") {
			if !verifyPunycodeBody(lower[4:]) {
				return "", false
			}
		} else if len(lower) >= 4 && lower[2] == '-' && lower[3] == '-' {
			return "", false
		}
		return lower, true
	}

	runes := make([]rune, 0, len(rawLabel))
	for _, r := range rawLabel {
		lr := unicode.ToLower(r)
		if !isValidIDNARune(lr) {
			return "", false
		}
		runes = append(runes, lr)
	}
	if len(runes) == 0 || runes[0] == '-' || runes[len(runes)-1] == '-' {
		return "", false
	}
	if len(runes) >= 4 && runes[0] == 'x' && runes[1] == 'n' && runes[2] == '-' && runes[3] == '-' {
		return "", false
	}
	ascii, ok := encodePunycode(runes)
	if !ok || len(ascii) == 0 || len(ascii) > 63 {
		return "", false
	}
	return ascii, true
}

func canonicalizeHostnameLabels(raw string) (string, bool) {
	if raw == "" || strings.HasPrefix(raw, ".") || strings.HasSuffix(raw, ".") {
		return "", false
	}
	parts := strings.Split(raw, ".")
	canonParts := make([]string, 0, len(parts))
	for _, p := range parts {
		cp, ok := canonicalizeDNSLabel(p)
		if !ok {
			return "", false
		}
		canonParts = append(canonParts, cp)
	}
	joined := strings.Join(canonParts, ".")
	if len(joined) == 0 || len(joined) > MaxRobotsBypassHostLen {
		return "", false
	}
	return joined, true
}

// ValidateAdminRobotsBypassHost validates and canonicalizes a single Admin Console robots_bypass_hosts entry.
func ValidateAdminRobotsBypassHost(raw string, allowPrivate bool) (string, *RobotsBypassError) {
	if raw == "" || !utf8.ValidString(raw) || hasWhitespaceOrControl(raw) {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "invalid_robots_bypass_host",
			Message: "Hostname must be a non-empty string with no whitespace or control characters.",
		}
	}
	if strings.ContainsRune(raw, '*') {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "wildcard_not_allowed",
			Message: fmt.Sprintf("Wildcard host %q is not permitted in robots_bypass_hosts; list exact owned domains.", raw),
		}
	}
	if strings.Contains(raw, "://") || strings.ContainsAny(raw, `/\?#@`) {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "url_syntax_not_allowed",
			Message: fmt.Sprintf("Schemes, paths, queries, fragments, and credentials are not permitted (%q); enter a bare hostname.", raw),
		}
	}

	// Check bracketed IPv6, bare IPv6, IPv4, and port suffixes before DNS label checks.
	// External public domain names ONLY: ALL IP literals (private, loopback, link-local, ULA, Supervisor, CGNAT, or public)
	// are unconditionally rejected regardless of allowPrivate.
	_ = allowPrivate
	if strings.HasPrefix(raw, "[") {
		if strings.HasSuffix(raw, "]") {
			inner := raw[1 : len(raw)-1]
			if _, err := netip.ParseAddr(inner); err == nil {
				return "", &RobotsBypassError{
					Status:  400,
					Error:   "ip_literal_not_allowed",
					Message: fmt.Sprintf("IP address literals are not permitted in robots_bypass_hosts (%q); external public domain names only.", raw),
				}
			}
		}
		if strings.Contains(raw, "]:") {
			return "", &RobotsBypassError{
				Status:  400,
				Error:   "port_not_allowed",
				Message: fmt.Sprintf("Port numbers are not permitted in robots_bypass_hosts (%q); enter a bare hostname.", raw),
			}
		}
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "invalid_robots_bypass_host",
			Message: fmt.Sprintf("Invalid hostname %q.", raw),
		}
	}

	if _, err := netip.ParseAddr(raw); err == nil {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "ip_literal_not_allowed",
			Message: fmt.Sprintf("IP address literals are not permitted in robots_bypass_hosts (%q); external public domain names only.", raw),
		}
	}

	if strings.ContainsRune(raw, ':') {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "port_not_allowed",
			Message: fmt.Sprintf("Port numbers are not permitted in robots_bypass_hosts (%q); enter a bare hostname.", raw),
		}
	}

	if ipKind := classifyIPLiteralHost(raw); ipKind != "" {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "ip_literal_not_allowed",
			Message: fmt.Sprintf("IP address literals and numeric IPv4 forms are not permitted in robots_bypass_hosts (%q).", raw),
		}
	}

	canon, ok := canonicalizeHostnameLabels(raw)
	if !ok {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "invalid_robots_bypass_host",
			Message: fmt.Sprintf("Malformed hostname %q.", raw),
		}
	}

	if disallowedBypassExact[canon] {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "disallowed_robots_bypass_host",
			Message: fmt.Sprintf("Internal, local, or reserved hostname %q is not permitted in robots_bypass_hosts; external public domain names only.", canon),
		}
	}
	for _, suf := range disallowedBypassSuffixes {
		if strings.HasSuffix(canon, suf) {
			return "", &RobotsBypassError{
				Status:  400,
				Error:   "disallowed_robots_bypass_host",
				Message: fmt.Sprintf("Local or internal domain %q is not permitted in robots_bypass_hosts; external public domain names only.", canon),
			}
		}
	}

	labels := strings.Split(canon, ".")
	if len(labels) < 2 {
		if _, isKnownPublicTLD := extract.LookupKnownRegistrableDomain("sub." + canon); isKnownPublicTLD {
			return "", &RobotsBypassError{
				Status:  400,
				Error:   "public_suffix_not_allowed",
				Message: fmt.Sprintf("Bare TLD %q is not permitted in robots_bypass_hosts.", canon),
			}
		}
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "disallowed_robots_bypass_host",
			Message: fmt.Sprintf("Single-label internal hostname %q is not permitted in robots_bypass_hosts; enter an external public domain.", canon),
		}
	}

	if numericOrHexTLDRe.MatchString(labels[len(labels)-1]) {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "public_suffix_not_allowed",
			Message: fmt.Sprintf("Unregistrable hostname %q is not permitted in robots_bypass_hosts.", canon),
		}
	}

	if extract.IsPublicOrPrivateSuffix(canon) || extract.HasPrivateSharedHostingSuffix(canon) {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "public_suffix_not_allowed",
			Message: fmt.Sprintf("Public suffix or shared-hosting domain %q cannot be added to robots_bypass_hosts.", canon),
		}
	}

	if _, knownPublicDomain := extract.LookupKnownRegistrableDomain(canon); !knownPublicDomain {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "disallowed_robots_bypass_host",
			Message: fmt.Sprintf("Hostname %q does not use a recognized external public TLD.", canon),
		}
	}

	if extract.ResolveAdapterPolicyForURL("https://" + canon + "/").StrictRobots {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "strict_robots_host",
			Message: fmt.Sprintf("Host %q enforces strict robots.txt compliance and cannot be bypassed.", canon),
		}
	}

	return canon, nil
}

// ValidateAdminRobotsBypassHosts validates up to MaxRobotsBypassHosts (64) Admin Console entries and deduplicates them.
func ValidateAdminRobotsBypassHosts(rawHosts []string, allowPrivate bool) ([]string, *RobotsBypassError) {
	_ = allowPrivate
	if len(rawHosts) > MaxRobotsBypassHosts {
		return nil, &RobotsBypassError{
			Status:  400,
			Error:   "too_many_hosts",
			Message: fmt.Sprintf("robots_bypass_hosts accepts at most %d hostnames (got %d).", MaxRobotsBypassHosts, len(rawHosts)),
		}
	}
	out := make([]string, 0, len(rawHosts))
	seen := make(map[string]bool, len(rawHosts))
	for _, raw := range rawHosts {
		canon, hErr := ValidateAdminRobotsBypassHost(raw, false)
		if hErr != nil {
			return nil, hErr
		}
		if !seen[canon] {
			seen[canon] = true
			out = append(out, canon)
		}
	}
	return out, nil
}

func normalizeLenientHostEntry(raw string) string {
	h := strings.TrimSpace(raw)
	if h == "" || h == "[]" || h == "*" || strings.EqualFold(h, "none") {
		return ""
	}
	if strings.Contains(h, "://") {
		if u, err := url.Parse(h); err == nil {
			h = u.Hostname()
		}
	}
	h = strings.TrimPrefix(strings.ToLower(h), "*.")
	h = strings.Trim(h, ".")
	if h == "" {
		return ""
	}
	canon, hErr := ValidateAdminRobotsBypassHost(h, false)
	if hErr != nil {
		return ""
	}
	return canon
}

// NormalizeRobotsBypassHosts canonicalizes startup environment / Home Assistant add-on robots_bypass_hosts values
// (splitting any comma-delimited entries and dropping wildcards, IP literals, internal/LAN/single-label hosts,
// public/shared-hosting suffixes, and strict_robots hosts).
func NormalizeRobotsBypassHosts(rawItems []string) []string {
	out := make([]string, 0, len(rawItems))
	seen := make(map[string]bool, len(rawItems))
	for _, item := range rawItems {
		for _, part := range strings.Split(item, ",") {
			clean := normalizeLenientHostEntry(part)
			if clean != "" && !seen[clean] {
				seen[clean] = true
				out = append(out, clean)
			}
		}
	}
	return out
}

// NormalizeStartupRobotsBypassHosts aliases NormalizeRobotsBypassHosts for Hub startup callers.
func NormalizeStartupRobotsBypassHosts(rawItems []string) []string {
	return NormalizeRobotsBypassHosts(rawItems)
}

// SanitizeDispatchedRobotsBypassHosts filters per-job Hub->Agent bypass hosts so a worker node only honors canonical
// external public FQDNs (never IP literals, internal/LAN/single-label hosts, public/shared suffixes, or strictRobots).
func SanitizeDispatchedRobotsBypassHosts(rawHosts []string, allowPrivate bool) []string {
	_ = allowPrivate
	limit := min(len(rawHosts), MaxRobotsBypassHosts*2)
	out := make([]string, 0, limit)
	seen := make(map[string]bool, limit)
	for i := 0; i < limit; i++ {
		clean := normalizeLenientHostEntry(rawHosts[i])
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}

// ParseStoredRobotsBypassRecord decodes the persisted JSON setting (gracefully handling empty or legacy array/CSV strings).
func ParseStoredRobotsBypassRecord(storedJSON string, allowPrivate bool) StoredRobotsBypassRecord {
	_ = allowPrivate
	trimmed := strings.TrimSpace(storedJSON)
	if trimmed == "" || trimmed == "null" {
		return StoredRobotsBypassRecord{Hosts: []string{}}
	}
	var rec StoredRobotsBypassRecord
	if err := json.Unmarshal([]byte(trimmed), &rec); err == nil && rec.Hosts != nil {
		clean := make([]string, 0, len(rec.Hosts))
		seen := make(map[string]bool, len(rec.Hosts))
		for _, h := range rec.Hosts {
			if c, hErr := ValidateAdminRobotsBypassHost(strings.TrimSpace(h), false); hErr == nil && !seen[c] {
				seen[c] = true
				clean = append(clean, c)
				if len(clean) >= MaxRobotsBypassHosts {
					break
				}
			}
		}
		rec.Hosts = clean
		return rec
	}
	var arr []string
	if err := json.Unmarshal([]byte(trimmed), &arr); err == nil {
		clean := make([]string, 0, len(arr))
		seen := make(map[string]bool, len(arr))
		for _, h := range arr {
			if c, hErr := ValidateAdminRobotsBypassHost(strings.TrimSpace(h), false); hErr == nil && !seen[c] {
				seen[c] = true
				clean = append(clean, c)
				if len(clean) >= MaxRobotsBypassHosts {
					break
				}
			}
		}
		return StoredRobotsBypassRecord{Hosts: clean}
	}
	return StoredRobotsBypassRecord{Hosts: []string{}}
}

// BuildRobotsBypassView merges immutable startup env/add-on hosts with mutable Admin Console hosts.
func BuildRobotsBypassView(rawEnvHosts []string, rec StoredRobotsBypassRecord) RobotsBypassView {
	envHosts := NormalizeStartupRobotsBypassHosts(rawEnvHosts)
	adminHosts := make([]string, 0, len(rec.Hosts))
	seenAdmin := make(map[string]bool, len(rec.Hosts))
	for _, h := range rec.Hosts {
		clean := normalizeLenientHostEntry(h)
		if clean != "" && !seenAdmin[clean] {
			seenAdmin[clean] = true
			adminHosts = append(adminHosts, clean)
		}
	}
	effective := make([]string, 0, len(envHosts)+len(adminHosts))
	seenEff := make(map[string]bool, len(envHosts)+len(adminHosts))
	for _, h := range envHosts {
		if !seenEff[h] {
			seenEff[h] = true
			effective = append(effective, h)
		}
	}
	for _, h := range adminHosts {
		if !seenEff[h] {
			seenEff[h] = true
			effective = append(effective, h)
		}
	}
	return RobotsBypassView{
		Hosts:          effective,
		EnvHosts:       envHosts,
		AdminHosts:     adminHosts,
		EffectiveHosts: effective,
		MaxHosts:       MaxRobotsBypassHosts,
		UpdatedAt:      rec.UpdatedAt,
		UpdatedBy:      rec.UpdatedBy,
	}
}

func extractCanonicalTargetHost(hostOrURL string) string {
	trimmed := strings.TrimSpace(hostOrURL)
	if trimmed == "" {
		return ""
	}
	rawHost := trimmed
	if strings.Contains(trimmed, "://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return ""
		}
		rawHost = u.Hostname()
	}
	rawHost = strings.TrimRight(strings.Trim(rawHost, "[]"), ".")
	if rawHost == "" {
		return ""
	}
	if addr, err := netip.ParseAddr(rawHost); err == nil {
		return addr.Unmap().String()
	}
	if canon, ok := canonicalizeHostnameLabels(rawHost); ok {
		return canon
	}
	return strings.ToLower(rawHost)
}

// IsRobotsBypassHostAllowed reports whether hostOrURL matches an entry in allowlist (exact or subdomain) and is not a
// strict_robots adapter host.
func IsRobotsBypassHostAllowed(hostOrURL string, allowlist []string) bool {
	if len(allowlist) == 0 {
		return false
	}
	h := extractCanonicalTargetHost(hostOrURL)
	if h == "" {
		return false
	}
	if extract.ResolveAdapterPolicyForURL("https://" + h + "/").StrictRobots {
		return false
	}
	for _, rawAllowed := range allowlist {
		allowed := normalizeLenientHostEntry(rawAllowed)
		if allowed == "" {
			continue
		}
		if h == allowed || strings.HasSuffix(h, "."+allowed) {
			return true
		}
	}
	return false
}

// CheckCallRobotsBypassPolicy evaluates a raw FetchCall JSON body against the Hub's effective robots_bypass_hosts.
func CheckCallRobotsBypassPolicy(rawCallBody string, allowlist []string) RobotsBypassCallDecision {
	var parsed struct {
		Options *struct {
			RespectRobots *bool `json:"respectRobots"`
			Robots        *bool `json:"robots"`
		} `json:"options"`
		Requests []struct {
			URL      string `json:"url"`
			Interact *struct {
				SessionID string `json:"sessionId"`
			} `json:"interact"`
		} `json:"requests"`
	}
	if err := json.Unmarshal([]byte(rawCallBody), &parsed); err != nil {
		// Downstream handler reports bad_json.
		return RobotsBypassCallDecision{OK: true, BypassedHosts: []string{}}
	}

	respect := true
	if parsed.Options != nil {
		if parsed.Options.RespectRobots != nil {
			respect = *parsed.Options.RespectRobots
		} else if parsed.Options.Robots != nil {
			respect = *parsed.Options.Robots
		}
	}
	if respect {
		return RobotsBypassCallDecision{OK: true, BypassedHosts: []string{}}
	}

	bypassed := make([]string, 0, len(parsed.Requests))
	seen := make(map[string]bool, len(parsed.Requests))
	for i, req := range parsed.Requests {
		if req.Interact != nil && strings.TrimSpace(req.Interact.SessionID) != "" && strings.TrimSpace(req.URL) == "" {
			return RobotsBypassCallDecision{
				OK:      false,
				Error:   "robots_required",
				Message: fmt.Sprintf("request %d: disabling robots.txt is not permitted on interact sessions", i),
			}
		}
		host := extractCanonicalTargetHost(req.URL)
		if host == "" || !strings.Contains(req.URL, "://") {
			continue
		}
		if extract.ResolveAdapterPolicyForURL("https://" + host + "/").StrictRobots {
			return RobotsBypassCallDecision{
				OK:      false,
				Error:   "robots_required",
				Message: fmt.Sprintf("request %d: disabling robots.txt is not permitted for strict-robots host '%s'", i, host),
			}
		}
		if !IsRobotsBypassHostAllowed(host, allowlist) {
			return RobotsBypassCallDecision{
				OK:      false,
				Error:   "robots_required",
				Message: fmt.Sprintf("request %d: disabling robots.txt is not permitted for host '%s'", i, host),
			}
		}
		if !seen[host] {
			seen[host] = true
			bypassed = append(bypassed, host)
		}
	}
	return RobotsBypassCallDecision{OK: true, BypassedHosts: bypassed}
}
