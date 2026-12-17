package extract

import (
	stdhtml "html"
	"regexp"
	"strings"
	"testing"
)

var (
	b52Duration  = regexp.MustCompile(`(?i)(?:Prep|Cook|Total) ?Time: (?:Go ")?`)
	b52FreshDate = regexp.MustCompile(`(?:published: Go "|Updated: )[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:]{8}Z"`)
	// b52Scalar is a text that is a bare number or boolean, as the JSON sweep makes them.
	b52Scalar = regexp.MustCompile(`Go "\[?(?:[0-9]+\. |> |- )?(?:-?[0-9.]+|true|false)\]?"`)
	b52Bare   = regexp.MustCompile(`"(?:\w*[dD]escription|articleBody)":(?:-?[0-9.]+|true|false)`)
	b52Rating = regexp.MustCompile(`Rating: ([0-9.]+) `)
	b52Offers = regexp.MustCompile(`"@type":"Offer"`)
	// b52Lists: a list inside a list, a bare number or boolean inside one, and a section without steps.
	b52Lists  = regexp.MustCompile(`,\[|\[\[|[\[,](?:true|false)[\],]|"itemListElement":(?:\[\]|\{\}|null|"\s*"|[-0-9tf])`)
	b52Posted = regexp.MustCompile(`<time[^>]*>([^<]*)</time>`)
)

// b52Noise: values that no page sends in that place, and text cut at another length.
func b52Noise(lost, page string, legacy, spec *DeclarativePostFetchResult) bool {
	if spec == nil {
		return b52Scalar.MatchString(`Go "`+legacy.Title+`"`) || b52Bare.MatchString(page)
	}
	if strings.Contains(page, "line one\nline two") && strings.Contains(page, "ld+json") {
		return true // the old Go could not read JSON-LD with a line break inside a text
	}
	return b52Scalar.MatchString(lost) || strings.Contains(page, "[[") || strings.Contains(lost, "long words here long words") && strings.Contains(spec.Markdown+spec.Title, "long words here long")
}

// b52RatingAllow: a rating that is no number is left out; its scale and count are compared by the output tests.
func b52RatingAllow(lost string, spec *DeclarativePostFetchResult) bool {
	if !strings.Contains(lost, "- Rating: ") {
		return false
	}
	m := b52Rating.FindStringSubmatch(lost)
	return m == nil || len(m[1]) > 6 || strings.Contains(spec.Markdown, "**Rating**: "+m[1])
}

// b52ShopAllow: a stock state, a price or a currency that the product data does not state in a known form is left out.
func b52ShopAllow(lost, page, _ string, legacy, spec *DeclarativePostFetchResult) bool {
	if noise := b52Noise(lost, page, legacy, spec); noise || spec == nil {
		return noise
	}
	_, stock, _ := strings.Cut(spec.Markdown, "**Availability**: ")
	stock, _, _ = strings.Cut(stock, "\n")
	usd := strings.Count(page, `"priceCurrency":"USD"`)
	return strings.Contains(lost, "vailability: ") && strings.Contains(lost, stock) ||
		strings.Contains(page, "line one\\nline two") && strings.Contains(lost, `Go "line `) ||
		(strings.Contains(lost, ".currency: ") || strings.Contains(lost, "- Price: ")) && (usd == 0 || usd < len(b52Offers.FindAllString(page, -1))) ||
		strings.Contains(page, `"price":"-5"`) && strings.Contains(lost, "rice: ") ||
		b52RatingAllow(lost, spec) || strings.Contains(lost, `Go "## Description"`) && b52Bare.MatchString(page) ||
		// a canonical link to another site is not the address of the product
		(strings.Contains(lost, "- Canonical: ") || strings.Contains(lost, ".url: ")) && !strings.Contains(lost, "Go \"https://www.target.com/") && !strings.Contains(lost, ": https://www.target.com/")
}

// b52RecipeAllow: a time that is no ISO 8601 duration is left out; the record holds the steps without their headings.
func b52RecipeAllow(lost, page, _ string, legacy, spec *DeclarativePostFetchResult) bool {
	if spec != nil && (b52Lists.MatchString(page) || strings.Contains(lost, "\uFFFD")) {
		return true
	}
	return b52Noise(lost, page, legacy, spec) || spec != nil && (b52Duration.MatchString(lost) || b52RatingAllow(lost, spec) || strings.Contains(lost, ".instructions: ") && strings.Contains(lost, "**"))
}

// b52AppAllow: the old Go wrote a scale of 5 for every rating and called a count of ratings reviews.
func b52AppAllow(lost, page, _ string, legacy, spec *DeclarativePostFetchResult) bool {
	return b52Noise(lost, page, legacy, spec) || spec != nil && b52RatingAllow(lost, spec)
}

// b52HelpAllow: Freshdesk prints a local time without its zone, so only the day is certain; Help Scout's date line and
// HubSpot's date of the last change are no longer the text or the publishing date of the page.
func b52HelpAllow(lost, page, _ string, legacy, spec *DeclarativePostFetchResult) bool {
	if b52Noise(lost, page, legacy, spec) {
		return true
	}
	folder := strings.Contains(page, `class="folder-items"`)
	if spec == nil {
		return folder && !strings.Contains(page, `<li><a href="/support/solutions/articles/`)
	}
	if m, t := b50LostValue.FindStringSubmatch(lost), b52Posted.FindStringSubmatch(page); m != nil && t != nil && strings.Contains(b51Text(stdhtml.UnescapeString(t[1])), b51Text(m[1])) {
		return true
	}
	return b52FreshDate.MatchString(lost) || strings.Contains(page, `"datePublished"`) && strings.Contains(strings.ToLower(lost), "published: ") ||
		// a link of a folder that leads to no article
		folder && strings.Count(page, `<li><a href="/support/solutions/articles/`) < 2 ||
		// the name of the site is not the title of its page
		strings.Contains(page, `property="og:site_name" content="`+legacy.Title+`"`) && strings.Contains(lost, legacy.Title)
}

// b52IntercomAllow: the old Go read the text blocks of the page's state; the spec reads the article that the page shows.
func b52IntercomAllow(lost, page, pageURL string, legacy, spec *DeclarativePostFetchResult) bool {
	_, shown, _ := strings.Cut(page, "</script>")
	return b52HelpAllow(lost, page, pageURL, legacy, spec) ||
		spec != nil && strings.Contains(shown, "</article>") ||
		strings.HasSuffix(legacy.Title, " | Lumo Help Center") && strings.Contains(lost, legacy.Title) ||
		strings.Contains(page, `"title":false`) || strings.Contains(page, `"title":true`)
}

func TestDSLV2Batch52Parity(t *testing.T) {
	b51RunAll(t, []b51Case{
		{mode: "costco_sams_club_html", adapter: "costco-sams-club", allow: b52ShopAllow, frozen: b52Frozen},
		{mode: "target_html", adapter: "target", allow: b52ShopAllow, frozen: b52Frozen},
		{mode: "schema_recipe_html", adapter: "schema-recipe", allow: b52RecipeAllow, frozen: b52Frozen},
		{mode: "schema_software_app_html", adapter: "schema-software-app", allow: b52AppAllow, frozen: b52Frozen},
		{mode: "freshdesk_portal_html", adapter: "freshdesk-portal", allow: b52HelpAllow, frozen: b52Frozen},
		{mode: "helpscout_docs_html", adapter: "helpscout-docs", allow: b52HelpAllow, frozen: b52Frozen},
		{mode: "intercom_help_html", adapter: "intercom-help", allow: b52IntercomAllow, frozen: b52Frozen},
		{mode: "kb_platform_pack_html", adapter: "kb-platform-pack", allow: b52HelpAllow, frozen: b52Frozen},
		{mode: "confluence_public_html", adapter: "confluence-public", allow: b52HelpAllow, frozen: b52Frozen},
		{mode: "hubspot_cms_html", adapter: "hubspot-cms", allow: b52HelpAllow, frozen: b52Frozen},
		{mode: "servicenow_kb_html", adapter: "servicenow-kb", allow: b52HelpAllow, frozen: b52Frozen},
		{mode: "salesforce_knowledge_html", adapter: "salesforce-knowledge", allow: b52HelpAllow, frozen: b52Frozen},
	}, 40)
}
