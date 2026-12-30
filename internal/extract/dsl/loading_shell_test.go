package dsl

import "testing"

func TestCheckNegativeHTMLShellLoadingPlaceholder(t *testing.T) {
	t.Run("loading title with substantive h1 is allowed", func(t *testing.T) {
		html := `<!doctype html><html><head><title>Loading...</title></head><body><h1>make mariadb-backup force checkpoint</h1><p>Details here.</p></body></html>`
		if checkNegativeHTMLShell(html, "https://home.jira.mariadb.org/browse/MDEV-30000", nil, nil, nil, false) {
			t.Fatal("expected <title>Loading...</title> with substantive <h1> to pass negative shell guard")
		}
	})

	t.Run("loading title with substantive h2 is allowed", func(t *testing.T) {
		html := `<!doctype html><html><head><title>Loading...</title></head><body><div id="summary-val"><h2>Dashboard Editors permission not honored.</h2></div></body></html>`
		if checkNegativeHTMLShell(html, "https://jira.atlassian.com/browse/JRASERVER-71500", nil, nil, nil, false) {
			t.Fatal("expected <title>Loading...</title> with substantive <h2> to pass negative shell guard")
		}
	})

	t.Run("loading title with loading h2 is rejected", func(t *testing.T) {
		html := `<!doctype html><html><head><title>Loading...</title></head><body><h2>Loading...</h2></body></html>`
		if !checkNegativeHTMLShell(html, "https://example.com/issue/1", nil, nil, nil, false) {
			t.Fatal("expected <title>Loading...</title> with negative <h2>Loading...</h2> to be rejected")
		}
	})

	t.Run("loading title with empty root shell is rejected", func(t *testing.T) {
		html := `<!doctype html><html><head><title>Loading</title></head><body><div id="root"></div></body></html>`
		if !checkNegativeHTMLShell(html, "https://example.com/app", nil, nil, nil, false) {
			t.Fatal("expected <title>Loading</title> with empty #root shell to be rejected")
		}
	})
}
