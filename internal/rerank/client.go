//go:build !wasip1

package rerank

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Rerank calls the rerank endpoint for the self-hosted Go hub and returns the blended order of the first
// Head(len(cands)) candidates. On any error the caller keeps the fused order.
func Rerank(ctx context.Context, client *http.Client, apiKey, model, query string, cands []Candidate) ([]int, []float64, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, nil, errors.New("rerank: no API key")
	}
	body, err := BuildRequest(model, query, cands)
	if err != nil {
		return nil, nil, err
	}
	if client == nil {
		client = http.DefaultClient
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, Endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("rerank: request: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, nil, fmt.Errorf("rerank: read reply: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("rerank: HTTP %d", resp.StatusCode)
	}
	n := Head(len(cands))
	scores, err := ParseResponse(raw, n)
	if err != nil {
		return nil, nil, err
	}
	order, blended := Blend(n, scores, DefaultWeight)
	return order, blended, nil
}
