package extract

const (
	cyclingOEMsMaxHTMLBytes    = 2 * 1024 * 1024
	cyclingOEMsStdHTMLMaxBytes = 1 * 1024 * 1024
	cyclingOEMsMaxJSONBytes    = maxSiteJSONBytes / 2
)

// cyclingOEMsDSLV2HTMLModes maps Category O2 Cycling OEMs, Geometry & E-Bike Safety HTML modes migrated to pure-data dslV2 (DSL v2 batch 45).
var cyclingOEMsDSLV2HTMLModes = map[string]string{
	"qbp_frame_brands_html":       "qbp-frame-brands",
	"mtb_geometry_brands_html":    "mtb-geometry-brands",
	"geometrygeeks_99spokes_html": "geometrygeeks-99spokes",
	"sheldon_brown_html":          "sheldon-brown",
	"ul_product_iq_html":          "ul-product-iq",
	"e_bike_state_laws_html":      "e-bike-state-laws",
	"cpsc_ebike_incidents_html":   "cpsc-ebike-incidents",
}

// registerBuiltinHTMLModesCyclingOems registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesCyclingOems() {
	registerCyclingOEMsHTMLModes()
}

func registerCyclingOEMsHTMLModes() {
	registerDSLV2DispatchHTMLModes(cyclingOEMsDSLV2HTMLModes)
}
