package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestPumpTaskInputs_AppendsThenAcks(t *testing.T) {
	var mu sync.Mutex
	pending := []CoalescedCommentData{
		{ID: "c1", ThreadID: "root", AuthorType: "member", AuthorName: "Ada", Content: "also do X"},
		{ID: "c2", AuthorType: "agent", AuthorName: "codex", Content: "FYI"},
	}
	var acked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/daemon/tasks/t1/inputs":
			json.NewEncoder(w).Encode(map[string]any{"inputs": pending})
		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/t1/inputs/ack":
			var body struct {
				CommentIDs []string `json:"comment_ids"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			acked = append(acked, body.CommentIDs...)
			pending = nil
			w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var steered []string
	steer := func(_ context.Context, text string) error {
		mu.Lock()
		defer mu.Unlock()
		steered = append(steered, text)
		return nil
	}
	d := &Daemon{client: NewClient(srv.URL), inputPollInterval: 10 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go d.pumpTaskInputs(ctx, "t1", steer, slog.New(slog.NewTextHandler(io.Discard, nil)))

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := len(acked) == 2
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(acked, ",") != "c1,c2" {
		t.Fatalf("acked = %v, want [c1 c2]", acked)
	}
	if len(steered) != 1 {
		t.Fatalf("steered %d messages, want one batch", len(steered))
	}
	batch := steered[0]
	for _, want := range []string{"[2 NEW COMMENTS", "Comment 1 — A user (Ada)", "> also do X", "--parent root", "Comment 2 — Another agent (codex)", "> FYI", "--parent c2"} {
		if !strings.Contains(batch, want) {
			t.Fatalf("batch missing %q:\n%s", want, batch)
		}
	}
	if strings.Index(batch, "also do X") >= strings.Index(batch, "FYI") {
		t.Fatalf("batch changed arrival order:\n%s", batch)
	}
}

func TestPumpTaskInputs_RetriesAckWithoutDeliveringBatchTwice(t *testing.T) {
	var mu sync.Mutex
	pending := []CoalescedCommentData{{ID: "c1", Content: "first"}, {ID: "c2", Content: "second"}, {ID: "c3", Content: "third"}}
	ackAttempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			json.NewEncoder(w).Encode(map[string]any{"inputs": pending})
		case http.MethodPost:
			ackAttempts++
			if ackAttempts == 1 {
				http.Error(w, "temporary", http.StatusServiceUnavailable)
				return
			}
			pending = nil
			w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	var batches []string
	steer := func(_ context.Context, text string) error {
		mu.Lock()
		defer mu.Unlock()
		batches = append(batches, text)
		return nil
	}
	d := &Daemon{client: NewClient(srv.URL), inputPollInterval: 10 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go d.pumpTaskInputs(ctx, "t1", steer, slog.New(slog.NewTextHandler(io.Discard, nil)))

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := ackAttempts >= 2 && len(pending) == 0
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if ackAttempts != 2 || len(batches) != 1 {
		t.Fatalf("ack attempts = %d, steer batches = %d; want 2 and 1", ackAttempts, len(batches))
	}
	batch := batches[0]
	if !(strings.Index(batch, "first") < strings.Index(batch, "second") && strings.Index(batch, "second") < strings.Index(batch, "third")) {
		t.Fatalf("three-comment batch changed order:\n%s", batch)
	}
}

func TestPumpTaskInputs_ClosedSessionAcksOnlyWhatWentIn(t *testing.T) {
	var mu sync.Mutex
	var acked []string
	var gets int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodGet {
			gets++
			json.NewEncoder(w).Encode(map[string]any{"inputs": []CoalescedCommentData{{ID: "c1", Content: "a"}, {ID: "c2", Content: "b"}}})
			return
		}
		var body struct {
			CommentIDs []string `json:"comment_ids"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		acked = append(acked, body.CommentIDs...)
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	calls := 0
	steer := func(context.Context, string) error {
		calls++
		return agent.ErrSteerClosed
	}
	d := &Daemon{client: NewClient(srv.URL), inputPollInterval: 10 * time.Millisecond}
	done := make(chan struct{})
	go func() {
		d.pumpTaskInputs(context.Background(), "t1", steer, slog.New(slog.NewTextHandler(io.Discard, nil)))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pump did not stop after the session closed")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(acked) != 0 || gets != 1 || calls != 1 {
		t.Fatalf("acked = %v after %d polls and %d steer calls, want none after one atomic batch attempt", acked, gets, calls)
	}
}

func TestPumpTaskInputs_StopsOnOldServer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	d := &Daemon{client: NewClient(srv.URL), inputPollInterval: 10 * time.Millisecond}
	done := make(chan struct{})
	go func() {
		d.pumpTaskInputs(context.Background(), "t1", func(context.Context, string) error { return nil }, slog.New(slog.NewTextHandler(io.Discard, nil)))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pump kept polling a server without the endpoint")
	}
}
