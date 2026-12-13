package main

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/swizzin/s5n/internal/boxapi"
)

// An API whose config is not there must say which file, not serve nothing: the pod would
// otherwise be ready with an empty list.
func TestAPIStopsOnAConfigItCannotRead(t *testing.T) {
	err := runAPI([]string{"--config", filepath.Join(t.TempDir(), "apps.json")})
	if err == nil || !strings.Contains(err.Error(), "apps.json") {
		t.Fatalf("runAPI with no config: %v", err)
	}
}

// serveAPI answers while its context lives, and stops when it ends -- including a status
// stream that would never end by itself, which is why the shutdown has a grace and then
// closes what is left.
func TestServeAPIStopsWhenItsContextEnds(t *testing.T) {
	s, err := boxapi.Open(writeAPIConfig(t), nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	handler := boxapi.NewServer(s, boxapi.NewHub()).Handler()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveAPI(ctx, ln, handler, 50*time.Millisecond) }()

	url := "http://" + ln.Addr().String() + "/api/box/v1/apps"
	var resp *http.Response
	for i := 0; i < 100; i++ { // the listener is open before the goroutine serves it
		resp, err = http.Get(url)
		if err == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("the server never answered: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("apps answered %d", resp.StatusCode)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serveAPI returned %v, want a clean stop", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serveAPI did not stop when its context ended")
	}
	if _, err := http.Get(url); err == nil {
		t.Fatal("the server still answers after it stopped")
	}
}

// writeAPIConfig is one config the API can serve: the chart's, as small as it gets.
func writeAPIConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "apps.json")
	body := `{
		"host": "box.example.com",
		"s5n": "0.9.0",
		"logout": "/auth/api/logout",
		"apps": [
			{"id": "sonarr", "app": "sonarr", "title": "Sonarr", "group": "library",
			 "href": "/sonarr", "service": "sonarr"}
		]
	}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write the config: %v", err)
	}
	return path
}

// The API's hub is given the record before anyone connects, so a viewer's first
// snapshot carries the open conditions; a box with no record yet is not an error.
func TestTheAPIStartsWithTheRecordItFinds(t *testing.T) {
	logger := log.New(io.Discard, "", 0)
	dir := t.TempDir()
	path := filepath.Join(dir, "notices.json")
	body := `[{"id":"stopped","event":"stopped","text":"s5n 0.5.1 → 0.5.2 stopped","since":"2026-12-12T03:00:00Z"}]`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	hub := boxapi.NewHub()
	if _, err := noticesFor(path, hub, logger); err != nil {
		t.Fatalf("noticesFor: %v", err)
	}
	if got := string(hub.SnapshotJSON(nil)); !strings.Contains(got, "s5n 0.5.1 → 0.5.2 stopped") {
		t.Fatalf("snapshot = %s, want the record's condition", got)
	}

	empty := boxapi.NewHub()
	if _, err := noticesFor(filepath.Join(dir, "absent.json"), empty, logger); err != nil {
		t.Fatalf("a box with no record yet failed: %v", err)
	}
	if got := string(empty.SnapshotJSON(nil)); strings.Contains(got, "notices") {
		t.Fatalf("snapshot = %s, want no notices key", got)
	}
}
