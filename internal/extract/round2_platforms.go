package extract

import (
	"strings"
)

// Round 2 (#201-#262) US public-sector platform, Schema.org type, job-board and commerce adapters.
//
// Every formatter here is a pure data transform (URL + raw body -> Markdown + records). None of them
// receives secrets or a network handle; twins are resolved and fetched by the shared declarative engine.

const (
	round2MaxJSONBytes = maxSiteJSONBytes
	round2MaxColumns   = 8
)

// round2BOM is the UTF-8 byte order mark (U+FEFF) some portals prepend to JSON and HTML bodies.
var round2BOM = string(rune(0xFEFF))

// IsRound2JSONMode reports whether mode is handled by the round-2 JSON formatters.
func IsRound2JSONMode(mode string) bool {
	switch mode {
	case "dkan_metastore_json",
		"dkan_datastore_json",
		"opendatasoft_dataset_json",
		// Migrated to the opendatasoft dslV2 records spec (DSL v2 batch 18); still dispatches by name.
		"opendatasoft_records_json",
		"shopify_storefront_graphql_json",
		// Migrated to the laserfiche-weblink dslV2 DocView spec (DSL v2 batch 18); still dispatches by name.
		"laserfiche_doc_json",
		"laserfiche_folder_json":
		return true
	default:
		return false
	}
}

// FormatRound2JSONDoc formats a round-2 JSON twin payload into a DeclarativeFormattedDoc.
func FormatRound2JSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsRound2JSONMode(mode) || len(raw) == 0 || len(raw) > round2MaxJSONBytes {
		return nil, false
	}
	payload := []byte(strings.TrimSpace(strings.TrimPrefix(string(raw), round2BOM)))
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	if mode == "laserfiche_doc_json" {
		// Migrated to the laserfiche-weblink adapter's dslV2 DocView spec (DSL v2 batch 18); the route's `vdir` and
		// `repo` params feed its links. The mode name stays for packs and manifests that still say
		// `uses: legacy/laserfiche_doc_json`.
		return formatAdapterDSLV2CompanionJSONParams("laserfiche-weblink", payload, origURL, params)
	}
	if mode == "opendatasoft_records_json" {
		// Migrated to the opendatasoft adapter's dslV2 records spec (DSL v2 batch 18; routes[0] inline dslV2); the
		// route's `datasetId` param feeds the title. The mode name stays for `uses: legacy/opendatasoft_records_json`.
		return formatAdapterDSLV2CompanionJSONParams("opendatasoft", payload, origURL, params)
	}
	if mode == "opendatasoft_dataset_json" {
		// DSL v2 batch 32: routes[1..3] inherit the opendatasoft top-level dslV2 dataset/catalog spec (P35).
		return formatAdapterDSLV2PickRouteJSON("opendatasoft", dslV2RouteHasPathEquals("/api/explore/v2.1/catalog/datasets"), payload, origURL, params)
	}
	if mode == "shopify_storefront_graphql_json" {
		// DSL v2 batch 35: commerce-social/shopify-storefront-graphql is 100% pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSONParams("shopify-storefront-graphql", payload, origURL, params)
	}
	switch mode {
	case "dkan_metastore_json":
		// DSL v2 batch 36: routes[0] and routes[2] inherit public-records/dkan's top-level metastore dslV2 spec (P35).
		return formatAdapterDSLV2CompanionJSONParams("dkan", payload, origURL, params)
	case "dkan_datastore_json":
		// DSL v2 batch 36: routes[1] holds public-records/dkan's /api/1/datastore/query/ dslV2 spec.
		return formatAdapterDSLV2PickRouteJSON("dkan", func(r *DeclarativeRouteSpec) bool {
			return len(r.Match.PathSegments) >= 4 && r.Match.PathSegments[2].Literal == "datastore"
		}, payload, origURL, params)
	case "laserfiche_folder_json":
		// DSL v2 batch 36: routes[1] holds public-records/laserfiche-weblink's GetFolderListing2 dslV2 spec.
		return formatAdapterDSLV2PickRouteJSON("laserfiche-weblink", func(r *DeclarativeRouteSpec) bool {
			return strings.Contains(r.Twin.FetchURL, "GetFolderListing2")
		}, payload, origURL, params)
	}
	return nil, false
}

// ── Shared helpers ──────────────────────────────────────────────────────────────────────────────

func round2IsGenericError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if _, ok := obj["errors"]; ok {
		return true
	}
	if code, ok := obj["error_code"]; ok && code != nil {
		return true
	}
	if msg, ok := obj["message"].(string); ok && len(obj) <= 3 && msg != "" {
		return true
	}
	return false
}
