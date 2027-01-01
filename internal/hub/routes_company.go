package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/company"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

const (
	maxCompanyPageBytes = 4 << 20
	maxCompanyJSONBytes = 16 << 20
	maxPlacesBytes      = 2 << 20
)

// HandleCompany serves `POST /v1/company`.
func (h *RouteHandler) HandleCompany(w http.ResponseWriter, r *http.Request) {
	h.serveTool(w, r, h.ExecuteCompany)
}

// HandleSalaries serves `POST /v1/salaries`.
func (h *RouteHandler) HandleSalaries(w http.ResponseWriter, r *http.Request) {
	h.serveTool(w, r, h.ExecuteSalaries)
}

func (h *RouteHandler) serveTool(
	w http.ResponseWriter, r *http.Request,
	run func(context.Context, map[string]any, http.Header, string) (map[string]any, int),
) {
	p, ok := h.requireScope(w, r, "crawl:fetch")
	if !ok {
		return
	}
	payload, ok := readV1JSON(w, r)
	if !ok {
		return
	}
	out, status := run(r.Context(), payload, r.Header, p.EffectiveOwnerID())
	writeJSON(w, status, out)
}

// ExecuteCompany builds a sourced company profile.
func (h *RouteHandler) ExecuteCompany(ctx context.Context, payload map[string]any, hdr http.Header, ownerID string) (map[string]any, int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.company", 1, nil)
	status := http.StatusOK
	defer func() { span.End(status < 400, "") }()

	c, relayed := relayCallerOf(ctx)
	ephemeral := boolField(payload["ephemeral"])
	if ephemeral {
		ctx = withSuppressHistory(ctx)
	}
	rawSECContact := firstNonEmpty(c.SECContact, h.getenv("SEC_CONTACT"))
	secEmail := extract.ResolveValidSECContact(rawSECContact)
	fetch := company.Fetchers{
		Page: func(ctx context.Context, pageURL string) *company.HomepageInput {
			return h.companyPage(ctx, pageURL, hdr, ownerID, ephemeral)
		},
		JSON: func(ctx context.Context, apiURL string) string {
			return h.companyAPI(ctx, apiURL, secEmail)
		},
		Hiring: func(ctx context.Context, name, domain string) *company.ATSSummary {
			args := map[string]any{"company": name, "limit": 50}
			if domain != "" {
				args["domains"] = []any{domain}
			}
			if ephemeral {
				args["ephemeral"] = true
			}
			out, st := h.ExecuteJobs(ctx, args, hdr, ownerID)
			if st != http.StatusOK {
				return nil
			}
			return summarizeHiring(out)
		},
	}
	if relayed {
		if c.MapsPlaces != nil {
			fetch.Places = func(context.Context, string) string { return *c.MapsPlaces }
		}
	} else if key := strings.TrimSpace(h.getenv("GOOGLE_MAPS_API_KEY")); key != "" {
		fetch.Places = func(ctx context.Context, query string) string { return h.searchPlaces(ctx, key, query) }
	}
	secDisabledReason := ""
	if secEmail == "" {
		secDisabledReason = "sec_contact_not_configured"
	}
	profile, err := company.Build(ctx, company.Request{
		Name: strField(payload["name"]), Domain: strField(payload["domain"]),
		IncludeHiring: optionalBool(payload["includeHiring"]), IncludePlaces: optionalBool(payload["includePlaces"]),
		SECDisabledReason: secDisabledReason,
	}, fetch)
	if err != nil {
		status = http.StatusBadRequest
		code, msg := "invalid_company", err.Error()
		if errors.Is(err, company.ErrNoInput) {
			code, msg = "missing_company", "company requires `name` and/or `domain`."
		}
		return map[string]any{"ok": false, "error": code, "message": msg}, status
	}
	if !slices.ContainsFunc(profile.Sources, func(s string) bool { return s != "" && s != company.SourceInput }) {
		if strings.TrimSpace(strField(payload["domain"])) == "" {
			status = http.StatusUnprocessableEntity
			return map[string]any{
				"ok":        false,
				"error":     "company_domain_required",
				"message":   "Ambiguous or unresolved company name; pass `domain` (for example `stripe.com`).",
				"retryable": false,
			}, status
		}
		status = http.StatusBadGateway
		return map[string]any{
			"ok":        false,
			"error":     "company_sources_unavailable",
			"message":   "No external company sources could be read for this request.",
			"retryable": true,
		}, status
	}
	out := map[string]any{}
	raw, err := json.Marshal(profile)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	if err != nil {
		status = http.StatusInternalServerError
		return map[string]any{"ok": false, "error": "internal_error"}, status
	}
	out["ok"] = true
	if payload["includeMarkdown"] == false {
		delete(out, "markdown")
	}
	return out, status
}

func optionalBool(v any) *bool {
	if b, ok := v.(bool); ok {
		return &b
	}
	return nil
}

func (h *RouteHandler) companyPage(ctx context.Context, pageURL string, hdr http.Header, ownerID string, ephemeral bool) *company.HomepageInput {
	out, _, status := h.ExecuteScrape(ctx, ScrapeRequest{
		URL: pageURL, Formats: []any{"markdown", "rawHtml"}, RenderMode: "auto", Ephemeral: ephemeral, skipRouteSpan: true,
	}, hdr, ownerID)
	if status != http.StatusOK || out["ok"] == false {
		return nil
	}
	body := firstNonEmpty(strField(out["rawHtml"]), strField(out["html"]))
	meta, _ := out["metadata"].(map[string]any)
	return &company.HomepageInput{
		URL: pageURL, FinalURL: strField(out["finalUrl"]), Title: scrapeTitle(out),
		Description: strField(meta["description"]), SiteName: strField(meta["siteName"]),
		HTML: body[:min(len(body), maxCompanyPageBytes)],
	}
}

// companyAPI reads one of the public JSON APIs the company plan names through the standard
// robots.txt-enforced crawler (DispatchFetch), using EdgeFetch's default User-Agent everywhere
// except SEC EDGAR where an operator-configured contact email is formatted per SEC Fair Access rules.
func (h *RouteHandler) companyAPI(ctx context.Context, apiURL, secEmail string) string {
	if h == nil || h.deps.DispatchFetch == nil {
		return ""
	}
	u, err := url.Parse(apiURL)
	if err != nil || h.allowURL(u) != nil {
		return ""
	}
	req := crawl.Request{
		ID:     "company-api-1",
		URL:    apiURL,
		Kind:   classify.KindJSON,
		Accept: "application/json",
	}
	// SEC EDGAR asks every client to name a contact and its Akamai WAF rejects parenthesized URL tokens like `(+https://...)`.
	host := strings.ToLower(u.Hostname())
	if host == "sec.gov" || strings.HasSuffix(host, ".sec.gov") {
		if secEmail != "" {
			req.UserAgentProfile = "sec-edgar:" + secEmail
		} else {
			req.UserAgentProfile = "sec-edgar"
		}
	}
	rep, _, _, err := h.deps.DispatchFetch(ctx, crawl.FetchCall{
		MaxSeconds: 20,
		Options: crawl.Options{
			Concurrency:   1,
			IncludeBody:   true,
			MaxBytes:      maxCompanyJSONBytes,
			RespectRobots: crawl.Bool(true),
		},
		Requests: []crawl.Request{req},
	}, "", "", nil)
	if err != nil || len(rep.Results) == 0 {
		return ""
	}
	res := rep.Results[0]
	if res.Status != http.StatusOK || res.Outcome != classify.OutcomeOK {
		return ""
	}
	body := decodeReplyBodyString(res)
	if int64(len(body)) > maxCompanyJSONBytes {
		return ""
	}
	return body
}

// searchPlaces runs a Google Places text search with the operator's own key.
func (h *RouteHandler) searchPlaces(ctx context.Context, key, query string) string {
	search := company.NewPlacesRequest(query)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, search.URL, strings.NewReader(search.Body))
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", extract.DefaultPolicyUserAgent)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Goog-Api-Key", key)
	req.Header.Set("X-Goog-FieldMask", search.FieldMask)
	return readAPIBody(h.pubCli, req, maxPlacesBytes)
}

// readAPIBody returns a 200 answer's body, or "" for any failure or a body over maxBytes.
func readAPIBody(client *http.Client, req *http.Request, maxBytes int64) string {
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || int64(len(raw)) > maxBytes {
		return ""
	}
	return string(raw)
}

// summarizeHiring condenses an ExecuteJobs answer into the hiring part of a company profile.
func summarizeHiring(jobsOut map[string]any) *company.ATSSummary {
	found, _ := jobsOut["jobs"].([]jobs.StructuredJobRecord)
	if len(found) == 0 {
		return nil
	}
	sum := &company.ATSSummary{}
	boards, locations := map[string]bool{}, map[string]int{}
	for i, j := range found {
		sum.Platform = firstNonEmpty(sum.Platform, j.Source)
		if u, err := url.Parse(j.URL); err == nil && u.Host != "" {
			first, _, _ := strings.Cut(strings.TrimLeft(u.Path, "/"), "/")
			board := strings.TrimSuffix(u.Scheme+"://"+u.Host+"/"+first, "/")
			if !boards[board] && len(sum.BoardURLs) < 5 {
				boards[board] = true
				sum.BoardURLs = append(sum.BoardURLs, board)
			}
		}
		for _, l := range j.Locations {
			clean := strings.TrimSpace(l)
			if clean == "" || isWorkplaceModeLabel(clean) {
				continue
			}
			locations[clean]++
		}
		if i < 8 && j.Title != "" {
			sum.SampleRoles = append(sum.SampleRoles, j.Title)
		}
	}
	for l := range locations {
		sum.Locations = append(sum.Locations, l)
	}
	sort.Slice(sum.Locations, func(i, j int) bool {
		a, b := sum.Locations[i], sum.Locations[j]
		if locations[a] != locations[b] {
			return locations[a] > locations[b]
		}
		return a < b
	})
	sum.Locations = sum.Locations[:min(len(sum.Locations), 10)]

	// The search returns at most one page; the boards say how many roles are open.
	discovered, _ := jobsOut["discoveredBoards"].([]jobs.DiscoveredATSBoard)
	for _, b := range discovered {
		if b.Total != nil && *b.Total > 0 {
			sum.OpenRoles += *b.Total
		}
	}
	if sum.OpenRoles == 0 {
		sum.OpenRoles, _ = jobsOut["postingsEvaluated"].(int)
	}
	sum.OpenRoles = max(sum.OpenRoles, len(found))
	return sum
}

func isWorkplaceModeLabel(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "hybrid", "remote", "on-site", "onsite", "on site", "in-office", "in office", "flexible":
		return true
	}
	return false
}

// recordSalaries remembers the pay ranges of a jobs answer for the salaries tool.
func (h *RouteHandler) recordSalaries(ctx context.Context, found []jobs.StructuredJobRecord) {
	observations, _ := jobs.SalaryObservationsFromJobs(found, time.Now().UnixMilli())
	observations = jobs.ValidateSalaryObservations(observations)
	if c, relayed := relayCallerOf(ctx); relayed {
		if c.KeepSalaries != nil && len(observations) > 0 {
			c.KeepSalaries(observations)
		}
		return
	}
	if err := h.salaries.Record(observations); err != nil {
		slog.Default().Warn("salary_log_write_failed", slog.String("error", err.Error()))
	}
}

// ExecuteSalaries aggregates the employer-posted pay ranges seen by jobs searches.
func (h *RouteHandler) ExecuteSalaries(ctx context.Context, payload map[string]any, hdr http.Header, ownerID string) (map[string]any, int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.salaries", 1, nil)
	status := http.StatusOK
	defer func() { span.End(status < 400, "") }()
	now := time.Now()
	req, refusal := jobs.ReadSalaryRequest(payload, now.UnixMilli())
	if refusal != nil {
		status = refusal.Status
		return refusal.Body(), status
	}
	stored := func() []jobs.SalaryObservation { return h.salaries.Read(req.Query.TitleFamily, req.SinceMs) }
	answer, needsSearch := req.Answer(stored(), false)
	var refreshErr string
	var refreshStatus int
	if needsSearch {
		// ExecuteJobs records the ranges it finds unless ephemeral.
		refreshPayload := req.RefreshJobsPayload()
		if boolField(payload["ephemeral"]) {
			ctx = withSuppressHistory(ctx)
			refreshPayload["ephemeral"] = true
		}
		if body, st := h.ExecuteJobs(ctx, refreshPayload, hdr, ownerID); st == http.StatusOK {
			answer, _ = req.Answer(stored(), true)
		} else {
			refreshStatus = st
			refreshErr = firstNonEmpty(strField(body["message"]), strField(body["error"]), fmt.Sprintf("HTTP %d", st))
		}
	}
	out := map[string]any{}
	raw, err := json.Marshal(answer)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	if err != nil {
		status = http.StatusInternalServerError
		return map[string]any{"ok": false, "error": "internal_error"}, status
	}
	if refreshErr != "" {
		if n, _ := out["matched"].(float64); n == 0 {
			out["ok"] = false
			out["error"] = "refresh_failed"
			out["message"] = refreshErr
			status = firstPositiveStatus(refreshStatus, http.StatusBadGateway)
		} else {
			out["refreshError"] = refreshErr
		}
	}
	if payload["includeMarkdown"] == false {
		delete(out, "markdown")
	}
	return out, status
}
