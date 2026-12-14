package catalog

import (
	"net/url"
	"strings"
)

func originFromURLStr(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

// FormatWave2aCommerceMode dispatches Wave 2A commerce twin modes for Go WASM & declarative manifests.
func FormatWave2aCommerceMode(mode, rawJSON, origURL string) *TwinFormattedDoc {
	switch mode {
	case "vtex_product":
		return FormatVTEXProductJSON(rawJSON, origURL)
	case "sap_occ_product":
		return FormatSAPOCCProductJSON(rawJSON, origURL)
	case "oracle_commerce_product":
		return FormatOracleCommerceProductJSON(rawJSON, origURL)
	case "hcl_wcs_product":
		return FormatHCLWCSProductJSON(rawJSON, origURL)
	case "lightspeed_ecom_json":
		return FormatLightspeedEcomJSON(rawJSON, origURL)
	default:
		return FormatWave2bCommerceMode(mode, rawJSON, origURL)
	}
}

// FormatVTEXProductJSON delegates VTEX product and variations JSON formatting to the pure-data `vtex` dslV2 manifest.
func FormatVTEXProductJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("vtex", rawJSON, origURL)
}

// FormatSAPOCCProductJSON delegates SAP Commerce Cloud OCC JSON formatting to the pure-data `sap-commerce-occ` dslV2 manifest.
func FormatSAPOCCProductJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("sap-commerce-occ", rawJSON, origURL)
}

// FormatOracleCommerceProductJSON delegates Oracle Commerce Cloud JSON formatting to the pure-data `oracle-commerce` dslV2 manifest.
func FormatOracleCommerceProductJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("oracle-commerce", rawJSON, origURL)
}

// FormatHCLWCSProductJSON delegates HCL WebSphere Commerce JSON formatting to the pure-data `hcl-websphere-commerce` dslV2 manifest.
func FormatHCLWCSProductJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("hcl-websphere-commerce", rawJSON, origURL)
}

// FormatLightspeedEcomJSON delegates Lightspeed eCom JSON formatting to the pure-data `lightspeed-ecom` dslV2 manifest.
func FormatLightspeedEcomJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("lightspeed-ecom", rawJSON, origURL)
}
