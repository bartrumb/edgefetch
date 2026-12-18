package crawl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

// FetchReport says how one request went, without the page it read.
type FetchReport struct {
	ID              string           `json:"id"`
	URL             string           `json:"url"`
	Kind            classify.Kind    `json:"kind"`
	Status          int              `json:"status"`
	Outcome         classify.Outcome `json:"outcome"`
	Problem         string           `json:"problem,omitempty"`
	ContentType     string           `json:"contentType,omitempty"`
	ETag            string           `json:"etag,omitempty"`
	LastModified    string           `json:"lastModified,omitempty"`
	ContentSHA256   string           `json:"contentSha256,omitempty"`
	Bytes           int              `json:"bytes"`
	Attempts        int              `json:"attempts"`
	DurationMs      int64            `json:"durationMs"`
	Timing          Timing           `json:"timing"`
	Rendered        bool             `json:"rendered,omitempty"`
	BlockedTrackers *int             `json:"blockedTrackers,omitempty"`
	Trace           []TraceStep      `json:"trace,omitempty"`
}

type reporterCtxKey struct{}

// WithReporter calls report for every request that runs under ctx. Requests run at the same time, so report must be safe
// to call from several goroutines.
func WithReporter(ctx context.Context, report func(FetchReport)) context.Context {
	return context.WithValue(ctx, reporterCtxKey{}, report)
}

func reportFetch(ctx context.Context, res Result) {
	report, _ := ctx.Value(reporterCtxKey{}).(func(FetchReport))
	if report == nil {
		return
	}
	rep := FetchReport{
		ID: res.ID, URL: res.URL, Kind: res.Kind, Status: res.Status, Outcome: res.Outcome, Problem: res.Problem,
		ContentType: res.ContentType, ETag: res.ETag, LastModified: res.LastModified, Bytes: res.Bytes,
		Attempts: res.Attempts, DurationMs: res.DurationMs, Timing: res.Timing, Rendered: res.Rendered,
		BlockedTrackers: res.BlockedTrackers, Trace: res.Trace,
	}
	if res.Outcome == classify.OutcomeOK && res.Body != "" && !res.Truncated {
		if raw, err := res.DecodeBody(); err == nil {
			sum := sha256.Sum256(raw)
			rep.ContentSHA256 = hex.EncodeToString(sum[:])
		}
	}
	report(rep)
}
