package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestProjectFiles(t *testing.T) {
	g := newGateTree(t, "Published files")
	other := newGateTree(t, "Separate project")
	attachment := createTestAttachment(t, g.backingIssue("Observation"))
	createTestAttachment(t, other.backingIssue("Separate file"))
	base := t.TempDir()
	t.Setenv("MULTICA_PROJECT_FILES_ROOT", base)
	var list struct {
		Attachments []struct{ ID string }
		Entries     []struct{ Name string }
		Mounted     bool
	}
	get := func(path string) {
		t.Helper()
		propositionRequest(t, "GET", g.base+"/files"+path, testWorkspaceID, "", 200, &list)
	}
	get("")
	if list.Mounted || len(list.Attachments) != 1 || list.Attachments[0].ID != attachment {
		t.Fatalf("attachments: %+v", list)
	}
	folder := filepath.Join(base, testWorkspaceID, g.project, "notes")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"paper.md", ".hidden"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("paper"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	get("?path=notes")
	if !list.Mounted || len(list.Entries) != 1 || list.Entries[0].Name != "paper.md" || len(list.Attachments) > 0 {
		t.Fatalf("folder: %+v", list)
	}
	propositionRequest(t, "GET", g.base+"/files/download?path=notes/paper.md", testWorkspaceID, "", 200, nil)
	propositionRequest(t, "GET", g.base+"/files/download?path=notes/.hidden", testWorkspaceID, "", 404, nil)
	propositionRequest(t, "GET", other.base+"/files/download?path=notes/paper.md", testWorkspaceID, "", 404, nil)
}

func TestProjectFileEditAndLink(t *testing.T) {
	g := newGateTree(t, "Edit original")
	other := newGateTree(t, "Separate")
	issue := g.backingIssue("Live reference")
	root := t.TempDir()
	t.Setenv("MULTICA_PROJECT_FILES_ROOT", root)
	folder := filepath.Join(root, testWorkspaceID, g.project)
	if err := os.MkdirAll(filepath.Join(folder, "notes"), 0755); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(folder, "notes", "a b.md")
	for _, name := range []string{original, filepath.Join(folder, "TODO.md"), filepath.Join(folder, ".hidden.md")} {
		if err := os.WriteFile(name, []byte("before"), 0640); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(original, filepath.Join(folder, "alias.md")); err != nil {
		t.Fatal(err)
	}
	task := g.f.Task(t, g.agent, testutil.Cols{"issue_id": issue, "status": "running", "runtime_id": g.runtime})
	request := researchTaskHTTP(t, g, task, g.agent)
	otherRequest := researchTaskHTTP(t, g, other.run("root"), other.agent)
	const path = "/files/content?path=notes/a+b.md"
	const edit = `{"base":"before","text":"after"}`
	t.Setenv("MULTICA_PROJECT_FILES_EDIT", "false")
	request("PUT", path, edit, 403, nil)
	t.Setenv("MULTICA_PROJECT_FILES_EDIT", "true")
	otherRequest("PUT", path, edit, 403, nil)
	request("PUT", "/files/content?path=TODO.md", edit, 403, nil)
	for _, name := range []string{".hidden.md", "alias.md", "../other.md"} {
		request("PUT", "/files/content?path="+name, edit, 404, nil)
	}
	var att, again struct {
		ID          string
		URL         string
		DownloadURL string `json:"download_url"`
	}
	attach := func(id string) string { return `{"issue":"` + id + `","path":"notes/a b.md"}` }
	request("POST", "/files/attach", attach(other.backingIssue("Other")), 404, nil)
	request("POST", "/files/attach", attach(issue), 200, &att)
	request("POST", "/files/attach", attach(issue), 200, &again)
	if att.ID == "" || att.ID != again.ID || att.URL != att.DownloadURL {
		t.Fatal("expected one live attachment")
	}
	request("PUT", path, edit, 200, nil)
	request("PUT", path, `{"base":"before","text":"stale"}`, 409, nil)
	check := func() {
		data, err := os.ReadFile(original)
		if err != nil || string(data) != "after" {
			t.Fatal("unexpected original", err)
		}
	}
	check()
	meta := "/api/attachments/" + att.ID
	propositionRequest(t, "GET", meta, testWorkspaceID, "", 200, &again)
	for _, route := range []string{att.DownloadURL, again.DownloadURL, meta + "/content"} {
		req, err := http.NewRequestWithContext(t.Context(), "GET", testServer.URL+route, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+testToken)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		res, err := testServer.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || string(data) != "after" {
			t.Fatalf("linked read returned %d %q", res.StatusCode, data)
		}
	}
	propositionRequest(t, "DELETE", meta, testWorkspaceID, "", 204, nil)
	check()
}

// Project-wide pins are retired. Old clients see none and cannot write any; the
// stored rows stay readable on request. Conversation pins are tested in
// conversation_file_pin_test.go.
func TestLegacyProjectFilePinsAreReadOnly(t *testing.T) {
	g := newGateTree(t, "Pins")
	other := newGateTree(t, "Other project")
	issue := g.backingIssue("Paper")
	request := researchTaskHTTP(t, g, g.f.Task(t, g.agent, testutil.Cols{"issue_id": issue, "status": "running", "runtime_id": g.runtime}), g.agent)
	foreign := researchTaskHTTP(t, g, other.run("root"), other.agent)
	const pins = "/files/pins"
	attachment := createTestAttachment(t, issue)
	moved := createTestAttachment(t, other.backingIssue("Elsewhere"))
	for label, id := range map[string]string{"Draft": attachment, "Moved": moved} {
		g.f.Exec(t, `INSERT INTO project_file_pin (workspace_id, project_id, label, attachment_id) VALUES ($1, $2, $3, $4)`, testWorkspaceID, g.project, label, id)
	}
	g.f.Exec(t, `INSERT INTO project_file_pin (workspace_id, project_id, label, path) VALUES ($1, $2, 'Notes', 'notes.md')`, testWorkspaceID, g.project)

	type pin struct {
		Label, Path  string
		AttachmentID string `json:"attachment_id"`
		IssueID      string `json:"issue_id"`
	}
	var list []pin
	request("GET", pins, "", 200, &list)
	if list == nil || len(list) != 0 {
		t.Fatalf("old clients still see project-wide pins: %+v", list)
	}
	request("PUT", pins, `{"label":"Draft","attachment_id":"`+attachment+`"}`, 410, nil)
	request("DELETE", pins+"?label=Draft", "", 410, nil)
	foreign("GET", pins+"?legacy=true", "", 404, nil)
	foreign("PUT", pins, `{"label":"Draft","path":"notes.md"}`, 404, nil)
	request("GET", pins+"?legacy=true", "", 200, &list)
	got := map[string]pin{}
	for _, p := range list {
		got[p.Label] = p
	}
	if len(list) != 2 || got["Notes"].Path != "notes.md" || got["Notes"].IssueID != "" ||
		got["Draft"].AttachmentID != attachment || got["Draft"].IssueID != issue {
		t.Fatalf("legacy pins: %+v", list)
	}
	request("GET", "/files/attachment?attachment_id="+moved, "", 404, nil)
}
