package browser

import (
	"runtime"
	"strings"
)

// MeasureLinuxBrowserConfinement inspects the running Linux process's kernel confinement controls (AppArmor/SELinux
// MAC profile via /proc/self/attr/apparmor/current or /proc/self/attr/current, and seccomp filter mode via
// /proc/self/status) and returns a truthful summary label combined with the active loopback SSRF CONNECT proxy.
// On non-Linux hosts, or when neither an enforcing MAC profile nor a seccomp filter is detected, it reports that
// honestly rather than assuming container MAC confinement.
func MeasureLinuxBrowserConfinement() string {
	if runtime.GOOS != "linux" {
		return "loopback-proxy"
	}
	var apparmorAttr, procAttr, procStatus string
	if raw, err := readProcFile("/proc/self/attr/apparmor/current"); err == nil {
		apparmorAttr = string(raw)
	}
	if raw, err := readProcFile("/proc/self/attr/current"); err == nil {
		procAttr = string(raw)
	}
	if raw, err := readProcFile("/proc/self/status"); err == nil {
		procStatus = string(raw)
	}
	return parseLinuxBrowserConfinement(apparmorAttr, procAttr, procStatus)
}

func parseLinuxBrowserConfinement(apparmorAttr, procAttr, procStatus string) string {
	macToken := parseLinuxMACToken(apparmorAttr)
	if macToken == "" {
		macToken = parseLinuxMACToken(procAttr)
	}
	hasSeccomp := parseLinuxSeccompFilter(procStatus)

	parts := make([]string, 0, 3)
	if macToken != "" {
		parts = append(parts, macToken)
	}
	if hasSeccomp {
		parts = append(parts, "seccomp")
	}
	if len(parts) == 0 || (len(parts) == 1 && parts[0] == "mac-complain") {
		if len(parts) == 0 {
			parts = append(parts, "unconfined")
		}
	}
	parts = append(parts, "loopback-proxy")
	return strings.Join(parts, "+")
}

func parseLinuxMACToken(raw string) string {
	cleaned := strings.TrimSpace(strings.TrimRight(raw, "\x00\r\n"))
	if cleaned == "" {
		return ""
	}
	lower := strings.ToLower(cleaned)
	if lower == "unconfined" || lower == "kernel" || lower == "none" {
		return ""
	}
	if strings.HasSuffix(lower, "(complain)") {
		return "mac-complain"
	}
	if strings.HasSuffix(lower, "(unconfined)") {
		return ""
	}
	// SELinux context: user:role:type[:level] (e.g. system_u:system_r:container_t:s0:c1,c2)
	if strings.Count(cleaned, ":") >= 2 && !strings.Contains(cleaned, " ") {
		fields := strings.Split(cleaned, ":")
		if len(fields) >= 3 {
			seType := strings.ToLower(strings.TrimSpace(fields[2]))
			if seType == "" || seType == "unconfined_t" || seType == "spc_t" || seType == "kernel_t" {
				return ""
			}
			if tok := sanitizeConfinementProfile(seType); tok != "" {
				return "selinux:" + tok
			}
		}
		return ""
	}
	// AppArmor profile: "<profile> (enforce)" or "<profile>"
	profile := lower
	if strings.HasSuffix(profile, "(enforce)") {
		profile = strings.TrimSpace(strings.TrimSuffix(profile, "(enforce)"))
	}
	if profile == "" || profile == "unconfined" || profile == "kernel" {
		return ""
	}
	if tok := sanitizeConfinementProfile(profile); tok != "" {
		return "apparmor:" + tok
	}
	return ""
}

func sanitizeConfinementProfile(raw string) string {
	var sb strings.Builder
	for i := 0; i < len(raw) && sb.Len() < 40; i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' {
			sb.WriteByte(c)
		} else if c == '/' || c == ':' || c == ' ' {
			sb.WriteByte('-')
		}
	}
	return strings.Trim(sb.String(), "-._")
}

func parseLinuxSeccompFilter(procStatus string) bool {
	for _, line := range strings.Split(procStatus, "\n") {
		if !strings.HasPrefix(line, "Seccomp:") {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(line, "Seccomp:"))
		return val == "2"
	}
	return false
}
