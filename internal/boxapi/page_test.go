package boxapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pageDir writes the files a built page has, and returns the directory they are in and
// its parent, where a file the page must not reach sits.
func pageDir(t *testing.T) (dir, outside string) {
	t.Helper()
	parent := t.TempDir()
	dir = filepath.Join(parent, "bento")
	files := map[string]string{
		"index.html":                      "<!doctype html><html><head><title>s5n</title></head><body>shell</body></html>",
		"manifest.webmanifest":            `{"name":"s5n"}`,
		"favicon.ico":                     "icon bytes",
		"_app/immutable/chunks/abc123.js": "console.log(1)\n",
	}
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	// A directory with no index of its own: a path to it is the shell, not a listing.
	if err := os.MkdirAll(filepath.Join(dir, "icons"), 0o755); err != nil {
		t.Fatalf("mkdir icons: %v", err)
	}
	outside = filepath.Join(parent, "secret")
	if err := os.WriteFile(outside, []byte("not the page's"), 0o644); err != nil {
		t.Fatalf("write the file outside the page: %v", err)
	}
	return dir, outside
}
func openPage(t *testing.T) *Page {
	t.Helper()
	dir, _ := pageDir(t)
	p, err := OpenPage(dir)
	if err != nil {
		t.Fatalf("open the page: %v", err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}

// get is one request through the page, with the response's body and headers.
func get(t *testing.T, p *Page, method, target string, header http.Header) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	return rec
}

// The page's caching is the build's own: a hashed name is immutable for a year and a
// miss, everything else re-checks with the server, and the manifest keeps its type.
func TestPageCachesByTheBuildsRules(t *testing.T) {
	p := openPage(t)
	tests := []struct {
		name   string
		target string
		code   int
		cache  string
		ctype  string
		body   string
	}{
		{"the shell at the root", "/", http.StatusOK, shellCache, "text/html", "shell"},
		{"the shell by name", "/index.html", http.StatusOK, shellCache, "text/html", "shell"},
		{"the manifest keeps its own type", "/manifest.webmanifest", http.StatusOK, shellCache, manifestType, `"name":"s5n"`},
		{"a file the build wrote", "/favicon.ico", http.StatusOK, shellCache, "", "icon bytes"},
		{"a hashed asset", "/_app/immutable/chunks/abc123.js", http.StatusOK, immutableCache, "", "console.log"},
		{"a hashed asset that is not there", "/_app/immutable/chunks/gone.js", http.StatusNotFound, "", "", ""},
		{"a client route falls back to the shell", "/apps/no-such-page", http.StatusOK, shellCache, "text/html", "shell"},
		{"a directory is never listed", "/_app/immutable/chunks/", http.StatusNotFound, "", "", ""},
		{"an ordinary directory is the shell", "/icons", http.StatusOK, shellCache, "text/html", "shell"},
		{"a name with a parent step", "/index.html/../nope", http.StatusOK, shellCache, "text/html", "shell"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := get(t, p, http.MethodGet, tt.target, nil)
			if rec.Code != tt.code {
				t.Fatalf("%s answered %d, want %d", tt.target, rec.Code, tt.code)
			}
			if got := rec.Header().Get("Cache-Control"); got != tt.cache {
				t.Fatalf("%s: Cache-Control %q, want %q", tt.target, got, tt.cache)
			}
			if tt.ctype != "" && !strings.HasPrefix(rec.Header().Get("Content-Type"), tt.ctype) {
				t.Fatalf("%s: Content-Type %q, want %q", tt.target, rec.Header().Get("Content-Type"), tt.ctype)
			}
			if tt.body != "" && !strings.Contains(rec.Body.String(), tt.body) {
				t.Fatalf("%s: body %q, want it to hold %q", tt.target, rec.Body.String(), tt.body)
			}
		})
	}
}

// A path with no file is the shell, exactly as the shell is: nothing in a request can
// name a file outside the page's directory.
func TestPageNeverReachesOutsideItsDirectory(t *testing.T) {
	dir, outside := pageDir(t)
	p, err := OpenPage(dir)
	if err != nil {
		t.Fatalf("open the page: %v", err)
	}
	defer p.Close()
	secret, err := os.ReadFile(outside)
	if err != nil {
		t.Fatalf("read the file outside the page: %v", err)
	}
	for _, target := range []string{"/../secret", "/../../etc/passwd", "/%2e%2e/secret"} {
		rec := get(t, p, http.MethodGet, target, nil)
		if strings.Contains(rec.Body.String(), string(secret)) {
			t.Fatalf("%s read the file outside the page", target)
		}
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "shell") {
			t.Fatalf("%s answered %d with %q, want the shell", target, rec.Code, rec.Body.String())
		}
	}
}

// The page is read-only and a client that asks for its shell again after a deploy's
// re-check is answered with no body at all.
func TestPageAnswersOnlyGETAndRevalidates(t *testing.T) {
	p := openPage(t)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := get(t, p, method, "/", nil)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s answered %d, want 405", method, rec.Code)
		}
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
			t.Fatalf("%s: Allow %q", method, allow)
		}
	}

	head := get(t, p, http.MethodHead, "/", nil)
	if head.Code != http.StatusOK || head.Body.Len() != 0 {
		t.Fatalf("HEAD / answered %d with %d bytes, want 200 and none", head.Code, head.Body.Len())
	}
	if head.Header().Get("Content-Length") == "" {
		t.Fatal("HEAD / carries no Content-Length: a client cannot tell what it would get")
	}

	first := get(t, p, http.MethodGet, "/favicon.ico", nil)
	modified := first.Header().Get("Last-Modified")
	if modified == "" {
		t.Fatal("no Last-Modified: the shell's re-check has nothing to ask about")
	}
	again := get(t, p, http.MethodGet, "/favicon.ico", http.Header{"If-Modified-Since": {modified}})
	if again.Code != http.StatusNotModified {
		t.Fatalf("a request holding the Last-Modified answered %d, want 304", again.Code)
	}
	if again.Body.Len() != 0 {
		t.Fatalf("a 304 carried %d bytes of body", again.Body.Len())
	}
}

// The API's own prefix is never the page: a client that asks for an endpoint the
// contract does not have gets a miss, not HTML.
func TestServerRoutesTheAPIBeforeThePage(t *testing.T) {
	_, store, hub := testServer(t)
	handler := NewServer(store, hub, WithPage(openPage(t))).Handler()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/box/v1/nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("an unknown endpoint answered %d with %q, want 404", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/apps/no-such-page", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "shell") {
		t.Fatalf("a client route answered %d with %q, want the shell", rec.Code, rec.Body.String())
	}
}

// An image with no page is the API alone: the shell has no file to fall back to.
func TestPageWithoutItsShellIsAMiss(t *testing.T) {
	p, err := OpenPage(t.TempDir())
	if err != nil {
		t.Fatalf("open an empty page: %v", err)
	}
	defer p.Close()
	if rec := get(t, p, http.MethodGet, "/", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("an empty page answered %d, want 404", rec.Code)
	}
}
