package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/swizzin/s5n/internal/archive"
	"github.com/swizzin/s5n/internal/migrate/bundle"
	"github.com/swizzin/s5n/internal/migrate/discover"
	"github.com/swizzin/s5n/internal/migrate/plan"
)

func TestWriteSnapshotPreservesMultiEntryModes(t *testing.T) {
	root := t.TempDir()
	writeTreeSnapshotFile(t, root, "home/alice/.config/qBittorrent/qBittorrent.conf", "[BitTorrent]\nSession\\DefaultSavePath=/downloads\n\n[WebUI]\nPort=8080\n")
	writeTreeSnapshotFile(t, root, "home/alice/.rtorrent.rc", "directory.default.set = /home/alice/torrents\n")
	writeTreeSnapshotFile(t, root, "home/alice/.sessions/a.session", "session")
	if err := os.Chmod(filepath.Join(root, "home/alice/.config/qBittorrent"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "home/alice/.config/qBittorrent/qBittorrent.conf"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "home/alice/.rtorrent.rc"), 0o755); err != nil {
		t.Fatal(err)
	}
	read, _ := treeRead(t)
	if err := encodeRead(&read); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "final.tar.gz")
	o := discoverOptions{Root: root, Box: testChartVersion}
	if _, err := writeSnapshot(path, archive.ModeFinal, o, read, nil); err != nil {
		t.Fatalf("writeSnapshot: %v", err)
	}
	opened, err := bundle.Open(path, filepath.Join(t.TempDir(), "open"), nil, nil)
	if err != nil {
		t.Fatalf("bundle.Open: %v", err)
	}
	config := opened.Configs["qbittorrent"]
	for rel, want := range map[string]fs.FileMode{
		".rtorrent.rc":                 0o755,
		"qBittorrent":                  0o700,
		"qBittorrent/qBittorrent.conf": 0o640,
	} {
		info, err := os.Lstat(filepath.Join(config, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("stat %s: %v", rel, err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("snapshot mode of %s = %04o, want source mode %04o", rel, got, want)
		}
	}
}

func multiEntryMediaRead(t *testing.T) migrationRead {
	t.Helper()
	p, err := plan.Parse([]byte(`version: 3
apps:
  jellyfin:
    kind: swizzin
    source: jellyfin
    config: /etc/jellyfin
    ports: [8096]
    paths: []
`))
	if err != nil {
		t.Fatalf("parse plan: %v", err)
	}
	tree := discover.ConfigTree{Visible: "/config", Entries: []discover.ConfigEntry{
		{From: "/etc/jellyfin", To: "config", Dir: true},
		{From: "/var/lib/jellyfin", To: "data", Dir: true},
	}}
	return migrationRead{
		plan: p,
		inventory: discover.Inventory{Apps: []discover.App{{
			Name: "jellyfin", Catalog: "jellyfin", Source: "jellyfin",
			Kind: plan.Swizzin, Config: tree,
		}}},
	}
}

func TestDecideSnapshotCarryHandlesMultiEntryMediaTree(t *testing.T) {
	for _, tt := range []struct {
		name    string
		mode    archive.Mode
		minimal bool
		want    string
	}{
		{"survey", archive.ModeSurvey, false, plan.CarryFull},
		{"rehearsal", archive.ModeRehearsal, false, plan.CarryMinimal},
		{"minimal", archive.ModeFinal, true, plan.CarryMinimal},
	} {
		t.Run(tt.name, func(t *testing.T) {
			read := multiEntryMediaRead(t)
			o := discoverOptions{
				Root: t.TempDir(), Minimal: tt.minimal,
				CarrySize: func(string, string) (int64, error) {
					t.Error("a state-only carry sized the tree")
					return 0, nil
				},
			}
			if _, err := decideSnapshotCarry(&read, o, "/snapshots/read.tar.gz", tt.mode); err != nil {
				t.Fatalf("decideSnapshotCarry: %v", err)
			}
			if got := read.plan.Apps["jellyfin"].Carry; got != tt.want {
				t.Errorf("carry = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDecideSnapshotCarrySizesAMaterializedMultiEntryTree(t *testing.T) {
	root := t.TempDir()
	writeTreeSnapshotFile(t, root, "etc/jellyfin/network.xml", "<NetworkConfiguration/>\n")
	writeTreeSnapshotFile(t, root, "var/lib/jellyfin/jellyfin.db", "db")
	read := multiEntryMediaRead(t)
	out := filepath.Join(t.TempDir(), "final.tar.gz")
	sized := false
	o := discoverOptions{
		Root:   root,
		Work:   t.TempDir(),
		HostID: hostID,
		Out:    out,
		Disk:   fakeDisk{free: map[string]int64{filepath.Dir(out): 60 << 30}},
		CarrySize: func(name, dir string) (int64, error) {
			sized = true
			if _, err := os.Stat(filepath.Join(dir, "data", "jellyfin.db")); err != nil {
				t.Errorf("carry size saw no materialized database in %s: %v", dir, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "config", "network.xml")); err != nil {
				t.Errorf("carry size saw no materialized config in %s: %v", dir, err)
			}
			return 40 << 30, nil
		},
	}
	if _, err := decideSnapshotCarry(&read, o, out, archive.ModeFinal); err != nil {
		t.Fatalf("decideSnapshotCarry: %v", err)
	}
	if !sized {
		t.Error("a full multi-entry carry was not sized")
	}
	app := read.plan.Apps["jellyfin"]
	if app.Carry != plan.CarryFull || app.Bulk != nil {
		t.Errorf("carry = %q, bulk = %+v; want full carry in the snapshot, no single-dir reference", app.Carry, app.Bulk)
	}
}
