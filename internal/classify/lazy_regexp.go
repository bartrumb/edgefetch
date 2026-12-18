package classify

import (
	"regexp"
	"sync"
)

type lazyRegexp struct {
	once sync.Once
	pat  string
	rx   *regexp.Regexp
}

func newLazyRegexp(pat string) *lazyRegexp {
	return &lazyRegexp{pat: pat}
}

func (l *lazyRegexp) get() *regexp.Regexp {
	l.once.Do(func() {
		l.rx = regexp.MustCompile(l.pat)
	})
	return l.rx
}

func (l *lazyRegexp) MatchString(s string) bool            { return l.get().MatchString(s) }
func (l *lazyRegexp) FindStringSubmatch(s string) []string { return l.get().FindStringSubmatch(s) }
func (l *lazyRegexp) FindAllStringIndex(s string, n int) [][]int {
	return l.get().FindAllStringIndex(s, n)
}
func (l *lazyRegexp) FindAllStringSubmatch(s string, n int) [][]string {
	return l.get().FindAllStringSubmatch(s, n)
}
func (l *lazyRegexp) ReplaceAllString(src, repl string) string {
	return l.get().ReplaceAllString(src, repl)
}
func (l *lazyRegexp) String() string { return l.pat }
