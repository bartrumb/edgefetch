package agent

import (
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/bartrumb/edgefetch/v2/internal/botauth"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

type sessionBotAuth struct {
	received   atomic.Bool
	signer     atomic.Pointer[botauth.Signer]
	syncGlobal bool
}

func (b *sessionBotAuth) reset(crawler *crawl.Crawler) {
	if b == nil {
		return
	}
	b.received.Store(false)
	b.signer.Store(nil)
	if b.syncGlobal && crawler != nil {
		crawler.SetBotSigner(nil)
	}
}

func isBotAuthLoopbackHost(host string) bool {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func defaultPortForScheme(scheme string) string {
	switch strings.ToLower(scheme) {
	case "https", "wss":
		return "443"
	case "http", "ws":
		return "80"
	default:
		return ""
	}
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	return defaultPortForScheme(u.Scheme)
}

func isSecureOrLoopbackHubURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "wss":
		return true
	case "http", "ws":
		return isBotAuthLoopbackHost(u.Hostname())
	default:
		return false
	}
}

func validateHubBotAuthConfig(hubRawURL, rawSigningKey, rawDirURL string) (*botauth.Signer, error) {
	cleanKey := strings.TrimSpace(rawSigningKey)
	if cleanKey == "" {
		return nil, nil
	}
	hubU, err := url.Parse(strings.TrimSpace(hubRawURL))
	if err != nil || hubU.Scheme == "" || hubU.Host == "" {
		return nil, errors.New("invalid hub URL for bot_auth")
	}
	hubHost := hubU.Hostname()
	hubLoopback := isBotAuthLoopbackHost(hubHost)
	if !isSecureOrLoopbackHubURL(hubRawURL) {
		return nil, errors.New("refusing bot_auth signingKey over non-TLS hub connection")
	}

	dirURL := strings.TrimSpace(rawDirURL)
	if dirURL == "" {
		scheme := "https"
		if hubLoopback && (strings.EqualFold(hubU.Scheme, "http") || strings.EqualFold(hubU.Scheme, "ws")) {
			scheme = "http"
		}
		dirURL = scheme + "://" + hubU.Host + botauth.DirectoryPath
	}
	dirU, err := url.Parse(dirURL)
	if err != nil || dirU.Scheme == "" || dirU.Host == "" {
		return nil, errors.New("invalid bot_auth directoryUrl")
	}
	if dirU.User != nil {
		return nil, errors.New("bot_auth directoryUrl must not include userinfo")
	}
	if dirU.RawQuery != "" || dirU.Fragment != "" {
		return nil, errors.New("bot_auth directoryUrl must not include query or fragment")
	}
	if strings.TrimSuffix(dirU.EscapedPath(), "/") != botauth.DirectoryPath {
		return nil, errors.New("bot_auth directoryUrl path must be " + botauth.DirectoryPath)
	}
	dirScheme := strings.ToLower(dirU.Scheme)
	dirLoopback := isBotAuthLoopbackHost(dirU.Hostname())
	if dirScheme != "https" && !(dirScheme == "http" && dirLoopback) {
		return nil, errors.New("bot_auth directoryUrl must use https (or http on loopback)")
	}
	if !hubLoopback {
		if !strings.EqualFold(dirU.Hostname(), hubHost) || effectivePort(dirU) != effectivePort(hubU) {
			return nil, errors.New("bot_auth directoryUrl origin must match hub origin")
		}
	} else if !dirLoopback {
		return nil, errors.New("loopback hub bot_auth directoryUrl must stay on loopback")
	}
	return botauth.NewSigner(cleanKey, dirURL)
}

func sessionCapabilities(crawler *crawl.Crawler, signed bool) []string {
	var caps []string
	if crawler != nil {
		caps = slices.Clone(crawler.Capabilities())
	}
	caps = slices.DeleteFunc(caps, func(c string) bool { return c == "bot-auth-v1" })
	if signed {
		caps = append(caps, "bot-auth-v1")
	}
	return caps
}
