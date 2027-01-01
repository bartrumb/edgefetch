package crawl

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

// The browser asks Renderer.CheckRobots for every request of a page. While another request to the same host waits out
// its pacing delay with the host's turn held, the answer for rules that are already cached must still come.
func TestRendererRobotsCheckAnswersFromCacheWhileHostIsBusy(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c := NewCrawler(http.DefaultTransport, func(*url.URL) error { return nil }, "EdgeFetch/1.0", log)
	const host = "shop.example"
	hs := c.hostStateFor(host)
	entry := politeness.ParseRobotsTxt("User-agent: *\nDisallow: /private/\n", politeness.CanonicalProductToken("EdgeFetch/1.0"), time.Now().Add(time.Hour))
	entry.Origin = "https://shop.example/robots.txt"
	hs.SetRobots(time.Now(), entry, 0)

	// The host's turn is taken and never given back during the checks.
	if err := hs.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer hs.Release()

	// A context that is already done: any wait for the host's turn fails at once, with no clock in the test.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.renderer.CheckRobots(ctx, "https://shop.example/assets/app.js"); err != nil {
		t.Errorf("allowed URL with cached rules: %v", err)
	}
	err := c.renderer.CheckRobots(ctx, "https://shop.example/private/data.json")
	if err == nil || !strings.Contains(err.Error(), "robots.txt disallowed /private/data.json") {
		t.Errorf("disallowed URL with cached rules: %v", err)
	}
	// Rules for another origin of the host are not cached, so fetching them still waits for the host's turn.
	if err := c.renderer.CheckRobots(ctx, "http://shop.example/assets/app.js"); err == nil {
		t.Error("a robots.txt fetch went ahead without the host's turn")
	}
}
