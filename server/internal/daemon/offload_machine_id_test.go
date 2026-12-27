package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMachineIDFromHashesFirstNonEmptyFile(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty")
	real := filepath.Join(dir, "machine-id")
	if err := os.WriteFile(empty, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte("0123456789abcdef0123456789abcdef\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := machineIDFrom([]string{filepath.Join(dir, "missing"), empty, real})
	if len(got) != 32 {
		t.Fatalf("machine id = %q, want 32 hex chars", got)
	}
	if got == "0123456789abcdef0123456789abcdef" {
		t.Fatal("raw machine-id must not be reported")
	}
	if again := machineIDFrom([]string{real}); again != got {
		t.Fatalf("machine id not stable: %q vs %q", again, got)
	}
	if none := machineIDFrom([]string{filepath.Join(dir, "missing"), empty}); none != "" {
		t.Fatalf("machine id without a source = %q, want empty", none)
	}
}
