package hub

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubstore"
)

func TestV2912ScrapeHTMLFormatsRawArtifactAndExactContinuation(t *testing.T) {
	// Multilingual HTML (non-ASCII UTF-8 French/Russian/emoji) reproducing example.com HTML truncation.
	fullHTML := `<html lang="en"><body><main><p lang="fr">Il ne s’agit pas d’un service ; son utilisation à des fins de test ou de surveillance est à éviter.</p><p lang="ru">Этот домен предназначен для использования в иллюстративных примерах.</p><p>Tail ✅</p></main></body></html>`

	newHandler := func(store *hubstore.Store) *RouteHandler {
		deps := RouteDeps{
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				return crawl.FetchReply{Results: []crawl.Result{{
					ID:          "scrape-1",
					URL:         call.Requests[0].URL,
					FinalURL:    call.Requests[0].URL,
					Status:      200,
					Outcome:     classify.OutcomeOK,
					ContentType: "text/html; charset=utf-8",
					Body:        fullHTML,
				}}}, "agent:node-1", http.StatusOK, nil
			},
		}
		if store != nil {
			deps.PersistRawArtifact = func(_ context.Context, raw, ownerID, visibility string) (string, error) {
				isPriv := visibility == "private" || (ownerID != "" && ownerID != "owner")
				id, _, err := store.PersistRawArtifact(firstNonEmpty(ownerID, "owner"), "", "", raw, isPriv)
				return id, err
			}
			deps.ReadArtifactPage = func(_ context.Context, req ArtifactSliceRequest) (*ArtifactSlicePage, int, string, error) {
				pg, st, code := store.ReadArtifactPage(firstNonEmpty(req.OwnerID, "owner"), req.CallerIsOwner, req.ArtifactID, req.Offset, req.Limit)
				if st != http.StatusOK || pg == nil {
					return nil, st, code, nil
				}
				content, _ := pg["content"].(string)
				totalChars, _ := pg["totalChars"].(int)
				hasMore, _ := pg["hasMore"].(bool)
				offVal, _ := pg["offset"].(int)
				storedFmt, _ := pg["format"].(string)
				fmtOut := firstNonEmpty(req.Format, storedFmt, "markdown")
				var reqFmt, fmtFallback string
				if storedFmt == "raw" {
					fmtOut = "raw"
					if req.Format == "markdown" {
						reqFmt = "markdown"
						fmtFallback = "raw_no_derived_markdown"
					}
				}
				var nextPtr *int
				if hasMore {
					if nxt, ok := pg["nextOffset"].(int); ok {
						n := nxt
						nextPtr = &n
					}
				}
				return &ArtifactSlicePage{
					ArtifactID: req.ArtifactID, Content: content, Format: fmtOut, RequestedFormat: reqFmt, FormatFallback: fmtFallback,
					TotalChars: totalChars, ReturnedChars: len(content), Offset: offVal, Truncated: hasMore, NextOffset: nextPtr,
				}, http.StatusOK, "", nil
			}
			deps.OpenArtifactText = func(_ context.Context, req ArtifactSliceRequest) (*ArtifactDocument, int, string) {
				art, st, code := store.OpenArtifactText(firstNonEmpty(req.OwnerID, "owner"), req.CallerIsOwner, req.ArtifactID)
				if art == nil {
					return nil, st, code
				}
				return &ArtifactDocument{Text: art.Text, Raw: art.Raw, Slice: art.Slice}, st, ""
			}
		}
		return NewRouteHandler(deps)
	}

	diskStore, err := hubstore.NewStore(t.TempDir(), 0)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	for _, tc := range []struct {
		name string
		h    *RouteHandler
	}{
		{"memory", newHandler(nil)},
		{"hubstore", newHandler(diskStore)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			out, _, status := tc.h.ExecuteScrape(ctx, ScrapeRequest{
				URL:      "https://example.com/",
				Formats:  []any{"html"},
				MaxChars: 80,
			}, http.Header{}, "owner")
			if status != http.StatusOK || out["ok"] != true {
				t.Fatalf("unexpected scrape result: status=%d body=%+v", status, out)
			}
			// Must NOT leak unrequested markdown or rawHtml artifact/count fields.
			for _, forbidden := range []string{"markdown", "markdownArtifactId", "truncated", "nextOffset", "remainingChars", "rawHtml", "rawHtmlArtifactId", "rawHtmlTotalChars"} {
				if _, present := out[forbidden]; present {
					t.Fatalf("formats:[html] must not emit %q, got %+v", forbidden, out)
				}
			}
			if out["htmlTruncated"] != true {
				t.Fatalf("expected htmlTruncated:true, got %+v", out)
			}
			artID := strField(out["htmlArtifactId"])
			if len(artID) != 64 || strings.HasPrefix(artID, "md:") {
				t.Fatalf("expected 64-hex raw htmlArtifactId (no md: prefix), got %q", artID)
			}
			nc, _ := out["nextCall"].(map[string]any)
			ncArgs, _ := nc["arguments"].(map[string]any)
			if nc == nil || nc["tool"] != "read_artifact" || ncArgs["artifactId"] != artID || ncArgs["format"] != "raw" {
				t.Fatalf("expected nextCall pointing to htmlArtifactId with format=raw, got %+v", nc)
			}
			off, _ := ncArgs["offset"].(int)
			prefix := strField(out["html"])
			if off != len(prefix) {
				t.Fatalf("expected byte offset %d == len(prefix) %d", off, len(prefix))
			}

			// Read continuation with format omitted and format="raw" -> must return verbatim unescaped HTML!
			for _, reqFmt := range []string{"", "raw"} {
				pg, st, code := tc.h.readArtifact(ctx, ArtifactSliceRequest{
					ArtifactID: artID, OwnerID: "owner", CallerIsOwner: true, Format: reqFmt, Offset: off, Limit: 4096,
				})
				if st != http.StatusOK || code != "" || pg == nil {
					t.Fatalf("readArtifact(format=%q) failed: status=%d code=%q", reqFmt, st, code)
				}
				if pg.Format != "raw" {
					t.Fatalf("readArtifact(format=%q) returned format=%q, want raw", reqFmt, pg.Format)
				}
				if strings.Contains(pg.Content, "&lt;") {
					t.Fatalf("HTML continuation was HTML-escaped (&lt;): %q", pg.Content)
				}
				if combined := prefix + pg.Content; combined != fullHTML {
					t.Fatalf("seam mismatch:\n got: %q\nwant: %q", combined, fullHTML)
				}
			}

			// Requesting format="markdown" on a raw HTML artifact reports honest formatFallback.
			pgMd, stMd, _ := tc.h.readArtifact(ctx, ArtifactSliceRequest{
				ArtifactID: artID, OwnerID: "owner", CallerIsOwner: true, Format: "markdown", Offset: off, Limit: 4096,
			})
			if stMd != http.StatusOK || pgMd == nil || pgMd.Format != "raw" || pgMd.FormatFallback != "raw_no_derived_markdown" {
				t.Fatalf("expected formatFallback=raw_no_derived_markdown for format=markdown on raw artifact, got %+v", pgMd)
			}

			// search_artifact with omitted format reports format:"raw" on raw HTML artifacts.
			sRes, sErr := tc.h.searchArtifact(ctx, ArtifactSliceRequest{
				ArtifactID: artID, OwnerID: "owner", CallerIsOwner: true,
			}, map[string]any{"text": `<p lang="ru">`}, 4096)
			if sErr != nil || sRes == nil || sRes.Format != "raw" || sRes.TotalMatches != 1 {
				t.Fatalf("searchArtifact on raw HTML expected format=raw totalMatches=1, got res=%+v err=%+v", sRes, sErr)
			}

			// formats:["rawHtml"] must NOT leak htmlArtifactId/htmlTotalChars and must point nextCall to rawHtmlArtifactId.
			outRaw, _, stRaw := tc.h.ExecuteScrape(ctx, ScrapeRequest{
				URL: "https://example.com/", Formats: []any{"rawHtml"}, MaxChars: 80,
			}, http.Header{}, "owner")
			if stRaw != http.StatusOK || outRaw["html"] != nil || outRaw["htmlArtifactId"] != nil || outRaw["htmlTotalChars"] != nil {
				t.Fatalf("formats:[rawHtml] leaked html fields: %+v", outRaw)
			}
			rawID := strField(outRaw["rawHtmlArtifactId"])
			rawNC, _ := outRaw["nextCall"].(map[string]any)
			rawNCArgs, _ := rawNC["arguments"].(map[string]any)
			if len(rawID) != 64 || rawNC == nil || rawNCArgs["artifactId"] != rawID || rawNCArgs["format"] != "raw" {
				t.Fatalf("formats:[rawHtml] expected nextCall pointing to 64-hex rawHtmlArtifactId, got id=%q nextCall=%+v", rawID, rawNC)
			}

			// formats:["html", "rawHtml"] deduplicates via rawHtmlSameAsHtml:true without redundant rawHtmlArtifactId.
			outBoth, _, stBoth := tc.h.ExecuteScrape(ctx, ScrapeRequest{
				URL: "https://example.com/", Formats: []any{"html", "rawHtml"}, MaxChars: 80,
			}, http.Header{}, "owner")
			if stBoth != http.StatusOK || outBoth["rawHtmlSameAsHtml"] != true || outBoth["rawHtml"] != nil || outBoth["rawHtmlArtifactId"] != nil || outBoth["rawHtmlTotalChars"] != nil || len(strField(outBoth["htmlArtifactId"])) != 64 {
				t.Fatalf("formats:[html,rawHtml] deduplication mismatch: %+v", outBoth)
			}
		})
	}
}
