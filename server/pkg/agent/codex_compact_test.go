package agent

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestCodexCompactRetainsThread(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell app-server fixture")
	}
	for _, mode := range []string{"completed", "failed", "missing-item", "interrupt", "unsupported", "resume-rejected"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "pending"), []byte("pending-decision"), 0o600); err != nil {
				t.Fatal(err)
			}
			sessions := filepath.Join(home, "sessions")
			if err := os.Mkdir(sessions, 0o700); err != nil {
				t.Fatal(err)
			}
			fake := writeFakeCodexAppServer(t, `
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      echo '{"id":1,"result":{}}' ;;
    *'"method":"thread/resume"'*'"threadId":"manager-thread"'*)
      if [ "$MODE" = resume-rejected ] && [ ! -e "$CODEX_HOME/rejected" ]; then
        touch "$CODEX_HOME/rejected"
        echo '{"id":2,"error":{"code":-32000,"message":"resume rejected"}}'
      else
        echo '{"id":2,"result":{"thread":{"id":"manager-thread"}}}'
      fi ;;
    *'"method":"thread/compact/start"'*'"threadId":"manager-thread"'*)
      if [ "$MODE" = unsupported ]; then
        echo '{"id":3,"error":{"code":-32601,"message":"method not found"}}'
        continue
      fi
      echo '{"id":3,"result":{}}'
      echo '{"method":"turn/started","params":{"threadId":"manager-thread","turn":{"id":"compact-turn"}}}'
      echo '{"method":"item/completed","params":{"threadId":"other","turnId":"compact-turn","item":{"type":"contextCompaction"}}}'
      echo '{"method":"item/completed","params":{"threadId":"manager-thread","turnId":"older","item":{"type":"contextCompaction"}}}'
      echo '{"method":"turn/completed","params":{"threadId":"manager-thread","turn":{"id":"older","status":"completed"}}}'
      touch "$CODEX_HOME/started"
      case "$MODE" in
        interrupt) continue ;;
        failed) status=failed ;;
        *) status=completed ;;
      esac
      if [ "$MODE" = completed ]; then
        test "$(cat "$CODEX_HOME/pending")" = pending-decision || exit 4
        mv "$CODEX_HOME/pending" "$CODEX_HOME/compacted"
        echo '{"timestamp":"2099-01-01T00:00:00Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":32,"cached_input_tokens":5,"output_tokens":12},"model":"fake-model"}}}' >> "$CODEX_HOME/sessions/rollout-test-manager-thread.jsonl"
        echo '{"method":"item/completed","params":{"threadId":"manager-thread","turnId":"compact-turn","item":{"type":"contextCompaction"}}}'
      fi
      printf '%s\n' '{"method":"turn/completed","params":{"threadId":"manager-thread","turn":{"id":"compact-turn","status":"'"$status"'"}}}' ;;
    *'"method":"turn/interrupt"'*'"threadId":"manager-thread"'*'"turnId":"compact-turn"'*)
      touch "$CODEX_HOME/interrupted"
      echo '{"id":4,"result":{}}'
      echo '{"method":"turn/completed","params":{"threadId":"manager-thread","turn":{"id":"compact-turn","status":"interrupted"}}}' ;;
    *'"method":"turn/start"'*'"threadId":"manager-thread"'*)
      pending=$(cat "$CODEX_HOME/pending" "$CODEX_HOME/compacted" 2>/dev/null)
      test "$pending" = pending-decision || exit 5
      printf '%s\n' '{"id":3,"result":{"turn":{"id":"next"}}}' \
        '{"method":"turn/started","params":{"threadId":"manager-thread","turn":{"id":"next"}}}' \
        '{"method":"item/completed","params":{"threadId":"manager-thread","turnId":"next","item":{"type":"agentMessage","id":"reply","text":"pending-decision"}}}' \
        '{"method":"turn/completed","params":{"threadId":"manager-thread","turn":{"id":"next","status":"completed"}}}' ;;
    *'"method":"initialized"'*) ;;
    *) exit 9 ;;
  esac
done
`)
			backend := &codexBackend{cfg: Config{ExecutablePath: fake, Logger: slog.Default(), Env: map[string]string{
				"CODEX_HOME": home, "MODE": mode,
			}}}
			opts := ExecOptions{ResumeSessionID: "manager-thread", Timeout: 5 * time.Second}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if mode == "interrupt" {
				go func() {
					ticker := time.NewTicker(5 * time.Millisecond)
					defer ticker.Stop()
					for {
						select {
						case <-ctx.Done():
							return
						case <-ticker.C:
							if _, err := os.Stat(filepath.Join(home, "started")); err == nil {
								cancel()
								return
							}
						}
					}
				}()
			}

			result, err := backend.CompactSession(ctx, opts)
			if mode == "completed" {
				if err != nil || result.Status != "completed" || result.SessionID != opts.ResumeSessionID {
					t.Fatalf("compact: %+v, %v", result, err)
				}
				if usage := result.Usage["fake-model"]; usage.InputTokens != 27 || usage.CacheReadTokens != 5 || usage.OutputTokens != 12 {
					t.Fatalf("compact usage = %+v", usage)
				}
			} else if err == nil {
				t.Fatalf("compact reported success: %+v", result)
			}
			if mode == "interrupt" {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("interrupt error = %v", err)
				}
				if _, err := os.Stat(filepath.Join(home, "interrupted")); err != nil {
					t.Fatalf("app-server did not receive interrupt: %v", err)
				}
			}

			next, err := backend.Execute(context.Background(), "what is pending?", opts)
			if err != nil {
				t.Fatal(err)
			}
			for range next.Messages {
			}
			if resumed := <-next.Result; resumed.SessionID != opts.ResumeSessionID || resumed.Status != "completed" || resumed.Output != "pending-decision" {
				t.Fatalf("normal resume after compact: %+v", resumed)
			}
		})
	}
}
