package extract

import (
	"fmt"
	"net/url"
	"reflect"
	"regexp/syntax"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

const (
	// MaxPackLifetime bounds expiresAt - issuedAt, so a signed pack cannot stay valid for years.
	MaxPackLifetime = 180 * 24 * time.Hour
	// maxPackRegexInstructions bounds one compiled pattern. RE2 time grows with instructions times input length, and
	// counted repeats multiply: 55 times `.{0,1000}` is about 110,000. The largest pattern EdgeFetch ships has about 2,000.
	maxPackRegexInstructions = 5_000
)

// checkPackPrivileges rejects what only an engine release may grant: an adapter that claims every host, and an adapter
// that is sent one of the operator's API keys. A pack may still narrow or repair the ones the engine ships.
func checkPackPrivileges(base, cand *DeclarativeAdapterManifest) error {
	if cand.UniversalEngine && (base == nil || !base.UniversalEngine) {
		return fmt.Errorf("manifest %q: a pack cannot add a universalEngine adapter", cand.ID)
	}
	candKeyed := manifestUsesOperatorKey(cand)
	if !candKeyed && !cand.UniversalEngine {
		return nil
	}
	// An adapter the engine ships may start to need a key: below, it keeps its own hosts and its own key name.
	if base == nil {
		return fmt.Errorf("manifest %q: a pack cannot add an adapter that uses an API key", cand.ID)
	}
	for _, d := range cand.Domains {
		known := false
		for _, bd := range base.Domains {
			if manifestDomainPatternCovers(bd, d) {
				known = true
				break
			}
		}
		if !known {
			return fmt.Errorf("manifest %q: a pack cannot add the domain %q to an adapter that uses an API key or claims every host", cand.ID, d)
		}
	}
	baseTwins := manifestTwinTargets(base)
	for tgt := range manifestTwinTargets(cand) {
		if !baseTwins[tgt] {
			return fmt.Errorf("manifest %q: a pack cannot add the endpoint host %q (twin %q) to an adapter that uses an API key or claims every host", cand.ID, tgt.host, tgt.id)
		}
	}
	return nil
}

// manifestDomainPatternCovers reports whether every host of pattern cand is also a host of pattern base.
func manifestDomainPatternCovers(base, cand string) bool {
	b, c := strings.ToLower(strings.TrimSpace(base)), strings.ToLower(strings.TrimSpace(cand))
	if b == c {
		return true
	}
	if strings.Contains(c, "*") {
		// `*.a.example.com` lies within `*.example.com`; any other wildcard pair counts as wider.
		return strings.HasPrefix(b, "*.") && strings.HasPrefix(c, "*.") && strings.HasSuffix(c, b[1:])
	}
	return manifestDomainPatternMatchesHost(b, c)
}

func manifestUsesOperatorKey(m *DeclarativeAdapterManifest) bool {
	isKey := func(mode string) bool { return strings.EqualFold(strings.TrimSpace(mode), "key") }
	if isKey(m.AuthMode) || (m.Twin != nil && isKey(m.Twin.AuthMode)) {
		return true
	}
	for i := range m.Routes {
		if isKey(m.Routes[i].Twin.AuthMode) {
			return true
		}
	}
	return false
}

type packTwinTarget struct{ id, host string }

// manifestTwinTargets lists the (twin ID, endpoint host) pairs of m. The twin ID selects the API key.
func manifestTwinTargets(m *DeclarativeAdapterManifest) map[packTwinTarget]bool {
	out := map[packTwinTarget]bool{}
	add := func(tw *DeclarativeTwinSpec) {
		id := tw.ID
		if id == "" {
			id = m.ID
		}
		urls := []string{tw.FetchURL, tw.FallbackFetchURL}
		if tw.Companion != nil {
			urls = append(urls, tw.Companion.FetchURL)
		}
		for _, raw := range urls {
			if raw != "" {
				out[packTwinTarget{id: id, host: templateURLHost(raw)}] = true
			}
		}
	}
	if m.Twin != nil {
		add(m.Twin)
	}
	for i := range m.Routes {
		add(&m.Routes[i].Twin)
	}
	return out
}

// templateURLHost returns the scheme and authority of a URL template. Placeholders stay as written, so `{host}` only
// equals `{host}`.
func templateURLHost(raw string) string {
	s := strings.TrimSpace(raw)
	if u, err := url.Parse(s); err == nil && u.Host != "" && u.User == nil {
		return strings.ToLower(u.Scheme + "://" + u.Host)
	}
	scheme, rest, ok := strings.Cut(s, "://")
	if !ok {
		return s
	}
	if i := strings.IndexAny(rest, "/?#\\"); i >= 0 {
		rest = rest[:i]
	}
	return scheme + "://" + rest
}

// checkPackRegexCost bounds the compiled size of every regular expression in a pack, wherever the spec holds it.
func checkPackRegexCost(manifests []DeclarativeAdapterManifest) error {
	seen := map[string]bool{}
	lazyType := reflect.TypeFor[*dsl.LazySpec]()
	var walk func(v reflect.Value) error
	walk = func(v reflect.Value) error {
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() {
				return nil
			}
			if v.Type() == lazyType {
				spec, err := v.Interface().(*dsl.LazySpec).Get()
				if err != nil {
					return err
				}
				return walk(reflect.ValueOf(spec).Elem())
			}
			return walk(v.Elem())
		case reflect.Slice, reflect.Array:
			for i := range v.Len() {
				if err := walk(v.Index(i)); err != nil {
					return err
				}
			}
		case reflect.Map:
			for it := v.MapRange(); it.Next(); {
				if err := walk(it.Value()); err != nil {
					return err
				}
			}
		case reflect.Struct:
			for i := range v.NumField() {
				f := v.Type().Field(i)
				if !f.IsExported() {
					continue
				}
				if pat := v.Field(i); pat.Kind() == reflect.String && isPackRegexField(v, f.Name) && !seen[pat.String()] {
					seen[pat.String()] = true
					if err := checkRegexInstructions(pat.String()); err != nil {
						return err
					}
				}
				if err := walk(v.Field(i)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for i := range manifests {
		if err := walk(reflect.ValueOf(&manifests[i])); err != nil {
			return fmt.Errorf("manifest %q: %w", manifests[i].ID, err)
		}
	}
	return nil
}

func isPackRegexField(owner reflect.Value, name string) bool {
	switch name {
	case "Pattern", "KeyPattern", "StripRegexSuffix":
		return true
	case "Value":
		op := owner.FieldByName("Op")
		return op.IsValid() && op.Kind() == reflect.String && op.String() == "matches"
	}
	return false
}

func checkRegexInstructions(pat string) error {
	re, err := syntax.Parse(pat, syntax.Perl)
	if err != nil {
		return nil // Manifest validation reports a pattern that does not compile.
	}
	prog, err := syntax.Compile(re.Simplify())
	if err != nil {
		return nil
	}
	if len(prog.Inst) > maxPackRegexInstructions {
		return fmt.Errorf("pattern %.80q compiles to %d instructions, more than the %d allowed in a pack", pat, len(prog.Inst), maxPackRegexInstructions)
	}
	return nil
}
