package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"
)

func (h *Handler) canBrowseProject(r *http.Request, scope propositionScope) bool {
	if r.Header.Get("X-Actor-Source") != "task_token" {
		return true
	}
	task, ok := h.taskFromRequestHeader(r)
	if !ok {
		return false
	}
	project, err := h.taskContextProject(r.Context(), task, scope.workspaceID)
	return err == nil && project == scope.projectID
}

const projectEditLimit = 1 << 20

func editableProjectFile(info fs.FileInfo) bool {
	if os.Getenv("MULTICA_PROJECT_FILES_EDIT") != "true" || !info.Mode().IsRegular() || info.Mode().Perm()&0222 == 0 || info.Size() > projectEditLimit || strings.EqualFold(info.Name(), "TODO.md") {
		return false
	}
	switch strings.ToLower(filepath.Ext(info.Name())) {
	case ".md", ".markdown", ".txt", ".csv", ".tsv", ".tex", ".json", ".toml", ".yaml", ".yml", ".jl", ".py", ".go", ".ts", ".tsx", ".rs", ".js", ".css", ".html", ".log":
		return true
	}
	return false
}

// Serialize competing saves by this API process. Recheck the file after writing
// the temporary sibling so changes from a local editor can also be detected.
var projectSaveMu sync.Mutex
var errProjectFileChanged = errors.New("file changed on disk")

func (h *Handler) replaceProjectText(ctx context.Context, scope propositionScope, name, base, text string) error {
	projectSaveMu.Lock()
	defer projectSaveMu.Unlock()
	root, err := h.projectRoot(ctx, scope)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := openPublishedFile(root, name)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !editableProjectFile(info) {
		return fs.ErrPermission
	}
	data, err := io.ReadAll(io.LimitReader(f, projectEditLimit+1))
	if err != nil {
		return err
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return fs.ErrInvalid
	}
	if string(data) != base {
		return errProjectFileChanged
	}
	if text == base {
		return nil
	}
	dir, err := root.OpenRoot(filepath.Dir(name))
	if err != nil {
		return err
	}
	defer dir.Close()
	tmp := ".multica-" + uuid.NewString()
	out, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	if _, err = out.WriteString(text); err == nil {
		err = preserveProjectOwner(out, info)
	}
	if err == nil {
		err = out.Chmod(info.Mode().Perm())
	}
	if err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	current, err := dir.Lstat(info.Name())
	if err != nil || !os.SameFile(info, current) || !info.ModTime().Equal(current.ModTime()) || info.Size() != current.Size() || info.Mode() != current.Mode() {
		return errProjectFileChanged
	}
	return dir.Rename(tmp, info.Name())
}

func (h *Handler) SaveProjectFile(w http.ResponseWriter, r *http.Request) {
	scope, _, ok := h.loadProjectScope(w, r)
	if !ok {
		return
	}
	if !h.canBrowseProject(r, scope) || os.Getenv("MULTICA_PROJECT_FILES_EDIT") != "true" {
		writeError(w, 403, "project editing unavailable")
		return
	}
	var input struct {
		Base *string `json:"base"`
		Text *string `json:"text"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 13<<20))
	d.DisallowUnknownFields()
	if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF || input.Text == nil || input.Base == nil || len(*input.Base) > projectEditLimit || len(*input.Text) > projectEditLimit || strings.IndexByte(*input.Text, 0) >= 0 {
		writeError(w, 400, "expected original and replacement text up to 1 MiB")
		return
	}
	err := h.replaceProjectText(r.Context(), scope, r.URL.Query().Get("path"), *input.Base, *input.Text)
	switch {
	case err == nil:
		writeJSON(w, 200, map[string]bool{"saved": true})
	case errors.Is(err, errProjectFileChanged):
		writeError(w, 409, "file changed on disk, reload and reconcile")
	case errors.Is(err, fs.ErrNotExist):
		writeError(w, 404, "file unavailable")
	case errors.Is(err, fs.ErrPermission), errors.Is(err, fs.ErrInvalid):
		writeError(w, 403, "file is read-only")
	default:
		writeError(w, 500, "could not save file")
	}
}
