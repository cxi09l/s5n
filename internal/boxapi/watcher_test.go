package boxapi

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAPI is a TLS server answering as the API server's discovery endpoint does, and the
// record of what was asked of it.
type fakeAPI struct {
	*httptest.Server
	caFile    string
	tokenFile string

	mu       sync.Mutex
	requests []*url.URL
	tokens   []string
	handle   http.HandlerFunc
}

// newFakeAPI is a fake API server that trusts nothing but the CA written beside it, and a
// ServiceAccount token file whose bytes a test can rotate.
func newFakeAPI(t *testing.T, handle http.HandlerFunc) *fakeAPI {
	t.Helper()
	f := &fakeAPI{handle: handle}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.URL)
		f.tokens = append(f.tokens, r.Header.Get("Authorization"))
		h := f.handle
		f.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(f.Close)
	f.caFile = filepath.Join(t.TempDir(), "ca.crt")
	block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.Certificate().Raw})
	if err := os.WriteFile(f.caFile, block, 0o600); err != nil {
		t.Fatalf("write the CA: %v", err)
	}
	f.tokenFile = filepath.Join(t.TempDir(), "token")
	f.setToken(t, "first")
	return f
}

// setToken is a rotation of the projected token: the file's bytes change, its name does
// not.
func (f *fakeAPI) setToken(t *testing.T, token string) {
	t.Helper()
	if err := os.WriteFile(f.tokenFile, []byte(token), 0o600); err != nil {
		t.Fatalf("write the token: %v", err)
	}
}

func (f *fakeAPI) config() APIConfig {
	return APIConfig{Base: f.URL, CAFile: f.caFile, TokenFile: f.tokenFile, Namespace: "seedbox"}
}

// seen is every request the fake answered and the token each carried.
func (f *fakeAPI) seen() ([]*url.URL, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*url.URL(nil), f.requests...), append([]string(nil), f.tokens...)
}

// listAnswers and watchAnswers count the two kinds of request, which is what proves a
// viewer caused none.
func (f *fakeAPI) counts() (lists, watches int) {
	requests, _ := f.seen()
	for _, u := range requests {
		if u.Query().Get("watch") == "1" {
			watches++
		} else {
			lists++
		}
	}
	return lists, watches
}

// serviceConfig is a config that lists ids, each watched through the Service of its name.
func serviceConfig(t testing.TB, ids ...string) *Config {
	t.Helper()
	cfg := &Config{Host: "box.example.com", S5N: "0.9.0", Logout: "/auth/logout"}
	for _, id := range ids {
		cfg.Apps = append(cfg.Apps, App{
			ID: id, App: id, Title: id, Group: "tools", Href: "/" + id, Service: id,
		})
	}
	return cfg
}

// storeFor is a store over one config, for a test that builds its own watcher.
func storeFor(t *testing.T, cfg *Config) *Store {
	t.Helper()
	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s, err := Open(writeConfig(t, string(body)), &capture{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return s
}

// watcherFor is a watcher over a config and a fake API server, driven by the test.
func watcherFor(t *testing.T, f *fakeAPI, grace time.Duration, cfg *Config) (*Hub, *Watcher) {
	t.Helper()
	hub := NewHub()
	w, err := NewWatcher(storeFor(t, cfg), hub, f.config(), grace, &capture{})
	if err != nil {
		t.Fatalf("watcher: %v", err)
	}
	return hub, w
}

// sliceItem is one EndpointSlice as the API server writes it: a name, the label tying it to
// its Service, and one endpoint per readiness the test names.
func sliceItem(service, name string, ready ...bool) map[string]any {
	endpoints := make([]any, 0, len(ready))
	for _, r := range ready {
		endpoints = append(endpoints, map[string]any{
			"addresses":  []string{"10.244.0.7"},
			"conditions": map[string]any{"ready": r},
		})
	}
	return map[string]any{
		"metadata": map[string]any{
			"name":   name,
			"labels": map[string]any{"kubernetes.io/service-name": service},
		},
		"endpoints": endpoints,
	}
}

// sliceWithoutCondition is a slice whose endpoint the controller has not marked ready or
// not: an absent condition is not a ready endpoint.
func sliceWithoutCondition(service, name string) map[string]any {
	return map[string]any{
		"metadata": map[string]any{
			"name":   name,
			"labels": map[string]any{"kubernetes.io/service-name": service},
		},
		"endpoints": []any{map[string]any{"addresses": []string{"10.244.0.8"}}},
	}
}

// writeList answers with the whole truth, as a list does.
func writeList(t *testing.T, w http.ResponseWriter, rv string, items ...map[string]any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{
		"kind":     "EndpointSliceList",
		"metadata": map[string]any{"resourceVersion": rv},
		"items":    items,
	}); err != nil {
		t.Errorf("write the list: %v", err)
	}
}

// writeEvent answers with one event and flushes it, as a watch does.
func writeEvent(t *testing.T, w http.ResponseWriter, kind string, object any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(map[string]any{"type": kind, "object": object}); err != nil {
		t.Errorf("write the %s event: %v", kind, err)
	}
	w.(http.Flusher).Flush()
}

// A list is read as the whole truth, then the watch's events move each app between up and
// down; the selector names exactly the config's Services, sorted.
func TestTheWatchFollowsTheConfigsServices(t *testing.T) {
	steps := make(chan [2]any, 8)
	f := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("watch") != "1" {
			writeList(t, w, "42", sliceItem("sonarr", "sonarr-a", true))
			return
		}
		for s := range steps {
			writeEvent(t, w, s[0].(string), s[1])
		}
	})
	defer close(steps)
	hub, w := watcherFor(t, f, 20*time.Millisecond, serviceConfig(t, "sonarr", "radarr"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)

	up := waitState(t, hub, "sonarr", StateUp)
	if _, err := time.Parse(time.RFC3339, up.Since); err != nil {
		t.Fatalf("since = %q is not RFC 3339: %v", up.Since, err)
	}
	// The list had no slice for radarr, and this run has never seen it: it is left out
	// rather than read as down.
	if st, ok := status(hub, "radarr"); ok {
		t.Fatalf("an app with no slice reads %+v, want it left out", st)
	}

	steps <- [2]any{"ADDED", sliceItem("radarr", "radarr-a", false)}
	waitState(t, hub, "radarr", StateDown)

	steps <- [2]any{"BOOKMARK", map[string]any{"metadata": map[string]any{"resourceVersion": "43"}}}
	steps <- [2]any{"MODIFIED", sliceItem("radarr", "radarr-a", true)}
	waitState(t, hub, "radarr", StateUp)

	steps <- [2]any{"DELETED", sliceItem("radarr", "radarr-a")}
	waitState(t, hub, "radarr", StateDown)
	steps <- [2]any{"MODIFIED", map[string]any{"metadata": map[string]any{}}}

	requests, tokens := f.seen()
	if len(tokens) < 2 || tokens[0] != "Bearer first" || tokens[1] != "Bearer first" {
		t.Fatalf("tokens = %v, want this pod's token on the list and the watch", tokens)
	}
	list := requests[0]
	if list.Path != "/apis/discovery.k8s.io/v1/namespaces/seedbox/endpointslices" {
		t.Fatalf("the list reads %s", list.Path)
	}
	q := list.Query()
	if got := q.Get("labelSelector"); got != "kubernetes.io/service-name in (radarr,sonarr)" {
		t.Fatalf("the list's selector = %q, want exactly the config's Services", got)
	}
	if q.Get("watch") != "" {
		t.Fatalf("the first request is a watch: %s", list.RawQuery)
	}
	watch := requests[1].Query()
	for key, want := range map[string]string{
		"watch": "1", "allowWatchBookmarks": "true", "timeoutSeconds": "300", "resourceVersion": "42",
	} {
		if got := watch.Get(key); got != want {
			t.Fatalf("the watch's %s = %q, want %q", key, got, want)
		}
	}
}

// A Service can publish more than one slice: one ready endpoint in any of them is up, and
// an endpoint with no readiness condition is not one of them.
func TestAnyReadyEndpointOfAnySliceIsUp(t *testing.T) {
	steps := make(chan [2]any, 8)
	f := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("watch") != "1" {
			writeList(t, w, "3",
				sliceItem("sonarr", "sonarr-a", true),
				sliceItem("sonarr", "sonarr-b", false))
			return
		}
		for s := range steps {
			writeEvent(t, w, s[0].(string), s[1])
		}
	})
	defer close(steps)
	hub, w := watcherFor(t, f, 20*time.Millisecond, serviceConfig(t, "sonarr"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)

	// sonarr-b is not ready, and sonarr-a is: the Service has one ready endpoint.
	waitState(t, hub, "sonarr", StateUp)
	steps <- [2]any{"MODIFIED", sliceItem("sonarr", "sonarr-a", false)}
	waitState(t, hub, "sonarr", StateDown)
	steps <- [2]any{"MODIFIED", sliceItem("sonarr", "sonarr-b", true)}
	waitState(t, hub, "sonarr", StateUp)
	steps <- [2]any{"MODIFIED", sliceWithoutCondition("sonarr", "sonarr-b")}
	waitState(t, hub, "sonarr", StateDown)
}

// An API server address this pod cannot use, or no namespace to read, is refused at start
// rather than one failed request at a time.
func TestTheWatcherRefusesAnAPIServerItCannotUse(t *testing.T) {
	f := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {})
	store := storeFor(t, serviceConfig(t, "sonarr"))
	for _, base := range []string{"", "https://", "http://api.example.com"} {
		cfg := f.config()
		cfg.Base = base
		if _, err := NewWatcher(store, NewHub(), cfg, time.Second, nil); err == nil {
			t.Fatalf("the address %q was accepted", base)
		}
	}
	cfg := f.config()
	cfg.Namespace = ""
	if _, err := NewWatcher(store, NewHub(), cfg, time.Second, nil); err == nil {
		t.Fatal("a config with no namespace was accepted: every request would name none")
	}
}

// The grace is a spell, not a delay: an app that has been not ready for nine seconds of a
// ten-second grace is still up, and eleven seconds are down from the moment it stopped.
func TestAnAppIsDownOnlyAfterTheGrace(t *testing.T) {
	f := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {})
	hub, w := watcherFor(t, f, 10*time.Second, serviceConfig(t, "sonarr", "plex"))
	t0 := time.Now()

	w.observeAt("sonarr", true, t0)
	w.observeAt("sonarr", false, t0.Add(time.Second))
	w.settle("sonarr", t0.Add(10*time.Second))
	if st, _ := status(hub, "sonarr"); st.State != StateUp {
		t.Fatalf("9 s of not ready made it %q: a restart must not flash red", st.State)
	}
	w.settle("sonarr", t0.Add(12*time.Second))
	st, ok := status(hub, "sonarr")
	if !ok || st.State != StateDown {
		t.Fatalf("11 s of not ready left it %+v (present %v), want down", st, ok)
	}
	if want := t0.Add(time.Second).UTC().Format(time.RFC3339); st.Since != want {
		t.Fatalf("down since %q, want %q: the moment it stopped answering", st.Since, want)
	}

	// Ready is up at once, whatever the grace.
	w.observeAt("sonarr", true, t0.Add(13*time.Second))
	if st, _ := status(hub, "sonarr"); st.State != StateUp {
		t.Fatalf("ready left it %q, want up at once", st.State)
	}

	// An app whose first state is down is not left waiting: its since is when the API
	// first saw it.
	w.observeAt("plex", false, t0)
	w.settle("plex", t0.Add(9*time.Second))
	if st, ok := status(hub, "plex"); ok {
		t.Fatalf("plex answered %+v before its grace ended", st)
	}
	w.settle("plex", t0.Add(10*time.Second))
	st, ok = status(hub, "plex")
	if !ok || st.State != StateDown {
		t.Fatalf("plex = %+v (present %v), want down", st, ok)
	}
	if want := t0.UTC().Format(time.RFC3339); st.Since != want {
		t.Fatalf("plex since %q, want the moment the API first saw it %q", st.Since, want)
	}
}

// An app that answers again inside its grace never reads as down.
func TestAQuickRestartIsNotADown(t *testing.T) {
	f := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {})
	hub, w := watcherFor(t, f, 20*time.Millisecond, serviceConfig(t, "sonarr"))
	w.observe("sonarr", true)
	w.observe("sonarr", false)
	time.Sleep(40 * time.Millisecond)
	w.observe("sonarr", true)
	time.Sleep(40 * time.Millisecond)
	if st, _ := status(hub, "sonarr"); st.State != StateUp {
		t.Fatalf("a restart inside the grace left it %q, want up", st.State)
	}
}

// The API server retiring the version a watch started from is a relist, at once: by HTTP
// status and by an ERROR event.
func TestAGoneVersionRelists(t *testing.T) {
	var mu sync.Mutex
	lists, watches := 0, 0
	f := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Query().Get("watch") != "1" {
			lists++
			writeList(t, w, "4"+string(rune('0'+lists)))
			return
		}
		watches++
		switch watches {
		case 1:
			http.Error(w, "too old resource version", http.StatusGone)
		case 2:
			writeEvent(t, w, "ERROR", map[string]any{"code": 410, "message": "too old resource version"})
		}
	})
	hub, w := watcherFor(t, f, time.Second, serviceConfig(t, "sonarr"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for {
		l, wt := f.counts()
		if l >= 3 && wt >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after two 410s the watcher listed %d times and watched %d, want a fresh list each", l, wt)
		}
		time.Sleep(2 * time.Millisecond)
	}
	requests, _ := f.seen()
	var rvs []string
	for _, u := range requests {
		if u.Query().Get("watch") == "1" {
			rvs = append(rvs, u.Query().Get("resourceVersion"))
		}
	}
	if strings.Join(rvs, ",") != "41,42,43" {
		t.Fatalf("the watches started from %v, want each list's own version", rvs)
	}
	_ = hub
}

// A dropped stream reconnects: the first attempt waits a second, so a flapping API server
// is not dialled in a loop.
func TestADroppedStreamReconnectsWithBackoff(t *testing.T) {
	var mu sync.Mutex
	var at []time.Time
	f := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("watch") != "1" {
			writeList(t, w, "7", sliceItem("sonarr", "sonarr-a", true))
			return
		}
		mu.Lock()
		at = append(at, time.Now())
		n := len(at)
		mu.Unlock()
		if n == 1 {
			return // the connection drops
		}
		<-r.Context().Done()
	})
	log := &capture{}
	hub := NewHub()
	w, err := NewWatcher(storeFor(t, serviceConfig(t, "sonarr")), hub, f.config(), time.Second, log)
	if err != nil {
		t.Fatalf("watcher: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	waitState(t, hub, "sonarr", StateUp)

	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(at)
		mu.Unlock()
		if n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a dropped stream was never reconnected")
		}
		time.Sleep(2 * time.Millisecond)
	}
	mu.Lock()
	gap := at[1].Sub(at[0])
	mu.Unlock()
	if gap < 900*time.Millisecond {
		t.Fatalf("the reconnect came %v after the drop, want the 1 s backoff", gap)
	}
	if lists, _ := f.counts(); lists < 2 {
		t.Fatalf("the reconnect listed %d times, want the stream restarted from a fresh list", lists)
	}
	var lines int
	for _, line := range log.all() {
		if strings.HasPrefix(line, "watch: ") {
			lines++
		}
	}
	if lines != 1 {
		t.Fatalf("a dropped stream logged %d error lines, want one: %v", lines, log.all())
	}
}

// The token is read again before every request: a projected one rotates, and the old bytes
// are refused.
func TestARotatedTokenIsReadAgain(t *testing.T) {
	var f *fakeAPI
	// Once: every watch after the rotation ends at once and the watcher reconnects, so a
	// write per watch kept writing the file until the test's cleanup removed its directory.
	var rotate sync.Once
	f = newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("watch") != "1" {
			writeList(t, w, "9", sliceItem("sonarr", "sonarr-a", true))
			return
		}
		// The kubelet rotated the projected token while the watch was open.
		rotate.Do(func() { f.setToken(t, "second") })
	})
	hub, w := watcherFor(t, f, time.Second, serviceConfig(t, "sonarr"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	waitState(t, hub, "sonarr", StateUp)

	deadline := time.Now().Add(5 * time.Second)
	for {
		requests, tokens := f.seen()
		if len(requests) >= 3 {
			if len(tokens) < 3 || tokens[0] != "Bearer first" || tokens[1] != "Bearer first" {
				t.Fatalf("tokens = %v, want the first connection's own", tokens)
			}
			if tokens[2] != "Bearer second" {
				t.Fatalf("the request after the rotation carried %q, want the new token", tokens[2])
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after the rotation %d requests were made, want a fresh list", len(requests))
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// A config that names different Services restarts the watch at once, so an app added to the
// list is not waited for.
func TestANewServiceListRestartsTheWatch(t *testing.T) {
	f := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("watch") != "1" {
			writeList(t, w, "5", sliceItem("sonarr", "sonarr-a", true))
			return
		}
		<-r.Context().Done()
	})
	store := storeFor(t, serviceConfig(t, "sonarr"))
	hub := NewHub()
	w, err := NewWatcher(store, hub, f.config(), time.Second, &capture{})
	if err != nil {
		t.Fatalf("watcher: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	waitState(t, hub, "sonarr", StateUp)

	body, err := json.Marshal(serviceConfig(t, "sonarr", "radarr"))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(store.path, body, 0o644); err != nil {
		t.Fatalf("write the config: %v", err)
	}
	if changed, err := store.Reload(); err != nil || !changed {
		t.Fatalf("reload = %v, %v", changed, err)
	}
	w.Reload()

	deadline := time.Now().Add(5 * time.Second)
	for {
		requests, _ := f.seen()
		for _, u := range requests {
			if u.Query().Get("watch") == "" && strings.Contains(u.Query().Get("labelSelector"), "radarr") {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("a config naming a new Service never reached the API server")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// Viewers cost nothing: a hundred of them watch the same list and the same stream.
func TestViewersCauseNoRequests(t *testing.T) {
	f := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("watch") != "1" {
			writeList(t, w, "11", sliceItem("sonarr", "sonarr-a", true))
			return
		}
		<-r.Context().Done()
	})
	hub, w := watcherFor(t, f, time.Second, serviceConfig(t, "sonarr"))
	const viewers = 100
	var wg sync.WaitGroup
	for i := 0; i < viewers; i++ {
		changes, stop := hub.Subscribe()
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer stop()
			select {
			case <-changes:
			case <-time.After(5 * time.Second):
				t.Error("a viewer saw no change")
			}
		}()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.Run(ctx)
	wg.Wait()
	waitState(t, hub, "sonarr", StateUp)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, watches := f.counts(); watches >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the watch never started")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if lists, watches := f.counts(); lists != 1 || watches != 1 {
		t.Fatalf("%d lists and %d watches with 100 viewers, want one of each", lists, watches)
	}
}

// An app the config drops is measured from its first answer when it comes back.
func TestForgetStartsAnAppOver(t *testing.T) {
	f := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {})
	hub, w := watcherFor(t, f, time.Second, serviceConfig(t, "sonarr"))
	w.observe("sonarr", false)
	w.settle("sonarr", time.Now().Add(time.Hour))
	if st, ok := status(hub, "sonarr"); !ok || st.State != StateDown {
		t.Fatalf("sonarr = %+v (present %v), want down", st, ok)
	}
	w.Forget([]string{})
	w.observe("sonarr", true)
	if st, _ := status(hub, "sonarr"); st.State != StateUp {
		t.Fatalf("after a forget the first answer left it %q, want up", st.State)
	}
}
