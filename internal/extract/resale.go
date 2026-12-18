package extract

const (
	resaleMaxHTMLBytes = 2 * 1024 * 1024
	resaleMaxJSONBytes = maxSiteJSONBytes
)

// resaleDSLV2HTMLModes maps Category P Resale & Marketplaces HTML modes migrated to pure-data dslV2 (DSL v2 batch 45).
var resaleDSLV2HTMLModes = map[string]string{
	"used_bikes_shopify_html": "used-bikes-shopify",
}

// registerBuiltinHTMLModesResale registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesResale() {
	registerResaleHTMLModes()
}

func registerResaleHTMLModes() {
	registerDSLV2DispatchHTMLModes(resaleDSLV2HTMLModes)
}
