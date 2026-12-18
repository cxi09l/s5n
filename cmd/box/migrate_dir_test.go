package main

// migrate_dir_test.go proves `box migrate apply` reads an unpacked snapshot
// directory the way it reads the snapshot file, including a plan edited by hand.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/swizzin/s5n/internal/archive"
	"github.com/swizzin/s5n/internal/migrate/bundle"
	"github.com/swizzin/s5n/internal/say"
)

func TestOpenSnapshotTakesAnUnpackedDirectory(t *testing.T) {
	dir := t.TempDir()
	planYAML := []byte(`version: 2
apps:
  qbittorrent:
    kind: kubernetes
    source: qbittorrent
    config: /srv/apps/qbittorrent
    paths: []
`)
	tree := filepath.Join(dir, "qbittorrent")
	if err := os.MkdirAll(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "qBittorrent.conf"), []byte("[BitTorrent]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, bundle.FileName(archive.ModeFinal, time.Now()))
	if _, err := bundle.Write(path, bundle.Snapshot{
		Mode:    archive.ModeFinal,
		Plan:    planYAML,
		Report:  []byte("plan: a read of the source\n"),
		Configs: []bundle.Config{{Instance: "qbittorrent", Dir: tree}},
	}); err != nil {
		t.Fatalf("write the snapshot: %v", err)
	}
	unpacked := filepath.Join(dir, "unpacked")
	if _, err := archive.Open(path, unpacked); err != nil {
		t.Fatalf("unpack the snapshot: %v", err)
	}
	edited := append([]byte("# edited by hand\n"), planYAML...)
	if err := os.WriteFile(filepath.Join(unpacked, archive.PlanName), edited, 0o600); err != nil {
		t.Fatal(err)
	}
	opened, cleanup, err := openSnapshot(unpacked, &say.Plain{})
	if err != nil {
		t.Fatalf("openSnapshot(directory): %v", err)
	}
	if opened.Path != unpacked {
		t.Errorf("opened.Path = %q, want the directory %q", opened.Path, unpacked)
	}
	if opened.Mode != archive.ModeFinal {
		t.Errorf("mode = %q, want %q", opened.Mode, archive.ModeFinal)
	}
	if string(opened.Plan) != string(edited) {
		t.Errorf("plan = %q, want the edited plan", opened.Plan)
	}
	cfg, ok := opened.Configs["qbittorrent"]
	if !ok {
		t.Fatalf("the opened directory holds no config for qbittorrent: %v", opened.Configs)
	}
	if _, err := os.Stat(filepath.Join(cfg, "qBittorrent.conf")); err != nil {
		t.Errorf("the opened config holds no qBittorrent.conf: %v", err)
	}
	work := filepath.Dir(opened.Dir)
	if _, err := os.Stat(filepath.Join(work, "snapshot.tar.gz")); err != nil {
		t.Errorf("the run kept no packed archive in its work directory: %v", err)
	}
	cleanup()
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Errorf("the work directory and its packed archive are still there: %v", err)
	}
}

func TestOpenSnapshotNamesTheUnpackedDirectoryOnDrift(t *testing.T) {
	dir := t.TempDir()
	planYAML := []byte(`version: 2
apps:
  qbittorrent:
    kind: kubernetes
    source: qbittorrent
    config: /srv/apps/qbittorrent
    paths: []
`)
	tree := filepath.Join(dir, "qbittorrent")
	if err := os.MkdirAll(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "qBittorrent.conf"), []byte("[BitTorrent]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, bundle.FileName(archive.ModeFinal, time.Now()))
	if _, err := bundle.Write(path, bundle.Snapshot{
		Mode:    archive.ModeFinal,
		Plan:    planYAML,
		Configs: []bundle.Config{{Instance: "qbittorrent", Dir: tree}},
	}); err != nil {
		t.Fatalf("write the snapshot: %v", err)
	}
	unpacked := filepath.Join(dir, "unpacked")
	if _, err := archive.Open(path, unpacked); err != nil {
		t.Fatalf("unpack the snapshot: %v", err)
	}
	changed := filepath.Join(unpacked, "config", "qbittorrent", "qBittorrent.conf")
	if err := os.WriteFile(changed, []byte("[BitTorrent]\nchanged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, cleanup, err := openSnapshot(unpacked, &say.Plain{})
	cleanup()
	if err == nil {
		t.Fatal("openSnapshot accepted a directory whose config changed")
	}
	for _, want := range []string{unpacked, "config/qbittorrent/qBittorrent.conf", "does not match its manifest", "changed or damaged"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal = %q, want it to name %q", err, want)
		}
	}
}

func TestOpenSnapshotNamesTheDirectoryWhenTheManifestListsNoPlan(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, bundle.FileName(archive.ModeFinal, time.Now()))
	if _, err := bundle.Write(path, bundle.Snapshot{
		Mode:   archive.ModeFinal,
		Plan:   []byte("version: 2\napps: {}\n"),
		Report: []byte("plan: a read of the source\n"),
	}); err != nil {
		t.Fatalf("write the snapshot: %v", err)
	}
	unpacked := filepath.Join(dir, "unpacked")
	if _, err := archive.Open(path, unpacked); err != nil {
		t.Fatalf("unpack the snapshot: %v", err)
	}
	manifest := filepath.Join(unpacked, archive.ManifestName)
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	delete(m["entries"].(map[string]any), archive.PlanName)
	raw, err = json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(unpacked, archive.PlanName)); err != nil {
		t.Fatal(err)
	}
	_, cleanup, err := openSnapshot(unpacked, &say.Plain{})
	cleanup()
	if err == nil {
		t.Fatal("openSnapshot took a directory whose manifest lists no plan.yaml")
	}
	if !strings.HasPrefix(err.Error(), unpacked+":") || strings.Contains(err.Error(), "snapshot.tar.gz") {
		t.Errorf("err = %q, want it to name %s and not the packed archive", err, unpacked)
	}
}
