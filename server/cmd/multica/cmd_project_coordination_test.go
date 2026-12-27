package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const coordinationFixture = `{"truncated":true,"restricted":false,"summary":{"unknown":1},
	"conversations":[{"id":"a","title":"A"},{"id":"b","title":"B"},{"id":"c","title":"C"},{"id":"d","title":"D"},{"id":"e","title":"E"}],
	"exchanges":[{"id":"1","from":"a","to":"b","state":"no_run"},{"id":"2","from":"b","to":"c","state":"answered"},
		{"id":"3","from":"b","to":"a","state":"unknown"},{"id":"4","from":"a","to":"b","state":"added_later"},{"id":"5","from":"c","to":"a","state":"note"}],
	"runs":[{"id":"r"}],"waits":[{"id":"w","issue_id":"d"}]}`

func TestOpenCoordination(t *testing.T) {
	raw, err := openCoordination(json.RawMessage(coordinationFixture))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Truncated     bool
		Conversations []struct{ ID string }
		Exchanges     []struct{ ID string }
		Waits         []struct{ ID string }
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	ids := ""
	for _, e := range got.Exchanges {
		ids += e.ID
	}
	for _, c := range got.Conversations {
		ids += c.ID
	}
	if ids != "134abd" || !got.Truncated || len(got.Waits) != 1 || strings.Contains(string(raw), `"runs"`) {
		t.Errorf("got %s", raw)
	}
	if _, err := openCoordination(json.RawMessage(`[]`)); err == nil {
		t.Error("a malformed response must fail, not look quiet")
	}
}

func TestProjectCoordinationCommand(t *testing.T) {
	const project = "11111111-1111-4111-8111-111111111111"
	var asked string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("%s %s: the command must only read", r.Method, r.URL)
		}
		if strings.HasSuffix(r.URL.Path, "/coordination") {
			asked = r.URL.String()
			_, _ = w.Write([]byte(coordinationFixture))
			return
		}
		_, _ = w.Write([]byte(`{"id":"` + project + `"}`))
	}))
	defer server.Close()
	t.Setenv("MULTICA_SERVER_URL", server.URL)
	t.Setenv("MULTICA_TOKEN", "mat_test")
	t.Setenv("MULTICA_WORKSPACE_ID", "22222222-2222-4222-8222-222222222222")

	run := func(args ...string) (string, error) {
		cmd := newProjectCoordinationCommand()
		var out strings.Builder
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		return out.String(), cmd.Execute()
	}
	if _, err := run(project, "--window", "7d", "--all"); err != nil || asked != "/api/projects/"+project+"/coordination?window=7d" {
		t.Errorf("asked %q: %v", asked, err)
	}
	asked = ""
	if _, err := run(project, "--window", "1y"); err == nil || asked != "" {
		t.Errorf("an unknown window must fail before any request, asked %q: %v", asked, err)
	}
}
