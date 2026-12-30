package charset

import "testing"

func TestEveryEmbeddedTableHasAnAlias(t *testing.T) {
	for name := range tables() {
		if got := aliases[name]; got != name {
			t.Errorf("embedded table %q missing from aliases (got %q)", name, got)
		}
	}
}
