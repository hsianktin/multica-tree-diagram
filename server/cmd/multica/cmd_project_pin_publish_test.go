package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestProjectPinPublish(t *testing.T) {
	const project = "9caff3df-a6da-4413-ab3e-9275c7f630d2"
	const workspace = "e9d4363b-31a1-406d-b549-41c806c65add"
	const issue = "4616172a-ba0b-4cae-b9da-73bbd198b049"
	t.Chdir(t.TempDir())
	for _, file := range []string{"index.html", "plot.png"} {
		if err := os.WriteFile(file, []byte("content of "+file), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MULTICA_WORKSPACE_ID", workspace)
	t.Setenv("MULTICA_APP_URL", "https://app.example.test")
	t.Setenv("MULTICA_TOKEN", "mat_pin_fixture")
	t.Setenv("MULTICA_AGENT_ID", "a9c2464f-362e-4de7-b0e7-bead443a9ac9")
	t.Setenv("MULTICA_TASK_ID", "9557928f-70c5-4f21-9a10-3a5224340662")
	t.Setenv("MULTICA_DAEMON_PORT", "")
	for _, tc := range []struct {
		name    string
		args    []string
		want    []string
		wantErr string
	}{
		{"batch", []string{"index.html", "plot.png"}, []string{"index.html", "plot.png"}, ""},
		{"label", []string{"plot.png", "--label", "Figure"}, []string{"Figure"}, ""},
		{"duplicate", []string{"index.html", "./index.html"}, nil, "duplicate"},
		{"missing", []string{"plot.png", "missing.md"}, nil, "missing.md"},
		{"url", []string{"plot.png", "https://example.com/test.png"}, nil, "local"},
		{"ambiguous", []string{"index.html", "plot.png", "--label", "A"}, nil, "--label"},
		{"other project", []string{"plot.png"}, nil, "project"},
		{"upload failed", []string{"index.html", "plot.png"}, []string{"index.html"}, "published 1/2 pins"},
		{"pin failed", []string{"index.html", "plot.png"}, []string{"index.html"}, "upload-plot.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var uploads int
			var labels []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/issues/MUL-123":
					id := project
					if tc.name == "other project" {
						id = "other"
					}
					fmt.Fprintf(w, `{"id":%q,"project_id":%q,"workspace_id":%q}`, issue, id, workspace)
				case "GET /api/workspaces/" + workspace:
					_, _ = io.WriteString(w, `{"slug":"science"}`)
				case "POST /api/upload-file":
					uploads++
					if tc.name == "upload failed" && uploads == 2 {
						http.Error(w, "unavailable", http.StatusForbidden)
						return
					}
					file, header, err := r.FormFile("file")
					if err != nil {
						t.Error(err)
						return
					}
					defer file.Close()
					content, err := io.ReadAll(file)
					if err != nil || string(content) != "content of "+header.Filename || r.FormValue("issue_id") != issue {
						t.Errorf("unexpected upload %v %q", err, content)
					}
					fmt.Fprintf(w, `{"id":"upload-%s"}`, header.Filename)
				case "PUT /api/conversations/issue/" + issue + "/pins":
					var pin map[string]string
					if err := json.NewDecoder(r.Body).Decode(&pin); err != nil {
						t.Error(err)
						return
					}
					if pin["attachment_id"] != "upload-"+tc.args[len(labels)] {
						t.Errorf("bad pin %v", pin)
					}
					if tc.name == "pin failed" && len(labels) == 1 {
						http.Error(w, "unavailable", http.StatusForbidden)
						return
					}
					labels = append(labels, pin["label"])
					_, _ = io.WriteString(w, `{"ok":true}`)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
			}))
			defer srv.Close()
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			cmd := newProjectPinCommand()
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			cmd.SilenceUsage = true
			cmd.SetArgs(append([]string{"publish", project, "--issue", "MUL-123"}, tc.args...))
			err := cmd.Execute()
			if tc.wantErr == "" {
				var result []map[string]string
				if err != nil || json.Unmarshal(out.Bytes(), &result) != nil || len(result) != len(tc.want) {
					t.Fatalf("publish: %v %s", err, out.String())
				}
				for i, pin := range result {
					if pin["label"] != tc.want[i] || pin["attachment_id"] != "upload-"+tc.args[i] || pin["link"] != "https://app.example.test/science/issues/"+issue+"?pins=1&pin="+tc.want[i] {
						t.Errorf("bad result %v", pin)
					}
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("wanted %q, got %v", tc.wantErr, err)
				}
				if len(tc.want) > 0 {
					var prefix []map[string]string
					if json.Unmarshal(out.Bytes(), &prefix) != nil || len(prefix) != len(tc.want) || prefix[0]["label"] != tc.want[0] || prefix[0]["link"] == "" {
						t.Fatalf("missing published prefix: %s", out.String())
					}
				}
			}
			if !reflect.DeepEqual(labels, tc.want) || (tc.want == nil && uploads != 0) {
				t.Fatalf("published %v (%d uploads), want %v", labels, uploads, tc.want)
			}
		})
	}
}
