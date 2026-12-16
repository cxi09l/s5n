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
	"tautulli": {
		settings: map[string]any{"httpRoot": "/tautulli"},
		secrets:  map[string]string{"apiKeyFile": "apikey-MARK"},
		existing: map[string]string{
			"config.ini": "[General]\nhttp_port = 8181\napi_key = old\n[Monitoring]\nmonitoring_interval = 60\n",
		},
		keep:            map[string][]string{"config.ini": {"http_port = 8181", "[Monitoring]\nmonitoring_interval = 60"}},
		garbageAccepted: "config.ini is line-preserving INI: an unreadable line is the app's to judge, and the sealed keys are appended to their sections",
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

func TestConformance(t *testing.T) {
	for _, app := range All {
		c := table[app.Name]
		t.Run(app.Name, func(t *testing.T) {
			settings := c.json(t, nil)
			files, err := app.Files(settings)
			if err != nil {
				t.Fatalf("settings refused: %v", err)
			}
			declared := map[string]fs.FileMode{}
			once := map[string]bool{}
			for _, f := range files {
				declared[f.Name] = f.Mode
				once[f.Name] = f.Once
			}

			t.Run("fresh, then a second run changes nothing", func(t *testing.T) {
				dir := t.TempDir()
				out := c.run(t, app.Name, dir, settings, nil)
				for name, mode := range declared {
					if got := modeOf(t, dir, name); got != mode {
						t.Errorf("%s created %o, want %o", name, got, mode)
					}
				}
				before := snapshot(t, dir)
				out += c.run(t, app.Name, dir, settings, nil)
				if after := snapshot(t, dir); !equal(before, after) {
					t.Errorf("second run rewrote bytes")
				}
				if strings.Count(out, " unchanged\n") != len(files) {
					t.Errorf("second run reported a write:\n%s", out)
				}
			})

			t.Run("a person's settings and mode survive", func(t *testing.T) {
				dir := t.TempDir()
				for name, body := range c.existing {
					put(t, dir, name, body, 0o640)
				}
				c.run(t, app.Name, dir, settings, nil)
				for name, keeps := range c.keep {
					got := read(t, dir, name)
					for _, k := range keeps {
						if !strings.Contains(got, k) {
							t.Errorf("%s lost %q:\n%s", name, k, got)
						}
					}
				}
				for name := range c.existing {
					if got := modeOf(t, dir, name); got != 0o640 {
						t.Errorf("%s mode %o, want the existing 0640", name, got)
					}
				}
				before := snapshot(t, dir)
				c.run(t, app.Name, dir, settings, nil)
				if !equal(before, snapshot(t, dir)) {
					t.Errorf("second run over a person's config rewrote bytes")
				}
			})

			t.Run("a file seeded once is left alone", func(t *testing.T) {
				for name := range once {
					if !once[name] {
						continue
					}
					dir := t.TempDir()
					put(t, dir, name, "mine\n", 0o600)
					c.run(t, app.Name, dir, settings, nil)
					if got := read(t, dir, name); got != "mine\n" {
						t.Errorf("%s rewritten: %q", name, got)
					}
				}
			})

			t.Run("malformed input is refused and nothing is written", func(t *testing.T) {
				for name, body := range c.garbage {
					dir := t.TempDir()
					put(t, dir, name, body, 0o600)
					before := snapshot(t, dir)
					err := c.runErr(t, app.Name, dir, settings)
					if err == nil {
						t.Fatalf("%s: garbage accepted", name)
					}
					c.noSecret(t, err.Error())
					if !equal(before, snapshot(t, dir)) {
						t.Errorf("%s: a refused run wrote", name)
					}
				}
			})

			t.Run("a link is refused, not followed or replaced", func(t *testing.T) {
				for name := range declared {
					dir, outside := t.TempDir(), t.TempDir()
					target := filepath.Join(outside, "target")
					if err := os.WriteFile(target, []byte("outside\n"), 0o600); err != nil {
						t.Fatal(err)
					}
					link := filepath.Join(dir, filepath.FromSlash(name))
					if err := os.MkdirAll(filepath.Dir(link), 0o750); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(target, link); err != nil {
						t.Fatal(err)
					}
					if err := c.runErr(t, app.Name, dir, settings); err == nil {
						t.Errorf("%s: a link was accepted", name)
					}
					if fi, err := os.Lstat(link); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
						t.Errorf("%s: the link was replaced", name)
					}
					if b, _ := os.ReadFile(target); string(b) != "outside\n" {
						t.Errorf("%s: wrote through the link", name)
					}
				}
			})

			t.Run("an unknown settings field is refused", func(t *testing.T) {
				if _, err := app.Files(c.json(t, map[string]any{"noSuchField": 1})); err == nil {
					t.Error("unknown field accepted")
				}
			})
		})
	}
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

func (c conformance) run(t *testing.T, name, dir string, settings []byte, _ any) string {
	t.Helper()
	app, _ := Find(name)
	var out bytes.Buffer
	if err := app.Run(dir, settings, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	c.noSecret(t, out.String())
	return out.String()
}

func (c conformance) runErr(t *testing.T, name, dir string, settings []byte) error {
	t.Helper()
	app, _ := Find(name)
	var out bytes.Buffer
	err := app.Run(dir, settings, &out)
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
	p := filepath.Join(dir, filepath.FromSlash(name))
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
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func modeOf(t *testing.T, dir, name string) fs.FileMode {
	t.Helper()
	fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name)))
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
