package hub

import (
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

// sources are the sources of the page that were found, the one that says the most for sure first.
func (p *pageReading) sources() []*pageSource {
	var found []*pageSource
	for _, s := range []*pageSource{p.shop, p.cms, p.recall, p.scripts} {
		if s != nil {
			found = append(found, s)
		}
	}
	return found
}

// schemaSource is the structured data of the page in the form of a source.
func (p *pageReading) schemaSource() *pageSource {
	s := p.schema
	if s == nil {
		return &pageSource{}
	}
	return &pageSource{
		title: s.Title, description: s.Description, author: s.Author, publishedTime: s.PublishedTime, modifiedTime: s.ModifiedTime,
		records: s.Records, structured: s.Structured, total: positive(s.Total), returned: positive(s.Returned), decoded: s.RawJSONLDForPICheck,
	}
}

// pageSelf is what the page itself says in the form of a source.
func (p *pageReading) pageSelf() *pageSource {
	d := p.doc
	return &pageSource{
		title: d.Title, description: d.Description, author: d.Author, publishedTime: d.PublishedTime, modifiedTime: d.ModifiedTime,
		records: d.Records, total: d.Total, returned: d.Returned, nextCursor: d.NextCursor,
	}
}

// describe fills in what the answer says about the page.
func (p *pageReading) describe(in *scrapeEnvelopeInput) {
	posting := p.posting
	if posting == nil {
		posting = &jobs.StructuredJobPosting{}
	}
	self, schema := p.pageSelf(), p.schemaSource()
	for _, s := range append(p.sources(), self) {
		in.Title, in.Description = firstNonEmpty(in.Title, s.title), firstNonEmpty(in.Description, s.description)
		in.PublishedTime = firstNonEmpty(in.PublishedTime, s.publishedTime)
		in.Author, in.ModifiedTime = firstNonEmpty(in.Author, s.author), firstNonEmpty(in.ModifiedTime, s.modifiedTime)
	}
	in.Title = firstNonEmpty(in.Title, schema.title, p.res.Title)
	in.Description = firstNonEmpty(in.Description, schema.description, p.res.Description)
	in.Author = firstNonEmpty(in.Author, schema.author)
	in.PublishedTime = firstNonEmpty(in.PublishedTime, posting.DatePosted, schema.publishedTime)
	in.ModifiedTime = firstNonEmpty(in.ModifiedTime, schema.modifiedTime)
	in.SiteName = firstNonEmpty(p.doc.SiteName, posting.HiringOrganization)
	if in.SiteName == "" && p.schema != nil {
		in.SiteName = p.schema.SiteName
	}
	in.ValidThrough = posting.ValidThrough
	in.Markdown, in.Text, in.ContentSource = p.markdown, p.text, p.contentSource
	in.Favicon, in.Language, in.CanonicalURL = firstNonEmpty(p.res.Favicon, p.doc.Favicon), p.doc.Language, p.doc.CanonicalURL
	in.Links, in.Images = p.links(), p.doc.Images
	in.AlternateURL = p.altURL
	for _, s := range p.sources() {
		in.AlternateURL = firstNonEmpty(in.AlternateURL, s.url)
	}
}

// links are the links of the page, and those of the source that answered in its place.
func (p *pageReading) links() []string {
	if p.cms == nil && p.recall == nil && p.scripts == nil && !p.schemaIsBody {
		return p.doc.Links
	}
	more, _ := extract.ExtractMarkdownLinksAndImages(p.markdown, p.finalURL)
	if p.recall != nil {
		more = append(more, p.recall.links...)
	}
	seen := map[string]bool{}
	var out []string
	for _, l := range append(append([]string{}, p.doc.Links...), more...) {
		if !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	return out
}

func (p *pageReading) extractorID() string {
	for _, s := range p.sources() {
		if s.id != "" {
			return s.id
		}
	}
	if p.doc.ExtractorID == "" && extract.ParseWikipediaArticleURL(p.finalURL) != nil {
		return "mediawiki"
	}
	return p.doc.ExtractorID
}

// recordSources are the sources of records, in the order their records are used.
func (p *pageReading) recordSources() []*pageSource {
	all := []*pageSource{p.shop, p.pageSelf(), p.cms, p.scripts, p.captured, p.schemaSource()}
	found := all[:0]
	for _, s := range all {
		if s != nil {
			found = append(found, s)
		}
	}
	return found
}

// records returns the records of the page, and whether they come from the site's API.
func (p *pageReading) records() (records []map[string]any, live bool) {
	for _, s := range p.recordSources() {
		if len(s.records) > 0 {
			return s.records, s.live
		}
	}
	return nil, false
}

// addFields adds the structured fields to the answer.
func (p *pageReading) addFields(out map[string]any) {
	all := p.recordSources()
	for i := len(all) - 1; i >= 0; i-- { // the first source wins
		s := all[i]
		addPaging(out, s.total, s.returned, s.truncated, s.nextCursor)
		if s.pagination != nil {
			out["pagination"] = s.pagination
		}
		if s.structured != nil {
			out["structured"] = extract.EncodeRecordURLs(s.structured)
		}
	}
	if p.posting != nil {
		out["jobPosting"] = encodedURLs(p.posting)
	}
	addScrapeWarnings(out, p.warnings...)
}

// hiddenText is the text of the data in the page as it was written, for the check for instructions to an AI reader.
func (p *pageReading) hiddenText() []string {
	texts := []string{extract.InspectRawSchemaOrgJSONLD(p.raw), jobs.InspectRawJobPostingJSONLDLinear(p.raw).RawDecodedStringsForPICheck}
	for _, s := range []*pageSource{p.cms, p.scripts, p.captured} {
		if s != nil {
			texts = append(texts, s.decoded)
		}
	}
	return texts
}
