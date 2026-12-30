package docformat

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const maxStoredTitleChars = 1024

var reHTMLStart = regexp.MustCompile(`(?i)^\s*<!doctype\s+html|^\s*<html`)

// StoredInput is a page that was saved earlier: the bytes of a fetch, or what a browser extension sent.
type StoredInput struct {
	Body        string `json:"-"`
	ContentType string `json:"contentType"`
	URL         string `json:"url"`
	// Title replaces the document's own title.
	Title string `json:"title"`
	// WholePage keeps menus, footers and other boilerplate of an HTML page.
	WholePage bool `json:"wholePage"`
}

// StoredDoc is a saved page as Markdown that is safe to store and search.
type StoredDoc struct {
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Language    string `json:"language,omitempty"`
	Markdown    string `json:"markdown"`
	// State is what the page is: "active", or a reason not to index it, such as "soft_404" or "login_wall".
	State string `json:"state"`
}

// RenderStored converts a saved page to Markdown. It returns nil for bytes that hold no text: a PDF, an image or an
// archive.
func RenderStored(in StoredInput) *StoredDoc {
	body := []byte(in.Body)
	if extract.IsPDFBytes(body) || !isTextType(in.ContentType) {
		return nil
	}
	if unsupported, _, _ := extract.DetectUnsupportedBinaryPayload(body, in.ContentType, in.URL); unsupported {
		return nil
	}
	text := in.Body
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "\uFFFD")
	}

	out := &StoredDoc{}
	if strings.Contains(strings.ToLower(in.ContentType), "html") || reHTMLStart.MatchString(text) {
		page := extract.ExtractHTMLDocumentFull(text, extract.FullExtractOptions{BaseURL: in.URL, OnlyMainContent: !in.WholePage, IncludeImages: true})
		out.Title, out.Description, out.Language, out.Markdown = page.Title, page.Description, page.Language, page.Markdown
	} else if doc := renderUnlessMarkdown(Input{Body: text, ContentType: in.ContentType, URL: in.URL}); doc != nil {
		out.Title, out.Description, out.Markdown = doc.Title, doc.Description, doc.Markdown
	} else {
		title, description, rest := extract.ParseMarkdownFrontmatter(strings.TrimSpace(text))
		out.Title, out.Description, out.Markdown = title, description, extract.NormalizeMarkdownFencesAndHTML(extract.DecodeMarkdownEntities(rest))
		if out.Title == "" {
			out.Title = firstHeading(rest)
		}
	}

	out.Markdown = strings.TrimSpace(extract.SanitizeMarkdownWithOptions(out.Markdown, in.URL, false))
	if in.Title != "" {
		out.Title = in.Title
	}
	out.Title = extract.SanitizeScrapedMetadataField(out.Title, maxStoredTitleChars)
	out.State = classify.ClassifyContentState(200, "", out.Markdown, "", out.Title).State
	return out
}

// renderUnlessMarkdown leaves Markdown alone: the address of the page it came from says nothing about its format.
func renderUnlessMarkdown(in Input) *Doc {
	if strings.Contains(strings.ToLower(in.ContentType), "markdown") {
		return nil
	}
	return Render(in)
}

// isTextType reports whether a content type can hold text. Servers often leave it out, so none at all counts.
func isTextType(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if ct == "" || strings.HasPrefix(ct, "text/") {
		return true
	}
	for _, kind := range []string{"html", "markdown", "xml", "json"} {
		if strings.Contains(ct, kind) {
			return true
		}
	}
	return false
}

func firstHeading(md string) string {
	for line := range strings.Lines(md) {
		if h, ok := strings.CutPrefix(strings.TrimSpace(line), "# "); ok {
			return strings.TrimSpace(h)
		}
	}
	return ""
}
