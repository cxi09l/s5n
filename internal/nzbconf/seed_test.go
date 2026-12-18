package nzbconf

// seed_test.go drives the NZBGet init container: the pod's defaults step has already
// copied the image's template, and this step seals the paths, the login and the Arrs'
// categories into it as the app's user. What every seeder must do (a second run writes
// nothing, links, modes) is the seeders conformance table's.

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/seed"
)

// The keys the image's template carries that the chart does not own, chosen because a
// seal that rewrote the file would lose them.
const imageTemplate = `# Configuration file for NZBGet
MainDir=/config
DestDir=${MainDir}/completed
InterDir=${MainDir}/intermediate
WebDir=${AppDir}/webui
ControlIP=0.0.0.0
ControlPort=6789
ControlUsername=nzbget
ControlPassword=tegbzn6789
AuthorizedIP=127.0.0.1
WriteLog=none
Category1.Name=Movies
Category1.DestDir=
`

func runSeed(t *testing.T, dir string, in map[string]any) error {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	return App.Run(seed.Roots{seed.Config: dir}, raw, io.Discard)
}

var chartInput = map[string]any{
	"authorizedIp": []string{"10.244.0.0/16", "fd00::/64"},
	"mainDir":      "/config",
	"destDir":      "/data/downloads",
	"interDir":     "/data/downloads/incomplete",
	"categories":   []string{"movies", "tv", "4K/Movies"},
}

func TestSeedSealsItsKeys(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nzbget.conf"), []byte(imageTemplate), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runSeed(t, dir, chartInput); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(filepath.Join(dir, "nzbget.conf"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"MainDir=/config\n",
		"DestDir=/data/downloads\n",
		"InterDir=/data/downloads/incomplete\n",
		"AuthorizedIP=10.244.0.0/16,fd00::/64\n",
		"ControlUsername=\n",
		"ControlPassword=\n",
		"WebDir=${AppDir}/webui\n",
		"ControlPort=6789\n",
		// The Arr tests the name exactly, so the image's "Movies" takes its spelling.
		"Category1.Name=movies\n",
		"Category1.DestDir=movies\n",
		"Category2.Name=tv\n",
		"Category2.DestDir=tv\n",
		"Category3.Name=4K/Movies\n",
	} {
		if !strings.Contains(string(first), want) {
			t.Errorf("the file does not hold %q:\n%s", want, first)
		}
	}

}

// The defaults step copies the image's template before this runs, and a file invented
// here would serve no web UI.
func TestSeedRefusesAMissingFile(t *testing.T) {
	err := runSeed(t, t.TempDir(), chartInput)
	if err == nil {
		t.Fatal("a missing file was sealed")
	}
	if !strings.Contains(err.Error(), "image writes it first") {
		t.Errorf("error = %v, want the step that writes the template named", err)
	}
}

func TestSeedNeedsTheDirectories(t *testing.T) {
	if err := runSeed(t, t.TempDir(), map[string]any{"mainDir": "/config"}); err == nil {
		t.Fatal("a run with no download directories was accepted")
	}
}
