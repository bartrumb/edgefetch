// Package catalog normalizes product listings from online stores (Shopify, WooCommerce, feeds,
// and HTML storefronts), tracks snapshots over time, and computes diffs between runs.
//
// It cleans and filters product records, plans polite storefront pagination, hashes snapshots to
// detect real changes, and guards against partial fetches overwriting a healthy catalog when a
// crawl suddenly drops most items. All state is isolated per tenant.
//
// The package imports neither `net/http` nor `crypto/*`, so native builds and
// `cmd/edgefetch-wasm` run the same normalization and diff rules.
package catalog
