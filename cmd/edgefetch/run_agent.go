package main

import (
	"context"
	"log/slog"
	"net/http"
	"runtime"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// runAgentOnly runs a node that only dials out to its hubs and opens no port.
func runAgentOnly(ctx context.Context, args []string, deps mainDeps, hubTr *http.Transport, log *slog.Logger) int {
	cfg, err := agent.LoadConfigFrom(deps.haPath, withMaxJobsFlag(args, deps.getenv))
	if err != nil {
		log.Error("agent_config", slog.String("error", err.Error()))
		return 2
	}
	if err := deps.lockDownSecrets(deps.haPath); err != nil {
		log.Error("agent_lockdown_secrets", slog.String("error", err.Error()))
		return 2
	}
	if err := deps.dropRoot(); err != nil {
		log.Error("agent_drop_privileges", slog.String("error", err.Error()))
		return 2
	}
	if err := deps.verifySecretsUnreadable(deps.haPath); err != nil {
		log.Error("secrets_readable_after_drop_root", slog.String("error", err.Error()))
		return 2
	}

	allowPrivate := shouldAllowPrivateOrigin(args, deps.getenv)
	egressProxy, err := resolveEgressProxy(flagValue(args, proxyFlagPrefix), deps.getenv)
	if err != nil {
		log.Error("egress_proxy_config", slog.String("error", err.Error()))
		return 2
	}
	allow, crawlTr := newAgentCrawlPolicy(allowPrivate, cfg.AllowedHosts, cfg.HubURLs, 90*time.Second, 4)
	configureOriginHTTPProtocol(crawlTr, originHTTP2Enabled(deps.getenv))
	applyEgressProxy(crawlTr, egressProxy, allowPrivate, cfg.HubURLs)
	siteLog := log.With(slog.String("site", cfg.SiteID))
	siteLog.Info("agent_startup",
		slog.Int("controllers", len(cfg.HubURLs)),
		slog.Int("max_jobs", cfg.MaxJobs),
		slog.Bool("allow_private", allowPrivate),
		slog.String("egress_proxy", egressProxyLabel(egressProxy)),
		slog.String("token", agent.TokenHint(cfg.AgentToken)),
		slog.Int("gomaxprocs", runtime.GOMAXPROCS(0)),
		slog.String("go", runtime.Version()))
	crawler := crawl.NewCrawler(crawlTr, allow, cfg.UserAgent, siteLog)
	defer func() { _ = crawler.Close() }()
	attachBrowserEgress(crawler, egressProxy)
	crawler.SetRobotsBypassHosts(mcpfed.NormalizeRobotsBypassHosts(cfg.RobotsBypassHosts))
	crawler.SetAllowNoSandboxBrowser(cfg.AllowNoSandboxBrowser)
	crawler.SetOtelExporter(otel.NewExporterFromEnv(deps.getenv, "edgefetch-agent-"+cfg.SiteID, agent.Version, hubTr))
	if _, err := configureCrawlerBotAuth(crawler, cfg.HubURLs, deps.getenv, siteLog); err != nil {
		return 2
	}
	warmCtx, cancelWarm := context.WithTimeout(ctx, 6*time.Second)
	_ = crawler.WarmUp(warmCtx)
	cancelWarm()

	relayOpts := agent.RuntimeOpts{HubRelay: newLocalHubRelay(crawler, allow, siteLog)}
	if err := deps.runAgent(ctx, cfg, crawler, allow, hubTr, siteLog, relayOpts); err != nil {
		log.Error("agent_stopped", slog.String("error", err.Error()))
		return 1
	}
	return 0
}
