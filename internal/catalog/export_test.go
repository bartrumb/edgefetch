package catalog

import "github.com/bartrumb/edgefetch/v2/internal/extract"

// FormatWCStoreAPIListTwin formats a `/wp-json/wc/store/v1/products` list response into a TwinFormattedDoc.
func FormatWCStoreAPIListTwin(rawBody, origURL string) *TwinFormattedDoc {
	return FormatWCStoreAPIListTwinWithOptions(rawBody, origURL, "")
}

func applyAdapterHTML(adapterID, rawHTML, pageURL string) *extract.DeclarativePostFetchResult {
	return extract.ApplyAdapterDSLV2HTMLAs(adapterID, rawHTML, pageURL, adapterID)
}
