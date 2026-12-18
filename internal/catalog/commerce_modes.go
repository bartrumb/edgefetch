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

func containsFoldASCII(haystack, needle string) bool {
	n := len(needle)
	if n == 0 {
		return true
	}
	if len(haystack) < n {
		return false
	}
	firstLo := needle[0]
	if firstLo >= 'A' && firstLo <= 'Z' {
		firstLo += 'a' - 'A'
	}
	firstHi := firstLo - ('a' - 'A')
	isLetter := firstLo >= 'a' && firstLo <= 'z'
	limit := len(haystack) - n
	for i := 0; i <= limit; i++ {
		b := haystack[i]
		if b != firstLo && (!isLetter || b != firstHi) {
			continue
		}
		if strings.EqualFold(haystack[i:i+n], needle) {
			return true
		}
	}
	return false
}

// FormatCommerceMode formats a commerce twin body by its legacy mode name.
func FormatCommerceMode(mode, rawJSON, origURL string) *TwinFormattedDoc {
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
	case "ecwid_v3_json":
		return formatCommerceViaAdapterDSLV2("ecwid", rawJSON, origURL)
	case "big_cartel_json":
		return formatCommerceViaAdapterDSLV2("big-cartel", rawJSON, origURL)
	case "spree_solidus_json":
		return formatCommerceViaAdapterDSLV2("spree-solidus", rawJSON, origURL)
	case "medusa_product":
		return formatCommerceViaAdapterDSLV2("medusa", rawJSON, origURL)
	case "saleor_graphql":
		return formatCommerceViaAdapterDSLV2("saleor", rawJSON, origURL)
	case "prestashop_quickview":
		return FormatPrestaShopQuickviewJSON(rawJSON, origURL)
	default:
		return nil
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

// FormatPrestaShopQuickviewJSON delegates PrestaShop quickview JSON formatting to the pure-data `prestashop` dslV2 manifest.
func FormatPrestaShopQuickviewJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("prestashop", rawJSON, origURL)
}
