package hub

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

const (
	renderedAuto        = "browser-auto"
	renderTimeoutMs     = 40_000
	renderedContentType = "text/html; charset=utf-8"
	defaultSettleMs     = 1_800
	maxSettleMs         = 15_000
	pageTextHeading     = "\n\n## Page Text\n"
	noBrowserForThin    = "Page appears to require JavaScript rendering, but no connected worker advertises browser-v1. Enable allow_no_sandbox_browser in the Home Assistant add-on configuration or run a Docker worker with --security-opt seccomp=./deploy/seccomp/chromium-sandbox.json."
	noBrowserHere       = "Page appears to require JavaScript rendering, but the node that read it has no browser. Ask again with renderMode \"always\" to use a node that has one."
	sourceScripts       = "ssr-hydration"
	sourceDescription   = "meta-description"
)

// pageReading is one HTML page, the sources that belong to it, and the answer made of them.
type pageReading struct {
	h        *RouteHandler
	ctx      context.Context
	run      scrapeRun
	res      crawl.Result
	raw      string
	finalURL string

	doc   extract.ExtractedDocumentFull // what the page itself says
	words int                           // the words in doc.Markdown as first read

	shop, cms, recall, scripts                          *pageSource
	captured                                            *pageSource // the JSON the page loaded in a browser
	schema                                              *extract.UniversalSchemaOrgResult
	schemaIsBody                                        bool // the structured data says more than the page
	posting                                             *jobs.StructuredJobPosting
	postingIsBody                                       bool
	video                                               bool
	altMarkdown, altURL, altKind                        string
	altContentType, altETag, altLastModified, altSHA256 string
	altCacheControl, altUpstreamCacheStatus, altAge     string
	staleAltSHA256                                      string

	markdown, text, contentSource, renderedVia string
	warnings                                   []string
}

func (h *RouteHandler) readHTMLPage(ctx context.Context, run scrapeRun, res crawl.Result, raw, finalURL string) *pageReading {
	p := &pageReading{h: h, ctx: ctx, run: run, res: res, raw: raw, finalURL: finalURL}
	p.extract()
	switch {
	case run.kind() == classify.KindRender && res.Rendered:
		p.renderedVia = "browser"
	case res.Rendered:
		p.renderedVia = renderedAuto
	}
	if res.Outcome == classify.OutcomeOK {
		p.readSources()
	}
	p.assemble()
	p.rescueFromDescription()
	return p
}

func (p *pageReading) extract() {
	o := p.run.opts
	p.doc = extract.ExtractHTMLDocumentFull(p.raw, extract.FullExtractOptions{
		BaseURL: p.finalURL, OnlyMainContent: o.onlyMain, IncludeImages: o.includeImages, IncludeTags: o.includeTags, ExcludeTags: o.excludeTags,
	})
	p.words = countWords(p.doc.Markdown)
}

// mayReplacePage reports that another source may answer in place of the page: the caller asked for nothing that only
// the page, or a browser showing it, has.
func (p *pageReading) mayReplacePage() bool {
	return p.run.kind() == classify.KindScrape && !p.run.opts.needsPage()
}

func (p *pageReading) readSources() {
	acted := p.run.interact() != nil // the caller acted on the page, so only the page can answer
	if !acted {
		p.readVideo()
		p.shop = p.readShop()
	}
	if scoped := p.run.opts.scoped(); !scoped && !p.doc.Authoritative {
		if p.shop == nil {
			p.readSchema()
		}
		if p.shop == nil && !p.schemaIsBody && !acted {
			p.cms = p.readCMS()
		}
		if p.shop == nil && p.cms == nil && !acted {
			p.recall = p.readRecall()
		}
		if p.shop == nil && p.cms == nil && !p.schemaIsBody {
			p.scripts = p.readScripts()
		}
		p.useWikipediaName()
		if p.shop == nil && p.scripts == nil {
			p.readThinPosting()
		}
		if !acted && p.needsBrowser() {
			p.render()
		}
	}
	if !p.run.opts.scoped() && len(p.res.CapturedJSON) > 0 {
		p.captured = scriptSource(extract.DistillCapturedJSONResponses(capturedPayloads(p.res.CapturedJSON), p.finalURL, jobs.DefaultHTMLToMD))
	}
	if !acted {
		p.readAlternate()
	}
	if !p.run.opts.scoped() && !p.doc.Authoritative {
		p.posting = jobs.ExtractJobPostingJSONLD(p.raw, p.finalURL, p.doc.Markdown)
	}
}

func capturedPayloads(captured []browser.CapturedJSONResponse) []extract.CapturedJSONPayloadInput {
	out := make([]extract.CapturedJSONPayloadInput, len(captured))
	for i, c := range captured {
		out[i] = extract.CapturedJSONPayloadInput{URL: c.URL, Method: c.Method, Status: c.Status, Body: c.Body}
	}
	return out
}

// readVideo puts the title, channel and description of a YouTube video in place of the player page's scraps of text.
func (p *pageReading) readVideo() {
	u, err := url.Parse(p.finalURL)
	if err != nil || u.Path != "/watch" || !strings.Contains(p.raw, `"videoDetails"`) {
		return
	}
	if host := strings.ToLower(u.Hostname()); host != "youtube.com" && host != "www.youtube.com" && host != "m.youtube.com" {
		return
	}
	meta := extract.ExtractYouTubeWatchMetadataFromHTML(p.raw, p.finalURL)
	if meta == nil || p.doc.ExtractorID != "" || countWords(meta.Markdown) <= p.words {
		return
	}
	p.video = true
	p.doc.Title, p.doc.Author = firstNonEmpty(meta.Title, p.doc.Title), firstNonEmpty(meta.Author, p.doc.Author)
	p.doc.Description = firstNonEmpty(meta.Description, p.doc.Description)
	p.doc.Markdown, p.doc.Text = meta.Markdown, meta.Markdown
	p.words = countWords(p.doc.Markdown)
}

func (p *pageReading) readSchema() {
	p.schema = extract.ExtractUniversalSchemaOrg(p.raw, p.finalURL, jobs.DefaultHTMLToMD)
	if p.schema == nil || p.schema.Markdown == "" || p.doc.ExtractorID != "" {
		return
	}
	listLike := slices.Contains([]string{"FAQPage", "QAPage", "DiscussionForumPosting"}, p.schema.SchemaType) || len(p.schema.Records) >= 2
	p.schemaIsBody = (p.words < shortPageWords && countWords(p.schema.Markdown) >= max(25, 2*p.words)) || (p.words < moderatePageWords && listLike)
}

// useWikipediaName takes the address of the article itself when Wikipedia showed it under a redirect's name.
func (p *pageReading) useWikipediaName() {
	if article := extract.ParseWikipediaArticleURL(p.doc.CanonicalURL); article != nil && strings.EqualFold(article.Host, hostOfURL(p.finalURL)) {
		p.finalURL = article.CanonicalURL
	}
}

// needsBrowser reports that the page has almost no text but has scripts or an embedded page that would add some.
func (p *pageReading) needsBrowser() bool {
	mode := strings.ToLower(strings.TrimSpace(p.run.req.RenderMode))
	if (mode != "" && mode != "auto") || p.res.Rendered || p.run.kind() != classify.KindScrape || p.doc.ExtractorID != "" ||
		p.shop != nil || p.cms != nil || p.recall != nil || p.scripts != nil || p.schemaIsBody || p.postingIsBody || p.video {
		return false
	}
	if !jobs.IsThinScriptedPage(p.raw, p.doc.Markdown) && (p.words >= thinPageWords || !classify.HasExternalOrWidgetIframe(p.raw, p.finalURL).HasExternalIframe) {
		return false
	}
	if spec := jobs.ResolveATSPreFetchSpec(p.run.u); spec != nil && spec.ID == "workday-job" && p.words < 20 && !strings.Contains(strings.ToLower(p.raw), "jobposting") {
		return false // Workday shows this shell for a job that is gone
	}
	state := classify.ClassifyContentStateFull(classify.ContentStateInput{
		Status: p.res.Status, URL: p.run.u, FinalURL: p.finalURL, Title: p.doc.Title, Markdown: p.doc.Markdown, RawHTML: p.raw, NowMs: time.Now().UnixMilli(),
	}).State
	return state != "closed_posting" && state != "temporarily_unavailable"
}

// render reads the page again in a browser, and keeps that reading only when it says more.
func (p *pageReading) render() {
	settle := defaultSettleMs
	if p.run.opts.waitMs > 0 {
		settle = min(maxSettleMs, p.run.opts.waitMs)
	}
	res, _, ok := p.h.fetchForScrape(p.ctx, p.run, p.run.browserCall("render-1", p.finalURL, settle))
	if !ok {
		if res.Problem == browser.ErrBrowserUnavailable.Error() && p.words < thinPageWords {
			warning := noBrowserForThin
			if _, relayed := relayCallerOf(p.ctx); relayed {
				warning = noBrowserHere // only the hub that sent the request knows the other nodes
			}
			p.warnings = append(p.warnings, warning)
		}
		return
	}
	raw := decodeReplyBodyString(res)
	if raw == "" || !utf8.ValidString(raw) {
		return
	}
	seen := &pageReading{h: p.h, ctx: p.ctx, run: p.run, res: res, raw: raw, finalURL: firstNonEmpty(res.FinalURL, p.finalURL)}
	seen.extract()
	if seen.words <= p.words && len(res.CapturedJSON) == 0 {
		return
	}
	res.ContentType, res.Rendered = renderedContentType, true
	if res.Llms == nil {
		res.Llms = p.res.Llms
	}
	p.res, p.raw, p.finalURL, p.doc, p.renderedVia = res, raw, seen.finalURL, seen.doc, renderedAuto
	if p.schema == nil {
		p.schema = extract.ExtractUniversalSchemaOrg(raw, p.finalURL, jobs.DefaultHTMLToMD)
	}
}

// bodySource is the source that answers in place of the page, or nil when the page answers itself.
func (p *pageReading) bodySource() *pageSource {
	for _, s := range []*pageSource{p.shop, p.cms, p.recall, p.scripts} {
		if s != nil && strings.TrimSpace(s.markdown) != "" {
			return s
		}
	}
	return nil
}

// assemble takes the Markdown of the best source and adds the key facts its prose leaves out.
func (p *pageReading) assemble() {
	body := p.bodySource()
	switch {
	case p.altMarkdown != "":
		_, _, p.markdown = extract.OriginMarkdown(p.altMarkdown)
		p.text = p.markdown
	case body != nil:
		p.markdown, p.text = body.markdown, body.markdown
	case p.schemaIsBody:
		p.markdown, p.text = p.schema.Markdown, p.schema.Markdown
	default:
		p.markdown, p.text = p.doc.Markdown, p.doc.Text
	}
	if p.scripts != nil {
		p.contentSource = sourceScripts
	}
	o := p.run.opts
	if strings.TrimSpace(p.markdown) == "" && p.renderedVia != "" && o.onlyMain && len(o.includeTags) == 0 && len(o.excludeTags) == 0 {
		// A small app can hold all of its content in its header, sidebar or footer.
		p.markdown = extract.ExtractHTMLDocumentFull(p.raw, extract.FullExtractOptions{
			BaseURL: p.finalURL, StripHiddenSubtrees: true, IncludeImages: o.includeImages,
		}).Markdown
	}
	if p.altMarkdown == "" && p.shop == nil {
		p.addFacts()
	}
	p.markdown, _, _, _, _ = extract.FinalizeScrapedMarkdown(p.markdown, p.finalURL, extract.FullExtractOptions{IncludeImages: o.includeImages})
	p.text = firstNonEmpty(extract.SanitizeScrapedMarkdown(p.text), p.markdown)
	if p.postingIsBody && p.altMarkdown == "" {
		p.text = p.markdown
	}
}

func (p *pageReading) addFacts() {
	if p.captured != nil && p.captured.markdown != "" && countWords(p.markdown) < shortPageWords {
		p.markdown = joinBlocks(p.markdown, p.captured.markdown)
		if p.bodySource() == nil && !p.schemaIsBody && countWords(p.doc.Text) < shortPageWords {
			p.text = p.markdown
		}
	} else if p.needsSchemaFacts() {
		facts := extract.MissingSchemaHeaderMarkdown(p.schema.HeaderMarkdown, p.markdown)
		p.markdown = belowHeading(p.markdown, facts, p.schema.Title)
	}
	if p.posting == nil {
		return
	}
	facts := jobs.MissingJobPostingHeaderMarkdown(*p.posting, p.markdown)
	if facts != "" && !strings.Contains(truncateUTF8(p.markdown, 400), "**Compensation**:") {
		p.markdown = belowHeading(p.markdown, facts, p.posting.Title)
	}
}

// needsSchemaFacts reports that the page is short and its structured data has facts to add.
func (p *pageReading) needsSchemaFacts() bool {
	if p.schema == nil || p.schema.HeaderMarkdown == "" || p.schemaIsBody || p.posting != nil || p.cms != nil || strings.HasPrefix(p.doc.ExtractorID, "schema-") {
		return false
	}
	card, _, _ := strings.Cut(p.markdown, pageTextHeading)
	return countWords(card) < 60
}

// belowHeading puts facts below the heading that md starts with, or below one made of title when it has none.
func belowHeading(md, facts, title string) string {
	md = strings.TrimSpace(md)
	if strings.HasPrefix(md, "# ") {
		heading, rest, _ := strings.Cut(md, "\n")
		return joinBlocks(heading, facts, rest)
	}
	if title != "" {
		title = "# " + title
	}
	return joinBlocks(title, facts, md)
}

// rescueFromDescription answers with the page's own description when the page has almost no text.
func (p *pageReading) rescueFromDescription() {
	desc, words := p.doc.Description, countWords(p.markdown)
	if p.res.Outcome != classify.OutcomeOK || p.doc.Authoritative || p.run.opts.scoped() || p.shop != nil || p.scripts != nil || p.doc.UnhydratedCSRShell ||
		words >= thinPageWords || countWords(desc) < 18 || countWords(desc) <= 2*words {
		return
	}
	md := desc
	if p.doc.Title != "" {
		md = "# " + p.doc.Title + "\n\n" + desc
	}
	p.markdown, _, _, _, _ = extract.FinalizeScrapedMarkdown(md, p.finalURL, extract.FullExtractOptions{IncludeImages: p.run.opts.includeImages})
	p.text, p.contentSource = extract.SanitizeScrapedMarkdown(desc), sourceDescription
}

// mayUseOutsideRenderer reports that nothing but a renderer is left to read the page with.
func (p *pageReading) mayUseOutsideRenderer() bool {
	return !p.doc.Authoritative && p.shop == nil && p.scripts == nil && !p.video && p.doc.ExtractorID != "nfpa" &&
		!strings.EqualFold(strings.TrimSpace(p.run.req.RenderMode), "off")
}
