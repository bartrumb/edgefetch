package otlp

import (
	"net/url"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

const (
	// MaxProblemBytes bounds the crawler.problem attribute of a fetch.
	MaxProblemBytes = 200

	maxErrorBytes     = 256
	maxAttributeBytes = 512
	// maxReadBytes bounds regex scans after O(N) URL scrubbing; maxInputBytes caps raw URL/error inputs before O(N) URL scrubbing.
	maxReadBytes  = 4096
	maxInputBytes = 128 << 10

	redacted = "[REDACTED]"
)

const secretNames = `api[_.-]?key|web[_.-]?key|registration[_.-]?key|authorization[_.-]?key|subscription[_.-]?key|passkey|auth[_.-]?key|` +
	`access[_.-]?token|refresh[_.-]?token|client[_.-]?secret|token|secret|password|passwd|pwd|signature|sig`

// The patterns are compiled on first use, because most runs of the WASM engine never need them.
var patterns = sync.OnceValue(func() (p struct {
	secretKey, userIDKey, urlKey, tokenCountKey                     *regexp.Regexp
	assignment, userID, prefixedCode, code, bearer, basic, hubToken *regexp.Regexp
}) {
	const (
		assign = `["']?[ \t]*(?:[:=]|%3[Dd])[ \t]*["']?)`
		value  = "([^\\s&\"'`,;)\\]}]+)"
	)
	p.secretKey = regexp.MustCompile(`(?i)token|secret|password|authorization|cookie|api[_.-]?key|web[_.-]?key|registration[_.-]?key|` +
		`subscription[_.-]?key|passkey|auth[_.-]?key|credential|private[_.-]?key|bearer|csrf|sealed|verifier|session[_.-]?id`)
	// The key of one statistics API is called UserID. `userId` and `user_id` are ours and stay.
	p.userIDKey = regexp.MustCompile(`(?:^|[._-])UserID$`)
	p.urlKey = regexp.MustCompile(`(?i)^(?:url\.full|http\.url|url|target\.url|origin\.url)$`)
	p.tokenCountKey = regexp.MustCompile(`(?i)(?:^|[._-])tokens$`)
	p.assignment = regexp.MustCompile(`(?i)(\b[a-z0-9_.-]{0,32}(?:` + secretNames + `)` + assign + value)
	p.userID = regexp.MustCompile(`(\bUserID` + assign + value)
	p.prefixedCode = regexp.MustCompile(`(?i)(\b[a-z0-9_.-]{1,32}code` + assign + value)
	// A bare sign-in code is long. `status code: 403` is not one.
	p.code = regexp.MustCompile("(?i)(\\bcode" + assign + "([^\\s&\"'`,;)\\]}]{8,})")
	p.bearer = regexp.MustCompile(`(?i)(\bBearer(?:[ \t]*:[ \t]*|[ \t]+))(\S+)`)
	p.basic = regexp.MustCompile(`(?i)(\bBasic(?:[ \t]*:[ \t]*|[ \t]+))(\S+)`)
	p.hubToken = regexp.MustCompile(`()(\b(?:efc|efa|efr)_[A-Za-z0-9_-]{8,})`)
	return p
})

// Redact returns a span without secrets, sign-in data and the query strings of addresses, and with bounded texts.
func Redact(s Span) Span {
	s.ErrorMessage = ErrorText(s.ErrorMessage)
	if s.Attributes == nil {
		return s
	}
	p := patterns()
	attributes := make(map[string]any, len(s.Attributes))
	for key, value := range s.Attributes {
		isSecret := p.secretKey.MatchString(key) || p.userIDKey.MatchString(key)
		text, isText := value.(string)
		if isText {
			switch {
			case isSecret:
				attributes[key] = redacted
			case p.urlKey.MatchString(key):
				attributes[key] = URL(text)
			default:
				attributes[key] = truncate(Text(text), maxAttributeBytes)
			}
			continue
		}
		_, isBool := value.(bool)
		validPrimitive := attributeValue(value) != nil
		isTokenCount := validPrimitive && !isBool && p.tokenCountKey.MatchString(key)
		if isSecret && !isBool && !isTokenCount {
			attributes[key] = redacted
		} else if validPrimitive {
			attributes[key] = value
		}
	}
	s.Attributes = attributes
	return s
}

// URL returns an address without credentials, query string, fragment and the one-time tokens some paths hold.
func URL(raw string) string {
	raw = strings.TrimSpace(raw)
	hasBlob := false
	for len(raw) >= 5 && strings.EqualFold(raw[:5], "blob:") {
		hasBlob = true
		raw = strings.TrimSpace(raw[5:])
	}
	raw = truncate(raw, maxInputBytes)
	if raw == "" {
		if hasBlob {
			return "blob:"
		}
		return ""
	}
	cleaned := truncate(politeness.SanitizeURL(raw), maxReadBytes)
	if u, err := url.Parse(cleaned); err == nil && u.Scheme != "" && u.Host != "" {
		if u.Path != "" {
			u.Path = redactInlineSecrets(u.Path)
			u.RawPath = ""
		}
		cleaned = u.String()
	} else {
		cleaned = redactInlineSecrets(cleaned)
	}
	if hasBlob {
		return truncate("blob:"+cleaned, maxAttributeBytes)
	}
	return truncate(cleaned, maxAttributeBytes)
}

// Text returns a text without the secrets in it and without the query strings of the addresses in it.
func Text(s string) string {
	if s == "" {
		return ""
	}
	return redactInlineSecrets(truncate(politeness.RedactEmbeddedURLs(truncate(s, maxInputBytes)), maxReadBytes))
}

// ErrorText prepares an error message for a span or a caller reply: trimmed, without secrets, at most 256 bytes.
func ErrorText(s string) string {
	return truncate(Text(strings.TrimSpace(s)), maxErrorBytes)
}

func redactInlineSecrets(s string) string {
	p := patterns()
	for _, re := range []*regexp.Regexp{p.bearer, p.basic, p.hubToken, p.assignment, p.userID, p.prefixedCode, p.code} {
		s = replaceValue(re, s)
	}
	return s
}

// replaceValue redacts the second group of each match, unless it already is.
func replaceValue(re *regexp.Regexp, s string) string {
	var out strings.Builder
	end := 0
	for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
		from, to := m[4], m[5]
		if from < end {
			continue
		}
		if strings.EqualFold(s[from:to], redacted) {
			continue
		}
		if strings.EqualFold(s[from:to], redacted[:len(redacted)-1]) && to < len(s) && s[to] == ']' {
			after := to + 1
			for after < len(s) && strings.ContainsRune(")]}\"'", rune(s[after])) {
				after++
			}
			if after == len(s) || strings.ContainsRune(" \t\r\n&`,;", rune(s[after])) {
				continue
			}
			for to < len(s) && !strings.ContainsRune(" \t\r\n&\"'`,;", rune(s[to])) {
				to++
			}
		}
		out.WriteString(s[end:from])
		out.WriteString(redacted)
		end = to
	}
	if end == 0 {
		return s
	}
	out.WriteString(s[end:])
	return out.String()
}

// Problem prepares what went wrong with a fetch for its span: one line of at most [MaxProblemBytes] bytes, without secrets.
func Problem(problem string) string {
	oneLine := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, Text(truncate(problem, 4*MaxProblemBytes)))
	return strings.TrimSpace(truncate(strings.TrimSpace(oneLine), MaxProblemBytes))
}

// truncate cuts s to at most limit bytes without splitting a character.
func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
