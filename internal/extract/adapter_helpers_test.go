package extract

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

// The helpers below run one built-in adapter on a recorded answer or page, whatever address it came from. They name a
// route as "usitc-hts" or, counting from 0 in adapter.yaml, as "rdap#1". Without a number an answer goes to the first
// route and a page to each page route in turn.

func testAdapterRoute(ref string) (adapter *DeclarativeAdapterManifest, index int) {
	id, number, numbered := strings.Cut(ref, "#")
	index = -1
	if numbered {
		n, err := strconv.Atoi(number)
		if err != nil {
			panic("bad route number in " + ref)
		}
		index = n
	}
	adapter = LookupBuiltInManifest(id)
	if adapter == nil {
		panic("no built-in adapter " + id)
	}
	return adapter, index
}

// formatTwin formats an API answer the way a fetched one is formatted. Nil params are read from pageURL.
func formatTwin[T string | []byte](ref string, answer T, params map[string]string, pageURL string) (*DeclarativeFormattedDoc, bool) {
	adapter, index := testAdapterRoute(ref)
	match := &DeclarativeTwinMatch{
		ID:        adapter.ID,
		AdapterID: adapter.ID,
		route:     adapter.Routes[max(index, 0)],
		params:    params,
		origURL:   pageURL,
	}
	if found, ok := ResolveDeclarativeTwin(pageURL); ok && found.AdapterID == adapter.ID {
		match.FetchURL = found.FetchURL
		if params == nil {
			match.params = found.params
		}
	}
	return match.Format(string(answer))
}

// formatTwinJSON is formatTwin with the document encoded as JSON.
func formatTwinJSON[T string | []byte](ref string, answer T, params map[string]string, pageURL string) (string, bool) {
	doc, ok := formatTwin(ref, answer, params, pageURL)
	if !ok {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	return string(encoded), err == nil
}

// formatTwinMarkdown is formatTwin with only the Markdown.
func formatTwinMarkdown[T string | []byte](ref string, answer T, params map[string]string, pageURL string) (string, bool) {
	doc, ok := formatTwin(ref, answer, params, pageURL)
	if !ok {
		return "", false
	}
	return doc.Markdown, true
}

// readPage reads a page the way a fetched one is read. An empty extractorID means the adapter's own.
func readPage(ref, rawHTML, pageURL, extractorID string) *DeclarativePostFetchResult {
	adapter, index := testAdapterRoute(ref)
	u, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	parts := make([]string, len(rawParts))
	for i, raw := range rawParts {
		if parts[i], err = url.PathUnescape(raw); err != nil {
			parts[i] = raw
		}
	}
	for i, route := range adapter.HTMLRoutes {
		if index >= 0 && i != index {
			continue
		}
		page := &htmlExtractContextDeclHTML{
			u:       u,
			baseURL: pageURL,
			host:    strings.TrimSuffix(strings.ToLower(u.Hostname()), "."),
			path:    u.Path,
			parts:   parts,
			rawHTML: rawHTML,
		}
		id := firstNonEmpty(extractorID, route.ID, adapter.ID)
		var res *DeclarativePostFetchResult
		if read := goPageReader(strings.TrimPrefix(route.Uses, goFormatterPrefix)); read != nil {
			res = sanitizePostFetchResultDeclHTMLWithOpts(read(page, id), true)
		} else {
			params, _ := matchDeclarativeRoute(route.Match, page.u, page.host, rawParts)
			res = executeDSLV2HTMLRouteGo(route, page, params, id, true)
		}
		if res != nil && strings.TrimSpace(res.Markdown) != "" {
			return res
		}
	}
	return nil
}

// readPageJSON is readPage with the result encoded as JSON.
func readPageJSON(ref, rawHTML, pageURL string) (string, bool) {
	res := readPage(ref, rawHTML, pageURL, "")
	if res == nil {
		return "", false
	}
	encoded, err := json.Marshal(res)
	return string(encoded), err == nil
}

// readPageMarkdown is readPage with only the Markdown.
func readPageMarkdown(ref, rawHTML, pageURL string) (string, bool) {
	res := readPage(ref, rawHTML, pageURL, "")
	if res == nil {
		return "", false
	}
	return res.Markdown, true
}
