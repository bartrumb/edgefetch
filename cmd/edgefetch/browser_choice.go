package main

import (
	"log/slog"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
)

// browserFlagPrefix picks the installed browser a node renders with (same values as EDGEFETCH_BROWSER).
const browserFlagPrefix = "--browser="

// takeValueFlag removes every `prefix<value>` argument after the program name and returns the last value.
func takeValueFlag(args []string, prefix string) (rest []string, val string, found bool) {
	rest = make([]string, 0, len(args))
	for i, a := range args {
		if i > 0 && strings.HasPrefix(a, prefix) {
			val, found = strings.TrimSpace(strings.TrimPrefix(a, prefix)), true
			continue
		}
		rest = append(rest, a)
	}
	return rest, val, found
}

// applyBrowserChoice checks EDGEFETCH_BROWSER and applies --browser=<name>, which wins over it.
func applyBrowserChoice(flagVal string, hasFlag bool) error {
	if hasFlag {
		return browser.SetBrowserPreference(flagVal)
	}
	return browser.ValidateBrowserEnv()
}

// logBrowserSelection records which browser renders pages, and warns when the chosen one is not installed.
func logBrowserSelection(log *slog.Logger) {
	sel := browser.SelectBrowser()
	pref := sel.Preferred
	if pref == "" {
		pref = "auto"
	}
	if sel.PreferredMissing {
		log.Warn("render_browser_missing", slog.String("browser", pref), slog.String("using", sel.Path))
		return
	}
	if sel.Path != "" {
		log.Info("render_browser", slog.String("browser", pref), slog.String("path", sel.Path))
	}
}
