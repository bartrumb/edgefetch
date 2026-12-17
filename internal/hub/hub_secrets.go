package hub

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/captcha"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// captchaProviderNames are the managed secret names that drive the CAPTCHA solver (failover order).
var captchaProviderNames = []string{"CAPTCHA_TWOCAPTCHA_API_KEY", "CAPTCHA_CAPSOLVER_API_KEY"}

// storedHubSecrets loads the persisted managed-secret override rows.
func (s *Server) storedHubSecrets() mcpfed.StoredHubSecrets {
	if s == nil || s.store == nil {
		return mcpfed.StoredHubSecrets{}
	}
	raw, ok := s.store.GetSetting(mcpfed.HubManagedSecretsSettingKey)
	if !ok {
		return mcpfed.StoredHubSecrets{}
	}
	return mcpfed.ParseStoredHubSecrets(raw)
}

// hubSecretEnvProbes reports which managed names are set in the deployment environment.
func (s *Server) hubSecretEnvProbes() []mcpfed.HubSecretEnvProbe {
	getenv := s.cfg.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	var out []mcpfed.HubSecretEnvProbe
	for _, name := range mcpfed.HubManagedSecretNames() {
		if v := strings.TrimSpace(getenv(name)); v != "" {
			out = append(out, mcpfed.HubSecretEnvProbe{Name: name, Fingerprint: mcpfed.HubSecretFingerprint(v)})
		}
	}
	return out
}

// listHubSecretStatus returns the admin-facing (masked) managed-secret status rows.
func (s *Server) listHubSecretStatus() []mcpfed.HubSecretStatus {
	return mcpfed.BuildHubSecretStatus(s.hubSecretEnvProbes(), s.storedHubSecrets().OverrideMetas())
}

// setManagedSecret seals and stores a managed secret override (value == "" clears it), then rebuilds
// the CAPTCHA solver if a solver key changed. Only managed (overridable) names are accepted.
func (s *Server) setManagedSecret(name, value, actor string) error {
	if !isManagedSecretName(name) {
		return fmt.Errorf("secret name %q is not a managed (overridable) key", name)
	}
	secrets := s.storedHubSecrets()
	if value = strings.TrimSpace(value); value == "" {
		delete(secrets, name)
	} else {
		sealed, fp, fail := mcpfed.SealHubSecret(s.cfg.VaultMasterKey, name, value)
		if fail != nil {
			return fmt.Errorf("%s: %s", fail.Error, fail.Message)
		}
		secrets[name] = mcpfed.StoredHubSecretRow{
			Sealed: sealed, Fingerprint: fp, UpdatedAt: time.Now().Unix(), UpdatedBy: actor,
		}
	}
	s.store.SetSetting(mcpfed.HubManagedSecretsSettingKey, secrets.Marshal())
	s.rebuildCaptchaSolver()
	return nil
}

func (s *Server) deleteManagedSecret(name string) error {
	return s.setManagedSecret(name, "", "owner")
}

// rebuildCaptchaSolver reconstructs the fallback crawler's CAPTCHA solver from admin overrides
// (unsealed) falling back to the deployment environment. It is a no-op without a fallback crawler.
func (s *Server) rebuildCaptchaSolver() {
	if s.cfg.FallbackCrawler == nil {
		return
	}
	overrides := map[string]string{}
	secrets := s.storedHubSecrets()
	for _, name := range captchaProviderNames {
		if sealed, ok := secrets.SealedValue(name); ok {
			if plain, fail := mcpfed.UnsealHubSecret(s.cfg.VaultMasterKey, name, sealed); fail == nil {
				overrides[name] = plain
			}
		}
	}
	getenv := s.cfg.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	cfg := captcha.ConfigFromEnv(func(k string) string {
		if v, ok := overrides[k]; ok {
			return v
		}
		return getenv(k)
	})
	if cfg == nil {
		s.cfg.FallbackCrawler.SetCaptchaSolver(nil)
		return
	}
	s.cfg.FallbackCrawler.SetCaptchaSolver(captcha.New(*cfg))
}

func isManagedSecretName(name string) bool {
	for _, n := range mcpfed.HubManagedSecretNames() {
		if n == name {
			return true
		}
	}
	return false
}
