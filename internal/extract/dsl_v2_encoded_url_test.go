package extract

import "testing"

func TestDSLEncodedHTTPSURLHook(t *testing.T) {
	const page = "https://www.example.com/dir/page"
	for raw, want := range map[string]string{
		"/a b(1).csv":                    "https://www.example.com/a%20b%281%29.csv",
		"http://www.example.com/x":       "https://www.example.com/x",
		"HTTP://WWW.EXAMPLE.COM/x":       "https://www.example.com/x",
		"http://www.example.com:8080/x":  "",
		"http://other.example.com/x":     "",
		"http://user:pw@other.example/x": "",
		"javascript:alert(1)":            "",
		"https://127.0.0.1/x":            "",
		"":                               "",
	} {
		if got := dslEncodedHTTPSURLHookGo(raw, page); got != want {
			t.Errorf("%q = %q, want %q", raw, got, want)
		}
	}
	if got := dslEncodedHTTPSURLHookGo("next", "http://www.example.com/dir/page"); got != "https://www.example.com/dir/next" {
		t.Errorf("a relative link on an http page = %q", got)
	}
	if got := dslEncodedHTTPSURLHookGo("http://127.0.0.1/x", "http://127.0.0.1/"); got != "" {
		t.Errorf("a private host must stay refused, got %q", got)
	}
}
