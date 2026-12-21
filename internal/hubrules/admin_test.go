package hubrules

import "testing"

func TestReadTestFetch(t *testing.T) {
	read := func(body string) (TestFetch, string) {
		fields, err := ReadJSONObject(body, true)
		if err != nil {
			t.Fatal(err)
		}
		return ReadTestFetch(fields, "auto", []string{"auto", "agent"})
	}
	if got, code := read(`{"url":" https://example.com ","target":"Container","site":"NAS","kind":"shell","pauseMs":99999,"pauseJitterMs":-5,"robots":false}`); code != "" ||
		got != (TestFetch{URL: "https://example.com", Kind: "scrape", Target: "auto", Site: "nas", PauseMs: 30000}) {
		t.Errorf("%+v %s", got, code)
	}
	if got, _ := read(`{"url":"https://example.com","respectRobots":true,"robots":false,"pauseMs":null}`); !got.RespectRobots || got.PauseMs != 1500 || got.PauseJitterMs != 750 {
		t.Errorf("%+v", got)
	}
	for body, want := range map[string]string{
		``: "missing_url", `{"url":5}`: "missing_url", `{"url":"x","target":"edge"}`: "invalid_target", `{"url":"x","site":"../a"}`: "invalid_site",
	} {
		if _, code := read(body); code != want {
			t.Errorf("%s: %q, want %q", body, code, want)
		}
	}
}
