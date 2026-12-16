package delconf

// seed_test.go drives Deluge's init container: the chart passes the route's prefix, the
// granted peer port, the data paths and the generated credentials, and both processes
// must read them from the files their config lives in. What every seeder must do (a
// second run writes nothing, a refusal writes nothing, links, modes) is the seeders
// conformance table's.

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/seed"
)

// runSeed seals dir/config from the chart's settings plus extra; a field ending in File
// given as a plain value is written to a file first.
func runSeed(t *testing.T, dir string, extra map[string]any) error {
	t.Helper()
	keys := filepath.Join(dir, "keys")
	conf := filepath.Join(dir, "config")
	for _, d := range []string{keys, conf} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	settings := map[string]any{
		"base": "/deluge", "port": 8112, "peerPort": 30000,
		"downloadDir": "/data/downloads", "torrentFilesDir": "/config/torrentfiles",
		"webPasswordFile": "web-password", "daemonPasswordFile": "daemon-password",
	}
	for k, v := range extra {
		settings[k] = v
	}
	for k, v := range settings {
		if s, ok := v.(string); ok && strings.HasSuffix(k, "File") && s != "" {
			p := filepath.Join(keys, k)
			if err := os.WriteFile(p, []byte(s+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			settings[k] = p
		}
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return App.Run(seed.Roots{seed.Config: conf}, raw, io.Discard)
}

func mustSeed(t *testing.T, dir string, extra map[string]any) {
	t.Helper()
	if err := runSeed(t, dir, extra); err != nil {
		t.Fatalf("run: %v", err)
	}
}

func TestSeedSealsBothProcessesSettings(t *testing.T) {
	dir := t.TempDir()
	mustSeed(t, dir, nil)
	conf := filepath.Join(dir, "config")

	if auth := readFile(t, filepath.Join(conf, "auth")); !strings.Contains(auth, "localclient:daemon-password:10") {
		t.Fatalf("auth = %s", auth)
	}
	web := readDelugeJSON(t, filepath.Join(conf, "web.conf"))
	for key, want := range map[string]any{
		"base":           "/deluge",
		"port":           float64(8112),
		"default_daemon": "localclient",
	} {
		if web[key] != want {
			t.Errorf("web.conf %s = %#v, want %#v", key, web[key], want)
		}
	}
	if web["pwd_sha1"] == "" || web["pwd_sha1"] == nil {
		t.Error("web.conf holds no password hash")
	}
	core := readDelugeJSON(t, filepath.Join(conf, "core.conf"))
	if got := core["listen_ports"]; !sameList(got, 30000.0, 30000.0) {
		t.Errorf("core.conf listen_ports = %#v", got)
	}
	if core["download_location"] != "/data/downloads" {
		t.Errorf("core.conf download_location = %#v", core["download_location"])
	}
	if core["allow_remote"] != true {
		t.Errorf("core.conf allow_remote = %#v with the thin client off: autobrr dials the daemon from its pod", core["allow_remote"])
	}
}

func TestSeedSeedsAPresetOnlyWhenThereIsNone(t *testing.T) {
	dir := t.TempDir()
	preset := map[string]any{"preset": "10g+", "libtorrent": "2.1"}
	mustSeed(t, dir, preset)
	path := filepath.Join(dir, "config", "session-settings.json")
	var got map[string]any
	if err := json.Unmarshal([]byte(readFile(t, path)), &got); err != nil {
		t.Fatal(err)
	}
	if got["max_queued_disk_bytes"] != float64(512*1024*1024) {
		t.Fatalf("max_queued_disk_bytes = %v", got["max_queued_disk_bytes"])
	}
	if got["piece_extent_affinity"] != true {
		t.Fatalf("piece_extent_affinity = %#v, want true", got["piece_extent_affinity"])
	}

	// A person's later edit wins: a second run leaves the file alone.
	person := `{"max_queued_disk_bytes": 1}`
	if err := os.WriteFile(path, []byte(person), 0o600); err != nil {
		t.Fatal(err)
	}
	mustSeed(t, dir, preset)
	if now := readFile(t, path); now != person {
		t.Fatalf("a person's preset was overwritten:\n%s", now)
	}
}

func TestSeedRefusesAnUnknownPreset(t *testing.T) {
	err := runSeed(t, t.TempDir(), map[string]any{"preset": "20g"})
	if err == nil || !strings.Contains(err.Error(), `unknown preset "20g"`) {
		t.Fatalf("err = %v, want the unknown preset refused", err)
	}
}

func TestSeedNeedsThePeerPortAndTheCredentials(t *testing.T) {
	for name, extra := range map[string]map[string]any{
		"peer port":       {"peerPort": 0},
		"web password":    {"webPasswordFile": ""},
		"daemon password": {"daemonPasswordFile": ""},
		"thin password":   {"thinClient": true, "thinUser": "alice"},
		"autobrr":         {"autobrr": true},
	} {
		if err := runSeed(t, t.TempDir(), extra); err == nil {
			t.Errorf("a run with no %s was accepted", name)
		}
	}
}

func TestSeedTakesTheLoginSkipList(t *testing.T) {
	dir := t.TempDir()
	mustSeed(t, dir, map[string]any{"authBypass": []string{"10.42.0.0/15", "10.43.0.2/31"}})
	web := readDelugeJSON(t, filepath.Join(dir, "config", "web.conf"))
	if !sameList(web["auth_bypass_subnets"], "10.42.0.0/15", "10.43.0.2/31") {
		t.Fatalf("auth_bypass_subnets = %#v", web["auth_bypass_subnets"])
	}
}

// A plain helm install derives no subnet list, and the web UI then keeps the same private
// ranges qBittorrent's login skip does: one box cannot have two skip lists.
func TestSeedKeepsThePrivateRangesWithNoList(t *testing.T) {
	dir := t.TempDir()
	mustSeed(t, dir, nil)
	web := readDelugeJSON(t, filepath.Join(dir, "config", "web.conf"))
	if !sameList(web["auth_bypass_subnets"], "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "fc00::/7") {
		t.Fatalf("auth_bypass_subnets = %#v, want the private ranges", web["auth_bypass_subnets"])
	}
}

// The thin client is a second listening port and an account, and a run that turns the
// switch off takes the account away with it.
func TestSeedOpensTheDaemonForTheThinClient(t *testing.T) {
	dir := t.TempDir()
	mustSeed(t, dir, map[string]any{"thinClient": true, "thinUser": "alice", "thinPasswordFile": "thin-password"})
	if auth := readFile(t, filepath.Join(dir, "config", "auth")); !strings.Contains(auth, "alice:thin-password:10") {
		t.Fatalf("auth = %s", auth)
	}
	core := readDelugeJSON(t, filepath.Join(dir, "config", "core.conf"))
	if core["allow_remote"] != true {
		t.Fatalf("allow_remote = %#v with the thin client on", core["allow_remote"])
	}
	// Off, the name still arrives and the line goes: the Secret's key is gone with the
	// switch, so nothing could rotate it.
	mustSeed(t, dir, map[string]any{"thinUser": "alice"})
	if auth := readFile(t, filepath.Join(dir, "config", "auth")); strings.Contains(auth, "alice:") {
		t.Fatalf("the desktop client's account outlived its switch:\n%s", auth)
	}
}

// autobrr's Deluge downloader signs in to the daemon's own RPC port, as NORMAL: adding a
// torrent and setting its label need no more.
func TestSeedWritesAutobrrsDaemonAccount(t *testing.T) {
	dir := t.TempDir()
	mustSeed(t, dir, map[string]any{"autobrr": true, "autobrrPasswordFile": "autobrr-password"})
	if auth := readFile(t, filepath.Join(dir, "config", "auth")); !strings.Contains(auth, "autobrr:autobrr-password:5") {
		t.Fatalf("auth holds no NORMAL autobrr account:\n%s", auth)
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

func readDelugeJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	lines := strings.SplitN(readFile(t, path), "\n", 2)
	if len(lines) != 2 {
		t.Fatalf("%s holds no version header and settings", path)
	}
	var conf map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &conf); err != nil {
		t.Fatalf("%s settings: %v", path, err)
	}
	return conf
}

func sameList(got any, want ...any) bool {
	list, ok := got.([]any)
	if !ok || len(list) != len(want) {
		return false
	}
	for i := range want {
		if list[i] != want[i] {
			return false
		}
	}
	return true
}
