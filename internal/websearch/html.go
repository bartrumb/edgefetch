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
	case "searxng-images":
		hits = parseSearxngImagesHTML(string(body))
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

// parseSearxngImagesHTML reads SearXNG's images results page: each <article class="result ..."> holds
// links to the landing page and full image, an <img> thumbnail, title, and optional resolution.
// Linear scans only; bounded by the reply size limit.
func parseSearxngImagesHTML(page string) []Hit {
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
		var landingRaw, fullImgRaw, thumbRaw, titleRaw string
		if imgIdx := strings.Index(block, "<img"); imgIdx >= 0 {
			imgSeg := block[imgIdx:]
			if gt := strings.IndexByte(imgSeg, '>'); gt >= 0 {
				imgTag := imgSeg[:gt+1]
				thumbRaw = extract.DecodeHTMLEntities(attrValue(imgTag, "src"))
				if ds := attrValue(imgTag, "data-src"); ds != "" {
					fullImgRaw = extract.DecodeHTMLEntities(ds)
				}
				if alt := attrValue(imgTag, "alt"); alt != "" {
					titleRaw = CleanText(alt)
				} else if t := attrValue(imgTag, "title"); t != "" {
					titleRaw = CleanText(t)
				}
			}
		}
		scan := block
		for {
			aIdx := strings.Index(scan, "<a ")
			if aIdx < 0 {
				aIdx = strings.Index(scan, "<a>")
			}
			if aIdx < 0 {
				break
			}
			scan = scan[aIdx:]
			gt := strings.IndexByte(scan, '>')
			if gt < 0 {
				break
			}
			openTag := scan[:gt+1]
			href := extract.DecodeHTMLEntities(attrValue(openTag, "href"))
			scan = scan[gt+1:]
			if href != "" {
				if landingRaw == "" {
					landingRaw = href
				} else if fullImgRaw == "" && href != landingRaw {
					fullImgRaw = href
				}
			}
			if titleRaw == "" {
				if aClose := strings.Index(scan, "</a>"); aClose >= 0 {
					if candidate := CleanText(scan[:aClose]); candidate != "" {
						titleRaw = candidate
					}
				}
			}
		}
		if spanTitle := spanClassText(block, "title"); spanTitle != "" {
			titleRaw = spanTitle
		}
		if fullImgRaw == "" {
			if thumbRaw != "" {
				fullImgRaw = thumbRaw
			} else {
				fullImgRaw = landingRaw
			}
		}
		canonImg, exactImg, okImg := normalizeImageURL(fullImgRaw)
		if !okImg {
			continue
		}
		canon, ok := CanonicalizeURL(landingRaw)
		fetchURL := ""
		if ok {
			fetchURL = FetchURL(landingRaw, canon)
		} else if cLanding, exactLanding, okLanding := normalizeImageURL(landingRaw); okLanding {
			canon = cLanding
			if exactLanding != canon {
				fetchURL = exactLanding
			}
		} else {
			canon = canonImg
		}
		var thumbURL string
		if _, exactThumb, okThumb := normalizeImageURL(thumbRaw); okThumb {
			thumbURL = exactThumb
		}
		w, h := parseResolution(spanClassText(block, "resolution"))
		if titleRaw == "" {
			titleRaw = HumanizeURLTitle(canon)
		}
		hits = append(hits, Hit{
			URL:          canon,
			FetchURL:     fetchURL,
			Title:        titleRaw,
			ImageURL:     exactImg,
			ThumbnailURL: thumbURL,
			ImageWidth:   w,
			ImageHeight:  h,
		})
	}
	return hits
}

func spanClassText(block, className string) string {
	needle := `class="` + className + `"`
	i := strings.Index(block, needle)
	if i < 0 {
		return ""
	}
	seg := block[i:]
	gt := strings.IndexByte(seg, '>')
	if gt < 0 {
		return ""
	}
	body := seg[gt+1:]
	closeIdx := strings.Index(body, "</span>")
	if closeIdx < 0 {
		return ""
	}
	return CleanText(body[:closeIdx])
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
