package browser

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func isSandboxRequiredByEnv() bool {
	v := strings.TrimSpace(os.Getenv("EDGEFETCH_REQUIRE_BROWSER_SANDBOX"))
	return v == "1" || strings.EqualFold(v, "true")
}

func isNoSandboxAllowedByEnv() bool {
	v := strings.TrimSpace(os.Getenv("EDGEFETCH_ALLOW_NO_SANDBOX"))
	return v == "1" || strings.EqualFold(v, "true")
}

func isDisableInteractJSByEnv() bool {
	for _, key := range []string{"EDGEFETCH_DISABLE_INTERACT_JS", "CRAWLER_DISABLE_INTERACT_JS"} {
		v := strings.TrimSpace(os.Getenv(key))
		if v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes") || strings.EqualFold(v, "on") {
			return true
		}
	}
	return false
}

// ProbeStartup pre-populates r.browserVersion via `<chromeBin> --version` and probes OS sandbox support on Linux.
// When EDGEFETCH_REQUIRE_BROWSER_SANDBOX is set and the OS sandbox is "off", Available() becomes false.
func (r *Renderer) ProbeStartup(ctx context.Context) {
	if r == nil || r.chromeBin == "" || r.remoteWS != "" || ctx.Err() != nil {
		return
	}
	r.probeOnce.Do(func() {
		vctx, vcancel := context.WithTimeout(ctx, 3*time.Second)
		vcmd := exec.CommandContext(vctx, r.chromeBin, "--version")
		vcmd.Env = buildSanitizedChildEnv("")
		if out, err := vcmd.Output(); err == nil {
			line := strings.TrimSpace(string(out))
			if nl := strings.IndexByte(line, '\n'); nl >= 0 {
				line = strings.TrimSpace(line[:nl])
			}
			if line != "" {
				r.mu.Lock()
				if r.browserVersion == "" {
					r.browserVersion = line
				}
				r.mu.Unlock()
			}
		}
		vcancel()

		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			r.mu.Lock()
			r.sandboxState = "on"
			r.mu.Unlock()
			return
		}
		if runtime.GOOS == "linux" {
			pctx, pcancel := context.WithTimeout(ctx, 4*time.Second)
			_, _ = r.ensureBrowser(pctx)
			pcancel()
			r.mu.Lock()
			if (r.requireSandbox || !r.allowNoSandbox) && r.sandboxState == "off" {
				r.disabledByPolicy = true
			}
			r.mu.Unlock()
		}
	})
}

func buildSanitizedChildEnv(userDir string) []string {
	tmpDir := os.TempDir()
	allowKeys := []string{
		"PATH",
		"LANG",
		"LC_ALL",
		"FONTCONFIG_PATH",
		"FONTCONFIG_FILE",
		"TZ",
		"SYSTEMROOT",
		"SystemRoot",
		"WINDIR",
		"windir",
		"COMSPEC",
		"ComSpec",
		"PATHEXT",
		"PROGRAMFILES",
		"ProgramFiles",
		"PROGRAMFILES(X86)",
		"ProgramFiles(x86)",
		"LOCALAPPDATA",
		"LocalAppData",
		"APPDATA",
		"USERPROFILE",
	}
	seen := make(map[string]bool, len(allowKeys)+4)
	env := make([]string, 0, len(allowKeys)+4)
	for _, k := range allowKeys {
		upper := strings.ToUpper(k)
		if seen[upper] {
			continue
		}
		if v := os.Getenv(k); v != "" {
			seen[upper] = true
			env = append(env, k+"="+v)
		}
	}
	if !seen["PATH"] {
		env = append(env, "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	}
	home := userDir
	if home == "" {
		home = tmpDir
	}
	env = append(env,
		"HOME="+home,
		"TMPDIR="+tmpDir,
		"TEMP="+tmpDir,
		"TMP="+tmpDir,
	)
	return env
}

func buildChromiumLaunchArgsWithSandbox(proxyAddr, userDir string, useSandbox bool) []string {
	proxyFlag := "--proxy-server=http://" + proxyAddr
	profileFlag := "--user-data-dir=" + userDir
	args := []string{
		"--headless=new",
	}
	if !useSandbox {
		args = append(args,
			"--no-sandbox",
			"--disable-setuid-sandbox",
			"--disable-gpu-sandbox",
		)
	}
	args = append(args,
		"--disable-dev-shm-usage",
		"--disable-crash-reporter",
		"--disable-breakpad",
		"--disable-extensions",
		"--disable-component-extensions-with-background-pages",
		"--disable-background-networking",
		"--disable-domain-reliability",
		"--disable-client-side-phishing-detection",
		"--disable-sync",
		"--disable-translate",
		"--disable-default-apps",
		"--disable-quic",
		"--media-router=0",
		"--bwsi",
		"--disable-features=TranslateUI,MediaRouter,DialMediaRouteProvider,CastMediaRouteProvider,CastStreamingWin,GlobalMediaControls,NetworkTimeServiceQuerying,OptimizationHints,OptimizationGuideModelDownloading,OptimizationHintsFetching,PrivacySandboxSettings4",
		"--webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--enforce-webrtc-ip-permission-check",
		"--autoplay-policy=user-gesture-required",
		"--mute-audio",
		"--no-first-run",
		"--no-default-browser-check",
		"--hide-scrollbars",
		"--block-new-web-contents",
		proxyFlag,
		"--proxy-bypass-list=<-loopback>",
		"--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1",
		profileFlag,
	)
	// Pipe transport without TCP: use inherited OS pipes (FD 3 / FD 4) on Linux, macOS, and Windows so neither Go nor
	// Chromium ever opens a listening TCP DevTools socket (eliminating loopback /json/version and bridge races).
	args = append(args, "--remote-debugging-pipe")
	if runtime.GOOS == "linux" && useSandbox && isBrowserEnvTruthy(os.Getenv("EDGEFETCH_ENABLE_BROWSER_WEBGL")) {
		args = append(args,
			"--use-gl=angle",
			"--use-angle=swiftshader",
			"--enable-unsafe-swiftshader",
			"--ignore-gpu-blocklist",
		)
	} else {
		args = append(args, "--disable-gpu", "--disable-gpu-compositing", "--disable-webgl")
	}
	args = append(args, "about:blank")
	return args
}

func isBrowserEnvTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func isSandboxStartupFailureText(s string) bool {
	lower := strings.ToLower(s)
	for _, phrase := range []string{
		"no usable sandbox",
		"without --no-sandbox is not supported",
		"failed to move to new namespace",
		"setuid sandbox is not running as root",
		"suid sandbox helper binary was found, but is not configured correctly",
		"namespace sandbox failed",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	if !strings.Contains(lower, ":fatal:") {
		return false
	}
	// Require EPERM/EACCES on :fatal: lines so transient EMFILE ("Too many open files") or ENOMEM in credentials.cc
	// never permanently latches r.sandboxFallback = true (--no-sandbox).
	if !strings.Contains(lower, "operation not permitted") && !strings.Contains(lower, "permission denied") {
		return false
	}
	for _, marker := range []string{
		"zygote_host_impl_linux",
		"sandbox_linux",
		"sandbox_host_linux",
		"credentials.cc",
		"setuid sandbox",
		"namespace sandbox",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func isLinuxProcessZombieOrDead(pid int) bool {
	if runtime.GOOS != "linux" || pid <= 0 {
		return false
	}
	raw, err := readProcFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	rparen := bytes.LastIndexByte(raw, ')')
	if rparen < 0 || rparen+2 >= len(raw) {
		return false
	}
	rest := strings.Fields(string(raw[rparen+1:]))
	return len(rest) > 0 && (rest[0] == "Z" || rest[0] == "X" || rest[0] == "x")
}

func isSandboxStartupFailure(err error) bool {
	if err == nil {
		return false
	}
	return isSandboxStartupFailureText(err.Error())
}

// isEarlyChromiumExit reports a Chromium process that exited during startup before advertising its DevTools pipe,
// excluding sandbox failures (those are handled by the sandbox fallback and would fail the same way again) and
// startup timeouts (whose error text differs).
func isEarlyChromiumExit(err error) bool {
	if err == nil || isSandboxStartupFailure(err) {
		return false
	}
	return strings.Contains(err.Error(), "chromium exited before advertising DevTools pipe endpoint")
}

func linuxSandboxBlockedByHostPolicy() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if attr, err := readProcFile("/proc/self/attr/current"); err == nil {
		attrLower := strings.ToLower(strings.TrimSpace(string(attr)))
		if strings.Contains(attrLower, "edgefetch_fat") ||
			strings.HasPrefix(attrLower, "edgefetch ") ||
			strings.Contains(attrLower, "_edgefetch ") ||
			strings.HasSuffix(attrLower, "_edgefetch") ||
			attrLower == "edgefetch" {
			return true
		}
	}
	if cloneVal, err := readProcFile("/proc/sys/kernel/unprivileged_userns_clone"); err == nil {
		if strings.TrimSpace(string(cloneVal)) == "0" {
			return true
		}
	}
	return false
}

func (r *Renderer) launchAndDialPipeLocked(ctx context.Context, userDir string, args []string, startupWait time.Duration) (*exec.Cmd, string, *cdpConn, error) {
	cmd, toChromeWrite, fromChromeRead, stderr, err := startBrowserPipeProcess(r.chromeBin, args, buildSanitizedChildEnv(userDir))
	if err != nil {
		_ = os.RemoveAll(userDir)
		return nil, "", nil, err
	}

	var (
		connHolder     atomic.Pointer[cdpConn]
		earlyCrashMu   sync.Mutex
		earlyCrash     string
		closePipesOnce sync.Once
	)
	closePipes := func() {
		closePipesOnce.Do(func() {
			_ = toChromeWrite.Close()
			_ = fromChromeRead.Close()
			_ = stderr.Close()
		})
	}
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			txt := sc.Text()
			if c := connHolder.Load(); c != nil {
				c.setCrashReason(txt)
			} else {
				earlyCrashMu.Lock()
				earlyCrash = startupReason(earlyCrash, txt)
				earlyCrashMu.Unlock()
				if strings.Contains(txt, ":FATAL:") || isSandboxStartupFailureText(txt) {
					_ = toChromeWrite.Close()
					_ = fromChromeRead.Close()
				}
			}
		}
		_, _ = io.Copy(io.Discard, stderr)
	}()

	var teardownOnce sync.Once
	conn := newPipeCDPConn(toChromeWrite, fromChromeRead, func() {
		teardownOnce.Do(func() {
			_ = toChromeWrite.Close()
			_ = fromChromeRead.Close()
			select {
			case <-stderrDone:
			case <-time.After(250 * time.Millisecond):
			}
			closePipes()
			if c := connHolder.Load(); c != nil {
				earlyCrashMu.Lock()
				ec := earlyCrash
				earlyCrashMu.Unlock()
				if ec != "" {
					c.setCrashReason(ec)
				}
			}
		})
	})

	probeCtx, probeCancel := context.WithTimeout(ctx, startupWait)
	probeDone := make(chan struct{})
	var probeWG sync.WaitGroup
	if cmd.Process != nil {
		pid := cmd.Process.Pid
		probeWG.Add(1)
		go func() {
			defer probeWG.Done()
			ticker := time.NewTicker(50 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-probeDone:
					return
				case <-probeCtx.Done():
					return
				case <-ticker.C:
					if isLinuxProcessZombieOrDead(pid) {
						_ = conn.close()
						return
					}
				}
			}
		}()
	}
	var verOut struct {
		Product string `json:"product"`
	}
	probeErr := conn.call(probeCtx, "", "Browser.getVersion", nil, &verOut)
	close(probeDone)
	probeCancel()
	probeWG.Wait()
	if probeErr != nil {
		_ = conn.close()
		closePipes()
		killBrowserProcessGroup(cmd)
		_ = os.RemoveAll(userDir)
		if ctx.Err() != nil {
			return nil, "", nil, ctx.Err()
		}
		select {
		case <-stderrDone:
		case <-time.After(250 * time.Millisecond):
		}
		earlyCrashMu.Lock()
		reason := earlyCrash
		earlyCrashMu.Unlock()
		if errors.Is(probeErr, context.DeadlineExceeded) && reason == "" {
			return nil, "", nil, errors.New("timed out waiting for chromium DevTools endpoint")
		}
		msg := "chromium exited before advertising DevTools pipe endpoint"
		if reason != "" {
			msg += ": " + reason
		} else {
			msg += ": " + probeErr.Error()
		}
		return nil, "", nil, errors.New(msg)
	}
	if prod := strings.TrimSpace(verOut.Product); prod != "" {
		r.browserVersion = prod
	}
	_ = os.Remove(filepath.Join(userDir, "DevToolsActivePort"))
	earlyCrashMu.Lock()
	if earlyCrash != "" {
		conn.setCrashReason(earlyCrash)
	}
	earlyCrashMu.Unlock()
	connHolder.Store(conn)
	return cmd, userDir, conn, nil
}

// writeChromiumProfilePreferences seeds Default/Preferences before Chromium starts with download restrictions set
// to disallow all downloads and network_prediction_options=2 (NETWORK_PREDICTION_NEVER) to disable Speculation Rules
// prefetch/prerender, DNS prefetch, and TCP preconnect outside the Document guard.
func writeChromiumProfilePreferences(userDir string) error {
	defaultDir := filepath.Join(userDir, "Default")
	if err := os.MkdirAll(defaultDir, 0o700); err != nil {
		return err
	}
	prefsPath := filepath.Join(defaultDir, "Preferences")
	return os.WriteFile(prefsPath, []byte(`{"download":{"download_restrictions":3,"prompt_for_download":true},"net":{"network_prediction_options":2}}`), 0o600)
}

func (r *Renderer) launchAndDialLocked(ctx context.Context, proxyAddr string, useSandbox bool, startupWait time.Duration) (*exec.Cmd, string, *cdpConn, error) {
	userDir, err := os.MkdirTemp("", "edgefetch-chrome-*")
	if err != nil {
		return nil, "", nil, err
	}
	if err := hardenUserDataDir(userDir); err != nil {
		_ = os.RemoveAll(userDir)
		return nil, "", nil, err
	}
	if err := writeChromiumProfilePreferences(userDir); err != nil {
		_ = os.RemoveAll(userDir)
		return nil, "", nil, err
	}

	args := buildChromiumLaunchArgsWithSandbox(proxyAddr, userDir, useSandbox)
	var tailFlags []string
	if ua := strings.TrimSpace(r.userAgent); ua != "" {
		// Set the process-wide default User-Agent before Chromium creates any target so popups,
		// cross-origin iframes (OOPIFs), and favicons identify as EdgeFetch from byte 0.
		tailFlags = append(tailFlags, "--user-agent="+ua)
	}
	if len(r.extraFlags) > 0 {
		tailFlags = append(tailFlags, r.extraFlags...)
	}
	if len(tailFlags) > 0 {
		// Insert extra flags before the trailing "about:blank" positional argument.
		tail := args[len(args)-1]
		args = append(append([]string(nil), args[:len(args)-1]...), tailFlags...)
		args = append(args, tail)
	}
	return r.launchAndDialPipeLocked(ctx, userDir, args, startupWait)
}

func (r *Renderer) canFallbackToNoSandboxLocked() bool {
	return !r.requireSandbox && r.allowNoSandbox
}

func (r *Renderer) ensureBrowser(ctx context.Context) (*cdpConn, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errors.New("renderer closed")
	}
	if r.disabledByPolicy {
		return nil, ErrBrowserUnavailable
	}
	if r.cdp != nil && !r.cdp.isClosed() {
		if !(r.taintedByHeaders && r.activeRuns <= 1 && len(r.sessions) == 0) {
			return r.cdp, nil
		}
	}
	r.shutdownLocked()

	if r.remoteWS != "" {
		conn, err := dialCDP(ctx, r.remoteWS)
		if err != nil {
			return nil, err
		}
		if err := r.enableBrowserDocumentGuardLocked(ctx, conn); err != nil {
			_ = conn.close()
			return nil, err
		}
		r.cdp = conn
		r.lastUsedAt = time.Now()
		interval := idleReaperInterval
		go r.idleReaperLoop(conn, interval)
		return conn, nil
	}

	useSandbox := true
	if runtime.GOOS == "linux" {
		if !r.sandboxFallback && linuxSandboxBlockedByHostPolicy() {
			if !r.canFallbackToNoSandboxLocked() {
				r.sandboxState = "off"
				r.disabledByPolicy = true
				if r.log != nil {
					r.log.Warn("browser_sandbox_disabled",
						slog.String("bin", r.chromeBin),
						slog.String("reason", "host MAC/userns policy blocks the Chromium sandbox; enable allow_no_sandbox_browser: true in Home Assistant add-on Configuration, mount deploy/seccomp/chromium-sandbox.json, or set EDGEFETCH_ALLOW_NO_SANDBOX=1"))
				}
				if r.requireSandbox {
					return nil, errors.New("chromium OS sandbox unavailable under host MAC/userns policy and EDGEFETCH_REQUIRE_BROWSER_SANDBOX is set")
				}
				return nil, errors.New("chromium OS sandbox unavailable under host MAC/userns policy (enable allow_no_sandbox_browser: true on Home Assistant OS, configure deploy/seccomp/chromium-sandbox.json, or set EDGEFETCH_ALLOW_NO_SANDBOX=1)")
			}
			r.sandboxFallback = true
			r.sandboxState = "off"
			if r.log != nil {
				r.log.Warn("browser_sandbox_fallback",
					slog.String("bin", r.chromeBin),
					slog.String("reason", "host MAC/userns policy blocks the Chromium sandbox (pre-check; EDGEFETCH_ALLOW_NO_SANDBOX=1)"))
			}
		}
		useSandbox = !r.sandboxFallback
	}

	proxy, err := NewSSRFProxy(r.allow, r.proxyDial)
	if err != nil {
		return nil, err
	}

	waitBudget := 25 * time.Second
	firstAttemptWait := waitBudget
	if useSandbox && runtime.GOOS == "linux" {
		if dl, ok := ctx.Deadline(); ok {
			if half := time.Until(dl) / 2; half > 2*time.Second && half < firstAttemptWait {
				firstAttemptWait = half
			}
		}
	}
	cmd, userDir, conn, launchErr := r.launchAndDialLocked(ctx, proxy.Addr(), useSandbox, firstAttemptWait)
	relaunched := false
	if launchErr != nil && runtime.GOOS == "linux" && useSandbox && ctx.Err() == nil && isSandboxStartupFailure(launchErr) {
		if !r.canFallbackToNoSandboxLocked() {
			r.sandboxState = "off"
			r.disabledByPolicy = true
			_ = proxy.Close()
			if r.log != nil {
				r.log.Warn("browser_sandbox_disabled",
					slog.String("bin", r.chromeBin),
					slog.String("reason", launchErr.Error()))
			}
			if r.requireSandbox {
				return nil, fmt.Errorf("chromium OS sandbox failed and EDGEFETCH_REQUIRE_BROWSER_SANDBOX is set: %w", launchErr)
			}
			return nil, fmt.Errorf("chromium OS sandbox failed (configure deploy/seccomp/chromium-sandbox.json or set EDGEFETCH_ALLOW_NO_SANDBOX=1): %w", launchErr)
		}
		r.sandboxFallback = true
		r.sandboxState = "off"
		if r.log != nil {
			r.log.Warn("browser_sandbox_fallback",
				slog.String("bin", r.chromeBin),
				slog.String("reason", launchErr.Error()))
		}
		useSandbox = false
		relaunched = true
		cmd, userDir, conn, launchErr = r.launchAndDialLocked(ctx, proxy.Addr(), false, waitBudget)
	}
	// Chromium occasionally dies during startup before opening its DevTools pipe (seen on loaded CI runners, with only
	// routine stderr such as a DBus warning). Relaunch once, in the SAME sandbox mode (this never weakens the sandbox),
	// and only for that fast early exit: a startup timeout is not retried, so a hung launch never doubles the wait.
	if launchErr != nil && !relaunched && ctx.Err() == nil && isEarlyChromiumExit(launchErr) {
		if r.log != nil {
			r.log.Warn("browser_launch_retry",
				slog.String("bin", r.chromeBin),
				slog.Bool("sandbox", useSandbox),
				slog.String("reason", launchErr.Error()))
		}
		cmd, userDir, conn, launchErr = r.launchAndDialLocked(ctx, proxy.Addr(), useSandbox, waitBudget)
	}
	if launchErr != nil {
		_ = proxy.Close()
		return nil, launchErr
	}

	if useSandbox {
		r.sandboxState = "on"
	} else {
		r.sandboxState = "off"
	}

	var verOut struct {
		Product string `json:"product"`
	}
	vctx, vcancel := context.WithTimeout(ctx, 2*time.Second)
	if vErr := conn.call(vctx, "", "Browser.getVersion", nil, &verOut); vErr == nil {
		if prod := strings.TrimSpace(verOut.Product); prod != "" {
			r.browserVersion = prod
		}
	}
	vcancel()

	if err := r.enableBrowserDocumentGuardLocked(ctx, conn); err != nil {
		_ = conn.close()
		killBrowserProcessGroup(cmd)
		_ = proxy.Close()
		_ = os.RemoveAll(userDir)
		return nil, err
	}
	r.proxy = proxy
	r.cmd = cmd
	r.userDataDir = userDir
	r.cdp = conn
	r.lastUsedAt = time.Now()
	if r.log != nil {
		r.log.Info("browser_started",
			slog.String("bin", r.chromeBin),
			slog.String("proxy", proxy.Addr()),
			slog.String("sandbox", r.sandboxState),
			slog.String("version", r.browserVersion))
	}
	interval := idleReaperInterval
	go r.idleReaperLoop(conn, interval)
	return conn, nil
}

func (r *Renderer) idleReaperLoop(target *cdpConn, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-target.closeCh:
			r.mu.Lock()
			if !r.closed && r.cdp == target {
				r.shutdownLocked()
			}
			r.mu.Unlock()
			return
		case <-ticker.C:
			r.mu.Lock()
			if r.closed || r.cdp != target {
				r.mu.Unlock()
				return
			}
			now := time.Now()
			var expired []*retainedSession
			for id, s := range r.sessions {
				if now.Sub(s.lastUsed) > sessionIdleTTL {
					s.closed = true
					s.stopFetch()
					expired = append(expired, s)
					delete(r.sessions, id)
					delete(r.activeByTarget, s.targetID)
				}
			}
			r.mu.Unlock()
			for _, s := range expired {
				cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = target.call(cctx, "", "Target.closeTarget", map[string]any{"targetId": s.targetID}, nil)
				_ = target.call(cctx, "", "Target.disposeBrowserContext", map[string]any{"browserContextId": s.browserContextID}, nil)
				cancel()
			}
			r.mu.Lock()
			if r.closed || r.cdp != target {
				r.mu.Unlock()
				return
			}
			if r.activeRuns == 0 && len(r.sessions) == 0 && (r.taintedByHeaders || now.Sub(r.lastUsedAt) >= browserIdleTTL) {
				if r.log != nil {
					r.log.Info("browser_idle_shutdown", slog.Duration("idle", now.Sub(r.lastUsedAt)))
				}
				r.shutdownLocked()
				r.mu.Unlock()
				return
			}
			r.mu.Unlock()
		}
	}
}

func (r *Renderer) shutdownLocked() {
	for _, s := range r.sessions {
		s.stopFetch()
	}
	r.sessions = make(map[string]*retainedSession)
	r.activeByTarget = make(map[string]*retainedSession)
	r.taintedByHeaders = false
	if r.cdp != nil {
		_ = r.cdp.close()
		r.cdp = nil
	}
	if r.cmd != nil {
		killBrowserProcessGroup(r.cmd)
		r.cmd = nil
	}
	if r.proxy != nil {
		_ = r.proxy.Close()
		r.proxy = nil
	}
	if r.userDataDir != "" {
		_ = os.RemoveAll(r.userDataDir)
		r.userDataDir = ""
	}
}

// startupReason keeps the most useful stderr line from a Chromium that failed to start: its last FATAL line, else its
// last line. Chromium logs many harmless errors (no D-Bus, no Vulkan) first, so a FATAL line wins once seen.
func startupReason(current, line string) string {
	line = strings.TrimSpace(line)
	if line == "" {
		return current
	}
	if len(line) > 300 {
		line = line[:300]
	}
	if strings.Contains(line, ":FATAL:") || isSandboxStartupFailureText(line) {
		return line
	}
	if strings.Contains(current, ":FATAL:") || isSandboxStartupFailureText(current) {
		return current
	}
	return line
}
