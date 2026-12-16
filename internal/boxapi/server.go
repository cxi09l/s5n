package boxapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// The contract's three endpoints, under one prefix.
	appsPath   = "/api/box/v1/apps"
	mePath     = "/api/box/v1/me"
	statusPath = "/api/box/v1/status"

	// headerUser and headerName are what the edge's login forwards: Authelia's ext-auth
	// headersToBackend (install/platform/authelia/manifests.yaml.tmpl).
	headerUser = "Remote-User"
	headerName = "Remote-Name"

	// pingEvery is the comment that keeps a proxy from closing an idle stream, well inside
	// a proxy's own idle timeout; retryMillis is how long a browser waits to reconnect.
	pingEvery   = 25 * time.Second
	retryMillis = 5000
)

// Server answers the three endpoints from memory: the store's bytes and the hub's status,
// and every path outside them from the page when it has one.
type Server struct {
	store *Store
	hub   *Hub
	page  *Page
	ping  time.Duration
}

// Option is one choice a Server makes beyond the store and the hub.
type Option func(*Server)

// WithPage serves the dashboard's page from p: every path outside /api/box/ is one of
// its files, or the shell the client router falls back to.
func WithPage(p *Page) Option {
	return func(s *Server) { s.page = p }
}

// NewServer is the API over one store and hub.
func NewServer(store *Store, hub *Hub, opts ...Option) *Server {
	s := &Server{store: store, hub: hub, ping: pingEvery}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Handler routes /api/box/v1/ to the three endpoints and, when the server has one, every
// other path to the page.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(appsPath, s.apps)
	mux.HandleFunc(mePath, s.me)
	mux.HandleFunc(statusPath, s.status)
	// An unknown path under the API is a miss and never the page: the edge sends every
	// /api/box/ request here, and a JSON client that reads HTML has no answer.
	mux.HandleFunc("/api/box/", http.NotFound)
	if s.page != nil {
		mux.Handle("/", s.page)
	}
	return mux
}

// apps writes the bytes serialised when the config was read: no serialisation, no disk and
// no lookup happens here. A viewer that already has this ETag is answered with none.
func (s *Server) apps(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "the app list is read-only", http.StatusMethodNotAllowed)
		return
	}
	snap := s.store.Snapshot()
	if snap == nil {
		http.Error(w, "no configuration", http.StatusServiceUnavailable)
		return
	}
	body := &snap.Body
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Vary", "Accept-Encoding")
	h.Set("ETag", body.ETag)
	h.Set("Cache-Control", "no-cache")
	if etagMatches(r.Header.Get("If-None-Match"), body.ETag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if acceptsGzip(r.Header.Get("Accept-Encoding")) {
		h.Set("Content-Encoding", "gzip")
		_, _ = w.Write(body.Gzip)
		return
	}
	_, _ = w.Write(body.Plain)
}

// meDoc is the contract's Me: who the edge signed in, and where sign-out goes.
type meDoc struct {
	User   string `json:"user"`
	Name   string `json:"name,omitempty"`
	Logout string `json:"logout"`
}

// me copies the two headers the login forwards into the contract's answer. A request with
// no Remote-User is one the login did not answer for.
func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "who signed in is read-only", http.StatusMethodNotAllowed)
		return
	}
	user := r.Header.Get(headerUser)
	if user == "" {
		http.Error(w, "no "+headerUser+": the box's login forwards it", http.StatusUnauthorized)
		return
	}
	snap := s.store.Snapshot()
	if snap == nil {
		http.Error(w, "no configuration", http.StatusServiceUnavailable)
		return
	}
	data, err := json.Marshal(meDoc{User: user, Name: r.Header.Get(headerName), Logout: snap.Config.Logout})
	if err != nil {
		http.Error(w, "the answer could not be written", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// status is the status stream: the snapshot from memory at once, one change per
// transition, and a comment every ping so nothing between here and the browser closes it
// as idle.
func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "the status stream is read-only", http.StatusMethodNotAllowed)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "this server cannot stream", http.StatusInternalServerError)
		return
	}
	snap := s.store.Snapshot()
	if snap == nil {
		http.Error(w, "no configuration", http.StatusServiceUnavailable)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	// Subscribed before the snapshot is read: a transition between the two must not be
	// lost, and one that is also in the snapshot is a value the viewer writes twice.
	changes, cancel := s.hub.Subscribe()
	defer cancel()
	// The retry hint and the snapshot go out together: a viewer's first paint is one
	// write and one flush, whatever the network in between does with them.
	buf := make([]byte, 0, len(event("snapshot", nil))+32)
	buf = append(buf, fmt.Sprintf("retry: %d\n\n", retryMillis)...)
	buf = append(buf, event("snapshot", s.hub.SnapshotJSON(snap.IDs()))...)
	if _, err := w.Write(buf); err != nil {
		return
	}
	flusher.Flush()
	ping := time.NewTicker(s.ping)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case f, open := <-changes:
			if !open {
				return
			}
			if _, err := w.Write(event(f.Name, f.Data)); err != nil {
				return
			}
			flusher.Flush()
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// event is one Server-Sent Event: its name, one JSON line and the blank line that ends it.
func event(name string, data []byte) []byte {
	out := make([]byte, 0, len(name)+len(data)+16)
	out = append(out, "event: "...)
	out = append(out, name...)
	out = append(out, "\ndata: "...)
	out = append(out, data...)
	out = append(out, "\n\n"...)
	return out
}

// listNext is one element of a comma-separated header and the rest of it: the parse both
// header readers below do without allocating.
func listNext(header string) (part, rest string) {
	if i := strings.IndexByte(header, ','); i >= 0 {
		return header[:i], header[i+1:]
	}
	return header, ""
}

// etagMatches reads If-None-Match: `*`, one tag, or a list of them, weak ones included.
func etagMatches(header, etag string) bool {
	for header != "" {
		var part string
		part, header = listNext(header)
		part = strings.TrimSpace(part)
		if part == "*" || strings.TrimPrefix(part, "W/") == etag {
			return true
		}
	}
	return false
}

// acceptsGzip reports whether a request asks for a gzip answer; `q=0` is a client saying
// it cannot take one.
func acceptsGzip(header string) bool {
	for header != "" {
		var part string
		part, header = listNext(header)
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.TrimSpace(name) != "gzip" {
			continue
		}
		if q, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			if f, err := strconv.ParseFloat(strings.TrimSpace(q), 64); err == nil && f == 0 {
				continue
			}
		}
		return true
	}
	return false
}
