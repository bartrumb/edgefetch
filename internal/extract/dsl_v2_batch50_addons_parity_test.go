package extract

import (
	"bytes"
	"encoding/json"
	stdhtml "html"
	"regexp"
	"strings"
	"testing"
)

const (
	b50RechargeSeed = `{"ld":{"@context":"https://schema.org","@type":"Product","name":"Paper Rolls","brand":{"@type":"Brand","name":"Lumo Paper"},"sku":"WG_48","description":"48 recycled rolls.","offers":{"@type":"Offer","price":"52.00","priceCurrency":"USD","availability":"https://schema.org/InStock"}},"groups":[{"name":"Subscribe & Save","selling_plans":[{"name":"Every 4 Weeks","description":"Save 10%"},{"name":"Every 8 Weeks"}]}]}`
	b50KlaviyoSeed  = `{"site":"Casely","desc":"Protective phone cases.","h1":"Shop Cases","cid":"L74p8W","account":"Q1w2E3","form":"XyZ123","cls":"AbC999","slug":"casely","text":"Sign up for 15% off your first order."}`
	b50HydrogenSeed = `{"state":{"loaderData":{"root":{"layout":{"shop":{"id":"gid://shopify/Shop/1","name":"Lumo Store","description":"Lamps and more.","primaryDomain":{"url":"https://lumo.example.com"}}}},"routes/_index":{"featuredCollections":{"nodes":[{"id":"gid://shopify/Collection/1","title":"Snowboards","handle":"snowboards"}]},"recommendedProducts":{"nodes":[{"id":"gid://shopify/Product/1","title":"The Snowboard","handle":"hydrogen-snowboard","vendor":"Snowdevil","priceRange":{"minVariantPrice":{"amount":"699.95","currencyCode":"USD"}}}]},"products":{"edges":[{"node":{"title":"Edge Lamp","handle":"edge-lamp"}}]}},"routes/p":{"product":{"title":"Main Lamp","handle":"main-lamp","selectedVariant":{"price":{"amount":"12.0","currencyCode":"EUR"}}}}}}}`
)

func b50AddonCases() []b50Case {
	recharge := func(head string) func(string) string {
		return func(j string) string {
			var v struct{ LD, Groups json.RawMessage }
			_ = json.Unmarshal([]byte(j), &v)
			return `<html><head><title>Paper Rolls | Shop</title><meta property="og:site_name" content="Lumo Shop"><script src="https://static.rechargecdn.com/widget.min.js?shop=lumo-example.myshopify.com"></script>` + head + `<script type="application/ld+json">` + string(v.LD) + `</script></head><body><h1>Paper Rolls</h1><variant-purchase-selector><option>Deliver every 4 weeks</option></variant-purchase-selector><script>var prod={"selling_plan_groups":` + string(v.Groups) + `};</script></body></html>`
		}
	}
	klaviyo := func(j string) string {
		var m map[string]any
		_ = json.Unmarshal([]byte(j), &m)
		f := func(k string) string {
			s, _ := m[k].(string)
			return stdhtml.EscapeString(s)
		}
		return `<html><head><title>Casely | Cases</title><meta property="og:site_name" content="` + f("site") + `"><meta name="description" content="` + f("desc") + `"><script async src="https://static.klaviyo.com/onsite/js/` + f("cid") + `/klaviyo.js?company_id=` + f("cid") + `"></script><script src="https://cdn.attn.tv/` + f("slug") + `/dtag.js"></script><script>var _learnq=_learnq||[];_learnq.push(['account','` + f("account") + `']);</script></head><body><h1>` + f("h1") + `</h1><div class="klaviyo-form-` + f("cls") + `" data-klaviyo-form-id="` + f("form") + `"><p>` + f("text") + `</p></div></body></html>`
	}
	hydrogen := func(j string) string {
		return `<html><head><title>Lumo Store</title></head><body><h1>Lumo Front</h1><p>Welcome to our store of lamps and other good things.</p><script>window.__remixContext = ` + j + `;</script></body></html>`
	}
	const product = "https://shop.example.com/products/paper-rolls"
	return []b50Case{
		{"recharge counted", "recharge_bold_subscriptions_html", "recharge-bold-subscriptions", product, b50RechargeSeed, recharge(`<div data-one-time-only="false" selling_plans_size="14"></div>`), nil, b50RechargeAllow, false},
		{"bold", "recharge_bold_subscriptions_html", "recharge-bold-subscriptions", product, b50RechargeSeed, recharge(`<meta property="product:price:amount" content="1,050.5"><meta property="product:price:currency" content="EUR"><link href="https://option.boldapps.net/a.css">`), nil, b50RechargeAllow, false},
		{"klaviyo", "klaviyo_attentive_forms_html", "klaviyo-attentive-forms", "https://www.casely.example.com/", b50KlaviyoSeed, klaviyo, nil, b50KlaviyoAllow, false},
		{"hydrogen", "shopify_hydrogen_html", "shopify-hydrogen", "https://lumo.example.com/", b50HydrogenSeed, hydrogen, nil, b50HydrogenAllow, true},
	}
}

var (
	b50OddText   = regexp.MustCompile(`"price":"[^"]*[a-zA-Z(]|"price":"[0-9]+\.[0-9]+\.|javascript:|#8203;`)
	b50ZeroName  = regexp.MustCompile(`"(?:name|title)":0`)
	b50FormID    = regexp.MustCompile(`^[A-Za-z0-9]{4,16}$`)
	b50OddHandle = regexp.MustCompile(`Go ".*/(?:products|collections)/[^)\s]*[^A-Za-z0-9_.)"-]|handle: Go ".*[^A-Za-z0-9_."-].*", spec`)
)

// b50RechargeAllow lists the defects of the Go: a schema URL as availability, and a "|" that split a table row.
func b50RechargeAllow(lost string, data any, legacy *DeclarativePostFetchResult) bool {
	what, rest, _ := strings.Cut(lost, ": Go ")
	if raw, _ := json.Marshal(data); bytes.Contains(raw, []byte(`"brand":[`)) && strings.Contains(rest, "Lumo Shop") || b50OddText.Match(raw) {
		return true // a listed brand, and text in the price field
	}
	return legacy == nil || strings.Contains(what, "title") && strings.Contains(rest, "long words") || strings.Contains(rest, "- Availability: ") || what == "table row" && (strings.Contains(rest, "a | b") || strings.Contains(rest, "long wor |"))
}

func TestDSLV2Batch50StoreAddonsParity(t *testing.T) { b50RunAll(t, b50AddonCases(), 1500) }

// b50KlaviyoAllow: the Go cut a longer class name short and called the piece a form ID.
func b50KlaviyoAllow(lost string, data any, legacy *DeclarativePostFetchResult) bool {
	if raw, _ := json.Marshal(data); b50OddText.Match(raw) {
		return true
	}
	m, _ := data.(map[string]any)
	cls, _ := m["cls"].(string)
	return legacy == nil || (strings.Contains(lost, "orm") || strings.Contains(lost, "refuses")) && !b50FormID.MatchString(cls)
}

// b50HydrogenAllow: the Go made a link from any text in the shop's domain field.
func b50HydrogenAllow(lost string, data any, legacy *DeclarativePostFetchResult) bool {
	if b50OddHandle.MatchString(lost) || strings.Contains(lost, "a | b") || strings.Contains(lost, "long wor]") {
		return true // a handle is one path segment
	}
	if raw, _ := json.Marshal(data); b50ZeroName.Match(raw) || b50OddText.Match(raw) {
		return true // a shop or collection named 0
	}
	return legacy == nil || (strings.HasPrefix(lost, "link: ") || strings.Contains(lost, "- Domain: ")) && !strings.Contains(strings.SplitN(lost, ", spec ", 2)[0], "/products/")
}
