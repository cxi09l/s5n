package main

import (
	"context"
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
			 "href": "/sonarr", "probe": "http://sonarr.seedbox.svc:8989/sonarr/ping"}
		]
	}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write the config: %v", err)
	}
	return path
}
