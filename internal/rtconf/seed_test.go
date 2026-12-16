package rtconf

// seed_test.go drives rTorrent's init container: the directories ruTorrent expects, the
// person's rc files seeded once, the chart-owned config.local.php and the first
// plugins.ini copied from the image's tree. What every seeder must do (a second run writes
// nothing, a refusal writes nothing, links, modes) is the seeders conformance table's.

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

func makeRoots(t *testing.T, dir string) seed.Roots {
	t.Helper()
	roots := seed.Roots{
		seed.Config: filepath.Join(dir, "config"),
		"srv":       filepath.Join(dir, "srv"),
	}
	for _, p := range roots {
		if err := os.MkdirAll(p, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	return roots
}

func settingsJSON(t *testing.T, settings map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func runSeed(t *testing.T, roots seed.Roots, settings map[string]any) error {
	t.Helper()
	return App.Run(roots, settingsJSON(t, settings), io.Discard)
}

func mustSeed(t *testing.T, roots seed.Roots, settings map[string]any) {
	t.Helper()
	if err := runSeed(t, roots, settings); err != nil {
		t.Fatalf("run: %v", err)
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

func TestSeedMakesTheDirsAndWritesTheChartOwnedFiles(t *testing.T) {
	dir := t.TempDir()
	roots := makeRoots(t, dir)
	conf, srv := roots[seed.Config], roots["srv"]

	var first bytes.Buffer
	if err := App.Run(roots, settingsJSON(t, nil), &first); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"sessions", "rutorrent/share", "rutorrent/tmp", "rutorrent/users"} {
		fi, err := os.Stat(filepath.Join(conf, filepath.FromSlash(name)))
		if err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o750 {
			t.Errorf("%s: stat %v %v, want a 0750 directory", name, fi, err)
		}
	}
	rc := filepath.Join(conf, "rtorrent.rc")
	if got := readFile(t, rc); got != RCTemplate {
		t.Fatalf("rtorrent.rc = %q, want the template", got)
	}
	if fi, err := os.Stat(rc); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("rtorrent.rc stat %v %v, want 0600", fi, err)
	}
	if _, err := os.Stat(filepath.Join(conf, "rtorrent.preset.rc")); !os.IsNotExist(err) {
		t.Fatalf("a run with no preset wrote rtorrent.preset.rc (stat: %v)", err)
	}
	php := filepath.Join(srv, "conf", "config.local.php")
	if got := readFile(t, php); got != LocalPHP {
		t.Fatalf("config.local.php = %q, want LocalPHP", got)
	}
	if fi, err := os.Stat(php); err != nil || fi.Mode().Perm() != 0o640 {
		t.Fatalf("config.local.php stat %v %v, want 0640", fi, err)
	}
	if !strings.Contains(first.String(), "wrote srv:conf/config.local.php") {
		t.Fatalf("first run did not report config.local.php: %s", first.String())
	}

	// The person's rc survives, and config.local.php is only rewritten when its bytes differ.
	if err := os.WriteFile(rc, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var second bytes.Buffer
	if err := App.Run(roots, settingsJSON(t, nil), &second); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, rc); got != "mine\n" {
		t.Fatalf("a person's rtorrent.rc was rewritten: %q", got)
	}
	if strings.Contains(second.String(), "wrote ") {
		t.Fatalf("a second run reported a write:\n%s", second.String())
	}
	if err := os.WriteFile(php, []byte("<?php // old\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	mustSeed(t, roots, nil)
	if got := readFile(t, php); got != LocalPHP {
		t.Fatalf("an old config.local.php was not replaced: %q", got)
	}
}

func TestSeedSeedsThePresetRCOnlyWhenThereIsNone(t *testing.T) {
	roots := makeRoots(t, t.TempDir())
	conf := roots[seed.Config]
	preset := filepath.Join(conf, "rtorrent.preset.rc")
	want, err := PresetRC("1g")
	if err != nil {
		t.Fatal(err)
	}
	mustSeed(t, roots, map[string]any{"preset": "1g"})
	if got := readFile(t, preset); got != string(want) {
		t.Fatalf("rtorrent.preset.rc = %q, want %q", got, want)
	}
	if fi, err := os.Stat(preset); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("rtorrent.preset.rc stat %v %v, want 0600", fi, err)
	}

	// A person's later edit, and a later preset, leave the seeded file alone.
	if err := os.WriteFile(preset, []byte("# mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustSeed(t, roots, map[string]any{"preset": "10g+"})
	if got := readFile(t, preset); got != "# mine\n" {
		t.Fatalf("a seeded rtorrent.preset.rc was rewritten: %q", got)
	}
}

func TestSeedCopiesAPersonsFirstPluginsOnlyWithALogin(t *testing.T) {
	dir := t.TempDir()
	roots := makeRoots(t, dir)
	conf, srv := roots[seed.Config], roots["srv"]
	if err := os.MkdirAll(filepath.Join(srv, "conf"), 0o750); err != nil {
		t.Fatal(err)
	}
	defaults := "[default]\n"
	if err := os.WriteFile(filepath.Join(srv, "conf", "plugins.ini"), []byte(defaults), 0o644); err != nil {
		t.Fatal(err)
	}

	mustSeed(t, roots, map[string]any{"login": "liara"})
	dest := filepath.Join(conf, "rutorrent", "users", "liara", "plugins.ini")
	if got := readFile(t, dest); got != defaults {
		t.Fatalf("plugins.ini = %q, want the image's default", got)
	}
	if fi, err := os.Stat(dest); err != nil || fi.Mode().Perm() != 0o640 {
		t.Fatalf("plugins.ini stat %v %v, want 0640", fi, err)
	}

	// A person's edit is kept on the next start.
	if err := os.WriteFile(dest, []byte("mine\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	mustSeed(t, roots, map[string]any{"login": "liara"})
	if got := readFile(t, dest); got != "mine\n" {
		t.Fatalf("a person's plugins.ini was rewritten: %q", got)
	}

	// Another account gets its own first copy; no login copies none and needs no source.
	mustSeed(t, roots, map[string]any{"login": "alice"})
	if got := readFile(t, filepath.Join(conf, "rutorrent", "users", "alice", "plugins.ini")); got != defaults {
		t.Fatalf("alice's plugins.ini = %q, want the default", got)
	}
	noLogin := makeRoots(t, t.TempDir())
	mustSeed(t, noLogin, nil)
	if _, err := os.Stat(filepath.Join(noLogin[seed.Config], "rutorrent", "users", "bob", "plugins.ini")); !os.IsNotExist(err) {
		t.Fatalf("a run with no login wrote a user's plugins.ini (stat: %v)", err)
	}
}

func TestSeedRefusesALoginThatIsNotOnePathSegment(t *testing.T) {
	for _, login := range []string{"../evil", "a/b", ".", ".."} {
		dir := t.TempDir()
		roots := makeRoots(t, dir)
		if err := runSeed(t, roots, map[string]any{"login": login}); err == nil {
			t.Errorf("login %q was accepted", login)
		}
		if _, err := os.Stat(filepath.Join(roots[seed.Config], "sessions")); !os.IsNotExist(err) {
			t.Errorf("login %q: a refused run wrote (stat: %v)", login, err)
		}
	}
}

func TestSeedRefusesAnUnknownPreset(t *testing.T) {
	roots := makeRoots(t, t.TempDir())
	err := runSeed(t, roots, map[string]any{"preset": "20g"})
	if err == nil {
		t.Fatal("an unknown preset was accepted")
	}
	for _, name := range Presets() {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the refusal names %q but not %q: %v", name, "20g", err)
		}
	}
	if _, statErr := os.Stat(filepath.Join(roots[seed.Config], "sessions")); !os.IsNotExist(statErr) {
		t.Fatalf("a refused run wrote (stat: %v)", statErr)
	}
}

func TestSeedRefusesAMissingImagePluginsIniWithoutWriting(t *testing.T) {
	roots := makeRoots(t, t.TempDir())
	if err := runSeed(t, roots, map[string]any{"login": "liara"}); err == nil {
		t.Fatal("a login with no source plugins.ini was accepted")
	}
	if _, err := os.Stat(filepath.Join(roots[seed.Config], "sessions")); !os.IsNotExist(err) {
		t.Fatalf("a refused run wrote (stat: %v)", err)
	}
}
