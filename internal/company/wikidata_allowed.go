package company

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

const maxQIDScanBytes = 4 << 20

var (
	reWikiQID        = regexp.MustCompile(`"wgWikibaseItemId"\s*:\s*"(Q[1-9][0-9]{0,11})"`)
	reWikidataURLQID = regexp.MustCompile(`wikidata\.org/(?:wiki/(?:Special:EntityData/)?|entity/)(Q[1-9][0-9]{0,11})\b`)
	reMultiSpace     = regexp.MustCompile(`\s+`)
)

// ExtractWikidataQIDsFromHTML extracts up to maxSearchCandidates distinct valid Wikidata QIDs from
// company or Wikipedia HTML (matching wgWikibaseItemId, Special:EntityData, and wikidata.org links).
func ExtractWikidataQIDsFromHTML(html string) []string {
	if html == "" {
		return nil
	}
	if len(html) > maxQIDScanBytes {
		html = html[:maxQIDScanBytes]
	}
	var out []string
	seen := map[string]bool{}
	addMatches := func(re *regexp.Regexp) {
		for _, m := range re.FindAllStringSubmatch(html, maxSearchCandidates*2) {
			if len(m) < 2 {
				continue
			}
			q := m[1]
			if validQID(q) && !seen[q] {
				seen[q] = true
				out = append(out, q)
				if len(out) >= maxSearchCandidates {
					return
				}
			}
		}
	}
	addMatches(reWikiQID)
	if len(out) < maxSearchCandidates {
		addMatches(reWikidataURLQID)
	}
	return out
}

// WikipediaCandidateURLs builds up to 2 robots.txt-allowed English Wikipedia article URLs
// (/wiki/<Title>) from a company's name or domain label.
func WikipediaCandidateURLs(name, domain string) []string {
	var titles []string
	seen := map[string]bool{}
	add := func(raw string) {
		t := strings.TrimSpace(reMultiSpace.ReplaceAllString(raw, " "))
		t = strings.Trim(t, ",.;:/\\#?")
		if t == "" || len(t) > 120 {
			return
		}
		key := asciiLower(t)
		if seen[key] {
			return
		}
		seen[key] = true
		titles = append(titles, t)
	}
	if name != "" {
		cleaned := cleanText(name, 120)
		var kept []string
		for _, w := range strings.Fields(cleaned) {
			lw := strings.Trim(asciiLower(w), ",.")
			if legalSuffixWords[lw] {
				continue
			}
			kept = append(kept, strings.TrimRight(w, ","))
		}
		if len(kept) > 0 {
			add(strings.Join(kept, " "))
		}
		add(cleaned)
	} else if label := domainLabel(domain); label != "" {
		add(strings.ToUpper(label[:1]) + label[1:])
	}
	if len(titles) > 2 {
		titles = titles[:2]
	}
	urls := make([]string, 0, len(titles))
	for _, t := range titles {
		slug := strings.ReplaceAll(t, " ", "_")
		urls = append(urls, "https://en.wikipedia.org/wiki/"+url.PathEscape(slug))
	}
	return urls
}

// MergeWikidataEntityBodies combines one or more Special:EntityData/<QID>.json or wbgetentities
// JSON payloads into a single `{"entities":{...}}` JSON document.
func MergeWikidataEntityBodies(bodies []string) string {
	merged := map[string]json.RawMessage{}
	for _, body := range bodies {
		if body == "" || len(body) > maxJSONBodyBytes {
			continue
		}
		var env struct {
			Entities map[string]json.RawMessage `json:"entities"`
		}
		if json.Unmarshal([]byte(body), &env) != nil {
			continue
		}
		for k, raw := range env.Entities {
			if validQID(k) && len(raw) > 0 {
				merged[k] = raw
			}
		}
	}
	if len(merged) == 0 {
		return ""
	}
	raw, err := json.Marshal(struct {
		Entities map[string]json.RawMessage `json:"entities"`
	}{Entities: merged})
	if err != nil {
		return ""
	}
	return string(raw)
}
