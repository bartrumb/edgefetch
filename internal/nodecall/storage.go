package nodecall

import (
	"bytes"
	"encoding/json"
	"math"
	"slices"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
)

// Retentions: how long the hub keeps the bodies that a call fetches.
const (
	Stored    = "stored"
	Transient = "transient"
	KeepNone  = "off"
)

const maxStoredBody = 16 << 20

// StorageAsk is who calls, and what the hub and its route know about keeping the pages.
type StorageAsk struct {
	UserID string `json:"userId"`
	// RawUserID, when set with empty UserID, is sanitized via tenant.User and determines IsMember.
	RawUserID string `json:"rawUserId,omitempty"`
	// IsMember means that nothing may reach the storage that everybody reads.
	IsMember bool `json:"isMember"`
	// Retention and CollectionKey are set by a route. They win over what the call says.
	Retention     string `json:"retention"`
	CollectionKey string `json:"collectionKey"`
	// KeepsBodies is set for calls whose caller pages through the bodies later.
	KeepsBodies bool   `json:"keepsBodies"`
	HasStore    bool   `json:"hasStore"`
	HasIndex    bool   `json:"hasIndex"`
	HasIngest   bool   `json:"hasIngest,omitempty"`
	CrawlID     string `json:"crawlId,omitempty"`
	Source      string `json:"source,omitempty"`
}

// Storage says what happens to the bodies of a call.
type Storage struct {
	// Body is the call to send instead, or "" if it stays as it is.
	Body               string `json:"body,omitempty"`
	IncludeBody        bool   `json:"includeBody"`
	MaxInlineBodyBytes int    `json:"maxInlineBodyBytes,omitempty"`
	// RawRequests are the IDs of requests whose body must stay base64.
	RawRequests   []string `json:"rawRequests"`
	CollectionKey string   `json:"collectionKey,omitempty"`
	// Asked is the retention that was asked for, or "". Kept is the one that applies, or "" if nothing is kept.
	Asked           string        `json:"asked,omitempty"`
	Kept            string        `json:"kept,omitempty"`
	Policy          *UploadPolicy `json:"policy,omitempty"`
	TenantUserID    string        `json:"tenantUserId,omitempty"`
	IsPrivateTenant bool          `json:"isPrivateTenant"`
	DeferPersist    bool          `json:"deferPersist"`
	TraceSource     string        `json:"traceSource,omitempty"`
}

// UploadPolicy says what a node may upload for a call.
type UploadPolicy struct {
	// Mode is "r2" for any body, or "sets" for artifact sets only.
	Mode            string    `json:"mode"`
	Retention       string    `json:"retention"`
	MaxContentBytes int       `json:"maxContentBytes"`
	Sets            *SetLimit `json:"sets,omitempty"`
	// SetUserID is whose private storage the sets go to. Nodes never get to see it.
	SetUserID string `json:"setUserId,omitempty"`
	// Photo is set when the bodies are pictures for search results: the hub checks that each is an image and keeps it
	// under the hash of its bytes. Nodes never get to see it.
	Photo *PhotoTarget `json:"photo,omitempty"`
}

// PhotoTarget says whose pictures a call fetches.
type PhotoTarget struct {
	// UserID is whose private storage they go to, or "" for the storage that everybody reads.
	UserID string `json:"userId,omitempty"`
}

// SetLimit is the most text in one set.
type SetLimit struct {
	MaxBytes int `json:"maxBytes"`
}

// PlanStorage decides what is kept of the pages that a call fetches. A body that is not JSON is kept nowhere; Read
// refuses it.
func PlanStorage(body string, ask StorageAsk) (Storage, *Refusal) {
	if ask.UserID == "" {
		ask.UserID = tenant.User(ask.RawUserID)
		if !ask.IsMember {
			ask.IsMember = ask.UserID != tenant.Owner && ask.UserID != "anonymous"
		}
	}
	traceSource := cutStorageRunes(ask.Source, 64)
	plan := Storage{
		RawRequests:     []string{},
		CollectionKey:   ask.CollectionKey,
		TenantUserID:    ask.UserID,
		IsPrivateTenant: ask.IsMember,
		TraceSource:     traceSource,
	}
	var call map[string]any
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber()
	if dec.Decode(&call) != nil {
		plan.DeferPersist = (ask.HasIngest && ask.CrawlID == "" && plan.CollectionKey == "") || ask.Retention == KeepNone
		return plan, nil
	}
	options, _ := call["options"].(map[string]any)
	plan.IncludeBody = options["includeBody"] == true
	if n, ok := options["maxInlineBodyBytes"].(json.Number); ok {
		if most, _ := n.Float64(); most >= 1 {
			plan.MaxInlineBodyBytes = int(min(most, math.MaxInt32))
		}
	}
	if plan.CollectionKey == "" {
		if name, _ := options["collectionId"].(string); strings.TrimSpace(name) != "" {
			collection, refusal := tenant.ResolveCollection(name, ask.UserID, ask.IsMember)
			if refusal != nil {
				return plan, &Refusal{Status: refusal.Status, Code: refusal.Code, Message: refusal.Message}
			}
			plan.CollectionKey = collection.Key
		}
	}

	requests, _ := call["requests"].([]any)
	var mayStoreSets, wantsPrivateSet, isChanged bool
	for _, item := range requests {
		request, _ := item.(map[string]any)
		if request == nil {
			continue
		}
		// A private scrape keeps nothing and still asks for a large file, for its caller only.
		wantsPrivateSet = wantsPrivateSet || !ask.KeepsBodies && ask.Retention == KeepNone && request["storeLarge"] == true
		// A body over the limit becomes an artifact set instead of an error, and so does the raw source of a page that a
		// node turned into a document.
		isSource := request["siteDoc"] != nil && request["siteDoc"] != false
		if ask.HasStore && request["storeLarge"] != true && (ask.KeepsBodies && plan.IncludeBody || isSource) {
			request["storeLarge"], isChanged = true, true
		}
		mayStoreSets = mayStoreSets || request["storeLarge"] == true
		if id, _ := request["id"].(string); id != "" && wantsRawBody(request) {
			plan.RawRequests = append(plan.RawRequests, id)
		}
	}
	if isChanged {
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		if enc.Encode(call) == nil {
			plan.Body = strings.TrimSpace(out.String())
		}
	}

	plan.Asked = ask.Retention
	if asked, _ := options["artifactRetention"].(string); plan.Asked == "" && slices.Contains([]string{Stored, Transient, KeepNone}, asked) {
		plan.Asked = asked
	}
	if plan.Asked == "" && plan.CollectionKey != "" && ask.HasStore && ask.HasIndex {
		plan.Asked = Stored
	}
	switch {
	case plan.Asked == KeepNone:
	case plan.Asked != "":
		plan.Kept = plan.Asked
	case ask.HasStore && plan.IncludeBody:
		plan.Kept = Transient
	}
	plan.Policy = uploadPolicy(plan, ask, mayStoreSets, wantsPrivateSet)
	plan.DeferPersist = (ask.HasIngest && ask.CrawlID == "" && plan.CollectionKey == "") || plan.Asked == KeepNone
	return plan, nil
}

func wantsRawBody(request map[string]any) bool {
	formats, _ := request["formats"].([]any)
	return request["kind"] == "binary" || slices.Contains(formats, any("rawBase64")) || slices.Contains(formats, any("base64"))
}

func uploadPolicy(plan Storage, ask StorageAsk, mayStoreSets, wantsPrivateSet bool) *UploadPolicy {
	policy := &UploadPolicy{Mode: "r2", Retention: plan.Kept, MaxContentBytes: maxStoredBody}
	if mayStoreSets {
		policy.Sets = &SetLimit{artifactset.MaxBytes}
	}
	switch {
	case !ask.HasStore:
		return nil
	case wantsPrivateSet && plan.IncludeBody:
		policy.Mode, policy.Retention, policy.SetUserID = "sets", Transient, ask.UserID
	case plan.Kept == "" || !plan.IncludeBody && plan.Asked != Stored:
		return nil
	case ask.IsMember && !mayStoreSets:
		return nil
	case ask.IsMember:
		policy.Mode, policy.SetUserID = "sets", ask.UserID
	}
	return policy
}

func cutStorageRunes(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	n := 0
	for i := range s {
		if n == maxLen {
			return s[:i]
		}
		n++
	}
	return s
}
