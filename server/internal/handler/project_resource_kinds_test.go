package handler

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateLinkNoteHostRefs(t *testing.T) {
	cases := []struct {
		name, typ, ref string
		want           string // normalized JSON, or "" when an error is expected
	}{
		{"link", "link", `{"url":" https://grafana.test/d/x ","kind":" Dashboard ","note":" p99 "}`, `{"url":"https://grafana.test/d/x","kind":"dashboard","note":"p99"}`},
		{"link without scheme", "link", `{"url":"grafana.test/d/x"}`, ""},
		{"link ftp", "link", `{"url":"ftp://files.test/x"}`, ""},
		{"link empty", "link", `{"url":""}`, ""},
		{"note", "note", `{"text":"  Never push to GitHub.\n"}`, `{"text":"Never push to GitHub."}`},
		{"note empty", "note", `{"text":"   "}`, ""},
		{"note too long", "note", `{"text":"` + strings.Repeat("x", maxNoteResourceBytes+1) + `"}`, ""},
		{"host", "host", `{"host":"demo1","user":"xt","workdir":"/mnt/storage/x","note":"62 GB"}`, `{"host":"demo1","user":"xt","workdir":"/mnt/storage/x","note":"62 GB"}`},
		{"host home workdir", "host", `{"host":"192.0.2.44","workdir":"~/src"}`, `{"host":"192.0.2.44","workdir":"~/src"}`},
		{"host with user inline", "host", `{"host":"xt@demo1"}`, ""},
		{"host relative workdir", "host", `{"host":"demo1","workdir":"src"}`, ""},
		{"host missing", "host", `{"user":"xt"}`, ""},
		{"unknown", "gdoc", `{"url":"https://docs.test"}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validateAndNormalizeResourceRef(tc.typ, json.RawMessage(tc.ref))
			if tc.want == "" {
				if err == nil {
					t.Fatalf("want error, got %s", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestProjectHomeLinksForClaim(t *testing.T) {
	settings := []byte(`{"project_home":{
	  "root":{"sections":[
	    {"type":"hero"},
	    {"id":"docs","type":"links","title":"Docs","items":[{"label":"Guide","url":"https://docs.test/guide"}]},
	    {"id":"status","type":"links","title":"Status","items":[{"label":"Status","url":"https://status.test"}]}
	  ]},
	  "projects":{
	    "p1":{"hide":["status"],"add":[
	      {"id":"downloads","type":"links","title":"Download","items":[
	        {"label":"AppImage","url":"https://dl.test/a.AppImage","note":"x86_64"},
	        {"label":"broken","url":"  "}
	      ]},
	      {"id":"empty","type":"links","items":[]}
	    ]}
	  }}}`)
	got := projectHomeLinksForClaim(settings, "p1")
	want := []ProjectHomeLinkSection{
		{ID: "docs", Title: "Docs", Items: []ProjectHomeLink{{Label: "Guide", URL: "https://docs.test/guide"}}},
		{ID: "downloads", Title: "Download", Items: []ProjectHomeLink{{Label: "AppImage", URL: "https://dl.test/a.AppImage", Note: "x86_64"}}},
	}
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("got %s\nwant %s", gotJSON, wantJSON)
	}

	// Another project sees the shared sections only, hidden ones included.
	if other := projectHomeLinksForClaim(settings, "p2"); len(other) != 2 || other[1].ID != "status" {
		t.Fatalf("p2: %+v", other)
	}
	for _, bad := range [][]byte{nil, []byte(`not json`), []byte(`{"project_home":"x"}`), []byte(`{}`)} {
		if got := projectHomeLinksForClaim(bad, "p1"); got != nil {
			t.Fatalf("settings %q: want nil, got %+v", bad, got)
		}
	}
}
