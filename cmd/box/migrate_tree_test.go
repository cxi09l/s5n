package main

// migrate_tree_test.go proves the settle and snapshot paths read an app's config
// through the observation's ConfigTree: a multi-entry tree is normalized into the
// snapshot layout, the source is never written, and cmd's settle input carries the
// same tree rather than re-deriving a path from plan.Config.

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/archive"
	"github.com/swizzin/s5n/internal/migrate/apply"
	"github.com/swizzin/s5n/internal/migrate/bundle"
	"github.com/swizzin/s5n/internal/migrate/discover"
	"github.com/swizzin/s5n/internal/migrate/plan"
)

func writeTreeSnapshotFile(t *testing.T, root, rel, body string) {
	t.Helper()
	at := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
}

func fingerprintTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = fmt.Sprintf("%x", sha256.Sum256(raw))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func treeRead(t *testing.T) (migrationRead, discover.ConfigTree) {
	t.Helper()
	tree := discover.ConfigTree{Visible: "/config", Entries: []discover.ConfigEntry{
		{From: "/home/alice/.config/qBittorrent", To: "qBittorrent", Dir: true},
		{From: "/home/alice/.rtorrent.rc", To: ".rtorrent.rc", Dir: false},
		{From: "/home/alice/.sessions", To: ".sessions", Dir: true},
	}}
	p, err := plan.Parse([]byte(`version: 3
apps:
  qbittorrent:
    kind: kubernetes
    source: qbittorrent
    config: /srv/apps/qbittorrent
    ports: [8080]
    paths: []
`))
	if err != nil {
		t.Fatalf("parse plan: %v", err)
	}
	return migrationRead{
		plan: p,
		inventory: discover.Inventory{Apps: []discover.App{{
			Name: "qbittorrent", Catalog: "qbittorrent", Source: "qbittorrent",
			Kind: plan.Kubernetes, Config: tree,
		}}},
		text: "plan: the read\n",
	}, tree
}

func TestWriteSnapshotNormalizesAMultiEntryConfigTree(t *testing.T) {
	root := t.TempDir()
	writeTreeSnapshotFile(t, root, "home/alice/.config/qBittorrent/qBittorrent.conf", "[BitTorrent]\nSession\\DefaultSavePath=/downloads\n\n[WebUI]\nPort=8080\n")
	writeTreeSnapshotFile(t, root, "home/alice/.config/qBittorrent/rss/download_rules.json", "{}\n")
	writeTreeSnapshotFile(t, root, "home/alice/.rtorrent.rc", "directory.default.set = /home/alice/torrents\n")
	writeTreeSnapshotFile(t, root, "home/alice/.sessions/a.session", "session")
	// A file outside the declared entries is not carried.
	writeTreeSnapshotFile(t, root, "home/alice/private.txt", "not part of the config tree\n")
	before := fingerprintTree(t, root)

	read, _ := treeRead(t)
	if err := encodeRead(&read); err != nil {
		t.Fatalf("encode the read: %v", err)
	}
	path := filepath.Join(t.TempDir(), "final.tar.gz")
	o := discoverOptions{Root: root, Box: testChartVersion}
	if _, err := writeSnapshot(path, archive.ModeFinal, o, read, nil); err != nil {
		t.Fatalf("write the snapshot: %v", err)
	}
	opened, err := bundle.Open(path, filepath.Join(t.TempDir(), "open"), nil, nil)
	if err != nil {
		t.Fatalf("open the snapshot: %v", err)
	}
	config := opened.Configs["qbittorrent"]
	var got []string
	err = filepath.WalkDir(config, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(config, p)
		if err != nil {
			return err
		}
		got = append(got, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	want := []string{
		".rtorrent.rc",
		".sessions/a.session",
		"qBittorrent/qBittorrent.conf",
		"qBittorrent/rss/download_rules.json",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("snapshot config files = %v, want the normalized layout %v", got, want)
	}
	raw, err := os.ReadFile(filepath.Join(config, "qBittorrent", "qBittorrent.conf"))
	if err != nil || !strings.Contains(string(raw), "Port=8080") {
		t.Errorf("snapshot qBittorrent.conf = %q, %v", raw, err)
	}
	if after := fingerprintTree(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("the snapshot wrote the source tree:\nbefore %v\nafter  %v", before, after)
	}
}

func TestSettleInputUsesTheObservationsConfigTree(t *testing.T) {
	root := t.TempDir()
	writeTreeSnapshotFile(t, root, "home/alice/.config/qBittorrent/qBittorrent.conf", "[BitTorrent]\nSession\\DefaultSavePath=/downloads\n\n[WebUI]\nPort=8080\n")
	writeTreeSnapshotFile(t, root, "home/alice/.rtorrent.rc", "directory.default.set = /home/alice/torrents\n")
	read, tree := treeRead(t)
	read.chart = chartWithVariants(t)
	in, err := settleInput(&read, root, t.TempDir())
	if err != nil {
		t.Fatalf("settleInput: %v", err)
	}
	got, ok := in.Configs("qbittorrent")
	if !ok || !reflect.DeepEqual(got, tree) {
		t.Fatalf("SettleInput.Configs(qbittorrent) = %#v, %v; want the observation tree", got, ok)
	}
	if host, ok := in.Host.(discover.HostConfig); !ok || host.Root != root {
		t.Fatalf("SettleInput.Host = %#v, want HostConfig{Root: %q}", in.Host, root)
	}
	settled, _, err := apply.Settle(context.Background(), read.plan, in)
	if err != nil {
		t.Fatalf("Settle through the observation tree: %v", err)
	}
	if settled == nil {
		t.Fatal("Settle returned no plan")
	}
}
