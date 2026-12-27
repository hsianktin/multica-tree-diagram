package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

type interventionServer struct {
	mu          sync.Mutex
	pending     []TaskIntervention
	results     map[string][2]string // id -> {status, error}
	gets        int
	reports     int
	failReports int // answer this many result reports with 500 first
}

func (s *interventionServer) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/daemon/tasks/t1/interventions":
		s.gets++
		json.NewEncoder(w).Encode(map[string]any{"interventions": s.pending})
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/daemon/tasks/t1/interventions/") && strings.HasSuffix(r.URL.Path, "/result"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/daemon/tasks/t1/interventions/"), "/result")
		s.reports++
		if s.failReports > 0 {
			s.failReports--
			http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
			return
		}
		var body struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		s.results[id] = [2]string{body.Status, body.Error}
		var rest []TaskIntervention
		for _, iv := range s.pending {
			if iv.ID != id {
				rest = append(rest, iv)
			}
		}
		s.pending = rest
		w.Write([]byte(`{}`))
	default:
		http.NotFound(w, r)
	}
}

func (s *interventionServer) waitResults(t *testing.T, n int) map[string][2]string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		if len(s.results) >= n {
			out := s.results
			s.mu.Unlock()
			return out
		}
		s.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("only %d of %d intervention results reported", len(s.results), n)
	return nil
}

func TestPumpTaskInterventions_AppliesAndReports(t *testing.T) {
	const advisory = "Prune proposal for branch 123: ask a human to confirm before pruning or lowering priority."
	srv := &interventionServer{
		pending: []TaskIntervention{
			{ID: "i1", Kind: "input", ActorType: "system", Content: advisory},
			{ID: "i2", Kind: "input", ActorType: "member", Content: "look at main.go"},
			{ID: "i3", Kind: "interrupt", Content: "do Y instead"},
			{ID: "i4", Kind: "interrupt"},
		},
		results:     map[string][2]string{},
		failReports: 1,
	}
	hs := httptest.NewServer(http.HandlerFunc(srv.handler))
	defer hs.Close()

	var mu sync.Mutex
	var steered, interrupts []string
	session := &agent.Session{
		Steer: func(_ context.Context, text string) error {
			mu.Lock()
			defer mu.Unlock()
			steered = append(steered, text)
			return nil
		},
		Interrupt: func(_ context.Context, followUp string) error {
			mu.Lock()
			defer mu.Unlock()
			interrupts = append(interrupts, followUp)
			return nil
		},
	}
	d := &Daemon{client: NewClient(hs.URL), inputPollInterval: 10 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go d.pumpTaskInterventions(ctx, "t1", session, slog.New(slog.NewTextHandler(io.Discard, nil)))

	results := srv.waitResults(t, 4)
	for _, id := range []string{"i1", "i2", "i3", "i4"} {
		if results[id][0] != "delivered" {
			t.Fatalf("%s result = %v, want delivered", id, results[id])
		}
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"[SYSTEM — advisory] " + advisory, "[USER — live terminal] look at main.go"}
	if !slices.Equal(steered, want) {
		t.Fatalf("steered = %q, want %q", steered, want)
	}
	if len(interrupts) != 2 || interrupts[0] != "do Y instead" || interrupts[1] != "" {
		t.Fatalf("interrupts = %q, want [redirect, stop]", interrupts)
	}
}

func TestPumpTaskInterventions_UnsupportedAndClosedReportFailed(t *testing.T) {
	srv := &interventionServer{
		pending: []TaskIntervention{
			{ID: "i1", Kind: "interrupt"},
			{ID: "i2", Kind: "input", Content: "hi"},
		},
		results: map[string][2]string{},
	}
	hs := httptest.NewServer(http.HandlerFunc(srv.handler))
	defer hs.Close()
	// A backend with Steer but no Interrupt, whose input stream has closed.
	session := &agent.Session{Steer: func(context.Context, string) error { return agent.ErrSteerClosed }}
	d := &Daemon{client: NewClient(hs.URL), inputPollInterval: 10 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go d.pumpTaskInterventions(ctx, "t1", session, slog.New(slog.NewTextHandler(io.Discard, nil)))

	results := srv.waitResults(t, 2)
	if results["i1"] != [2]string{"failed", "agent backend does not support interrupt"} {
		t.Fatalf("i1 = %v", results["i1"])
	}
	if results["i2"] != [2]string{"failed", "the run no longer accepts input"} {
		t.Fatalf("i2 = %v", results["i2"])
	}
}

func TestPumpTaskInterventions_StopsOnOldServer(t *testing.T) {
	hs := httptest.NewServer(http.NotFoundHandler())
	defer hs.Close()
	d := &Daemon{client: NewClient(hs.URL), inputPollInterval: 10 * time.Millisecond}
	done := make(chan struct{})
	go func() {
		d.pumpTaskInterventions(context.Background(), "t1", &agent.Session{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pump kept polling a server without the endpoint")
	}
}

func TestPumpTaskInterventions_FailedReportIsRetriedNotReapplied(t *testing.T) {
	srv := &interventionServer{
		pending:     []TaskIntervention{{ID: "i1", Kind: "interrupt", Content: "do Y instead"}},
		results:     map[string][2]string{},
		failReports: 1,
	}
	hs := httptest.NewServer(http.HandlerFunc(srv.handler))
	defer hs.Close()
	var mu sync.Mutex
	applies := 0
	session := &agent.Session{Interrupt: func(context.Context, string) error {
		mu.Lock()
		defer mu.Unlock()
		applies++
		return nil
	}}
	d := &Daemon{client: NewClient(hs.URL), inputPollInterval: 10 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go d.pumpTaskInterventions(ctx, "t1", session, slog.New(slog.NewTextHandler(io.Discard, nil)))

	results := srv.waitResults(t, 1)
	if results["i1"][0] != "delivered" {
		t.Fatalf("i1 = %v, want delivered", results["i1"])
	}
	srv.mu.Lock()
	reports := srv.reports
	srv.mu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	if applies != 1 || reports != 2 {
		t.Fatalf("applies = %d, reports = %d; want the interrupt applied once and its report retried once", applies, reports)
	}
}
