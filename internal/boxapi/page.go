package boxapi

import (
	"io/fs"
	"net/http"
	"os"
	"strings"
)

const (
	// shellName is the page's entry point, the file the client router's fallback is.
	shellName = "index.html"
	// manifestName is the web app manifest, whose type the browser requires.
	manifestName = "manifest.webmanifest"
	// immutablePrefix is where the build writes files whose name is their hash, so
	// one is never changed in place.
	immutablePrefix = "_app/immutable/"

	// shellCache and immutableCache are the two caching rules the page needs: the
	// shell is re-checked on every load so a deploy is picked up, and a hashed name
	// is cached for a year because it can never mean different bytes.
	shellCache     = "no-cache"
	immutableCache = "public, immutable, max-age=31536000"

	manifestType = "application/manifest+json"
)

// Page is the built dashboard page: the files one release bakes into the image,
// served with the caching a hashed build needs.
//
// It is a page handler and not a file server: no path lists a directory, no name
// reaches outside the directory it was opened on, and a path the build has no file
// for is the shell the client router takes over from.
type Page struct {
	root *os.Root
}

// OpenPage opens the directory the page's files were baked into.
func OpenPage(dir string) (*Page, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Page{root: root}, nil
}

// Close releases the directory handle.
func (p *Page) Close() error {
	return p.root.Close()
}

// ServeHTTP answers one path from the page. Only GET and HEAD exist: the page is
// static files, and a write is a client's mistake.
func (p *Page) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "the page is read-only", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if strings.HasPrefix(name, immutablePrefix) {
		// A hashed name is the whole cache key, so a missing one is a 404 and never
		// the shell: a browser that asked for a file gets a file.
		f, info, ok := p.file(name)
		if !ok {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		w.Header().Set("Cache-Control", immutableCache)
		http.ServeContent(w, r, name, info.ModTime(), f)
		return
	}
	f, info, ok := p.file(name)
	if !ok {
		// The shell and the manifest are files this release ships: a path that names
		// one and finds nothing is a broken image, not a route.
		if name == shellName || name == manifestName {
			http.NotFound(w, r)
			return
		}
		f, info, ok = p.file(shellName)
		if !ok {
			http.NotFound(w, r)
			return
		}
		name = shellName
	}
	defer f.Close()
	w.Header().Set("Cache-Control", shellCache)
	if name == manifestName {
		w.Header().Set("Content-Type", manifestType)
	}
	http.ServeContent(w, r, name, info.ModTime(), f)
}

// file opens one name under the page and reports it only when it is a regular file:
// a directory is never listed, and the root refuses a name that leaves it.
func (p *Page) file(name string) (*os.File, fs.FileInfo, bool) {
	if !fs.ValidPath(name) || name == "." {
		return nil, nil, false
	}
	f, err := p.root.Open(name)
	if err != nil {
		return nil, nil, false
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, nil, false
	}
	return f, info, true
}
