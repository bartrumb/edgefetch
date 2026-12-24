package catalog

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// Call is what a `POST /v1/catalog` body or a `catalog` tool call asks for: a new run, or a look at an earlier one.
type Call struct {
	// CatalogID names an earlier run. When it is empty, Start describes a new one.
	CatalogID string
	// WantsRecords is true when an earlier run's products are asked for, and not only its summary.
	WantsRecords bool
	Filter       CatalogRecordFilter
	Start        CatalogInitRequest
}

// ReadCall reads a call. Values of the wrong type count as absent.
func ReadCall(in map[string]any) Call {
	id := strings.TrimSpace(text(in["catalogId"]))
	if id == "" {
		id = strings.TrimSpace(text(in["catalogJobId"]))
	}
	start := CatalogInitRequest{
		URL: strings.TrimSpace(text(in["url"])), Platform: text(in["platform"]), Collection: text(in["collection"]),
		Country: text(in["country"]), Fields: text(in["fields"]), MaxPages: wholeNumber(in["maxPages"]), PauseMs: wholeNumber(in["pauseMs"]),
	}
	if scope, ok := in["scope"].(map[string]any); ok {
		start.ScopeCollection = text(scope["collection"])
	}
	if id == "" || start.URL != "" {
		return Call{Start: start}
	}
	call := Call{CatalogID: id, Filter: CatalogRecordFilter{
		Cursor: text(in["cursor"]), Vendors: texts(in["vendor"]), ProductTypes: texts(in["productType"]), Tags: texts(in["tag"]),
		AvailableOnly: isTrueFlag(in["availableOnly"]) || isTrueFlag(in["inStockOnly"]),
		MinPrice:      number(in["minPrice"]), MaxPrice: number(in["maxPrice"]),
		Query: text(in["query"]), QueryFields: texts(in["queryFields"]),
	}}
	if n := wholeNumber(in["offset"]); n != nil {
		call.Filter.Offset = max(*n, 0)
	}
	if n := wholeNumber(in["limit"]); n != nil {
		call.Filter.Limit = max(*n, 1)
	}
	if fields := text(in["fields"]); fields == "lean" || fields == "full" {
		call.Filter.Fields, call.WantsRecords = fields, true
	}
	for _, name := range []string{
		"offset", "cursor", "limit", "vendor", "productType", "tag", "availableOnly", "inStockOnly", "minPrice", "maxPrice", "query", "queryFields",
	} {
		call.WantsRecords = call.WantsRecords || in[name] != nil
	}
	return call
}

func isTrueFlag(v any) bool {
	return v == true || v == "true" || v == "1"
}

func text(v any) string {
	s, _ := v.(string)
	return s
}

func texts(v any) []string {
	if s, ok := v.(string); ok {
		return []string{s}
	}
	if list, ok := v.([]string); ok {
		return list
	}
	var out []string
	list, _ := v.([]any)
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func number(v any) *float64 {
	var f float64
	var err error
	switch x := v.(type) {
	case float64:
		f = x
	case int:
		f = float64(x)
	case json.Number:
		f, err = x.Float64()
	case string:
		f, err = strconv.ParseFloat(strings.TrimSpace(x), 64)
	default:
		return nil
	}
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return &f
}

func wholeNumber(v any) *int {
	f := number(v)
	if f == nil {
		return nil
	}
	n := int(max(-1<<30, min(1<<30, math.Floor(*f))))
	return &n
}
