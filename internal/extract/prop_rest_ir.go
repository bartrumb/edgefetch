package extract

const wave3PRIRMaxHTMLBytes = 2 * 1024 * 1024

// wave3PRIRDSLV2HTMLModes maps Categories F/G/H Property, Restaurant & Investor Relations HTML modes migrated to pure-data dslV2 (DSL v2 batch 45).
var wave3PRIRDSLV2HTMLModes = map[string]string{
	"multifamily_portals_html": "multifamily-portals",
	"idx_broker_showcase_html": "idx-broker-showcase",
	"bentobox_html":            "bentobox",
	"square_toast_menu_html":   "square-toast-menu",
	"schema_menu_html":         "schema-menu",
	"q4_ir_html":               "q4-ir",
	"ir_portal_pack_html":      "ir-portal-pack",
	"company_newsrooms_html":   "company-newsrooms",
}

// registerBuiltinHTMLModesWave3PropRestIr registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3PropRestIr() {
	registerDSLV2DispatchHTMLModes(wave3PRIRDSLV2HTMLModes)
}
