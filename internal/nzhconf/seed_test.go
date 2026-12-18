package nzhconf

// seed_test.go drives the NZBHydra2 init container: the chart owns the port, URL base,
// login type and update check in nzbhydra.yml, and nothing else in the file. What every
// seeder must do is the seeders conformance table's.

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/seed"
)

const imageConfig = `---
auth:
    authType: "FORM"
indexers:
    -   apiKey: "{OBF}2sBpQBXulFmc8c4kQTLQHw=="
        name: "Mock1"
main:
    apiKey: "{OBF}jno6/ulYBgtDfo1UTtw/fQ=="
    port: 8081
    updateCheckEnabled: true
    urlBase: "/old"
`

func runSeed(t *testing.T, dir string, in map[string]any) error {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	return App.Run(seed.Roots{seed.Config: dir}, raw, io.Discard)
}

func TestSeedOwnsTheChartsKeysAndNothingElse(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, Config)
	if err := os.WriteFile(conf, []byte(imageConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSeed(t, dir, map[string]any{"port": 5076, "basePath": "/nzbhydra2"}); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`    urlBase: "/nzbhydra2"`,
		`    port: 5076`,
		`    updateCheckEnabled: false`,
		`    authType: "NONE"`,
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("%s is not in the file:\n%s", want, out)
		}
	}
	for _, keep := range []string{
		`    apiKey: "{OBF}jno6/ulYBgtDfo1UTtw/fQ=="`,
		`    -   apiKey: "{OBF}2sBpQBXulFmc8c4kQTLQHw=="`,
		`        name: "Mock1"`,
	} {
		if !strings.Contains(string(out), keep) {
			t.Errorf("an operator's key is gone: %q\n%s", keep, out)
		}
	}
}

// The file is the app's whole config: the seeder cannot write it from nothing, and an
// empty one (a copy cut short) is refused too.
func TestSeedNeedsTheFileTheImageWrites(t *testing.T) {
	dir := t.TempDir()
	if err := runSeed(t, dir, map[string]any{"port": 5076, "basePath": "/nzbhydra2"}); err == nil {
		t.Fatal("the seeder invented a file")
	}
	if err := os.WriteFile(filepath.Join(dir, Config), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSeed(t, dir, map[string]any{"port": 5076, "basePath": "/nzbhydra2"}); err == nil {
		t.Fatal("an empty file was accepted")
	}
}

func TestSeedNeedsAPort(t *testing.T) {
	if err := runSeed(t, t.TempDir(), map[string]any{"basePath": "/nzbhydra2"}); err == nil {
		t.Fatal("the seeder ran without a port")
	}
}
