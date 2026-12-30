package fetchtool

import (
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

var (
	kinds   = []string{"page", "text", "json", "feed"}
	accepts = []string{
		"text/html", "text/markdown", "application/xml", "text/xml", "application/rss+xml", "application/atom+xml",
		"application/json", "text/calendar", "text/plain", "image/svg+xml", "text/vtt",
	}
)

// location is the part of an address that says what it holds, in lower case.
type location struct {
	host, path, ext string
	segments        []string
}

func locate(address string) location {
	u, err := url.Parse(address)
	if err != nil {
		return location{}
	}
	p := strings.ToLower(u.EscapedPath())
	return location{strings.ToLower(u.Hostname()), p, strings.TrimPrefix(path.Ext(p), "."), strings.Split(p, "/")}
}

func (l location) has(segments ...string) bool {
	return slices.ContainsFunc(l.segments, func(s string) bool { return slices.Contains(segments, s) })
}

func (l location) isXML() bool {
	return l.ext == "xml" || strings.HasSuffix(l.path, ".xml.gz") || strings.Contains(l.path, "sitemap")
}

func (l location) isRSS() bool  { return l.ext == "rss" || l.has("rss", "feed", "feeds") }
func (l location) isAtom() bool { return l.ext == "atom" || l.has("atom") }

func isXMLFeedURL(address string) bool {
	l := locate(address)
	return l.isXML() || l.isRSS() || l.isAtom()
}

func isXMLAccept(accept string) bool {
	a := mediaType(accept)
	return a == "application/xml" || a == "text/xml" || a == "application/rss+xml" || a == "application/atom+xml" || strings.HasSuffix(a, "+xml")
}

func (l location) isJSON() bool {
	return slices.Contains([]string{"json", "webmanifest", "jsonl", "ndjson", "ipynb"}, l.ext)
}

func (l location) isTextFile() bool {
	switch l.ext {
	case "txt", "md", "markdown", "mdx", "svg", "vtt", "srt", "ass", "ssa", "cue",
		"xsl", "xslt", "xsd", "dtd", "wsdl", "kml", "gpx", "rst", "adoc", "org", "tex", "bib",
		"vcf", "vcard", "csv", "tsv", "yaml", "yml", "toml", "patch", "diff",
		"py", "rs", "go", "ts", "tsx", "js", "jsx", "mjs", "cjs", "rb", "java", "kt", "swift", "c", "h", "cpp", "hpp", "cs",
		"php", "sh", "bash", "zsh", "ps1", "sql", "proto", "graphql", "gql", "lua", "zig", "tf", "hcl", "nix", "prisma",
		"css", "scss", "ini", "conf", "env":
		return true
	}
	name := path.Base(l.path)
	return name == "dockerfile" || name == "makefile"
}

// isRawFile reports whether the address is a file in a source repository, whatever its name.
func (l location) isRawFile() bool {
	return l.host == "raw.githubusercontent.com" || l.host == "gist.githubusercontent.com" || strings.Contains(l.path, "/-/raw/")
}

// isAPI reports whether the path looks like a REST API: `api` first (`/api/items`), or a version of it anywhere
// (`/shop/api/v2/items`). Deeper in a path `api` is mostly documentation (`/docs/Web/API/fetch`), and asking for JSON
// there fails on the HTML that comes back.
func (l location) isAPI() bool {
	if slices.Contains([]string{"htm", "html", "xhtml", "php", "asp", "aspx"}, l.ext) {
		return false
	}
	for i, segment := range l.segments {
		if segment != "api" {
			continue
		}
		if i == 1 || i+1 < len(l.segments) && isVersion(l.segments[i+1]) {
			return true
		}
	}
	return false
}

func isVersion(segment string) bool {
	number, ok := strings.CutPrefix(segment, "v")
	return ok && number != "" && strings.Trim(number, "0123456789") == ""
}

// kindFor guesses what an address holds when the caller does not say.
func kindFor(address string) string {
	l := locate(address)
	switch {
	case l.isXML(), l.isRSS(), l.isAtom(), l.ext == "ics", l.isTextFile():
		return "text"
	case l.isJSON(), l.isAPI(), strings.HasPrefix(l.path, "/.well-known/"),
		l.host == "registry.npmjs.org", l.host == "api.github.com",
		l.host == "pypi.org" && strings.HasSuffix(strings.TrimSuffix(l.path, "/"), "/json"):
		return "json"
	case l.isRawFile():
		return "text"
	}
	return "page"
}

// acceptFor returns the Accept header for a request, or false when the caller asks for one that the crawler refuses.
// The crawler needs one for text, so the address decides when the caller does not.
func acceptFor(kind, address string, asked any) (accept string, ok bool) {
	if kind == "json" {
		if s, ok := asked.(string); ok {
			s = strings.TrimSpace(s)
			if s != "" && classify.IsJSONFamilyAccept(s) {
				return s, true
			}
		}
		return "", true
	}
	if kind != "text" && kind != "page" {
		return "", true
	}
	if asked != nil && asked != "" {
		accept, _ = asked.(string)
		return accept, slices.Contains(accepts, accept)
	}
	if kind == "page" {
		return "", true
	}
	l := locate(address)
	switch {
	case l.isXML():
		return "application/xml", true
	case l.isRSS():
		return "application/rss+xml", true
	case l.isAtom():
		return "application/atom+xml", true
	case l.ext == "ics":
		return "text/calendar", true
	case l.ext == "svg":
		return "image/svg+xml", true
	case l.ext == "vtt":
		return "text/vtt", true
	case l.isJSON(), l.has("api"):
		return "application/json", true
	case l.isTextFile(), l.isRawFile():
		return "text/plain", true
	}
	return "text/html", true
}
