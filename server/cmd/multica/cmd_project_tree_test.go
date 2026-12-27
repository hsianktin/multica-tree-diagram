package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestProjectTreeCLI(t *testing.T) {
	const project = "9caff3df-a6da-4413-ab3e-9275c7f630d2"
	const node = "b8d853e0-fa50-4f40-989d-53593ae047cd"
	const agent = "a9c2464f-362e-4de7-b0e7-bead443a9ac9"
	const issue = "4616172a-ba0b-4cae-b9da-73bbd198b049"
	const task = "9557928f-70c5-4f21-9a10-3a5224340662"
	const token = "mat_tree_cli_fixture"
	base, next := filepath.Join(t.TempDir(), "base"), filepath.Join(t.TempDir(), "next")
	for file, body := range map[string]string{base: "old", next: "new\n"} {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		args    []string
		method  string
		path    string
		payload map[string]any
	}{
		{[]string{"summary", project, node, "--base-file", base, "--file", next}, "PATCH", "/nodes/" + node + "/summary", map[string]any{"summary_base": "old", "summary": "new\n"}},
		{[]string{"reports", "list", project}, "GET", "/reports", nil},
		{[]string{"reports", "get", project, "final", "2"}, "GET", "/reports/final/2", nil},
		{[]string{"reports", "create", project, "status", "--base-version", "0"}, "POST", "/reports", map[string]any{"kind": "status", "base_version": float64(0)}},
		{[]string{"reports", "schedule", project, "weekly"}, "PUT", "/reports/schedule", map[string]any{"hours": float64(168)}},
		{[]string{"reports", "schedule", project, "off"}, "PUT", "/reports/schedule", map[string]any{"hours": float64(0)}},
		{[]string{"pin", "legacy-list", project}, "GET", "/files/pins?legacy=true", nil},
		{[]string{"files", "save", project, "a b/c.md", "--base-file", base, "--file", next}, "PUT", "/files/content?path=a+b%2Fc.md", map[string]any{"base": "old", "text": "new\n"}},
		{[]string{"files", "attach", project, "a b/c.md", "--issue", "PRJ-12"}, "POST", "/files/attach", map[string]any{"path": "a b/c.md", "issue": "PRJ-12"}},
		{[]string{"files", "list", project}, "GET", "/files", nil},
		{[]string{"files", "list", project, "--path", "a & b/c"}, "GET", "/files?path=a+%26+b%2Fc", nil},
		{[]string{"list", project, "--output", "json"}, "GET", "/tree", nil},
		{[]string{"create", project, "--title", "Root"}, "POST", "/nodes", map[string]any{"title": "Root", "summary": ""}},
		{[]string{"branch", project, node, "--title", "Exploration"}, "POST", "/nodes/" + node + "/branches",
			map[string]any{"title": "Exploration", "summary": "", "relation_type": "SUBSET"}},
		{[]string{"branch", project, node, "--relation", "and", "--title", "Lemma", "--issue", issue}, "POST", "/nodes/" + node + "/branches",
			map[string]any{"title": "Lemma", "summary": "", "relation_type": "AND", "issue_id": issue}},
		{[]string{"run", project, node}, "POST", "/nodes/" + node + "/runs", map[string]any{}},
		{[]string{"run", project, node, "--agent", agent}, "POST", "/nodes/" + node + "/runs", map[string]any{"agent_id": agent}},
		{[]string{"run", project, node, "--issue", issue}, "POST", "/nodes/" + node + "/runs", map[string]any{"issue_id": issue}},
		{[]string{"reopen", project, node}, "POST", "/tree/reopen", map[string]any{"node_ids": []any{node}}},
		{[]string{"reopen", project, node, task, "--reason", "Missing controls"}, "POST", "/tree/reopen", map[string]any{"node_ids": []any{node, task}, "reason": "Missing controls"}},
		{[]string{"conclude", project, node, "proved"}, "PATCH", "/nodes/" + node + "/status", map[string]any{"status": "proved"}},
		{[]string{"conclude", project, node, "proved", "--evidence", "Lemma 1"}, "PATCH", "/nodes/" + node + "/status", map[string]any{"status": "proved", "evidence": "Lemma 1"}},
		{[]string{"conclude", project, node, "refuted", "--prune-open"}, "PATCH", "/nodes/" + node + "/status", map[string]any{"status": "refuted", "prune_open": true}},
		{[]string{"conclude", project, node, "refuted"}, "PATCH", "/nodes/" + node + "/status", map[string]any{"status": "refuted"}},
		{[]string{"progress", project, node}, "GET", "/nodes/" + node + "/progress", nil},
		{[]string{"follow", project, node, issue}, "PUT", "/nodes/" + node + "/progress/follows/" + issue, nil},
		{[]string{"unfollow", project, node, issue}, "DELETE", "/nodes/" + node + "/progress/follows/" + issue, nil},
		{[]string{"milestone", project, node, issue}, "POST", "/nodes/" + node + "/progress/milestones/" + issue, nil},
		{[]string{"messages", project, "main"}, "GET", "/messages", nil},
		{[]string{"messages", project, node}, "GET", "/messages?node_id=" + node, nil},
		{[]string{"sync", project, node, issue}, "POST", "/steer", map[string]any{"node_id": node, "source_message_id": issue, "sync_to_main": true}},
		{[]string{"consensus", "list", project}, "GET", "/consensus", nil},
		{[]string{"consensus", "get", project, issue}, "GET", "/consensus/" + issue, nil},
		{[]string{"consensus", "search", project, "estimate", "--limit", "3", "--status", "valid", "--type", "lemma"}, "POST", "/consensus/search", map[string]any{"query": "estimate", "limit": float64(3), "entity_type": "LEMMA", "status": "valid"}},
		{[]string{"consensus", "create", project, "--type", "lemma", "--title", "Proof", "--summary", "**done**", "--source-node", node, "--cite", issue}, "POST", "/consensus", map[string]any{"title": "Proof", "summary": "**done**", "entity_type": "LEMMA", "source_node_id": node, "cited_node_ids": []any{issue}}},
	} {
		t.Run(test.args[0]+test.path, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != test.method || r.URL.RequestURI() != "/api/projects/"+project+test.path {
					t.Errorf("request = %s %s, want %s %s", r.Method, r.URL.RequestURI(), test.method, test.path)
				}
				if r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("X-Task-ID") != task {
					t.Error("task credential or task identity was not sent")
				}
				if test.payload != nil {
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !reflect.DeepEqual(body, test.payload) {
						t.Errorf("request body = %v (%v), want %v", body, err, test.payload)
					}
				}
				if test.path == "/tree/reopen" {
					var nodes []map[string]any
					for _, id := range test.payload["node_ids"].([]any) {
						nodes = append(nodes, map[string]any{"id": id, "status": "running"})
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "nodes": nodes})
					return
				}
				if test.path == "/tree" {
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "issue_activity": []any{
						map[string]any{"issue_id": issue, "node_id": node, "active_task_ids": []string{task, "another-run"}},
						map[string]any{"active_task_ids": []string{"another-run"}},
					}})
					return
				}
				_, _ = io.WriteString(w, `{"ok":true}`)
			}))
			defer srv.Close()
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "test-ws")
			t.Setenv("MULTICA_TOKEN", token)
			t.Setenv("MULTICA_AGENT_ID", agent)
			t.Setenv("MULTICA_TASK_ID", task)
			t.Setenv("MULTICA_DAEMON_PORT", "")
			cmd := newProjectTreeCommand()
			switch test.args[0] {
			case "reports":
				cmd = newProjectReportsCommand()
				cmd.SetArgs(test.args[1:])
			case "pin":
				cmd = newProjectPinCommand()
				cmd.SetArgs(test.args[1:])
			case "files":
				cmd = newProjectFilesCommand()
				cmd.SetArgs(test.args[1:])
			case "consensus":
				cmd = newProjectConsensusCommand()
				cmd.SetArgs(test.args[1:])
			default:
				cmd.SetArgs(test.args)
			}
			var out bytes.Buffer
			cmd.SetOut(&out)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			var result struct {
				OK       bool
				Activity []struct {
					IssueID string   `json:"issue_id"`
					NodeID  string   `json:"node_id"`
					Active  []string `json:"active_task_ids"`
					ThisRun string   `json:"this_run_task_id"`
				} `json:"issue_activity"`
			}
			if err := json.Unmarshal(out.Bytes(), &result); err != nil || !result.OK {
				t.Fatalf("output = %q (%v)", out.String(), err)
			}
			if test.path == "/tree" && (len(result.Activity) != 2 || result.Activity[0].IssueID != issue || result.Activity[0].NodeID != node || !reflect.DeepEqual(result.Activity[0].Active, []string{task, "another-run"}) || result.Activity[0].ThisRun != task || result.Activity[1].ThisRun != "") {
				t.Fatalf("lost activity: %s", out.String())
			}
		})
	}
}

func TestProjectFileDownload(t *testing.T) {
	const project = "9caff3df-a6da-4413-ab3e-9275c7f630d2"
	const data = "exact\x00bytes"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/projects/"+project+"/files/download" || r.URL.Query().Get("path") != "a b/c&d" || r.Header.Get("X-Task-ID") != "task" {
			t.Error("wrong download request")
		}
		_, _ = io.WriteString(w, data)
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_TOKEN", "mat_fixture")
	t.Setenv("MULTICA_TASK_ID", "task")
	t.Setenv("MULTICA_DAEMON_PORT", "")
	dest := filepath.Join(t.TempDir(), "download")
	run := func() error {
		cmd := newProjectFilesCommand()
		cmd.SetArgs([]string{"download", project, "a b/c&d", "--file", dest})
		cmd.SetOut(io.Discard)
		return cmd.Execute()
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil {
		t.Fatal("overwrote existing file")
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != data {
		t.Fatalf("download = %q, err = %v", got, err)
	}
}

func TestReopenRejectsMalformedReceipt(t *testing.T) {
	for _, body := range []string{
		`{}`, `{"nodes":false}`, `{"nodes":[{"id":"a","status":"running"}]}`,
		`{"nodes":[{"id":"a","status":"proved"},{"id":"b","status":"running"}]}`,
		`{"nodes":[{"id":"c","status":"running"},{"id":"b","status":"running"}]}`,
	} {
		if verifyReopenedNodes(json.RawMessage(body), []string{"a", "b"}) == nil {
			t.Errorf("accepted invalid receipt %s", body)
		}
	}
}

func TestProjectTreeReorganize(t *testing.T) {
	const project = "9caff3df-a6da-4413-ab3e-9275c7f630d2"
	const source = "b8d853e0-fa50-4f40-989d-53593ae047cd"
	const target = "a9c2464f-362e-4de7-b0e7-bead443a9ac9"
	const issue = "4616172a-ba0b-4cae-b9da-73bbd198b049"
	const lookup = "GET /api/projects?workspace_id=test-ws"
	const post = "POST /api/projects/" + project + "/tree/reorganize"
	t.Setenv("MULTICA_WORKSPACE_ID", "test-ws")
	t.Setenv("MULTICA_TOKEN", "mat_tree_fixture")
	t.Setenv("MULTICA_TASK_ID", "tree-task")

	for _, tc := range []struct {
		name, action, ref, relation, wantRelation string
		issueID                                   any
		wantRequests                              []string
		wantError                                 string
	}{
		{"default move", "move", project, "", "", nil, []string{post}, ""},
		{"subset", "move", project, "subset", "SUBSET", nil, []string{post}, ""},
		{"and", "move", project[:8], " and ", "AND", nil, []string{lookup, post}, ""},
		{"or", "move", project, "OR", "OR", nil, []string{post}, ""},
		{"refutation", "move", project, "refutation", "REFUTATION", nil, []string{post}, ""},
		{"merge", "merge", project[:8], "", "", nil, []string{lookup, post}, ""},
		{"merge linked issue", "merge", project, "", "", issue, []string{post}, ""},
		{"demote", "demote", project[:8], "", "", issue, []string{lookup, post}, ""},
		{"unresolved", "merge", "aaaa", "", "", nil, []string{lookup}, "no project found"},
		{"cycle", "move", project, "", "", nil, []string{post}, "would create a cycle"},
		{"busy", "merge", project, "", "", nil, []string{post}, "active work"},
		{"root", "demote", project, "", "", nil, []string{post}, "cannot demote root"},
		{"unlinked target", "demote", project, "", "", nil, []string{post}, "target has no backing issue"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{tc.action, tc.ref, source, target, "--output", "json"}
			want := map[string]any{"action": tc.action, "node_id": source, "target_id": target}
			if tc.relation != "" {
				args = append(args, "--relation", tc.relation)
				want["relation_type"] = tc.wantRelation
			}
			receipt := map[string]any{"action": tc.action, "node_id": source, "target_id": target, "issue_id": tc.issueID, "extra": true}
			var requests []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				request := r.Method + " " + r.URL.RequestURI()
				requests = append(requests, request)
				if r.Header.Get("X-Workspace-ID") != "test-ws" || r.Header.Get("X-Task-ID") != "tree-task" || r.Header.Get("Authorization") != "Bearer mat_tree_fixture" {
					t.Error("missing workspace or task identity")
				}
				if request == lookup {
					_, _ = io.WriteString(w, `{"projects":[{"id":"`+project+`"}]}`)
					return
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !reflect.DeepEqual(body, want) {
					t.Errorf("body = %v (%v), want %v", body, err, want)
				}
				if tc.wantError != "" {
					w.WriteHeader(http.StatusConflict)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": tc.wantError})
					return
				}
				_ = json.NewEncoder(w).Encode(receipt)
			}))
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			cmd := newProjectTreeCommand()
			cmd.SetArgs(args)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			err := cmd.Execute()
			srv.Close()
			if !reflect.DeepEqual(requests, tc.wantRequests) {
				t.Errorf("requests = %v, want %v", requests, tc.wantRequests)
			}
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || out.Len() != 0 {
					t.Errorf("error = %v, want %q and empty stdout, got %q", err, tc.wantError, out.String())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(out.Bytes(), &got); err != nil || !reflect.DeepEqual(got, receipt) {
				t.Errorf("output = %q (%v), want %v", out.String(), err, receipt)
			}
		})
	}
}

func TestProjectTreeReorganizeInvalidArgs(t *testing.T) {
	const project = "9caff3df"
	const source = "b8d853e0-fa50-4f40-989d-53593ae047cd"
	const target = "a9c2464f-362e-4de7-b0e7-bead443a9ac9"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL)
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "test-ws")
	t.Setenv("MULTICA_TOKEN", "mat_tree_fixture")
	for _, args := range [][]string{
		{"move", project, source},
		{"merge", project},
		{"demote", project, source, target, source},
		{"move", project, "main", target},
		{"merge", project, source, target[:8]},
		{"demote", project, source, strings.ToUpper(source)},
		{"move", project, source, target, "--relation", "invalid"},
		{"move", project, source, target, "--relation="},
		{"merge", project, source, target, "--relation", "AND"},
		{"demote", project, source, target, "--relation", "OR"},
		{"demote", project, source, target, "--output", "text"},
	} {
		cmd := newProjectTreeCommand()
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs(args)
		if cmd.Execute() == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestProjectTreeReorganizeRejectsUnconfirmedResults(t *testing.T) {
	const source = "b8d853e0-fa50-4f40-989d-53593ae047cd"
	const target = "a9c2464f-362e-4de7-b0e7-bead443a9ac9"
	const issue = "4616172a-ba0b-4cae-b9da-73bbd198b049"
	for _, result := range []map[string]any{
		{"action": "merge", "node_id": source, "target_id": target, "issue_id": issue},
		{"action": "demote", "node_id": issue, "target_id": target, "issue_id": issue},
		{"action": "demote", "node_id": source, "target_id": issue, "issue_id": issue},
		{"action": "demote", "node_id": source, "target_id": target},
		{"action": "demote", "node_id": source, "target_id": target, "issue_id": nil},
		{"action": "demote", "node_id": source, "target_id": target, "issue_id": "bad"},
	} {
		raw, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if verifyTreeReorganization(raw, "demote", source, target) == nil {
			t.Errorf("accepted invalid result %s", raw)
		}
	}
}
