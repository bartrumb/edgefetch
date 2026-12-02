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

func isDisallowedCompatibilityIDNARune(r rune) bool {
	if r == 0x00AA || r == 0x00B2 || r == 0x00B3 || r == 0x00B5 || r == 0x00B9 || r == 0x00BA {
		return true
	}
	if r == 0x0130 || r == 0x0149 || r == 0x017F || r == 0x037A {
		return true
	}
	if (r >= 0x1D2C && r <= 0x1D6A) || r == 0x1D78 || (r >= 0x1D9B && r <= 0x1DBF) {
		return true
	}
	if (r >= 0x2070 && r <= 0x209F) || (r >= 0x2100 && r <= 0x218F) || (r >= 0x2460 && r <= 0x24FF) {
		return true
	}
	if (r >= 0x2C7C && r <= 0x2C7D) || (r >= 0x3200 && r <= 0x33FF) || (r >= 0xA770 && r <= 0xA770) || (r >= 0xA7F8 && r <= 0xA7F9) {
		return true
	}
	if (r >= 0xF900 && r <= 0xFDFF) || (r >= 0xFE30 && r <= 0xFE6F) || (r >= 0xFE70 && r <= 0xFFEF) {
		return true
	}
	if (r >= 0x1D400 && r <= 0x1D7FF) || (r >= 0x1F100 && r <= 0x1F2FF) || (r >= 0x2F800 && r <= 0x2FA1F) {
		return true
	}
	return false
}

func isValidIDNARune(r rune) bool {
	if r < 0x80 {
		return (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-'
	}
	if r == 0xFFFD || !utf8.ValidRune(r) || isMCPSmugglingRune(r) || isDisallowedCompatibilityIDNARune(r) {
		return false
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

func normalizeIDNADots(raw string) string {
	hasDotVariant := false
	for i := 0; i < len(raw); i++ {
		if raw[i] >= 0xE3 {
			hasDotVariant = true
			break
		}
	}
	if !hasDotVariant {
		return raw
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch r {
		case 0x3002, 0xFF0E, 0xFF61:
			b.WriteByte('.')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func decodePunycodeBody(encoded string) ([]rune, bool) {
	if encoded == "" || len(encoded) > 59 {
		return nil, false
	}
	sep := strings.LastIndexByte(encoded, '-')
	if sep == len(encoded)-1 {
		// Trailing '-' with zero non-ASCII bootstring deltas is never a valid A-label.
		return nil, false
	}
	out := make([]rune, 0, len(encoded)+4)
	idx := 0
	if sep >= 0 {
		for i := 0; i < sep; i++ {
			b := encoded[i]
			if !((b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '-') {
				return nil, false
			}
			out = append(out, rune(b))
		}
		idx = sep + 1
	}
	n := punyInitialN
	i := 0
	bias := punyInitialBias
	decodedNonASCII := 0
	for idx < len(encoded) {
		if len(out) >= MaxRobotsBypassHostLen {
			return nil, false
		}
		oldi := i
		w := 1
		for k := punyBase; ; k += punyBase {
			if idx >= len(encoded) {
				return nil, false
			}
			digit, ok := punyDecodeDigit(encoded[idx])
			idx++
			if !ok {
				return nil, false
			}
			if digit > (math.MaxInt32-i)/w {
				return nil, false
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
				return nil, false
			}
			w *= punyBase - t
		}
		outLen := len(out) + 1
		bias = punyAdaptBias(i-oldi, outLen, oldi == 0)
		if i/outLen > math.MaxInt32-n {
			return nil, false
		}
		n += i / outLen
		i %= outLen
		if n < 0x80 || n > unicode.MaxRune || !utf8.ValidRune(rune(n)) {
			return nil, false
		}
		decodedNonASCII++
		out = append(out, 0)
		copy(out[i+1:], out[i:])
		out[i] = rune(n)
		i++
	}
	if decodedNonASCII == 0 || len(out) == 0 {
		return nil, false
	}
	return out, true
}

func canonicalizePureASCIILabel(lower string) (string, bool) {
	if lower == "" || len(lower) > 63 || lower[0] == '-' || lower[len(lower)-1] == '-' {
		return "", false
	}
	for i := 0; i < len(lower); i++ {
		c := lower[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
			return "", false
		}
	}
	if len(lower) >= 4 && lower[2] == '-' && lower[3] == '-' {
		return "", false
	}
	return lower, true
}

func canonicalizeValidatedUnicodeRunes(runes []rune) (string, bool) {
	if len(runes) == 0 || runes[0] == '-' || runes[len(runes)-1] == '-' || unicode.IsMark(runes[0]) {
		return "", false
	}
	hasNonASCII := false
	for _, r := range runes {
		if !isValidIDNARune(r) {
			return "", false
		}
		if r >= 0x80 {
			hasNonASCII = true
		}
	}
	if !hasNonASCII {
		var sb strings.Builder
		sb.Grow(len(runes))
		for _, r := range runes {
			sb.WriteByte(byte(r))
		}
		return canonicalizePureASCIILabel(sb.String())
	}
	// UTS #46 §4.1 V2: U-labels must not contain "--" in the 3rd and 4th character positions.
	if len(runes) >= 4 && runes[2] == '-' && runes[3] == '-' {
		return "", false
	}
	ascii, ok := encodePunycode(runes)
	if !ok || len(ascii) <= 4 || len(ascii) > 63 {
		return "", false
	}
	return ascii, true
}

func canonicalizeDNSLabel(rawLabel string) (string, bool) {
	if rawLabel == "" || len(rawLabel) > MaxRobotsBypassHostLen || !utf8.ValidString(rawLabel) {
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
			decoded, ok := decodePunycodeBody(lower[4:])
			if !ok {
				return "", false
			}
			// Require exact RFC 3492 bootstring bijection and pre-lowercased U-label runes (RFC 5891 / UTS #46).
			reEnc, ok := encodePunycode(decoded)
			if !ok || reEnc != lower {
				return "", false
			}
			for _, r := range decoded {
				if isDisallowedCompatibilityIDNARune(r) || isMCPSmugglingRune(r) || unicode.ToLower(r) != r {
					return "", false
				}
			}
			return canonicalizeValidatedUnicodeRunes(decoded)
		}
		return canonicalizePureASCIILabel(lower)
	}

	runes := make([]rune, 0, len(rawLabel))
	for _, r := range rawLabel {
		if isDisallowedCompatibilityIDNARune(r) || isMCPSmugglingRune(r) {
			return "", false
		}
		lr := unicode.ToLower(r)
		if !isValidIDNARune(lr) {
			return "", false
		}
		runes = append(runes, lr)
	}
	return canonicalizeValidatedUnicodeRunes(runes)
}

// CanonicalizeHostnameLabels canonicalizes a dot-separated DNS hostname (including IDNA fullwidth dot separators and
// RFC 3492 Punycode labels) to lowercase ASCII without performing public-suffix or allowlist policy checks.
func CanonicalizeHostnameLabels(raw string) (string, bool) {
	return canonicalizeHostnameLabels(raw)
}

func canonicalizeHostnameLabels(raw string) (string, bool) {
	if raw == "" || len(raw) > MaxRobotsBypassHostLen*4 || !utf8.ValidString(raw) || hasWhitespaceOrControl(raw) {
		return "", false
	}
	raw = normalizeIDNADots(raw)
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

// CanonicalizeRobotsBypassHost validates and canonicalizes a single external public domain name for robots_bypass_hosts.
func CanonicalizeRobotsBypassHost(raw string) (string, error) {
	canon, hErr := ValidateAdminRobotsBypassHost(raw, false)
	if hErr != nil {
		return "", fmt.Errorf("%s: %s", hErr.Error, hErr.Message)
	}
	return canon, nil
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

	normalizedRaw := normalizeIDNADots(raw)

	// Check bracketed IPv6, bare IPv6, IPv4, and port suffixes before DNS label checks.
	// External public domain names ONLY: ALL IP literals (private, loopback, link-local, ULA, Supervisor, CGNAT, or public)
	// are unconditionally rejected regardless of allowPrivate.
	_ = allowPrivate
	if strings.HasPrefix(normalizedRaw, "[") {
		if strings.HasSuffix(normalizedRaw, "]") {
			inner := normalizedRaw[1 : len(normalizedRaw)-1]
			if _, err := netip.ParseAddr(inner); err == nil {
				return "", &RobotsBypassError{
					Status:  400,
					Error:   "ip_literal_not_allowed",
					Message: fmt.Sprintf("IP address literals are not permitted in robots_bypass_hosts (%q); external public domain names only.", raw),
				}
			}
		}
		if strings.Contains(normalizedRaw, "]:") {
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

	if _, err := netip.ParseAddr(normalizedRaw); err == nil {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "ip_literal_not_allowed",
			Message: fmt.Sprintf("IP address literals are not permitted in robots_bypass_hosts (%q); external public domain names only.", raw),
		}
	}

	if strings.ContainsRune(normalizedRaw, ':') {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "port_not_allowed",
			Message: fmt.Sprintf("Port numbers are not permitted in robots_bypass_hosts (%q); enter a bare hostname.", raw),
		}
	}

	if ipKind := classifyIPLiteralHost(normalizedRaw); ipKind != "" {
		return "", &RobotsBypassError{
			Status:  400,
			Error:   "ip_literal_not_allowed",
			Message: fmt.Sprintf("IP address literals and numeric IPv4 forms are not permitted in robots_bypass_hosts (%q).", raw),
		}
	}

	canon, ok := canonicalizeHostnameLabels(normalizedRaw)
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
	if h == "" || len(h) > MaxRobotsBypassHostLen*4 || !utf8.ValidString(h) || h == "[]" || h == "*" || strings.EqualFold(h, "none") {
		return ""
	}
	if strings.ContainsRune(h, '@') {
		return ""
	}
	if strings.Contains(h, "://") {
		u, err := url.Parse(h)
		if err != nil || u.User != nil {
			return ""
		}
		h = u.Hostname()
	}
	h = normalizeIDNADots(h)
	h = strings.TrimPrefix(h, "*.")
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
	if trimmed == "" || !utf8.ValidString(trimmed) {
		return ""
	}
	rawHost := trimmed
	if strings.Contains(trimmed, "://") {
		u, err := url.Parse(trimmed)
		if err != nil || u.User != nil {
			return ""
		}
		rawHost = u.Hostname()
	} else if strings.ContainsAny(trimmed, `@/\?#`) {
		return ""
	}
	rawHost = strings.TrimRight(normalizeIDNADots(strings.Trim(rawHost, "[]")), ".")
	if rawHost == "" {
		return ""
	}
	if _, err := netip.ParseAddr(rawHost); err == nil {
		return ""
	}
	if classifyIPLiteralHost(rawHost) != "" {
		return ""
	}
	canon, ok := canonicalizeHostnameLabels(rawHost)
	if !ok {
		return ""
	}
	return canon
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
		if !strings.Contains(req.URL, "://") {
			continue
		}
		host := extractCanonicalTargetHost(req.URL)
		if host == "" {
			if u, uErr := url.Parse(strings.TrimSpace(req.URL)); uErr == nil && u.User == nil && u.Hostname() != "" {
				return RobotsBypassCallDecision{
					OK:      false,
					Error:   "robots_required",
					Message: fmt.Sprintf("request %d: disabling robots.txt is not permitted for host '%s'", i, strings.ToLower(u.Hostname())),
				}
			}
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
