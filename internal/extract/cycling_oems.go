package extract

const (
	wave3CyclingMaxHTMLBytes    = 2 * 1024 * 1024
	wave3CyclingStdHTMLMaxBytes = 1 * 1024 * 1024
	wave3CyclingMaxJSONBytes    = maxSiteJSONBytes / 2
)

// wave3CyclingOEMsDSLV2HTMLModes maps Category O2 Cycling OEMs, Geometry & E-Bike Safety HTML modes migrated to pure-data dslV2 (DSL v2 batch 45).
var wave3CyclingOEMsDSLV2HTMLModes = map[string]string{
	"qbp_frame_brands_html":       "qbp-frame-brands",
	"mtb_geometry_brands_html":    "mtb-geometry-brands",
	"geometrygeeks_99spokes_html": "geometrygeeks-99spokes",
	"sheldon_brown_html":          "sheldon-brown",
	"ul_product_iq_html":          "ul-product-iq",
	"e_bike_state_laws_html":      "e-bike-state-laws",
	"cpsc_ebike_incidents_html":   "cpsc-ebike-incidents",
}

// registerBuiltinHTMLModesWave3CyclingOems registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3CyclingOems() {
	registerWave3CyclingOEMsHTMLModes()
}

func registerWave3CyclingOEMsHTMLModes() {
	registerDSLV2DispatchHTMLModes(wave3CyclingOEMsDSLV2HTMLModes)
}
