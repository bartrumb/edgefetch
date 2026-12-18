package extract

const (
	wave3ResaleMaxHTMLBytes = 2 * 1024 * 1024
	wave3ResaleMaxJSONBytes = maxSiteJSONBytes
)

// wave3ResaleDSLV2HTMLModes maps Category P Resale & Marketplaces HTML modes migrated to pure-data dslV2 (DSL v2 batch 45).
var wave3ResaleDSLV2HTMLModes = map[string]string{
	"used_bikes_shopify_html": "used-bikes-shopify",
}

// registerBuiltinHTMLModesWave3Resale registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Resale() {
	registerWave3ResaleHTMLModes()
}

func registerWave3ResaleHTMLModes() {
	registerDSLV2DispatchHTMLModes(wave3ResaleDSLV2HTMLModes)
}
