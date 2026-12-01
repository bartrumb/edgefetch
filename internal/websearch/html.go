package websearch

import (
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// ParseHTMLReply parses a provider's HTML results page (the request's HTMLURL) with its manifest's htmlFallback parser.
func ParseHTMLReply(id string, in Input, status int, body []byte) Reply {
	spec, ok := Lookup(id)
	if !ok || spec.Response.HTMLFallback == "" {
		return Reply{Error: id + "_no_html_fallback"}
	}
	if status < 200 || status > 299 {
		return Reply{Error: id + "_http_" + strconv.Itoa(status)}
	}
	var hits []Hit
	switch spec.Response.HTMLFallback {
	case "searxng":
		hits = parseSearxngHTML(string(body))
	}
	if f := spec.Response.MaxItemsPerCount; f > 0 && in.Count > 0 && len(hits) > in.Count*f {
		hits = hits[:in.Count*f]
	}
	if hits == nil {
		hits = []Hit{}
	}
	return Reply{Hits: hits}
}

// parseSearxngHTML reads SearXNG's results page: each <article class="result ..."> holds an <h3><a href>title</a></h3>
// and a <p class="content">snippet</p>. Linear scans only; bounded by the reply size limit.
func parseSearxngHTML(page string) []Hit {
	var hits []Hit
	rest := page
	for {
		i := strings.Index(rest, "<article")
		if i < 0 {
			break
		}
		rest = rest[i:]
		end := strings.Index(rest, "</article>")
		if end < 0 {
			break
		}
		block := rest[:end]
		rest = rest[end+len("</article>"):]
		tagEnd := strings.IndexByte(block, '>')
		if tagEnd < 0 || !strings.Contains(block[:tagEnd], "result") {
			continue
		}
		h3 := strings.Index(block, "<h3")
		if h3 < 0 {
			continue
		}
		head := block[h3:]
		href := attrValue(head, "href")
		aOpen := strings.Index(head, "<a")
		if aOpen < 0 {
			continue
		}
		aText := head[aOpen:]
		gt := strings.IndexByte(aText, '>')
		aClose := strings.Index(aText, "</a>")
		if gt < 0 || aClose < gt {
			continue
		}
		title := CleanText(aText[gt+1 : aClose])
		snippet := ""
		if p := strings.Index(block, `class="content"`); p >= 0 {
			pt := block[p:]
			if g := strings.IndexByte(pt, '>'); g >= 0 {
				if c := strings.Index(pt[g:], "</p>"); c >= 0 {
					snippet = CleanText(pt[g+1 : g+c])
				}
			}
		}
		canon, ok := CanonicalizeURL(extract.DecodeHTMLEntities(href))
		if !ok {
			continue
		}
		if title == "" {
			title = HumanizeURLTitle(canon)
		}
		hits = append(hits, Hit{URL: canon, FetchURL: FetchURL(extract.DecodeHTMLEntities(href), canon), Title: title, Snippet: snippet})
	}
	return hits
}

// attrValue returns the first double-quoted value of attr in s ("" when absent).
func attrValue(s, attr string) string {
	key := attr + `="`
	i := strings.Index(s, key)
	if i < 0 {
		return ""
	}
	v := s[i+len(key):]
	if j := strings.IndexByte(v, '"'); j >= 0 {
		return v[:j]
	}
	return ""
}
