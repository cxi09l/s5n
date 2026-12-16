package jackconf

// seed_test.go drives Jackett's init container: the chart owns the port, the URL
// base, the listen bind, the update switch and the empty dashboard password, so a
// pod start writes them over whatever the claim held (a migrated source's file
// included), leaves the app's API key and indexers alone, and a second start writes
// nothing.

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
	settings := map[string]any{"port": 9117, "basePath": "/jackett"}
	for k, v := range extra {
		settings[k] = v
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return App.Run(seed.Roots{seed.Config: conf}, raw, io.Discard)
}

// The file the app leaves behind: the keys the operator owns, among the chart's.
const jackettConfig = `{
  "Port": 9117,
  "AllowExternal": false,
  "APIKey": "0123456789abcdef0123456789abcdef",
  "AdminPassword": "5c0f0a1e2b",
  "InstanceId": "3b1e8f4a2c",
  "BlackholeDir": "/home/seedbox/blackhole",
  "UpdateDisabled": false,
  "BasePathOverride": null,
  "BaseUrlOverride": null,
  "CacheEnabled": true,
  "CacheTtl": 2100
}
`

func TestSeedOwnsTheChartsKeysAndNothingElse(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "config", "Jackett", "ServerConfig.json")
	if err := os.MkdirAll(filepath.Dir(conf), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, []byte(jackettConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSeed(t, dir, nil); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"Port": 9117`,
		`"BasePathOverride": "/jackett"`,
		`"BaseUrlOverride": ""`,
		`"AllowExternal": true`,
		`"UpdateDisabled": true`,
		`"AdminPassword": ""`,
		`"BlackholeDir": "/data/downloads/blackhole"`,
	} {
		if !strings.Contains(string(first), want) {
			t.Errorf("the file does not hold %q:\n%s", want, first)
		}
	}
	for _, keep := range []string{`"APIKey": "0123456789abcdef0123456789abcdef"`, `"InstanceId": "3b1e8f4a2c"`} {
		if !strings.Contains(string(first), keep) {
			t.Errorf("the app's own %s did not survive the chart's write:\n%s", keep, first)
		}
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

func TestSeedMakesTheFileOnAFreshConfig(t *testing.T) {
	dir := t.TempDir()
	if err := runSeed(t, dir, nil); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(filepath.Join(dir, "config", "Jackett", "ServerConfig.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"BasePathOverride": "/jackett"`) {
		t.Errorf("a fresh file holds no base path:\n%s", out)
	}
}

func TestSeedNeedsAPort(t *testing.T) {
	if err := runSeed(t, t.TempDir(), map[string]any{"port": 0}); err == nil {
		t.Fatal("a run with no port was accepted: the Service and the app would disagree")
	}
}
