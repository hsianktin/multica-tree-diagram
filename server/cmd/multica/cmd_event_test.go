package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEventCLIRequests(t *testing.T) {
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.Method == "POST" {
			var body struct {
				IssueID        string         `json:"issue_id"`
				AgentID        string         `json:"agent_id"`
				Condition      map[string]any `json:"condition"`
				Priority       string         `json:"priority"`
				IdempotencyKey string         `json:"idempotency_key"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Condition["kind"] != "compute.capacity" || body.Condition["host"] != "test-daemon" || body.Condition["min_cores"] != float64(2) || body.Condition["min_memory_bytes"] != float64(4096) || body.IdempotencyKey != "once" || body.Priority != "high" || body.IssueID != "PROJECT-42" || body.AgentID != "target-agent" {
				t.Errorf("wrong subscribe request %+v (%v)", body, err)
			}
		}
		_, _ = w.Write([]byte(`{"id":"event-id","status":"waiting"}`))
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-test")
	t.Setenv("MULTICA_TOKEN", "mat_test-token")
	var output bytes.Buffer
	eventCmd.SetOut(&output)
	defer eventCmd.SetOut(nil)
	subscribe, _, err := eventCmd.Find([]string{"subscribe"})
	if err != nil {
		t.Fatal(err)
	}
	flags := subscribe.Flags()
	for name, value := range map[string]string{"issue": "PROJECT-42", "agent": "target-agent", "host": "test-daemon", "min-cores": "2", "min-memory-bytes": "4096", "idempotency-key": "once", "priority": "high"} {
		if err := flags.Set(name, value); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = flags.Set(name, flags.Lookup(name).DefValue); flags.Lookup(name).Changed = false }()
	}
	if err := runEventSubscribe(subscribe, []string{"compute.capacity"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"list"}, {"waiting"}, {"status", "event-id"}, {"cancel", "event-id"}, {"priority", "event-id", "urgent"}} {
		cmd, _, err := eventCmd.Find(args)
		if err != nil {
			t.Fatal(err)
		}
		if err := runEventRead(cmd, args[1:]); err != nil {
			t.Fatal(err)
		}
	}
	want := "POST /api/events,GET /api/events/waiting,GET /api/events/waiting,GET /api/events/event-id,DELETE /api/events/waiting/event-id,PATCH /api/events/waiting/event-id"
	if strings.Join(requests, ",") != want || !strings.Contains(output.String(), "event-id") {
		t.Fatalf("requests=%v output=%q", requests, output.String())
	}
}
