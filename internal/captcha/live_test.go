package captcha

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestLiveSolverAgainst2Captcha validates the solver client against the real 2captcha API using the
// public demo reCAPTCHA v2 sitekey from 2captcha's own docs. It is skipped unless
// CAPTCHA_TWOCAPTCHA_API_KEY is set, so CI is unaffected. Running it spends one 2captcha credit.
func TestLiveSolverAgainst2Captcha(t *testing.T) {
	key := os.Getenv("CAPTCHA_TWOCAPTCHA_API_KEY")
	if key == "" {
		t.Skip("CAPTCHA_TWOCAPTCHA_API_KEY not set; skipping live provider solve")
	}
	solver := New(Config{
		Providers: []ProviderConfig{{Provider: TwoCaptcha, APIKey: key}},
		MaxWait:   180 * time.Second,
	})
	res, err := solver.Solve(context.Background(), Task{
		Type:       RecaptchaV2,
		WebsiteURL: "https://2captcha.com/demo/recaptcha-v2",
		WebsiteKey: "6LfD3PIbAAAAAJs_eEHvoOl75_83eXSqpPSRFJ_u", // gitleaks:allow (public 2captcha demo sitekey)
	})
	if err != nil {
		t.Fatalf("live 2captcha solve failed: %v", err)
	}
	if res.Token == "" {
		t.Fatal("live 2captcha solve returned empty token")
	}
}

// TestLiveSolverAgainstCapSolver validates the client against the real CapSolver API using Google's
// canonical demo reCAPTCHA v2 sitekey. Skipped unless CAPTCHA_CAPSOLVER_API_KEY is set.
func TestLiveSolverAgainstCapSolver(t *testing.T) {
	key := os.Getenv("CAPTCHA_CAPSOLVER_API_KEY")
	if key == "" {
		t.Skip("CAPTCHA_CAPSOLVER_API_KEY not set; skipping live provider solve")
	}
	solver := New(Config{
		Providers: []ProviderConfig{{Provider: CapSolver, APIKey: key}},
		MaxWait:   180 * time.Second,
	})
	res, err := solver.Solve(context.Background(), Task{
		Type:       RecaptchaV2,
		WebsiteURL: "https://www.google.com/recaptcha/api2/demo",
		WebsiteKey: "6LeIxAcTAAAAAJcZVRqyHh71UMIEGNQ_MXjiZKhI", // gitleaks:allow (public Google demo sitekey)
	})
	if err != nil {
		t.Fatalf("live capsolver solve failed: %v", err)
	}
	if res.Token == "" {
		t.Fatal("live capsolver solve returned empty token")
	}
}
