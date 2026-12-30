package hub

import (
	"net/http"
	"testing"
)

func TestArtifactFormatQueryPreservesNaturalAndRawFormats(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	mdID := rte.handler.persistArtifact(t.Context(), "# Hello\n\nBody text", "owner", "public")

	recJSON, outJSON := doJSONReq(t, rte.handler, http.MethodGet, "/v1/artifacts/"+mdID+"?format=json&offset=0&limit=50", nil, nil, nil)
	if recJSON.Code != http.StatusOK {
		t.Fatalf("GET ?format=json failed: code=%d body=%+v", recJSON.Code, outJSON)
	}
	if outJSON["format"] != "markdown" {
		t.Fatalf("expected ?format=json to preserve natural format \"markdown\", got %#v", outJSON["format"])
	}

	recRaw, outRaw := doJSONReq(t, rte.handler, http.MethodGet, "/v1/artifacts/"+mdID+"?format=raw&offset=0&limit=50", nil, nil, nil)
	if recRaw.Code != http.StatusOK || outRaw["format"] != "raw" {
		t.Fatalf("expected ?format=raw to return format \"raw\", got code=%d body=%+v", recRaw.Code, outRaw)
	}

	recContentRaw, outContentRaw := doJSONReq(t, rte.handler, http.MethodGet, "/v1/artifacts/"+mdID+"?content=raw&format=json&offset=0&limit=50", nil, nil, nil)
	if recContentRaw.Code != http.StatusOK || outContentRaw["format"] != "raw" {
		t.Fatalf("expected ?content=raw&format=json to return format \"raw\", got code=%d body=%+v", recContentRaw.Code, outContentRaw)
	}
}
