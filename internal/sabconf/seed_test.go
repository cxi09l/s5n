package sabconf

// seed_test.go drives SABnzbd's init container: the chart's prefix, download paths and
// generated API key reach sabnzbd.ini before the app reads it. What every seeder must
// do is the seeders conformance table's.

import (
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
	keys := filepath.Join(dir, "keys")
	conf := filepath.Join(dir, "config")
	for _, d := range []string{keys, conf} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	settings := map[string]any{
		"urlBase":     "/sabnzbd",
		"completeDir": "/data/downloads",
		"downloadDir": "/data/downloads/incomplete",
		"verifyXFF":   false,
	}
	for k, v := range extra {
		settings[k] = v
	}
	if _, ok := settings["apiKeyFile"]; !ok {
		p := filepath.Join(keys, "apiKeyFile")
		if err := os.WriteFile(p, []byte("0123456789abcdef0123456789abcdef\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		settings["apiKeyFile"] = p
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return App.Run(seed.Roots{seed.Config: conf}, raw, io.Discard)
}

func TestSeedWritesTheChartsSettingsAndKey(t *testing.T) {
	dir := t.TempDir()
	if err := runSeed(t, dir, nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	f, err := Parse([]byte(readFile(t, filepath.Join(dir, "config", "sabnzbd.ini"))))
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"url_base":          "/sabnzbd",
		"complete_dir":      "/data/downloads",
		"download_dir":      "/data/downloads/incomplete",
		"api_key":           "0123456789abcdef0123456789abcdef",
		"verify_xff_header": "0",
	} {
		if got, ok := f.Get("misc", key); !ok || got != want {
			t.Errorf("misc.%s = %q (present %v), want %q", key, got, ok, want)
		}
	}
}

func TestSeedRepairsTheImagesDefaults(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "config", "sabnzbd.ini")
	if err := os.MkdirAll(filepath.Dir(conf), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, []byte(imageDefaults), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSeed(t, dir, nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	got := readFile(t, conf)
	for _, keep := range []string{"host = 0.0.0.0", "port = 8080", "host_whitelist = buildhost,"} {
		if !strings.Contains(got, keep) {
			t.Errorf("the rewrite lost %q:\n%s", keep, got)
		}
	}
	f, err := Parse([]byte(got))
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := f.Get("misc", "complete_dir"); v != "/data/downloads" {
		t.Errorf("misc.complete_dir = %q, want the data contract", v)
	}
}

func TestSeedNeedsTheKeyAndThePaths(t *testing.T) {
	for name, extra := range map[string]map[string]any{
		"api key":      {"apiKeyFile": ""},
		"url base":     {"urlBase": ""},
		"complete dir": {"completeDir": ""},
		"download dir": {"downloadDir": ""},
	} {
		if err := runSeed(t, t.TempDir(), extra); err == nil {
			t.Errorf("a run with no %s was accepted", name)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
