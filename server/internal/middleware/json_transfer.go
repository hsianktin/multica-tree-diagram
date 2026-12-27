package middleware

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"

	chimw "github.com/go-chi/chi/v5/middleware"
)

// CompressJSON gzips JSON responses for clients that accept it. The browser
// reaches the API without another compressing hop: the web gateway passes /api
// straight through, so whatever is not compressed here crosses the network in
// full.
//
// /auth/ is excluded because those bodies carry credentials, and a compressed
// length must not depend on a secret. Range requests are excluded because a
// 206 describes bytes of the stored file, which gzip would replace.
func CompressJSON(next http.Handler) http.Handler {
	compressed := chimw.Compress(5, "application/json")(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "" || r.Header.Get("Range") != "" || strings.HasPrefix(r.URL.Path, "/auth/") {
			next.ServeHTTP(w, r)
			return
		}
		compressed.ServeHTTP(w, r)
	})
}

// JSONETag tags successful JSON reads with a hash of their body and answers
// 304 when the client already holds that body. The handler still runs, so
// access checks and freshness are unchanged; what is saved is the transfer and
// the client's parsing and rendering of data it already has.
//
// Only a response written in one piece with a Content-Length, as writeJSON
// does, is tagged. Everything else passes through untouched, as does any
// response that set its own ETag or is marked no-store.
func JSONETag(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/api/") || r.Header.Get("Upgrade") != "" {
			next.ServeHTTP(w, r)
			return
		}
		tw := &etagWriter{ResponseWriter: w, match: r.Header.Get("If-None-Match")}
		next.ServeHTTP(tw, r)
		tw.finish()
	})
}

type etagWriter struct {
	http.ResponseWriter
	match string
	// held is true between WriteHeader and the first Write of a taggable
	// response: the status line cannot be sent before the body is known.
	held        bool
	wroteHeader bool
}

func (w *etagWriter) taggable(status int) bool {
	h := w.Header()
	contentType, _, _ := strings.Cut(h.Get("Content-Type"), ";")
	return status == http.StatusOK && contentType == "application/json" &&
		h.Get("Content-Length") != "" && h.Get("ETag") == "" && h.Get("Content-Encoding") == "" &&
		!strings.Contains(h.Get("Cache-Control"), "no-store")
}

func (w *etagWriter) WriteHeader(status int) {
	if w.wroteHeader {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	w.wroteHeader = true
	if w.taggable(status) {
		w.held = true
		return
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *etagWriter) Write(body []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if !w.held {
		return w.ResponseWriter.Write(body)
	}
	w.held = false
	if w.Header().Get("Content-Length") != strconv.Itoa(len(body)) {
		// More writes follow, so this is not the whole body.
		w.ResponseWriter.WriteHeader(http.StatusOK)
		return w.ResponseWriter.Write(body)
	}
	sum := sha256.Sum256(body)
	tag := `W/"` + hex.EncodeToString(sum[:16]) + `"`
	w.Header().Set("ETag", tag)
	if w.Header().Get("Cache-Control") == "" {
		// An ETag alone would let the browser keep workspace data on disk.
		// Clients that revalidate hold the body in memory.
		w.Header().Set("Cache-Control", "no-store")
	}
	if w.match == tag {
		w.Header().Del("Content-Length")
		w.Header().Del("Content-Type")
		w.ResponseWriter.WriteHeader(http.StatusNotModified)
		return len(body), nil
	}
	w.ResponseWriter.WriteHeader(http.StatusOK)
	return w.ResponseWriter.Write(body)
}

// finish releases a held status when the handler wrote no body.
func (w *etagWriter) finish() {
	if w.held {
		w.held = false
		w.ResponseWriter.WriteHeader(http.StatusOK)
	}
}

func (w *etagWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Flush sends what is held: a handler that streams wants its headers out now.
func (w *etagWriter) Flush() {
	w.finish()
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}
