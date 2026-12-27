package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestComputeSubmitWallCapPayload(t *testing.T) {
	for _, path := range []string{"local", "placed"} {
		for _, duration := range []string{"", "2s", "0s", "500ms"} {
			t.Run(fmt.Sprintf("%s/max-wall=%s", path, duration), func(t *testing.T) {
				requests := make(chan map[string]json.RawMessage, 1)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var job map[string]json.RawMessage
					switch {
					case path == "local" && r.Method == http.MethodPost && r.URL.Path == "/offload/submit":
						if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
							t.Error(err)
						}
						requests <- job
						_, _ = io.WriteString(w, `{"id":"job-1"}`)
					case path == "placed" && r.Method == http.MethodPost && r.URL.Path == "/api/compute/jobs":
						var req struct {
							Job map[string]json.RawMessage `json:"job"`
						}
						if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
							t.Error(err)
						}
						requests <- req.Job
						_, _ = io.WriteString(w, `{"job":{"id":"job-1"},"host":{"hostname":"fixture"}}`)
					case path == "placed" && r.Method == http.MethodGet && r.URL.Path == "/api/compute":
						_, _ = io.WriteString(w, `{"jobs":[{"id":"job-1","status":"running"}]}`)
					default:
						t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
						http.NotFound(w, r)
					}
				}))
				defer server.Close()
				t.Setenv("MULTICA_TOKEN", "mat_fixture")
				t.Setenv("MULTICA_WORKSPACE_ID", "ws-test")
				t.Setenv("MULTICA_SERVER_URL", server.URL)
				t.Setenv("MULTICA_DAEMON_PORT", fmt.Sprint(server.Listener.Addr().(*net.TCPAddr).Port))
				cmd := &cobra.Command{Use: "submit", RunE: runComputeSubmit}
				registerComputeSubmitFlags(cmd)
				args := []string{"--workdir", t.TempDir()}
				if path == "placed" {
					args = append(args, "--host", "fixture", "--place-timeout=1ns")
				}
				if duration != "" {
					args = append(args, "--max-wall", duration)
				}
				cmd.SetArgs(append(args, "--", "true"))
				cmd.SilenceErrors, cmd.SilenceUsage = true, true
				_, err := captureStdout(t, cmd.Execute)
				if duration == "0s" || duration == "500ms" {
					if err == nil || !strings.Contains(err.Error(), "--max-wall must be at least 1s") || len(requests) != 0 {
						t.Fatalf("invalid duration: error=%v, requests=%d", err, len(requests))
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				select {
				case job := <-requests:
					got, ok := job["max_wall_seconds"]
					if (duration == "" && ok) || (duration == "2s" && string(got) != "2") {
						t.Fatalf("max_wall_seconds = %s (present=%t) for --max-wall=%q", got, ok, duration)
					}
				default:
					t.Fatal("no submission request received")
				}
			})
		}
	}
}

// --workers turns a submission into a gang: it always goes through the
// server, even without --host, and carries the worker groups and flags.
func TestComputeSubmitGangPayload(t *testing.T) {
	requests := make(chan map[string]json.RawMessage, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/compute/jobs":
			var req map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			requests <- req
			_, _ = io.WriteString(w, `{"job":{"id":"m-1"},"workers":[{"id":"w-1","hostname":"LAB-B"}],"host":{"hostname":"demo1"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/compute":
			_, _ = io.WriteString(w, `{"jobs":[{"id":"m-1","status":"running"}]}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("MULTICA_TOKEN", "mat_fixture")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-test")
	t.Setenv("MULTICA_SERVER_URL", server.URL)
	t.Setenv("MULTICA_DAEMON_PORT", fmt.Sprint(server.Listener.Addr().(*net.TCPAddr).Port))
	run := func(args ...string) error {
		cmd := &cobra.Command{Use: "submit", RunE: runComputeSubmit}
		registerComputeSubmitFlags(cmd)
		cmd.SetArgs(append(append([]string{"--workdir", t.TempDir(), "--place-timeout=1ns"}, args...), "--", "julia", "main.jl"))
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		_, err := captureStdout(t, cmd.Execute)
		return err
	}
	if err := run("--workers", "lab-b=8", "--workers", "demo1=4", "--worker-exeflags", "--project=. --startup-file=no"); err != nil {
		t.Fatal(err)
	}
	req := <-requests
	var workers []struct {
		Host    string `json:"host"`
		Workers int    `json:"workers"`
	}
	var flags []string
	if json.Unmarshal(req["workers"], &workers) != nil || len(workers) != 2 || workers[0].Host != "lab-b" || workers[0].Workers != 8 || workers[1].Workers != 4 {
		t.Fatalf("workers = %s", req["workers"])
	}
	if json.Unmarshal(req["worker_exeflags"], &flags) != nil || len(flags) != 2 || flags[0] != "--project=." {
		t.Fatalf("worker_exeflags = %s", req["worker_exeflags"])
	}
	for _, bad := range [][]string{{"--workers", "lab-b"}, {"--workers", "lab-b=0"}, {"--workers", "=3"}, {"--worker-exeflags", "-t 2"}} {
		if err := run(bad...); err == nil {
			t.Fatalf("%v accepted", bad)
		}
	}
	if len(requests) != 0 {
		t.Fatal("an invalid gang was submitted")
	}
}
