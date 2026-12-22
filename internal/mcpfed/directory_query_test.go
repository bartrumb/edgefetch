package mcpfed

import "testing"

func TestReadDirectoryQueryAndCacheKey(t *testing.T) {
	q := ""
	query := "github"
	s1 := ReadDirectoryQuery(&q, &query, "1", "30", "  HUB.EXAMPLE.COM  ", true)
	if s1.Query != "" || !s1.RemoteOnly || s1.Limit != 30 || s1.SelfHost != "hub.example.com" || !s1.HasGlamaKey {
		t.Fatalf("explicit empty q must win over query like JS ??: %+v", s1)
	}
	s2 := ReadDirectoryQuery(nil, &query, "true", "bad", "Hub.Example.Com", false)
	if s2.Query != "github" || !s2.RemoteOnly || s2.Limit != 20 || s2.SelfHost != "hub.example.com" {
		t.Fatalf("fallback query & default limit: %+v", s2)
	}
	upper := "GitHub"
	s3 := ReadDirectoryQuery(&upper, nil, true, 20, "hub.example.com", false)
	if s2.CacheKey() != s3.CacheKey() {
		t.Fatalf("cache keys should match case-insensitively: %q vs %q", s2.CacheKey(), s3.CacheKey())
	}
}
