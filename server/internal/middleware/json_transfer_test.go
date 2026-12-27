package middleware

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func jsonBody(body string, headers ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		for i := 0; i < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, body)
	})
}

func transfer(handler http.Handler, method, path string, headers ...string) *http.Response {
	req := httptest.NewRequest(method, path, nil)
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	CompressJSON(JSONETag(handler)).ServeHTTP(rec, req)
	return rec.Result()
}

func TestJSONTransferCompressesAndRevalidates(t *testing.T) {
	body := `{"rows":"` + strings.Repeat("same ", 400) + `"}`
	first := transfer(jsonBody(body), "GET", "/api/x", "Accept-Encoding", "gzip")
	if first.Header.Get("Content-Encoding") != "gzip" || first.Header.Get("Content-Length") != "" {
		t.Fatalf("not compressed: %v", first.Header)
	}
	reader, err := gzip.NewReader(first.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(reader); err != nil || string(got) != body {
		t.Fatalf("decoded body differs (err %v)", err)
	}
	tag := first.Header.Get("ETag")
	if tag == "" || first.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("want an ETag and no browser copy: %v", first.Header)
	}

	same := transfer(jsonBody(body), "GET", "/api/x", "Accept-Encoding", "gzip", "If-None-Match", tag)
	if rest, _ := io.ReadAll(same.Body); same.StatusCode != http.StatusNotModified || len(rest) != 0 || same.Header.Get("Content-Encoding") != "" {
		t.Fatalf("same body: status %d, %d bytes, %v", same.StatusCode, len(rest), same.Header)
	}
	changed := transfer(jsonBody(`{"rows":"new"}`), "GET", "/api/x", "If-None-Match", tag)
	if got, _ := io.ReadAll(changed.Body); changed.StatusCode != http.StatusOK || string(got) != `{"rows":"new"}` {
		t.Fatalf("changed body: status %d, %q", changed.StatusCode, got)
	}
}

func TestJSONTransferLeavesOtherResponsesAlone(t *testing.T) {
	const body = `{"a":1}`
	accept := []string{"Accept-Encoding", "gzip"}
	for name, tc := range map[string]struct {
		response     *http.Response
		tag, encoded bool
	}{
		"credentials":  {transfer(jsonBody(body), "GET", "/auth/me", accept...), false, false},
		"range":        {transfer(jsonBody(body), "GET", "/api/x", append(accept, "Range", "bytes=0-1")...), true, false},
		"no-store":     {transfer(jsonBody(body, "Cache-Control", "private, no-store"), "GET", "/api/x", accept...), false, true},
		"write":        {transfer(jsonBody(body), "POST", "/api/x", accept...), false, true},
		"file":         {transfer(jsonBody(body, "Content-Type", "image/png"), "GET", "/api/x", accept...), false, false},
		"plain client": {transfer(jsonBody(body), "GET", "/api/x"), true, false},
	} {
		if got := tc.response.Header.Get("ETag") != ""; got != tc.tag {
			t.Errorf("%s: tagged = %v, want %v", name, got, tc.tag)
		}
		if got := tc.response.Header.Get("Content-Encoding") != ""; got != tc.encoded {
			t.Errorf("%s: compressed = %v, want %v", name, got, tc.encoded)
		}
	}
}

func TestJSONETagPassesThroughPartialAndEmptyBodies(t *testing.T) {
	partial := transfer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "4")
		_, _ = io.WriteString(w, "[1")
		_, _ = io.WriteString(w, "2]")
	}), "GET", "/api/x")
	if got, _ := io.ReadAll(partial.Body); string(got) != "[12]" || partial.Header.Get("ETag") != "" {
		t.Fatalf("partial writes: %q, ETag %q", got, partial.Header.Get("ETag"))
	}
	empty := transfer(jsonBody("", "X-Seen", "yes"), "GET", "/api/x")
	if empty.StatusCode != http.StatusOK || empty.Header.Get("X-Seen") != "yes" {
		t.Fatalf("empty body: %d %v", empty.StatusCode, empty.Header)
	}
}
