package catalog

import (
	"encoding/json"
	"reflect"
	"testing"
)

func decodeProduct(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func checkRecord(t *testing.T, got *CatalogRecord, want string) {
	t.Helper()
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if g, w := decodeProduct(t, string(b)), decodeProduct(t, want); !reflect.DeepEqual(g, w) {
		t.Errorf("got  %s\nwant %s", b, want)
	}
}

func TestNormalizeWooCommerceProduct(t *testing.T) {
	// A variable product: the variants take the price of the product, and a variant without a SKU takes its SKU too.
	got := NormalizeWooCommerceProductRecord(decodeProduct(t, `{
		"id": 41, "name": "Trail Pump", "slug": "trail-pump", "permalink": "https://shop.example/product/trail-pump/",
		"sku": "TP-1", "is_in_stock": true, "description": "<p>Fits <b>all</b> valves.</p>",
		"prices": {"price": "2450", "regular_price": "3000", "currency_code": "eur", "currency_minor_unit": 2},
		"brands": [{"name": "Example Tools"}], "categories": [{"name": "Pumps"}], "tags": [{"name": "new"}, {"name": ""}, "x"],
		"images": [{"src": "https://shop.example/a.jpg"}, {"url": "https://shop.example/b.jpg"}, {"src": "https://shop.example/a.jpg"}, 7],
		"attributes": [{"name": "Colour", "terms": [{"name": "Red"}, {"name": "Blue"}, 3]}, {"name": "", "terms": []}, 5],
		"variations": [{"id": 42, "attributes": [{"name": "Colour", "value": "Red"}], "is_in_stock": false, "sku": "TP-1-R"}, {"id": 43, "attributes": []}, 9],
		"date_created": "2026-01-02T03:04:05", "updated_at": "2026-02-03T04:05:06"}`), "https://shop.example", nil)
	checkRecord(t, got, `{"platform": "woocommerce", "origin": "https://shop.example", "productId": "41", "handle": "trail-pump",
		"url": "https://shop.example/product/trail-pump/", "title": "Trail Pump", "vendor": "Example Tools", "productType": "Pumps", "tags": ["new"],
		"descriptionText": "Fits all valves.", "publishedAt": "2026-01-02T03:04:05", "updatedAt": "2026-02-03T04:05:06",
		"images": ["https://shop.example/a.jpg", "https://shop.example/b.jpg"], "options": [{"name": "Colour", "values": ["Red", "Blue"]}],
		"variants": [
			{"variantId": "42", "sku": "TP-1-R", "title": "Red", "options": ["Red"], "price": 24.5, "compareAt": 30, "currency": "EUR", "available": false, "grams": null, "image": "https://shop.example/a.jpg"},
			{"variantId": "43", "sku": "TP-1", "title": null, "options": [], "price": 24.5, "compareAt": 30, "currency": "EUR", "available": true, "grams": null, "image": "https://shop.example/a.jpg"}]}`)

	// Little data: title for name, sale_price for price, a currency without decimals, no link, no pictures.
	got = NormalizeWooCommerceProductRecord(decodeProduct(t, `{"id": 7, "title": "Bell", "type": "simple", "short_description": "Loud",
		"prices": {"sale_price": "900", "currency_code": "JPY", "currency_minor_unit": 0}, "published_at": "2026-01-02", "date_modified": "2026-01-03"}`),
		"https://shop.example", &WooNormalizeOptions{Fields: "lean"})
	checkRecord(t, got, `{"platform": "woocommerce", "origin": "https://shop.example", "productId": "7", "handle": "7", "url": "https://shop.example/product/7/",
		"title": "Bell", "vendor": null, "productType": "simple", "tags": [], "publishedAt": "2026-01-02", "updatedAt": "2026-01-03", "options": [],
		"variants": [{"variantId": "7", "sku": null, "title": null, "options": [], "price": 900, "compareAt": null, "currency": "JPY", "available": null, "grams": null, "image": null}]}`)

	limited := NormalizeWooCommerceProductRecord(decodeProduct(t, `{"id": 1, "name": "A", "images": [{"src": "https://shop.example/a.jpg"}, {"src": "https://shop.example/b.jpg"}],
		"variations": [{"id": 2}, {"id": 3}]}`), "https://shop.example", &WooNormalizeOptions{MaxImages: 1, MaxVariants: 1})
	if len(*limited.Images) != 1 || len(limited.Variants) != 1 {
		t.Errorf("limits: %d images, %d variants", len(*limited.Images), len(limited.Variants))
	}
	if NormalizeWooCommerceProductRecord(nil, "", nil) != nil || NormalizeWooCommerceProductRecord(map[string]any{"id": 1.0}, "", nil) != nil {
		t.Error("a product without a name must give no record")
	}
}

func TestNormalizeShopifyProduct(t *testing.T) {
	// products.json: prices are text in whole units, pictures point at variants, ajaxV adds what products.json leaves out.
	got := NormalizeShopifyProductRecord(decodeProduct(t, `{
		"id": 10, "title": "Road Tire", "handle": "road-tire", "vendor": "Example Rubber", "product_type": "Tires", "tags": "road, folding,",
		"images": [{"id": 1, "src": "https://cdn.example/a.jpg", "variant_ids": [11]}, {"id": 2, "url": "https://cdn.example/b.jpg"}, {"src": "javascript:1"}, "https://cdn.example/c.jpg", "https://cdn.example/c.jpg"],
		"options": [{"name": "Size", "values": ["25", "28"]}, {"name": "Title", "values": ["Default Title"]}, "Colour", "Title"],
		"variants": [
			{"id": 11, "sku": "RT-25", "title": "25", "option1": "25", "price": "1,049.00", "compare_at_price": "1200.00", "grams": 249.6},
			{"id": 12, "title": "Default Title", "options": ["28", "Default Title"], "price": "39.5", "compare_at_price": "0", "available": true, "image_id": 2, "inventory_policy": "deny", "inventory_quantity": 3},
			{"id": 13, "price": "", "featured_image": {"url": "https://cdn.example/d.jpg"}}, {"id": 14, "price": "-1", "featured_image": "https://cdn.example/e.jpg"}, 5]}`),
		"https://shop.example", &ShopifyNormalizeOptions{Currency: "usd", AjaxVariantsByID: map[string]map[string]any{"11": {"available": false, "barcode": "B-11", "sku": "other"}}})
	if got.URL != "https://shop.example/products/road-tire" || !reflect.DeepEqual(got.Tags, []string{"road", "folding"}) ||
		!reflect.DeepEqual(*got.Images, []string{"https://cdn.example/a.jpg", "https://cdn.example/b.jpg", "https://cdn.example/c.jpg"}) ||
		!reflect.DeepEqual(got.Options, []CatalogOption{{"Size", []string{"25", "28"}}, {"Colour", []string{}}}) {
		t.Errorf("url %s, tags %q, images %q, options %+v", got.URL, got.Tags, *got.Images, got.Options)
	}
	b, _ := json.Marshal(map[string]any{"v": got.Variants})
	want := `{"v": [
		{"variantId": "11", "sku": "RT-25", "barcode": "B-11", "title": "25", "options": ["25"], "price": 1049, "compareAt": 1200, "currency": "USD", "available": false, "grams": 250, "image": "https://cdn.example/a.jpg"},
		{"variantId": "12", "sku": null, "title": null, "options": ["28"], "price": 39.5, "compareAt": null, "currency": "USD", "available": true, "inventoryPolicy": "deny", "inventoryQuantity": 3, "grams": null, "image": "https://cdn.example/b.jpg"},
		{"variantId": "13", "sku": null, "title": null, "options": [], "price": null, "compareAt": null, "currency": "USD", "available": null, "grams": null, "image": "https://cdn.example/d.jpg"},
		{"variantId": "14", "sku": null, "title": null, "options": [], "price": null, "compareAt": null, "currency": "USD", "available": null, "grams": null, "image": "https://cdn.example/e.jpg"}]}`
	if !reflect.DeepEqual(decodeProduct(t, string(b)), decodeProduct(t, want)) {
		t.Errorf("got  %s\nwant %s", b, want)
	}

	// product.js: prices are whole cents, as a number or as digits.
	got = NormalizeShopifyProductRecord(decodeProduct(t, `{"id": 1, "title": "Bell", "type": "Bells", "tags": ["a", 2], "variants": [{"id": 2, "price": 1999}, {"id": 3, "price": "2500"}, {"id": 4, "price": "x"}]}`), "https://shop.example", nil)
	if *got.Variants[0].Price != 19.99 || *got.Variants[1].Price != 25 || got.Variants[2].Price != nil || *got.ProductType != "Bells" || len(got.Tags) != 2 {
		t.Errorf("product.js: %+v", got)
	}
}

func TestParseJSONLDPriceOffer(t *testing.T) {
	for _, tc := range []struct {
		in, currency string
		price        float64
		available    any
	}{
		{`{"price": 12.5, "priceCurrency": "usd", "availability": "https://schema.org/InStock"}`, "USD", 12.5, true},
		{`{"offers": [{"lowPrice": "10", "priceCurrency": "EUR", "availability": "SoldOut"}]}`, "EUR", 10, false},
		{`{"offers": {"price": "$7.00", "availability": "PreOrder"}}`, "USD", 7, true},
		{`{"price": 1, "priceCurrency": "dollars"}`, "", 1, nil},
	} {
		price, currency, available := parseJSONLDPriceOffer(decodeProduct(t, tc.in))
		if price == nil || *price != tc.price || (currency == nil) != (tc.currency == "") || currency != nil && *currency != tc.currency ||
			(available == nil) != (tc.available == nil) || available != nil && *available != tc.available {
			t.Errorf("%s: price %v, currency %v, available %v", tc.in, price, currency, available)
		}
	}
	if p, c, a := parseJSONLDPriceOffer(nil); p != nil || c != nil || a != nil {
		t.Error("no offer must give nothing")
	}
}
