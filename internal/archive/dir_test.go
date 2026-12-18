package archive

// dir_test.go proves an archive opened into a directory is a snapshot apply can
// take, a plan edited inside the packed archive names the hand edit and the
// unpacked-directory escape hatch, and Pack writes the directory back as one
// archive with the manifest last.

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestOpenUnpacksTheManifest(t *testing.T) {
	path := validArchive(t)
	dir := filepath.Join(t.TempDir(), "unpacked")
	if _, err := Open(path, dir); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ManifestName)); err != nil {
		t.Errorf("the unpacked directory holds no %s: %v", ManifestName, err)
	}
}

func TestOpenRefusesAPlanEditedInsideTheArchiveNamingTheEscapeHatch(t *testing.T) {
	dir := craftEntry{name: "config", typeflag: tar.TypeDir, mode: 0o755}
	file := craftEntry{name: "config/settings", typeflag: tar.TypeReg, mode: 0o600, data: []byte("x")}
	plan := craftEntry{name: PlanName, typeflag: tar.TypeReg, mode: 0o600, data: []byte("version: 2\n")}
	m := manifestOf(dir, file, plan)
	edited := plan
	edited.data = []byte("version: 2\n# edited by hand\n")
	path := craft(t, []craftEntry{dir, file, edited}, &m, false)
	_, err := Open(path, filepath.Join(t.TempDir(), "unpacked"))
	if err == nil {
		t.Fatal("Open accepted a plan that no longer matches its manifest")
	}
	for _, want := range []string{"To apply an edited plan", "pass the directory"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal = %q, want it to name %q", err, want)
		}
	}
}

func unpackMigration(t *testing.T) string {
	t.Helper()
	archivePath, _ := migrationArchive(t)
	dir := filepath.Join(t.TempDir(), "unpacked")
	if _, err := Open(archivePath, dir); err != nil {
		t.Fatalf("unpack: %v", err)
	}
	return dir
}

func tarHeaders(t *testing.T, archivePath string) []*tar.Header {
	t.Helper()
	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	var out []*tar.Header
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, hdr)
	}
}

func TestPackWritesTheManifestOrderAndEditedPlan(t *testing.T) {
	dir := unpackMigration(t)
	before, err := ReadDirManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	edited := []byte("version: 2\n# edited by hand\n")
	if err := os.WriteFile(filepath.Join(dir, PlanName), edited, 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "packed.tar.gz")
	if err := Pack(dir, out, func(name string) bool { return name == PlanName }); err != nil {
		t.Fatalf("Pack: %v", err)
	}
	hdrs := tarHeaders(t, out)
	var names []string
	for _, h := range hdrs {
		names = append(names, path.Clean(h.Name))
	}
	want := append(before.names(), ManifestName)
	if !reflect.DeepEqual(names, want) {
		t.Errorf("packed entries =\n  %v\nwant\n  %v", names, want)
	}
	if len(hdrs) == 0 || path.Clean(hdrs[len(hdrs)-1].Name) != ManifestName {
		t.Fatalf("the packed archive does not end with %s", ManifestName)
	}
	m, err := Read(out)
	if err != nil {
		t.Fatalf("Read(packed): %v", err)
	}
	e := m.lookup(PlanName)
	if e == nil || e.Size != int64(len(edited)) || e.SHA256 != digest(edited) {
		t.Errorf("packed plan entry = %+v, want the edited bytes' size and sha256", e)
	}
	if old := before.lookup(PlanName); old == nil || e.Mode != old.Mode {
		t.Errorf("packed plan mode = %q, want the manifest's %q", e.Mode, old.Mode)
	}
	for _, h := range hdrs {
		if path.Clean(h.Name) == PlanName && h.Mode&0o7777 != 0o600 {
			t.Errorf("packed plan header mode = %04o, want the manifest's 0600", h.Mode&0o7777)
		}
	}
	if _, err := Verify(out, nil); err != nil {
		t.Fatalf("Verify(packed): %v", err)
	}
	opened := filepath.Join(t.TempDir(), "opened")
	if _, err := Open(out, opened); err != nil {
		t.Fatalf("Open(packed): %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(opened, PlanName))
	if err != nil || string(raw) != string(edited) {
		t.Errorf("opened plan = %q (%v), want the edited plan", raw, err)
	}
}

func TestPackRefusesAnExtraEntry(t *testing.T) {
	dir := unpackMigration(t)
	const name = "config/qbittorrent/extra.txt"
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte("extra\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "packed.tar.gz")
	err := Pack(dir, out, nil)
	if err == nil {
		t.Fatal("Pack accepted an entry the manifest does not name")
	}
	for _, want := range []string{dir, name, "not in the snapshot"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal = %q, want it to name %q", err, want)
		}
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused Pack left %s behind", out)
	}
}

func TestPackRefusesAMissingEntry(t *testing.T) {
	dir := unpackMigration(t)
	const name = "config/qbittorrent/qBittorrent/qBittorrent.conf"
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(name))); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "packed.tar.gz")
	err := Pack(dir, out, nil)
	if err == nil {
		t.Fatal("Pack accepted a directory missing an entry its manifest names")
	}
	for _, want := range []string{dir, name, "is missing"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal = %q, want it to name %q", err, want)
		}
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused Pack left %s behind", out)
	}
}

func TestPackWritesASymlinkWithoutFollowingIt(t *testing.T) {
	dir := unpackMigration(t)
	out := filepath.Join(t.TempDir(), "packed.tar.gz")
	if err := Pack(dir, out, nil); err != nil {
		t.Fatalf("Pack: %v", err)
	}
	const linkName = "config/qbittorrent/qBittorrent/relative-link"
	found := false
	for _, h := range tarHeaders(t, out) {
		name := path.Clean(h.Name)
		if name == linkName {
			found = true
			if h.Typeflag != tar.TypeSymlink || h.Linkname != "qBittorrent.conf" || h.Size != 0 {
				t.Errorf("%s header = type %v link %q size %d, want a link to qBittorrent.conf",
					name, h.Typeflag, h.Linkname, h.Size)
			}
		}
		if strings.HasPrefix(name, linkName+"/") {
			t.Errorf("Pack followed the link: it wrote %s", name)
		}
	}
	if !found {
		t.Errorf("packed archive holds no header for %s", linkName)
	}
	if _, err := Verify(out, nil); err != nil {
		t.Fatalf("Verify(packed): %v", err)
	}
}
