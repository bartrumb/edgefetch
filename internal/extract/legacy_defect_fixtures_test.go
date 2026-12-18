package extract

import "path/filepath"

// legacyDefectFixtures are live-page fixtures added after the DSL v2 migrations, for defects the legacy Go extractors
// had too. Their expected output differs from the frozen legacy copy on purpose, so the differential parity suites do
// not use them as seeds. The migration goldens and the fixture harness still check them.
var legacyDefectFixtures = map[string]bool{
	"supremecourt-gov/opinions-two-tables.json":                  true, // legacy read only the first opinions table
	"bis-entity-list/banner-then-main-h1.json":                   true, // legacy title was the site banner
	"bis-entity-list/press-release-h2.json":                      true,
	"fed-h15-datadownload/release-banner-h1.json":                true,
	"mitre-cwe-capec/live-capec-entry.json":                      true,
	"mitre-cwe-capec/live-cwe-entry.json":                        true,
	"sheldon-brown/article-footer-h1.json":                       true, // legacy title was the footer heading
	"finalsite/home-element-h1.json":                             true, // legacy title was a news list heading
	"acalog/index-script-notice.json":                            true, // legacy description opened with the "Javascript is currently not supported" notice
	"edx-coursera/long-course-facts.json":                        true, // legacy cut course facts mid-word at 40 or 80 characters
	"spotify-web-api/track-page-artist-name.json":                true, // legacy printed the artist's URL as the artist
	"tmdb/tv-page-first-air-date.json":                           true, // legacy had no date for TV series
	"discogs/release-page-id-404.json":                           true, // legacy refused every ID that starts with 404
	"discogs/release-page-album-artist.json":                     true, // legacy missed the artist, label, format, country and year of a release
	"igdb/game-page-details.json":                                true, // legacy read only the name and description
	"bugzilla/bmo-status-and-comments.json":                      true, // legacy missed status, product, component and comments on bugzilla.mozilla.org
	"bugzilla/classic-component-link.json":                       true, // legacy printed "(show other bugs)" in the component
	"vscode-open-vsx/item-page-jicontent.json":                   true, // legacy missed item name and version, and printed the page banner
	"browser-addons-amo-cws/cws-item-data.json":                  true, // legacy missed the user count and rating
	"vtex/product-page-own-sku-as-gtin.json":                     true, // legacy printed the store's own SKU as GTIN-8 and missed stock and variants
	"sap-commerce-occ/product-page-images-and-color.json":        true, // legacy dropped image lists and color
	"oracle-commerce/product-page-offered-item.json":             true, // legacy missed the article number of the offered item
	"lightspeed-ecom/product-page-microdata.json":                true, // legacy printed the Microdata MPN as SKU
	"smartetailing/product-page-spec-tables.json":                true, // legacy missed the spec and part number tables
	"big-cartel/product-page-image-list.json":                    true, // legacy dropped image lists and the category
	"spree-solidus/product-page-offer-list.json":                 true, // legacy missed the variants
	"saleor/product-page-variants.json":                          true, // legacy missed the variants
	"ecwid/product-page-image-objects.json":                      true, // legacy dropped ImageObject lists
	"gs1-us-datahub/lookup-page-comparison-table.json":           true, // legacy printed two columns of a comparison table as facts
	"open-icecat/product-page-attribute-blocks.json":             true, // legacy missed every attribute outside a table
	"upcitemdb-barcodelookup/product-page-barcode-as-model.json": true, // legacy printed the barcode as title and model
	"open-product-wikidata-gtin/entry-page-layout-tables.json":   true, // legacy read only the page layout table
	"fcc-id/device-page-detail-tables.json":                      true, // legacy read only the first details table
	"smb-ats-full/listing-link-with-space.json":                  true, // legacy dropped a job link that has a space
	"healthcare-careers/posting-less-than-sign.json":             true, // legacy lost the description after "&lt;15"
	"ukg-paylocity-dover/ukg-state-long-links.json":              true, // legacy cut a long linked cell inside its link and split the row at "|"
	"ecfr/current-part-appendices.json":                          true, // legacy named every appendix after its part and stopped at 25 rows
	"e-bike-state-laws/national-report-washington-dc.json":       true, // legacy took "Washington, D.C." for Washington State
	"usajobs/html-page-location-and-pay-range.json":              true, // legacy missed the location and printed only the lowest pay
	"apple-app-store/version-after-release-notes.json":           true, // legacy read the version from the release notes
	"company-newsrooms/cision-share-boxes.json":                  true, // legacy listed the Share and Subscribe boxes as press releases
	"fed-h15-datadownload/html-choose-packages.json":             true, // legacy listed the data packages without their download links
	"bicycle-brake-docs/tektro-product.json":                     true, // legacy titled every Tektro product with the site name and missed its "Technical Document" link
}

func isLegacyDefectFixture(path string) bool {
	return legacyDefectFixtures[filepath.Base(filepath.Dir(filepath.Dir(path)))+"/"+filepath.Base(path)]
}
