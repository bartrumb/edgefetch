package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"
)

const (
	defaultSupervisorURL        = "http://supervisor"
	supervisorDiscoveryEndpoint = "/discovery"
)

var (
	validDiscoveryUUID       = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	supervisorInternalPrefix = netip.MustParsePrefix("172.30.32.0/23")
)

type supervisorDiscoveryConfig struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

type supervisorDiscoveryPayload struct {
	Service string                    `json:"service"`
	Config  supervisorDiscoveryConfig `json:"config"`
}

// resolveHAHubBindAddr binds Home Assistant add-on hub mode strictly to the container's Supervisor internal bridge IP
// (`172.30.32.0/23`), failing closed if no Supervisor internal interface is present. CLI `--addr=` and
// `EDGEFETCH_BIND_ADDR` overrides are intentionally ignored so Hub mode can never be exposed outside `172.30.32.0/23`.
func resolveHAHubBindAddr(port string, listAddrs func() ([]net.Addr, error)) (string, error) {
	if listAddrs == nil {
		listAddrs = net.InterfaceAddrs
	}
	addrs, err := listAddrs()
	if err != nil {
		return "", fmt.Errorf("failed to enumerate network interfaces: %w", err)
	}
	for _, a := range addrs {
		var ip netip.Addr
		switch v := a.(type) {
		case *net.IPNet:
			if parsed, ok := netip.AddrFromSlice(v.IP); ok {
				ip = parsed.Unmap()
			}
		case *net.IPAddr:
			if parsed, ok := netip.AddrFromSlice(v.IP); ok {
				ip = parsed.Unmap()
			}
		default:
			if pfx, pErr := netip.ParsePrefix(strings.TrimSpace(a.String())); pErr == nil {
				ip = pfx.Addr().Unmap()
			} else if parsed, aErr := netip.ParseAddr(strings.TrimSpace(a.String())); aErr == nil {
				ip = parsed.Unmap()
			}
		}
		if ip.IsValid() && ip.Is4() && supervisorInternalPrefix.Contains(ip) {
			return net.JoinHostPort(ip.String(), port), nil
		}
	}
	return "", errors.New("no Home Assistant Supervisor internal network interface (172.30.32.0/23) found")
}

func newSupervisorHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: (&net.Dialer{
				Timeout:   3 * time.Second,
				KeepAlive: 15 * time.Second,
			}).DialContext,
			ResponseHeaderTimeout:  5 * time.Second,
			MaxResponseHeaderBytes: maxResponseHeaderBytes,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func announceSupervisorDiscovery(
	ctx context.Context,
	client *http.Client,
	baseURL string,
	supervisorToken string,
	host string,
	port int,
	log *slog.Logger,
) string {
	tok := strings.TrimSpace(supervisorToken)
	if tok == "" {
		return ""
	}
	cleanHost := strings.TrimSpace(host)
	if cleanHost == "" {
		log.Warn("supervisor_discovery_skipped", slog.String("reason", "empty container hostname"))
		return ""
	}
	if port <= 0 || port > 65535 {
		port = 8080
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultSupervisorURL
	}
	// SECURITY INVARIANT: supervisorDiscoveryPayload contains ONLY {"service":"edgefetch","config":{"host":...,"port":...}}.
	// Never include caller_key, agent_token, or any credential in Supervisor discovery messages.
	bodyBytes, err := json.Marshal(supervisorDiscoveryPayload{
		Service: "edgefetch",
		Config: supervisorDiscoveryConfig{
			Host: cleanHost,
			Port: port,
		},
	})
	if err != nil {
		log.Warn("supervisor_discovery_failed", slog.String("error", err.Error()))
		return ""
	}
	if client == nil {
		client = newSupervisorHTTPClient()
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, base+supervisorDiscoveryEndpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		log.Warn("supervisor_discovery_failed", slog.String("error", err.Error()))
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		log.Warn("supervisor_discovery_failed", slog.String("error", err.Error()))
		return ""
	}
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<10))
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		log.Warn("supervisor_discovery_failed", slog.Int("status", resp.StatusCode))
		return ""
	}

	var parsed struct {
		UUID string `json:"uuid"`
		Data struct {
			UUID string `json:"uuid"`
		} `json:"data"`
	}
	_ = json.Unmarshal(respBytes, &parsed)
	uuid := firstNonEmpty(parsed.Data.UUID, parsed.UUID)
	if !validDiscoveryUUID.MatchString(uuid) {
		uuid = ""
	}
	log.Info("supervisor_discovery_announced",
		slog.String("service", "edgefetch"),
		slog.String("host", cleanHost),
		slog.Int("port", port))
	return uuid
}

func retractSupervisorDiscovery(
	client *http.Client,
	baseURL string,
	supervisorToken string,
	uuid string,
	log *slog.Logger,
) {
	tok := strings.TrimSpace(supervisorToken)
	if tok == "" || !validDiscoveryUUID.MatchString(uuid) {
		return
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultSupervisorURL
	}
	if client == nil {
		client = newSupervisorHTTPClient()
	}
	reqCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodDelete, base+supervisorDiscoveryEndpoint+"/"+uuid, nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := client.Do(req)
	if err != nil {
		log.Warn("supervisor_discovery_retract_failed", slog.String("error", err.Error()))
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<10))
	_ = resp.Body.Close()
}
