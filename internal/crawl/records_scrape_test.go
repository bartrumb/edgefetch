package crawl

import (
	"context"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

const testListPageHTML = `<!doctype html>
<html><body><main><ul class="catalog-grid">
  <li class="product-card"><a href="/items/alpha">Alpha Frame</a><span class="price">$1,250</span><p>Lightweight aluminum touring chassis with rack mounts.</p></li>
  <li class="product-card"><a href="/items/bravo">Bravo Fork</a><span class="price">$340</span><p>Tapered carbon fork with internal dynamo routing.</p></li>
  <li class="product-card"><a href="/items/charlie">Charlie Wheelset</a><span class="price">$620</span><p>Hand-built 32-spoke tubeless wheelset for gravel roads.</p></li>
  <li class="product-card"><a href="/items/delta">Delta Crankset</a><span class="price">$290</span><p>Forged alloy two-piece crankset with 46/30T chainrings.</p></li>
</ul></main></body></html>`

func TestEnrichResultExtractsListRecordsWhenRequested(t *testing.T) {
	c := &Crawler{}
	f := false

	withRecords := Result{
		URL:         "https://catalog.example/items",
		FinalURL:    "https://catalog.example/items",
		Status:      200,
		Outcome:     classify.OutcomeOK,
		ContentType: "text/html; charset=utf-8",
	}
	c.enrichResult(context.Background(), Request{
		URL:          "https://catalog.example/items",
		Kind:         classify.KindPage,
		Formats:      []string{"records"},
		DiscoverLlms: &f,
	}, Options{DiscoverLlms: &f}, []byte(testListPageHTML), &withRecords)
	if len(withRecords.Records) != 4 {
		t.Fatalf("expected 4 extracted records when formats=[\"records\"], got %d", len(withRecords.Records))
	}
	if withRecords.Records[0]["title"] != "Alpha Frame" || withRecords.Records[0]["url"] != "https://catalog.example/items/alpha" {
		t.Fatalf("unexpected first record: %+v", withRecords.Records[0])
	}

	withoutRecords := Result{
		URL:         "https://catalog.example/items",
		FinalURL:    "https://catalog.example/items",
		Status:      200,
		Outcome:     classify.OutcomeOK,
		ContentType: "text/html; charset=utf-8",
	}
	c.enrichResult(context.Background(), Request{
		URL:          "https://catalog.example/items",
		Kind:         classify.KindScrape,
		Formats:      []string{"markdown"},
		DiscoverLlms: &f,
	}, Options{DiscoverLlms: &f}, []byte(testListPageHTML), &withoutRecords)
	if len(withoutRecords.Records) != 0 {
		t.Fatalf("expected generic list records to stay empty when not requested, got %d", len(withoutRecords.Records))
	}

	presetAdapter := Result{
		URL:         "https://catalog.example/items",
		FinalURL:    "https://catalog.example/items",
		Status:      200,
		Outcome:     classify.OutcomeOK,
		ContentType: "text/html; charset=utf-8",
		Records:     []map[string]any{{"title": "Adapter Item"}},
	}
	c.enrichResult(context.Background(), Request{
		URL:          "https://catalog.example/items",
		Kind:         classify.KindScrape,
		Formats:      []string{"markdown", "records"},
		DiscoverLlms: &f,
	}, Options{DiscoverLlms: &f}, []byte(testListPageHTML), &presetAdapter)
	if len(presetAdapter.Records) != 1 || presetAdapter.Records[0]["title"] != "Adapter Item" {
		t.Fatalf("expected existing adapter records to take precedence, got %+v", presetAdapter.Records)
	}
}
