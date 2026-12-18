package bundle

// dir_test.go proves an unpacked snapshot directory is packed and opened the
// way the file is: same plan, configs and staging, an edited plan accepted,
// drift refused, links kept inside the tree, and the packed size checked.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/swizzin/s5n/internal/archive"
	"github.com/swizzin/s5n/internal/safefs"
)

// packUnpacked packs an unpacked snapshot directory as apply's open does and
// returns the temporary archive.
func packUnpacked(t *testing.T, unpacked string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "packed.tar.gz")
	if err := archive.Pack(unpacked, out, func(name string) bool { return name == archive.PlanName }); err != nil {
		t.Fatalf("Pack: %v", err)
	}
	return out
}

// unpackedSnapshot writes one final snapshot and unpacks it into a directory.
func unpackedSnapshot(t *testing.T) (path, unpacked string) {
	t.Helper()
	dir := t.TempDir()
	path = filepath.Join(dir, FileName(archive.ModeFinal, time.Now()))
	if _, err := Write(path, Snapshot{
		Mode:   archive.ModeFinal,
		Plan:   []byte(testPlan),
		Report: []byte(testReport),
		Source: map[string][]byte{"deployment-media-sonarr.json": []byte("{}\n")},
		Configs: []Config{
			{Instance: "sonarr", Dir: tree(t)},
		},
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	unpacked = filepath.Join(dir, "unpacked")
	if _, err := archive.Open(path, unpacked); err != nil {
		t.Fatalf("unpack: %v", err)
	}
	return path, unpacked
}

func TestOpenTakesAnUnpackedDirectory(t *testing.T) {
	path, unpacked := unpackedSnapshot(t)
	packed := packUnpacked(t, unpacked)
	fromFile, err := Open(path, filepath.Join(t.TempDir(), "open"), nil, nil)
	if err != nil {
		t.Fatalf("Open(file): %v", err)
	}
	fromDir, err := Open(packed, filepath.Join(t.TempDir(), "open"), nil, nil)
	if err != nil {
		t.Fatalf("Open(directory): %v", err)
	}
	if fromDir.Path != packed {
		t.Errorf("Path = %q, want the archive %q", fromDir.Path, packed)
	}
	if fromDir.Mode != fromFile.Mode || fromDir.Box != fromFile.Box || !fromDir.Taken.Equal(fromFile.Taken) {
		t.Errorf("directory opened as mode %q box %q taken %s, want the file's %q %q %s",
			fromDir.Mode, fromDir.Box, fromDir.Taken, fromFile.Mode, fromFile.Box, fromFile.Taken)
	}
	if string(fromDir.Plan) != string(fromFile.Plan) {
		t.Errorf("directory plan = %q, want the file's", fromDir.Plan)
	}
	if string(fromDir.Report) != string(fromFile.Report) {
		t.Errorf("directory report = %q, want the file's", fromDir.Report)
	}
	if _, ok := fromDir.Source["deployment-media-sonarr.json"]; !ok {
		t.Errorf("directory sources = %v, want the manifests the file carries", fromDir.Source)
	}
	for name, want := range map[string]string{
		"config.xml":                        "<Config/>\n",
		filepath.Join("logs", "sonarr.txt"): "starting\n",
	} {
		got, err := os.ReadFile(filepath.Join(fromDir.Configs["sonarr"], name))
		if err != nil {
			t.Errorf("read %s from the opened directory: %v", name, err)
			continue
		}
		if string(got) != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestOpenUnpackedDirectoryAcceptsAnEditedPlan(t *testing.T) {
	_, unpacked := unpackedSnapshot(t)
	edited := []byte(testPlan + "# edited by hand\n")
	if err := os.WriteFile(filepath.Join(unpacked, archive.PlanName), edited, 0o644); err != nil {
		t.Fatal(err)
	}
	opened, err := Open(packUnpacked(t, unpacked), filepath.Join(t.TempDir(), "open"), nil, nil)
	if err != nil {
		t.Fatalf("Open(refused an edited plan in an unpacked directory: %v", err)
	}
	if string(opened.Plan) != string(edited) {
		t.Errorf("opened plan = %q, want the edited plan", opened.Plan)
	}
}

func TestOpenUnpackedDirectoryRefusesDriftNamingTheHandEdit(t *testing.T) {
	_, unpacked := unpackedSnapshot(t)
	changed := filepath.Join(unpacked, "config", "sonarr", "config.xml")
	if err := os.WriteFile(changed, []byte("<Config changed/>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Open(packUnpacked(t, unpacked), filepath.Join(t.TempDir(), "open"), nil, nil)
	if err == nil {
		t.Fatal("Open accepted a config that no longer matches the manifest")
	}
	for _, want := range []string{"config/sonarr/config.xml", "does not match its manifest", "changed or damaged"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal = %q, want it to name %q", err, want)
		}
	}
}

// addManifestEntry records one more entry in the unpacked directory's manifest.
func addManifestEntry(t *testing.T, unpacked, name string, e archive.Entry) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(unpacked, archive.ManifestName))
	if err != nil {
		t.Fatal(err)
	}
	var m archive.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m.Entries[name] = e
	out, err := json.MarshalIndent(&m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unpacked, archive.ManifestName), append(out, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOpenUnpackedDirectoryRefusesALinkOutOfTheTree(t *testing.T) {
	_, unpacked := unpackedSnapshot(t)
	const name = "config/sonarr/escape"
	target := "../../outside"
	if err := os.Symlink(target, filepath.Join(unpacked, filepath.FromSlash(name))); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(target))
	addManifestEntry(t, unpacked, name, archive.Entry{
		Size:   int64(len(target)),
		SHA256: hex.EncodeToString(sum[:]),
		Mode:   "0777",
	})
	out := filepath.Join(t.TempDir(), "packed.tar.gz")
	err := archive.Pack(unpacked, out, func(name string) bool { return name == archive.PlanName })
	if err == nil {
		t.Fatal("Pack accepted a link that leaves the tree")
	}
	for _, want := range []string{unpacked, name, "outside the config directory"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal = %q, want it to name %q", err, want)
		}
	}
}

func TestOpenUnpackedDirectoryNamesAMissingOrExtraPart(t *testing.T) {
	t.Run("manifest", func(t *testing.T) {
		_, unpacked := unpackedSnapshot(t)
		if err := os.Remove(filepath.Join(unpacked, archive.ManifestName)); err != nil {
			t.Fatal(err)
		}
		err := archive.Pack(unpacked, filepath.Join(t.TempDir(), "packed.tar.gz"), func(name string) bool { return name == archive.PlanName })
		if err == nil {
			t.Fatal("Pack accepted a directory with no manifest")
		}
		for _, want := range []string{unpacked, archive.ManifestName} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal = %q, want it to name %q", err, want)
			}
		}
	})
	t.Run("extra file", func(t *testing.T) {
		_, unpacked := unpackedSnapshot(t)
		extra := filepath.Join(unpacked, "config", "sonarr", "extra.txt")
		if err := os.WriteFile(extra, []byte("not in the manifest\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := archive.Pack(unpacked, filepath.Join(t.TempDir(), "packed.tar.gz"), func(name string) bool { return name == archive.PlanName })
		if err == nil {
			t.Fatal("Pack accepted a file the manifest does not name")
		}
		for _, want := range []string{unpacked, "config/sonarr/extra.txt", "not in the snapshot"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal = %q, want it to name %q", err, want)
			}
		}
	})
}

func TestStageWritesTheBulkFromAnUnpackedDirectory(t *testing.T) {
	path, _ := plexSnapshot(t)
	unpacked := filepath.Join(t.TempDir(), "unpacked")
	if _, err := archive.Open(path, unpacked); err != nil {
		t.Fatalf("unpack: %v", err)
	}
	opened, err := Open(packUnpacked(t, unpacked), filepath.Join(t.TempDir(), "open"), stateOnly, nil)
	if err != nil {
		t.Fatalf("Open(directory): %v", err)
	}
	if c := opened.Contents["plex"]; !c.Tree || c.Files == 0 || c.Bytes == 0 {
		t.Errorf("the unpacked snapshot's counts = %+v, want the whole tree", c)
	}
	base := t.TempDir()
	at, err := safefs.OpenAnchor(base)
	if err != nil {
		t.Fatal(err)
	}
	defer at.Close()
	staged, err := opened.Stage("plex", at, "plex", os.Geteuid(), os.Getegid())
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if staged.Files == 0 || staged.Bytes == 0 {
		t.Errorf("staged = %+v, want the tree written once", staged)
	}
	home := filepath.Join(base, "plex", "Library", "Application Support", "Plex Media Server")
	for _, carried := range []string{
		"Preferences.xml",
		"Metadata/Posters/poster.jpg",
		"Plug-in Support/Databases/com.plexapp.plugins.library.db",
	} {
		if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(carried))); err != nil {
			t.Errorf("the staged copy holds no %s: %v", carried, err)
		}
	}
	if _, err := os.Stat(filepath.Join(base, "plex", "Cache")); !os.IsNotExist(err) {
		t.Errorf("the staged copy holds Plex's Cache tree, which no snapshot carries: %v", err)
	}
}

func TestPackingTheUnpackedSnapshotIsTheManifestsNumbers(t *testing.T) {
	_, unpacked := unpackedSnapshot(t)
	m, err := archive.ReadDirManifest(unpacked)
	if err != nil {
		t.Fatalf("ReadDirManifest: %v", err)
	}
	var need int64
	for _, e := range m.Entries {
		need += e.Size
	}
	if need == 0 {
		t.Fatal("the manifest's entries are no bytes at all, so this test cannot say anything")
	}
	dir := t.TempDir()
	err = CheckRoomForPack(dir, m, fixedDisk{free: need - 1})
	if err == nil {
		t.Fatal("CheckRoomForPack accepted a filesystem one byte short")
	}
	for _, want := range []string{strconv.FormatInt(need, 10), dir} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q does not say %q", err, want)
		}
	}
	if err := CheckRoomForPack(dir, m, fixedDisk{free: need}); err != nil {
		t.Errorf("CheckRoomForPack with exactly the room it needs: %v", err)
	}
}
