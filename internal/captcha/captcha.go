// Package captcha resolves interactive CAPTCHAs (reCAPTCHA v2/v3, hCaptcha, Turnstile) through a
// paid third-party solving service. It is strictly opt-in: a Solver is only constructed when the
// operator has configured a provider API key (off by default), and it never overrides robots.txt,
// Content-Signal, or SSRF validation.
//
// Two providers are supported (2captcha and CapSolver) with automatic failover: Solve tries each
// configured provider in order until one returns a token. The provider APIs are intentionally kept
// behind a single normalized interface so the rest of the codebase never branches on provider.
//
// Every outbound request carries the caller's context deadline; the solver additionally bounds each
// HTTP call and the total polling window.
package captcha

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Provider identifies a supported CAPTCHA solving service.
type Provider string

const (
	TwoCaptcha Provider = "2captcha"
	CapSolver  Provider = "capsolver"
)

// TaskType is the normalized CAPTCHA family. It is mapped to each provider's native task name.
type TaskType string

const (
	RecaptchaV2 TaskType = "recaptcha_v2"
	RecaptchaV3 TaskType = "recaptcha_v3"
	HCaptcha    TaskType = "hcaptcha"
	Turnstile   TaskType = "turnstile"
)

// ProviderConfig holds one provider's credentials. Endpoint, when set, overrides the provider's
// default API base URL (used by tests and for self-hosted/enterprise gateways).
type ProviderConfig struct {
	Provider Provider
	APIKey   string
	Endpoint string
}

// Config configures the Solver. Providers are tried in order (failover).
type Config struct {
	Providers []ProviderConfig
	// Timeout bounds each individual HTTP call (default 30s).
	Timeout time.Duration
	// PollEvery is the interval between getTaskResult polls (default 2s).
	PollEvery time.Duration
	// MaxWait bounds the total solve window (default 90s).
	MaxWait time.Duration
}

// Task describes a CAPTCHA to solve.
type Task struct {
	Type       TaskType
	WebsiteURL string
	WebsiteKey string // sitekey
	PageAction string // recaptcha v3
	MinScore   float64
}

// Result carries a solved token and the provider that produced it.
type Result struct {
	Token    string
	Provider Provider
}

// ErrUnconfigured is returned when no provider is configured.
var ErrUnconfigured = errors.New("captcha solver not configured")

// ConfigFromEnv builds a Config from the CAPTCHA solver API-key environment variables, in failover
// order (2captcha then CapSolver). It returns nil when neither key is set — the solver is off by
// default. getenv is typically os.Getenv (on the hub it may also surface admin-overridden secrets).
func ConfigFromEnv(getenv func(string) string) *Config {
	if getenv == nil {
		return nil
	}
	var providers []ProviderConfig
	if k := strings.TrimSpace(getenv("CAPTCHA_TWOCAPTCHA_API_KEY")); k != "" {
		providers = append(providers, ProviderConfig{Provider: TwoCaptcha, APIKey: k})
	}
	if k := strings.TrimSpace(getenv("CAPTCHA_CAPSOLVER_API_KEY")); k != "" {
		providers = append(providers, ProviderConfig{Provider: CapSolver, APIKey: k})
	}
	if len(providers) == 0 {
		return nil
	}
	return &Config{Providers: providers}
}

type providerClient struct {
	cfg      ProviderConfig
	endpoint string
	client   *http.Client
}

// Solver solves CAPTCHAs across one or more providers with failover.
type Solver struct {
	providers []providerClient
	pollEvery time.Duration
	maxWait   time.Duration
}

// New builds a Solver. It is nil when no usable provider is configured.
func New(cfg Config) *Solver {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	pollEvery := cfg.PollEvery
	if pollEvery <= 0 {
		pollEvery = 2 * time.Second
	}
	maxWait := cfg.MaxWait
	if maxWait <= 0 {
		maxWait = 90 * time.Second
	}
	s := &Solver{pollEvery: pollEvery, maxWait: maxWait}
	for _, pc := range cfg.Providers {
		pc.APIKey = strings.TrimSpace(pc.APIKey)
		if pc.APIKey == "" {
			continue
		}
		ep := pc.Endpoint
		if ep == "" {
			ep = endpointFor(pc.Provider)
		}
		if ep == "" {
			continue
		}
		s.providers = append(s.providers, providerClient{
			cfg:      pc,
			endpoint: strings.TrimRight(ep, "/"),
			client:   &http.Client{Timeout: timeout},
		})
	}
	if len(s.providers) == 0 {
		return nil
	}
	return s
}

func endpointFor(p Provider) string {
	switch p {
	case TwoCaptcha:
		return "https://api.2captcha.com"
	case CapSolver:
		return "https://api.capsolver.com"
	default:
		return ""
	}
}

// Solve resolves the task, failing over across providers in order.
func (s *Solver) Solve(ctx context.Context, t Task) (Result, error) {
	if s == nil || len(s.providers) == 0 {
		return Result{}, ErrUnconfigured
	}
	var lastErr error
	for _, p := range s.providers {
		res, err := s.solveWith(ctx, p, t)
		if err == nil && res.Token != "" {
			return res, nil
		}
		if err != nil {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("all providers returned an empty token")
	}
	return Result{}, fmt.Errorf("captcha solve failed across %d provider(s): %w", len(s.providers), lastErr)
}

func (s *Solver) solveWith(ctx context.Context, p providerClient, t Task) (Result, error) {
	taskID, err := p.createTask(ctx, t)
	if err != nil {
		return Result{}, err
	}
	deadline := time.Now().Add(s.maxWait)
	for {
		token, ready, err := p.getResult(ctx, taskID)
		if err != nil {
			return Result{}, err
		}
		if ready {
			return Result{Token: token, Provider: p.cfg.Provider}, nil
		}
		if time.Now().After(deadline) {
			return Result{}, fmt.Errorf("captcha solve timed out for provider %s", p.cfg.Provider)
		}
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-time.After(s.pollEvery):
		}
	}
}

func (p providerClient) createTask(ctx context.Context, t Task) (string, error) {
	task := map[string]any{
		"type":       nativeTaskType(p.cfg.Provider, t.Type),
		"websiteURL": t.WebsiteURL,
		"websiteKey": t.WebsiteKey,
	}
	if t.PageAction != "" {
		task["pageAction"] = t.PageAction
	}
	if t.MinScore > 0 {
		task["minScore"] = t.MinScore
	}
	body := map[string]any{"clientKey": p.cfg.APIKey, "task": task}

	var out struct {
		ErrorID          int    `json:"errorId"`
		ErrorCode        string `json:"errorCode"`
		ErrorDescription string `json:"errorDescription"`
		TaskID           any    `json:"taskId"`
	}
	if err := p.post(ctx, "/createTask", body, &out); err != nil {
		return "", err
	}
	if out.ErrorID != 0 {
		return "", fmt.Errorf("createTask error (%s): %s", out.ErrorCode, out.ErrorDescription)
	}
	id, err := normalizeTaskID(out.TaskID)
	if err != nil || id == "" {
		return "", fmt.Errorf("createTask returned invalid taskId: %w", err)
	}
	return id, nil
}

func (p providerClient) getResult(ctx context.Context, taskID string) (token string, ready bool, err error) {
	body := map[string]any{"clientKey": p.cfg.APIKey, "taskId": taskID}
	var out struct {
		ErrorID          int    `json:"errorId"`
		ErrorCode        string `json:"errorCode"`
		ErrorDescription string `json:"errorDescription"`
		Status           string `json:"status"`
		Solution         struct {
			RecaptchaToken string `json:"gRecaptchaResponse"`
			Token          string `json:"token"`
		} `json:"solution"`
	}
	if err := p.post(ctx, "/getTaskResult", body, &out); err != nil {
		return "", false, err
	}
	if out.ErrorID != 0 {
		return "", false, fmt.Errorf("getTaskResult error (%s): %s", out.ErrorCode, out.ErrorDescription)
	}
	switch strings.ToLower(out.Status) {
	case "ready":
		tok := out.Solution.RecaptchaToken
		if tok == "" {
			tok = out.Solution.Token
		}
		if tok == "" {
			return "", false, errors.New("getTaskResult ready but empty token")
		}
		return tok, true, nil
	case "processing":
		return "", false, nil
	default:
		return "", false, fmt.Errorf("unexpected captcha status %q", out.Status)
	}
}

func (p providerClient) post(ctx context.Context, path string, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	limited := io.LimitReader(resp.Body, 1<<20)
	if err := json.NewDecoder(limited).Decode(out); err != nil {
		return fmt.Errorf("decode captcha response: %w", err)
	}
	return nil
}

func normalizeTaskID(v any) (string, error) {
	switch id := v.(type) {
	case string:
		return id, nil
	case float64:
		return strconv.FormatInt(int64(id), 10), nil
	case json.Number:
		return id.String(), nil
	default:
		return "", fmt.Errorf("unexpected taskId type %T", v)
	}
}

func nativeTaskType(p Provider, t TaskType) string {
	switch p {
	case CapSolver:
		switch t {
		case RecaptchaV2:
			return "ReCaptchaV2TaskProxyLess"
		case RecaptchaV3:
			return "ReCaptchaV3TaskProxyLess"
		case HCaptcha:
			return "HCaptchaTaskProxyLess"
		case Turnstile:
			return "AntiTurnstileTaskProxyLess"
		}
	case TwoCaptcha:
		switch t {
		case RecaptchaV2:
			return "RecaptchaV2TaskProxyless"
		case RecaptchaV3:
			return "RecaptchaV3TaskProxyless"
		case HCaptcha:
			return "HCaptchaTaskProxyless"
		case Turnstile:
			return "TurnstileTaskProxyless"
		}
	}
	return string(t)
}
