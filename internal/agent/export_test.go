package agent

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func handleDispatch(
	parentCtx context.Context,
	cfg Config,
	crawler *crawl.Crawler,
	allow func(*url.URL) error,
	replyClient *http.Client,
	baseLog *slog.Logger,
	shutdownDrain time.Duration,
	msg controlMessage,
) {
	handleDispatchWithOpts(parentCtx, cfg, crawler, allow, replyClient, baseLog, RuntimeOpts{
		ShutdownDrain: shutdownDrain,
	}.withDefaults(), msg)
}

func handleDispatchWithOpts(
	parentCtx context.Context,
	cfg Config,
	crawler *crawl.Crawler,
	allow func(*url.URL) error,
	replyClient *http.Client,
	baseLog *slog.Logger,
	rtOpts RuntimeOpts,
	msg controlMessage,
) {
	handleQueuedDispatch(parentCtx, cfg, crawler, allow, replyClient, baseLog, rtOpts, msg, nil, nil)
}

// LoadConfig loads `/data/options.json` (when present) and overlays `EDGEFETCH_*` (or `CRAWLER_*`) environment variables.
func LoadConfig(optionsPath string) (Config, error) {
	return LoadConfigFrom(optionsPath, os.Getenv)
}
