package crawl

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

const robotsDowngradeReason = "robots_unreachable: robots.txt is only served over http (HTTPS-to-HTTP redirect downgrade is not permitted)"

// sameHostHTTPSUpgrade returns next over HTTPS when an HTTPS page redirects to plain HTTP on its own host and default
// port, else nil.
func sameHostHTTPSUpgrade(cur, next *url.URL) *url.URL {
	if cur.Scheme != "https" || next.Scheme != "http" || next.User != nil || !strings.EqualFold(cur.Hostname(), next.Hostname()) ||
		(next.Port() != "" && next.Port() != "80") || (cur.Port() != "" && cur.Port() != "443") {
		return nil
	}
	up := *next
	up.Scheme, up.Host = "https", cur.Host
	return &up
}

func isSyntheticRedirectBlockBody(status int, body []byte) bool {
	if status != http.StatusForbidden || len(body) == 0 || len(body) > 512 {
		return false
	}
	trimmed := strings.ToLower(strings.TrimSpace(string(body)))
	return strings.HasPrefix(trimmed, "forbidden redirect target:")
}

func parseRobotsCacheTTL(header http.Header) time.Duration {
	const (
		minTTL  = 60 * time.Second
		maxSecs = int64(politeness.RobotsCacheTTL / time.Second)
	)
	for _, rawVal := range header.Values("Cache-Control") {
		for _, dir := range strings.Split(rawVal, ",") {
			k, v, ok := strings.Cut(dir, "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(k), "max-age") {
				continue
			}
			v = strings.TrimSpace(v)
			if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
				v = strings.TrimSpace(v[1 : len(v)-1])
			}
			if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
				if secs < int64(minTTL/time.Second) {
					return minTTL
				}
				if secs >= maxSecs {
					return politeness.RobotsCacheTTL
				}
				return time.Duration(secs) * time.Second
			} else if errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(v, "-") {
				return politeness.RobotsCacheTTL
			}
		}
	}
	return politeness.RobotsCacheTTL
}

type robotsCheckResult struct {
	allowed          bool
	distressed       bool
	dnsNotFound      bool
	ssrfBlocked      bool
	ssrfAddressClass string
	fetched          bool
	reason           string
}

func (c *Crawler) checkRobots(ctx context.Context, hs *politeness.HostState, rawURL string) (allowed, distressed, fetched bool, reason string) {
	r := c.checkRobotsDetailed(ctx, hs, rawURL, c.userAgent)
	return r.allowed, r.distressed, r.fetched, r.reason
}

func (c *Crawler) checkRobotsDetailed(ctx context.Context, hs *politeness.HostState, rawURL, userAgent string) robotsCheckResult {
	u, err := url.Parse(rawURL)
	if err != nil {
		return robotsCheckResult{reason: RedactEmbeddedURLs(err.Error())}
	}
	if u.Path == "/robots.txt" {
		return robotsCheckResult{allowed: true}
	}
	if strings.TrimSpace(userAgent) == "" {
		userAgent = c.userAgent
	}
	entry := c.cachedRobotsEntry(hs, u, userAgent)
	fetched := false
	if entry == nil {
		if ctx.Err() != nil {
			return robotsCheckResult{
				distressed: true,
				reason:     "robots_unreachable: caller context cancelled before /robots.txt fetch: " + RedactEmbeddedURLs(ctx.Err().Error()),
			}
		}
		var pause time.Duration
		entry, pause = c.fetchRobotsWithUA(ctx, u, userAgent)
		hs.SetRobots(c.Now(), entry, pause)
		fetched = true
	}
	return robotsVerdict(entry, u, fetched)
}

// checkRobotsFromCache answers from the rules the crawler already holds for the URL's site. It reports false when
// robots.txt has yet to be fetched. It sends nothing, so the caller does not need the host's turn.
func (c *Crawler) checkRobotsFromCache(hs *politeness.HostState, rawURL, userAgent string) (robotsCheckResult, bool) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return robotsCheckResult{reason: RedactEmbeddedURLs(err.Error())}, true
	}
	if u.Path == "/robots.txt" {
		return robotsCheckResult{allowed: true}, true
	}
	if strings.TrimSpace(userAgent) == "" {
		userAgent = c.userAgent
	}
	entry := c.cachedRobotsEntry(hs, u, userAgent)
	if entry == nil {
		return robotsCheckResult{}, false
	}
	return robotsVerdict(entry, u, false), true
}

// cachedRobotsEntry returns the fresh rules held for u's origin and this user agent, or nil. Rules that were parsed for
// another user agent are parsed again from the stored file.
func (c *Crawler) cachedRobotsEntry(hs *politeness.HostState, u *url.URL, userAgent string) *politeness.RobotsEntry {
	origin := robotsOriginURL(u)
	wantToken := politeness.CanonicalProductToken(userAgent)
	now := c.Now()
	if entry := hs.CachedRobotsFor(now, origin, wantToken); entry != nil {
		return entry
	}
	rawEntry := hs.CachedRobotsRawForOrigin(now, origin)
	if rawEntry == nil {
		return nil
	}
	reparsed := politeness.ParseRobotsTxt(rawEntry.RawBody, wantToken, rawEntry.ExpiresAt)
	reparsed.Origin = origin
	reparsed.RawFromURL = rawEntry.RawFromURL
	reparsed.RawFinalURL = rawEntry.RawFinalURL
	reparsed.RawStatus = rawEntry.RawStatus
	reparsed.RawBody = rawEntry.RawBody
	hs.SetRobots(now, reparsed, 0)
	return reparsed
}

// robotsVerdict applies one site's rules to u.
func robotsVerdict(entry *politeness.RobotsEntry, u *url.URL, fetched bool) robotsCheckResult {
	if entry.DNSNotFound {
		return robotsCheckResult{
			dnsNotFound: true,
			fetched:     fetched,
			reason:      "domain does not exist (DNS NXDOMAIN)",
		}
	}
	if entry.SSRFBlocked {
		return robotsCheckResult{
			ssrfBlocked:      true,
			ssrfAddressClass: classify.SSRFAddressClass(entry.Reason),
			fetched:          fetched,
			reason:           "blocked by SSRF policy: non-public target address",
		}
	}
	if entry.Distressed {
		msg := entry.Reason
		if msg == "" {
			msg = "robots_unreachable: robots.txt unreachable"
		} else if !strings.HasPrefix(msg, "robots_unreachable: ") {
			msg = "robots_unreachable: " + msg
		}
		return robotsCheckResult{
			distressed: true,
			fetched:    fetched,
			reason:     RedactEmbeddedURLs(msg),
		}
	}
	if !entry.Allowed(u.RequestURI()) {
		if entry.ContentSignalBlocked() {
			return robotsCheckResult{
				fetched: fetched,
				reason:  "disallowed by /robots.txt Content-Signal: ai-input=no",
			}
		}
		return robotsCheckResult{
			fetched: fetched,
			reason:  "robots.txt disallowed " + u.Path,
		}
	}
	return robotsCheckResult{allowed: true, fetched: fetched}
}

// robotsOriginURL is the canonical `scheme://host/robots.txt` key a cached robots response answers for.
func robotsOriginURL(u *url.URL) string {
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	host := strings.ToLower(strings.TrimSpace(u.Host))
	if h := politeness.CanonicalHost(u.Hostname()); h != "" {
		port := strings.TrimSpace(u.Port())
		if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
			port = ""
		}
		if port != "" {
			host = net.JoinHostPort(h, port)
		} else if strings.Contains(h, ":") {
			host = "[" + h + "]"
		} else {
			host = h
		}
	}
	return (&url.URL{Scheme: scheme, Host: host, Path: "/robots.txt"}).String()
}

// robotsCacheHit answers an explicit `/robots.txt` request from the robots response the crawler already holds for the
// host (fetched for its own robots.txt check). Only plain, unconditional GETs of exactly `/robots.txt` with no custom
// headers, formats, or render/interact options qualify; anything else falls through to a normal (paced) fetch.
func robotsCacheHit(r Request, cur *url.URL, entry *politeness.RobotsEntry, opts Options, elapsed time.Duration) (Result, bool) {
	if entry == nil || entry.Distressed || entry.RawFromURL == "" || entry.RawStatus == 0 {
		return Result{}, false
	}
	if cur == nil || cur.Path != "/robots.txt" || cur.RawQuery != "" || cur.User != nil || robotsOriginURL(cur) != entry.RawFromURL {
		return Result{}, false
	}
	if (r.Method != "" && !strings.EqualFold(r.Method, http.MethodGet)) || r.RequestBody != "" || len(r.Headers) > 0 ||
		r.IfNoneMatch != "" || r.IfModifiedSince != "" || len(r.Formats) > 0 || r.Interact != nil ||
		(r.RenderMode != "" && !strings.EqualFold(r.RenderMode, "off")) {
		return Result{}, false
	}
	if r.Kind != classify.KindText && !r.KindAuto {
		return Result{}, false
	}
	body := []byte(entry.RawBody)
	if (opts.MaxBytes > 0 && len(body) > opts.MaxBytes) || (r.MaxBytes > 0 && len(body) > r.MaxBytes) {
		return Result{}, false
	}
	header := map[string][]string{"Content-Type": {"text/plain; charset=utf-8"}}
	res := Result{
		ID:            r.ID,
		URL:           r.URL,
		Kind:          r.Kind,
		Status:        entry.RawStatus,
		ContentSource: "robots-cache",
		Bytes:         len(body),
		DurationMs:    elapsed.Milliseconds(),
	}
	if entry.RawFinalURL != "" && entry.RawFinalURL != entry.RawFromURL {
		res.FinalURL = entry.RawFinalURL
	}
	if entry.RawStatus >= 200 && entry.RawStatus < 300 {
		res.ContentType = header["Content-Type"][0]
	}
	res.Outcome, res.Problem = classify.ClassifyAuto(r.Kind, r.KindAuto, entry.RawStatus, header, body)
	if opts.IncludeBody && len(body) > 0 {
		res.Body = entry.RawBody
		res.BodyEncoding = "utf-8"
	}
	return res, true
}

// fetchRobotsWithUA reads a site's robots.txt. A file that does not arrive blocks nothing: the page is read, and its own
// request says what is wrong if the whole site is down. A server that answers 429 or 5xx, and a redirect into a private
// network, still refuse the page.
func (c *Crawler) fetchRobotsWithUA(ctx context.Context, target *url.URL, userAgent string) (entry *politeness.RobotsEntry, pause time.Duration) {
	if strings.TrimSpace(userAgent) == "" {
		userAgent = c.userAgent
	}
	origin := robotsOriginURL(target)
	uaProduct := politeness.CanonicalProductToken(userAgent)
	defer func() {
		if entry != nil {
			if entry.Origin == "" {
				entry.Origin = origin
			}
			if entry.AgentToken == "" {
				entry.AgentToken = uaProduct
			}
		}
	}()
	if ctx.Err() != nil {
		return &politeness.RobotsEntry{
			Distressed: true,
			Reason:     "robots_unreachable: caller context cancelled: " + RedactEmbeddedURLs(ctx.Err().Error()),
			ExpiresAt:  c.Now().Add(politeness.RobotsDistressTTL),
		}, 0
	}
	robTimeout := politeness.RobotsTimeout
	if robTimeout <= 0 || robTimeout > politeness.MaxRobotsFetchTimeout {
		robTimeout = politeness.MaxRobotsFetchTimeout
	}
	robotsCtx, cancelAll := context.WithTimeout(context.WithoutCancel(ctx), robTimeout)
	defer cancelAll()
	curURL := &url.URL{Scheme: target.Scheme, Host: target.Host, Path: "/robots.txt"}
	visited := map[string]bool{curURL.String(): true}

	for hop := 0; hop <= MaxRedirects; hop++ {
		if c.allow != nil {
			if err := c.allow(curURL); err != nil {
				return &politeness.RobotsEntry{
					Distressed: true,
					Reason:     "robots_unreachable: robots.txt disallowed redirect target: " + RedactEmbeddedURLs(err.Error()),
					ExpiresAt:  c.Now().Add(politeness.RobotsDistressTTL),
				}, politeness.DefaultThrottlePause
			}
		}

		var resp *http.Response
		var err error
		for robAttempt := 0; robAttempt < 2; robAttempt++ {
			req, reqErr := http.NewRequestWithContext(robotsCtx, http.MethodGet, curURL.String(), nil)
			if reqErr != nil {
				return &politeness.RobotsEntry{
					Distressed: true,
					Reason:     "robots_unreachable: robots.txt request invalid: " + RedactEmbeddedURLs(reqErr.Error()),
					ExpiresAt:  c.Now().Add(politeness.RobotsDistressTTL),
				}, politeness.DefaultThrottlePause
			}
			req.Header.Set("User-Agent", userAgent)
			req.Header.Set("Accept", "text/plain,*/*;q=0.8")
			if signer := c.effectiveBotSigner(ctx); signer != nil {
				_ = signer.SignRequest(req, c.Now())
			}

			resp, err = c.client.Do(req)
			if err == nil {
				botauth.NoteResponse(resp)
				break
			}
			isTimeout := errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timeout")
			if robotsCtx.Err() != nil || isTimeout || isPermanentFetchError(err) {
				break
			}
		}
		if err != nil {
			if hop == 0 && isDNSNotFoundError(err) {
				return &politeness.RobotsEntry{
					Distressed:  true,
					DNSNotFound: true,
					Reason:      "domain does not exist (DNS NXDOMAIN)",
					ExpiresAt:   c.Now().Add(politeness.RobotsDistressTTL),
				}, 0
			}
			if isSSRFBlockError(err) {
				reason := "blocked by SSRF policy: non-public target address"
				if cls := classify.SSRFAddressClass(err.Error()); cls != "" {
					reason = "blocked by SSRF policy (" + cls + "): non-public target address"
				}
				return &politeness.RobotsEntry{
					Distressed:  true,
					SSRFBlocked: true,
					Reason:      reason,
					ExpiresAt:   c.Now().Add(politeness.RobotsDistressTTL),
				}, 0
			}
			return &politeness.RobotsEntry{ExpiresAt: c.Now().Add(politeness.RobotsDistressTTL)}, 0
		}

		now := c.Now()
		if isRedirectStatus(resp.StatusCode) {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			locURL, parseErr := url.Parse(loc)
			if loc == "" || parseErr != nil { // leads nowhere, so there are no rules
				return &politeness.RobotsEntry{ExpiresAt: now.Add(politeness.RobotsDistressTTL)}, 0
			}
			nextURL := curURL.ResolveReference(locURL)
			if upgraded := sameHostHTTPSUpgrade(curURL, nextURL); upgraded != nil {
				// The file is asked for over HTTPS instead; nothing is ever sent in clear text. A site that answers the
				// upgraded address with the same redirect has no HTTPS copy, and that is not the same as having no rules.
				if visited[upgraded.String()] {
					return &politeness.RobotsEntry{
						Distressed: true,
						Reason:     robotsDowngradeReason,
						ExpiresAt:  now.Add(politeness.RobotsDistressTTL),
					}, politeness.DefaultThrottlePause
				}
				nextURL = upgraded
			} else if strings.EqualFold(curURL.Scheme, "https") && strings.EqualFold(nextURL.Scheme, "http") {
				// Never follow an HTTPS->HTTP downgrade in cleartext, even when private targets are allowed (c.allow == nil).
				reason := robotsDowngradeReason
				if c.allow != nil && !isSchemeDowngradeRedirect(curURL.String(), 1, nextURL, c.allow) {
					if err := c.allow(nextURL); err != nil {
						reason = "robots_unreachable: robots.txt disallowed redirect target: " + RedactEmbeddedURLs(err.Error())
					}
				}
				return &politeness.RobotsEntry{
					Distressed: true,
					Reason:     reason,
					ExpiresAt:  now.Add(politeness.RobotsDistressTTL),
				}, politeness.DefaultThrottlePause
			}
			if visited[nextURL.String()] {
				return &politeness.RobotsEntry{
					Distressed: true,
					Reason:     "robots_unreachable: robots.txt redirect loop",
					ExpiresAt:  now.Add(politeness.RobotsDistressTTL),
				}, politeness.DefaultThrottlePause
			}
			visited[nextURL.String()] = true
			if c.allow != nil {
				if err := c.allow(nextURL); err != nil {
					reason := "robots_unreachable: robots.txt disallowed redirect target: " + RedactEmbeddedURLs(err.Error())
					if isSchemeDowngradeRedirect(curURL.String(), 1, nextURL, c.allow) {
						reason = robotsDowngradeReason
					}
					return &politeness.RobotsEntry{
						Distressed: true,
						Reason:     reason,
						ExpiresAt:  now.Add(politeness.RobotsDistressTTL),
					}, politeness.DefaultThrottlePause
				}
			}
			if hop == MaxRedirects {
				// More than five consecutive valid redirects -> treat /robots.txt as unavailable (allow all).
				return &politeness.RobotsEntry{ExpiresAt: now.Add(politeness.RobotsCacheTTL)}, 0
			}
			curURL = nextURL
			continue
		}

		if why := politeness.RobotsUnreachable(resp.StatusCode); why != "" {
			pause := politeness.ParseRetryAfter(resp.Header.Get("Retry-After"), now)
			if pause < politeness.DefaultThrottlePause {
				pause = politeness.DefaultThrottlePause
			}
			_ = resp.Body.Close()
			return &politeness.RobotsEntry{
				Distressed: true,
				Reason:     why,
				ExpiresAt:  now.Add(politeness.RobotsDistressTTL),
			}, pause
		}
		if resp.StatusCode >= 400 {
			ttl := parseRobotsCacheTTL(resp.Header)
			_ = resp.Body.Close()
			return &politeness.RobotsEntry{
				ExpiresAt:   now.Add(ttl),
				RawFromURL:  robotsOriginURL(target),
				RawFinalURL: curURL.String(),
				RawStatus:   resp.StatusCode,
			}, 0
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, politeness.RobotsMaxBytes+1))
		_ = resp.Body.Close()
		isTarpitDeadline := readErr != nil &&
			(errors.Is(readErr, context.DeadlineExceeded) || errors.Is(robotsCtx.Err(), context.DeadlineExceeded)) &&
			ctx.Err() == nil
		if readErr != nil && !isTarpitDeadline {
			return &politeness.RobotsEntry{
				Distressed: true,
				Reason:     "robots_unreachable: mid-stream read error",
				ExpiresAt:  now.Add(politeness.RobotsDistressTTL),
			}, politeness.DefaultThrottlePause
		}
		if len(raw) > politeness.RobotsMaxBytes || isTarpitDeadline {
			// The last line may be cut by the size cap or the 5 s tarpit deadline, so only whole lines count.
			raw = []byte(politeness.TrimToCompleteRobotsLines(string(raw[:min(len(raw), politeness.RobotsMaxBytes)])))
		}

		ttl := parseRobotsCacheTTL(resp.Header)
		if isTarpitDeadline {
			return politeness.ParseRobotsTxt(string(raw), uaProduct, now.Add(politeness.RobotsDistressTTL)), 0
		}
		parsed := politeness.ParseRobotsTxt(string(raw), uaProduct, now.Add(ttl))
		if len(raw) <= politeness.RobotsRawCacheMaxBytes && utf8.Valid(raw) {
			parsed.RawFromURL = origin
			parsed.RawFinalURL = curURL.String()
			parsed.RawStatus = resp.StatusCode
			parsed.RawBody = string(raw)
		}
		return parsed, 0
	}

	return &politeness.RobotsEntry{ExpiresAt: c.Now().Add(politeness.RobotsCacheTTL)}, 0
}
