package seeders

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/seed"
)

// conformance is one app's entry in the table every seeder runs. The checks are the
// seed contract's; an entry only supplies what is the app's.
type conformance struct {
	// settings is the chart's JSON for the app, without its secrets.
	settings map[string]any
	// secrets are the secret fields: JSON name to value. Each value is written to a
	// file and the field set to its path.
	secrets map[string]string
	// existing is a config a person and the app have both written to.
	existing map[string]string
	// keep is, per file, what in existing is the person's and must survive a run.
	keep map[string][]string
	// garbage is, per file, content the format must refuse.
	garbage map[string]string
	// garbageAccepted says why the format reads anything; set it only when garbage
	// is empty.
	garbageAccepted string
}

var table = map[string]conformance{
	"bazarr": {
		settings: map[string]any{"baseUrl": "/bazarr"},
		secrets:  map[string]string{"apiKeyFile": "bazarr-key-MARK"},
		existing: map[string]string{
			"config/config.yaml": `---
auth:
  apikey: someone-elses-key
  password: ''
  type: null
  username: ''
general:
  base_url: /
  branch: master
  instance_name: Bazarr
  port: 6767
sonarr:
  apikey: something
  base_url: /
  ip: 127.0.0.1
  port: 8989
`,
		},
		keep: map[string][]string{
			"config/config.yaml": {"instance_name: Bazarr", "ip: 127.0.0.1", "branch: master"},
		},
		garbage: map[string]string{
			"config/config.yaml": "general:\n  base_url: /bazarr\n---\nsonarr:\n  ip: 127.0.0.1\n",
		},
	},
	"deluge": {
		settings: map[string]any{
			"base": "/deluge", "port": 8112, "peerPort": 51413,
			"downloadDir": "/data/downloads", "torrentFilesDir": "/config/torrentfiles",
			"thinUser": "liara", "thinClient": true, "autobrr": true,
			"preset": "1g", "libtorrent": "2.1",
		},
		secrets: map[string]string{
			"webPasswordFile": "web-pw-MARK", "daemonPasswordFile": "daemon-pw-MARK",
			"thinPasswordFile": "thin-pw-MARK", "autobrrPasswordFile": "autobrr-pw-MARK",
		},
		existing: map[string]string{
			"core.conf":             "{\"format\": 1, \"file\": 1}\n{\"enabled_plugins\": [\"Extractor\"], \"download_location\": \"/srv/torrents\", \"max_connections_global\": 400}",
			"web.conf":              "{\"format\": 1, \"file\": 2}\n{\"port\": 8112, \"theme\": \"white\", \"session_timeout\": 600}",
			"auth":                  "localclient:old:10\nfriend:pw:5\n",
			"session-settings.json": "{\"active_downloads\": 3}\n",
		},
		keep: map[string][]string{
			// Deluge writes its files whole, as compact JSON: the values are kept, not the spacing.
			"core.conf":             {`"Extractor"`, `"max_connections_global":400`},
			"web.conf":              {`"theme":"white"`, `"session_timeout":600`},
			"auth":                  {"friend:pw:5"},
			"session-settings.json": {`{"active_downloads": 3}`},
		},
		garbage: map[string]string{"core.conf": "not json"},
	},
	"jackett": {
		settings: map[string]any{"port": 9117, "basePath": "/jackett"},
		existing: map[string]string{
			"Jackett/ServerConfig.json": `{
  "APIKey": "0123456789abcdef0123456789abcdef",
  "InstanceId": "3b1e8f4a2c",
  "Port": 9118,
  "BlackholeDir": "",
  "CacheEnabled": true,
  "CacheTtl": 2100
}
`,
		},
		keep: map[string][]string{
			"Jackett/ServerConfig.json": {
				`"APIKey": "0123456789abcdef0123456789abcdef"`,
				`"InstanceId": "3b1e8f4a2c"`,
				`"CacheTtl": 2100`,
			},
		},
		garbage: map[string]string{"Jackett/ServerConfig.json": "{not json"},
	},
	"jellyfin": {
		settings: map[string]any{"knownProxies": []string{"10.244.0.0/16"}},
		existing: map[string]string{
			"config/network.xml": `<?xml version="1.0" encoding="utf-8"?>
<NetworkConfiguration xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xsd="http://www.w3.org/2001/XMLSchema">
  <BaseUrl />
  <EnableHttps>false</EnableHttps>
  <InternalHttpPort>8096</InternalHttpPort>
  <EnableRemoteAccess>true</EnableRemoteAccess>
  <LocalNetworkSubnets />
  <LocalNetworkAddresses>
    <string>127.0.0.1</string>
  </LocalNetworkAddresses>
  <KnownProxies>
    <string>10.244.9.9/32</string>
  </KnownProxies>
  <IgnoreVirtualInterfaces>true</IgnoreVirtualInterfaces>
  <VirtualInterfaceNames>
    <string>veth</string>
  </VirtualInterfaceNames>
</NetworkConfiguration>
`,
		},
		keep: map[string][]string{
			"config/network.xml": {
				"<EnableRemoteAccess>true</EnableRemoteAccess>",
				"<InternalHttpPort>8096</InternalHttpPort>",
				"<string>veth</string>",
			},
		},
		garbage: map[string]string{"config/network.xml": "<html>hello</html>"},
	},
	"netronome": {
		settings: map[string]any{"port": 7575, "baseUrl": "/netronome", "database": "/config/netronome.db"},
		existing: map[string]string{
			"config.toml": `check_for_updates = false

[database]
type = "sqlite"
path = "/config/netronome.db"

[server]
host = "0.0.0.0"
port = 7000
base_url = "/netronome"

[logging]
level = "info"

[auth]
whitelist = ["0.0.0.0/0", "::/0"]
trusted_proxies = []
`,
		},
		garbageAccepted: "config.toml is the chart's whole file, rendered fresh on every start: there is no parser to refuse content, and every byte is replaced",
	},
	"nzbget": {
		settings: map[string]any{
			"authorizedIp": []string{"10.244.0.0/16"}, "mainDir": "/config",
			"destDir": "/data/downloads", "interDir": "/data/downloads/incomplete",
			"categories": []string{"movies", "tv"},
		},
		existing: map[string]string{
			"nzbget.conf": "# Configuration file for NZBGet\nMainDir=/config\nDestDir=${MainDir}/completed\nWebDir=${AppDir}/webui\nControlPort=6789\nControlUsername=nzbget\nControlPassword=tegbzn6789\nArticleCache=500\nCategory1.Name=Movies\nCategory1.DestDir=\n",
		},
		keep: map[string][]string{"nzbget.conf": {"WebDir=${AppDir}/webui", "ArticleCache=500", "ControlPort=6789"}},
		// An empty file is a template copy cut short: no WebDir, no web UI.
		garbage: map[string]string{"nzbget.conf": ""},
	},
	"nzbhydra2": {
		settings: map[string]any{"port": 5076, "basePath": "/nzbhydra2"},
		existing: map[string]string{
			"nzbhydra.yml": "---\nauth:\n    authType: \"FORM\"\nindexers:\n    -   apiKey: \"{OBF}2sBpQBXulFmc8c4kQTLQHw==\"\n        name: \"Mock1\"\nmain:\n    port: 8081\n    updateCheckEnabled: true\n    urlBase: \"/old\"\n",
		},
		keep: map[string][]string{"nzbhydra.yml": {`        name: "Mock1"`, `{OBF}2sBpQBXulFmc8c4kQTLQHw==`}},
		// An empty file is what a copy cut short leaves: the app's whole config is missing.
		garbage: map[string]string{"nzbhydra.yml": "\n"},
	},
	"transmission": {
		settings: map[string]any{
			"port": 9091, "rpcUrl": "/transmission/", "peerPort": 30000, "downloadDir": "/data/downloads",
		},
		existing: map[string]string{
			"settings.json": `{
    "alt-speed-down": 50,
    "alt-speed-enabled": false,
    "blocklist-enabled": false,
    "blocklist-url": "http://www.example.com/blocklist",
    "download-dir": "/config/Downloads",
    "incomplete-dir": "/config/Incomplete",
    "incomplete-dir-enabled": false,
    "peer-port": 51413,
    "peer-port-random-on-start": false,
    "rpc-authentication-required": true,
    "rpc-bind-address": "0.0.0.0",
    "rpc-enabled": true,
    "rpc-host-whitelist": "",
    "rpc-host-whitelist-enabled": true,
    "rpc-password": "{f1d2d2f924e986ac86fdf7b36c94bcdf32beec15",
    "rpc-port": 9091,
    "rpc-url": "/transmission/",
    "rpc-username": "transmission",
    "rpc-whitelist": "127.0.0.1,::1",
    "rpc-whitelist-enabled": true,
    "speed-limit-down": 100,
    "speed-limit-down-enabled": false,
    "start-added-torrents": true,
    "umask": "022",
    "watch-dir": "/config/watch",
    "watch-dir-enabled": false
}
`,
		},
		keep: map[string][]string{
			"settings.json": {
				"{f1d2d2f924e986ac86fdf7b36c94bcdf32beec15",
				"/config/Incomplete",
				"http://www.example.com/blocklist",
				"/config/watch",
			},
		},
		garbage: map[string]string{"settings.json": "[1, 2]"},
	},
	"tautulli": {
		settings: map[string]any{"httpRoot": "/tautulli"},
		secrets:  map[string]string{"apiKeyFile": "apikey-MARK"},
		existing: map[string]string{
			"config.ini": "[General]\nhttp_port = 8181\napi_key = old\n[Monitoring]\nmonitoring_interval = 60\n",
		},
		keep:            map[string][]string{"config.ini": {"http_port = 8181", "[Monitoring]\nmonitoring_interval = 60"}},
		garbageAccepted: "config.ini is line-preserving INI: an unreadable line is the app's to judge, and the sealed keys are appended to their sections",
	},
	"jfa-go": {
		settings: map[string]any{
			"urlBase": "/jfa-go", "port": 8056,
			"publicUrl":      "https://box.example.com/jfa-go",
			"jellyfinServer": "http://jellyfin:8096",
			"jellyfinPublic": "https://jellyfin.box.example.com",
			"jellyfinUser":   "s5n",
		},
		secrets: map[string]string{"jellyfinPasswordFile": "jellyfin-pw-MARK"},
		existing: map[string]string{
			"config.ini": "[ui]\n; The subfolder jfa-go is reached at.\nurl_base = /jfa\nport = 9999\ntheme = Jellyfin (Dark)\nhelp_message = Ask me on IRC.\n\n[jellyfin]\nserver = http://jellyfin.local:8096\npublic_server = https://media.example.com:443\nusername = admin\npassword = hunter2\ntype = jellyfin\n\n[email]\nenabled = true\nsmtp_host = mail.example.com\n",
		},
		keep: map[string][]string{
			"config.ini": {
				"theme = Jellyfin (Dark)", "help_message = Ask me on IRC.",
				"enabled = true", "smtp_host = mail.example.com",
				"; The subfolder jfa-go is reached at.",
			},
		},
		garbageAccepted: "config.ini is gopkg.in/ini.v1's line-preserving INI: an unreadable line is the app's to judge, and the sealed keys are appended to their sections",
	},
	"sabnzbd": {
		settings: map[string]any{
			"urlBase": "/sabnzbd", "completeDir": "/data/downloads",
			"downloadDir": "/data/downloads/incomplete", "verifyXFF": false,
		},
		secrets: map[string]string{"apiKeyFile": "apikey-MARK"},
		existing: map[string]string{
			"sabnzbd.ini": "__version__ = 19\n__encoding__ = utf-8\n[misc]\nhost = 0.0.0.0\nport = 8080\nusername = \"\"\npassword = \"\"\napi_key = \"\"\nnzb_key = \"\"\ndownload_dir = Downloads/incomplete\ncomplete_dir = Downloads/complete\nurl_base = /old\nhost_whitelist = buildhost,\n[logging]\nlog_level = 1\nmax_log_size = 5242880\n",
		},
		keep: map[string][]string{
			"sabnzbd.ini": {"host = 0.0.0.0", "port = 8080", "host_whitelist = buildhost,", "[logging]\nlog_level = 1"},
		},
		garbage: map[string]string{"sabnzbd.ini": "not json"},
	},
	"syncthing": {
		settings: map[string]any{"guiPort": 8384, "syncPort": 32437, "folder": "/data/sync"},
		existing: map[string]string{
			"config.xml": `<configuration version="52">
    <device id="AAAAAAA-BBBBBBB-CCCCCCC-DDDDDDD-EEEEEEE-FFFFFFF-GGGGGGG-HHHHHHH" name="box"></device>
    <gui enabled="false"><address>127.0.0.1:8384</address><apikey>keepthiskey</apikey></gui>
    <options><listenAddress>default</listenAddress><relaysEnabled>true</relaysEnabled><localAnnounceEnabled>true</localAnnounceEnabled><natEnabled>true</natEnabled><startBrowser>true</startBrowser></options>
    <defaults><folder id="" label="" path="" type="sendreceive"></folder></defaults>
</configuration>
`,
		},
		keep: map[string][]string{
			"config.xml": {`id="AAAAAAA-BBBBBBB-CCCCCCC-DDDDDDD-EEEEEEE-FFFFFFF-GGGGGGG-HHHHHHH"`, `<apikey>keepthiskey</apikey>`, `<relaysEnabled>true</relaysEnabled>`},
		},
		garbage: map[string]string{"config.xml": "<not-xml"},
	},
	"qbittorrent": {
		settings: map[string]any{
			"username": "admin", "port": 8080,
			"preset": "1g", "libtorrent": "2.1",
			"authBypass": []string{"10.42.0.0/15"},
		},
		secrets: map[string]string{"passwordFile": "qbt-pw-MARK"},
		existing: map[string]string{
			"qBittorrent/qBittorrent.conf": "[AutoRun]\nenabled=false\n\n[BitTorrent]\nSession\\DefaultSavePath=/data/downloads\nSession\\Port=31111\n\n[LegalNotice]\nAccepted=true\n\n[Meta]\nMigrationVersion=12\n\n[Preferences]\nConnection\\ResolvePeerCountries=true\n\n[WebUI]\nPort=8080\n",
		},
		keep: map[string][]string{
			"qBittorrent/qBittorrent.conf": {
				"[AutoRun]\nenabled=false",
				"Session\\Port=31111",
				"MigrationVersion=12",
				"Connection\\ResolvePeerCountries=true",
			},
		},
		garbageAccepted: "qBittorrent.conf is line-preserving INI: unreadable lines are kept as they are, and Seal, SeedPreset and Seed edit only their own keys",
	},
	"rtorrent": {
		settings: map[string]any{"preset": "1g", "login": "liara"},
		existing: map[string]string{
			// The image's default, copied once into the login's own plugins.ini.
			"srv:conf/plugins.ini":      "[default]\nenabled = user-defined\n",
			"rtorrent.rc":               "# mine\nthrottle.max_peers.normal.set = 42\n",
			"rtorrent.preset.rc":        "# box preset light: seeded once, then yours to edit.\nthrottle.max_peers.normal.set = 7\n",
			"srv:conf/config.local.php": "<?php\n// old\n",
		},
		keep: map[string][]string{
			"rtorrent.rc":        {"# mine\nthrottle.max_peers.normal.set = 42"},
			"rtorrent.preset.rc": {"throttle.max_peers.normal.set = 7"},
		},
		garbageAccepted: "rTorrent's rc files are seeded once and never parsed, and config.local.php is generated over: a malformed file the person wrote is left alone rather than refused",
	},
}

func TestEverySeederHasAConformanceEntry(t *testing.T) {
	for _, name := range Names() {
		if _, ok := table[name]; !ok {
			t.Errorf("seeder %s has no conformance entry", name)
		}
	}
	for name, c := range table {
		if _, ok := Find(name); !ok {
			t.Errorf("conformance entry %s is not a registered seeder", name)
		}
		if (len(c.garbage) == 0) == (c.garbageAccepted == "") {
			t.Errorf("%s: set exactly one of garbage and garbageAccepted", name)
		}
	}
}

// subject is one seeder under test: its entry, its settings and the files they make.
type subject struct {
	conformance
	name        string
	settings    []byte
	declared    map[string]fs.FileMode
	once        map[string]bool
	imageWrites map[string]bool
	// rootNames is every root the app's files name, its copy sources' roots included.
	rootNames []string
	files     int
}

func TestConformance(t *testing.T) {
	checks := []struct {
		name string
		run  func(*testing.T, subject)
	}{
		{"fresh, then a second run changes nothing", checkFresh},
		{"a person's settings and mode survive", checkPersonKept},
		{"a file seeded once is left alone", checkOnce},
		{"a file the image writes first is refused when absent", checkExistingRefusedWhenAbsent},
		{"malformed input is refused and nothing is written", checkGarbage},
		{"a link is refused, not followed or replaced", checkLinks},
		{"an unknown settings field is refused", checkUnknownField},
	}
	for _, app := range All {
		t.Run(app.Name, func(t *testing.T) {
			s := subject{conformance: table[app.Name], name: app.Name, declared: map[string]fs.FileMode{}, once: map[string]bool{}, imageWrites: map[string]bool{}}
			s.settings = s.json(t, nil)
			files, err := app.Files(s.settings)
			if err != nil {
				t.Fatalf("settings refused: %v", err)
			}
			for _, f := range files {
				s.declared[label(f)] = f.Mode
				s.once[label(f)] = f.Once
				if f.Existing {
					s.imageWrites[label(f)] = true
				}
				// A copy's source is the image's, there before the seeder runs.
				if f.CopyFrom != nil {
					s.imageWrites[label(seed.File{Root: f.CopyFrom.Root, Name: f.CopyFrom.Name})] = true
					s.rootNames = appendRoot(s.rootNames, f.CopyFrom.Root)
				}
				s.rootNames = appendRoot(s.rootNames, f.Root)
			}
			s.files = len(files)
			for _, c := range checks {
				t.Run(c.name, func(t *testing.T) { c.run(t, s) })
			}
		})
	}
}

// fresh is a config root as a first start leaves it: empty, but for the files the app's
// image writes before the seeder runs, which hold the entry's existing content.
func (s subject) fresh(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name := range s.imageWrites {
		body, ok := s.existing[name]
		if !ok {
			t.Fatalf("%s is written by the image first: give it existing content", name)
		}
		put(t, dir, name, body, 0o640)
	}
	return dir
}

func checkFresh(t *testing.T, s subject) {
	dir := s.fresh(t)
	s.run(t, s.name, dir, s.settings)
	for name, mode := range s.declared {
		if s.imageWrites[name] {
			continue
		}
		if got := modeOf(t, dir, name); got != mode {
			t.Errorf("%s created %o, want %o", name, got, mode)
		}
	}
	before := snapshot(t, dir)
	out := s.run(t, s.name, dir, s.settings)
	if !equal(before, snapshot(t, dir)) {
		t.Errorf("second run rewrote bytes")
	}
	if strings.Count(out, " unchanged\n") != s.files {
		t.Errorf("second run reported a write:\n%s", out)
	}
}

func checkPersonKept(t *testing.T, s subject) {
	dir := t.TempDir()
	for name, body := range s.existing {
		put(t, dir, name, body, 0o640)
	}
	s.run(t, s.name, dir, s.settings)
	for name, keeps := range s.keep {
		got := read(t, dir, name)
		for _, k := range keeps {
			if !strings.Contains(got, k) {
				t.Errorf("%s lost %q:\n%s", name, k, got)
			}
		}
	}
	for name := range s.existing {
		if got := modeOf(t, dir, name); got != 0o640 {
			t.Errorf("%s mode %o, want the existing 0640", name, got)
		}
	}
	before := snapshot(t, dir)
	s.run(t, s.name, dir, s.settings)
	if !equal(before, snapshot(t, dir)) {
		t.Errorf("second run over a person's config rewrote bytes")
	}
}

func checkExistingRefusedWhenAbsent(t *testing.T, s subject) {
	for name := range s.imageWrites {
		dir := s.fresh(t)
		if err := os.Remove(pathOf(dir, name)); err != nil {
			t.Fatal(err)
		}
		before := snapshot(t, dir)
		if err := s.runErr(t, s.name, dir, s.settings); err == nil {
			t.Errorf("%s: absent, and the run succeeded", name)
		}
		if !equal(before, snapshot(t, dir)) {
			t.Errorf("%s: a refused run wrote", name)
		}
	}
}

func checkOnce(t *testing.T, s subject) {
	for name, once := range s.once {
		if !once {
			continue
		}
		dir := s.fresh(t)
		put(t, dir, name, "mine\n", 0o600)
		s.run(t, s.name, dir, s.settings)
		if got := read(t, dir, name); got != "mine\n" {
			t.Errorf("%s rewritten: %q", name, got)
		}
	}
}

func checkGarbage(t *testing.T, s subject) {
	for name, body := range s.garbage {
		dir := s.fresh(t)
		put(t, dir, name, body, 0o600)
		before := snapshot(t, dir)
		err := s.runErr(t, s.name, dir, s.settings)
		if err == nil {
			t.Fatalf("%s: garbage accepted", name)
		}
		s.noSecret(t, err.Error())
		if !equal(before, snapshot(t, dir)) {
			t.Errorf("%s: a refused run wrote", name)
		}
	}
}

func checkLinks(t *testing.T, s subject) {
	for name := range s.declared {
		dir, outside := t.TempDir(), t.TempDir()
		target := filepath.Join(outside, "target")
		if err := os.WriteFile(target, []byte("outside\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := pathOf(dir, name)
		if err := os.MkdirAll(filepath.Dir(link), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if err := s.runErr(t, s.name, dir, s.settings); err == nil {
			t.Errorf("%s: a link was accepted", name)
		}
		if fi, err := os.Lstat(link); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
			t.Errorf("%s: the link was replaced", name)
		}
		if b, _ := os.ReadFile(target); string(b) != "outside\n" {
			t.Errorf("%s: wrote through the link", name)
		}
	}
}

func checkUnknownField(t *testing.T, s subject) {
	app, _ := Find(s.name)
	if _, err := app.Files(s.json(t, map[string]any{"noSuchField": 1})); err == nil {
		t.Error("unknown field accepted")
	}
}

// The test's layout: one directory per root under the test's dir, and a file named by
// its label (root:name, or name under the config root).
func label(f seed.File) string {
	if f.Root == "" || f.Root == seed.Config {
		return f.Name
	}
	return f.Root + ":" + f.Name
}

func pathOf(dir, label string) string {
	root, name, ok := strings.Cut(label, ":")
	if !ok {
		root, name = seed.Config, label
	}
	return filepath.Join(dir, root, filepath.FromSlash(name))
}

// roots gives each root the app names its own directory under dir, created.
func roots(t *testing.T, dir string, names []string) seed.Roots {
	t.Helper()
	r := seed.Roots{}
	for _, name := range appendRoot(names, seed.Config) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(p, 0o750); err != nil {
			t.Fatal(err)
		}
		r[name] = p
	}
	return r
}

func appendRoot(names []string, name string) []string {
	if name == "" {
		name = seed.Config
	}
	for _, n := range names {
		if n == name {
			return names
		}
	}
	return append(names, name)
}

// json renders the entry's settings with each secret written to a file.
func (c conformance) json(t *testing.T, extra map[string]any) []byte {
	t.Helper()
	m := map[string]any{}
	for k, v := range c.settings {
		m[k] = v
	}
	keys := t.TempDir()
	for field, value := range c.secrets {
		p := filepath.Join(keys, field)
		if err := os.WriteFile(p, []byte(value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		m[field] = p
	}
	for k, v := range extra {
		m[k] = v
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (c subject) run(t *testing.T, name, dir string, settings []byte) string {
	t.Helper()
	app, _ := Find(name)
	var out bytes.Buffer
	if err := app.Run(roots(t, dir, c.rootNames), settings, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	c.noSecret(t, out.String())
	return out.String()
}

func (c subject) runErr(t *testing.T, name, dir string, settings []byte) error {
	t.Helper()
	app, _ := Find(name)
	var out bytes.Buffer
	err := app.Run(roots(t, dir, c.rootNames), settings, &out)
	c.noSecret(t, out.String())
	return err
}

func (c conformance) noSecret(t *testing.T, s string) {
	t.Helper()
	for field, v := range c.secrets {
		if strings.Contains(s, v) {
			t.Errorf("output carries the %s value:\n%s", field, s)
		}
	}
}

func put(t *testing.T, dir, name, body string, mode fs.FileMode) {
	t.Helper()
	p := pathOf(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(pathOf(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func modeOf(t *testing.T, dir, name string) fs.FileMode {
	t.Helper()
	fi, err := os.Stat(pathOf(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// snapshot is every file under dir with its bytes and mode.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	m := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		m[p] = fi.Mode().String() + "\x00" + string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func equal(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	ka := make([]string, 0, len(a))
	for k := range a {
		ka = append(ka, k)
	}
	sort.Strings(ka)
	for _, k := range ka {
		if a[k] != b[k] {
			return false
		}
	}
	return true
}
