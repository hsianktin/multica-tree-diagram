package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

func TestProjectManagerCLI(t *testing.T) {
	// This fixture models a member CLI outside any daemon-managed checkout.
	t.Chdir(t.TempDir())
	const project = "9caff3df-a6da-4413-ab3e-9275c7f630d2"
	const agent = "a9c2464f-362e-4de7-b0e7-bead443a9ac9"
	const body = "# Project plan\nCompare the two results.\n"
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if r.Method == "PUT" {
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
				http.Error(w, "invalid payload", http.StatusBadRequest)
				return
			}
		}
		mu.Lock()
		defer mu.Unlock()
		switch len(calls) {
		case 0:
			if payload["manager_agent_id"] != agent {
				t.Errorf("set payload: %v", payload)
			}
		case 1:
			if payload["expected_revision"] != 7.0 || payload["body"] != body || payload["note"] != "reconciled lemma 2" {
				t.Errorf("put payload: %v", payload)
			}
		case 4:
			if id, ok := payload["manager_agent_id"]; !ok || id != nil {
				t.Errorf("clear payload: %v", payload)
			}
		}
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "test-ws")
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")
	t.Setenv("MULTICA_DAEMON_PORT", "")
	file := filepath.Join(t.TempDir(), "memory.md")
	if err := os.WriteFile(file, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"set", project, agent},
		{"memory", "put", project, "--expected-revision", "7", "--body-file", file, "--note", "reconciled lemma 2"},
		{"memory", "get", project, "--revision", "3"},
		{"memory", "history", project, "--limit", "5", "--before", "9"},
		{"clear", project},
	} {
		cmd := newProjectManagerCommand()
		cmd.SetArgs(args)
		cmd.SetOut(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	path := "/api/projects/" + project + "/manager"
	want := []string{"PUT " + path, "PUT " + path + "/memory", "GET " + path + "/memory?revision=3", "GET " + path + "/memory/revisions?limit=5&before=9", "PUT " + path}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}
