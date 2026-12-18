package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/company"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

const (
	maxCompanyPageBytes = 4 << 20
	maxCompanyJSONBytes = 16 << 20
	maxPlacesBytes      = 2 << 20

	placesSearchURL = "https://places.googleapis.com/v1/places:searchText"
	placesFields    = "places.displayName,places.formattedAddress,places.location,places.googleMapsUri," +
		"places.nationalPhoneNumber,places.internationalPhoneNumber,places.rating,places.userRatingCount," +
		"places.websiteUri,places.types"

	defaultSalaryAgeDays = 180
	// salaryRefreshBelow is the number of matching pay ranges under which salaries runs a fresh jobs search.
	salaryRefreshBelow = 5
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

	fetch := company.Fetchers{
		Page: func(ctx context.Context, pageURL string) *company.HomepageInput {
			return h.companyPage(ctx, pageURL, hdr, ownerID)
		},
		JSON: h.companyAPI,
		Hiring: func(ctx context.Context, name, domain string) *company.ATSSummary {
			args := map[string]any{"company": name, "limit": 50}
			if domain != "" {
				args["domains"] = []any{domain}
			}
			out, st := h.ExecuteJobs(ctx, args, hdr, ownerID)
			if st != http.StatusOK {
				return nil
			}
			return summarizeHiring(out)
		},
	}
	if c, relayed := relayCallerOf(ctx); relayed {
		if c.MapsPlaces != nil {
			fetch.Places = func(context.Context, string) string { return *c.MapsPlaces }
		}
	} else if key := strings.TrimSpace(h.getenv("GOOGLE_MAPS_API_KEY")); key != "" {
		fetch.Places = func(ctx context.Context, query string) string { return h.searchPlaces(ctx, key, query) }
	}
	profile, err := company.Build(ctx, company.Request{
		Name: strField(payload["name"]), Domain: strField(payload["domain"]),
		IncludeHiring: optionalBool(payload["includeHiring"]), IncludePlaces: optionalBool(payload["includePlaces"]),
	}, fetch)
	if err != nil {
		status = http.StatusBadRequest
		code, msg := "invalid_company", err.Error()
		if errors.Is(err, company.ErrNoInput) {
			code, msg = "missing_company", "company requires `name` and/or `domain`."
		}
		return map[string]any{"ok": false, "error": code, "message": msg}, status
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
	return out, status
}

func optionalBool(v any) *bool {
	if b, ok := v.(bool); ok {
		return &b
	}
	return nil
}

func (h *RouteHandler) companyPage(ctx context.Context, pageURL string, hdr http.Header, ownerID string) *company.HomepageInput {
	out, _, status := h.ExecuteScrape(ctx, ScrapeRequest{
		URL: pageURL, Formats: []any{"markdown", "rawHtml"}, RenderMode: "auto", skipRouteSpan: true,
	}, hdr, ownerID)
	if status != http.StatusOK || out["ok"] == false {
		return nil
	}
	body := firstNonEmpty(strField(out["rawHtml"]), strField(out["html"]))
	meta, _ := out["metadata"].(map[string]any)
	return &company.HomepageInput{
		URL: pageURL, FinalURL: strField(out["finalUrl"]), Title: strField(out["title"]),
		Description: strField(meta["description"]), SiteName: strField(meta["siteName"]),
		HTML: body[:min(len(body), maxCompanyPageBytes)],
	}
}

// companyAPI reads one of the public JSON APIs the company plan names.
func (h *RouteHandler) companyAPI(ctx context.Context, apiURL string) string {
	u, err := url.Parse(apiURL)
	if err != nil || h.allowURL(u) != nil {
		return ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return ""
	}
	agentName := "EdgeFetch-Company-Profile/2.8 (+https://github.com/bartrumb/edgefetch)"
	// SEC EDGAR asks every client to name a contact.
	c, _ := relayCallerOf(ctx)
	if contact := strings.Join(strings.Fields(firstNonEmpty(c.SECContact, h.getenv("SEC_CONTACT"))), " "); contact != "" {
		agentName += " " + contact[:min(len(contact), 200)]
	}
	req.Header.Set("User-Agent", agentName)
	req.Header.Set("Accept", "application/json")
	return readAPIBody(h.pubCli, req, maxCompanyJSONBytes)
}

// searchPlaces runs a Google Places text search with the operator's own key.
func (h *RouteHandler) searchPlaces(ctx context.Context, key, query string) string {
	body, err := json.Marshal(map[string]any{"textQuery": query, "pageSize": 5})
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, placesSearchURL, bytes.NewReader(body))
	if err != nil {
		return ""
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Goog-Api-Key", key)
	req.Header.Set("X-Goog-FieldMask", placesFields)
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
			if l != "" {
				locations[l]++
			}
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

// recordSalaries remembers the pay ranges of a jobs answer for the salaries tool.
func (h *RouteHandler) recordSalaries(ctx context.Context, found []jobs.StructuredJobRecord) {
	observations, _ := jobs.SalaryObservationsFromJobs(found, time.Now().UnixMilli())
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
	refuse := func(code, msg string) (map[string]any, int) {
		status = http.StatusBadRequest
		return map[string]any{"ok": false, "error": code, "message": msg}, status
	}

	title := strings.TrimSpace(strField(payload["title"]))
	if title == "" {
		return refuse("missing_title", "salaries requires `title` (e.g. \"Senior Software Engineer\").")
	}
	family, seniority := jobs.MatchTitleQuery(title)
	if family == "" {
		return refuse("unrecognized_title", "Could not normalize title \""+title+"\".")
	}
	location := strings.TrimSpace(strField(payload["location"]))
	days := intField(payload["maxAgeDays"], defaultSalaryAgeDays, 1, 730)
	now := time.Now()
	since := now.AddDate(0, 0, -days).UnixMilli()
	query := jobs.SalaryQuery{
		TitleFamily: family, Seniority: firstNonEmpty(strField(payload["seniority"]), seniority),
		LocationBucket: jobs.NormalizeLocationQuery(location), Company: strField(payload["company"]),
		Currency: strings.ToUpper(strField(payload["currency"])), Basis: strField(payload["basis"]),
		MaxAgeDays: days, NowMs: now.UnixMilli(),
	}
	report := jobs.AggregateSalaries(h.salaries.Read(family, since), query)
	refreshed := false
	if boolField(payload["refresh"]) || report.Matched < salaryRefreshBelow {
		args := map[string]any{"query": title, "limit": 50}
		if location != "" {
			args["locations"] = []any{location}
		}
		if query.Company != "" {
			args["company"] = query.Company
		}
		// ExecuteJobs records the ranges it finds.
		if _, st := h.ExecuteJobs(ctx, args, hdr, ownerID); st == http.StatusOK {
			refreshed = true
			report = jobs.AggregateSalaries(h.salaries.Read(family, since), query)
		}
	}
	out := map[string]any{}
	raw, err := json.Marshal(report)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	if err != nil {
		status = http.StatusInternalServerError
		return map[string]any{"ok": false, "error": "internal_error"}, status
	}
	out["ok"], out["refreshed"] = true, refreshed
	out["source"] = "employer-posted pay ranges from official ATS job boards seen by EdgeFetch jobs searches"
	return out, status
}
