//go:build !wasip1

package rerank

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// Rerank sends the request for the self-hosted Go hub and returns the new order and scores of its candidates. On any
// error the caller keeps the fused order.
func Rerank(ctx context.Context, client *http.Client, apiKey string, r *Request) ([]int, []float64, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(r.TimeoutMs)*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.Endpoint, strings.NewReader(r.Body))
	if err != nil {
		return nil, nil, errRequestFailed
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, failureOf(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, nil, failureOf(err)
	}
	return ReadReply(r.N, resp.StatusCode, raw)
}

var errRequestFailed = errors.New("request_failed")

func failureOf(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("timeout")
	}
	return errRequestFailed
}
