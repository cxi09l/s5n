package bazconf

// seed_test.go drives Bazarr's init container: the chart passes the API key and the
// route's prefix, and the app must read both from config/config.yaml.

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/seed"
)

func runSeed(t *testing.T, dir string, settings map[string]any) error {
	t.Helper()
	keys := filepath.Join(dir, "keys")
	conf := filepath.Join(dir, "config")
	for _, d := range []string{keys, conf} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if settings == nil {
		settings = map[string]any{}
	}
	if _, ok := settings["apiKeyFile"]; !ok {
		settings["apiKeyFile"] = "bazarr-key"
	}
	if _, ok := settings["baseUrl"]; !ok {
		settings["baseUrl"] = "/bazarr"
	}
	if p, ok := settings["apiKeyFile"].(string); ok && p != "" && !filepath.IsAbs(p) {
		path := filepath.Join(keys, p)
		if err := os.WriteFile(path, []byte(testKey+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		settings["apiKeyFile"] = path
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return App.Run(seed.Roots{seed.Config: conf}, raw, io.Discard)
}

func TestSeedSealsTheAPIKeyAndURLBase(t *testing.T) {
	dir := t.TempDir()
	existing := strings.Replace(realFile, "  base_url: /bazarr", "  base_url: /", 1)
	conf := filepath.Join(dir, "config", "config")
	if err := os.MkdirAll(conf, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conf, "config.yaml"), []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSeed(t, dir, nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(conf, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	doc := decoded(t, raw)
	if got := sect(t, doc, "general")["base_url"]; got != "/bazarr" {
		t.Fatalf("general.base_url = %v, want the chart's prefix", got)
	}
	if got := sect(t, doc, "auth")["apikey"]; got != testKey {
		t.Fatalf("auth.apikey = %v, want the seeded key", got)
	}
	if got := sect(t, doc, "general")["instance_name"]; got != "Bazarr" {
		t.Fatalf("general.instance_name = %v, want the app's value kept", got)
	}
}

func TestSeedNeedsTheAPIKeyAndBaseURL(t *testing.T) {
	for name, settings := range map[string]map[string]any{
		"api key":  {"apiKeyFile": ""},
		"base url": {"baseUrl": ""},
	} {
		if err := runSeed(t, t.TempDir(), settings); err == nil {
			t.Errorf("a run with no %s was accepted", name)
		}
	}
}
