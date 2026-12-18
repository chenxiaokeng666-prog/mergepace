package web

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"
)

// staticFiles serves the embedded /static/ files with caching that follows
// their content: each file is hashed once at start, pages link
// /static/<file>?v=<hash> (the "static" template function), and a request
// with the current hash is cached for a year. Without it (or with an old
// one) the browser revalidates with the ETag, which costs a 304 and no body.
type staticFiles struct {
	fsys   fs.FS
	hashes map[string]string // file name → short content hash
	files  http.Handler
}

// staticVersionLen is how many hex characters of the hash go in ?v=.
const staticVersionLen = 12

func newStaticFiles(fsys fs.FS) *staticFiles {
	sf := &staticFiles{
		fsys:   fsys,
		hashes: map[string]string{},
		files:  http.StripPrefix("/static/", http.FileServer(http.FS(fsys))),
	}
	_ = fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil
		}
		sum := sha256.Sum256(b)
		sf.hashes[name] = hex.EncodeToString(sum[:])[:staticVersionLen]
		return nil
	})
	return sf
}

// URL is the link pages use for a static file: /static/<name>?v=<hash>. A
// file that isn't there links without a version.
func (sf *staticFiles) URL(name string) string {
	name = strings.TrimPrefix(name, "/")
	if v, ok := sf.hashes[name]; ok {
		return "/static/" + name + "?v=" + v
	}
	return "/static/" + name
}

// ServeHTTP serves a file under /static/ (the caller handles paths ending
// in "/", which never list files).
func (sf *staticFiles) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := path.Clean(strings.TrimPrefix(r.URL.Path, "/static/"))
	if v, ok := sf.hashes[name]; ok {
		if r.URL.Query().Get("v") == v {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		// The content hash is a strong validator; http.FileServer answers
		// If-None-Match with 304.
		w.Header().Set("ETag", `"`+v+`"`)
	}
	sf.files.ServeHTTP(w, r)
}

// embeddedStatic is the embedded static files, hashed once on first use.
var embeddedStatic = sync.OnceValue(func() *staticFiles {
	static, _ := fs.Sub(staticFS, "static")
	return newStaticFiles(static)
})
