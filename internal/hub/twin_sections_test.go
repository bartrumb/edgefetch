package hub

import (
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestHelpArticleListsItsAttachments(t *testing.T) {
	const page, api = "https://support.zendesk.com/hc/en-us/articles/123-Set-up", "https://support.zendesk.com/api/v2/help_center/en-us/articles/123"
	h, asked := pageSite(t, mapTestSite{
		api + ".json?include=sections,categories": {Body: `{"article":{"id":123,"title":"Set up","body":"<p>` + strings.Repeat("Connect the widget. ", 10) + `</p>","html_url":"` + page + `"}}`, ContentType: "application/json"},
		api + "/attachments.json":                 {Body: `{"article_attachments":[{"file_name":"manual.pdf","content_url":"https://support.zendesk.com/manual.pdf","content_type":"application/pdf","size":2048}]}`, ContentType: "application/json"},
	}, nil)
	out, status := scrapeSite(t, h, page, ScrapeRequest{})
	if status != 200 || out["extractorId"] != "zendesk-hc" || !strings.Contains(strField(out["markdown"]), "[manual.pdf](https://support.zendesk.com/manual.pdf)") {
		t.Fatalf("status %d, asked %+v, answer %+v", status, *asked, out)
	}
}

func TestDockerImageListsItsTags(t *testing.T) {
	const api = "https://hub.docker.com/v2/repositories/example/widget"
	h, asked := pageSite(t, mapTestSite{
		api:                        {Body: `{"name":"widget","namespace":"example","description":"A widget image","full_description":"# Widget\n\nRuns the widget.","pull_count":10,"star_count":1}`, ContentType: "application/json"},
		api + "/":                  {Body: `{"name":"widget","namespace":"example","description":"A widget image","full_description":"# Widget\n\nRuns the widget.","pull_count":10,"star_count":1}`, ContentType: "application/json"},
		api + "/tags?page_size=25": {Body: `{"count":1,"results":[{"name":"v1.2.3","full_size":1048576,"last_updated":"2026-01-02T03:04:05Z","images":[{"architecture":"amd64","os":"linux"}]}]}`, ContentType: "application/json"},
	}, nil)
	out, status := scrapeSite(t, h, "https://hub.docker.com/r/example/widget", ScrapeRequest{})
	if status != 200 || !strings.Contains(strField(out["markdown"]), "v1.2.3") {
		t.Fatalf("status %d, asked %+v, answer %+v", status, *asked, out)
	}
}

func TestGovInfoSummaryAddress(t *testing.T) {
	for page, want := range map[string]string{
		"https://www.govinfo.gov/app/details/CFR-2024-title21-vol1":                            "https://www.govinfo.gov/wssearch/getContentDetail?packageId=CFR-2024-title21-vol1",
		"https://www.govinfo.gov/app/details/CFR-2024-title21-vol1/CFR-2024-title21-vol1-sec1": "https://www.govinfo.gov/wssearch/getContentDetail?packageId=CFR-2024-title21-vol1&granuleId=CFR-2024-title21-vol1-sec1",
		"https://www.govinfo.gov/help":                                                         "",
	} {
		if got := govInfoSummaryURL(page); got != want {
			t.Errorf("%s: %q, want %q", page, got, want)
		}
	}
}

func TestPageAnswersWhenTheAdapterCannotReadItsSource(t *testing.T) {
	const page = "https://hub.docker.com/r/example/widget"
	failed := crawl.Result{Status: 502, Outcome: classify.OutcomeError}
	apis := func(body string) mapTestSite {
		return mapTestSite{
			"https://hub.docker.com/v2/repositories/example/widget": failed, "https://hub.docker.com/v2/repositories/example/widget/": failed,
			page: {Body: body, ContentType: "text/html"},
		}
	}
	h, _ := pageSite(t, apis(`<html><body><main><h1>Widget</h1><p>`+strings.Repeat("Runs the widget. ", 40)+`</p></main></body></html>`), nil)
	out, status := scrapeSite(t, h, page, ScrapeRequest{})
	if status != 200 || !strings.Contains(toJSONText(t, out["warnings"]), "this result is the page itself") {
		t.Fatalf("status %d, answer %+v", status, out)
	}
	h, _ = pageSite(t, apis(`<html><body></body></html>`), nil)
	if out, status = scrapeSite(t, h, page, ScrapeRequest{}); status != 503 || out["error"] != "adapter_unavailable" {
		t.Fatalf("an empty page counts as an answer: status %d, %+v", status, out)
	}
}

func TestWholeRecallDatabaseIsRefused(t *testing.T) {
	h, asked := pageSite(t, nil, nil)
	out, status := scrapeSite(t, h, "https://www.saferproducts.gov/RestWebServices/Recall", ScrapeRequest{})
	if status != 422 || out["error"] != "unbounded_endpoint_blocked" || len(*asked) != 0 {
		t.Fatalf("status %d, asked %+v, answer %+v", status, *asked, out)
	}
}

func TestLongJSONIsStored(t *testing.T) {
	const page = "https://example.com/data.json"
	h, _ := pageSite(t, mapTestSite{page: {Body: `{"text":"` + strings.Repeat("widget ", 20_000) + `"}`, ContentType: "application/json"}}, nil)
	out, _ := scrapeSite(t, h, page, ScrapeRequest{Formats: []any{"json"}, MaxChars: 1_000})
	if out["jsonTruncated"] != true || strField(out["jsonArtifactId"]) == "" {
		t.Fatalf("the JSON was not stored: %+v", out)
	}
}
