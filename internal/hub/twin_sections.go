package hub

import (
	"context"
	"net/url"
	"regexp"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const govInfoAdapterID = "us-cfr-govinfo"

var (
	reZendeskArticle = regexp.MustCompile(`(?i)^(https://[^/]+/api/v2/help_center/[a-z0-9-]+/articles/\d+)\.json(?:\?|$)`)
	reDockerHubRepo  = regexp.MustCompile(`(?i)^https://hub\.docker\.com/v2/repositories/([^/]+)/([^/]+)/?$`)
	reGovInfoDetails = regexp.MustCompile(`^/app/details/([A-Za-z0-9_.-]{4,120})(?:/([A-Za-z0-9_.-]{4,160}))?/?$`)
)

// addCompanionSection adds the part of a page that the site keeps in a second document: the attachments of a help
// article, or the newest tags of a Docker image. The page is complete without it, so a failure adds nothing.
func addCompanionSection(ctx context.Context, doc *PreFetchTwinDoc, pageURL string, allow func(*url.URL) error, fetch TwinFetch) {
	var u string
	var format func(string) (*extract.DeclarativeFormattedDoc, bool)
	switch doc.AdapterID {
	case "zendesk-hc":
		article := reZendeskArticle.FindStringSubmatch(doc.FetchURL)
		if article == nil {
			return
		}
		u = article[1] + "/attachments.json"
		format = func(body string) (*extract.DeclarativeFormattedDoc, bool) {
			return extract.FormatZendeskAttachments(body, pageURL)
		}
	case "docker-hub":
		repo := reDockerHubRepo.FindStringSubmatch(doc.FetchURL)
		if repo == nil {
			return
		}
		tags, ok := resolveTwinCandidate("https://hub.docker.com/r/"+repo[1]+"/"+repo[2]+"/tags", nil)
		if !ok {
			return
		}
		u = "https://hub.docker.com/v2/repositories/" + repo[1] + "/" + repo[2] + "/tags?page_size=25"
		format = func(body string) (*extract.DeclarativeFormattedDoc, bool) { return tags.format(body, u, nil) }
	default:
		return
	}
	body, ok := fetchTwinJSON(ctx, doc.AdapterID, u, allow, fetch)
	if !ok {
		return
	}
	more, ok := format(body)
	if !ok || more == nil {
		return
	}
	section := withoutTitle(more.Markdown)
	if section == "" {
		return
	}
	doc.Doc.Markdown = strings.TrimSpace(doc.Doc.Markdown) + "\n\n" + section
	doc.Markdown = strings.TrimSpace(extract.SanitizeScrapedMarkdown(doc.Doc.Markdown))
	if doc.AdapterID == "zendesk-hc" {
		doc.Links = append(doc.Links, more.Links...)
	}
}

// withoutTitle returns md without the "# " heading it starts with.
func withoutTitle(md string) string {
	md = strings.TrimSpace(md)
	if strings.HasPrefix(md, "# ") {
		_, md, _ = strings.Cut(md, "\n")
	}
	return strings.TrimSpace(md)
}

func fetchTwinJSON(ctx context.Context, adapterID, u string, allow func(*url.URL) error, fetch TwinFetch) (string, bool) {
	target, err := url.Parse(u)
	if err != nil || allow(target) != nil || !extract.IsSafeDeclarativeTwinURL(u) {
		return "", false
	}
	rep, _, err := fetch(ctx, crawl.FetchCall{
		MaxSeconds: 25, Options: crawl.Options{Concurrency: 1, IncludeBody: true, MaxBytes: maxAdapterBytes, RespectRobots: crawl.Bool(true)},
		Requests: []crawl.Request{{ID: "twin-section-1", URL: u, Kind: classify.KindJSON, Accept: "application/json", RedirectsTo: firstNonEmpty(adapterID, crawl.SameHost)}},
	})
	if err != nil || len(rep.Results) == 0 || rep.Results[0].Outcome != classify.OutcomeOK {
		return "", false
	}
	trusted, _ := extract.ValidateTwinRedirectFull(adapterID, u, rep.Results[0].FinalURL, "")
	body := decodeReplyBodyString(rep.Results[0])
	return body, trusted && strings.TrimSpace(body) != ""
}

// govInfoSummaryURL returns the summary of a govinfo.gov document, which answers when its full text is too large or
// missing. It returns "" for any other page.
func govInfoSummaryURL(page string) string {
	u, err := url.Parse(page)
	if err != nil {
		return ""
	}
	id := reGovInfoDetails.FindStringSubmatch(u.Path)
	if id == nil {
		return ""
	}
	summary := "https://www.govinfo.gov/wssearch/getContentDetail?packageId=" + url.QueryEscape(id[1])
	if id[2] != "" {
		summary += "&granuleId=" + url.QueryEscape(id[2])
	}
	return summary
}
