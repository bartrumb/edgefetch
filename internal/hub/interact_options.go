package hub

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const defaultInteractSelectorWaitMs = 5_000

var reTranscriptHeading = regexp.MustCompile(`(?im)^#{2,3}\s*Transcript\b`)

// interactPageRequest is the page request an interact call makes, with the output and wait options of its payload.
func interactPageRequest(payload map[string]any) ScrapeRequest {
	opts := map[string]any{}
	for _, k := range []string{"formats", "blockTrackers", "waitForMs", "waitSelector", "visibility", "target", "ephemeral"} {
		if v, ok := payload[k]; ok {
			opts[k] = v
		}
	}
	var req ScrapeRequest
	raw, _ := json.Marshal(opts)
	_ = json.Unmarshal(raw, &req) // an option of the wrong type is ignored, the others are read
	req.WaitForMs = min(15_000, max(0, req.WaitForMs))
	if n := intField(payload["maxChars"], 0, 0, 500_000); n > 0 {
		req.MaxChars = max(100, n)
	}
	req.offset = intField(payload["offset"], 0, 0, 1<<30)
	req.RenderMode, req.skipRouteSpan = "always", true
	return req
}

// settle adds the wait options as a last action. The browser applies them only after it opens a URL, so without this
// they would do nothing for a resumed session, or after the caller's actions.
func (req ScrapeRequest) settle(actions []browser.InteractAction, resumed bool) []browser.InteractAction {
	wait := browser.InteractAction{Type: "wait", Selector: req.options().waitSelector, WaitMs: req.WaitForMs}
	if (len(actions) == 0 && !resumed) || (wait.Selector == "" && wait.WaitMs <= 0) || len(actions) >= browser.MaxInteractActions {
		return actions
	}
	if wait.WaitMs <= 0 {
		wait.WaitMs = defaultInteractSelectorWaitMs
	}
	return append(append([]browser.InteractAction(nil), actions...), wait)
}

// addTranscript adds the captions shown on a video page to the Markdown, and on their own for the transcript format.
func addTranscript(out map[string]any, rawHTML string, opts scrapeOptions) {
	wanted := opts.wants("transcript")
	if !wanted && !opts.wants("markdown") {
		return
	}
	transcript := strings.TrimSpace(extract.ExtractYouTubeTranscriptFromHTML(rawHTML))
	if md := strField(out["markdown"]); transcript != "" && !reTranscriptHeading.MatchString(md) {
		out["markdown"] = strings.TrimSpace(md + "\n\n## Transcript\n\n" + transcript)
	}
	if !wanted {
		return
	}
	out["transcript"] = nil
	if transcript != "" {
		out["transcript"] = transcript
	} else {
		out["formatWarnings"] = map[string]any{"transcript": "No captions found on the page. The Markdown holds its text."}
	}
}

func isYouTubeURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "youtu.be" || host == "youtube.com" || strings.HasSuffix(host, ".youtube.com")
}
