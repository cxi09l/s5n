package boxapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// writeConfig writes one config file and returns its path.
func writeConfig(t testing.TB, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "apps.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write the config: %v", err)
	}
	return path
}

// capture is a Logger that keeps every line, for the watcher's one line per change.
type capture struct {
	mu    sync.Mutex
	lines []string
}

func (c *capture) Printf(format string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lines = append(c.lines, strings.TrimSpace(fmt.Sprintf(format, args...)))
}

func (c *capture) all() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.lines...)
}

// The bytes a request writes are the whole serialisation of one config: the app list
// without the Service the API watches, and without where sign-out goes.
func TestBodyIsTheAppsResponse(t *testing.T) {
	cfg, err := Parse([]byte(goodConfig), "apps.json")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	body, err := newBody(cfg)
	if err != nil {
		t.Fatalf("serialise: %v", err)
	}
	var doc struct {
		Host  string           `json:"host"`
		S5N   string           `json:"s5n"`
		Theme string           `json:"theme"`
		Apps  []map[string]any `json:"apps"`
	}
	if err := json.Unmarshal(body.Plain, &doc); err != nil {
		t.Fatalf("the body is not JSON: %v\n%s", err, body.Plain)
	}
	if doc.Host != "box.example.com" || doc.S5N != "0.9.0" || doc.Theme != "catppuccin-mocha" {
		t.Fatalf("body = %s, want the box's name, release and theme", body.Plain)
	}
	if len(doc.Apps) != 3 {
		t.Fatalf("body lists %d apps, want 3", len(doc.Apps))
	}
	for _, key := range []string{"service", "logout"} {
		if _, ok := doc.Apps[0][key]; ok {
			t.Fatalf("the body carries %q, which is the API's own", key)
		}
	}
	if v, ok := doc.Apps[1]["version"]; ok {
		t.Fatalf("sonarr-4k carries version %v, want the key absent", v)
	}
	if got := mapField(doc.Apps[0], "service"); got != "" {
		t.Fatalf("the body's first app names a Service: %q", got)
	}

	// A values file with no theme leaves the key out: the page keeps its own default.
	bare, err := Parse([]byte(strings.Replace(goodConfig, "\"theme\": \"catppuccin-mocha\",\n", "", 1)), "apps.json")
	if err != nil {
		t.Fatalf("parse a config with no theme: %v", err)
	}
	plain, err := newBody(bare)
	if err != nil {
		t.Fatalf("serialise: %v", err)
	}
	if bytes.Contains(plain.Plain, []byte(`"theme"`)) {
		t.Fatalf("the body names a theme the values file does not: %s", plain.Plain)
	}
}

func mapField(m map[string]any, key string) string {
	v, ok := m[key].(string)
	if !ok {
		return ""
	}
	return v
}

// gzip is a second copy of the same bytes, so a client that asks for one is not
// compressed on every request.
func TestBodyCarriesAGzipCopyOfTheSameBytes(t *testing.T) {
	cfg, err := Parse([]byte(goodConfig), "apps.json")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	body, err := newBody(cfg)
	if err != nil {
		t.Fatalf("serialise: %v", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(body.Gzip))
	if err != nil {
		t.Fatalf("the gzip copy does not open: %v", err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read the gzip copy: %v", err)
	}
	if !bytes.Equal(plain, body.Plain) {
		t.Fatalf("the gzip copy is not the plain body")
	}
	if body.ETag == "" || strings.HasPrefix(body.ETag, "W/") {
		t.Fatalf("ETag = %q, want one strong tag", body.ETag)
	}
}

// The ETag is the content's, so a viewer's re-validation survives a restart of the API
// and a reload that changed nothing.
func TestETagFollowsTheContent(t *testing.T) {
	first, err := Parse([]byte(goodConfig), "apps.json")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	a, err := newBody(first)
	if err != nil {
		t.Fatalf("serialise: %v", err)
	}
	b, err := newBody(first)
	if err != nil {
		t.Fatalf("serialise: %v", err)
	}
	if a.ETag != b.ETag {
		t.Fatalf("the same config serialised twice has two ETags: %s and %s", a.ETag, b.ETag)
	}
	second, err := Parse([]byte(strings.Replace(goodConfig, `"Sonarr 4K"`, `"Sonarr UHD"`, 1)), "apps.json")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	c, err := newBody(second)
	if err != nil {
		t.Fatalf("serialise: %v", err)
	}
	if a.ETag == c.ETag {
		t.Fatal("a changed app list has the same ETag")
	}
}

// Open reads the file once, and what it serves is that read.
func TestOpenServesTheConfigItRead(t *testing.T) {
	s, err := Open(writeConfig(t, goodConfig), &capture{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	snap := s.Snapshot()
	if snap == nil {
		t.Fatal("no snapshot after a good open")
	}
	if got := snap.IDs(); len(got) != 3 || got[0] != "sonarr" {
		t.Fatalf("ids = %v, want the config's three in its order", got)
	}
	if len(s.Services()) != 3 || s.Services()[2].ID != "plex" {
		t.Fatalf("services = %+v, want one per app", s.Services())
	}
	if v := s.Snapshot().Config.Apps[0].Version; v != "4.0.15" {
		t.Fatalf("sonarr version = %q, want the tag the chart deploys", v)
	}
}

// An API that started without its apps would answer every viewer with nothing, so the
// first read is fatal.
func TestOpenRefusesAConfigItCannotRead(t *testing.T) {
	if _, err := Open(filepath.Join(t.TempDir(), "absent.json"), &capture{}); err == nil {
		t.Fatal("an absent config opened")
	}
	bad := strings.Replace(goodConfig, `"group": "media"`, `"group": "sounds"`, 1)
	if _, err := Open(writeConfig(t, bad), &capture{}); err == nil {
		t.Fatal("a config the contract refuses opened")
	}
}

// A reload swaps what is served in one step; a file whose bytes did not change, or whose
// stamp did not, is not a reload.
func TestReloadSwapsOnlyOnChange(t *testing.T) {
	path := writeConfig(t, goodConfig)
	s, err := Open(path, &capture{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	before := s.Snapshot()
	changed, err := s.Reload()
	if err != nil || changed {
		t.Fatalf("reload of an unchanged file = %v, %v; want no change", changed, err)
	}
	if s.Snapshot() != before {
		t.Fatal("an unchanged reload replaced the snapshot")
	}
	if err := os.WriteFile(path, []byte(strings.Replace(goodConfig, `"Plex"`, `"Plex Media Server"`, 1)), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	changed, err = s.Reload()
	if err != nil || !changed {
		t.Fatalf("reload of a changed file = %v, %v; want a change", changed, err)
	}
	if got := s.Snapshot().Config.Apps[2].Title; got != "Plex Media Server" {
		t.Fatalf("title = %q, want the new one", got)
	}
}

// A bad file keeps the last good config, and is one line per change: a chart that writes
// half a file is not a reason to serve nothing, or to log every five seconds.
func TestReloadKeepsTheLastGoodConfig(t *testing.T) {
	path := writeConfig(t, goodConfig)
	s, err := Open(path, &capture{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	good := s.Snapshot()
	if err := os.WriteFile(path, []byte(`{"host": "box.example.com", "apps": [`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if changed, err := s.Reload(); err == nil || changed {
		t.Fatalf("reload of a half-written file = %v, %v; want refused", changed, err)
	}
	if s.Snapshot() != good {
		t.Fatal("a refused reload replaced the last good config")
	}
	if changed, err := s.Reload(); err != nil || changed {
		t.Fatalf("the same bad file again = %v, %v; want one line, not one per tick", changed, err)
	}
}

// Watch is the only reader of the file after the first read: a change reaches onReload,
// and a bad file reaches the log once and leaves the good config serving.
func TestWatchReloadsAndLogsOneLinePerBadFile(t *testing.T) {
	path := writeConfig(t, goodConfig)
	log := &capture{}
	s, err := Open(path, log)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type event struct {
		apps int
	}
	seen := make(chan event, 4)
	done := make(chan struct{})
	go func() {
		s.Watch(ctx, time.Millisecond, func(snap *Snapshot) {
			seen <- event{apps: len(snap.Config.Apps)}
		})
		close(done)
	}()
	swapFile(t, path, strings.Replace(goodConfig, `"Plex"`, `"Plex 2"`, 1))
	select {
	case ev := <-seen:
		if ev.apps != 3 {
			t.Fatalf("reload reported %d apps, want 3", ev.apps)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a changed config reached no reload")
	}
	swapFile(t, path, "not json")
	deadline := time.After(5 * time.Second)
	for len(log.all()) == 0 {
		select {
		case <-deadline:
			t.Fatal("a bad config reached no log line")
		case <-time.After(time.Millisecond):
		}
	}
	// The same bad bytes are the one line, however many ticks follow it.
	time.Sleep(20 * time.Millisecond)
	var kept []string
	for _, line := range log.all() {
		if strings.Contains(line, "keeping the last good") {
			kept = append(kept, line)
		}
	}
	if len(kept) != 1 {
		t.Fatalf("a bad file logged %d lines, want 1: %v", len(kept), log.all())
	}
	if s.Snapshot() == nil || len(s.Snapshot().Config.Apps) != 3 {
		t.Fatal("a bad file stopped the last good config serving")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Watch did not stop when its context ended")
	}
}

// A snapshot's ids are the app list's order: the status stream lists apps in it.
func TestSnapshotIDsAreTheConfigsOrder(t *testing.T) {
	cfg, err := Parse([]byte(goodConfig), "apps.json")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	snap := &Snapshot{Config: *cfg}
	got := strings.Join(snap.IDs(), ",")
	if got != "sonarr,sonarr-4k,plex" {
		t.Fatalf("ids = %s, want the config's order", got)
	}
}

// swapFile replaces path's bytes in one step, as the kubelet swaps a ConfigMap's symlink: a
// watcher that ticks during a truncating write would read an empty file first and log it.
func swapFile(t *testing.T, path, data string) {
	t.Helper()
	next := path + ".next"
	if err := os.WriteFile(next, []byte(data), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.Rename(next, path); err != nil {
		t.Fatalf("swap: %v", err)
	}
}
