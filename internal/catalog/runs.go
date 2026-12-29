package catalog

import (
	"fmt"
	"maps"
	"slices"

	"github.com/bartrumb/edgefetch/v2/internal/storagekeys"
)

// What both hubs do with the runs they keep. Where a run is kept is each hub's own matter.

const (
	maxHeldBytes        = 32 << 20
	maxHeldBytesPerUser = 8 << 20 // the owner may use all of it
	maxHeldRuns         = 256
	maxHeldRunsPerUser  = 32

	maxActiveRuns       = 8
	maxActiveForMembers = 6
	maxActivePerCaller  = 2

	// MaxActiveMs is how long an active catalog slot counts before it is assumed cut off.
	MaxActiveMs = 5 * 60_000
)

// ActiveRun is a shop that is being read now.
type ActiveRun struct {
	Bucket  string `json:"bucket"` // whose run it is
	IsOwner bool   `json:"isOwner"`
	Since   int64  `json:"since,omitempty"`
}

// HasRoom reports whether next may start beside the active runs. Two of the places are only for the owner.
func HasRoom(active []ActiveRun, next ActiveRun) bool {
	return HasRoomAt(active, next, 0)
}

// HasRoomAt filters out stale active runs older than MaxActiveMs (when now > 0) before checking room.
func HasRoomAt(active []ActiveRun, next ActiveRun, now int64) bool {
	live, ofMembers, ofCaller := 0, 0, 0
	for _, run := range active {
		if now > 0 && run.Since > 0 && now-run.Since >= MaxActiveMs {
			continue
		}
		live++
		if !run.IsOwner {
			ofMembers++
		}
		if run.Bucket == next.Bucket {
			ofCaller++
		}
	}
	return live < maxActiveRuns && ofCaller < maxActivePerCaller && (next.IsOwner || ofMembers < maxActiveForMembers)
}

// HeldRun is a run kept in memory.
type HeldRun struct {
	UserID string `json:"userId"`
	Size   int    `json:"size"`
}

// RunsToForget returns the places of the runs to drop from memory, given oldest first. The last one was just stored and
// stays. A run is forgotten as a whole: one without its products would look like an empty shop.
func RunsToForget(held []HeldRun) []int {
	forget := []int{}
	if len(held) == 0 {
		return forget
	}
	type total struct{ runs, size int }
	var all total
	byUser := map[string]*total{}
	for _, run := range held {
		if byUser[run.UserID] == nil {
			byUser[run.UserID] = &total{}
		}
		for _, t := range []*total{&all, byUser[run.UserID]} {
			t.runs++
			t.size += run.Size
		}
	}
	gone := make([]bool, len(held))
	// forgetOldest drops a user's oldest run, or anyone's when userID is empty.
	forgetOldest := func(userID string) bool {
		for i, run := range held[:len(held)-1] {
			if gone[i] || (userID != "" && run.UserID != userID) {
				continue
			}
			gone[i], forget = true, append(forget, i)
			for _, t := range []*total{&all, byUser[run.UserID]} {
				t.runs--
				t.size -= run.Size
			}
			return true
		}
		return false
	}

	user, maxSize := held[len(held)-1].UserID, maxHeldBytesPerUser
	if user == "owner" {
		maxSize = maxHeldBytes
	}
	for mine := byUser[user]; (mine.runs > maxHeldRunsPerUser || mine.size > maxSize) && forgetOldest(user); {
	}
	for all.runs > maxHeldRuns || all.size > maxHeldBytes {
		heaviest, most := "", -1
		for i, run := range held {
			if t := byUser[run.UserID]; !gone[i] && t.size > most {
				heaviest, most = run.UserID, t.size
			}
		}
		if !forgetOldest(heaviest) && !forgetOldest("") {
			break
		}
	}
	return forget
}

// NewRun is the summary of a run that starts now.
func NewRun(plan *CatalogPullPlan, catalogID string, private bool, now string) CatalogStatusSummary {
	sum := CatalogStatusSummary{
		OK: true, CatalogID: catalogID, Status: StatusRunning, Platform: plan.InitialPlatform, Origin: plan.Origin,
		Collection: plan.Collection, Country: plan.Country, PauseMs: plan.EffectivePauseMs, CreatedAt: now, UpdatedAt: now,
	}
	if plan.Fields == "lean" {
		sum.Fields = plan.Fields
	}
	if private {
		sum.Visibility = "private"
	}
	return sum
}

// IsBaselineFor reports whether a later run of the same user is compared with this one. Private and public runs are
// never compared with each other, and a run that shrank suspiciously is no baseline.
func (s CatalogStatusSummary) IsBaselineFor(later CatalogStatusSummary) bool {
	return s.CatalogID != later.CatalogID && s.Visibility == later.Visibility && s.Origin == later.Origin &&
		s.Collection == later.Collection && s.Status == StatusComplete && s.Warning != "shrink"
}

// SyncHTTPStatus returns the HTTP status code for a synchronous catalog pull result.
// Any run that succeeded or read at least one page returns 200; a 0-page failure returns 503 for
// transient availability errors and 502 for upstream/origin rejections.
func SyncHTTPStatus(ok bool, pagesRead int, reason string) int {
	if ok || pagesRead > 0 {
		return 200
	}
	if slices.Contains([]string{"no_agents", "no_agent_connected", "time_budget_exceeded", "sleep_budget_exceeded", "rate_limited", "robots_unreachable"}, reason) {
		return 503
	}
	return 502
}

// IsPrivateRun reports whether a catalog run belongs to a member or was requested private.
func IsPrivateRun(userID, visibility string) bool {
	return userID != "owner" || visibility == "private"
}

// CatalogRefusal is a structured HTTP error response returned by catalog endpoints.
type CatalogRefusal struct {
	Status int            `json:"status"`
	Body   map[string]any `json:"body"`
}

// Refusal returns the canonical error status and body for a catalog failure kind.
func Refusal(kind, catalogID string) CatalogRefusal {
	makeRefusal := func(status int, code, msg string) CatalogRefusal {
		return CatalogRefusal{Status: status, Body: map[string]any{"ok": false, "error": code, "message": msg}}
	}
	switch kind {
	case "missing_catalog_id":
		return makeRefusal(400, "missing_catalog_id", "Provide `catalogId`.")
	case "storage_unavailable":
		return makeRefusal(503, "storage_unavailable", "The stored catalog runs cannot be read at the moment. Try again later.")
	case "catalog_not_found":
		return makeRefusal(404, "catalog_not_found", fmt.Sprintf(`No catalog run found with id "%s".`, catalogID))
	case "catalog_records_unavailable":
		return makeRefusal(503, "catalog_records_unavailable", "The products of this run cannot be read. Try again later, or run the catalog again.")
	case "catalog_busy":
		return makeRefusal(429, "catalog_busy", "Too many concurrent catalog pulls are active. Wait for an active run to finish or poll its catalogId.")
	default:
		return makeRefusal(400, kind, kind)
	}
}

// FinishRunInput holds the metadata needed to finalize a catalog run summary and storage keys.
type FinishRunInput struct {
	UserID         string         `json:"userId"`
	RunSummary     map[string]any `json:"runSummary"`
	AnswerStatus   int            `json:"answerStatus"`
	HasCatalog     bool           `json:"hasCatalog"`
	AnswerBody     map[string]any `json:"answerBody"`
	BeforeProducts *int           `json:"beforeProducts"`
	Now            string         `json:"now"`
}

// FinishRunOutput holds the updated summary, shrink-guard metadata, diff eligibility, and R2 keys.
type FinishRunOutput struct {
	Failed      bool           `json:"failed"`
	ShouldDiff  bool           `json:"shouldDiff"`
	Summary     map[string]any `json:"summary"`
	ProductsKey string         `json:"productsKey,omitempty"`
	HashesKey   string         `json:"hashesKey,omitempty"`
}

// FinishRun normalizes non-200 node failures, overlays authoritative hub fields, runs the shrink guard, and computes R2 keys.
func FinishRun(in FinishRunInput) (FinishRunOutput, error) {
	if in.AnswerStatus != 200 || !in.HasCatalog {
		reason := fmt.Sprintf("http_%d", in.AnswerStatus)
		if r, _ := in.AnswerBody["reason"].(string); r != "" {
			reason = r
		} else if e, _ := in.AnswerBody["error"].(string); e != "" {
			reason = e
		}
		status := "partial"
		if in.AnswerBody["status"] == "challenged" {
			status = "challenged"
		}
		summary := maps.Clone(in.RunSummary)
		if summary == nil {
			summary = map[string]any{}
		}
		summary["ok"] = false
		summary["status"] = status
		summary["reason"] = reason
		summary["updatedAt"] = in.Now
		return FinishRunOutput{Failed: true, Summary: summary}, nil
	}

	summary := maps.Clone(in.AnswerBody)
	if summary == nil {
		summary = map[string]any{}
	}
	catalogID, _ := in.RunSummary["catalogId"].(string)
	createdAt, _ := in.RunSummary["createdAt"].(string)
	origin, _ := in.RunSummary["origin"].(string)
	collection, _ := in.RunSummary["collection"].(string)
	visibility, _ := in.RunSummary["visibility"].(string)
	fields, _ := in.RunSummary["fields"].(string)

	summary["catalogId"] = catalogID
	summary["createdAt"] = createdAt
	summary["origin"] = origin
	if collection != "" {
		summary["collection"] = collection
	}
	if visibility != "" {
		summary["visibility"] = visibility
	}
	if fields != "" && summary["fields"] == nil {
		summary["fields"] = fields
	}
	stRunStr, _ := summary["status"].(string)
	isCompleteRun := stRunStr == string(StatusComplete) || summary["status"] == StatusComplete
	if in.BeforeProducts != nil && isCompleteRun {
		nowProducts := 0
		if n, ok := summary["products"].(float64); ok {
			nowProducts = int(n)
		} else if n, ok := summary["products"].(int); ok {
			nowProducts = n
		}
		if warning, prev, shrunk := EvaluateShrinkGuard(*in.BeforeProducts, nowProducts); shrunk {
			summary["warning"] = warning
			summary["previousProducts"] = prev
		}
	}
	summary["diff"] = nil
	if summary["emptyReason"] == nil {
		nowProducts := 0
		if n, ok := summary["products"].(float64); ok {
			nowProducts = int(n)
		} else if n, ok := summary["products"].(int); ok {
			nowProducts = n
		}
		stStr, _ := summary["status"].(string)
		platStr, _ := summary["platform"].(string)
		reasonStr, _ := summary["reason"].(string)
		if (stStr == string(StatusComplete) || summary["status"] == StatusComplete) && nowProducts == 0 {
			summary["emptyReason"] = "endpoint_returned_empty_array"
			summary["note"] = "The storefront catalog endpoint returned HTTP 200 with an empty product array (0 products)."
		} else if platStr == "unknown" || reasonStr == "unsupported_storefront" {
			summary["emptyReason"] = "unsupported_storefront"
			summary["note"] = "Neither Shopify (/products.json) nor WooCommerce Store API (/wp-json/wc/store/v1/products) was detected on this origin."
		}
	}

	isShared := visibility == "" && (in.UserID == "owner" || in.UserID == "anonymous")
	obj := storagekeys.Object{Kind: "catalog", JobID: catalogID}
	if !isShared {
		u := in.UserID
		obj.UserID = &u
	}
	productsKey, err := storagekeys.Key(obj)
	if err != nil {
		return FinishRunOutput{}, err
	}
	return FinishRunOutput{
		Failed:      false,
		ShouldDiff:  summary["status"] == string(StatusComplete) || summary["status"] == StatusComplete,
		Summary:     summary,
		ProductsKey: productsKey,
		HashesKey:   storagekeys.HashesKey(productsKey),
	}, nil
}
