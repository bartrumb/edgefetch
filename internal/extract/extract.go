package extract

import (
	"html"
	"math"
	"net/url"
	"sort"
	"strings"
	"unicode"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

// ImageInfo describes an image discovered on a page.
type ImageInfo struct {
	URL string `json:"url"`
	Alt string `json:"alt,omitempty"`
}

// BrandingProfile summarizes visual brand identity signals extracted from HTML/CSS (`formats: ["branding"]`).
type BrandingProfile struct {
	Title        string   `json:"title,omitempty"`
	Description  string   `json:"description,omitempty"`
	CanonicalURL string   `json:"canonicalUrl,omitempty"`
	Favicon      string   `json:"favicon,omitempty"`
	Logo         string   `json:"logo,omitempty"`
	OGImage      string   `json:"ogImage,omitempty"`
	ThemeColor   string   `json:"themeColor,omitempty"`
	Colors       []string `json:"colors,omitempty"`
	Fonts        []string `json:"fonts,omitempty"`
}

var (
	reHTMLComment = newLazyRegexp(`(?is)<!--.*?-->`)
	reDropBlocks  = []*lazyRegexp{
		newLazyRegexp(`(?is)<head\b[^>]*>.*?</head>`),
		newLazyRegexp(`(?is)<script\b[^>]*>.*?</script>`),
		newLazyRegexp(`(?is)<style\b[^>]*>.*?</style>`),
		newLazyRegexp(`(?is)<noscript\b[^>]*>.*?</noscript>`),
		newLazyRegexp(`(?is)<template\b[^>]*>.*?</template>`),
		newLazyRegexp(`(?is)<svg\b[^>]*>.*?</svg>`),
		newLazyRegexp(`(?is)<canvas\b[^>]*>.*?</canvas>`),
		newLazyRegexp(`(?is)<iframe\b[^>]*>.*?</iframe>`),
	}

	reAnyTag   = newLazyRegexp(`(?s)<[^>]+>`)
	reSpaceRun = newLazyRegexp(`[ \t]{2,}`)

	reEmail = newLazyRegexp(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`)
	reSSN   = newLazyRegexp(`\b\d{3}-\d{2}-\d{4}\b`)
	rePhone = newLazyRegexp(`(?:\+?1[-.\s]?)?(?:\(\d{3}\)|\b\d{3})[-.\s]?\d{3}[-.\s]?\d{4}\b|\+\d{1,3}[-.\s]\d{2,4}[-.\s]\d{3,4}[-.\s]\d{3,4}\b`)
	reCard  = newLazyRegexp(`\b(?:\d[ -]*?){13,19}\b`)

	reSPAShell = newLazyRegexp(`(?i)<div[^>]+id=["']?(root|app|__next|__nuxt)["']?[^>]*>\s*</div>`)
)

// DetectRenderedChallenge checks whether an HTML payload (HTTP or headless browser) is gated by a bot/CAPTCHA
// challenge. Delegates to `classify.ClassifyWAF` so all 4 anti-false-positive guardrails (visible word-count veto,
// Schema.org JSON-LD veto, `<pre>`/`<code>` immunity, and `<nav>` landmark veto) protect rendered pages too.
func DetectRenderedChallenge(rawHTML string) string {
	if waf := classify.ClassifyWAF(200, nil, []byte(rawHTML)); waf != nil {
		return waf.Summary
	}
	return ""
}

// NeedsBrowserRender heuristics detect empty client-side SPA shells (`<div id="root"></div>` + script bundles with
// almost zero SSR body text) so `renderMode: "auto"` only launches Chromium when static HTTP/2 lacks content.
func NeedsBrowserRender(rawHTML string) bool {
	if strings.TrimSpace(rawHTML) == "" {
		return false
	}
	text := PlainText(rawHTML)
	if len(text) >= 240 {
		return false
	}
	lower := strings.ToLower(rawHTML)
	hasScript := strings.Contains(lower, "<script")
	if !hasScript {
		return false
	}
	if reSPAShell.MatchString(rawHTML) {
		return true
	}
	return len(text) < 80 && (strings.Contains(lower, "type=\"module\"") || strings.Contains(lower, "/_next/static/") || strings.Contains(lower, "vite"))
}

// PlainText strips scripts/styles/tags from HTML and collapses whitespace.
func PlainText(rawHTML string) string {
	clean := reHTMLComment.ReplaceAllString(rawHTML, " ")
	for _, rx := range reDropBlocks {
		clean = rx.ReplaceAllString(clean, " ")
	}
	clean = reAnyTag.ReplaceAllString(clean, " ")
	clean = html.UnescapeString(clean)
	return strings.Join(strings.Fields(clean), " ")
}

// RerankPassages splits long Markdown or PDF text into semantic paragraphs/sections and selects the top chunks matching
// `query` via BM25-style term scoring + exact-phrase boost while preserving original document reading order.
func RerankPassages(doc, query string, maxChars int) string {
	if fn := registeredPassageReranker.Load(); fn != nil && *fn != nil {
		return (*fn)(doc, query, maxChars)
	}
	query = strings.TrimSpace(query)
	if query == "" || len(doc) == 0 {
		return doc
	}
	if maxChars <= 0 {
		maxChars = 12_000
	}
	terms := tokenize(query)
	if len(terms) == 0 {
		if len(doc) > maxChars {
			return truncateUTF8Safe(doc, maxChars)
		}
		return doc
	}

	rawBlocks := strings.Split(doc, "\n\n")
	type chunk struct {
		idx   int
		text  string
		score float64
	}
	var chunks []chunk
	currentHeading := ""
	for _, b := range rawBlocks {
		b = strings.TrimSpace(b)
		if b == "" {
			continue
		}
		if strings.HasPrefix(b, "#") && !strings.Contains(b, "\n") {
			currentHeading = b
			continue
		}
		full := b
		if currentHeading != "" {
			full = currentHeading + "\n" + b
			currentHeading = ""
		}
		chunks = append(chunks, chunk{idx: len(chunks), text: full})
	}
	if len(chunks) <= 1 {
		if len(doc) > maxChars {
			return truncateUTF8Safe(doc, maxChars)
		}
		return doc
	}

	df := make(map[string]int, len(terms))
	chunkFreqs := make([]map[string]int, len(chunks))
	totalWords := 0
	for i, c := range chunks {
		words := tokenize(c.text)
		totalWords += len(words)
		freq := make(map[string]int)
		for _, w := range words {
			freq[w]++
		}
		chunkFreqs[i] = freq
		for _, t := range terms {
			if freq[t] > 0 {
				df[t]++
			}
		}
	}
	avgLen := math.Max(1.0, float64(totalWords)/float64(len(chunks)))
	nDocs := float64(len(chunks))
	lowerQuery := strings.ToLower(query)

	for i := range chunks {
		freq := chunkFreqs[i]
		docLen := 0
		for _, c := range freq {
			docLen += c
		}
		var score float64
		for _, t := range terms {
			tf := float64(freq[t])
			if tf == 0 {
				continue
			}
			idf := math.Log(1.0 + (nDocs-float64(df[t])+0.5)/(float64(df[t])+0.5))
			num := tf * 2.2
			den := tf + 1.2*(1.0-0.75+0.75*(float64(docLen)/avgLen))
			score += idf * (num / den)
		}
		if len(lowerQuery) >= 4 && strings.Contains(strings.ToLower(chunks[i].text), lowerQuery) {
			score += 3.0
		}
		chunks[i].score = score
	}

	sorted := append([]chunk(nil), chunks...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].score != sorted[j].score {
			return sorted[i].score > sorted[j].score
		}
		return sorted[i].idx < sorted[j].idx
	})

	var selected []chunk
	used := 0
	for _, c := range sorted {
		if c.score <= 0 && len(selected) > 0 {
			break
		}
		if used+len(c.text)+2 > maxChars && len(selected) > 0 {
			continue
		}
		selected = append(selected, c)
		used += len(c.text) + 2
		if used >= maxChars {
			break
		}
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].idx < selected[j].idx })

	parts := make([]string, len(selected))
	for i, c := range selected {
		parts[i] = c.text
	}
	return strings.Join(parts, "\n\n")
}

// RedactPII replaces email addresses, SSNs, phone numbers, and Luhn-valid payment card numbers with `[REDACTED_*]`.
func RedactPII(s string) string {
	s = reEmail.ReplaceAllString(s, "[REDACTED_EMAIL]")
	s = reSSN.ReplaceAllString(s, "[REDACTED_SSN]")
	s = reCard.ReplaceAllStringFunc(s, func(candidate string) string {
		if isLuhnCard(candidate) {
			return "[REDACTED_CARD]"
		}
		return candidate
	})
	s = rePhone.ReplaceAllString(s, "[REDACTED_PHONE]")
	return s
}

func isLuhnCard(raw string) bool {
	var digits []int
	for i := 0; i < len(raw); i++ {
		if raw[i] >= '0' && raw[i] <= '9' {
			digits = append(digits, int(raw[i]-'0'))
		}
	}
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := digits[i]
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return sum%10 == 0
}

func tokenize(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() >= 2 {
			w := cur.String()
			if !isStopWord(w) {
				out = append(out, w)
			}
		}
		cur.Reset()
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func isStopWord(w string) bool {
	switch w {
	case "the", "and", "for", "with", "that", "this", "from", "are", "was", "were", "have", "has", "had", "not", "but", "what", "how", "when", "where", "who", "which", "into", "your", "about":
		return true
	}
	return false
}

func isASCIIHexByteExtract(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func isASCIIWordByteExtract(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func extractStyleSignals(rawHTML string) (colors, fonts []string) {
	if rawHTML == "" {
		return nil, nil
	}
	seenColor := make(map[string]bool)
	var styleBuf strings.Builder
	{
		pos := 0
		blocks := 0
		n := len(rawHTML)
		for pos < n && blocks < 25 {
			ltRel := strings.IndexByte(rawHTML[pos:], '<')
			if ltRel < 0 {
				break
			}
			tagStart := pos + ltRel
			if tagStart+7 < n && (rawHTML[tagStart+1] == 's' || rawHTML[tagStart+1] == 'S') {
				if hasASCIIPrefixFoldExtract(rawHTML[tagStart+1:], "script") {
					nb := rawHTML[tagStart+7]
					if nb == '>' || nb == ' ' || nb == '\t' || nb == '\n' || nb == '\r' || nb == '/' {
						gtRel := strings.IndexByte(rawHTML[tagStart+7:], '>')
						if gtRel < 0 {
							break
						}
						bodyStart := tagStart + 7 + gtRel + 1
						closeRel := indexFoldASCIIExtract(rawHTML[bodyStart:], "</script")
						if closeRel < 0 {
							break
						}
						closeEndRel := strings.IndexByte(rawHTML[bodyStart+closeRel+8:], '>')
						if closeEndRel < 0 {
							pos = bodyStart + closeRel + 8
						} else {
							pos = bodyStart + closeRel + 8 + closeEndRel + 1
						}
						continue
					}
				}
				if hasASCIIPrefixFoldExtract(rawHTML[tagStart+1:], "style") {
					afterName := tagStart + 6
					nb := rawHTML[afterName]
					if nb == '>' || nb == ' ' || nb == '\t' || nb == '\n' || nb == '\r' || nb == '/' || nb == '\v' || nb == '\f' {
						gtRel := strings.IndexByte(rawHTML[afterName:], '>')
						if gtRel < 0 {
							break
						}
						innerStart := afterName + gtRel + 1
						closeRel := indexFoldASCIIExtract(rawHTML[innerStart:], "</style")
						if closeRel < 0 {
							break
						}
						innerEnd := innerStart + closeRel
						styleBuf.WriteString(rawHTML[innerStart:innerEnd])
						styleBuf.WriteByte('\n')
						blocks++
						closeEndRel := strings.IndexByte(rawHTML[innerEnd+7:], '>')
						if closeEndRel < 0 {
							pos = innerEnd + 7
						} else {
							pos = innerEnd + 7 + closeEndRel + 1
						}
						continue
					}
				}
			}
			pos = tagStart + 1
		}
	}
	styleText := styleBuf.String()
	if styleText != "" {
		hexMatches := 0
		sPos := 0
		sn := len(styleText)
		for sPos < sn && hexMatches < 60 {
			rel := strings.IndexByte(styleText[sPos:], '#')
			if rel < 0 {
				break
			}
			hIdx := sPos + rel
			if hIdx+7 <= sn &&
				isASCIIHexByteExtract(styleText[hIdx+1]) &&
				isASCIIHexByteExtract(styleText[hIdx+2]) &&
				isASCIIHexByteExtract(styleText[hIdx+3]) &&
				isASCIIHexByteExtract(styleText[hIdx+4]) &&
				isASCIIHexByteExtract(styleText[hIdx+5]) &&
				isASCIIHexByteExtract(styleText[hIdx+6]) &&
				(hIdx+7 == sn || !isASCIIWordByteExtract(styleText[hIdx+7])) {
				hexMatches++
				lc := asciiLowerExtractString(styleText[hIdx : hIdx+7])
				if lc != "#ffffff" && lc != "#000000" && !seenColor[lc] {
					seenColor[lc] = true
					colors = append(colors, lc)
					if len(colors) >= 8 {
						break
					}
				}
				sPos = hIdx + 7
				continue
			}
			sPos = hIdx + 1
		}
	}

	seenFont := make(map[string]bool)
	addFont := func(raw string) {
		f := strings.Trim(strings.TrimSpace(raw), `"'`)
		if f == "" || len(f) > 48 {
			return
		}
		lf := strings.ToLower(f)
		switch lf {
		case "sans-serif", "serif", "monospace", "inherit", "initial", "system-ui", "-apple-system", "blinkmacsystemfont":
			return
		}
		if !seenFont[lf] && len(fonts) < 6 {
			seenFont[lf] = true
			fonts = append(fonts, f)
		}
	}
	gfSearchHTML := rawHTML
	if len(gfSearchHTML) > 128*1024 {
		headLim := len(gfSearchHTML)
		if headLim > 256*1024 {
			headLim = 256 * 1024
		}
		headEnd := indexFoldASCIIExtract(gfSearchHTML[:headLim], "</head")
		if headEnd > 0 {
			gfSearchHTML = gfSearchHTML[:headEnd]
		} else {
			gfSearchHTML = gfSearchHTML[:128*1024]
		}
	}
	if indexFoldASCIIExtract(gfSearchHTML, "fonts.googleapis.com") >= 0 {
		gPos := 0
		gHits := 0
		gn := len(gfSearchHTML)
		const gfPrefix = "fonts.googleapis.com/css"
		for gPos < gn && gHits < 10 {
			rel := indexFoldASCIIExtract(gfSearchHTML[gPos:], gfPrefix)
			if rel < 0 {
				break
			}
			qIdx := gPos + rel + len(gfPrefix)
			if qIdx < gn && gfSearchHTML[qIdx] == '2' {
				qIdx++
			}
			if qIdx+8 <= gn && hasASCIIPrefixFoldExtract(gfSearchHTML[qIdx:], "?family=") {
				valStart := qIdx + 8
				valEnd := valStart
				for valEnd < gn {
					b := gfSearchHTML[valEnd]
					if b == '&' || b == '"' || b == '\'' || b == '>' || b == ' ' || b == '\t' || b == '\n' || b == '\r' {
						break
					}
					valEnd++
				}
				if valEnd > valStart {
					gHits++
					fam := gfSearchHTML[valStart:valEnd]
					if colonIdx := strings.IndexByte(fam, ':'); colonIdx >= 0 {
						fam = fam[:colonIdx]
					}
					addFont(strings.ReplaceAll(fam, "+", " "))
				}
				gPos = valEnd
				continue
			}
			gPos = qIdx
		}
	}
	if styleText != "" && len(fonts) < 6 {
		fPos := 0
		fHits := 0
		sn := len(styleText)
		for fPos < sn && fHits < 25 {
			rel := indexFoldASCIIExtract(styleText[fPos:], "font-family")
			if rel < 0 {
				break
			}
			p := fPos + rel + len("font-family")
			for p < sn && (styleText[p] == ' ' || styleText[p] == '\t' || styleText[p] == '\n' || styleText[p] == '\r') {
				p++
			}
			if p >= sn || styleText[p] != ':' {
				fPos = p
				continue
			}
			p++
			for p < sn && (styleText[p] == ' ' || styleText[p] == '\t' || styleText[p] == '\n' || styleText[p] == '\r') {
				p++
			}
			valEnd := p
			for valEnd < sn {
				b := styleText[valEnd]
				if b == ';' || b == '}' || b == '{' {
					break
				}
				valEnd++
			}
			if valEnd > p {
				fHits++
				for _, part := range strings.Split(styleText[p:valEnd], ",") {
					addFont(part)
				}
			}
			fPos = valEnd
		}
	}
	return colors, fonts
}

var reHrefAmpEntity = newLazyRegexp(`(?i)&(?:amp|#0*38|#x0*26);`)

// unescapeHrefAmpOnly safely replaces only `&amp;` / `&#38;` / `&#x26;` inside URLs.
// Calling `html.UnescapeString` on raw hrefs corrupts semicolon-less query params like
// `&currentTime=` (`&curren` -> `¤tTime=`), `&section=` (`&sect` -> `§ion=`), and `&region=` (`&reg` -> `®ion=`).
func unescapeHrefAmpOnly(raw string) string {
	if !strings.Contains(raw, "&") {
		return strings.TrimSpace(raw)
	}
	return strings.TrimSpace(reHrefAmpEntity.ReplaceAllString(raw, "&"))
}

func resolveHref(raw string, base *url.URL) string {
	raw = unescapeHrefAmpOnly(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	return u.String()
}

func resolveHTTPSLink(raw string, base *url.URL) string {
	resolved := resolveHref(raw, base)
	if resolved == "" {
		return ""
	}
	u, err := url.Parse(resolved)
	if err != nil || (u.Scheme != "https" && (base == nil || u.Scheme != base.Scheme)) || u.Host == "" {
		return ""
	}
	u.Fragment = ""
	return u.String()
}
