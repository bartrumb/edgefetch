package catalog

import (
	"strings"
)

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

// FormatWave2bCommerceMode dispatches Wave 2B commerce twin modes (`#6-#13`) for Go WASM & declarative manifests.
func FormatWave2bCommerceMode(mode, rawJSON, origURL string) *TwinFormattedDoc {
	switch mode {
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

// FormatSpreeSolidusJSON delegates Spree/Solidus JSON:API formatting to the pure-data `spree-solidus` dslV2 manifest.
func FormatSpreeSolidusJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("spree-solidus", rawJSON, origURL)
}

// FormatPrestaShopQuickviewJSON delegates PrestaShop quickview JSON formatting to the pure-data `prestashop` dslV2 manifest.
func FormatPrestaShopQuickviewJSON(rawJSON, origURL string) *TwinFormattedDoc {
	return formatCommerceViaAdapterDSLV2("prestashop", rawJSON, origURL)
}
