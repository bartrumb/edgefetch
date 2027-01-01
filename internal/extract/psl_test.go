package extract

import "testing"

func TestIsParentOfPrivateSuffix(t *testing.T) {
	for host, want := range map[string]bool{
		"amazonaws.com":           true, // s3.amazonaws.com and many more lie below it
		"AmazonAWS.com.":          true,
		"windows.net":             true, // blob.core.windows.net
		"core.windows.net":        true,
		"on.aws":                  true, // lambda-url.<region>.on.aws
		"platformsh.site":         true, // *.platformsh.site
		"s3.amazonaws.com":        true, // a private rule itself
		"github.io":               true,
		"com":                     true,
		"wikipedia.org":           false,
		"bbc.co.uk":               false,
		"bucket.s3.amazonaws.com": false, // one tenant, below the rule
		"user.github.io":          false,
		"example.com":             false,
		"":                        false,
		"not a host":              false,
	} {
		if got := IsParentOfPrivateSuffix(host); got != want {
			t.Errorf("IsParentOfPrivateSuffix(%q) = %v, want %v", host, got, want)
		}
	}
}
