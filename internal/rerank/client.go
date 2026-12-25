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

// Send sends the request for the self-hosted hub. Failure says why there is no reply; see ReadReply for the rest.
func Send(ctx context.Context, client *http.Client, apiKey string, r *Request) (status int, body []byte, failure string) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(r.TimeoutMs)*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.Endpoint, strings.NewReader(r.Body))
	if err != nil {
		return 0, nil, failureOf(err)
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	req.Header.Set("Content-Type", "application/json")
	base := http.DefaultClient
	if client != nil {
		base = client
	}
	noRedir := *base
	noRedir.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := noRedir.Do(req)
	if err != nil {
		return 0, nil, failureOf(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return 0, nil, failureOf(err)
	}
	return resp.StatusCode, body, ""
}

func failureOf(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "request_failed"
}
