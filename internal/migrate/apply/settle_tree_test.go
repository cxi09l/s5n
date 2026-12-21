package apply

// settle_tree_test.go proves Settle reads an app's config through its ConfigTree:
// a multi-entry tree that maps a file and a directory into the normalized layout
// gives the rewriter the same bytes as a single-dir Kubernetes tree, and the
// source is never written.

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/migrate/discover"
	"github.com/swizzin/s5n/internal/migrate/plan"
	"github.com/swizzin/s5n/internal/migrate/rewrite"
)

func qbitTreePlan() *plan.Plan {
	return &plan.Plan{
		Version: plan.Version,
		Apps: map[string]plan.App{
			"qbittorrent": {
				Kind: plan.Kubernetes, Source: "qbittorrent", Config: "/srv/apps/qbittorrent",
				Ports: []int{8080},
			},
		},
	}
}

func qbitTreeTargets() map[string]rewrite.Endpoint {
	return map[string]rewrite.Endpoint{"qbittorrent": {Host: "qbittorrent", Port: 8080}}
}

const qbitTreeConf = "[BitTorrent]\nSession\\DefaultSavePath=/downloads\nSession\\TempPath=/downloads/incomplete\n\n[WebUI]\nPort=8080\n"

func writeTreeTestFile(t *testing.T, root, rel, body string) {
	t.Helper()
	at := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
}

func TestSettleReadsAMultiEntryConfigTreeTheSameAsASingleDir(t *testing.T) {
	// The Kubernetes layout: one host directory is the app's config root.
	k8sRoot := t.TempDir()
	writeTreeTestFile(t, k8sRoot, "srv/apps/qbittorrent/qBittorrent/qBittorrent.conf", qbitTreeConf)
	k8sIn := SettleInput{
		Catalog: []string{"qbittorrent"},
		Configs: func(string) (discover.ConfigTree, bool) {
			return discover.SingleDirConfig("/srv/apps/qbittorrent"), true
		},
		Host:    discover.HostConfig{Root: k8sRoot},
		Targets: qbitTreeTargets(),
		Work:    t.TempDir(),
	}
	k8sPlan, k8sCalled, err := Settle(context.Background(), qbitTreePlan(), k8sIn)
	if err != nil {
		t.Fatalf("Settle the single-dir tree: %v", err)
	}

	// The swizzin-shaped source: qBittorrent's config dir maps into qBittorrent/
	// and rTorrent's rc is one mapped file beside it.
	srcRoot := t.TempDir()
	writeTreeTestFile(t, srcRoot, "home/alice/.config/qBittorrent/qBittorrent.conf", qbitTreeConf)
	writeTreeTestFile(t, srcRoot, "home/alice/.rtorrent.rc", "directory.default.set = /home/alice/torrents\n")
	before := hashTree(t, srcRoot)
	tree := discover.ConfigTree{Visible: "/config", Entries: []discover.ConfigEntry{
		{From: "/home/alice/.config/qBittorrent", To: "qBittorrent", Dir: true},
		{From: "/home/alice/.rtorrent.rc", To: ".rtorrent.rc", Dir: false},
	}}
	multiIn := SettleInput{
		Catalog: []string{"qbittorrent"},
		Configs: func(string) (discover.ConfigTree, bool) { return tree, true },
		Host:    discover.HostConfig{Root: srcRoot},
		Targets: qbitTreeTargets(),
		Work:    t.TempDir(),
	}
	multiPlan, multiCalled, err := Settle(context.Background(), qbitTreePlan(), multiIn)
	if err != nil {
		t.Fatalf("Settle the multi-entry tree: %v", err)
	}
	if !reflect.DeepEqual(multiPlan, k8sPlan) {
		t.Errorf("settled plan from the multi-entry tree differs:\n got %#v\nwant %#v", multiPlan, k8sPlan)
	}
	if got, want := multiCalled.Lines(), k8sCalled.Lines(); !reflect.DeepEqual(got, want) {
		t.Errorf("called-out list differs:\n got %v\nwant %v", got, want)
	}
	// The config's stored paths were actually read through the tree, so the
	// called-out list is not two empty lists agreeing.
	var sawPath bool
	for _, line := range multiCalled.Lines() {
		if strings.Contains(line, "/downloads") {
			sawPath = true
		}
	}
	if !sawPath {
		t.Errorf("Settle called nothing out about the config's stored paths: %v", multiCalled.Lines())
	}
	if after := hashTree(t, srcRoot); !reflect.DeepEqual(before, after) {
		t.Errorf("Settle wrote the source tree:\nbefore %v\nafter  %v", before, after)
	}
}
