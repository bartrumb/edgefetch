package extract

import "testing"

func TestIsSilentlyResolvableChallenge(t *testing.T) {
	cases := []struct {
		name string
		html string
		want bool
	}{
		{"aws-waf silent token", `<html><body><script src="/challenge.js"></script><p>aws-waf-token</p></body></html>`, true},
		{"aws-waf interactive captcha", `<html><body><div class="awswaf-captcha"></div></body></html>`, false},
		{"cloudflare silent chl", `<html><body><script>window._cf_chl_opt={};</script><script src="/cdn-cgi/challenge-platform/h/b/orchestrate/chl_page/v1"></script></body></html>`, true},
		{"cloudflare turnstile widget", `<html><head><title>Just a moment...</title></head><body><div class="cf-turnstile"></div></body></html>`, false},
		{"anubis pow", `<html><body>Checking your browser before accessing example.com</body></html>`, true},
		{"recaptcha widget", `<html><body><div class="g-recaptcha" data-sitekey="x"></div></body></html>`, false},
		{"clean page", `<html><body><main>hello world content</main></body></html>`, false},
	}
	for _, c := range cases {
		if got := IsSilentlyResolvableChallenge(c.html); got != c.want {
			t.Fatalf("%s: IsSilentlyResolvableChallenge = %v, want %v", c.name, got, c.want)
		}
	}
}
