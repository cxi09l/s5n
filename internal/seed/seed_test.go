package seed

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func set(body string) func([]byte) ([]byte, bool, error) {
	return func(existing []byte) ([]byte, bool, error) {
		if string(existing) == body {
			return existing, false, nil
		}
		return []byte(body), true, nil
	}
}

func run(t *testing.T, roots Roots, files ...File) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := Run("app", roots, files, &out)
	return out.String(), err
}

func TestADirectoryIsCreatedOnceAtItsMode(t *testing.T) {
	dir := t.TempDir()
	roots := Roots{Config: dir}
	f := File{Name: "rutorrent/users", Dir: true, Mode: 0o750}
	if out, err := run(t, roots, f); err != nil || out != "app: wrote rutorrent/users\n" {
		t.Fatalf("out %q err %v", out, err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "rutorrent", "users")); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o750 {
		t.Fatalf("stat %v %v", fi, err)
	}
	if out, _ := run(t, roots, f); out != "app: rutorrent/users unchanged\n" {
		t.Fatalf("second run: %q", out)
	}
}

func TestAFileWhereADirectoryBelongsIsRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sessions"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, Roots{Config: dir}, File{Name: "sessions", Dir: true, Mode: 0o750}); err == nil {
		t.Fatal("a file accepted as a directory")
	}
}

func TestAFileUnderAnotherRoot(t *testing.T) {
	conf, srv := t.TempDir(), t.TempDir()
	f := File{Root: "srv", Name: "conf/config.local.php", Mode: 0o640, Seal: set("<?php\n")}
	out, err := run(t, Roots{Config: conf, "srv": srv}, f)
	if err != nil || out != "app: wrote srv:conf/config.local.php\n" {
		t.Fatalf("out %q err %v", out, err)
	}
	if b, _ := os.ReadFile(filepath.Join(srv, "conf", "config.local.php")); string(b) != "<?php\n" {
		t.Fatalf("got %q", b)
	}
}

func TestARootNotGivenRefusesTheWholeRun(t *testing.T) {
	conf := t.TempDir()
	_, err := run(t, Roots{Config: conf},
		File{Name: "a", Mode: 0o600, Seal: set("a")},
		File{Root: "srv", Name: "b", Mode: 0o600, Seal: set("b")})
	if err == nil || !strings.Contains(err.Error(), "no srv root") {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(filepath.Join(conf, "a")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused run wrote the first file")
	}
}

func TestOnceLeavesAPersonsFileAndSeedsAnEmptyOne(t *testing.T) {
	dir := t.TempDir()
	f := File{Name: "rtorrent.rc", Mode: 0o600, Once: true, Seal: set("seeded\n")}
	if err := os.WriteFile(filepath.Join(dir, "rtorrent.rc"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, Roots{Config: dir}, f); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "rtorrent.rc")); string(b) != "seeded\n" {
		t.Fatalf("an empty file was not seeded: %q", b)
	}
	if err := os.WriteFile(filepath.Join(dir, "rtorrent.rc"), []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, Roots{Config: dir}, f); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "rtorrent.rc")); string(b) != "mine\n" {
		t.Fatalf("a person's file was rewritten: %q", b)
	}
}

// A seal with nothing to write for a missing file (a preset not chosen) creates nothing.
func TestNothingToWriteCreatesNothing(t *testing.T) {
	dir := t.TempDir()
	none := func([]byte) ([]byte, bool, error) { return nil, false, nil }
	out, err := run(t, Roots{Config: dir}, File{Name: "session-settings.json", Mode: 0o600, Seal: none})
	if err != nil || out != "app: session-settings.json unchanged\n" {
		t.Fatalf("out %q err %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "session-settings.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("an unchanged seal created the file")
	}
}

func TestAFileNeedsAModeAndAPath(t *testing.T) {
	dir := t.TempDir()
	for name, f := range map[string]File{
		"no mode":  {Name: "a", Seal: set("a")},
		"no seal":  {Name: "a", Mode: 0o600},
		"escape":   {Name: "../a", Mode: 0o600, Seal: set("a")},
		"absolute": {Name: "/etc/a", Mode: 0o600, Seal: set("a")},
		"dir+seal": {Name: "a", Mode: 0o750, Dir: true, Seal: set("a")},
	} {
		if _, err := run(t, Roots{Config: dir}, f); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestSecretHidesItsValue(t *testing.T) {
	p := filepath.Join(t.TempDir(), "k")
	if err := os.WriteFile(p, []byte("hunter2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var s Secret
	if err := s.UnmarshalJSON([]byte(`"` + p + `"`)); err != nil || s.Value() != "hunter2" {
		t.Fatalf("value %q err %v", s.Value(), err)
	}
	for _, f := range []string{"%v", "%s", "%+v", "%#v"} {
		if got := fmt.Sprintf(f, s); strings.Contains(got, "hunter2") {
			t.Errorf("%s printed the value: %s", f, got)
		}
	}
	var empty Secret
	if err := empty.UnmarshalJSON([]byte(`""`)); err != nil || empty.Set() {
		t.Fatalf("an empty path is no secret: %v %v", empty.Set(), err)
	}
}

func TestCopyFromSeedsOnceFromAnotherRoot(t *testing.T) {
	conf, srv := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(srv, "conf"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srv, "conf", "plugins.ini"), []byte("[default]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	roots := Roots{Config: conf, "srv": srv}
	f := File{Name: "users/liara/plugins.ini", Mode: 0o640, Once: true, CopyFrom: &Source{Root: "srv", Name: "conf/plugins.ini"}}
	if _, err := run(t, roots, f); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(conf, "users", "liara", "plugins.ini")
	if b, _ := os.ReadFile(dest); string(b) != "[default]\n" {
		t.Fatalf("got %q", b)
	}
	if err := os.WriteFile(dest, []byte("mine\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, roots, f); err != nil || !strings.Contains(out, "unchanged") {
		t.Fatalf("out %q err %v", out, err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "mine\n" {
		t.Fatalf("a person's copy was replaced: %q", b)
	}
}

func TestCopyFromRefusesALinkedSource(t *testing.T) {
	conf, srv, outside := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(srv, "plugins.ini")); err != nil {
		t.Fatal(err)
	}
	f := File{Name: "plugins.ini", Mode: 0o640, Once: true, CopyFrom: &Source{Root: "srv", Name: "plugins.ini"}}
	if _, err := run(t, Roots{Config: conf, "srv": srv}, f); err == nil {
		t.Fatal("a linked source was copied")
	}
	bad := File{Name: "p", Mode: 0o640, CopyFrom: &Source{Root: "srv", Name: "plugins.ini"}}
	if _, err := run(t, Roots{Config: conf, "srv": srv}, bad); err == nil {
		t.Fatal("a copy without Once was accepted")
	}
}

func TestAnExistingFileIsRefusedWhenAbsentAndSealedWhenThere(t *testing.T) {
	dir := t.TempDir()
	f := File{Name: "nzbhydra.yml", Existing: true, Seal: set("sealed\n")}
	if _, err := run(t, Roots{Config: dir}, f); err == nil || !strings.Contains(err.Error(), "absent") {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "nzbhydra.yml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("an absent file was created")
	}
	if err := os.WriteFile(filepath.Join(dir, "nzbhydra.yml"), []byte("image default\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, Roots{Config: dir}, f); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(filepath.Join(dir, "nzbhydra.yml"))
	if b, _ := os.ReadFile(filepath.Join(dir, "nzbhydra.yml")); string(b) != "sealed\n" || fi.Mode().Perm() != 0o640 {
		t.Fatalf("got %q %o", b, fi.Mode().Perm())
	}
}
