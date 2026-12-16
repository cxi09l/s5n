package qbtconf

// seed_test.go drives qBittorrent's init container: the chart passes a variant's tuning and
// the login-skip list, and they must reach the file only where it has none of its own. What
// every seeder must do (a second run writes nothing, a refusal writes nothing, links, modes)
// is the seeders conformance table's.

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/seed"
)

func confPath(dir string) string {
	return filepath.Join(dir, "config", "qBittorrent", "qBittorrent.conf")
}

// runSeed seals dir/config from the chart's settings plus extra; an extra set to nil leaves
// that field out.
func runSeed(t *testing.T, dir string, extra map[string]any) error {
	t.Helper()
	conf := filepath.Join(dir, "config")
	if err := os.MkdirAll(conf, 0o750); err != nil {
		t.Fatal(err)
	}
	password := filepath.Join(dir, "password")
	if err := os.WriteFile(password, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := map[string]any{
		"username": "admin", "port": 8080, "passwordFile": password,
	}
	for k, v := range extra {
		if v == nil {
			delete(settings, k)
		} else {
			settings[k] = v
		}
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return App.Run(seed.Roots{seed.Config: conf}, raw, io.Discard)
}

func mustSeed(t *testing.T, dir string, extra map[string]any) {
	t.Helper()
	if err := runSeed(t, dir, extra); err != nil {
		t.Fatalf("run: %v", err)
	}
}

func readConf(t *testing.T, dir string) []byte {
	t.Helper()
	data, err := os.ReadFile(confPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestSeedSeedsTheDiskQueueSizeOnlyWhereTheFileHasNone(t *testing.T) {
	dir := t.TempDir()
	// A fresh box on a 10 Gbit libtorrent 2.1 build: the credential and the queue the
	// variant was measured with.
	mustSeed(t, dir, map[string]any{"diskQueueSize": 536870912})
	data := readConf(t, dir)
	doc := Parse(data)
	if v, ok := doc.Get("BitTorrent", `Session\DiskQueueSize`); !ok || v != "536870912" {
		t.Fatalf("[BitTorrent] Session\\DiskQueueSize = %q (present %v), want 536870912:\n%s", v, ok, data)
	}

	// Any other variant passes no size, and the value the file holds stays as it is.
	mustSeed(t, dir, nil)
	again := readConf(t, dir)
	if string(again) != string(data) {
		t.Fatalf("a run with no seed rewrote the file:\n%s", again)
	}
	if strings.Count(string(again), `Session\DiskQueueSize`) != 1 {
		t.Fatalf("the file holds more than one disk queue size:\n%s", again)
	}
}

// The preset is seeded once, and a later preset leaves the file alone: the key the first
// one left at its stock default must not fill in from the second.
func TestSeedSeedsAPresetOnce(t *testing.T) {
	dir := t.TempDir()
	mustSeed(t, dir, map[string]any{"preset": "1g"})
	first := readConf(t, dir)
	doc := Parse(first)
	if v, ok := doc.Get("s5n", "Preset"); !ok || v != "1g" {
		t.Fatalf("[s5n] Preset = %q (present %v), want 1g:\n%s", v, ok, first)
	}
	if v, ok := doc.Get("BitTorrent", `Session\FilePoolSize`); !ok || v != "5000" {
		t.Fatalf("Session\\FilePoolSize = %q (present %v), want the 1g value 5000:\n%s", v, ok, first)
	}

	mustSeed(t, dir, map[string]any{"preset": "10g+"})
	again := readConf(t, dir)
	if string(again) != string(first) {
		t.Fatalf("a second preset rewrote a seeded file:\n%s", again)
	}
}

// The chart names the build's libtorrent line, and 10g+ queues less on 1.2.
func TestSeedSeedsTheDiskQueueOfItsLibtorrentLine(t *testing.T) {
	for line, want := range map[string]string{"": "536870912", "2.1": "536870912", "1.2": "134217728"} {
		dir := t.TempDir()
		mustSeed(t, dir, map[string]any{"preset": "10g+", "libtorrent": line})
		if v, _ := Parse(readConf(t, dir)).Get("BitTorrent", `Session\DiskQueueSize`); v != want {
			t.Errorf("libtorrent %q: DiskQueueSize = %q, want %q", line, v, want)
		}
	}
}

// No preset writes no tuning: the credential and disk queue seed, and no marker.
func TestSeedWithNoPresetWritesNoTuning(t *testing.T) {
	dir := t.TempDir()
	mustSeed(t, dir, map[string]any{"diskQueueSize": 536870912})
	data := readConf(t, dir)
	doc := Parse(data)
	if _, ok := doc.Get("s5n", "Preset"); ok {
		t.Fatalf("a run with no preset wrote the marker:\n%s", data)
	}
	for _, key := range []string{`Session\SendBufferWatermark`, `Session\FilePoolSize`, `Session\BTProtocol`} {
		if _, ok := doc.Get("BitTorrent", key); ok {
			t.Errorf("a run with no preset wrote %s:\n%s", key, data)
		}
	}
	if v, ok := doc.Get("BitTorrent", `Session\DiskQueueSize`); !ok || v != "536870912" {
		t.Fatalf("Session\\DiskQueueSize = %q (present %v), want 536870912:\n%s", v, ok, data)
	}
}

// A bad name is refused before the file is written, and the refusal names the three.
func TestSeedRefusesAnUnknownPreset(t *testing.T) {
	dir := t.TempDir()
	err := runSeed(t, dir, map[string]any{"preset": "20g"})
	if err == nil {
		t.Fatal("an unknown preset was accepted")
	}
	for _, name := range Presets() {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the refusal names %q but not %q: %v", name, "20g", err)
		}
	}
	if _, statErr := os.Stat(confPath(dir)); !os.IsNotExist(statErr) {
		t.Fatalf("a refused run wrote %s (stat: %v)", confPath(dir), statErr)
	}
}

// box configure offers the schema's list, and the init container takes the same names: one
// table, or an answer box writes is refused by the container.
func TestTheChartPresetEnumIsTheTable(t *testing.T) {
	raw, err := os.ReadFile("../../charts/s5n/values.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct {
			Apps struct {
				Properties map[string]struct {
					Properties map[string]json.RawMessage `json:"properties"`
				} `json:"properties"`
			} `json:"apps"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("values.schema.json: %v", err)
	}
	app, ok := schema.Properties.Apps.Properties["qbittorrent"]
	if !ok {
		t.Fatal("values.schema.json has no apps.qbittorrent")
	}
	var preset struct {
		Type        string   `json:"type"`
		Enum        []string `json:"enum"`
		Default     string   `json:"default"`
		Description string   `json:"description"`
	}
	if err := json.Unmarshal(app.Properties["preset"], &preset); err != nil {
		t.Fatalf("apps.qbittorrent.preset: %v", err)
	}
	if preset.Type != "string" {
		t.Fatalf("preset is %q, want a string", preset.Type)
	}
	want := append([]string{""}, Presets()...)
	if strings.Join(preset.Enum, ",") != strings.Join(want, ",") {
		t.Fatalf("the schema lists %v, the code %v (the lists must match exactly)", preset.Enum, want)
	}
	if preset.Default != "" {
		t.Fatalf("the schema default is %q, want empty (seed nothing)", preset.Default)
	}
	if preset.Description == "" {
		t.Fatal("the schema has no description for the preset")
	}
}

// The chart renders the list box derived into the settings: the file must carry exactly
// that list, masked and trimmed.
func TestSeedTakesTheLoginSkipList(t *testing.T) {
	dir := t.TempDir()
	mustSeed(t, dir, map[string]any{"authBypass": []string{" 10.244.0.0/24", "fd00:10:244::/64 "}})
	data := readConf(t, dir)
	want := "10.244.0.0/24, fd00:10:244::/64"
	if v, ok := Parse(data).Get("WebUI", "AuthSubnetWhitelist"); !ok || v != want {
		t.Fatalf("AuthSubnetWhitelist = %q (present %v), want %q:\n%s", v, ok, want, data)
	}
}

// A malformed entry is refused before the file is written: qBittorrent would otherwise run
// with a list that trusts nothing the chart meant to trust.
func TestSeedRefusesAMalformedLoginSkipList(t *testing.T) {
	dir := t.TempDir()
	if err := runSeed(t, dir, map[string]any{"authBypass": []string{"10.244.0.0"}}); err == nil {
		t.Fatal("a malformed login-skip list was accepted")
	}
	if _, err := os.Stat(confPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("a refused run wrote %s (stat: %v)", confPath(dir), err)
	}
}

func TestSeedNeedsTheUsernamePortAndPassword(t *testing.T) {
	for name, extra := range map[string]map[string]any{
		"username": {"username": nil},
		"port":     {"port": 0},
		"password": {"passwordFile": ""},
	} {
		if err := runSeed(t, t.TempDir(), extra); err == nil {
			t.Errorf("a run with no %s was accepted", name)
		}
	}
}
