package api

import (
	"bytes"
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/Saez24/dockpit/internal/httpjson"
)

// noncePlaceholder in index.html is replaced by the per-request CSP nonce,
// e.g. <app-root ngCspNonce="__CSP_NONCE__">.
const noncePlaceholder = "__CSP_NONCE__"

// web serves the built Angular app from fsys (an os.Root, so symlinks cannot
// escape the directory). Directories are never listed; unknown paths without a
// file extension get index.html (client-side routes), unknown files 404.
type web struct {
	fsys  fs.FS
	files http.Handler
	s     *Server
}

func newWeb(s *Server, fsys fs.FS) *web {
	return &web{fsys: fsys, files: http.FileServerFS(fsys), s: s}
}

func (h *web) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		httpjson.Error(w, http.StatusMethodNotAllowed, httpjson.CodeMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" || name == "index.html" {
		h.index(w, r)
		return
	}
	for seg := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(seg, ".") { // no dotfiles (.git, .env, …)
			httpjson.Error(w, http.StatusNotFound, httpjson.CodeNotFound)
			return
		}
	}
	if fi, err := fs.Stat(h.fsys, name); err == nil && fi.Mode().IsRegular() {
		h.files.ServeHTTP(w, r)
		return
	}
	if path.Ext(name) == "" {
		h.index(w, r) // SPA route (or a directory: never listed)
		return
	}
	httpjson.Error(w, http.StatusNotFound, httpjson.CodeNotFound)
}

// index serves index.html with the CSP nonce filled in; never cached because
// the nonce changes per response.
func (h *web) index(w http.ResponseWriter, r *http.Request) {
	b, err := fs.ReadFile(h.fsys, "index.html")
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			h.s.log.ErrorContext(r.Context(), "read index.html", "err", err)
		}
		httpjson.Error(w, http.StatusNotFound, httpjson.CodeNotFound)
		return
	}
	b = bytes.ReplaceAll(b, []byte(noncePlaceholder), []byte(nonceFrom(r.Context())))
	hd := w.Header()
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(b) // client gone: nothing to do
	}
}
