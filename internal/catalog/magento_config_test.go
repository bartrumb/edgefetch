package catalog

import (
	"strings"
	"testing"
)

// Invalid UTF-8 grows when it is lower-cased as Unicode, so an offset found in that copy pointed past the page.
func TestMagentoConfigSurvivesInvalidUTF8(t *testing.T) {
	page := `<script type="text/x-magento-init">` + strings.Repeat("\xff", 64) + `</script>`
	if got := extractMagentoInitSwatchConfig(page); got != nil {
		t.Fatalf("got %v from a script that is not JSON", got)
	}
}

func TestMagentoConfigIsTheSameOnEveryRead(t *testing.T) {
	page := `<script type="text/x-magento-init">{
		"#b": {"Magento_Swatches/js/swatch-renderer": {"jsonConfig": {"productId": "2"}}},
		"#a": {"Magento_Swatches/js/swatch-renderer": {"jsonConfig": {"productId": "1"}}},
		"#c": {"Magento_Swatches/js/swatch-renderer": {"jsonConfig": {"productId": "3"}}}
	}</SCRIPT>`
	for range 50 {
		if got := extractMagentoInitSwatchConfig(page)["productId"]; got != "1" {
			t.Fatalf("got the config of product %v, want the first selector's", got)
		}
	}
}

func TestMagentoVariantWithoutLabelsHasAnEmptyOptionList(t *testing.T) {
	c := &magentoConfig{base: CatalogVariantRecord{Options: []string{}}}
	if v := c.variant("10", nil); v.Options == nil {
		t.Fatal("options is nil, which JSON writes as null")
	}
}
