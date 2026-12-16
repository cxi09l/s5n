package trconf

// seed_test.go drives Transmission's init container: the chart passes the route's
// prefix, the granted peer port and the data paths, and the app must read them
// from the file its own settings live in.

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/swizzin/s5n/internal/seed"
)

func runSeed(t *testing.T, dir string, extra map[string]any) error {
	t.Helper()
	conf := filepath.Join(dir, "config")
	if err := os.MkdirAll(conf, 0o750); err != nil {
		t.Fatal(err)
	}
	settings := map[string]any{
		"port": 9091, "rpcUrl": "/transmission/", "peerPort": 30000, "downloadDir": "/data/downloads",
	}
	for k, v := range extra {
		settings[k] = v
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return App.Run(seed.Roots{seed.Config: conf}, raw, io.Discard)
}

func TestSeedSealsTheChartsSettings(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "config", "settings.json")
	if err := os.MkdirAll(filepath.Dir(conf), 0o750); err != nil {
		t.Fatal(err)
	}
	existing, err := os.ReadFile(filepath.Join("testdata", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, existing, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSeed(t, dir, nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	data, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("%s is not JSON: %v", conf, err)
	}
	for key, want := range map[string]any{
		"rpc-url":                     "/transmission/",
		"rpc-port":                    float64(9091),
		"rpc-authentication-required": false,
		"rpc-whitelist-enabled":       false,
		"rpc-host-whitelist-enabled":  false,
		"peer-port":                   float64(30000),
		"peer-port-random-on-start":   false,
		"download-dir":                "/data/downloads",
	} {
		if got[key] != want {
			t.Errorf("%s = %#v, want %#v", key, got[key], want)
		}
	}
	if got["rpc-password"] == "" {
		t.Error("the run dropped the password a person or a source had")
	}

	// A second run writes nothing.
	if err := runSeed(t, dir, nil); err != nil {
		t.Fatalf("second run: %v", err)
	}
	again, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(data) {
		t.Fatalf("a second run rewrote the file:\n%s", again)
	}
}

// No peer port is no setting the chart can make: a box's peers must be told a number
// the grant holds, so the run refuses before it touches the file.
func TestSeedRequiresThePeerPort(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "config", "settings.json")
	if err := os.MkdirAll(filepath.Dir(conf), 0o750); err != nil {
		t.Fatal(err)
	}
	existing := []byte(`{"peer-port": 51413}`)
	if err := os.WriteFile(conf, existing, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSeed(t, dir, map[string]any{"peerPort": 0}); err == nil {
		t.Fatal("a run with no peer port was accepted")
	}
	data, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(existing) {
		t.Fatalf("a refused run changed the file to %s", data)
	}
}
