package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/inlinebody"
	"github.com/bartrumb/edgefetch/v2/internal/noderequest"
	"github.com/bartrumb/edgefetch/v2/internal/uploadclaim"
)

// handleNodeRequestRPC serves what passes between the hub and its nodes: requests, uploads and stored bodies.
func handleNodeRequestRPC(op string, payload json.RawMessage) (any, bool, error) {
	read := func(p any) error { return json.Unmarshal(payload, p) }
	switch op {
	case "node_request":
		var p struct {
			Payload map[string]any     `json:"payload"`
			Caller  noderequest.Caller `json:"caller"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return noderequest.Read(p.Payload, p.Caller), true, nil
	case "scrape_open": // a scrape by a node or by a server that the caller connected
		var p struct {
			Payload        map[string]any `json:"payload"`
			UserID         string         `json:"userId"`
			MayCallServers bool           `json:"mayCallServers"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return noderequest.OpenScrape(p.Payload, p.UserID, p.MayCallServers), true, nil
	case "node_missing":
		var p struct {
			noderequest.Plan
			TooLarge bool `json:"tooLarge"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		if p.TooLarge {
			return noderequest.TooLargeRefusal, true, nil
		}
		return p.Plan.NoNode(), true, nil
	case "node_shape_reply":
		var p noderequest.ShapeReplyInput
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return noderequest.ShapeReply(p), true, nil
	case "node_official_api_filter":
		var p noderequest.OfficialAPIFilterInput
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return noderequest.ResolveOfficialAPIRefusals(p), true, nil
	case "node_page_plan":
		var p noderequest.HubPageInput
		if err := read(&p); err != nil {
			return nil, true, err
		}
		out, err := noderequest.PlanHubPage(p)
		return out, true, err
	case "node_page_llm_json":
		var p struct {
			Data        any   `json:"data"`
			Warnings    []any `json:"warnings"`
			HasWarnings bool  `json:"hasWarnings"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return noderequest.FinishHubLLMJSON(p.Data, p.Warnings, p.HasWarnings), true, nil
	case "node_page_index_check":
		var p struct {
			HasMarkdown  bool   `json:"hasMarkdown"`
			ContentState string `json:"contentState"`
			Owner        string `json:"owner"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return noderequest.CheckIndexPage(p.HasMarkdown, p.ContentState, p.Owner), true, nil
	case "node_page_index_ids":
		var p struct {
			Owner          string `json:"owner"`
			URL            string `json:"url"`
			Title          string `json:"title"`
			MarkdownSHA256 string `json:"markdownSha256"`
			URLSHA256      string `json:"urlSha256"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return noderequest.FormatIndexPageIDs(p.Owner, p.URL, p.Title, p.MarkdownSHA256, p.URLSHA256), true, nil
	case "node_screenshots_check":
		var p struct {
			Action              string                   `json:"action"` // "check" or "attach"
			Base64Len           int                      `json:"base64Len"`
			DecodedLen          int                      `json:"decodedLen"`
			Magic               []int                    `json:"magic"`
			MainShot            *noderequest.StoredShot  `json:"mainShot"`
			ExpectedActionCount int                      `json:"expectedActionCount"`
			ActionShots         []noderequest.StoredShot `json:"actionShots"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		if p.Action == "attach" {
			return map[string]any{"fields": noderequest.AttachScreenshots(p.MainShot, p.ExpectedActionCount, p.ActionShots)}, true, nil
		}
		return noderequest.CheckScreenshot(p.Base64Len, p.DecodedLen, p.Magic), true, nil
	case "node_search_mode":
		var p struct {
			Configured []string `json:"configured"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return map[string]any{"mode": noderequest.SearchMode(p.Configured)}, true, nil
	case "page_indexable":
		var p struct {
			State string `json:"state"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return map[string]any{"isPage": classify.IsPage(p.State)}, true, nil
	case "upload_claim":
		var p struct {
			Headers    map[string]string `json:"headers"`
			BlobSHA256 *string           `json:"blobSha256"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		var (
			claim   uploadclaim.Claim
			refusal *uploadclaim.Refusal
		)
		if p.BlobSHA256 != nil {
			claim, refusal = uploadclaim.ReadWithBlob(*p.BlobSHA256, func(name string) string { return p.Headers[name] })
		} else {
			claim, refusal = uploadclaim.Read(func(name string) string { return p.Headers[name] })
		}
		return map[string]any{"claim": claim, "refusal": refusal}, true, nil
	case "upload_copy_plan":
		var p uploadclaim.CopyPlanInput
		if err := read(&p); err != nil {
			return nil, true, err
		}
		plan, err := uploadclaim.PlanCopy(p)
		return plan, true, err
	case "upload_put_error":
		var p struct {
			Message string `json:"message"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return uploadclaim.ClassifyPutError(p.Message), true, nil
	case "inline_bodies":
		var p struct {
			Results      []inlinebody.Result `json:"results"`
			BudgetBytes  float64             `json:"budgetBytes"`
			PerItemBytes float64             `json:"perItemBytes"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		load, omitted, left := inlinebody.PlanHydrate(p.Results, max(0, clampInt32(p.BudgetBytes)), max(0, clampInt32(p.PerItemBytes)))
		return map[string]any{"load": load, "omitted": omitted, "left": left}, true, nil
	case "inline_bodies_store":
		var p struct {
			Candidates []inlinebody.StoreCandidate `json:"candidates"`
			Retention  string                      `json:"retention"`
			HasTenant  bool                        `json:"hasTenant"`
			KeepBodies bool                        `json:"keepBodies"`
		}
		if err := read(&p); err != nil {
			return nil, true, err
		}
		return inlinebody.PlanStore(p.Candidates, p.Retention, p.HasTenant, p.KeepBodies), true, nil
	}
	return nil, false, nil
}
