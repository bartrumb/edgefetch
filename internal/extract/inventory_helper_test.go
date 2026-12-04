package extract

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

var (
	generatedInventoryOnce sync.Once
	generatedInventoryJSON []byte
	generatedInventoryErr  string
)

// generatedInventory returns the full adapter inventory JSON (line spans included), built once per test binary by
// `go run ./cmd/adapterinv --print-json`. The inventory is not committed, and cmd/adapterinv imports this package,
// so running the command is the only way for these tests to see it.
func generatedInventory(t *testing.T) []byte {
	t.Helper()
	generatedInventoryOnce.Do(func() {
		root, err := filepath.Abs(filepath.Join("..", ".."))
		if err != nil {
			generatedInventoryErr = err.Error()
			return
		}
		cmd := exec.Command("go", "run", "./cmd/adapterinv", "--repo-root", root, "--print-json")
		cmd.Dir = root
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			generatedInventoryErr = err.Error() + ": " + stderr.String()
			return
		}
		generatedInventoryJSON = stdout.Bytes()
	})
	if generatedInventoryErr != "" {
		t.Fatalf("go run ./cmd/adapterinv --print-json: %s", generatedInventoryErr)
	}
	return generatedInventoryJSON
}
