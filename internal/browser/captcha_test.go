package browser

import (
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/captcha"
)

func TestCaptchaTaskType(t *testing.T) {
	cases := map[string]captcha.TaskType{
		"turnstile":    captcha.Turnstile,
		"hcaptcha":     captcha.HCaptcha,
		"recaptcha_v2": captcha.RecaptchaV2,
		"recaptcha_v3": captcha.RecaptchaV3,
		"unknown":      "",
		"":             "",
	}
	for in, want := range cases {
		if got := captchaTaskType(in); got != want {
			t.Fatalf("captchaTaskType(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSetCaptchaSolverNilSafe(t *testing.T) {
	var r *Renderer
	r.SetCaptchaSolver(nil)
	if r.captchaSolver() != nil {
		t.Fatal("nil renderer must return nil solver")
	}
}

func TestDetectCaptchaJSWellFormed(t *testing.T) {
	// The detection snippet must be a single self-contained IIFE returning JSON.
	if detectCaptchaJS == "" || detectCaptchaJS[:3] != "(()" {
		t.Fatal("detectCaptchaJS must be a non-empty IIFE")
	}
}
