package agent

import "testing"

func TestTokenHintShowsOnlyTheDashboardPrefix(t *testing.T) {
	cases := map[string]string{
		"efn_AbCdEf0123456789abcdefghijklmnopqrstuvwxyzAB": "efn_AbCdEf",
		"a-shared-secret-token-of-32-chars!!":              "len:35",
		"":                                                 "len:0",
	}
	for in, want := range cases {
		if got := TokenHint(in); got != want {
			t.Errorf("TokenHint(%q) = %q, want %q", in, got, want)
		}
	}
}
