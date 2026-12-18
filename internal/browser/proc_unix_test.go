//go:build unix

package browser

import "testing"

func TestConfigureBrowserProcGroupIgnoresNil(t *testing.T) {
	configureBrowserProcGroup(nil)
}
