package discover

// source_test.go proves the P2 source seam: the neutral observation a Source
// returns, the Kubernetes adapter around the existing Cluster/Directory readers,
// and the ConfigTree view discovery, settle and snapshots share.

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/swizzin/s5n/internal/migrate/plan"
	"github.com/swizzin/s5n/internal/safefs"
)

func TestKubernetesAdapterObservesNeutralInventory(t *testing.T) {
	f := sourceInstall(t)
	f.node(t, "box-one")
	src := NewDirectory(f.manifests)
	if src.Kind() != plan.Kubernetes {
		t.Fatalf("Kind() = %q, want %q", src.Kind(), plan.Kubernetes)
	}
	inv, err := src.Observe(context.Background())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if inv.Host.Name != "box-one" {
		t.Errorf("Host.Name = %q, want the source node's name", inv.Host.Name)
	}
	app, ok := inv.App("sonarr")
	if !ok {
		t.Fatalf("Inventory.Apps = %#v, want sonarr", inv.Apps)
	}
	if app.Name != "sonarr" || app.Catalog != "sonarr" || app.Source != "sonarr" || app.Kind != plan.Kubernetes {
		t.Errorf("app identity = %+v", app)
	}
	if app.Image != "lscr.io/linuxserver/sonarr:4.0.14" {
		t.Errorf("app.Image = %q", app.Image)
	}
	if app.Config.Visible != "/config" {
		t.Errorf("app.Config.Visible = %q, want /config", app.Config.Visible)
	}
	if dir, ok := app.Config.IdentityDir(); !ok || dir != "/srv/apps/sonarr" {
		t.Errorf("app.Config.IdentityDir() = %q, %v; want /srv/apps/sonarr", dir, ok)
	}
	if len(app.Paths) == 0 || app.Paths[0] != (PathMap{Visible: "/config", Host: "/srv/apps/sonarr"}) {
		t.Errorf("app.Paths = %#v, want the config mount mapped to its host path", app.Paths)
	}
	if len(app.Ports) == 0 || app.Ports[0] != 8989 {
		t.Errorf("app.Ports = %v, want the container's port", app.Ports)
	}
	if len(inv.Trees) == 0 {
		t.Error("Inventory.Trees is empty, want the host-backed mounts")
	}
	var named bool
	for _, ep := range inv.Endpoints {
		if ep.Named && ep.App == "sonarr" && ep.Host == "sonarr.media" {
			named = true
		}
	}
	if !named {
		t.Errorf("Inventory.Endpoints = %#v, want sonarr's Service endpoint", inv.Endpoints)
	}
	if inv.Activity.State != ActivityRunning || len(inv.Activity.Stop.Commands) == 0 {
		t.Errorf("Activity = %+v, want running with a stop recipe", inv.Activity)
	}
	raw, err := src.Raw(context.Background())
	if err != nil {
		t.Fatalf("Raw: %v", err)
	}
	if _, ok := raw["StatefulSet/media/sonarr"]; !ok {
		t.Errorf("Raw = %#v, want the source manifests keyed as before", keys(raw))
	}
}

func TestDiscoverResultExposesObservationConfigTrees(t *testing.T) {
	f := sourceInstall(t)
	res, err := Read(context.Background(), NewDirectory(f.manifests), Options{
		Config:  f.host(),
		TempDir: t.TempDir(),
		Now:     func() time.Time { return readAt },
	})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	app, ok := res.Inventory.App("qbittorrent")
	if !ok {
		t.Fatalf("Result.Inventory.Apps = %#v, want qbittorrent", res.Inventory.Apps)
	}
	if dir, ok := app.Config.IdentityDir(); !ok || dir != res.Plan.Apps["qbittorrent"].Config {
		t.Fatalf("observation tree = %#v, plan config = %q", app.Config, res.Plan.Apps["qbittorrent"].Config)
	}
	if res.Inventory.Host.MachineID != "" || len(res.Inventory.Host.Scope) != 0 {
		t.Errorf("Host facts = %+v", res.Inventory.Host)
	}
}

// treeFingerprint is every source entry by path, mode and content, so a read or
// a materialization that wrote the source would fail the comparison.
func treeFingerprint(t *testing.T, root string) map[string]string {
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
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			out[rel] = fmt.Sprintf("link %s -> %s", info.Mode(), target)
			return nil
		}
		if d.IsDir() {
			out[rel] = fmt.Sprintf("dir %s", info.Mode())
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[rel] = fmt.Sprintf("file %s %x", info.Mode(), sha256.Sum256(raw))
		return nil
	})
	if err != nil {
		t.Fatalf("fingerprint %s: %v", root, err)
	}
	return out
}

func writeSourceFile(t *testing.T, root, hostPath, body string) {
	t.Helper()
	at := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(hostPath, "/")))
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
}

func multiEntryTree() ConfigTree {
	return ConfigTree{
		Visible: "/config",
		Entries: []ConfigEntry{
			{From: "/home/alice/.config/qBittorrent", To: "qBittorrent", Dir: true},
			{From: "/home/alice/.rtorrent.rc", To: ".rtorrent.rc", Dir: false},
			{From: "/home/alice/.sessions", To: ".sessions", Dir: true},
		},
	}
}

func TestConfigTreeMultiEntryMappedReads(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "/home/alice/.config/qBittorrent/qBittorrent.conf", "[WebUI]\nPort=8080\n")
	writeSourceFile(t, root, "/home/alice/.config/qBittorrent/torrents.db", "db-bytes")
	writeSourceFile(t, root, "/home/alice/.config/qBittorrent/torrents.db-wal", "wal-bytes")
	writeSourceFile(t, root, "/home/alice/.rtorrent.rc", "directory.default.set = /home/alice/torrents\n")
	writeSourceFile(t, root, "/home/alice/.sessions/a.session", "session")
	before := treeFingerprint(t, root)

	tree := multiEntryTree()
	if err := tree.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	host := HostConfig{Root: root}
	view, err := tree.Open(host)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer view.Close()
	for rel, want := range map[string]string{
		"qBittorrent/qBittorrent.conf": "[WebUI]\nPort=8080\n",
		"qBittorrent/torrents.db":      "db-bytes",
		".rtorrent.rc":                 "directory.default.set = /home/alice/torrents\n",
		".sessions/a.session":          "session",
	} {
		got, err := view.ReadFile(rel)
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", rel, err)
		}
		if string(got) != want {
			t.Errorf("ReadFile(%q) = %q, want %q", rel, got, want)
		}
	}
	if _, err := view.ReadFile("missing.conf"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadFile(missing.conf) = %v, want fs.ErrNotExist", err)
	}
	for _, dir := range []string{".", "qBittorrent", ".sessions"} {
		entries, err := view.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%q): %v", dir, err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		sort.Strings(names)
		var want []string
		switch dir {
		case ".":
			want = []string{".rtorrent.rc", ".sessions", "qBittorrent"}
		case "qBittorrent":
			want = []string{"qBittorrent.conf", "torrents.db", "torrents.db-wal"}
		case ".sessions":
			want = []string{"a.session"}
		}
		if !reflect.DeepEqual(names, want) {
			t.Errorf("ReadDir(%q) = %v, want %v", dir, names, want)
		}
	}
	// The database copy reads through the same tree, companions included.
	d := &discovery{opt: Options{Config: host}}
	tmp := t.TempDir()
	dest := filepath.Join(tmp, "torrents.db")
	if err := copyDatabase(appConfig{d: d, tree: tree, dir: tree.DisplayPath()}, "qBittorrent/torrents.db", dest); err != nil {
		t.Fatalf("copyDatabase: %v", err)
	}
	for suffix, want := range map[string]string{"": "db-bytes", "-wal": "wal-bytes"} {
		raw, err := os.ReadFile(dest + suffix)
		if err != nil {
			t.Fatalf("read copy %s: %v", dest+suffix, err)
		}
		if string(raw) != want {
			t.Errorf("copied %s = %q, want %q", suffix, raw, want)
		}
	}
	if after := treeFingerprint(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("the source tree changed:\nbefore %v\nafter  %v", before, after)
	}
}

func TestConfigTreeRefusesALinkLeavingAnEntry(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "/home/alice/.config/qBittorrent/qBittorrent.conf", "[WebUI]\nPort=8080\n")
	outside := filepath.Join(root, "secret.conf")
	if err := os.WriteFile(outside, []byte("[WebUI]\nPort=9999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "home/alice/.config/qBittorrent/escape.conf")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	tree := ConfigTree{Entries: []ConfigEntry{{From: "/home/alice/.config/qBittorrent", To: "qBittorrent", Dir: true}}}
	view, err := tree.Open(HostConfig{Root: root})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer view.Close()
	_, err = view.ReadFile("qBittorrent/escape.conf")
	var out *linkOutside
	if !errors.As(err, &out) {
		t.Fatalf("ReadFile(escape.conf) = %v, want a linkOutside refusal", err)
	}
	if !strings.Contains(out.file, "escape.conf") || !strings.Contains(out.root, "qBittorrent") {
		t.Errorf("linkOutside = %+v, want the source file and entry root named", out)
	}
	// Discovery's appConfig turns the refusal into one report row and reads no
	// outside bytes.
	d := &discovery{opt: Options{Config: HostConfig{Root: root}}}
	data, ok, err := appConfig{d: d, tree: tree, dir: tree.DisplayPath()}.file("qBittorrent/escape.conf")
	if err != nil || ok || data != nil {
		t.Fatalf("appConfig.file = %q, %v, %v; want absent and no error", data, ok, err)
	}
	var noted bool
	for _, n := range d.rep.Notes {
		if strings.HasPrefix(n, "not read: ") && strings.Contains(n, "escape.conf") {
			noted = true
		}
	}
	if !noted {
		t.Errorf("report notes = %#v, want the unread link named", d.rep.Notes)
	}
}

func TestConfigTreeValidateRefusesAmbiguousOrEscapingEntries(t *testing.T) {
	tests := []struct {
		name string
		tree ConfigTree
	}{
		{"no entries", ConfigTree{}},
		{"relative From", ConfigTree{Entries: []ConfigEntry{{From: "srv/apps/a", To: ".", Dir: true}}}},
		{"absolute To", ConfigTree{Entries: []ConfigEntry{{From: "/srv/apps/a", To: "/config", Dir: true}}}},
		{"climbing To", ConfigTree{Entries: []ConfigEntry{{From: "/srv/apps/a", To: "../x", Dir: true}}}},
		{"file at root", ConfigTree{Entries: []ConfigEntry{{From: "/srv/a.conf", To: ".", Dir: false}}}},
		{"duplicate To", ConfigTree{Entries: []ConfigEntry{
			{From: "/srv/a", To: "x", Dir: true},
			{From: "/srv/b", To: "x", Dir: true},
		}}},
		{"nested entries", ConfigTree{Entries: []ConfigEntry{
			{From: "/srv/a", To: "x", Dir: true},
			{From: "/srv/b", To: "x/y", Dir: true},
		}}},
		{"root dir with another", ConfigTree{Entries: []ConfigEntry{
			{From: "/srv/a", To: ".", Dir: true},
			{From: "/srv/b", To: "extra", Dir: true},
		}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.tree.Validate(); err == nil {
				t.Fatal("Validate accepted an invalid config tree")
			}
		})
	}
	if err := multiEntryTree().Validate(); err != nil {
		t.Fatalf("a valid multi-entry tree was refused: %v", err)
	}
}

func TestConfigTreeMaterializeNormalizesWithoutWritingTheSource(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "/home/alice/.config/qBittorrent/qBittorrent.conf", "[WebUI]\nPort=8080\n")
	writeSourceFile(t, root, "/home/alice/.config/qBittorrent/rss/download_rules.json", "{}\n")
	writeSourceFile(t, root, "/home/alice/.rtorrent.rc", "directory.default.set = /home/alice/torrents\n")
	writeSourceFile(t, root, "/home/alice/.sessions/a.session", "session")
	// An inside link is carried; a kernel link is left out.
	if err := os.Symlink("qBittorrent.conf", filepath.Join(root, "home/alice/.config/qBittorrent/link.conf")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/proc/self/fd/1", filepath.Join(root, "home/alice/.config/qBittorrent/log")); err != nil {
		t.Fatal(err)
	}
	before := treeFingerprint(t, root)

	work := t.TempDir()
	at, err := safefs.OpenAnchor(work)
	if err != nil {
		t.Fatalf("OpenAnchor: %v", err)
	}
	defer at.Close()
	tree := multiEntryTree()
	if err := tree.Materialize(HostConfig{Root: root}, at, "normalized"); err != nil {
		t.Fatalf("Materialize: %v", err)
	}
	dest := filepath.Join(work, "normalized")
	for rel, want := range map[string]string{
		"qBittorrent/qBittorrent.conf":        "[WebUI]\nPort=8080\n",
		"qBittorrent/rss/download_rules.json": "{}\n",
		".rtorrent.rc":                        "directory.default.set = /home/alice/torrents\n",
		".sessions/a.session":                 "session",
	} {
		raw, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("materialized %s: %v", rel, err)
		}
		if string(raw) != want {
			t.Errorf("materialized %s = %q, want %q", rel, raw, want)
		}
	}
	target, err := os.Readlink(filepath.Join(dest, "qBittorrent", "link.conf"))
	if err != nil || target != "qBittorrent.conf" {
		t.Errorf("inside link = %q, %v; want qBittorrent.conf", target, err)
	}
	if _, err := os.Lstat(filepath.Join(dest, "qBittorrent", "log")); !os.IsNotExist(err) {
		t.Errorf("kernel link was carried: %v", err)
	}
	if after := treeFingerprint(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("the source tree changed during materialization:\nbefore %v\nafter  %v", before, after)
	}
}

func TestConfigTreeMaterializeRefusesALinkLeavingItsEntry(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "/home/alice/.config/qBittorrent/qBittorrent.conf", "[WebUI]\nPort=8080\n")
	if err := os.WriteFile(filepath.Join(root, "outside"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../outside", filepath.Join(root, "home/alice/.config/qBittorrent/escape")); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	at, err := safefs.OpenAnchor(work)
	if err != nil {
		t.Fatalf("OpenAnchor: %v", err)
	}
	defer at.Close()
	tree := ConfigTree{Entries: []ConfigEntry{{From: "/home/alice/.config/qBittorrent", To: "qBittorrent", Dir: true}}}
	err = tree.Materialize(HostConfig{Root: root}, at, "normalized")
	if err == nil || !strings.Contains(err.Error(), "outside the config directory") {
		t.Fatalf("Materialize = %v, want a link that leaves the entry refused", err)
	}
}

// TestKubernetesRawEvidenceIsUnchanged pins the adapter's Raw to the reader's own
// record: the same keys and bytes, with no status or managedFields.
func TestKubernetesRawEvidenceIsUnchanged(t *testing.T) {
	f := sourceInstall(t)
	src := NewDirectory(f.manifests)
	before, err := src.Raw(context.Background())
	if err != nil {
		t.Fatalf("Directory.Raw: %v", err)
	}
	res, err := Read(context.Background(), src, Options{
		Config:  f.host(),
		TempDir: t.TempDir(),
		Now:     func() time.Time { return readAt },
	})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !reflect.DeepEqual(res.Report.Raw, before) {
		t.Errorf("Report.Raw differs from the source reader's Raw")
	}
	for key, raw := range res.Report.Raw {
		if strings.Contains(string(raw), "\"managedFields\"") || strings.Contains(string(raw), "\"status\"") {
			t.Errorf("%s carries status or managedFields", key)
		}
	}
}

// TestSourceObservationShape pins the neutral seam types with a synthetic source:
// no Kubernetes objects, just the observation discovery consumes.
func TestSourceObservationShape(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "/srv/app/qBittorrent/qBittorrent.conf", "[WebUI]\nPort=8080\n")
	src := fakeSource{
		kind: plan.Swizzin,
		inv: Inventory{
			Host: HostFacts{Name: "seedbox", MachineID: "machine-1", Scope: []string{"/"}},
			Apps: []App{{
				Name: "qbittorrent", Catalog: "qbittorrent", Source: "qbittorrent", Kind: plan.Swizzin,
				Owner: Owner{Name: "alice", UID: 1000, GID: 1000, Known: true},
				Config: ConfigTree{Visible: "/config", Entries: []ConfigEntry{
					{From: "/srv/app", To: ".", Dir: true},
				}},
				Paths: []PathMap{{Visible: "/", Host: "/"}},
				Home:  "/home/alice", HomeHost: "/home/alice",
				Ports:  []int{8080},
				Routes: []Route{{Host: "seedbox", Path: "/qbittorrent", Port: 8080, Public: true}},
			}},
			Trees:     []DataTree{{Host: "/home/alice", Visible: "/home/alice", Owner: Owner{Name: "alice", UID: 1000, GID: 1000, Known: true}}},
			Endpoints: []Endpoint{{Host: "seedbox", Path: "/qbittorrent", Port: 8080, App: "qbittorrent", Public: true}},
			Activity:  Activity{State: ActivityStopped, Stop: StopRecipe{Commands: []string{"systemctl stop nginx"}}},
		},
		raw: map[string][]byte{"lock": []byte("qbittorrent")},
	}
	inv, err := src.Observe(context.Background())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if inv.Host.Name != "seedbox" || len(inv.Apps) != 1 || inv.Apps[0].Config.Visible != "/config" {
		t.Fatalf("observation = %+v", inv)
	}
	if inv.Activity.State != ActivityStopped || len(inv.Activity.Stop.Commands) != 1 {
		t.Fatalf("Activity = %+v", inv.Activity)
	}
	if !inv.Apps[0].Config.Present(HostConfig{Root: root}) {
		t.Fatal("the synthetic tree is not found through its host root")
	}
	view, err := inv.Apps[0].Config.Open(HostConfig{Root: root})
	if err != nil {
		t.Fatalf("Open synthetic tree: %v", err)
	}
	defer view.Close()
	if raw, err := view.ReadFile("qBittorrent/qBittorrent.conf"); err != nil || !strings.Contains(string(raw), "Port=8080") {
		t.Fatalf("read synthetic tree = %q, %v", raw, err)
	}
}

type fakeSource struct {
	kind string
	inv  Inventory
	raw  map[string][]byte
	err  error
}

func (s fakeSource) Kind() string { return s.kind }
func (s fakeSource) Observe(context.Context) (Inventory, error) {
	return s.inv, s.err
}
func (s fakeSource) Raw(context.Context) (map[string][]byte, error) { return s.raw, s.err }

func TestKubernetesConfigHostPathTrailingSlashIsNormalized(t *testing.T) {
	f := newFixture(t)
	f.app(t, appSpec{
		name: "qbittorrent", image: "ghcr.io/home-operations/qbittorrent:5.3.0", port: 8080,
		mounts: []mount{
			{volume: "config", path: "/config", host: "/srv/apps/qbittorrent/"},
			{volume: "downloads", path: "/downloads", host: "/srv/library/Downloads"},
		},
	})
	f.file(t, "/srv/apps/qbittorrent/qBittorrent/qBittorrent.conf", "[BitTorrent]\nSession\\DefaultSavePath=/downloads\n\n[WebUI]\nPort=8080\n")
	p, _ := f.discover(t)
	if got := p.Apps["qbittorrent"].Config; got != "/srv/apps/qbittorrent/" {
		t.Fatalf("plan config = %q, want the source's spelling /srv/apps/qbittorrent/", got)
	}
}

func TestConfigTreeMaterializePreservesEntryModes(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "/home/alice/.config/qBittorrent/qBittorrent.conf", "conf")
	writeSourceFile(t, root, "/home/alice/.rtorrent.rc", "rc")
	if err := os.Chmod(filepath.Join(root, "home/alice/.config/qBittorrent/qBittorrent.conf"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "home/alice/.config/qBittorrent"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "home/alice/.rtorrent.rc"), 0o755); err != nil {
		t.Fatal(err)
	}
	tree := ConfigTree{Entries: []ConfigEntry{
		{From: "/home/alice/.config/qBittorrent", To: "qBittorrent", Dir: true},
		{From: "/home/alice/.rtorrent.rc", To: ".rtorrent.rc", Dir: false},
	}}
	work := t.TempDir()
	at, err := safefs.OpenAnchor(work)
	if err != nil {
		t.Fatal(err)
	}
	defer at.Close()
	if err := tree.Materialize(HostConfig{Root: root}, at, "out"); err != nil {
		t.Fatalf("Materialize: %v", err)
	}
	for rel, want := range map[string]fs.FileMode{
		".rtorrent.rc":                 0o755,
		"qBittorrent":                  0o700,
		"qBittorrent/qBittorrent.conf": 0o640,
	} {
		info, err := os.Lstat(filepath.Join(work, "out", filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("stat %s: %v", rel, err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("mode of materialized %s = %04o, want %04o", rel, got, want)
		}
	}
}

func TestConfigTreeReaderAfterCloseReturnsError(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "/home/alice/.config/qBittorrent/qBittorrent.conf", "conf")
	tree := ConfigTree{Entries: []ConfigEntry{{From: "/home/alice/.config/qBittorrent", To: "qBittorrent", Dir: true}}}
	view, err := tree.Open(HostConfig{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if err := view.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := view.ReadFile("qBittorrent/qBittorrent.conf"); !errors.Is(err, fs.ErrClosed) {
		t.Errorf("ReadFile after Close = %v, want fs.ErrClosed", err)
	}
	if _, err := view.ReadDir("qBittorrent"); !errors.Is(err, fs.ErrClosed) {
		t.Errorf("ReadDir after Close = %v, want fs.ErrClosed", err)
	}
	if err := view.ReadTo("qBittorrent/qBittorrent.conf", io.Discard); !errors.Is(err, fs.ErrClosed) {
		t.Errorf("ReadTo after Close = %v, want fs.ErrClosed", err)
	}
	if _, err := view.ReadLink("qBittorrent/qBittorrent.conf"); !errors.Is(err, fs.ErrClosed) {
		t.Errorf("ReadLink after Close = %v, want fs.ErrClosed", err)
	}
}

func TestConfigTreeMissingFileUnderInsideSymlinkIsNotOutside(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "/home/alice/.config/qBittorrent/real/keep.conf", "x")
	if err := os.Symlink("real", filepath.Join(root, "home/alice/.config/qBittorrent/linkdir")); err != nil {
		t.Fatal(err)
	}
	tree := ConfigTree{Entries: []ConfigEntry{{From: "/home/alice/.config/qBittorrent", To: "qBittorrent", Dir: true}}}
	view, err := tree.Open(HostConfig{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	_, err = view.ReadFile("qBittorrent/linkdir/missing.conf")
	var out *linkOutside
	if errors.As(err, &out) {
		t.Errorf("missing file under an inside symlink reported as escaping link: %v", err)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadFile = %v, want fs.ErrNotExist", err)
	}
}

func TestConfigTreeNestedDirEntryReadDirKeepsIsDir(t *testing.T) {
	root := t.TempDir()
	writeSourceFile(t, root, "/srv/nested/config.xml", "<Config/>\n")
	tree := ConfigTree{Entries: []ConfigEntry{{From: "/srv/nested", To: "a/b", Dir: true}}}
	view, err := tree.Open(HostConfig{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	for _, tc := range []struct {
		dir  string
		name string
		want bool
	}{
		{".", "a", true},
		{"a", "b", true},
		{"a/b", "config.xml", false},
	} {
		entries, err := view.ReadDir(tc.dir)
		if err != nil {
			t.Fatalf("ReadDir(%q): %v", tc.dir, err)
		}
		if len(entries) != 1 || entries[0].Name() != tc.name || entries[0].IsDir() != tc.want {
			t.Errorf("ReadDir(%q) = %v, want one %s with IsDir=%v", tc.dir, entries, tc.name, tc.want)
		}
	}
}

func TestStoredDBLinkOutsideKeepsRelativeErrorName(t *testing.T) {
	f := newFixture(t)
	f.app(t, appSpec{
		name: "qbittorrent", image: "ghcr.io/home-operations/qbittorrent:5.3.0", port: 8080,
		mounts: []mount{
			{volume: "config", path: "/config", host: "/srv/apps/qbittorrent"},
			{volume: "downloads", path: "/downloads", host: "/srv/library/Downloads"},
		},
	})
	root := t.TempDir()
	cfg := filepath.Join(root, "srv/apps/qbittorrent")
	if err := os.MkdirAll(filepath.Join(cfg, "qBittorrent"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "qBittorrent/qBittorrent.conf"), []byte("[BitTorrent]\nSession\\DefaultSavePath=/downloads\n\n[WebUI]\nPort=8080\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.db"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "secret.db"), filepath.Join(cfg, "qBittorrent/torrents.db")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, _, err := Discover(context.Background(), NewDirectory(f.manifests), Options{
		Config: HostConfig{Root: root}, TempDir: filepath.Join(root, "tmp"),
		Now: func() time.Time { return readAt },
	})
	want := "qbittorrent's qBittorrent/torrents.db: qBittorrent/torrents.db leads outside the app's config directory"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

var _ Source = (*Directory)(nil)
var _ Source = (*Cluster)(nil)

func TestDetectProbesAndMultiSourceRefusal(t *testing.T) {
	probe := func(name, found string, present bool) Probe {
		return Probe{
			Name:   name,
			Found:  found,
			Detect: func() (bool, error) { return present, nil },
			Build:  func() (Source, error) { return nil, nil },
		}
	}
	if got := DetectProbes([]Probe{probe("swizzin", "a swizzin install", false), probe("kubernetes", "a Kubernetes cluster to read", false)}); len(got) != 0 {
		t.Fatalf("DetectProbes none = %+v, want none", got)
	}
	only := DetectProbes([]Probe{probe("swizzin", "a swizzin install", true), probe("kubernetes", "a Kubernetes cluster to read", false)})
	if len(only) != 1 || only[0].Name != "swizzin" {
		t.Fatalf("DetectProbes one = %+v, want swizzin", only)
	}
	both := DetectProbes([]Probe{probe("swizzin", "a swizzin install", true), probe("kubernetes", "a Kubernetes cluster to read", true)})
	err := MultiSourceError(both)
	want := "this host has a swizzin install and a Kubernetes cluster to read: pass --source swizzin or --source kubernetes"
	if err == nil || err.Error() != want {
		t.Fatalf("MultiSourceError = %v, want %q", err, want)
	}
}
