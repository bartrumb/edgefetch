package catalog

import "github.com/bartrumb/edgefetch/v2/internal/extract"

// FormatWCStoreAPIListTwin formats a `/wp-json/wc/store/v1/products` list response into a TwinFormattedDoc.
func FormatWCStoreAPIListTwin(rawBody, origURL string) *TwinFormattedDoc {
	return FormatWCStoreAPIListTwinWithOptions(rawBody, origURL, "")
}

func applyAdapterHTML(adapterID, rawHTML, pageURL string) *extract.DeclarativePostFetchResult {
	res, _ := extract.ExtractHTMLOnValidatedManifest(extract.LookupBuiltInManifest(adapterID), rawHTML, pageURL, "", nil)
	return res
}

func applySiteAdapters(rawHTML, pageURL, currentMD string, htmlToMD func(frag, base string) (string, []string)) (*extract.DeclarativePostFetchResult, bool) {
	return extract.ApplyDeclarativeHTMLExtractorLazy(rawHTML, pageURL, currentMD, nil, false, htmlToMD)
}
