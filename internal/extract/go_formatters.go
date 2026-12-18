package extract

import "strings"

// A route whose page or answer the adapter language cannot describe names a Go formatter with `uses: legacy/<name>`.
// goTwinFormatter lists the ones for API answers and goPageReader the ones for pages. Both are switches inside a
// function: a package-level map of functions would make the linker keep every formatter in every program that imports
// this package, including small WASM builds that never format anything.

// twinFormatter turns an API answer into Markdown and records.
type twinFormatter func(body string, params map[string]string, pageURL string) (*DeclarativeFormattedDoc, bool)

// pageReader turns an HTML page into Markdown and records.
type pageReader func(page *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult

// goTwinFormatter returns the formatter of an API answer, or nil for an unknown name.
func goTwinFormatter(name string) twinFormatter {
	switch name {
	case "apis_guru_list_bounded":
		return formatAPIsGuruList
	case "cms_mrf_csv":
		return formatHospitalPriceCSV
	case "cms_mrf_json":
		return formatHospitalPriceJSON
	case "mitre_attack_stix_bundle":
		return formatMitreAttackBundle
	case "notion_public_site":
		return formatNotionSite
	case "ofac_sdn_xml":
		return formatOFACSanctions
	case "openapi_postman_json":
		return formatOpenAPIOrPostman
	case "sec_xbrl_frames_json":
		return formatSECXBRL
	case "web_compat_json":
		return formatWebCompatData
	}
	return nil
}

// goPageReader returns the reader of a page, or nil for an unknown name.
func goPageReader(name string) pageReader {
	switch name {
	case "bigcommerce_html":
		return readBigCommercePage
	case "notion_public_site_html":
		return readNotionSitePage
	case "shopware_magento_html":
		return readShopwareMagentoPage
	case "sitecore_jss_html":
		return runSitecoreJSSHTMLExtractorDeclHTML
	case "taleo_full_html":
		return readTaleoPage
	}
	return nil
}

// StorePageReader reads one page of an online store.
type StorePageReader func(pageURL, rawHTML, extractorID string) *DeclarativePostFetchResult

var bigCommercePageReader, shopwareMagentoPageReader StorePageReader

// RegisterStorePageReaders sets the two store page readers that live in internal/catalog, which imports this package.
func RegisterStorePageReaders(bigCommerce, shopwareMagento StorePageReader) {
	bigCommercePageReader, shopwareMagentoPageReader = bigCommerce, shopwareMagento
}

func readBigCommercePage(page *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if bigCommercePageReader == nil {
		return nil
	}
	return bigCommercePageReader(page.baseURL, page.rawHTML, extractorID)
}

func readShopwareMagentoPage(page *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if shopwareMagentoPageReader == nil {
		return nil
	}
	return shopwareMagentoPageReader(page.baseURL, page.rawHTML, extractorID)
}

// finishFormattedDoc rejects an empty document and applies the shared cleanup and record limit.
func finishFormattedDoc(doc *DeclarativeFormattedDoc, ok bool, opts finalizeDocOpts) (*DeclarativeFormattedDoc, bool) {
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return commonFinalizeDoc(doc, opts), true
}

// trimJSONBody returns body without a byte order mark and outer spaces, or "" when it is too long or not a JSON object
// or array.
func trimJSONBody(body string, maxBytes int) string {
	if len(body) > maxBytes {
		return ""
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(body, "\ufeff"))
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return ""
	}
	return trimmed
}
