package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestConversationPins(t *testing.T) {
	const ws = "3bd76849-e5c0-4c54-8332-1f000cd9c56f"
	const project = "47d55844-b982-4fc3-a474-5b2aca418616"
	const issue = "20cc7c80-7885-4d75-aa75-14bbb262711a"
	const otherIssue = "460971b8-0cbc-4905-a333-4d2a2fedc288"
	const chat = "9ca25e6e-10ef-4d08-8adb-a259fde369b3"
	const projectChat = "87efdd90-538e-4c4c-962c-16800efbd45d"
	const wrongWorkspace = "2af9a0cf-2ee5-4560-86dd-8d685fd41bae"
	const label = "报告 #1 / A&B"
	const encoded = "%E6%8A%A5%E5%91%8A+%231+%2F+A%26B"
	const att = "aa7b1fc4-3304-4179-a955-a7641820c89a"
	t.Chdir(t.TempDir())
	t.Setenv("MULTICA_WORKSPACE_ID", ws)
	t.Setenv("MULTICA_APP_URL", "https://app.test/")
	t.Setenv("MULTICA_TOKEN", "mat_pin_fixture")
	t.Setenv("MULTICA_AGENT_ID", "agent")
	t.Setenv("MULTICA_TASK_ID", "task")
	t.Setenv("MULTICA_DAEMON_PORT", "")
	t.Setenv("MULTICA_ISSUE_ID", "")
	t.Setenv("MULTICA_CHAT_SESSION_ID", "")
	if err := os.WriteFile("report.md", []byte("report"), 0600); err != nil {
		t.Fatal(err)
	}

	stored := map[string]map[string]string{}
	var writes, uploads int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/issues/MUL-1", "GET /api/issues/" + issue:
			fmt.Fprintf(w, `{"id":%q,"workspace_id":%q,"project_id":%q}`, issue, ws, project)
		case "GET /api/issues/MUL-2", "GET /api/issues/" + otherIssue:
			fmt.Fprintf(w, `{"id":%q,"workspace_id":%q,"project_id":%q}`, otherIssue, ws, project)
		case "GET /api/issues/MUL-3":
			fmt.Fprintf(w, `{"id":%q,"workspace_id":%q,"project_id":%q}`, issue, wrongWorkspace, project)
		case "GET /api/chat/sessions/" + projectChat:
			fmt.Fprintf(w, `{"id":%q,"workspace_id":%q,"project_id":%q}`, projectChat, ws, project)
		case "GET /api/chat/sessions/" + chat:
			fmt.Fprintf(w, `{"id":%q,"workspace_id":%q,"project_id":null}`, chat, ws)
		case "GET /api/workspaces/" + ws:
			io.WriteString(w, `{"slug":"lab"}`)
		case "POST /api/upload-file":
			uploads++
			file, _, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			defer file.Close()
			if r.FormValue("chat_session_id") != chat || r.FormValue("issue_id") != "" {
				t.Errorf("wrong upload scope: %v", r.Form)
			}
			fmt.Fprintf(w, `{"id":%q}`, att)
		default:
			kind := strings.TrimPrefix(r.URL.Path, "/api/conversations/")
			switch kind {
			case "issue/" + issue + "/pins", "issue/" + otherIssue + "/pins", "chat/" + chat + "/pins", "chat/" + projectChat + "/pins":
			default:
				t.Errorf("unexpected request %s %s", r.Method, r.URL)
				w.WriteHeader(404)
				return
			}
			switch r.Method {
			case "PUT":
				writes++
				var pin map[string]string
				if err := json.NewDecoder(r.Body).Decode(&pin); err != nil {
					t.Error(err)
					return
				}
				if pin["label"] != label {
					t.Errorf("label %q", pin["label"])
				}
				stored[kind] = pin
				fmt.Fprintf(w, `{"label":%q}`, pin["label"])
			case "GET":
				pins := []map[string]string{}
				if pin := stored[kind]; pin != nil {
					pins = append(pins, pin)
				}
				json.NewEncoder(w).Encode(pins)
			case "DELETE":
				writes++
				if r.URL.RawQuery != "label="+encoded {
					t.Errorf("delete query = %s", r.URL.RawQuery)
				}
				delete(stored, kind)
				fmt.Fprintf(w, `{"label":%q}`, label)
			default:
				t.Errorf("unexpected method %s", r.Method)
			}
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	run := func(kind string, args ...string) (string, error) {
		t.Helper()
		var cmd *cobra.Command
		if kind == "" {
			cmd = newProjectPinCommand()
		} else {
			cmd = newConversationPinCommand(kind)
		}
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SilenceUsage = true
		cmd.SetArgs(args)
		err := cmd.Execute()
		return out.String(), err
	}
	wantLink := func(out, want string) {
		t.Helper()
		if !strings.Contains(out, want) {
			t.Fatalf("link not directly copyable from JSON: %s", out)
		}
		var result any
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatal(err)
		}
		if rows, ok := result.([]any); ok {
			if len(rows) != 1 {
				t.Fatalf("want one row, got %v", rows)
			}
			result = rows[0]
		}
		if got := result.(map[string]any)["link"]; got != want {
			t.Fatalf("link = %q, want %q", got, want)
		}
	}
	for _, ref := range []string{"MUL-1", "MUL-2"} {
		out, err := run("", "add", project, "--issue", ref, "--label", label, "--path", "paper.pdf")
		if err != nil {
			t.Fatal(err)
		}
		id := issue
		if ref == "MUL-2" {
			id = otherIssue
		}
		wantLink(out, "https://app.test/lab/issues/"+id+"?pins=1&pin="+encoded)
	}
	out, err := run("", "update", project, "--issue", "MUL-1", "--label", label, "--attachment-id", att)
	if err != nil {
		t.Fatal(err)
	}
	wantLink(out, "https://app.test/lab/issues/"+issue+"?pins=1&pin="+encoded)
	if stored["issue/"+otherIssue+"/pins"]["path"] != "paper.pdf" {
		t.Fatal("second issue's pin changed")
	}
	out, err = run("", "add", project, "--chat", projectChat, "--label", label, "--path", "paper.pdf")
	if err != nil {
		t.Fatal(err)
	}
	wantLink(out, "https://app.test/lab/chat?session="+projectChat+"&pins=1&pin="+encoded)
	t.Setenv("MULTICA_CHAT_SESSION_ID", chat)
	out, err = run("chat", "publish", "report.md", "--label", label)
	if err != nil {
		t.Fatal(err)
	}
	wantLink(out, "https://app.test/lab/chat?session="+chat+"&pins=1&pin="+encoded)
	out, err = run("chat", "list", "--chat", chat)
	if err != nil {
		t.Fatal(err)
	}
	wantLink(out, "https://app.test/lab/chat?session="+chat+"&pins=1&pin="+encoded)
	out, err = run("chat", "link")
	if err != nil {
		t.Fatal(err)
	}
	wantLink(out, "https://app.test/lab/chat?session="+chat+"&pins=1")
	if _, err := run("", "remove", project, "--issue", "MUL-1", "--label", label); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 3 || uploads != 1 || writes != 6 {
		t.Fatalf("pins=%v, uploads=%d, writes=%d", stored, uploads, writes)
	}
	t.Setenv("MULTICA_CHAT_SESSION_ID", "")
	for _, args := range [][]string{
		{"add", project, "--label", label, "--path", "x"},
		{"add", project, "--issue", "MUL-1", "--chat", chat, "--label", label, "--path", "x"},
		{"add", project, "--chat", chat, "--label", label, "--path", "x"},
		{"add", project, "--chat", "invalid", "--label", label, "--path", "x"},
		{"add", project, "--issue", "", "--label", label, "--path", "x"},
		{"add", project, "--issue", "MUL-3", "--label", label, "--path", "x"},
		{"add", "", "--issue", "MUL-1", "--label", label, "--path", "x"},
	} {
		if _, err := run("", args...); err == nil {
			t.Errorf("expected rejection for %v", args)
		}
	}
	if writes != 6 || uploads != 1 {
		t.Fatal("invalid scopes performed writes")
	}
	t.Setenv("MULTICA_ISSUE_ID", issue)
	out, err = run("issue", "link")
	if err != nil {
		t.Fatal(err)
	}
	wantLink(out, "https://app.test/lab/issues/"+issue+"?pins=1")
	t.Setenv("MULTICA_APP_URL", "")
	t.Setenv("FRONTEND_ORIGIN", "")
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", t.TempDir())
	out, err = run("issue", "link", "--label", label)
	if err != nil {
		t.Fatal(err)
	}
	wantLink(out, "/lab/issues/"+issue+"?pins=1&pin="+encoded)
}
