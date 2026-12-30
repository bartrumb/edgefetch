package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/fetchtool"
	"github.com/bartrumb/edgefetch/v2/internal/mcpserver"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// fetchPagesForMCP runs fetch_url or fetch_batch.
func (h *RouteHandler) fetchPagesForMCP(
	ctx context.Context, span *otel.ActiveSpan, batch bool, args map[string]any, hdr http.Header, p AuthPrincipal,
) mcpToolReply {
	started := time.Now()
	owner := p.EffectiveOwnerID()
	plan := fetchtool.NewPlan(fetchtool.Call{
		Batch: batch, Args: args, Caller: owner, Private: owner != "owner", Allow: h.allowURL,
		SelfHost: hostOfURL(firstNonEmpty(h.deps.PublicOrigin, h.getenv("EDGEFETCH_PUBLIC_ORIGIN"))),
	}, time.Now())
	if plan.Problem != "" {
		return mcpToolReply{outcome: mcpserver.Outcome{Failed: true, Text: &plan.Problem}}
	}
	if plan.Answer != nil {
		ans := cloneMap(plan.Answer)
		if ans["durationMs"] == nil {
			ans["durationMs"] = time.Since(started).Milliseconds()
		}
		return mcpToolReply{outcome: mcpserver.Outcome{Failed: plan.IsError}, body: ans}
	}
	if h.deps.DispatchFetch == nil {
		return mcpReply(http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "hub_unavailable"})
	}
	rep, via, status, err := h.deps.DispatchFetch(
		withSetOwner(ctx, owner), fetchCallFor(plan), plan.Target, plan.Site, hdr)
	if err != nil {
		return mcpToolReply{
			outcome: mcpserver.Outcome{Failed: true},
			body:    map[string]any{"ok": false, "status": status, "error": err.Error(), "durationMs": time.Since(started).Milliseconds()},
		}
	}
	reply, failed := fetchAnswer(plan, rep, status, h.storeHiddenText(ctx, owner, plan, rep.Results))
	reply["via"] = via
	reply["durationMs"] = max(rep.DurationMs, time.Since(started).Milliseconds())
	noteRobotsBypass(span, rep.Trace)
	return mcpToolReply{outcome: mcpserver.Outcome{Failed: failed}, body: reply}
}

func fetchCallFor(plan fetchtool.Plan) crawl.FetchCall {
	call := crawl.FetchCall{MaxSeconds: plan.MaxSeconds}
	convertJSON(plan.Options, &call.Options)
	convertJSON(plan.Requests, &call.Requests)
	for i := range call.Requests {
		call.Requests[i].StoreLarge = true
	}
	return call
}

// storeHiddenText stores each text or base64 binary body that the reply leaves out or cuts, so that the client can page
// through it. It returns the artifact IDs, by the index of the result.
func (h *RouteHandler) storeHiddenText(ctx context.Context, owner string, plan fetchtool.Plan, results []crawl.Result) map[int]string {
	ids := map[int]string{}
	for i, r := range results {
		shown := plan.IncludeBody && len(r.Body) <= plan.InlineChars
		if shown || r.Body == "" || r.Truncated || r.Outcome != classify.OutcomeOK || r.ArtifactSet != nil {
			continue
		}
		if r.BodyEncoding == "base64" {
			if h.deps.PersistRawArtifact == nil {
				continue
			}
			vis := "public"
			if owner != "owner" {
				vis = "private"
			}
			if id, err := h.deps.PersistRawArtifact(ctx, r.Body, owner, vis); err == nil && id != "" {
				ids[i] = id
			}
			continue
		}
		if h.deps.StoreText == nil {
			continue
		}
		if id, err := h.deps.StoreText(ctx, owner, r.ContentType, r.Body); err == nil {
			ids[i] = id
		}
	}
	return ids
}

// fetchAnswer is the reply of a node as the client reads it. stored holds the IDs from storeHiddenText.
func fetchAnswer(plan fetchtool.Plan, rep crawl.FetchReply, status int, stored map[int]string) (answer map[string]any, failed bool) {
	views := make([]fetchtool.Result, len(rep.Results))
	results := make([]map[string]any, len(rep.Results))
	for i, r := range rep.Results {
		body := r.Body
		r.Body = ""
		convertJSON(r, &results[i])
		convertJSON(r, &views[i])
		if body != "" {
			results[i]["body"] = body
		}
		views[i].BodyLength = len(body)
		views[i].Artifact.BlobSHA256 = stored[i] // read_artifact does not open the upload of a node
		if r.ArtifactSet != nil {
			views[i].ArtifactSet.Chars = r.ArtifactSet.Bytes // offsets of this hub count bytes
		}
		if (r.Outcome != classify.OutcomeOK || r.Status == http.StatusForbidden) && r.BodyEncoding != "base64" {
			views[i].Body = truncateUTF8(body, plan.ErrorPageChars)
		}
	}
	var summary map[string]any
	convertJSON(rep.Summary, &summary)
	reply := plan.Finish(status, views, summary, time.Now())
	for i, changes := range reply.Changes {
		applyFetchChanges(results[i], changes, len(views[i].Body))
	}
	if !plan.Batch && len(results) == 1 && results[0]["nextCall"] != nil {
		reply.Fields["nextCall"] = results[0]["nextCall"]
	}
	for _, refused := range plan.Refused { // in ascending order
		at := min(refused.Index, len(results))
		results = append(results[:at], append([]map[string]any{refused.Result}, results[at:]...)...)
	}
	answer = reply.Fields
	answer["results"], answer["summary"], answer["durationMs"] = results, reply.Summary, rep.DurationMs
	if len(rep.Trace) > 0 {
		answer["trace"] = rep.Trace
	}
	return answer, reply.IsError
}

// applyFetchChanges sets the fields of a result that fetchtool changed. seen is how much of the body it was given.
func applyFetchChanges(result, changes map[string]any, seen int) {
	for field, value := range changes {
		if start, ok := value.(string); ok && field == "body" {
			whole, _ := result["body"].(string)
			value = start + whole[seen:]
		}
		if value == nil {
			delete(result, field)
		} else {
			result[field] = value
		}
	}
	body, shown := result["body"].(string)
	if next, ok := changes["nextOffset"].(int); ok && shown {
		body = truncateUTF8(body, next)
		result["body"], result["nextOffset"] = body, len(body)
		if nc, ok := result["nextCall"].(map[string]any); ok {
			if ncArgs, ok := nc["arguments"].(map[string]any); ok {
				ncArgs["offset"] = len(body)
			}
		}
	}
}

// convertJSON copies from to the fields of the same JSON names in to.
func convertJSON(from, to any) {
	if raw, err := json.Marshal(from); err == nil {
		_ = json.Unmarshal(raw, to)
	}
}
