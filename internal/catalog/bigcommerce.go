package catalog

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// IsBigCommerceHTMLOrHeaders detects BigCommerce Stencil storefronts structurally
// from response headers or HTML markers.
func IsBigCommerceHTMLOrHeaders(rawHTML string, headers map[string]string) bool {
	if len(headers) > 0 {
		if readHeaderCaseInsensitive(headers, "x-bc-storefront-type") != "" ||
			readHeaderCaseInsensitive(headers, "x-bc-cache-status") != "" ||
			readHeaderCaseInsensitive(headers, "x-bc-customer-group-id") != "" {
			return true
		}
	}
	if rawHTML == "" {
		return false
	}
	slice := rawHTML
	if len(slice) > 120_000 {
		slice = slice[:120_000]
	}
	return strings.Contains(slice, "cdn11.bigcommerce.com/s-") ||
		strings.Contains(slice, "bigcommerce.com/s-") ||
		strings.Contains(slice, "window.BCData") ||
		strings.Contains(slice, "var BCData") ||
		strings.Contains(slice, "data-cart-item-add") ||
		strings.Contains(slice, "data-product-attributes") ||
		strings.Contains(slice, "mybigcommerce.com") ||
		strings.Contains(slice, "productView-info")
}

func extractBigCommerceBCData(rawHTML string) map[string]any {
	scan := rawHTML
	if len(scan) > 512_000 {
		scan = scan[:512_000]
	}
	var fallbackObj map[string]any
	for _, marker := range []string{"window.BCData", "var BCData", "BCData ="} {
		searchFrom := 0
		for iter := 0; iter < 32 && searchFrom < len(scan); iter++ {
			rel := strings.Index(scan[searchFrom:], marker)
			if rel < 0 {
				break
			}
			searchFrom += rel + len(marker)
			if searchFrom >= len(scan) {
				break
			}
			tail := scan[searchFrom:]
			braceRel := strings.IndexByte(tail, '{')
			if braceRel < 0 || braceRel > 64 {
				continue
			}
			rawJSON, _, ok := extract.ExtractBalancedJSONAt(tail, braceRel, 128*1024)
			if !ok {
				continue
			}
			parsed, okP := parseJSONObjectCommerce(rawJSON)
			if !okP || len(parsed) == 0 {
				continue
			}
			if parsed["product_attributes"] != nil {
				return parsed
			}
			if fallbackObj == nil {
				fallbackObj = parsed
			}
		}
	}
	return fallbackObj
}

// ExtractBigCommerceHTML extracts BigCommerce Stencil product details (`BCData`, JSON-LD, Microdata,
// `form[data-cart-item-add]` options, `<dl class="productView-info">` specs) or category grid cards.
func ExtractBigCommerceHTML(rawURL, rawHTML, _ string, extractorID string) *PostFetchSiteResult {
	if extractorID == "" {
		extractorID = "bigcommerce-store"
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil
	}
	if !IsBigCommerceHTMLOrHeaders(rawHTML, nil) {
		return nil
	}
	page := newBigCommercePage(u, rawURL, rawHTML, extractorID)
	title := page.title()
	if page.isProductView() && title != "" {
		return page.product(title)
	}
	return page.productGrid()
}

const bigCommerceCards = ".productGrid .card, ul.productGrid li.product, article.card[data-entity-id]"

// productGrid reads the cards of a category or search page.
func (p *bigCommercePage) productGrid() *PostFetchSiteResult {
	cards := p.doc.Select(bigCommerceCards, 60)
	if len(cards) == 0 {
		return nil
	}
	records := make([]CatalogRecord, 0, len(cards))
	rows := make([][]string, 0, len(cards))
	links := make([]string, 0, len(cards))
	for idx, card := range cards {
		cTitle := SanitizeCommerceField(card.Text(".card-title a, .card-title, h4, h3"), 300)
		if cTitle == "" {
			continue
		}
		href := ""
		if a := card.First(".card-title a[href], a[href]"); a != nil {
			href = a.AttrOrEmpty("href")
		}
		itemURL := resolveSafeSameOriginOrPublicHTTPS(href, p.url)
		if itemURL == "" {
			itemURL = p.url.String()
		} else {
			links = append(links, itemURL)
		}
		skuPtr := sanitizeCommerceSKU(card.AttrOrEmpty("data-sku"))
		priceText := card.Text(".price--withoutTax, .price")
		price, cur := parseCommercePriceAndCurrency(priceText)
		pid := firstNonEmptyCommerce(card.AttrOrEmpty("data-entity-id"), card.AttrOrEmpty("data-product-id"), strconv.Itoa(idx+1))
		records = append(records, CatalogRecord{
			Platform:  "bigcommerce",
			Origin:    p.origin,
			ProductID: pid,
			Handle:    pid,
			URL:       itemURL,
			Title:     cTitle,
			Tags:      []string{},
			Options:   []CatalogOption{},
			Variants: []CatalogVariantRecord{
				{VariantID: pid, SKU: skuPtr, Options: []string{}, Price: price, Currency: cur},
			},
		})
		rows = append(rows, []string{
			FormatMarkdownLinkCommerce(cTitle, itemURL),
			formatCommerceSKUDisplay(skuPtr, false),
			formatGenericMoneyDisplay(price, cur),
		})
	}
	if len(records) == 0 {
		return nil
	}
	pageTitle := SanitizeCommerceField(p.doc.Text("h1.page-heading, h1"), 300)
	if pageTitle == "" {
		pageTitle = fmt.Sprintf("%s — BigCommerce Catalog (%d products)", strings.ToLower(p.url.Hostname()), len(records))
	}
	return &PostFetchSiteResult{
		ExtractorID: p.extractorID,
		Title:       pageTitle,
		Markdown:    "# " + pageTitle + "\n\n" + FormatGFMTable([]string{"Product", "SKU", "Price"}, rows),
		Links:       links,
		Records:     records,
	}
}
