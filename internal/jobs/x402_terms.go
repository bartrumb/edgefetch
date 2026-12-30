package jobs

import (
	"fmt"
	"math"
	"strings"
)

// x402Reader gathers payment terms from the places where a server may state them.
type x402Reader struct {
	terms        X402PaymentTerms
	expectedHost string
	price        any // as stated, before any check

	sawDeceptiveCurrency bool
	sawRawAssetField     bool
}

// ParseX402PaymentTerms parses HTTP 402 Payment Required headers and JSON bodies into strictly sanitized X402ParseResult.
func ParseX402PaymentTerms(status int, headers map[string]string, rawBody, expectedHost string) *X402ParseResult {
	if status != 402 {
		return nil
	}
	r := &x402Reader{expectedHost: expectedHost}
	header := readPaymentHeader(headers, "payment-required")
	if header == "" {
		header = readPaymentHeader(headers, "x-payment-required")
	}
	if object := tryDecodePaymentHeaderJSON(header); object != nil {
		r.readRequirement(object)
	}
	if len(rawBody) <= 65_536 && strings.HasPrefix(strings.TrimSpace(rawBody), "{") {
		if object, _ := SafeJSONParse(rawBody).(map[string]any); object != nil {
			r.readRequirement(object)
		}
	}
	if challenge := readPaymentHeader(headers, "www-authenticate"); challenge != "" {
		r.readChallenge(challenge)
	}

	if price := r.statedPrice(); price != "" {
		r.terms.Price = price
	}
	r.terms.Price = formatX402PriceString(r.terms, r.sawDeceptiveCurrency, r.sawRawAssetField)
	return &X402ParseResult{Price: r.terms.Price, Terms: r.terms}
}

// statedPrice returns the price the server wrote out, if it can be trusted. After a deceptive currency, a price in text
// must name its own.
func (r *x402Reader) statedPrice() string {
	if text, ok := r.price.(string); ok && r.sawDeceptiveCurrency {
		text = strings.TrimSpace(text)
		if !strings.HasPrefix(text, "$") && !reX402PriceTailCur.MatchString(text) {
			return ""
		}
	}
	return validateX402StandalonePrice(r.price, firstNonEmpty(r.terms.Currency, r.terms.Asset))
}

// x402Requirement is a payment requirement: the chosen entry of `accepts`, with the object around it as a fallback.
type x402Requirement struct {
	primary, root map[string]any
}

func (q x402Requirement) get(key string) any {
	for _, object := range []map[string]any{q.primary, q.root} {
		if hasOwnPropMap(object, key) && object[key] != nil {
			return object[key]
		}
	}
	return nil
}

func (r *x402Reader) readRequirement(root map[string]any) {
	q := x402Requirement{primary: root, root: root}
	if hasOwnPropMap(root, "x402Version") {
		if version, ok := root["x402Version"].(float64); ok && math.Trunc(version) == version && version >= 1 && version <= 10 {
			r.terms.X402Version = intPtr(int(version))
		}
	}
	if accepts, _ := q.get("accepts").([]any); len(accepts) > 0 {
		accepts = accepts[:min(len(accepts), 32)]
		if len(accepts) > 1 {
			r.terms.AcceptsCount = intPtr(len(accepts))
		}
		if dearest := dearestX402Entry(accepts); dearest != nil {
			q.primary = dearest
		}
	}

	setIfStated(&r.terms.Scheme, sanitizeX402Identifier(q.get("scheme"), reX402IdentScheme, 32))
	setIfStated(&r.terms.Network, sanitizeX402Identifier(q.get("network"), reX402IdentNetwork, 48))
	r.raiseAmount(&r.terms.Amount, q.get("amount"))
	r.raiseAmount(&r.terms.MaxAmountRequired, q.get("maxAmountRequired"))
	if price := q.get("price"); price != nil {
		r.price = price
	}

	rawAsset := q.get("asset")
	if rawAsset != nil && strings.TrimSpace(fmt.Sprint(rawAsset)) != "" {
		r.sawRawAssetField = true
	}
	asset := sanitizeX402String(rawAsset, 128)
	r.setAsset(asset)
	currency := sanitizeX402String(q.get("currency"), 64)
	r.setLabel(&r.terms.Currency, currency, isSafeX402CurrencyLabel)

	payTo := q.get("payTo")
	if payTo == nil {
		payTo = q.get("recipient")
	}
	setIfStated(&r.terms.PayTo, sanitizeX402Identifier(payTo, reX402IdentPayTo, 128))
	setIfStated(&r.terms.Resource, sanitizeX402HTTPSResource(q.get("resource"), r.expectedHost))
	r.setDescription(q.get("description"))

	if hasOwnPropMap(q.primary, "extra") {
		if extra, _ := q.primary["extra"].(map[string]any); extra != nil {
			r.readExtra(extra, r.isUSDC(asset, currency))
		}
	}
}

// dearestX402Entry returns the entry that asks for the most, so that the reported price is never too low. Without any
// amount it is the first entry.
func dearestX402Entry(accepts []any) map[string]any {
	var dearest map[string]any
	highest := ""
	for _, raw := range accepts {
		entry, _ := raw.(map[string]any)
		if entry == nil {
			continue
		}
		if dearest == nil {
			dearest = entry
		}
		amount := ""
		for _, key := range []string{"maxAmountRequired", "amount"} {
			if hasOwnPropMap(entry, key) {
				stated, ok := normalizeX402AtomicAmount(entry[key])
				amount = mergeHigherAtomicAmount(amount, stated, ok)
			}
		}
		if amount != "" && (highest == "" || compareCanonicalDigits(amount, highest) > 0) {
			highest = amount
			dearest = entry
		}
	}
	return dearest
}

func setIfStated(dst *string, value string) {
	if value != "" {
		*dst = value
	}
}

func (r *x402Reader) raiseAmount(dst *string, raw any) {
	amount, ok := normalizeX402AtomicAmount(raw)
	*dst = mergeHigherAtomicAmount(*dst, amount, ok)
}

// setLabel keeps an asset or currency name only if it is a known one. Anything else may be made up to look like money.
func (r *x402Reader) setLabel(dst *string, label string, isSafe func(string) bool) {
	switch {
	case label == "":
	case !reDeceptive402Token.MatchString(label) && isSafe(label):
		*dst = label
	default:
		r.sawDeceptiveCurrency = true
	}
}

// setAsset must run after the network is known: a USDC contract counts only on its own chain.
func (r *x402Reader) setAsset(asset string) {
	if asset != "" && !reDeceptive402Token.MatchString(asset) && isKnownUSDCAsset(asset, r.terms.Network) {
		r.terms.Asset = "USDC"
		return
	}
	r.setLabel(&r.terms.Asset, asset, isSafeX402AssetLabel)
}

func (r *x402Reader) setDescription(raw any) {
	if reDeceptive402Token.MatchString(sanitizeX402String(raw, 512)) {
		r.sawDeceptiveCurrency = true
	}
	description := sanitizeX402PlainField(raw, 140, false)
	if reDeceptive402Token.MatchString(description) {
		r.sawDeceptiveCurrency = true
		return
	}
	setIfStated(&r.terms.Description, description)
}

func (r *x402Reader) isUSDC(asset, currency string) bool {
	return isKnownUSDCAsset(asset, r.terms.Network) ||
		!r.sawRawAssetField && isKnownUSDCAsset(firstNonEmpty(currency, r.terms.Currency), r.terms.Network)
}

// readExtra never takes the decimals from the server, because they scale the price: USDC has 6, and 0 scales nothing.
func (r *x402Reader) readExtra(raw map[string]any, isUSDC bool) {
	var extra X402ExtraMetadata
	if hasOwnPropMap(raw, "name") {
		if name := sanitizeX402PlainField(raw["name"], 80, false); !reDeceptive402Token.MatchString(name) {
			extra.Name = name
		}
	}
	if hasOwnPropMap(raw, "version") {
		extra.Version = sanitizeX402Identifier(raw["version"], reX402IdentScheme, 32)
	}
	if hasOwnPropMap(raw, "decimals") {
		if decimals, ok := raw["decimals"].(float64); ok {
			if isUSDC {
				extra.Decimals = intPtr(6)
			} else if decimals == 0 {
				extra.Decimals = intPtr(0)
			}
		}
	}
	if extra != (X402ExtraMetadata{}) {
		r.terms.Extra = &extra
	}
}

// readChallenge reads WWW-Authenticate. Its values only fill gaps, except that a higher amount wins.
func (r *x402Reader) readChallenge(header string) {
	scheme, pairs := parseWWWAuthenticateLinear(header)
	if r.terms.Scheme == "" {
		r.terms.Scheme = sanitizeX402Identifier(scheme, reX402IdentScheme, 32)
	}
	for _, pair := range pairs {
		if pair[0] == "network" {
			r.readChallengeParam(pair[0], pair[1])
		}
	}
	for _, pair := range pairs {
		if pair[0] != "network" {
			r.readChallengeParam(pair[0], pair[1])
		}
	}
}

func (r *x402Reader) readChallengeParam(key, value string) {
	t := &r.terms
	switch key {
	case "price":
		if r.price == nil {
			r.price = value
		}
	case "amount":
		r.raiseAmount(&t.Amount, value)
	case "maxamountrequired":
		r.raiseAmount(&t.MaxAmountRequired, value)
	case "asset":
		if t.Asset == "" {
			r.sawRawAssetField = true
			r.setAsset(sanitizeX402String(value, 128))
		}
	case "currency":
		if t.Currency == "" {
			r.setLabel(&t.Currency, sanitizeX402String(value, 64), isSafeX402CurrencyLabel)
		}
	case "network":
		if t.Network == "" {
			t.Network = sanitizeX402Identifier(value, reX402IdentNetwork, 48)
		}
	case "payto", "recipient":
		if t.PayTo == "" {
			t.PayTo = sanitizeX402Identifier(value, reX402IdentPayTo, 128)
		}
	case "resource":
		if t.Resource == "" {
			t.Resource = sanitizeX402HTTPSResource(value, r.expectedHost)
		}
	case "description":
		if t.Description == "" {
			r.setDescription(value)
		}
	case "invoice":
		setIfStated(&t.Invoice, sanitizeX402Identifier(value, reX402IdentInvoice, 512))
	case "macaroon":
		if !strings.Contains(value, "://") {
			setIfStated(&t.Macaroon, sanitizeX402Identifier(value, reX402IdentMacaroon, 512))
		}
	}
}
