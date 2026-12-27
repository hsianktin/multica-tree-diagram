package agent

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestDshCancelFrameFollowsExecute cancels each run the moment Execute
// returns, when the cancel writer and the execute writer race for stdin. The
// cancel frame names the request the execute frame opens, so DSH must always
// read execute first.
func TestDshCancelFrameFollowsExecute(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	for i := 0; i < 50; i++ {
		frames := filepath.Join(t.TempDir(), "frames")
		bin := writeDshFixture(t, `
IFS= read -r first
IFS= read -r second || true
case "$first" in *'"type":"execute"'*) echo execute ;; *'"type":"cancel"'*) echo cancel ;; *) echo other ;; esac > '`+frames+`.tmp'
case "$second" in *'"type":"execute"'*) echo execute ;; *'"type":"cancel"'*) echo cancel ;; *) echo none ;; esac >> '`+frames+`.tmp'
mv '`+frames+`.tmp' '`+frames+`'
`)
		b, err := New("dsh", Config{ExecutablePath: bin, TaskID: "task-order", Logger: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancelCause(t.Context())
		session, err := b.Execute(ctx, "wait", ExecOptions{Cwd: t.TempDir(), Timeout: 5 * time.Second})
		if err != nil {
			cancel(nil)
			t.Fatal(err)
		}
		cancel(&TerminateRequest{Grace: 500 * time.Millisecond, Reason: "pruned"})
		for range session.Messages {
		}
		<-session.Result
		data, err := os.ReadFile(frames)
		if err != nil {
			t.Fatalf("run %d: fixture recorded no frames: %v", i, err)
		}
		if got := strings.Fields(string(data)); len(got) != 2 || got[0] != "execute" || got[1] != "cancel" {
			t.Fatalf("run %d: DSH read frames %v, want [execute cancel]", i, got)
		}
	}
}
