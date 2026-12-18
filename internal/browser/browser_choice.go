package browser

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// BrowserEnv names the installed browser a node renders with: auto (default), chrome, chromium, edge, brave, opera or
// vivaldi. It is a startup switch (also --browser=<name>); EDGEFETCH_CHROME_BIN, a full path, still wins over it.
// Every choice is Chromium-based, because the renderer speaks the Chrome DevTools Protocol. Firefox no longer
// supports that protocol.
const BrowserEnv = "EDGEFETCH_BROWSER"

type browserFlavor struct {
	// path lists executable names looked up on PATH.
	path []string
	// windows lists paths under Program Files, Program Files (x86) and LocalAppData.
	windows []string
	// darwin lists paths under /Applications and ~/Applications.
	darwin []string
}

var browserFlavors = map[string]browserFlavor{
	"chrome": {
		path:    []string{"google-chrome-stable", "google-chrome", "chrome"},
		windows: []string{filepath.Join("Google", "Chrome", "Application", "chrome.exe")},
		darwin:  []string{"Google Chrome.app/Contents/MacOS/Google Chrome"},
	},
	"chromium": {
		path:    []string{"chromium-browser", "chromium"},
		windows: []string{filepath.Join("Chromium", "Application", "chrome.exe")},
		darwin:  []string{"Chromium.app/Contents/MacOS/Chromium"},
	},
	"edge": {
		path:    []string{"microsoft-edge-stable", "microsoft-edge", "msedge"},
		windows: []string{filepath.Join("Microsoft", "Edge", "Application", "msedge.exe")},
		darwin:  []string{"Microsoft Edge.app/Contents/MacOS/Microsoft Edge"},
	},
	"brave": {
		path:    []string{"brave-browser", "brave"},
		windows: []string{filepath.Join("BraveSoftware", "Brave-Browser", "Application", "brave.exe")},
		darwin:  []string{"Brave Browser.app/Contents/MacOS/Brave Browser"},
	},
	"opera": {
		path:    []string{"opera"},
		windows: []string{filepath.Join("Programs", "Opera", "opera.exe"), filepath.Join("Opera", "opera.exe")},
		darwin:  []string{"Opera.app/Contents/MacOS/Opera"},
	},
	"vivaldi": {
		path:    []string{"vivaldi-stable", "vivaldi"},
		windows: []string{filepath.Join("Vivaldi", "Application", "vivaldi.exe")},
		darwin:  []string{"Vivaldi.app/Contents/MacOS/Vivaldi"},
	},
}

// browserAliases maps other spellings to a flavor.
var browserAliases = map[string]string{
	"google-chrome": "chrome", "googlechrome": "chrome",
	"msedge": "edge", "microsoft-edge": "edge",
	"brave-browser": "brave",
}

var (
	browserPrefMu sync.Mutex
	browserPref   *string // set by SetBrowserPreference; nil reads BrowserEnv
)

// BrowserChoices lists the accepted browser names, sorted, with "auto" first.
func BrowserChoices() []string {
	out := make([]string, 0, len(browserFlavors))
	for k := range browserFlavors {
		out = append(out, k)
	}
	sort.Strings(out)
	return append([]string{"auto"}, out...)
}

// NormalizeBrowserChoice returns the flavor name for raw, "" for auto (or empty), and an error for a name the
// renderer cannot drive.
func NormalizeBrowserChoice(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" || v == "auto" {
		return "", nil
	}
	if a, ok := browserAliases[v]; ok {
		v = a
	}
	if _, ok := browserFlavors[v]; ok {
		return v, nil
	}
	if v == "firefox" || v == "mozilla" || v == "safari" {
		return "", fmt.Errorf("browser %q is not supported: the renderer needs a Chromium-based browser (Chrome DevTools Protocol); choose one of %s", raw, strings.Join(BrowserChoices(), ", "))
	}
	return "", fmt.Errorf("unknown browser %q; choose one of %s", raw, strings.Join(BrowserChoices(), ", "))
}

// SetBrowserPreference sets the browser choice for this process (the --browser flag). It overrides BrowserEnv.
func SetBrowserPreference(raw string) error {
	v, err := NormalizeBrowserChoice(raw)
	if err != nil {
		return err
	}
	browserPrefMu.Lock()
	browserPref = &v
	browserPrefMu.Unlock()
	return nil
}

// BrowserPreference returns the chosen flavor, or "" for auto. An unknown BrowserEnv value counts as auto here;
// ValidateBrowserEnv reports it at startup.
func BrowserPreference() string {
	browserPrefMu.Lock()
	p := browserPref
	browserPrefMu.Unlock()
	if p != nil {
		return *p
	}
	v, err := NormalizeBrowserChoice(os.Getenv(BrowserEnv))
	if err != nil {
		return ""
	}
	return v
}

// ValidateBrowserEnv reports an EDGEFETCH_BROWSER value the renderer cannot use.
func ValidateBrowserEnv() error {
	_, err := NormalizeBrowserChoice(os.Getenv(BrowserEnv))
	return err
}

// findBrowserFlavor returns the installed executable of one flavor, or "".
func findBrowserFlavor(name string) string {
	fl, ok := browserFlavors[name]
	if !ok {
		return ""
	}
	var snapFallback string
	for _, candidate := range fl.path {
		if p, err := exec.LookPath(candidate); err == nil {
			if runtime.GOOS == "linux" && isLinuxSnapWrapper(p) {
				if snapFallback == "" {
					snapFallback = p
				}
				continue
			}
			return p
		}
	}
	if snapFallback != "" {
		return snapFallback
	}
	var roots, rels []string
	switch runtime.GOOS {
	case "windows":
		for _, envKey := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if dir := strings.TrimSpace(os.Getenv(envKey)); dir != "" {
				roots = append(roots, dir)
			}
		}
		rels = fl.windows
	case "darwin":
		roots = []string{"/Applications"}
		if home, _ := os.UserHomeDir(); home != "" {
			roots = append(roots, filepath.Join(home, "Applications"))
		}
		rels = fl.darwin
	}
	for _, r := range roots {
		for _, rel := range rels {
			cand := filepath.Join(r, rel)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
	}
	return ""
}

// BrowserSelection describes the executable FindChromeBinary picks and why, for startup logs and `edgefetch doctor`.
type BrowserSelection struct {
	Path      string
	Preferred string // the chosen flavor, "" for auto
	// PreferredMissing is true when a flavor was chosen but is not installed, so another browser (or none) is used.
	PreferredMissing bool
	FromEnvPath      bool // EDGEFETCH_CHROME_BIN supplied the path
}

// SelectBrowser resolves the render browser: EDGEFETCH_CHROME_BIN, then the chosen flavor, then the auto search.
func SelectBrowser() BrowserSelection {
	if p := customChromeBin(); p != "" {
		return BrowserSelection{Path: p, Preferred: BrowserPreference(), FromEnvPath: true}
	}
	pref := BrowserPreference()
	if pref != "" {
		if p := findBrowserFlavor(pref); p != "" {
			return BrowserSelection{Path: p, Preferred: pref}
		}
		return BrowserSelection{Path: findAnyBrowser(), Preferred: pref, PreferredMissing: true}
	}
	return BrowserSelection{Path: findAnyBrowser()}
}

func customChromeBin() string {
	custom := strings.TrimSpace(os.Getenv("EDGEFETCH_CHROME_BIN"))
	if custom == "" {
		return ""
	}
	if p, err := exec.LookPath(custom); err == nil {
		return p
	}
	if st, err := os.Stat(custom); err == nil && !st.IsDir() {
		return custom
	}
	return ""
}

// FindChromeBinary locates an installed headless Chromium/Chrome/Edge/Brave executable across Linux, macOS, and Windows,
// enabling a ~8 MB desktop binary download to render JavaScript (`browser-v1` + `interact-v1`) using pre-installed OS browsers.
// EDGEFETCH_CHROME_BIN (a path) wins, then the EDGEFETCH_BROWSER / --browser choice (see SelectBrowser), then the
// auto search below.
func FindChromeBinary() string {
	return SelectBrowser().Path
}

// findAnyBrowser is the auto search: the first installed Chromium-based browser in a fixed order per OS.
func findAnyBrowser() string {
	var snapFallback string
	for _, candidate := range []string{
		"chromium-browser",
		"chromium",
		"google-chrome-stable",
		"google-chrome",
		"msedge",
		"brave-browser",
		"brave",
	} {
		if p, err := exec.LookPath(candidate); err == nil {
			if runtime.GOOS == "linux" && isLinuxSnapWrapper(p) {
				if snapFallback == "" {
					snapFallback = p
				}
				continue
			}
			return p
		}
	}
	if snapFallback != "" {
		return snapFallback
	}

	switch runtime.GOOS {
	case "windows":
		var roots []string
		for _, envKey := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if dir := strings.TrimSpace(os.Getenv(envKey)); dir != "" {
				roots = append(roots, dir)
			}
		}
		relPaths := []string{
			filepath.Join("Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join("Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join("BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
			filepath.Join("Chromium", "Application", "chrome.exe"),
		}
		for _, r := range roots {
			for _, rel := range relPaths {
				cand := filepath.Join(r, rel)
				if st, err := os.Stat(cand); err == nil && !st.IsDir() {
					return cand
				}
			}
		}
	case "darwin":
		home, _ := os.UserHomeDir()
		appRoots := []string{"/Applications"}
		if home != "" {
			appRoots = append(appRoots, filepath.Join(home, "Applications"))
		}
		appBins := []string{
			"Google Chrome.app/Contents/MacOS/Google Chrome",
			"Chromium.app/Contents/MacOS/Chromium",
			"Brave Browser.app/Contents/MacOS/Brave Browser",
			"Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
		for _, r := range appRoots {
			for _, rel := range appBins {
				cand := filepath.Join(r, rel)
				if st, err := os.Stat(cand); err == nil && !st.IsDir() {
					return cand
				}
			}
		}
	}
	return ""
}

func isLinuxSnapWrapper(binPath string) bool {
	if strings.Contains(binPath, "/snap/") {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(binPath); err == nil && strings.Contains(resolved, "/snap/") {
		return true
	}
	st, err := os.Stat(binPath)
	if err != nil || st.IsDir() || st.Size() > 8192 {
		return false
	}
	raw, err := os.ReadFile(binPath)
	if err != nil {
		return false
	}
	s := string(raw)
	return strings.HasPrefix(s, "#!") && (strings.Contains(s, "snap run ") || strings.Contains(s, "/snap/bin/"))
}
