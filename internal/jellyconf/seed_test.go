package jellyconf

// seed_test.go drives Jellyfin's init container: the chart passes the proxies whose
// X-Forwarded-For the app honours, and the pod must read them from
// config/network.xml while the loopback bind address a killed wizard left is cleared.

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/seed"
)

func runSeed(t *testing.T, dir string, settings map[string]any) error {
	t.Helper()
	conf := filepath.Join(dir, "config")
	if err := os.MkdirAll(conf, 0o750); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return App.Run(seed.Roots{seed.Config: conf}, raw, io.Discard)
}

func TestSeedClearsTheLoopbackAndWritesKnownProxies(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config", "config", "network.xml")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(bound), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSeed(t, dir, map[string]any{"knownProxies": []string{"10.244.0.0/16"}}); err != nil {
		t.Fatalf("run: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	if strings.Contains(got, "127.0.0.1") {
		t.Fatalf("the rewrite kept the loopback bind address:\n%s", got)
	}
	if !strings.Contains(got, "<LocalNetworkAddresses />") {
		t.Fatalf("the bind address is not the app's own empty element:\n%s", got)
	}
	if !strings.Contains(got, "<KnownProxies>\n    <string>10.244.0.0/16</string>\n  </KnownProxies>") {
		t.Fatalf("the known proxy list did not reach the app's file:\n%s", got)
	}
	for _, keep := range []string{
		"<EnableRemoteAccess>true</EnableRemoteAccess>",
		"<InternalHttpPort>8096</InternalHttpPort>",
		"<string>veth</string>",
	} {
		if !strings.Contains(got, keep) {
			t.Fatalf("the rewrite lost %s:\n%s", keep, got)
		}
	}
}
