package hub

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubstore"
)

// Limits on the artifact set parts one job may upload, equal to the Worker hub's job quotas.
const (
	maxJobSetParts        = 400
	maxJobSetStoredBytes  = 128 << 20
	maxJobSetContentBytes = 512 << 20
)

type setOwnerCtxKey struct{}

// withSetOwner lets the fetches made with ctx keep bodies over the byte cap as artifact sets of ownerID. Without it a
// request's StoreLarge has no effect, so private and internal fetches never store one.
func withSetOwner(ctx context.Context, ownerID string) context.Context {
	return context.WithValue(ctx, setOwnerCtxKey{}, firstNonEmpty(strings.TrimSpace(ownerID), "owner"))
}

// setOwnerFor returns whose sets a call may store, or "" when it may not store any.
func (s *Server) setOwnerFor(ctx context.Context, call crawl.FetchCall) string {
	owner, _ := ctx.Value(setOwnerCtxKey{}).(string)
	if owner == "" || s.store == nil || !s.store.SetsEnabled() || !call.Options.IncludeBody {
		return ""
	}
	for _, r := range call.Requests {
		if r.StoreLarge {
			return owner
		}
	}
	return ""
}

// localSetStore is the crawl.SetStore of the hub's own crawler.
type localSetStore struct {
	store   *hubstore.Store
	ownerID string
}

func (l localSetStore) StoreSet(ctx context.Context, _, contentType string, body io.Reader) (*artifactset.Summary, string, error) {
	return l.store.StoreSet(ctx, l.ownerID, contentType, body)
}

// jobSets is what a job has uploaded of its artifact sets. Guarded by Server.mu.
type jobSets struct {
	ownerID                      string
	parts, storedSum, contentSum int
	blocks                       map[string]artifactset.Block   // by blob hash; Chars and Lines are unknown
	stored                       map[string]artifactset.Summary // accepted indexes by set ID
}

// handleSetPartPut takes one block or the index of an artifact set from the node that runs the job. Unlike ordinary
// artifacts, parts may arrive in parallel.
func (s *Server) handleSetPartPut(w http.ResponseWriter, r *http.Request, siteID, kind string) int {
	fail := func(status int, code string) int {
		writeJSON(w, status, map[string]string{"error": code})
		return status
	}
	ref := artifactset.Block{
		Blob:    strings.ToLower(strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/agent/artifacts/"))),
		Content: strings.ToLower(strings.TrimSpace(r.Header.Get("X-Content-Sha256"))),
	}
	ref.Bytes, _ = strconv.Atoi(strings.TrimSpace(r.Header.Get("X-Content-Bytes")))
	jobID, jobNonce := strings.TrimSpace(r.Header.Get("X-Job-Id")), strings.TrimSpace(r.Header.Get("X-Job-Nonce"))
	maxContent := artifactset.MaxBlockBytes
	if kind == "set-index" {
		maxContent = artifactset.MaxIndexBytes
	}
	if (kind != "set-block" && kind != "set-index") || !artifactset.IsSHA256(ref.Blob) || !artifactset.IsSHA256(ref.Content) ||
		!reJobID.MatchString(jobID) || !reJobID.MatchString(jobNonce) {
		return fail(http.StatusBadRequest, "bad_artifact_headers")
	}
	maxStored := int64(maxContent + 64<<10)
	if ref.Bytes <= 0 || ref.Bytes > maxContent || r.ContentLength <= 0 || r.ContentLength > maxStored {
		return fail(http.StatusRequestEntityTooLarge, "artifact_too_large")
	}

	s.mu.Lock()
	pj, ok := s.pending[jobID]
	if !ok || pj.siteID != siteID || !constantTimeEquals(jobNonce, pj.jobNonce) || pj.replyClaimed || pj.sets == nil {
		s.mu.Unlock()
		return fail(http.StatusNotFound, "artifact_upload_rejected")
	}
	sets := pj.sets
	if sets.parts >= maxJobSetParts || sets.storedSum+int(r.ContentLength) > maxJobSetStoredBytes || sets.contentSum+ref.Bytes > maxJobSetContentBytes {
		s.mu.Unlock()
		return fail(http.StatusTooManyRequests, "artifact_quota_exceeded")
	}
	sets.parts++
	sets.storedSum += int(r.ContentLength)
	sets.contentSum += ref.Bytes
	s.mu.Unlock()

	gz, err := io.ReadAll(io.LimitReader(r.Body, maxStored+1))
	if err != nil || int64(len(gz)) != r.ContentLength {
		return fail(http.StatusBadRequest, "artifact_body_mismatch")
	}
	if kind == "set-block" {
		if err := s.store.PutSetBlock(sets.ownerID, ref, gz); err != nil {
			return fail(http.StatusUnprocessableEntity, "artifact_set_block_rejected")
		}
		s.mu.Lock()
		sets.blocks[ref.Blob] = ref
		s.mu.Unlock()
	} else {
		x, err := hubstore.CheckSetIndex(ref.Blob, gz)
		if err != nil {
			return fail(http.StatusUnprocessableEntity, "invalid_artifact_set")
		}
		// Only blocks this job uploaded, with the content it proved, may be listed.
		s.mu.Lock()
		known := true
		for _, b := range x.Blocks {
			got, ok := sets.blocks[b.Blob]
			known = known && ok && got.Content == b.Content && got.Bytes == b.Bytes
		}
		s.mu.Unlock()
		if !known {
			return fail(http.StatusUnprocessableEntity, "artifact_set_block_missing")
		}
		if err := s.store.PutSetIndex(sets.ownerID, ref.Blob, gz); err != nil {
			if errors.Is(err, hubstore.ErrSetBlockMissing) {
				return fail(http.StatusUnprocessableEntity, "artifact_set_block_missing")
			}
			return fail(http.StatusInternalServerError, "artifact_store_failed")
		}
		sum := x.Summary(ref.Blob, "transient")
		s.mu.Lock()
		sets.stored[sum.ID] = sum
		s.mu.Unlock()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "blobSha256": ref.Blob})
	return http.StatusOK
}

// trustedSets replaces each result's artifactSet with what the hub itself recorded, or drops it.
func trustedSets(results []crawl.Result, stored map[string]artifactset.Summary) {
	for i := range results {
		if set := results[i].ArtifactSet; set != nil {
			results[i].ArtifactSet = nil
			if sum, ok := stored[set.ID]; ok {
				results[i].ArtifactSet = &sum
			}
		}
	}
}
