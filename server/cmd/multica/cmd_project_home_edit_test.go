package main

import (
	"context"
	"reflect"
	"testing"
)

type fakeProjectCoverUploader struct{}

func (fakeProjectCoverUploader) UploadFileWithURL(context.Context, []byte, string) (string, string, error) {
	return "attachment-id", "/uploads/workspaces/workspace-id/cover.png", nil
}

func TestUploadProjectCoverUsesURLNotAttachmentID(t *testing.T) {
	got, err := uploadProjectCover(context.Background(), fakeProjectCoverUploader{}, []byte("image"), "cover.png")
	if err != nil {
		t.Fatal(err)
	}
	if want := "/uploads/workspaces/workspace-id/cover.png"; got != want {
		t.Fatalf("cover = %q, want uploaded URL %q", got, want)
	}
}

type idOnlyCoverUploader struct{}

func (idOnlyCoverUploader) UploadFileWithURL(context.Context, []byte, string) (string, string, error) {
	return "02b1b018-35d2-7d55-952e-71c8944ada05", "02b1b018-35d2-7d55-952e-71c8944ada05", nil
}

func TestUploadProjectCoverRefusesNonURL(t *testing.T) {
	if got, err := uploadProjectCover(context.Background(), idOnlyCoverUploader{}, []byte("image"), "cover.png"); err == nil {
		t.Fatalf("cover = %q, want an error for a bare attachment ID", got)
	}
}

func TestNormalizeCoverURL(t *testing.T) {
	for _, c := range []struct {
		in, want string
		ok       bool
	}{
		{"/uploads/workspaces/w/a.jpg", "/uploads/workspaces/w/a.jpg", true},
		{"http://192.0.2.44:8090/uploads/workspaces/w/a.png", "/uploads/workspaces/w/a.png", true},
		{"https://demo1.example.net/uploads/workspaces/w/a.png?x=1", "/uploads/workspaces/w/a.png", true},
		{"https://images.example.com/a.jpg", "https://images.example.com/a.jpg", true},
		{"data:image/png;base64,AAAA", "data:image/png;base64,AAAA", true},
		{"02b1b018-35d2-7d55-952e-71c8944ada05", "", false},
		{"http://example.com/a.jpg", "", false},
		{"cover.jpg", "", false},
		{"", "", false},
	} {
		got, ok := normalizeCoverURL(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("normalizeCoverURL(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestUpsertLinkCreatesThenReplaces(t *testing.T) {
	o := map[string]any{}
	upsertLink(o, "downloads", "Download", "actions", map[string]any{"label": "Windows", "url": "https://x/a-0.1.5.exe"})
	upsertLink(o, "downloads", "", "", map[string]any{"label": "Linux", "url": "https://x/a.AppImage"})
	// Same label, new release: replaced in place, not duplicated.
	upsertLink(o, "downloads", "Download 0.1.6", "", map[string]any{"label": "Windows", "url": "https://x/a-0.1.6.exe"})

	_, s := findSection(o, "downloads")
	if s["after"] != "actions" || s["title"] != "Download 0.1.6" || s["type"] != "links" {
		t.Fatalf("section = %v", s)
	}
	items := s["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["url"] != "https://x/a-0.1.6.exe" {
		t.Fatalf("items = %v", items)
	}
}

func TestRemoveLinks(t *testing.T) {
	o := map[string]any{}
	upsertLink(o, "downloads", "", "", map[string]any{"label": "A", "url": "https://x/a"})
	upsertLink(o, "downloads", "", "", map[string]any{"label": "B", "url": "https://x/b"})
	if n := removeLinks(o, "downloads", "", "A", false); n != 1 {
		t.Fatalf("removed %d", n)
	}
	if n := removeLinks(o, "nope", "https://x/b", "", false); n != 0 {
		t.Fatalf("removed %d from a missing section", n)
	}
	if n := removeLinks(o, "downloads", "", "", true); n != 1 || o["add"] != nil {
		t.Fatalf("whole section: removed %d, add=%v", n, o["add"])
	}
}

func TestSetHidden(t *testing.T) {
	o := map[string]any{}
	setHidden(o, "rhythm", true)
	setHidden(o, "rhythm", true)
	setHidden(o, "crew", true)
	if !reflect.DeepEqual(o["hide"], []any{"rhythm", "crew"}) {
		t.Fatalf("hide = %v", o["hide"])
	}
	setHidden(o, "rhythm", false)
	setHidden(o, "crew", false)
	if _, ok := o["hide"]; ok {
		t.Fatalf("empty hide list should be dropped: %v", o)
	}
}

func TestMergeBriefKeepsSyncMarkers(t *testing.T) {
	current := "<!-- td:board=multica -->\n<!-- td:dir=/x -->\n\nOld brief."
	got := mergeBrief(current, "New brief.\n")
	want := "<!-- td:board=multica -->\n<!-- td:dir=/x -->\n\nNew brief."
	if got != want {
		t.Fatalf("got %q", got)
	}
	if got := mergeBrief("Plain.", "New."); got != "New." {
		t.Fatalf("no markers: %q", got)
	}
	if got := mergeBrief(current, want); got != want {
		t.Fatalf("markers already present should not double: %q", got)
	}
	current = "<!-- td:board=multica -->\n<!-- obsidian-figures:start -->\n<!-- td:dir=/x -->\n\nOld brief."
	got = mergeBrief(current, "<!-- obsidian-figures:start -->\n\nNew brief.")
	want = "<!-- td:board=multica -->\n<!-- td:dir=/x -->\n\n<!-- obsidian-figures:start -->\n\nNew brief."
	if got != want {
		t.Fatalf("non-sync comments should be replaced with the brief, got %q", got)
	}
}

func TestValidLinkURL(t *testing.T) {
	for u, ok := range map[string]bool{
		"https://example.com/a.exe":   true,
		"/uploads/workspaces/w/x.jpg": true,
		"javascript:alert(1)":         false,
		"ftp://x/y":                   false,
		"relative/path":               false,
	} {
		if validLinkURL(u) != ok {
			t.Errorf("validLinkURL(%q) != %v", u, ok)
		}
	}
}
