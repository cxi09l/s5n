package boxapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeApps is a set of apps the prober can dial: one path per app, each answering what
// the test says.
type fakeApps struct {
	*httptest.Server
	mu       sync.Mutex
	status   map[string]int
	hits     map[string]int
	inflight int32
	most     int32
	block    chan struct{}
}

func newFakeApps(t *testing.T, ids ...string) *fakeApps {
	t.Helper()
	f := &fakeApps{status: map[string]int{}, hits: map[string]int{}}
	for _, id := range ids {
		f.status[id] = http.StatusOK
	}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := atomic.AddInt32(&f.inflight, 1)
		defer atomic.AddInt32(&f.inflight, -1)
		for {
			most := atomic.LoadInt32(&f.most)
			if now <= most || atomic.CompareAndSwapInt32(&f.most, most, now) {
				break
			}
		}
		id := strings.TrimPrefix(r.URL.Path, "/")
		f.mu.Lock()
		code := f.status[id]
		f.hits[id]++
		block := f.block
		f.mu.Unlock()
		if block != nil {
			<-block
		}
		w.WriteHeader(code)
	}))
	t.Cleanup(f.Close)
	return f
}

// probeConfig is a config that lists ids, each probing this fake.
func probeConfig(t testing.TB, f *fakeApps, ids ...string) *Config {
	t.Helper()
	cfg := &Config{Host: "box.example.com", Logout: "/auth/api/logout"}
	for _, id := range ids {
		cfg.Apps = append(cfg.Apps, App{
			ID: id, App: id, Title: id, Group: "tools", Href: "/" + id,
			Probe: f.URL + "/" + id,
		})
	}
	return cfg
}

// storeFor is a store over one config, for a test that builds its own prober.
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

// newProberFor builds a store over a config file and a prober that never spreads its
// checks: a test drives the rounds itself.
func newProberFor(t *testing.T, cfg *Config) (*Hub, *Prober) {
	t.Helper()
	hub := NewHub()
	return hub, NewProber(storeFor(t, cfg), hub, time.Millisecond, 2*time.Second, &capture{})
}

// status reads one app's published status.
func status(hub *Hub, id string) (AppStatus, bool) {
	var doc struct {
		Apps []AppStatus `json:"apps"`
	}
	if err := json.Unmarshal(hub.SnapshotJSON([]string{id}), &doc); err != nil {
		return AppStatus{}, false
	}
	if len(doc.Apps) != 1 {
		return AppStatus{}, false
	}
	return doc.Apps[0], true
}

// A success is up at once; one failure is not an app that is not answering, and two in a
// row are.
func TestStatusIsUpAtOnceAndDownAfterTwo(t *testing.T) {
	f := newFakeApps(t, "sonarr")
	hub, p := newProberFor(t, probeConfig(t, f, "sonarr"))

	p.Round(context.Background())
	st, ok := status(hub, "sonarr")
	if !ok || st.State != StateUp {
		t.Fatalf("after one success the status is %+v (present %v), want up", st, ok)
	}
	since := st.Since
	if _, err := time.Parse(time.RFC3339, since); err != nil {
		t.Fatalf("since = %q is not RFC 3339: %v", since, err)
	}

	f.mu.Lock()
	f.status["sonarr"] = http.StatusBadGateway
	f.mu.Unlock()
	p.Round(context.Background())
	if st, _ := status(hub, "sonarr"); st.State != StateUp {
		t.Fatalf("one failed check made it %q, want still up: one lost answer is not an app", st.State)
	}
	time.Sleep(1100 * time.Millisecond) // the transition's second must be later than the first
	p.Round(context.Background())
	st, _ = status(hub, "sonarr")
	if st.State != StateDown {
		t.Fatalf("two failed checks left it %q, want down", st.State)
	}
	if st.Since == since {
		t.Fatalf("since = %q, want the transition's own moment, not the first up", st.Since)
	}

	f.mu.Lock()
	f.status["sonarr"] = http.StatusOK
	f.mu.Unlock()
	p.Round(context.Background())
	if st, _ := status(hub, "sonarr"); st.State != StateUp {
		t.Fatalf("one success left it %q, want up", st.State)
	}
}

// Up is what a kubelet's httpGet probe calls up: any answer below 400. A redirect is not
// followed, which is the response itself.
func TestUpIsAnyAnswerBelowFourHundred(t *testing.T) {
	for _, tc := range []struct {
		code int
		want State
	}{
		{http.StatusOK, StateUp},
		{http.StatusNoContent, StateUp},
		{http.StatusMovedPermanently, StateUp},
		{399, StateUp},
		{http.StatusBadRequest, StateDown},
		{http.StatusUnauthorized, StateDown},
		{http.StatusInternalServerError, StateDown},
	} {
		f := newFakeApps(t, "app")
		f.mu.Lock()
		f.status["app"] = tc.code
		f.mu.Unlock()
		hub, p := newProberFor(t, probeConfig(t, f, "app"))
		// Two rounds: a failure is down only after two in a row.
		p.Round(context.Background())
		p.Round(context.Background())
		st, ok := status(hub, "app")
		if !ok {
			t.Fatalf("%d: no status at all", tc.code)
		}
		if st.State != tc.want {
			t.Fatalf("%d: state = %q, want %q", tc.code, st.State, tc.want)
		}
	}
}

// An app that never answers is down: the timeout is the check's own budget.
func TestACheckThatOutlastsTheTimeoutIsAFailure(t *testing.T) {
	f := newFakeApps(t, "app")
	block := make(chan struct{})
	defer close(block)
	f.mu.Lock()
	f.block = block
	f.mu.Unlock()
	hub, p := newProberFor(t, probeConfig(t, f, "app"))
	p.timeout = 50 * time.Millisecond
	p.client.Timeout = 50 * time.Millisecond
	for i := 0; i < 2; i++ {
		p.Round(context.Background())
	}
	if st, _ := status(hub, "app"); st.State != StateDown {
		t.Fatalf("a check that never answered left it %q, want down", st.State)
	}
}

// A round with no period would spin, and a check with no timeout would hold it: both
// fall back to the API's defaults instead.
func TestANonPositiveIntervalOrTimeoutIsTheDefault(t *testing.T) {
	f := newFakeApps(t, "app")
	hub, _ := newProberFor(t, probeConfig(t, f, "app"))
	p := NewProber(storeFor(t, probeConfig(t, f, "app")), hub, 0, 0, nil)
	if p.interval != 10*time.Second || p.timeout != 2*time.Second {
		t.Fatalf("interval %v, timeout %v; want 10s and 2s", p.interval, p.timeout)
	}
	p = NewProber(storeFor(t, probeConfig(t, f, "app")), hub, -time.Second, -time.Second, nil)
	if p.interval != 10*time.Second || p.timeout != 2*time.Second {
		t.Fatalf("interval %v, timeout %v; want 10s and 2s", p.interval, p.timeout)
	}
}

// The checks are spread over the interval, one slot per app: a hundred apps are not one
// burst at a Service.
func TestSlotSpreadsTheChecksOverTheInterval(t *testing.T) {
	start := time.Unix(1000, 0)
	for _, tc := range []struct {
		i, n int
		want time.Duration
	}{
		{0, 4, 0},
		{1, 4, 2500 * time.Millisecond},
		{3, 4, 7500 * time.Millisecond},
		{0, 1, 0},
	} {
		if got := slot(start, tc.i, tc.n, 10*time.Second).Sub(start); got != tc.want {
			t.Fatalf("slot(%d of %d) = %v, want %v", tc.i, tc.n, got, tc.want)
		}
	}
	if got := slot(start, 3, 4, 0); !got.Equal(start) {
		t.Fatalf("slot with no interval = %v, want every check at once", got)
	}
}

// At most eight checks are in flight whatever the interval: a box's apps are not a hundred
// sockets at once.
func TestARoundChecksAtMostEightAtOnce(t *testing.T) {
	ids := make([]string, 20)
	for i := range ids {
		ids[i] = "app" + string(rune('a'+i))
	}
	f := newFakeApps(t, ids...)
	block := make(chan struct{})
	f.mu.Lock()
	f.block = block
	f.mu.Unlock()
	_, p := newProberFor(t, probeConfig(t, f, ids...))
	go func() {
		// Let the round reach its limit before anything is answered.
		time.Sleep(100 * time.Millisecond)
		close(block)
	}()
	p.Round(context.Background())
	if most := atomic.LoadInt32(&f.most); most > maxChecks {
		t.Fatalf("%d checks were in flight at once, want at most %d", most, maxChecks)
	}
}

// Viewers cost nothing: a hundred subscribers add no check to a round.
func TestViewersAddNoChecks(t *testing.T) {
	ids := []string{"sonarr", "radarr", "sonarr-4k"}
	f := newFakeApps(t, ids...)
	hub, p := newProberFor(t, probeConfig(t, f, ids...))
	var cancels []func()
	for i := 0; i < 100; i++ {
		_, cancel := hub.Subscribe()
		cancels = append(cancels, cancel)
	}
	p.Round(context.Background())
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range ids {
		if got := f.hits[id]; got != 1 {
			t.Fatalf("%s was checked %d times with 100 viewers, want 1", id, got)
		}
	}
	for _, cancel := range cancels {
		cancel()
	}
}

// A viewer too slow to keep up is disconnected rather than allowed to hold the prober:
// it reconnects and gets a fresh snapshot.
func TestASlowViewerIsDisconnected(t *testing.T) {
	hub := NewHub()
	changes, cancel := hub.Subscribe()
	defer cancel()
	// Nothing reads the channel, so the publish past its buffer is the one that drops it.
	for i := 0; i < subBuffer+5; i++ {
		hub.Publish(AppStatus{ID: "app", State: StateUp, Since: "2026-12-12T08:00:00Z"})
	}
	var open bool
	for range subBuffer + 1 {
		if _, open = <-changes; !open {
			break
		}
	}
	if open {
		t.Fatal("the viewer that fell behind is still subscribed")
	}
}

// The snapshot is every app that has answered, in the config's order; an app nobody has
// checked yet is left out, and so is one the config no longer lists.
func TestSnapshotIsTheCheckedAppsInConfigOrder(t *testing.T) {
	hub := NewHub()
	if got := string(hub.SnapshotJSON([]string{"sonarr"})); got != `{"apps":[]}` {
		t.Fatalf("snapshot before any check = %s, want no apps", got)
	}
	hub.Publish(AppStatus{ID: "plex", State: StateDown, Since: "2026-12-12T10:42:00Z"})
	hub.Publish(AppStatus{ID: "sonarr", State: StateUp, Since: "2026-12-12T08:00:00Z"})
	var doc struct {
		Apps []AppStatus `json:"apps"`
	}
	if err := json.Unmarshal(hub.SnapshotJSON([]string{"sonarr", "plex", "radarr"}), &doc); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(doc.Apps) != 2 || doc.Apps[0].ID != "sonarr" || doc.Apps[1].ID != "plex" {
		t.Fatalf("snapshot = %+v, want sonarr then plex and nothing unchecked", doc.Apps)
	}
	hub.Prune([]string{"sonarr"})
	if err := json.Unmarshal(hub.SnapshotJSON([]string{"sonarr", "plex"}), &doc); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(doc.Apps) != 1 || doc.Apps[0].ID != "sonarr" {
		t.Fatalf("after a prune the snapshot = %+v, want sonarr alone", doc.Apps)
	}
}

// A change reaches every viewer as the contract's AppStatus.
func TestAChangeReachesEveryViewer(t *testing.T) {
	hub := NewHub()
	one, cancelOne := hub.Subscribe()
	defer cancelOne()
	two, cancelTwo := hub.Subscribe()
	defer cancelTwo()
	hub.Publish(AppStatus{ID: "sonarr", State: StateDown, Since: "2026-12-12T10:42:00Z"})
	for _, ch := range []<-chan []byte{one, two} {
		select {
		case data := <-ch:
			var st AppStatus
			if err := json.Unmarshal(data, &st); err != nil {
				t.Fatalf("change is not JSON: %v", err)
			}
			if st.ID != "sonarr" || st.State != StateDown || st.Since != "2026-12-12T10:42:00Z" {
				t.Fatalf("change = %+v, want the transition", st)
			}
		case <-time.After(time.Second):
			t.Fatal("a viewer saw no change")
		}
	}
}

// An app the config no longer lists is measured from its first answer when it comes back,
// not from what it was before.
func TestForgetStartsAnAppOver(t *testing.T) {
	f := newFakeApps(t, "sonarr")
	hub, p := newProberFor(t, probeConfig(t, f, "sonarr"))
	p.Round(context.Background())
	p.Forget([]string{"sonarr"})
	f.mu.Lock()
	f.status["sonarr"] = http.StatusInternalServerError
	f.mu.Unlock()
	// Down is two failures in a row, and a forgotten app has none.
	p.Round(context.Background())
	if st, _ := status(hub, "sonarr"); st.State != StateUp {
		t.Fatalf("one failure after a forget published %q, want nothing new", st.State)
	}
	p.Round(context.Background())
	if st, _ := status(hub, "sonarr"); st.State != StateDown {
		t.Fatalf("two failures after a forget published %q, want down", st.State)
	}
}
