// Package inlinebody decides which stored bodies go back into a fetch reply, and which inline bodies should be stored
// as artifacts. The rest stay stored, and the caller pages them.
package inlinebody

// MaxContentBytes is the maximum uncompressed body size stored as an ordinary artifact (16 MiB).
const MaxContentBytes = 16 << 20

// Result is one entry of a reply.
type Result struct {
	// Bytes is the size of the body that is already there.
	Bytes int `json:"bytes"`
	// Missing is set when the body is stored and not in the reply. Alternatively, callers may pass HasArtifactBlob,
	// HasBodyString, and HasBodyBase64 so Go computes missingness directly.
	Missing         bool `json:"missing"`
	HasArtifactBlob bool `json:"hasArtifactBlob,omitempty"`
	HasBodyString   bool `json:"hasBodyString,omitempty"`
	HasBodyBase64   bool `json:"hasBodyBase64,omitempty"`
	ContentBytes    int  `json:"contentBytes"`
	// Whole is set for a binary body, and for one the caller wants in one piece however large it is.
	Whole bool `json:"whole"`
	// Extracted is set when the node sent the text of the page, so the body is not needed.
	Extracted bool `json:"extracted"`
}

func (r Result) isMissing() bool {
	if r.Missing {
		return true
	}
	return r.HasArtifactBlob && !r.HasBodyString && !r.HasBodyBase64
}

// PlanHydrate returns the indices to load from R2, all indices currently missing an inline body (which should be marked
// bodyOmitted: true unless loaded), and the remaining byte budget.
func PlanHydrate(results []Result, budget, perItem int) (load []int, omitted []int, left int) {
	load, omitted, left = []int{}, []int{}, max(0, budget)
	for _, r := range results {
		if r.Bytes > 0 {
			left -= r.Bytes
		}
	}
	if left < 0 {
		left = 0
	}
	for i, r := range results {
		missing := r.isMissing()
		if missing {
			omitted = append(omitted, i)
		}
		limit := left
		if !r.Whole && perItem > 0 {
			limit = min(limit, perItem)
		}
		if missing && (r.Whole || !r.Extracted) && r.ContentBytes >= 0 && r.ContentBytes <= limit {
			load = append(load, i)
		}
	}
	return load, omitted, left
}

// StoreCandidate holds lightweight metadata (never raw body bytes) for deciding whether storeReplyBodies should write a
// result body to R2.
type StoreCandidate struct {
	Outcome        string `json:"outcome"`
	HasBodyString  bool   `json:"hasBodyString"`
	BodyNonEmpty   bool   `json:"bodyNonEmpty"`
	HasArtifact    bool   `json:"hasArtifact"`
	HasArtifactSet bool   `json:"hasArtifactSet"`
	Truncated      bool   `json:"truncated"`
}

// StorePlan tells storeReplyBodies which result indices to upload, the content-byte cap, the shared artifact metadata,
// and whether inline bodies must be stripped after storing.
type StorePlan struct {
	Store           []int          `json:"store"`
	MaxContentBytes int            `json:"maxContentBytes"`
	StripBody       bool           `json:"stripBody"`
	ArtifactMeta    map[string]any `json:"artifactMeta"`
}

// PlanStore decides which reply results are eligible for artifact storage and how their metadata/body should be updated.
func PlanStore(candidates []StoreCandidate, retention string, hasTenant, keepBodies bool) StorePlan {
	store := []int{}
	for i, c := range candidates {
		if c.Outcome != "ok" || !c.HasBodyString {
			continue
		}
		if hasTenant {
			if c.HasArtifactSet {
				continue
			}
		} else if !c.BodyNonEmpty || c.HasArtifact || c.Truncated {
			continue
		}
		store = append(store, i)
	}
	meta := map[string]any{
		"encoding":  "gzip",
		"retention": retention,
	}
	if hasTenant {
		meta["visibility"] = "private"
	}
	return StorePlan{
		Store:           store,
		MaxContentBytes: MaxContentBytes,
		StripBody:       hasTenant && !keepBodies,
		ArtifactMeta:    meta,
	}
}
