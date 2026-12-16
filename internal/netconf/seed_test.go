package netconf

// seed_test.go drives Netronome's init container: the chart owns the app's
// config.toml, so a pod start writes it over whatever the claim held (a migrated
// source's file included), and a second start leaves it alone.

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/seed"
)

func runSeed(t *testing.T, dir string, extra map[string]any) error {
	t.Helper()
	conf := filepath.Join(dir, "config")
	if err := os.MkdirAll(conf, 0o750); err != nil {
		t.Fatal(err)
	}
	settings := map[string]any{"port": 7575, "baseUrl": "/netronome", "database": "/config/netronome.db"}
	for k, v := range extra {
		settings[k] = v
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return App.Run(seed.Roots{seed.Config: conf}, raw, io.Discard)
}

func TestSeedOwnsTheFile(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "config", "config.toml")
	if err := os.MkdirAll(filepath.Dir(conf), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, []byte("[server]\nport = 7000\nbase_url = \"/\"\nwhitelist = []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runSeed(t, dir, nil); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"port = 7575", `base_url = "/netronome"`, `path = "/config/netronome.db"`, "0.0.0.0/0"} {
		if !strings.Contains(string(first), want) {
			t.Errorf("the file does not hold %q:\n%s", want, first)
		}
	}
	if strings.Contains(string(first), "port = 7000") {
		t.Errorf("the claim's own settings survived the chart's write:\n%s", first)
	}

	// A second start over its own file writes nothing.
	before, err := os.Stat(conf)
	if err != nil {
		t.Fatal(err)
	}
	if err := runSeed(t, dir, nil); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(conf)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Errorf("a second start rewrote the file:\n%s", second)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("a second start touched the file, and the app restarts on a changed config")
	}
}

func TestSeedNeedsThePortAndDatabase(t *testing.T) {
	for name, extra := range map[string]map[string]any{
		"port":     {"port": 0},
		"database": {"database": ""},
	} {
		if err := runSeed(t, t.TempDir(), extra); err == nil {
			t.Errorf("a run with no %s was accepted", name)
		}
	}
}
