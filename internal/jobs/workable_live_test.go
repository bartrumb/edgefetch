package jobs

import (
	"strings"
	"testing"
	"time"
)

// The live widget API (2026-12-14) links a posting as https://apply.workable.com/j/<code>, without the organisation.
const workableLiveBoard = `{"name":"Example Robotics","description":"About us","jobs":[
{"title":"Machine Learning Engineer - EMEA Remote","shortcode":"81B46579FE","code":"","employment_type":"Full-time","telecommuting":true,"department":"Open Source","url":"https://apply.workable.com/j/81B46579FE","shortlink":"https://apply.workable.com/j/81B46579FE","application_url":"https://apply.workable.com/j/81B46579FE/apply","published_on":"2026-05-29","created_at":"2026-05-29","country":"France","city":"Paris","state":"Île-de-France","locations":[{"country":"France","countryCode":"FR","city":"Paris","region":"Île-de-France","hidden":false}],"description":"<p>Build open tools.</p>"},
{"title":"Office Manager","shortcode":"19A136F8E2","code":"","employment_type":"Full-time","telecommuting":false,"department":"Operations","url":"https://apply.workable.com/j/19A136F8E2","application_url":"https://apply.workable.com/j/19A136F8E2/apply","published_on":"2026-05-29","country":"United States","city":"New York","state":"New York","description":"<p>Run the office.</p>"}]}`

func TestWorkableLiveBoardJobsPassTheCompanyCheck(t *testing.T) {
	board := "https://apply.workable.com/examplerobotics/"
	now := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	got := FormatATSResponse(board, workableLiveBoard, board, nil, now)
	if got == nil || len(got.Jobs) != 2 {
		t.Fatalf("got %+v", got)
	}
	if want := "https://apply.workable.com/examplerobotics/j/81B46579FE/"; got.Jobs[0].URL != want {
		t.Fatalf("URL = %q, want %q", got.Jobs[0].URL, want)
	}
	if want := "https://apply.workable.com/examplerobotics/j/81B46579FE/apply/"; got.Jobs[0].ApplyURL != want {
		t.Fatalf("ApplyURL = %q, want %q", got.Jobs[0].ApplyURL, want)
	}
	for name, p := range map[string]FilterAndRankParams{
		"board link": {AllowedBoardPrefixes: []string{"https://apply.workable.com/examplerobotics"}},
		"board slug": {AllowedCompanyTokens: []string{"examplerobotics"}},
	} {
		p.Collected, p.Query, p.HasCompanyOrDomainScope, p.NowMs = got.Jobs, "engineer", true, now.UnixMilli()
		res := FilterAndRankJobs(p)
		if len(res.FinalIndices) != 1 || res.FinalIndices[0].Index != 0 {
			t.Errorf("%s: got %+v, want only the engineer", name, res)
		}
	}
	other := FilterAndRankJobs(FilterAndRankParams{Collected: got.Jobs, Query: "engineer", HasCompanyOrDomainScope: true,
		AllowedCompanyTokens: []string{"othercompany"}, NowMs: now.UnixMilli()})
	if len(other.FinalIndices) != 0 {
		t.Errorf("another company's filter accepted the jobs: %+v", other)
	}
}

func TestWorkableShortLinkIsNotABoard(t *testing.T) {
	if info := ClassifyFullBoardKey("https://apply.workable.com/j/81B46579FE"); info != nil {
		t.Fatalf("a short link names no organisation, got %+v", info)
	}
	if info := ClassifyFullBoardKey("https://apply.workable.com/examplerobotics/"); info == nil || !info.IsBoard {
		t.Fatalf("board not recognised: %+v", info)
	}
}

func TestJSONRecordChunksKeepWorkableAndGreenhouseFields(t *testing.T) {
	got := ChunkJSONRecords(ChunkJSONRecordsParams{RawBody: workableLiveBoard, ContentType: "application/json",
		URL: "https://apply.workable.com/api/v1/widget/accounts/examplerobotics?details=true"})
	if got == nil || len(got.Chunks) != 2 {
		t.Fatalf("got %+v", got)
	}
	if got.Chunks[0].RecordID != "81B46579FE" {
		t.Errorf("RecordID = %q", got.Chunks[0].RecordID)
	}
	for _, want := range []string{"**city**: Paris", "**country**: France", "**employment_type**: Full-time",
		"**published_on**: 2026-05-29", "**url**: https://apply.workable.com/j/81B46579FE",
		"**application_url**: https://apply.workable.com/j/81B46579FE/apply", "Build open tools."} {
		if !strings.Contains(got.Chunks[0].Text, want) {
			t.Errorf("missing %q in:\n%s", want, got.Chunks[0].Text)
		}
	}
	gh := ChunkJSONRecords(ChunkJSONRecordsParams{ContentType: "application/json", URL: "https://boards-api.greenhouse.io/v1/boards/acme/jobs",
		RawBody: `{"jobs":[{"id":7,"title":"Designer","absolute_url":"https://job-boards.greenhouse.io/acme/jobs/7","location":{"name":"Berlin"},"content":"<p>Hi</p>"}]}`})
	if gh == nil || !strings.Contains(gh.Chunks[0].Text, "**location**: Berlin") {
		t.Fatalf("Greenhouse location missing: %+v", gh)
	}
}
