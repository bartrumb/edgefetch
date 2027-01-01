package extract

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// DefaultWikipediaMaxAgeMs is the default 24-hour cache freshness window for Wikipedia articles.
	DefaultWikipediaMaxAgeMs = 24 * 60 * 60_000
	// DefaultWikipediaHourlyArticleLimit is the polite single-article ceiling per caller per Wikimedia host per hour.
	DefaultWikipediaHourlyArticleLimit = 200

	wikimediaEnterpriseURLWiki = "https://enterprise.wikimedia.com/"
	wikimediaDumpsURLWiki      = "https://dumps.wikimedia.org/"
)

// ParsedWikipediaArticle holds the normalized canonical components of a Wikipedia article URL.
type ParsedWikipediaArticle struct {
	CanonicalURL     string `json:"canonicalUrl"`
	Host             string `json:"host"`
	Lang             string `json:"lang"`
	Title            string `json:"title"`
	EncodedTitle     string `json:"encodedTitle"`
	SectionAnchor    string `json:"sectionAnchor,omitempty"`
	CanonicalTitle   string `json:"canonicalTitle,omitempty"`
	UnderscoredTitle string `json:"underscoredTitle,omitempty"`
}

var (
	wikipediaLangReWiki               = newLazyRegexp(`(?i)^[a-z]{2,12}(?:-[a-z0-9]{1,12}){0,2}$`)
	reQueryDisallowedWiki             = newLazyRegexp(`(?i)[?&](?:diff|veaction)=`)
	rePositiveNumericIDWiki           = newLazyRegexp(`^0*([1-9][0-9]{0,14})$`)
	rePercentDotOnlyWiki              = newLazyRegexp(`(?i)^(?:%2e|\.)+$`)
	reGuessDisallowedWiki             = newLazyRegexp(`(?i)(?:^|\s)(?:site:|filetype:|intitle:|inurl:|OR\b|AND\b|NOT\b|-)|\bhttps?://|["*?]`)
	reGuessUpperOrPunctWiki           = newLazyRegexp(`[A-Z0-9/.+-]`)
	reGuessAllUpperDigitWiki          = newLazyRegexp(`^[A-Z0-9]+$`)
	nonEditionWikipediaSubdomainsWiki = map[string]bool{
		"www":        true,
		"m":          true,
		"zero":       true,
		"wap":        true,
		"mobile":     true,
		"login":      true,
		"auth":       true,
		"donate":     true,
		"thankyou":   true,
		"nostalgia":  true,
		"ten":        true,
		"test":       true,
		"test2":      true,
		"outreach":   true,
		"wikimania":  true,
		"foundation": true,
		"species":    true,
		"commons":    true,
		"meta":       true,
		"incubator":  true,
		"quality":    true,
		"strategy":   true,
		"usability":  true,
		"wg-en":      true,
	}
	disallowedWikipediaNamespacesWiki = map[string]bool{
		"special":                true,
		"talk":                   true,
		"user":                   true,
		"user_talk":              true,
		"wikipedia":              true,
		"wikipedia_talk":         true,
		"project":                true,
		"project_talk":           true,
		"file":                   true,
		"file_talk":              true,
		"image":                  true,
		"image_talk":             true,
		"media":                  true,
		"mediawiki":              true,
		"mediawiki_talk":         true,
		"template":               true,
		"template_talk":          true,
		"help":                   true,
		"help_talk":              true,
		"category":               true,
		"category_talk":          true,
		"portal":                 true,
		"portal_talk":            true,
		"draft":                  true,
		"draft_talk":             true,
		"timedtext":              true,
		"timedtext_talk":         true,
		"module":                 true,
		"module_talk":            true,
		"book":                   true,
		"book_talk":              true,
		"gadget":                 true,
		"gadget_talk":            true,
		"gadget_definition":      true,
		"topic":                  true,
		"spezial":                true,
		"diskussion":             true,
		"benutzer":               true,
		"benutzerin":             true,
		"benutzer_diskussion":    true,
		"datei":                  true,
		"datei_diskussion":       true,
		"vorlage":                true,
		"hilfe":                  true,
		"kategorie":              true,
		"spécial":                true,
		"discussion":             true,
		"utilisateur":            true,
		"utilisatrice":           true,
		"discussion_utilisateur": true,
		"fichier":                true,
		"modèle":                 true,
		"aide":                   true,
		"catégorie":              true,
		"portail":                true,
		"projet":                 true,
		"sujet":                  true,
		"especial":               true,
		"discusión":              true,
		"usuario":                true,
		"usuaria":                true,
		"usuario_discusión":      true,
		"archivo":                true,
		"plantilla":              true,
		"ayuda":                  true,
		"categoría":              true,
		"speciale":               true,
		"discussione":            true,
		"utente":                 true,
		"discussioni_utente":     true,
		"aiuto":                  true,
		"categoria":              true,
		"progetto":               true,
		"usuário":                true,
		"usuária":                true,
		"ficheiro":               true,
		"predefinição":           true,
		"ajuda":                  true,
		"特別":                     true,
		"ノート":                    true,
		"利用者":                    true,
		"ファイル":                   true,
		"служебная":              true,
		"обсуждение":             true,
		"участник":               true,
		"файл":                   true,
		"шаблон":                 true,
		"категория":              true,
	}
	stopLowerWordsWiki = map[string]bool{
		"of":   true,
		"the":  true,
		"in":   true,
		"on":   true,
		"and":  true,
		"for":  true,
		"to":   true,
		"a":    true,
		"an":   true,
		"by":   true,
		"at":   true,
		"from": true,
		"with": true,
	}
)

func hasSubdomainWiki(host, suffix string) bool {
	return strings.HasSuffix(host, suffix) && len(host) > len(suffix)
}

// IsWikipediaHost reports whether rawHost is wikipedia.org or a subdomain of wikipedia.org.
func IsWikipediaHost(rawHost string) bool {
	h := strings.TrimRight(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	return h == "wikipedia.org" || hasSubdomainWiki(h, ".wikipedia.org")
}

// IsWikimediaHost reports whether rawHost belongs to Wikipedia or a sister Wikimedia project domain.
func IsWikimediaHost(rawHost string) bool {
	h := strings.TrimRight(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	if h == "" {
		return false
	}
	return IsWikipediaHost(h) ||
		h == "wikimedia.org" || hasSubdomainWiki(h, ".wikimedia.org") ||
		h == "wiktionary.org" || hasSubdomainWiki(h, ".wiktionary.org") ||
		h == "wikibooks.org" || hasSubdomainWiki(h, ".wikibooks.org") ||
		h == "wikiquote.org" || hasSubdomainWiki(h, ".wikiquote.org") ||
		h == "wikisource.org" || hasSubdomainWiki(h, ".wikisource.org") ||
		h == "wikiversity.org" || hasSubdomainWiki(h, ".wikiversity.org") ||
		h == "wikivoyage.org" || hasSubdomainWiki(h, ".wikivoyage.org") ||
		h == "wikidata.org" || hasSubdomainWiki(h, ".wikidata.org") ||
		h == "mediawiki.org" || hasSubdomainWiki(h, ".mediawiki.org")
}

// ExtractWikipediaLangFromHost extracts the canonical language edition code from `<lang>.wikipedia.org`
// or `<lang>.m.wikipedia.org`, returning `""` for non-edition hosts (`www`, `meta`, `commons`, etc.).
func ExtractWikipediaLangFromHost(rawHost string) string {
	h := strings.TrimRight(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	if !hasSubdomainWiki(h, ".wikipedia.org") {
		return ""
	}
	sub := h[:len(h)-len(".wikipedia.org")]
	cleanSub := sub
	if strings.HasSuffix(sub, ".m") {
		cleanSub = sub[:len(sub)-2]
	}
	if cleanSub == "" || nonEditionWikipediaSubdomainsWiki[cleanSub] || !wikipediaLangReWiki.MatchString(cleanSub) {
		return ""
	}
	return cleanSub
}

// NormalizeWikipediaLang validates and normalizes a Wikipedia language code, returning fallback (default "en") when invalid.
func NormalizeWikipediaLang(rawLang, fallback string) string {
	if fallback == "" {
		fallback = "en"
	}
	clean := strings.ToLower(strings.TrimSpace(rawLang))
	if clean != "" && !nonEditionWikipediaSubdomainsWiki[clean] && wikipediaLangReWiki.MatchString(clean) {
		return clean
	}
	return fallback
}

func safeDecodeWikiSegmentWiki(seg string) string {
	if strings.IndexByte(seg, '%') < 0 {
		return seg
	}
	decoded, err := url.PathUnescape(seg)
	if err != nil || !utf8.ValidString(decoded) {
		return seg
	}
	return decoded
}

func hasUnsafeWikiTitlePathSegmentsWiki(rawOrDecoded string) bool {
	parts := strings.Split(rawOrDecoded, "/")
	for _, part := range parts {
		clean := strings.TrimSpace(part)
		if clean == "" || clean == "." || clean == ".." {
			return true
		}
		if rePercentDotOnlyWiki.MatchString(clean) {
			return true
		}
	}
	return false
}

func collapseSpacesToUnderscoreWiki(s string, collapseUnderscores bool) string {
	var b strings.Builder
	b.Grow(len(s))
	lastUnderscore := false
	inSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !inSpace {
				if !collapseUnderscores || !lastUnderscore {
					b.WriteByte('_')
					lastUnderscore = true
				}
				inSpace = true
			}
			continue
		}
		inSpace = false
		if r == '_' {
			if collapseUnderscores && lastUnderscore {
				continue
			}
			b.WriteByte('_')
			lastUnderscore = true
			continue
		}
		lastUnderscore = false
		b.WriteRune(r)
	}
	return b.String()
}

func collapseWikiTitleSpacesWiki(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inSpace := false
	for _, r := range s {
		if r == '_' || unicode.IsSpace(r) {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func upperFirstRuneWiki(s string) string {
	if s == "" {
		return ""
	}
	r, width := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError && width <= 1 {
		return s
	}
	return strings.ToUpper(string(r)) + s[width:]
}

func isWikiPathUnescapedByteWiki(c byte) bool {
	if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
		return true
	}
	switch c {
	case '-', '_', '.', '!', '~', '*', '\'', '(', ')', ':', ',':
		return true
	}
	return false
}

func encodeWikiSegmentPartWiki(part string) string {
	const hexUpper = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(part) + 8)
	for i := 0; i < len(part); i++ {
		c := part[i]
		if isWikiPathUnescapedByteWiki(c) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexUpper[c>>4])
			b.WriteByte(hexUpper[c&0x0F])
		}
	}
	return b.String()
}

func encodeCanonicalWikiTitlePathWiki(decodedTitle string) string {
	trimmed := strings.TrimSpace(decodedTitle)
	underscored := collapseSpacesToUnderscoreWiki(trimmed, true)
	if underscored == "" || strings.HasPrefix(underscored, ":") || hasUnsafeWikiTitlePathSegmentsWiki(underscored) {
		return ""
	}
	titled := upperFirstRuneWiki(underscored)
	segments := strings.Split(titled, "/")
	for i, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return ""
		}
		segments[i] = encodeWikiSegmentPartWiki(seg)
	}
	return strings.Join(segments, "/")
}

// IsDisallowedWikipediaTitle reports whether decodedTitle is empty, contains unsafe path segments,
// or targets a non-article MediaWiki namespace (`Special:`, `Talk:`, `User:`, `Wikipedia:`, `File:`, localized equivalents, etc.).
func IsDisallowedWikipediaTitle(decodedTitle string) bool {
	rawTrimmed := strings.TrimSpace(decodedTitle)
	if rawTrimmed == "" || strings.HasPrefix(rawTrimmed, ":") || hasUnsafeWikiTitlePathSegmentsWiki(rawTrimmed) {
		return true
	}
	trimmed := strings.TrimLeft(collapseSpacesToUnderscoreWiki(rawTrimmed, false), "_")
	if trimmed == "" || strings.HasPrefix(trimmed, ":") {
		return true
	}
	colonIdx := strings.IndexByte(trimmed, ':')
	if colonIdx <= 0 {
		return false
	}
	prefix := strings.ToLower(strings.TrimRight(trimmed[:colonIdx], "_"))
	if prefix == "" {
		return true
	}
	if disallowedWikipediaNamespacesWiki[prefix] {
		return true
	}
	if strings.HasSuffix(prefix, "_talk") || strings.HasSuffix(prefix, "_diskussion") || strings.HasSuffix(prefix, "_discusión") {
		return true
	}
	return false
}

type queryPairWiki struct {
	key string
	val string
}

type rawWikiURLPartsWiki struct {
	scheme        string
	hostname      string
	pathname      string
	rawSearch     string
	queryPairs    []queryPairWiki
	sectionAnchor string
}

func decodeFormComponentWiki(raw string) string {
	replaced := strings.ReplaceAll(raw, "+", " ")
	if strings.IndexByte(replaced, '%') < 0 {
		return replaced
	}
	var out strings.Builder
	out.Grow(len(replaced))
	for i := 0; i < len(replaced); i++ {
		if replaced[i] == '%' && i+2 < len(replaced) {
			hi := hexValWiki(replaced[i+1])
			lo := hexValWiki(replaced[i+2])
			if hi >= 0 && lo >= 0 {
				out.WriteByte(byte(hi<<4 | lo))
				i += 2
				continue
			}
		}
		out.WriteByte(replaced[i])
	}
	s := out.String()
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}

func hexValWiki(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	default:
		return -1
	}
}

func parseRawWikiURLPartsWiki(rawURL string) *rawWikiURLPartsWiki {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return nil
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 || s[i] == 0x7F {
			return nil
		}
	}

	var scheme, rest string
	if len(s) > 8 && strings.EqualFold(s[:8], "https://") {
		scheme = "https"
		rest = s[8:]
	} else if len(s) > 7 && strings.EqualFold(s[:7], "http://") {
		scheme = "http"
		rest = s[7:]
	} else {
		return nil
	}

	var rawFragment string
	if hashIdx := strings.IndexByte(rest, '#'); hashIdx >= 0 {
		rawFragment = rest[hashIdx+1:]
		rest = rest[:hashIdx]
	}

	var rawSearch string
	if qIdx := strings.IndexByte(rest, '?'); qIdx >= 0 {
		qPart := rest[qIdx+1:]
		if qPart != "" {
			rawSearch = "?" + qPart
		}
		rest = rest[:qIdx]
	}

	var authority, pathname string
	if slashIdx := strings.IndexByte(rest, '/'); slashIdx >= 0 {
		authority = rest[:slashIdx]
		pathname = rest[slashIdx:]
	} else {
		authority = rest
		pathname = "/"
	}

	if authority == "" || strings.ContainsAny(authority, "@\\") {
		return nil
	}
	if colonIdx := strings.IndexByte(authority, ':'); colonIdx >= 0 {
		port := authority[colonIdx+1:]
		authority = authority[:colonIdx]
		if !((scheme == "https" && port == "443") || (scheme == "http" && port == "80")) {
			return nil
		}
	}
	if authority == "" {
		return nil
	}

	var pairs []queryPairWiki
	if len(rawSearch) > 1 {
		for _, seg := range strings.Split(rawSearch[1:], "&") {
			if seg == "" {
				continue
			}
			var k, v string
			if eq := strings.IndexByte(seg, '='); eq >= 0 {
				k = decodeFormComponentWiki(seg[:eq])
				v = decodeFormComponentWiki(seg[eq+1:])
			} else {
				k = decodeFormComponentWiki(seg)
			}
			pairs = append(pairs, queryPairWiki{key: k, val: v})
		}
	}

	anchor := ""
	if rawFragment != "" {
		anchor = strings.TrimSpace(safeDecodeWikiSegmentWiki(rawFragment))
	}

	return &rawWikiURLPartsWiki{
		scheme:        scheme,
		hostname:      authority,
		pathname:      pathname,
		rawSearch:     rawSearch,
		queryPairs:    pairs,
		sectionAnchor: anchor,
	}
}

func getAllQueryParamsWiki(pairs []queryPairWiki, key string) []string {
	var out []string
	for _, p := range pairs {
		if p.key == key {
			out = append(out, p.val)
		}
	}
	return out
}

func lastQueryParamWiki(pairs []queryPairWiki, key string) (string, bool) {
	vals := getAllQueryParamsWiki(pairs, key)
	if len(vals) == 0 {
		return "", false
	}
	return vals[len(vals)-1], true
}

func parsePositiveWikiNumericIDWiki(raw string) string {
	m := rePositiveNumericIDWiki.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// ParseWikipediaArticleURL parses and canonicalizes a Wikipedia article URL (`https://<lang>.wikipedia.org/wiki/<Title>`,
// mobile `<lang>.m.wikipedia.org`, and `/w/index.php?title=` or `?oldid=`/`?curid=`), returning nil for non-Wikipedia URLs,
// credentials, `/w/api.php`, `/w/rest.php`, non-view/render actions, diffs, traversal paths, or disallowed namespaces.
func ParseWikipediaArticleURL(rawURL string) *ParsedWikipediaArticle {
	u := parseRawWikiURLPartsWiki(rawURL)
	if u == nil {
		return nil
	}
	lang := ExtractWikipediaLangFromHost(u.hostname)
	if lang == "" {
		return nil
	}
	host := lang + ".wikipedia.org"

	if u.rawSearch != "" {
		if reQueryDisallowedWiki.MatchString(u.rawSearch) {
			return nil
		}
		for _, rawAct := range getAllQueryParamsWiki(u.queryPairs, "action") {
			act := strings.ToLower(strings.TrimSpace(rawAct))
			if act != "" && act != "view" && act != "render" {
				return nil
			}
		}
	}

	var rawTitleCandidate string
	isWikiPath := strings.HasPrefix(u.pathname, "/wiki/") && len(u.pathname) > len("/wiki/")
	isIndexScriptPath := u.pathname == "/" ||
		u.pathname == "/w" ||
		u.pathname == "/w/" ||
		u.pathname == "/w/index.php" ||
		u.pathname == "/index.php"

	if isWikiPath {
		rawSlug := strings.TrimRight(u.pathname[len("/wiki/"):], "/")
		if rawSlug == "" || hasUnsafeWikiTitlePathSegmentsWiki(rawSlug) {
			return nil
		}
		rawDecodedSlug := safeDecodeWikiSegmentWiki(rawSlug)
		if rawDecodedSlug == "" || hasUnsafeWikiTitlePathSegmentsWiki(rawDecodedSlug) {
			return nil
		}
		rawTitleCandidate = rawDecodedSlug
		for _, qt := range getAllQueryParamsWiki(u.queryPairs, "title") {
			cleanQt := collapseWikiTitleSpacesWiki(qt)
			if cleanQt == "" || hasUnsafeWikiTitlePathSegmentsWiki(qt) || IsDisallowedWikipediaTitle(cleanQt) {
				return nil
			}
		}
	} else if isIndexScriptPath && u.rawSearch != "" {
		for _, qt := range getAllQueryParamsWiki(u.queryPairs, "title") {
			cleanQt := collapseWikiTitleSpacesWiki(qt)
			if cleanQt != "" && (hasUnsafeWikiTitlePathSegmentsWiki(qt) || IsDisallowedWikipediaTitle(cleanQt)) {
				return nil
			}
		}
		queryTitle, hasTitle := lastQueryParamWiki(u.queryPairs, "title")
		if hasTitle && strings.TrimSpace(queryTitle) != "" {
			if hasUnsafeWikiTitlePathSegmentsWiki(queryTitle) {
				return nil
			}
			rawTitleCandidate = queryTitle
		} else {
			rawOld, _ := lastQueryParamWiki(u.queryPairs, "oldid")
			rawCur, _ := lastQueryParamWiki(u.queryPairs, "curid")
			oldNum := parsePositiveWikiNumericIDWiki(rawOld)
			curNum := parsePositiveWikiNumericIDWiki(rawCur)
			resolvedID := oldNum
			paramName := "oldid"
			if resolvedID == "" {
				resolvedID = curNum
				paramName = "curid"
			}
			if resolvedID != "" {
				revTitle := "Revision " + resolvedID
				underTitle := "Revision_" + resolvedID
				return &ParsedWikipediaArticle{
					CanonicalURL:     "https://" + host + "/w/index.php?" + paramName + "=" + resolvedID,
					Host:             host,
					Lang:             lang,
					Title:            revTitle,
					EncodedTitle:     underTitle,
					SectionAnchor:    u.sectionAnchor,
					CanonicalTitle:   revTitle,
					UnderscoredTitle: underTitle,
				}
			}
			return nil
		}
	} else {
		return nil
	}

	decoded := collapseWikiTitleSpacesWiki(rawTitleCandidate)
	if decoded == "" || IsDisallowedWikipediaTitle(decoded) {
		return nil
	}
	encodedSlug := encodeCanonicalWikiTitlePathWiki(decoded)
	if encodedSlug == "" {
		return nil
	}
	canonicalURL := "https://" + host + "/wiki/" + encodedSlug
	parsedCheck, err := url.Parse(canonicalURL)
	if err != nil || parsedCheck.EscapedPath() != "/wiki/"+encodedSlug {
		return nil
	}
	canonicalTitle := upperFirstRuneWiki(decoded)
	underscoredTitle := strings.ReplaceAll(canonicalTitle, " ", "_")
	return &ParsedWikipediaArticle{
		CanonicalURL:     canonicalURL,
		Host:             host,
		Lang:             lang,
		Title:            canonicalTitle,
		EncodedTitle:     encodedSlug,
		SectionAnchor:    u.sectionAnchor,
		CanonicalTitle:   canonicalTitle,
		UnderscoredTitle: underscoredTitle,
	}
}

func utf16LenWiki(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// BuildWikipediaDirectTitleGuessURL builds a direct-title guess URL (`https://<lang>.wikipedia.org/wiki/<Title>`)
// only when rawQuery looks like a concise article title (`<= 6` words, `<= 120` chars, no search operators or disallowed namespaces).
func BuildWikipediaDirectTitleGuessURL(rawQuery, lang string) string {
	q := strings.TrimSpace(rawQuery)
	if q == "" || utf16LenWiki(q) > 120 {
		return ""
	}
	if reGuessDisallowedWiki.MatchString(q) {
		return ""
	}
	words := strings.Fields(q)
	if len(words) == 0 || len(words) > 6 {
		return ""
	}
	if IsDisallowedWikipediaTitle(q) {
		return ""
	}
	safeLang := NormalizeWikipediaLang(lang, "en")

	casedWords := make([]string, len(words))
	for idx, w := range words {
		_, firstWidth := utf8.DecodeRuneInString(w)
		rest := w[firstWidth:]
		if reGuessUpperOrPunctWiki.MatchString(rest) || reGuessAllUpperDigitWiki.MatchString(w) {
			if idx == 0 {
				casedWords[idx] = upperFirstRuneWiki(w)
			} else {
				casedWords[idx] = w
			}
			continue
		}
		low := strings.ToLower(w)
		if idx > 0 && stopLowerWordsWiki[low] {
			casedWords[idx] = low
		} else {
			casedWords[idx] = upperFirstRuneWiki(low)
		}
	}

	encoded := encodeCanonicalWikiTitlePathWiki(strings.Join(casedWords, " "))
	if encoded == "" {
		return ""
	}
	candidate := "https://" + safeLang + ".wikipedia.org/wiki/" + encoded
	if parsed := ParseWikipediaArticleURL(candidate); parsed != nil {
		return parsed.CanonicalURL
	}
	return ""
}

// BuildWikimediaRobotsSuggestion returns an actionable RFC 9309-compliant guidance message when a caller hits
// robots-disallowed Wikimedia search or API paths.
func BuildWikimediaRobotsSuggestion(rawHost string) string {
	h := strings.TrimRight(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	lang := ExtractWikipediaLangFromHost(h)
	if lang == "" {
		lang = "en"
	}
	wikiHost := lang + ".wikipedia.org"
	return "Wikipedia search and API paths are robots-disallowed. Use `search` with `site:" + wikiHost + "` (or `wikipedia: true`), " +
		"or fetch `https://" + wikiHost + "/wiki/<Title>` directly. For bulk or structured corpus access, use Wikimedia Enterprise " +
		"(" + wikimediaEnterpriseURLWiki + ") or Wikimedia Dumps (" + wikimediaDumpsURLWiki + ")."
}
