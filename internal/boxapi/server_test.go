package boxapi

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/swizzin/s5n/internal/attention"
)

// testServer is the three endpoints over one config and an empty hub.
func testServer(t *testing.T) (*Server, *Store, *Hub) {
	t.Helper()
	s, err := Open(writeConfig(t, goodConfig), &capture{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	hub := NewHub()
	return NewServer(s, hub), s, hub
}

// The app list is bytes that were serialised when the config was read: the ETag is the
// content's, and a viewer that has it is answered with no body at all.
func TestAppsAnswersFromMemoryWithAnETag(t *testing.T) {
	srv, store, _ := testServer(t)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, appsPath, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("apps answered %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type = %q", ct)
	}
	if got := rec.Body.Bytes(); !bytes.Equal(got, store.Snapshot().Body.Plain) {
		t.Fatalf("the handler built its own body instead of writing the stored bytes")
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("no ETag: every viewer would take the whole list every time")
	}

	again := httptest.NewRequest(http.MethodGet, appsPath, nil)
	again.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, again)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("a known ETag answered %d, want 304", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("a 304 carried %d bytes of body", rec.Body.Len())
	}
}

// A client that asks for gzip gets the copy made with the body, not a compression of it.
func TestAppsAnswersGzippedWhenAsked(t *testing.T) {
	srv, _, _ := testServer(t)
	req := httptest.NewRequest(http.MethodGet, appsPath, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("content encoding = %q, want gzip", got)
	}
	zr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("the answer is not gzip: %v", err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read the gzip answer: %v", err)
	}
	var doc struct {
		Apps []wireApp `json:"apps"`
	}
	if err := json.Unmarshal(plain, &doc); err != nil || len(doc.Apps) != 3 {
		t.Fatalf("the gzip answer is not the app list: %v", err)
	}
}

// A client that says it cannot take gzip (`q=0`) is answered the plain bytes.
func TestAppsAnswersPlainToAClientThatRefusesGzip(t *testing.T) {
	srv, store, _ := testServer(t)
	req := httptest.NewRequest(http.MethodGet, appsPath, nil)
	req.Header.Set("Accept-Encoding", "gzip;q=0, identity")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("content encoding = %q, want the plain bytes", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), store.Snapshot().Body.Plain) {
		t.Fatal("the answer is not the stored app list")
	}
}

// Every endpoint is read-only: nothing here takes a write, and a POST to a stream would
// hold a connection open for a caller that meant something else.
func TestEveryEndpointRefusesAMethodItDoesNotHave(t *testing.T) {
	srv, _, _ := testServer(t)
	for _, path := range []string{appsPath, mePath, statusPath} {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, httptest.NewRequest(method, path, nil))
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s %s answered %d, want 405", method, path, rec.Code)
			}
		}
	}
}

// me is the two headers the login forwards, and where the config says sign-out goes.
func TestMeIsWhoTheEdgeSignedIn(t *testing.T) {
	srv, _, _ := testServer(t)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, mePath, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no Remote-User answered %d, want 401: a viewer with no session must not see a name", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, mePath, nil)
	req.Header.Set(headerUser, "liara")
	req.Header.Set(headerName, "Liara T'Soni")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("me answered %d", rec.Code)
	}
	var doc meDoc
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("me is not JSON: %v", err)
	}
	if doc.User != "liara" || doc.Name != "Liara T'Soni" || doc.Logout != "/auth/logout" {
		t.Fatalf("me = %+v, want the person and the config's sign-out", doc)
	}

	// Remote-Name is optional: the edge may not send one.
	req = httptest.NewRequest(http.MethodGet, mePath, nil)
	req.Header.Set(headerUser, "liara")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("me is not JSON: %v", err)
	}
	if strings.Contains(rec.Body.String(), `"name"`) {
		t.Fatalf("me carries an empty name: %s", rec.Body.String())
	}
}

// readEvent reads one Server-Sent Event's name and data from a stream.
func readEvent(t *testing.T, r *bufio.Reader) (name string, data []byte) {
	t.Helper()
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read the stream: %v", err)
		}
		line = strings.TrimRight(line, "\n")
		switch {
		case line == "":
			if name != "" {
				return name, data
			}
		case strings.HasPrefix(line, "event: "):
			name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = append(data, strings.TrimPrefix(line, "data: ")...)
		}
	}
}

// The stream opens with the snapshot from memory and carries one change per transition.
func TestStatusStreamsTheSnapshotThenChanges(t *testing.T) {
	srv, _, hub := testServer(t)
	hub.Publish(AppStatus{ID: "sonarr", State: StateUp, Since: "2026-12-12T08:00:00Z"})
	hub.SetNotices([]attention.Notice{{
		ID: "unhealthy:radarr", Event: "unhealthy", Text: "radarr is not ready",
		Since: time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC),
	}})
	httpSrv := httptest.NewServer(srv.Handler())
	defer httpSrv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, httpSrv.URL+statusPath, nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type = %q", ct)
	}
	if got := resp.Header.Get("X-Accel-Buffering"); got != "no" {
		t.Fatalf("X-Accel-Buffering = %q, want no", got)
	}
	r := bufio.NewReader(resp.Body)
	line, err := r.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "retry: 5000" {
		t.Fatalf("the stream opens with %q (%v), want the retry hint", line, err)
	}
	if _, err := r.ReadString('\n'); err != nil {
		t.Fatalf("read the blank line after retry: %v", err)
	}
	name, data := readEvent(t, r)
	if name != "snapshot" {
		t.Fatalf("first event = %q, want snapshot", name)
	}
	var doc statusDoc
	if err := json.Unmarshal(data, &doc); err != nil || len(doc.Apps) != 1 || doc.Apps[0].ID != "sonarr" {
		t.Fatalf("snapshot = %s (%v), want sonarr's status", data, err)
	}
	if !strings.Contains(string(data), `"notices"`) || !strings.Contains(string(data), "radarr is not ready") {
		t.Fatalf("snapshot = %s, want the open condition in it", data)
	}

	hub.Publish(AppStatus{ID: "plex", State: StateDown, Since: "2026-12-12T10:42:00Z"})
	name, data = readEvent(t, r)
	if name != "change" {
		t.Fatalf("second event = %q, want change", name)
	}
	var st AppStatus
	if err := json.Unmarshal(data, &st); err != nil || st.ID != "plex" || st.State != StateDown {
		t.Fatalf("change = %s (%v), want plex down", data, err)
	}

	// A condition clearing is its own event, and it carries the whole list.
	hub.SetNotices(nil)
	name, data = readEvent(t, r)
	if name != "notices" {
		t.Fatalf("third event = %q, want notices", name)
	}
	if got := string(data); got != `{"notices":[]}` {
		t.Fatalf("clear = %s, want an empty list", got)
	}
}

// A comment every ping keeps the stream open through a proxy's idle timeout.
func TestStatusPingsAnIdleStream(t *testing.T) {
	srv, _, _ := testServer(t)
	srv.ping = 10 * time.Millisecond
	httpSrv := httptest.NewServer(srv.Handler())
	defer httpSrv.Close()
	resp, err := http.Get(httpSrv.URL + statusPath)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer resp.Body.Close()
	r := bufio.NewReader(resp.Body)
	readEvent(t, r)
	found := false
	for i := 0; i < 10 && !found; i++ {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		found = strings.TrimSpace(line) == ": ping"
	}
	if !found {
		t.Fatal("an idle stream carried no ping: a proxy would close it")
	}
}

// The apps answer is measured, not trusted: a request writes stored bytes and builds
// nothing.
func TestTheAppsHandlerIsWithinItsBudget(t *testing.T) {
	res := testing.Benchmark(BenchmarkApps)
	if ns := res.NsPerOp(); ns > 50_000 {
		t.Fatalf("apps takes %d ns/op, want under 50 µs: the dashboard is opened a lot", ns)
	}
	if allocs := res.AllocsPerOp(); allocs > 4 {
		t.Fatalf("apps allocates %d times per request, want at most 4", allocs)
	}
	t.Logf("apps: %d ns/op, %d allocs/op", res.NsPerOp(), res.AllocsPerOp())
}

// me is a tiny JSON of two headers and the config's sign-out, and is measured the same way.
func TestTheMeHandlerIsWithinItsBudget(t *testing.T) {
	res := testing.Benchmark(BenchmarkMe)
	if ns := res.NsPerOp(); ns > 50_000 {
		t.Fatalf("me takes %d ns/op, want under 50 µs", ns)
	}
	if allocs := res.AllocsPerOp(); allocs > 8 {
		t.Fatalf("me allocates %d times per request, want at most 8", allocs)
	}
	t.Logf("me: %d ns/op, %d allocs/op", res.NsPerOp(), res.AllocsPerOp())
}

// nopWriter is a ResponseWriter that keeps nothing: a benchmark of the handler must not
// measure the test's own recorder.
type nopWriter struct {
	h http.Header
}

func (w *nopWriter) Header() http.Header         { return w.h }
func (w *nopWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w *nopWriter) WriteHeader(int)             {}

func BenchmarkApps(b *testing.B) {
	store, err := Open(writeConfig(b, goodConfig), &capture{})
	if err != nil {
		b.Fatalf("open: %v", err)
	}
	srv := NewServer(store, NewHub())
	handler := srv.Handler()
	req := httptest.NewRequest(http.MethodGet, appsPath, nil)
	w := &nopWriter{h: http.Header{}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		handler.ServeHTTP(w, req)
	}
}

func BenchmarkMe(b *testing.B) {
	store, err := Open(writeConfig(b, goodConfig), &capture{})
	if err != nil {
		b.Fatalf("open: %v", err)
	}
	srv := NewServer(store, NewHub())
	handler := srv.Handler()
	req := httptest.NewRequest(http.MethodGet, mePath, nil)
	req.Header.Set(headerUser, "liara")
	req.Header.Set(headerName, "Liara T'Soni")
	w := &nopWriter{h: http.Header{}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		handler.ServeHTTP(w, req)
	}
}

// streamRecorder is a ResponseWriter and Flusher that keeps what a stream handler wrote,
// and reports when its first bytes arrived.
type streamRecorder struct {
	h     http.Header
	mu    sync.Mutex
	buf   bytes.Buffer
	first chan time.Time
}

func (r *streamRecorder) Header() http.Header { return r.h }

func (r *streamRecorder) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.first != nil && r.buf.Len() == 0 {
		r.first <- time.Now()
	}
	return r.buf.Write(b)
}

func (r *streamRecorder) WriteHeader(int) {}
func (r *streamRecorder) Flush()          {}

// A hundred viewers at once are a hundred reads of memory: each has its snapshot as soon
// as its handler runs, and a cold hundred-connection handshake is the kernel's cost, not
// the API's.
func TestAHundredViewersEachGetTheirSnapshotFromMemory(t *testing.T) {
	srv, store, hub := testServer(t)
	srv.ping = time.Hour
	hub.Publish(AppStatus{ID: "sonarr", State: StateUp, Since: "2026-12-12T08:00:00Z"})
	// No file behind the store: anything a request read from the disk would fail here.
	if err := os.Remove(store.path); err != nil {
		t.Fatalf("remove the config: %v", err)
	}

	const viewers = 100
	waited := make(chan time.Duration, viewers)
	var wg sync.WaitGroup
	for i := 0; i < viewers; i++ {
		ctx, stop := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodGet, statusPath, nil).WithContext(ctx)
		rec := &streamRecorder{h: http.Header{}, first: make(chan time.Time, 1)}
		wg.Add(1)
		go func() {
			defer wg.Done()
			srv.Handler().ServeHTTP(rec, req)
		}()
		go func() {
			defer stop()
			select {
			case at := <-rec.first:
				waited <- time.Since(at)
			case <-time.After(5 * time.Second):
				waited <- time.Hour
			}
		}()
	}
	worst := time.Duration(0)
	for i := 0; i < viewers; i++ {
		if d := <-waited; d > worst {
			worst = d
		}
	}
	wg.Wait()
	// The proof that the snapshot comes from memory is the deleted config file above; the
	// speed is the benchmarks'. This bound only has to miss a disk or network read, and stays
	// loose because the gates run every package's tests at once on a busy host.
	if worst > 250*time.Millisecond {
		t.Fatalf("the slowest of %d viewers waited %v for its snapshot, want under 250ms", viewers, worst)
	}
	t.Logf("%d viewers: slowest snapshot %v", viewers, worst)
}

// A hundred streams over real sockets all open with a snapshot, which is what a browser
// on a shared tab and a page full of viewers look like.
func TestAHundredStreamsOverHTTPEachOpenWithASnapshot(t *testing.T) {
	srv, _, hub := testServer(t)
	srv.ping = time.Hour
	hub.Publish(AppStatus{ID: "sonarr", State: StateUp, Since: "2026-12-12T08:00:00Z"})
	httpSrv := httptest.NewServer(srv.Handler())
	defer httpSrv.Close()

	const viewers = 100
	failures := make(chan error, viewers)
	stops := make([]context.CancelFunc, viewers)
	var wg sync.WaitGroup
	for i := 0; i < viewers; i++ {
		ctx, stop := context.WithCancel(context.Background())
		stops[i] = stop
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, httpSrv.URL+statusPath, nil)
			if err != nil {
				failures <- err
				return
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				failures <- err
				return
			}
			defer resp.Body.Close()
			r := bufio.NewReader(resp.Body)
			sawSnapshot := false
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					failures <- fmt.Errorf("read: %w", err)
					return
				}
				if line == "event: snapshot\n" {
					sawSnapshot = true
				}
				if sawSnapshot && strings.HasPrefix(line, "data: ") && strings.Contains(line, `"sonarr"`) {
					failures <- nil
					return
				}
			}
		}()
	}
	for i := 0; i < viewers; i++ {
		if err := <-failures; err != nil {
			t.Fatalf("a viewer got no snapshot: %v", err)
		}
	}
	for _, stop := range stops {
		stop()
	}
	wg.Wait()
}
