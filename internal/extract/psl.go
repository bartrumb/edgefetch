package extract

import (
	"bufio"
	"strings"
	"sync"
)

type pslTable struct {
	exact     map[string]bool
	wildcards map[string]bool
	exception map[string]bool
}

var (
	pslOnce   sync.Once
	globalPSL *pslTable
)

func loadPSL() *pslTable {
	pslOnce.Do(func() {
		f, err := embeddedManifestFS.Open("manifests/public_suffix_list.dat")
		if err != nil {
			panic("extract: read embedded manifests/public_suffix_list.dat: " + err.Error())
		}
		defer f.Close()
		t := &pslTable{
			exact:     make(map[string]bool, 10240),
			wildcards: make(map[string]bool, 384),
			exception: make(map[string]bool, 16),
		}
		inPrivate := false
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, "//") {
				if strings.Contains(line, "===BEGIN PRIVATE DOMAINS===") {
					inPrivate = true
				} else if strings.Contains(line, "===END PRIVATE DOMAINS===") {
					inPrivate = false
				}
				continue
			}
			switch {
			case strings.HasPrefix(line, "!"):
				t.exception[line[1:]] = inPrivate
			case strings.HasPrefix(line, "*."):
				t.wildcards[line[2:]] = inPrivate
			default:
				t.exact[line] = inPrivate
			}
		}
		if sErr := scanner.Err(); sErr != nil {
			panic("extract: scan embedded manifests/public_suffix_list.dat: " + sErr.Error())
		}
		globalPSL = t
	})
	return globalPSL
}

func normalizePSLHostLabels(rawHost string) ([]string, bool) {
	clean := strings.ToLower(strings.TrimSpace(rawHost))
	if clean == "" || strings.HasPrefix(clean, ".") {
		return nil, false
	}
	clean = strings.TrimRight(clean, ".")
	if clean == "" {
		return nil, false
	}
	labels := strings.Split(clean, ".")
	for _, l := range labels {
		if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return nil, false
		}
		for i := 0; i < len(l); i++ {
			c := l[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return nil, false
			}
		}
	}
	tld := labels[len(labels)-1]
	if tld[0] >= '0' && tld[0] <= '9' {
		return nil, false
	}
	return labels, true
}

func matchPSL(labels []string) (suffixLen int, isPrivate bool) {
	t := loadPSL()
	suffixLen = 1
	for i := 0; i < len(labels); i++ {
		cand := strings.Join(labels[i:], ".")
		rem := len(labels) - i
		if excPriv, ok := t.exception[cand]; ok {
			return rem - 1, excPriv
		}
		if exactPriv, ok := t.exact[cand]; ok && rem > suffixLen {
			suffixLen = rem
			isPrivate = exactPriv
		}
		if i > 0 {
			if wildPriv, ok := t.wildcards[cand]; ok && rem+1 > suffixLen {
				suffixLen = rem + 1
				isPrivate = wildPriv
			}
		}
	}
	return suffixLen, isPrivate
}

// GetRegistrableDomain returns the eTLD+1 registrable domain (or "" if host is itself a public/private suffix or invalid).
func GetRegistrableDomain(host string) string {
	labels, ok := normalizePSLHostLabels(host)
	if !ok {
		return ""
	}
	suffixLen, _ := matchPSL(labels)
	if len(labels) <= suffixLen {
		return ""
	}
	return strings.Join(labels[len(labels)-suffixLen-1:], ".")
}

// IsPublicOrPrivateSuffix reports whether host is itself a public or private suffix (or unregistrable).
func IsPublicOrPrivateSuffix(host string) bool {
	return GetRegistrableDomain(host) == ""
}

// HasPrivateSharedHostingSuffix reports whether host matches a rule from the Mozilla PSL PRIVATE DOMAINS section.
func HasPrivateSharedHostingSuffix(host string) bool {
	labels, ok := normalizePSLHostLabels(host)
	if !ok {
		return false
	}
	_, isPrivate := matchPSL(labels)
	if isPrivate {
		return true
	}
	return loadPSL().wildcards[strings.Join(labels, ".")]
}

var (
	pslPrivateParentsOnce sync.Once
	pslPrivateParents     map[string]bool
)

// IsParentOfPrivateSuffix reports whether a rule of the PSL PRIVATE DOMAINS section lies at or below host, as
// `s3.amazonaws.com` lies below `amazonaws.com`. Such a host can be a registrable domain of its own, but names under it
// belong to unrelated tenants, so a rule that also covers its subdomains must not name it.
func IsParentOfPrivateSuffix(host string) bool {
	labels, ok := normalizePSLHostLabels(host)
	if !ok {
		return false
	}
	pslPrivateParentsOnce.Do(func() {
		t := loadPSL()
		parents := make(map[string]bool, 2048)
		add := func(rule string, private bool) {
			for private && rule != "" {
				parents[rule] = true
				_, rule, _ = strings.Cut(rule, ".")
			}
		}
		for rule, private := range t.exact {
			add(rule, private)
		}
		for rule, private := range t.wildcards {
			add(rule, private)
		}
		pslPrivateParents = parents
	})
	return pslPrivateParents[strings.Join(labels, ".")]
}

func normalizeCleanPSLHost(rawHost string) (string, bool) {
	start := 0
	end := len(rawHost)
	for start < end && (rawHost[start] == ' ' || rawHost[start] == '\t' || rawHost[start] == '\r' || rawHost[start] == '\n') {
		start++
	}
	for end > start && (rawHost[end-1] == ' ' || rawHost[end-1] == '\t' || rawHost[end-1] == '\r' || rawHost[end-1] == '\n') {
		end--
	}
	if start >= end || rawHost[start] == '.' {
		return "", false
	}
	for end > start && rawHost[end-1] == '.' {
		end--
	}
	if start >= end || end-start > 253 {
		return "", false
	}
	sub := rawHost[start:end]
	for i := 0; i < len(sub); i++ {
		if sub[i] >= 'A' && sub[i] <= 'Z' {
			return strings.ToLower(sub), true
		}
	}
	return sub, true
}

// LookupKnownRegistrableDomain resolves the eTLD+1 registrable domain ONLY when the host's public suffix
// is explicitly recognized in the Mozilla Public Suffix List (or RFC 2606 reserved `.test` / `.example` TLDs)
// and is NOT a PSL PRIVATE DOMAINS shared-hosting suffix.
// When `ok` is false (shared-hosting suffix, unknown/unlisted TLD suffix, IP literal, dotless host, or bare suffix),
// third-party subresource tracker blocking must fail open and not block.
func LookupKnownRegistrableDomain(host string) (string, bool) {
	clean, ok := normalizeCleanPSLHost(host)
	if !ok {
		return "", false
	}
	var starts [128]int
	numLabels := 0
	labelStart := 0
	for i := 0; i <= len(clean); i++ {
		if i == len(clean) || clean[i] == '.' {
			lLen := i - labelStart
			if lLen == 0 || lLen > 63 || clean[labelStart] == '-' || clean[i-1] == '-' || numLabels >= len(starts) {
				return "", false
			}
			starts[numLabels] = labelStart
			numLabels++
			labelStart = i + 1
			continue
		}
		c := clean[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
			return "", false
		}
	}
	if numLabels < 2 {
		return "", false
	}
	tld := clean[starts[numLabels-1]:]
	if tld[0] >= '0' && tld[0] <= '9' {
		return "", false
	}

	t := loadPSL()
	if t.wildcards[clean] {
		return "", false
	}
	suffixLen := 0
	isPrivate := false
	recognized := false
	for i := 0; i < numLabels; i++ {
		cand := clean[starts[i]:]
		rem := numLabels - i
		if excPriv, hasExc := t.exception[cand]; hasExc {
			if excPriv {
				return "", false
			}
			suffixLen = rem - 1
			recognized = true
			isPrivate = false
			break
		}
		if exactPriv, hasExact := t.exact[cand]; hasExact && rem >= suffixLen {
			suffixLen = rem
			isPrivate = exactPriv
			recognized = true
		}
		if i > 0 {
			if wildPriv, hasWild := t.wildcards[cand]; hasWild && rem+1 >= suffixLen {
				suffixLen = rem + 1
				isPrivate = wildPriv
				recognized = true
			}
		}
	}
	if !recognized {
		if tld == "test" || tld == "example" {
			suffixLen = 1
			recognized = true
		}
	}
	if !recognized || isPrivate || suffixLen <= 0 || numLabels <= suffixLen {
		return "", false
	}
	return clean[starts[numLabels-suffixLen-1]:], true
}
