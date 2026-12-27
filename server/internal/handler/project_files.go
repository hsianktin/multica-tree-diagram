package handler

import (
	"context"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/workspacefeatures"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type projectAttachment struct {
	AttachmentResponse
	IssueTitle string `json:"issue_title"`
}

type projectFile struct {
	Name      string    `json:"name"`
	Directory bool      `json:"directory"`
	Size      int64     `json:"size"`
	Editable  bool      `json:"editable,omitempty"`
	Modified  time.Time `json:"modified"`
}

// Only an operator-provided mount can publish a directory. Project descriptions
// and agent execution paths can point at private host files and are never used.
// Within that mount, workspace settings may choose a different folder for a
// project; the folder is validated here again so a malformed setting can never
// escape the published root.
func (h *Handler) projectRoot(ctx context.Context, scope propositionScope) (*os.Root, error) {
	base := os.Getenv("MULTICA_PROJECT_FILES_ROOT")
	if !filepath.IsAbs(base) {
		return nil, fs.ErrNotExist
	}
	folder := scope.workspaceID.String() + "/" + scope.projectID.String()
	if ws, err := h.Queries.GetWorkspace(ctx, scope.workspaceID); err == nil {
		if configured := workspacefeatures.Read(ws.Settings).ProjectFilesFolder(scope.projectID.String()); configured != "" {
			folder = configured
		}
	}
	baseRoot, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer baseRoot.Close()
	return baseRoot.OpenRoot(filepath.FromSlash(folder))
}

func visibleProjectName(name string) bool {
	return !strings.HasPrefix(name, ".") && !strings.Contains(name, "\\") && !strings.EqualFold(name, "node_modules")
}

func openPublishedFile(root *os.Root, name string) (*os.File, error) {
	if name == "" {
		return root.Open(".")
	}
	if !fs.ValidPath(name) || strings.Contains(name, "\\") {
		return nil, fs.ErrNotExist
	}
	prefix := ""
	for _, part := range strings.Split(name, "/") {
		if !visibleProjectName(part) {
			return nil, fs.ErrNotExist
		}
		prefix = filepath.Join(prefix, part)
		info, err := root.Lstat(prefix)
		if err != nil || !(info.IsDir() || info.Mode().IsRegular()) {
			return nil, fs.ErrNotExist
		}
	}
	return root.Open(prefix)
}

func (h *Handler) ListProjectFiles(w http.ResponseWriter, r *http.Request) {
	scope, _, ok := h.loadProjectScope(w, r)
	if !ok {
		return
	}
	name := r.URL.Query().Get("path")
	result := struct {
		Attachments []projectAttachment `json:"attachments"`
		Entries     []projectFile       `json:"entries"`
		Mounted     bool                `json:"mounted"`
	}{Attachments: []projectAttachment{}, Entries: []projectFile{}}
	if name == "" {
		rows, err := h.Queries.ListProjectAttachments(r.Context(), db.ListProjectAttachmentsParams{WorkspaceID: scope.workspaceID, ProjectID: scope.projectID})
		if err != nil {
			writeError(w, 500, "could not load attachments")
			return
		}
		mode := attachmentURLModeFromRequest(r)
		for _, row := range rows {
			result.Attachments = append(result.Attachments, projectAttachment{h.attachmentToResponse(row.Attachment, mode), row.IssueTitle})
		}
	}
	if !h.canBrowseProject(r, scope) {
		if name == "" {
			writeJSON(w, 200, result)
		} else {
			writeError(w, 404, "directory unavailable")
		}
		return
	}
	root, rootErr := h.projectRoot(r.Context(), scope)
	if rootErr == nil {
		defer root.Close()
	}
	if rootErr != nil {
		if name == "" && errors.Is(rootErr, fs.ErrNotExist) {
			writeJSON(w, 200, result)
			return
		}
		writeError(w, 404, "directory unavailable")
		return
	}
	dir, err := openPublishedFile(root, name)
	if name == "" && errors.Is(err, fs.ErrNotExist) {
		writeJSON(w, 200, result)
		return
	}
	if err != nil {
		writeError(w, 404, "directory unavailable")
		return
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		writeError(w, 404, "directory unavailable")
		return
	}
	result.Mounted = true
	for _, entry := range entries {
		if !visibleProjectName(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !(info.IsDir() || info.Mode().IsRegular()) {
			continue
		}
		result.Entries = append(result.Entries, projectFile{Name: entry.Name(), Directory: info.IsDir(), Size: info.Size(), Modified: info.ModTime(), Editable: editableProjectFile(info)})
	}
	sort.Slice(result.Entries, func(i, j int) bool {
		a, b := result.Entries[i], result.Entries[j]
		if a.Directory != b.Directory {
			return a.Directory
		}
		return a.Name < b.Name
	})
	writeJSON(w, 200, result)
}

func (h *Handler) DownloadProjectFile(w http.ResponseWriter, r *http.Request) {
	scope, _, ok := h.loadProjectScope(w, r)
	if !ok {
		return
	}
	if !h.canBrowseProject(r, scope) {
		writeError(w, 404, "file unavailable")
		return
	}
	h.serveProjectFile(w, r, scope, r.URL.Query().Get("path"))
}

func (h *Handler) serveProjectFile(w http.ResponseWriter, r *http.Request, scope propositionScope, name string) {
	root, err := h.projectRoot(r.Context(), scope)
	if err != nil {
		writeError(w, 404, "file unavailable")
		return
	}
	defer root.Close()
	f, err := openPublishedFile(root, name)
	if err != nil {
		writeError(w, 404, "file unavailable")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeError(w, 404, "file unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": info.Name()}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}
