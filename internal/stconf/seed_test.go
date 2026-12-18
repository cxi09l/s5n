package stconf

// seed_test.go drives Syncthing's init container: the chart's listen addresses and GUI
// address reach config.xml before the app reads it, the directory a new folder starts
// in exists, and the app's own identity and options survive. What every seeder must do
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

func runSeed(t *testing.T, dir string, extra map[string]any) error {
	t.Helper()
	conf := filepath.Join(dir, "config")
	data := filepath.Join(dir, "data")
	for _, d := range []string{conf, data} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	settings := map[string]any{
		"guiPort":  8384,
		"syncPort": 32437,
		"folder":   "/data/sync",
	}
	for k, v := range extra {
		settings[k] = v
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return App.Run(seed.Roots{seed.Config: conf, "data": data}, raw, io.Discard)
}

func TestSeedWritesTheSettingsAndMakesTheFolder(t *testing.T) {
	dir := t.TempDir()
	if err := runSeed(t, dir, nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "config", "config.xml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<listenAddress>tcp://:32437</listenAddress>",
		"<listenAddress>quic://:32437</listenAddress>",
		"<address>0.0.0.0:8384</address>",
		`path="/data/sync"`,
	} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("the config has no %s:\n%s", want, data)
		}
	}
	if info, err := os.Stat(filepath.Join(dir, "data", "sync")); err != nil || !info.IsDir() {
		t.Fatalf("the folder a new one starts in was not made: %v", err)
	}
}

// The app's own config is not this step's to empty: a config.xml an earlier run of
// Syncthing wrote keeps its device identity and its own options.
func TestSeedKeepsWhatTheAppWrote(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "config", "config.xml")
	if err := os.MkdirAll(filepath.Dir(conf), 0o750); err != nil {
		t.Fatal(err)
	}
	existing := `<configuration version="52">
    <device id="AAAAAAA-BBBBBBB-CCCCCCC-DDDDDDD-EEEEEEE-FFFFFFF-GGGGGGG-HHHHHHH" name="box"></device>
    <gui enabled="false"><address>127.0.0.1:8384</address></gui>
    <options><listenAddress>default</listenAddress></options>
</configuration>
`
	if err := os.WriteFile(conf, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSeed(t, dir, nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `id="AAAAAAA-BBBBBBB-CCCCCCC-DDDDDDD-EEEEEEE-FFFFFFF-GGGGGGG-HHHHHHH"`) {
		t.Fatalf("the device identity was dropped:\n%s", data)
	}
	if !strings.Contains(string(data), "<gui enabled=\"true\">") {
		t.Fatalf("the GUI is still disabled:\n%s", data)
	}
}

// The sync port is the node port, and a run that names none stops rather than writing a
// config the Service cannot reach.
func TestSeedNeedsTheSyncPort(t *testing.T) {
	dir := t.TempDir()
	err := runSeed(t, dir, map[string]any{"syncPort": 0})
	if err == nil {
		t.Fatal("a run with no sync port wrote a config")
	}
	if _, statErr := os.Stat(filepath.Join(dir, "config", "config.xml")); !os.IsNotExist(statErr) {
		t.Fatal("a refused run wrote the config anyway")
	}
}
