package extract

import (
	"strings"
	"testing"
)

func TestStackExchangeCodeFencesSurviveSanitizeMarkdown(t *testing.T) {
	raw := strings.Join([]string{
		"Here is the C++ loop:",
		"<!-- language: lang-c++ -->",
		"    for (unsigned c = 0; c < arraySize; ++c) {",
		"        if (data[c] >= 128)",
		"            sum += data[c];",
		"    }",
		"And the Java version after a closing tag:</p>",
		"</p>",
		"\tint sum = 0;",
		"\tfor (int x : data) sum += x;",
		"And a language hint followed by a blank line:",
		"<!-- language-all: lang-java -->",
		"",
		"    Arrays.sort(data);",
		"And a pre-existing fence right after prose:",
		"```python",
		"print(42)",
		"```",
	}, "\n")

	cleaned := cleanStackExchangeMarkdown(raw)
	sanitized := SanitizeScrapedMarkdown(cleaned)

	if strings.Contains(sanitized, "\\`\\`\\`") {
		t.Fatalf("SanitizeScrapedMarkdown escaped Stack Exchange fences:\n%s", sanitized)
	}
	for _, want := range []string{"```cpp\nfor (unsigned c = 0;", "```java\nArrays.sort(data);", "```python\nprint(42)"} {
		if !strings.Contains(sanitized, want) {
			t.Errorf("expected %q in sanitized output, got:\n%s", want, sanitized)
		}
	}
	if strings.Contains(sanitized, "<!-- language:") {
		t.Errorf("expected Stack Exchange language hint comment to be stripped, got:\n%s", sanitized)
	}
}

func TestUniversalTwinSameSubdomainRedirect(t *testing.T) {
	domains := []string{"jira.mariadb.org", "home.jira.mariadb.org", "jira.atlassian.com"}
	if ok, _ := validateTwinRedirect("jira-public", "https://jira.mariadb.org/rest/api/2/issue/MDEV-30000", "https://home.jira.mariadb.org/rest/api/2/issue/MDEV-30000", "", domains, true); !ok {
		t.Fatal("expected declared same-subdomain redirect jira.mariadb.org -> home.jira.mariadb.org to be trusted")
	}
	for _, tc := range []struct {
		name string
		from string
		to   string
	}{
		{"cross_org_declared", "https://jira.mariadb.org/rest/api/2/issue/MDEV-1", "https://jira.atlassian.com/rest/api/2/issue/MDEV-1"},
		{"undeclared_origin", "https://evil.example.com/rest/api/2/issue/X-1", "https://jira.atlassian.com/rest/api/2/issue/X-1"},
		{"undeclared_dest", "https://jira.mariadb.org/rest/api/2/issue/MDEV-1", "https://evil.jira.mariadb.org/rest/api/2/issue/MDEV-1"},
		{"shared_hosting_suffix", "https://a.atlassian.net/rest/api/2/issue/X-1", "https://b.a.atlassian.net/rest/api/2/issue/X-1"},
	} {
		if ok, _ := validateTwinRedirect("jira-public", tc.from, tc.to, "", domains, true); ok {
			t.Errorf("%s: expected redirect %s -> %s to be rejected", tc.name, tc.from, tc.to)
		}
	}
}
