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

const defaultHTTPClientTimeout = 15 * time.Second

// Send sends the request for the self-hosted hub. Failure says why there is no reply; see ReadReply for the rest.
func Send(ctx context.Context, client *http.Client, apiKey string, r *Request) (status int, body []byte, failure string) {
	timeout := time.Duration(r.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.Endpoint, strings.NewReader(r.Body))
	if err != nil {
		return 0, nil, failureOf(err)
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	req.Header.Set("Content-Type", "application/json")
	var noRedir http.Client
	if client != nil {
		noRedir = *client
	}
	if noRedir.Timeout <= 0 {
		noRedir.Timeout = defaultHTTPClientTimeout
	}
	noRedir.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := noRedir.Do(req)
	if err != nil {
		return 0, nil, failureOf(err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return 0, nil, failureOf(err)
	}
	if len(body) > maxResponseBytes {
		return resp.StatusCode, nil, "response_too_large"
	}
	return resp.StatusCode, body, ""
}

func failureOf(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "request_failed"
}
