package hubrules

import (
	"cmp"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
)

// RouteScopes maps each /v1 route access level to the caller scopes that grant entry.
var RouteScopes = map[string][]string{
	"fetch":     {"crawl:fetch"},
	"read":      {"crawl:read", "crawl:fetch"},
	"connector": {"crawl:read", "crawl:fetch", "mcp:call"},
}

// ConcurrencyLimitSpec defines the per-user concurrency ceiling and refusal copy for one operation family.
type ConcurrencyLimitSpec struct {
	Max     int    `json:"max"`
	Message string `json:"message"`
}

// CallerLimitsConfig bundles all per-user concurrency, member job rate, and caller-route policy rules.
type CallerLimitsConfig struct {
	Scrape                 ConcurrencyLimitSpec `json:"scrape"`
	Interact               ConcurrencyLimitSpec `json:"interact"`
	Map                    ConcurrencyLimitSpec `json:"map"`
	Extract                ConcurrencyLimitSpec `json:"extract"`
	ExtractURL             ConcurrencyLimitSpec `json:"extractUrl"`
	ExtractRefusal         string               `json:"extractRefusal"`
	MaxExtractURLs         int                  `json:"maxExtractUrls"`
	MaxMemberJobsPerMinute int                  `json:"maxMemberJobsPerMinute"`
	MemberJobWindowMs      int64                `json:"memberJobWindowMs"`
	MaxIngestTabsPerMinute int                  `json:"maxIngestTabsPerMinute"`
	IngestTabWindowMs      int64                `json:"ingestTabWindowMs"`
	MaxMemberSearchChunks  int                  `json:"maxMemberSearchChunks"`
	MaxMemberSearchBytes   int64                `json:"maxMemberSearchBytes"`
	DefaultRetryAfterSec   string               `json:"defaultRetryAfterSec"`
	BadJSONMessage         string               `json:"badJsonMessage"`
	MalformedPathMessage   string               `json:"malformedPathMessage"`
}

const (
	scrapeConcurrencyMax   = 16
	interactConcurrencyMax = 4
	mapConcurrencyMax      = 4
	extractConcurrencyMax  = 4
	extractURLMax          = 16
	maxExtractURLsPerCall  = 20
	maxMemberJobsPerMinute = 20
	memberJobWindowMs      = 60_000
	maxIngestTabsPerMinute = 30
	ingestTabWindowMs      = 60_000
	maxMemberSearchChunks  = 25_000
	maxMemberSearchBytes   = 128 * 1024 * 1024
)

func limitSpec(maxN int, what string) ConcurrencyLimitSpec {
	return ConcurrencyLimitSpec{
		Max:     maxN,
		Message: fmt.Sprintf("Per-user concurrent %s limit (%d) exceeded.", what, maxN),
	}
}

// CallerConcurrencyLimits returns the authoritative caller concurrency, rate-limit, and route-refusal policy.
func CallerConcurrencyLimits() CallerLimitsConfig {
	return CallerLimitsConfig{
		Scrape:                 limitSpec(scrapeConcurrencyMax, "scrape"),
		Interact:               limitSpec(interactConcurrencyMax, "interact"),
		Map:                    limitSpec(mapConcurrencyMax, "map"),
		Extract:                limitSpec(extractConcurrencyMax, "extract"),
		ExtractURL:             limitSpec(extractURLMax, "extract URL"),
		ExtractRefusal:         fmt.Sprintf("Per-user concurrent extract limit (%d requests / %d URLs) exceeded.", extractConcurrencyMax, extractURLMax),
		MaxExtractURLs:         maxExtractURLsPerCall,
		MaxMemberJobsPerMinute: maxMemberJobsPerMinute,
		MemberJobWindowMs:      memberJobWindowMs,
		MaxIngestTabsPerMinute: maxIngestTabsPerMinute,
		IngestTabWindowMs:      ingestTabWindowMs,
		MaxMemberSearchChunks:  maxMemberSearchChunks,
		MaxMemberSearchBytes:   maxMemberSearchBytes,
		DefaultRetryAfterSec:   "2",
		BadJSONMessage:         "The body must be a JSON object.",
		MalformedPathMessage:   "Malformed URL path parameter",
	}
}

// ExtractSlotCost reports whether an extract request consumes concurrency slots and how many URL slots it requires.
func ExtractSlotCost(urls []any) (take bool, urlCost int) {
	if len(urls) == 0 || len(urls) > maxExtractURLsPerCall {
		return false, 0
	}
	named := make(map[string]struct{}, len(urls))
	for _, raw := range urls {
		if s, ok := raw.(string); ok {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				named[trimmed] = struct{}{}
			}
		}
	}
	return true, cmp.Or(len(named), len(urls))
}

// IsMemberCaller reports whether a job started by userID/role is subject to member rate limits.
func IsMemberCaller(userID, role string) bool {
	return role == "member" || (userID != TokenOwner && role != "owner")
}

// PayloadTooLargeMessage formats the 413 payload_too_large message for maxBytes.
func PayloadTooLargeMessage(maxBytes int) string {
	if maxBytes >= 1<<20 {
		return fmt.Sprintf("The body may have at most %d MiB.", maxBytes>>20)
	}
	return fmt.Sprintf("The body may have at most %d KiB.", maxBytes>>10)
}

// InfoQueryDecision is the Go-validated query decision for /v1/hosts and /v1/search/spend.
type InfoQueryDecision struct {
	OK     bool   `json:"ok"`
	Status int    `json:"status,omitempty"`
	Code   string `json:"code,omitempty"`
	Empty  bool   `json:"empty,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	Days   int    `json:"days,omitempty"`
}

// ReadInfoQuery enforces role/binding gates and query bounds for read-only hub info routes.
func ReadInfoQuery(route, role string, hasMeta bool, rawDays, rawLimit any) InfoQueryDecision {
	switch route {
	case "hosts":
		if role != "owner" {
			return InfoQueryDecision{OK: true, Empty: true}
		}
		return InfoQueryDecision{OK: true, Limit: callerinput.Int(rawLimit, 100, 1, 500)}
	case "search_spend":
		if role != "owner" {
			return InfoQueryDecision{OK: false, Status: 403, Code: "owner_only"}
		}
		if !hasMeta {
			return InfoQueryDecision{OK: false, Status: 503, Code: "meta_not_bound"}
		}
		return InfoQueryDecision{OK: true, Days: callerinput.Int(rawDays, 30, 1, 400)}
	case "caller_key_events":
		return InfoQueryDecision{OK: true, Limit: callerKeyEventsLimit(rawLimit)}
	default:
		return InfoQueryDecision{OK: false, Status: 400, Code: "invalid_route"}
	}
}

func callerKeyEventsLimit(raw any) int {
	var f float64
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 100
		}
		f = v
	case int:
		f = float64(v)
	case int64:
		f = float64(v)
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return 100
		}
		parsed, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			return 100
		}
		f = parsed
	default:
		return 100
	}
	fl := math.Floor(f)
	if fl == 0 {
		return 100
	}
	if fl < 1 {
		return 1
	}
	if fl >= 500 {
		return 500
	}
	return int(fl)
}
