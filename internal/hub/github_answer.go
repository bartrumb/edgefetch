package hub

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// GitHub's file and commit pages are read from the raw file and the patch when robots.txt allows the requested page.

var (
	reCommitSHA = regexp.MustCompile(`(?i)^[0-9a-f]{7,40}$`)
	reHTMLStart = regexp.MustCompile(`(?i)^\s*(?:<!doctype\s+html|<html)`)
)

// gitHubNonOwners are the first path parts of github.com that are not accounts.
var gitHubNonOwners = map[string]bool{"orgs": true, "settings": true, "sponsors": true, "users": true, "login": true, "marketplace": true}

// gitHubSource is the plain-text form of a GitHub page.
type gitHubSource struct {
	url, title string // where the text is, and the title for a text that has none
	commit     bool
}

func gitHubPathOf(pageURL string) []string {
	u, err := url.Parse(pageURL)
	if err != nil || !strings.EqualFold(u.Hostname(), "github.com") {
		return nil
	}
	var parts []string
	for _, p := range strings.Split(u.Path, "/") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) < 4 || gitHubNonOwners[strings.ToLower(parts[0])] {
		return nil
	}
	return parts
}

func escapedPath(parts []string) string {
	escaped := make([]string, len(parts))
	for i, p := range parts {
		escaped[i] = url.PathEscape(p)
	}
	return strings.Join(escaped, "/")
}

// gitHubFileOf returns the raw file of a /blob/ page, or nil for any other page.
func gitHubFileOf(pageURL string) *gitHubSource {
	parts := gitHubPathOf(pageURL)
	if len(parts) < 5 || parts[2] != "blob" {
		return nil
	}
	rest := parts[3:]
	file := rest[1:]
	if len(rest) >= 4 && rest[0] == "refs" && (rest[1] == "heads" || rest[1] == "tags") {
		file = rest[3:]
	}
	repo := parts[0] + "/" + parts[1]
	return &gitHubSource{
		url:   "https://raw.githubusercontent.com/" + escapedPath(parts[:2]) + "/" + escapedPath(rest),
		title: repo + "/" + strings.Join(file, "/"),
	}
}

// gitHubCommitOf returns the patch of a /commit/ page, or nil for any other page.
func gitHubCommitOf(pageURL string) *gitHubSource {
	parts := gitHubPathOf(pageURL)
	if len(parts) != 4 || parts[2] != "commit" || !reCommitSHA.MatchString(parts[3]) {
		return nil
	}
	return &gitHubSource{
		url:    "https://github.com/" + escapedPath(parts) + ".patch",
		title:  parts[0] + "/" + parts[1] + "@" + parts[3][:min(10, len(parts[3]))],
		commit: true,
	}
}

// document formats the text. It returns nil for a patch that is not one.
func (g gitHubSource) document(text, pageURL string) *extract.FormattedPayloadDoc {
	if g.commit {
		doc := extract.FormatGitPatchToMarkdown(text, pageURL)
		if doc != nil && doc.Title == "" {
			doc.Title = g.title
		}
		return doc
	}
	ext := strings.TrimPrefix(strings.ToLower(path.Ext(g.title)), ".")
	switch ext {
	case "md", "mdx", "markdown":
		title, desc, body := extract.OriginMarkdown(text)
		return &extract.FormattedPayloadDoc{Title: firstNonEmpty(title, g.title), Description: desc, Markdown: body}
	case "ipynb", "json":
		body := strings.TrimPrefix(text, "\ufeff")
		for _, format := range []func(string, string) *extract.FormattedPayloadDoc{extract.FormatJupyterNotebookToMarkdown, extract.FormatOpenAPISpecToMarkdown} {
			if doc := format(body, g.title); doc != nil && strings.TrimSpace(doc.Markdown) != "" {
				if doc.Title == "" {
					doc.Title = g.title
				}
				return doc
			}
		}
	}
	return &extract.FormattedPayloadDoc{Title: g.title, Markdown: "# " + g.title + "\n\n" + extract.MakeSafeCodeFence(text, extract.CodeFenceLanguage(g.title), false)}
}

// fetchGitHubText fetches the text of a GitHub page. It returns "" when there is none.
func (h *RouteHandler) fetchGitHubText(ctx context.Context, r scrapeRun, g *gitHubSource) (string, crawl.Result, string) {
	res, via, ok := h.fetchForScrape(ctx, r, crawl.FetchCall{
		MaxSeconds: 30, Options: crawl.Options{Concurrency: 1, IncludeBody: true, RespectRobots: crawl.Bool(true), MaxBytes: maxAdapterBytes},
		Requests: []crawl.Request{{ID: "github-1", URL: g.url, Kind: classify.KindText, Accept: "text/plain", RedirectsTo: crawl.SameHost, RobotsPageURL: r.u}},
	})
	trusted, _ := extract.ValidateTwinRedirectFull("", g.url, res.FinalURL, "")
	text := decodeReplyBodyString(res)
	if !ok || !trusted || !utf8.ValidString(text) || strings.TrimSpace(text) == "" || (!g.commit && reHTMLStart.MatchString(text)) {
		return "", res, via
	}
	return text, res, via
}

// gitHubAnswer answers for a GitHub file or commit, or returns nil to read the page itself.
func (h *RouteHandler) gitHubAnswer(ctx context.Context, r scrapeRun) *scrapeAnswer {
	src := gitHubFileOf(r.u)
	if src == nil {
		src = gitHubCommitOf(r.u)
	}
	if src == nil || r.req.wantsHTMLBody(r.opts) || r.opts.json != nil {
		return nil
	}
	text, res, via := h.fetchGitHubText(ctx, r, src)
	if text == "" {
		if res.BlockedPhase == "robots_page" {
			body, status := originErrorResponse(r.u, res, "", h.now())
			body["via"] = via
			outcome := fmt.Sprint(body["outcome"])
			return &scrapeAnswer{body: body, via: via, status: status, problem: outcome, outcome: outcome}
		}
		return nil
	}
	doc := src.document(text, r.u)
	if doc == nil {
		return nil
	}
	base, defaultType := src.url, "text/plain; charset=utf-8"
	if src.commit {
		base, defaultType = r.u, "text/x-patch; charset=utf-8"
	}
	md, _, _, _, _ := extract.FinalizeScrapedMarkdown(doc.Markdown, base, extract.FullExtractOptions{IncludeImages: r.opts.includeImages && !src.commit})
	meta := map[string]any{
		"title": extract.SanitizeScrapedMetadataField(doc.Title, maxTitleChars), "alternateMarkdownUrl": src.url, "contentType": firstNonEmpty(res.ContentType, defaultType),
	}
	applyFreshnessMeta(meta, freshnessFromHeaders(res.ETag, res.LastModified, res.ResponseHeaders))
	if desc := extract.SanitizeScrapedMetadataField(doc.Description, maxDescriptionChars); desc != "" {
		meta["description"] = desc
	}
	out := map[string]any{
		"ok": true, "cached": false, "pipelineVersion": scrapePipelineVersion, "url": r.u, "finalUrl": r.u,
		"sourceUsed": "adapter_twin", "sourceUrl": src.url,
		"status": res.Status, "via": via, "markdown": md, "text": md, "metadata": meta,
		"contentSha256": sha256HexStr(text),
	}
	return finishedAnswer(h.finishScrape(ctx, out, answerSource{rawBody: text}, r.req, r.opts, r.u, r.ownerID, ""), via, "")
}
