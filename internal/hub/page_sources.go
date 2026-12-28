package hub

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/catalog"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// A page often says more than its visible HTML: a shop's own JSON, the CMS behind it, the data in its scripts. This
// file finds those sources. page_reading.go picks the best one.

const (
	maxTitleChars       = 512
	maxDescriptionChars = 2_000

	thinPageWords     = 50  // below this a page may need a browser, or its description may say more
	shortPageWords    = 80  // below this data from the page's scripts may say more
	moderatePageWords = 120 // below this a CMS, or a list in the page's scripts, may say more

	maxPlatformScanBytes = 512 << 10
	maxRecallScanBytes   = 120_000
	maxGatsbyBytes       = 2 << 20
)

// pageSource is what one source says about the page.
type pageSource struct {
	id  string // the adapter that read it
	url string // where it was read, when that was not the page

	title, description, author, publishedTime, modifiedTime, markdown string

	links      []string
	records    []map[string]any
	structured map[string]any
	pagination any
	total      *int
	returned   *int
	truncated  *bool
	nextCursor string
	live       bool // read from the site's API just now, so newer than the page
	decoded    string
}

func positive(n int) *int {
	if n <= 0 {
		return nil
	}
	return &n
}

func onlyTrue(b bool) *bool {
	if !b {
		return nil
	}
	return &b
}

func shopSource(id string, doc *catalog.TwinFormattedDoc) *pageSource {
	if doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil
	}
	s := &pageSource{
		id: id, title: doc.Title, description: doc.Description, author: doc.Author, publishedTime: doc.PublishedTime, markdown: doc.Markdown,
		links: doc.Links, records: doc.RecordMaps(), total: doc.Total, returned: doc.Returned, truncated: doc.Truncated, nextCursor: doc.NextCursor, live: true,
	}
	if doc.Pagination != nil {
		s.pagination = doc.Pagination
	}
	return s
}

func siteToolSource(id string, doc *extract.DeclarativeFormattedDoc) *pageSource {
	if doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil
	}
	s := &pageSource{
		id: id, title: doc.Title, description: doc.Description, author: doc.Author, publishedTime: doc.PublishedTime, markdown: doc.Markdown,
		links: doc.Links, records: doc.Records, total: doc.Total, returned: doc.Returned, truncated: doc.Truncated, nextCursor: doc.NextCursor, live: true,
	}
	if doc.Pagination != nil {
		s.pagination = doc.Pagination
	}
	return s
}

func cmsSource(id, twinURL string, doc *extract.CMSAutoTwinFormatted) *pageSource {
	if doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil
	}
	return &pageSource{
		id: id, url: twinURL, title: doc.Title, description: doc.Description, publishedTime: doc.PublishedTime, modifiedTime: doc.ModifiedTime,
		markdown: doc.Markdown, records: doc.Records, structured: doc.Structured, total: positive(doc.Total), returned: positive(doc.Returned),
		truncated: onlyTrue(doc.Truncated), nextCursor: doc.NextCursor, live: true, decoded: doc.RawDecodedStringsForPICheck,
	}
}

func scriptSource(doc *extract.HydratedFrameworkStateResult) *pageSource {
	if doc == nil {
		return nil
	}
	return &pageSource{
		title: doc.Title, description: doc.Description, markdown: doc.Markdown, records: doc.Records, structured: doc.Structured,
		total: positive(doc.Total), returned: positive(doc.Returned), truncated: onlyTrue(doc.Truncated), nextCursor: doc.NextCursor,
		decoded: doc.RawDecodedStringsForPICheck,
	}
}

// fetchSource fetches one document that belongs to the page, always within robots.txt. The body is "" when it cannot
// be had, and the caller goes on with the page.
func (p *pageReading) fetchSource(adapterID string, req crawl.Request) (string, crawl.Result) {
	ctx, span, _ := otel.StartChildSpan(p.ctx, p.h.deps.OtelExporter, "edgefetch.hub.twin", 1, map[string]any{
		"edgefetch.twin.candidate": adapterID, "url.full": req.URL,
	})
	req.ID, req.RedirectsTo = "source-1", firstNonEmpty(adapterID, crawl.SameHost)
	if req.Kind == "" {
		req.Kind, req.Accept = classify.KindJSON, "application/json"
	}
	res, _, ok := p.h.fetchForScrape(ctx, p.run, crawl.FetchCall{
		MaxSeconds: 25, Options: crawl.Options{Concurrency: 1, IncludeBody: true, MaxBytes: maxAdapterBytes, RespectRobots: crawl.Bool(true)},
		Requests: []crawl.Request{req},
	})
	trusted, _ := extract.ValidateTwinRedirectFull(adapterID, req.URL, res.FinalURL, "")
	body := decodeReplyBodyString(res)
	if !ok || !trusted || !utf8.ValidString(body) || strings.TrimSpace(body) == "" {
		span.SetAttribute("edgefetch.twin.hit", false)
		span.End(false, "source_unavailable")
		return "", res
	}
	span.SetAttribute("edgefetch.twin.hit", true)
	span.End(true, "")
	return body, res
}

func (p *pageReading) fetchJSON(adapterID, u string) string {
	body, _ := p.fetchSource(adapterID, crawl.Request{URL: u})
	return body
}

// readShop reads a product or a collection from the shop software's own API.
func (p *pageReading) readShop() *pageSource {
	if p.doc.Authoritative || p.run.opts.scoped() {
		return nil
	}
	headers := lowerHeadersMap(p.res.ResponseHeaders)
	if !p.doc.SkipOverlayEnrichment {
		switch {
		case !strings.HasSuffix(hostOfURL(p.finalURL), ".myshopify.com") && catalog.IsShopifyHTMLOrHeaders(p.raw, headers):
			if p.h != nil {
				p.h.rememberShopifyURL(p.finalURL)
			}
			return p.readShopify()
		case catalog.IsWooCommerceHTMLOrHeaders(p.raw, headers):
			return p.readWooCommerce()
		case catalog.IsSquarespaceCommerceHTMLOrHeaders(p.raw, headers):
			if u := catalog.ResolveSquarespaceCommerceTwinURL(p.finalURL); u != "" {
				return shopSource("squarespace-commerce", catalog.FormatSquarespaceCommerceJSON(p.fetchJSON("", u), p.finalURL))
			}
			return nil
		case catalog.IsSFCCDemandwareHTMLOrHeaders(p.raw, headers):
			if twin := catalog.ResolveSFCCProductVariationTwinURL(p.finalURL, p.raw); twin != nil {
				return shopSource("sfcc-demandware", catalog.FormatSFCCProductVariationJSON(p.fetchJSON("", twin.VariationURL), p.finalURL, p.raw, p.doc.Markdown))
			}
			return nil
		case catalog.IsMagento2HTMLOrHeaders(p.raw, headers):
			if u := catalog.ResolveMagento2RenderInfoTwinURL(p.finalURL, p.raw); u != "" && !p.hasMagentoVariants() {
				return shopSource("shopware-magento", catalog.FormatMagento2RenderInfoJSON(p.fetchJSON("", u), p.finalURL, p.raw))
			}
			return nil
		}
	}
	if !p.mayReplacePage() {
		return nil
	}
	return p.readPlatform(headers)
}

func (p *pageReading) readShopify() *pageSource {
	currency := ""
	fetch := func(u string) string { // the price is in the currency of the reply, which may not be the page's
		body, res := p.fetchSource("", crawl.Request{URL: u})
		if body != "" && currency == "" {
			currency = extract.ResponseCurrency(lowerHeadersMap(res.ResponseHeaders))
		}
		return body
	}
	priced := func() string { return firstNonEmpty(currency, catalog.ExtractShopifyCurrencyFromHTML(p.raw)) }
	if product := catalog.ResolveCustomDomainShopifyProductTwinURL(p.finalURL); product != nil {
		if body := fetch(product.JSONURL); body != "" {
			params := catalog.ShopifyEnrichParams{RawJSON: body, ProductURL: p.finalURL, Currency: priced()}
			if lacksStockState(body) {
				params.AjaxJSBody = p.fetchJSON("", product.JSURL)
			}
			return shopSource("shopify", catalog.EnrichShopifyProductFromJSON(params))
		}
		body := fetch(product.JSURL)
		return shopSource("shopify", catalog.EnrichShopifyProductFromJSON(catalog.ShopifyEnrichParams{
			RawJSON: body, ProductURL: p.finalURL, Currency: priced(), IsAjaxJS: extract.BoolPtr(true),
		}))
	}
	if list := catalog.ResolveCustomDomainShopifyCollectionTwinURL(p.finalURL); list != nil {
		body := fetch(list.JSONURL)
		return withRecords(shopSource("shopify", catalog.FormatShopifyProductsFeedTwin(body, p.finalURL, catalog.ShopifyFeedFormatOptions{TwinURL: list.JSONURL, Currency: priced()})))
	}
	return nil
}

// lacksStockState reports that a product's JSON does not say whether its first variant is in stock.
func lacksStockState(body string) bool {
	type variants []struct {
		Available *bool `json:"available"`
	}
	var parsed struct {
		Product struct {
			Variants variants `json:"variants"`
		} `json:"product"`
		Variants variants `json:"variants"`
	}
	if json.Unmarshal([]byte(body), &parsed) != nil {
		return false
	}
	all := parsed.Product.Variants
	if all == nil {
		all = parsed.Variants
	}
	return len(all) == 0 || all[0].Available == nil
}

func withRecords(s *pageSource) *pageSource {
	if s == nil || len(s.records) == 0 {
		return nil
	}
	return s
}

func (p *pageReading) readWooCommerce() *pageSource {
	if product := catalog.ResolveCustomDomainWooCommerceProductTwinURL(p.finalURL); product != nil {
		return shopSource("woocommerce", catalog.EnrichWooCommerceProductFromStoreAPI(catalog.WooEnrichParams{
			RawJSON: p.fetchJSON("", product.StoreAPIURL), ProductURL: p.finalURL, Slug: product.Slug, FallbackBodyMD: p.doc.Markdown,
		}))
	}
	list := catalog.ResolveCustomDomainWooCommerceCatalogTwinURL(p.finalURL)
	if list == nil {
		return nil
	}
	if s := withRecords(shopSource("woocommerce", catalog.FormatWCStoreAPIListTwinWithOptions(p.fetchJSON("", list.StoreAPIURL), p.finalURL, list.StoreAPIURL))); s != nil {
		return s
	}
	found := catalog.ExtractWooCommerceCatalogHTML(p.finalURL, p.raw, p.doc.Markdown, "woocommerce")
	if found == nil {
		return nil
	}
	s := shopSource("woocommerce", &catalog.TwinFormattedDoc{
		Title: found.Title, Description: found.Description, Markdown: found.Markdown, Links: found.Links, Records: found.Records,
	})
	if s != nil {
		s.live = false
	}
	return s
}

// hasMagentoVariants reports that the page itself already gave the prices of a Magento product's variants.
func (p *pageReading) hasMagentoVariants() bool {
	if p.doc.ExtractorID != "shopware-magento" || len(p.doc.Records) == 0 {
		return false
	}
	raw, _ := json.Marshal(p.doc.Records[0]["variants"])
	var variants []struct {
		Price any `json:"price"`
	}
	_ = json.Unmarshal(raw, &variants)
	if len(variants) == 1 {
		_, priced := variants[0].Price.(float64)
		return priced
	}
	return len(variants) > 1
}

// readPlatform reads the API of a hosted platform (a forum, a help centre, a search service) the page was built with.
func (p *pageReading) readPlatform(headers map[string]string) *pageSource {
	found := extract.DiscoverPlatformCompanionTwin(truncateUTF8(p.raw, maxPlatformScanBytes), extract.PlatformTwinDiscoveryInput{
		PageURL: p.finalURL, AllowPageKeyTwins: p.run.opts.pageKeyTwins, Headers: headers, ExistingExtractorID: p.doc.ExtractorID,
	})
	keysAllowed := p.run.opts.pageKeyTwins != nil && *p.run.opts.pageKeyTwins
	if !found.Matched || found.AdapterID == "" || found.Format == "" || (found.RequiresPageKeyOptIn && !keysAllowed) {
		return nil
	}
	first := crawl.Request{URL: found.FetchURL, Headers: found.Headers}
	if found.Method == "POST" {
		first.Method, first.RequestBody, first.ContentType = found.Method, found.RequestBody, found.ContentType
	}
	for _, req := range []crawl.Request{first, {URL: found.FallbackFetchURL, Headers: found.Headers}} {
		if req.URL == "" || !extract.IsSafeDeclarativeTwinURL(req.URL) {
			continue
		}
		req.Accept, req.Kind = firstNonEmpty(found.Accept, "application/json"), classify.KindJSON
		if strings.Contains(req.Accept, "html") || strings.Contains(req.Accept, "xml") {
			req.Kind = classify.KindText
		}
		body, _ := p.fetchSource(found.AdapterID, req)
		if s := p.platformDocument(found, body); s != nil {
			s.url = extract.ScrubTwinURLSecrets(req.URL)
			return s
		}
	}
	return nil
}

func (p *pageReading) platformDocument(found extract.PlatformTwinCandidate, body string) *pageSource {
	if body == "" {
		return nil
	}
	if found.Format == extract.PlatformTwinStoreAPI {
		return shopSource(found.AdapterID, catalog.FormatStoreTwin(found.AdapterID, body, p.finalURL))
	}
	doc, ok := extract.FormatPlatformTwin(found, body, p.finalURL, jobs.DefaultHTMLToMD)
	if !ok {
		return nil
	}
	return siteToolSource(found.AdapterID, doc)
}

// readCMS reads a thin page from the REST API of WordPress or the page data of Gatsby.
func (p *pageReading) readCMS() *pageSource {
	if p.words >= moderatePageWords || p.doc.ExtractorID != "" || !p.mayReplacePage() {
		return nil
	}
	if u := extract.DiscoverWordPressRestTwinURL(p.raw, p.finalURL, ""); u != "" {
		s := cmsSource("wordpress-rest", u, extract.FormatWordPressRestPostJSON(p.fetchJSON("", u), p.finalURL, jobs.DefaultHTMLToMD))
		if s != nil {
			if n := countWords(s.markdown); n > p.words && n >= 30 {
				return s
			}
		}
	}
	if p.words >= 60 {
		return nil
	}
	if u := extract.ResolveGatsbyPageDataTwinURL(p.raw, p.finalURL, ""); u != "" {
		if body := p.fetchJSON("", u); body != "" && len(body) <= maxGatsbyBytes {
			s := cmsSource("gatsby-page-data", u, extract.FormatGatsbyPageDataJSON(body, p.finalURL, jobs.DefaultHTMLToMD))
			if s != nil && (countWords(s.markdown) > 2*p.words || len(s.records) >= 3) {
				return s
			}
		}
	}
	return nil
}

var (
	reCPSCRecallPath = regexp.MustCompile(`(?i)^/recalls/\d{4}/`)
	reCPSCRecallNum  = regexp.MustCompile(`(?i)Recall\s*(?:Number|No\.?|#)\s*:?\s*(?:<[^>]{0,60}>|\s|\*|` + "`" + `)*([0-9]{2}-?[0-9]{2,5})`)
)

// readRecall reads a recall notice of the US Consumer Product Safety Commission from the agency's recall API.
func (p *pageReading) readRecall() *pageSource {
	page, err := url.Parse(p.run.u)
	if err != nil || !p.mayReplacePage() {
		return nil
	}
	host := strings.TrimPrefix(strings.ToLower(page.Hostname()), "www.")
	if p.doc.ExtractorID != "cpsc-recalls" && (host != "cpsc.gov" || !reCPSCRecallPath.MatchString(page.Path)) {
		return nil
	}
	found := reCPSCRecallNum.FindStringSubmatch(p.doc.Markdown + "\n" + truncateUTF8(p.raw, maxRecallScanBytes))
	if found == nil {
		return nil
	}
	u := "https://www.saferproducts.gov/RestWebServices/Recall?RecallNumber=" + strings.ReplaceAll(found[1], "-", "")
	doc, ok := extract.FormatDeclarativeTwinByURL(u, p.fetchJSON("cpsc-recalls", u), p.finalURL)
	if !ok {
		return nil
	}
	s := siteToolSource("cpsc-recalls", doc)
	if s != nil {
		s.url = u
	}
	return s
}

// readScripts reads the data a JavaScript framework left in the page for its own use.
func (p *pageReading) readScripts() *pageSource {
	if p.doc.InertiaHydrated && strings.TrimSpace(p.doc.Markdown) != "" {
		return &pageSource{title: p.doc.Title, description: p.doc.Description, markdown: p.doc.Markdown}
	}
	hasRecords := len(p.doc.Records) > 0
	if (p.doc.ExtractorID != "" && hasRecords) || p.words >= moderatePageWords || (p.words >= shortPageWords && hasRecords) {
		return nil
	}
	s := scriptSource(extract.RecoverSSRHydrationContent(p.raw, p.finalURL, jobs.DefaultHTMLToMD))
	if s != nil && ((p.words < shortPageWords && countWords(s.markdown) > 2*p.words) || len(s.records) >= 3) {
		return s
	}
	return nil
}

// readThinPosting puts the description of a job in the page's structured data in place of a page with almost no text.
func (p *pageReading) readThinPosting() {
	if p.words >= thinPageWords || !strings.Contains(strings.ToLower(p.raw), "jobposting") {
		return
	}
	posting := jobs.ExtractJobPostingJSONLD(p.raw, p.finalURL, p.doc.Markdown)
	if posting == nil || posting.Title == "" {
		return
	}
	body, _ := jobs.DefaultHTMLToMD(jobs.InspectRawJobPostingJSONLDLinear(p.raw).DescriptionHTML, p.finalURL)
	if countWords(body) < 20 {
		return
	}
	p.doc.Markdown = joinBlocks("# "+posting.Title, jobs.FormatJobPostingHeaderMarkdown(*posting), body)
	p.doc.Text, p.doc.Title = p.doc.Markdown, firstNonEmpty(p.doc.Title, posting.Title)
	p.postingIsBody = true
}

// readAlternate reads the Markdown that the site, or GitHub, has for the same page.
func (p *pageReading) readAlternate() {
	off := p.run.req.DiscoverLlmsTxt != nil && !*p.run.req.DiscoverLlmsTxt
	if p.run.req.wantsHTMLBody(p.run.opts) || p.run.opts.json != nil || p.run.kind() != classify.KindScrape {
		return
	}
	if extract.IsSiteSpecificExtractorID(p.doc.ExtractorID) && extract.HasSiteHTMLAdapterRoute(p.finalURL) && strings.TrimSpace(p.doc.Markdown) != "" {
		return
	}
	if llms := p.res.Llms; !off && llms != nil && llms.UsedCompanionMd && len(strings.TrimSpace(p.res.Markdown)) >= 32 && !reHTMLStart.MatchString(p.res.Markdown) {
		p.altMarkdown, p.altURL, p.altKind = strings.TrimSpace(p.res.Markdown), firstNonEmpty(llms.CompanionMdURL, p.doc.MarkdownAlternateURL), "companion_markdown"
		p.altContentType = firstNonEmpty(llms.CompanionContentType, "text/markdown; charset=utf-8")
		p.altETag, p.altLastModified, p.altSHA256 = llms.CompanionETag, llms.CompanionLastModified, llms.CompanionSHA256
		p.altCacheControl, p.altUpstreamCacheStatus, p.altAge = llms.CompanionCacheControl, llms.CompanionCacheStatus, llms.CompanionAge
		return
	}
	if file := gitHubFileOf(p.finalURL); file != nil {
		if text, _, _ := p.h.fetchGitHubText(p.ctx, p.run, file); text != "" {
			p.altMarkdown, p.altURL, p.altKind = file.document(text, p.finalURL).Markdown, file.url, "adapter_twin"
		}
		return
	}
	alt, err := url.Parse(p.doc.MarkdownAlternateURL)
	if off || err != nil || alt.Scheme != "https" || !strings.EqualFold(alt.Hostname(), hostOfURL(p.finalURL)) {
		return
	}
	if p.res.Llms != nil && p.res.Llms.CompanionStale && strings.EqualFold(alt.String(), p.res.Llms.CompanionMdURL) {
		return
	}
	body, resAlt := p.fetchSource("", crawl.Request{URL: alt.String(), Kind: classify.KindText, Accept: "text/plain"})
	if text := strings.TrimSpace(body); len(text) >= 32 && !reHTMLStart.MatchString(text) {
		altLastMod := firstNonEmpty(resAlt.LastModified, lowerHeadersMap(resAlt.ResponseHeaders)["last-modified"])
		originLastMod := firstNonEmpty(p.res.LastModified, lowerHeadersMap(p.res.ResponseHeaders)["last-modified"])
		originT, okOrigin := crawl.ParseHTTPOrRFC3339Time(originLastMod)
		altT, okAlt := crawl.ParseHTTPOrRFC3339Time(altLastMod)
		if okOrigin && okAlt && originT.After(altT) {
			p.staleAltSHA256 = sha256HexStr(body)
			p.warnings = append(p.warnings, fmt.Sprintf("companion Markdown (%s, Last-Modified %s) is older than origin HTML (Last-Modified %s); served live origin HTML instead",
				alt.String(), altLastMod, originLastMod))
			return
		}
		p.altMarkdown, p.altURL, p.altKind = text, alt.String(), "companion_markdown"
		p.altContentType = firstNonEmpty(resAlt.ContentType, "text/markdown; charset=utf-8")
		altFresh := freshnessFromHeaders(resAlt.ETag, resAlt.LastModified, resAlt.ResponseHeaders)
		p.altETag = altFresh.etag
		p.altLastModified = altFresh.lastModified
		p.altCacheControl = altFresh.cacheControl
		p.altUpstreamCacheStatus = altFresh.upstreamCacheStatus
		p.altAge = altFresh.age
		p.altSHA256 = sha256HexStr(body)
	}
}

func joinBlocks(blocks ...string) string {
	var kept []string
	for _, b := range blocks {
		if b = strings.TrimSpace(b); b != "" {
			kept = append(kept, b)
		}
	}
	return strings.Join(kept, "\n\n")
}
