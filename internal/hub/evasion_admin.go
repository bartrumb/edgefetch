package hub

import (
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/identity"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// effectiveEvasion reports the merged anti-bot evasion state: the immutable process-level
// EDGEFETCH_EVASION switch OR the mutable Admin Console toggle. Off by default.
func (s *Server) effectiveEvasion() bool {
	s.mu.Lock()
	admin := s.adminEvasionRec.Enabled
	s.mu.Unlock()
	return s.startupEvasion || admin
}

// initEvasion snapshots the process-level EDGEFETCH_EVASION switch, loads the persisted Admin Console
// toggle, and reconciles the FallbackCrawler. Called once at startup.
func (s *Server) initEvasion() {
	getenv := s.cfg.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	s.startupEvasion = identity.LoadEvasionConfig(getenv).Enabled
	if s.store != nil {
		if raw, ok := s.store.GetSetting(mcpfed.EvasionSettingKey); ok {
			s.adminEvasionRec = mcpfed.ParseStoredEvasionRecord(raw)
		}
	}
	s.applyEffectiveEvasion()
}

// applyEffectiveEvasion reconciles the in-process FallbackCrawler's evasion state with the effective
// setting. It is idempotent, so it is safe to call at startup and after every admin toggle change.
// Evasion never weakens robots.txt, Content-Signal, HTTP 402 non-payment, or SSRF target validation.
func (s *Server) applyEffectiveEvasion() {
	if s.cfg.FallbackCrawler == nil {
		return
	}
	getenv := s.cfg.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if s.effectiveEvasion() {
		s.cfg.FallbackCrawler.SetEvasion(identity.BuildEvasionConfig(getenv, true))
	} else {
		s.cfg.FallbackCrawler.DisableEvasion()
	}
}

// currentEvasionView returns the admin-facing evasion status for GET /admin/settings/evasion.
func (s *Server) currentEvasionView() mcpfed.EvasionView {
	s.mu.Lock()
	rec := s.adminEvasionRec
	s.mu.Unlock()
	getenv := s.cfg.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	return mcpfed.EvasionView{
		Enabled:      s.startupEvasion || rec.Enabled,
		EnvEnabled:   s.startupEvasion,
		AdminEnabled: rec.Enabled,
		ProxiesSet:   strings.TrimSpace(getenv("EDGEFETCH_EVASION_PROXIES")) != "",
		UpdatedAt:    rec.UpdatedAt,
		UpdatedBy:    rec.UpdatedBy,
	}
}

// updateAdminEvasion persists the Admin Console evasion toggle and applies it to the FallbackCrawler.
func (s *Server) updateAdminEvasion(enabled bool, actor string) (mcpfed.EvasionView, error) {
	actorID := firstNonEmpty(actor, "owner")
	rec := mcpfed.StoredEvasionRecord{
		Enabled:   enabled,
		UpdatedAt: time.Now().UnixMilli(),
		UpdatedBy: actorID,
	}
	if s.store != nil {
		rawJSON, err := json.Marshal(rec)
		if err != nil {
			return mcpfed.EvasionView{}, err
		}
		s.store.SetSetting(mcpfed.EvasionSettingKey, string(rawJSON))
	}
	s.mu.Lock()
	s.adminEvasionRec = rec
	s.mu.Unlock()

	s.applyEffectiveEvasion()

	summary := "Enabled anti-bot evasion (opt-in)"
	if !enabled {
		summary = "Disabled anti-bot evasion"
	}
	if s.store != nil {
		s.store.AppendEvent(map[string]any{
			"level":    "warn",
			"category": "admin",
			"event":    "evasion_updated",
			"summary":  summary,
			"details": map[string]any{
				"actor":   actorID,
				"enabled": enabled,
			},
		})
	}
	s.log.Info("admin_evasion_updated", "actor", actorID, "enabled", enabled)
	return s.currentEvasionView(), nil
}
