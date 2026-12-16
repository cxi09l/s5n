package jfaconf

// seed_test.go drives jfa-go's config init container: the chart's prefix, port, Jellyfin
// addresses and account reach config.ini before the app reads it, and every other key
// the person set survives. What every seeder must do is the seeders conformance table's.

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/seed"
)

// existing is a config.ini a jfa-go 0.6.0 wrote: the generator's comments and
// spacing, the source's own Jellyfin address, and settings the chart does not own.
const existing = `[ui]
; The subfolder jfa-go is reached at.
url_base = /jfa
port = 9999
theme = Jellyfin (Dark)
help_message = Ask me on IRC.

[jellyfin]
server = http://jellyfin.local:8096
public_server = https://media.example.com:443
username = admin
password = hunter2
type = jellyfin

[email]
enabled = true
smtp_host = mail.example.com
`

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
		"urlBase":        "/jfa-go",
		"port":           8056,
		"publicUrl":      "https://box.example.com/jfa-go",
		"jellyfinServer": "http://jellyfin:8096",
		"jellyfinPublic": "https://jellyfin.box.example.com",
		"jellyfinUser":   "s5n",
	}
	for k, v := range extra {
		settings[k] = v
	}
	if _, ok := settings["jellyfinPasswordFile"]; !ok {
		p := filepath.Join(keys, "jellyfinPasswordFile")
		if err := os.WriteFile(p, []byte("boxpassword1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		settings["jellyfinPasswordFile"] = p
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return App.Run(seed.Roots{seed.Config: conf}, raw, io.Discard)
}

// The chart owns the prefix, the port, the two Jellyfin addresses and the account
// it signs in with; everything else in the file is the person's and survives.
func TestSeedWritesOnlyTheKeysTheChartOwns(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "config", "config.ini")
	if err := os.MkdirAll(filepath.Dir(conf), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSeed(t, dir, nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	out := readFile(t, conf)
	doc := parse([]byte(out))
	for _, want := range []struct{ section, key, value string }{
		{"ui", "url_base", "/jfa-go"},
		{"ui", "port", "8056"},
		{"ui", "jfa_url", "https://box.example.com/jfa-go"},
		{"ui", "redirect_url", "https://jellyfin.box.example.com"},
		{"jellyfin", "server", "http://jellyfin:8096"},
		{"jellyfin", "public_server", "https://jellyfin.box.example.com"},
		{"jellyfin", "username", "s5n"},
		{"jellyfin", "password", "boxpassword1"},
		{"jellyfin", "type", "jellyfin"},
		{"jellyfin", "client", "jfa-go"},
		{"ui", "jellyfin_login", "true"},
		{"ui", "admin_only", "true"},
	} {
		if got := doc.get(want.section, want.key); got != want.value {
			t.Errorf("[%s] %s = %q, want %q", want.section, want.key, got, want.value)
		}
	}
	for _, kept := range []struct{ section, key, value string }{
		{"ui", "theme", "Jellyfin (Dark)"},
		{"ui", "help_message", "Ask me on IRC."},
		{"email", "enabled", "true"},
		{"email", "smtp_host", "mail.example.com"},
	} {
		if got := doc.get(kept.section, kept.key); got != kept.value {
			t.Errorf("[%s] %s = %q, want the source's %q", kept.section, kept.key, got, kept.value)
		}
	}
	if strings.Contains(out, "hunter2") {
		t.Error("the source's Jellyfin password survived: the chart signs in with its own account")
	}
	if !strings.Contains(out, "; The subfolder jfa-go is reached at.") {
		t.Error("the run dropped a comment the file's writer made")
	}
}

// A first start has no config.ini: jfa-go would put its setup wizard on the port
// instead, so the seeder writes every section it needs.
func TestSeedWritesASectionThatIsNotThere(t *testing.T) {
	dir := t.TempDir()
	if err := runSeed(t, dir, nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	doc := parse([]byte(readFile(t, filepath.Join(dir, "config", "config.ini"))))
	if got := doc.get("jellyfin", "server"); got != "http://jellyfin:8096" {
		t.Fatalf("[jellyfin] server = %q", got)
	}
	if got := doc.get("ui", "port"); got != "8056" {
		t.Fatalf("[ui] port = %q", got)
	}
}

// A value ini cannot hold on one line is a password the app would read as a
// different, shorter one: the seeder refuses instead.
func TestSeedRefusesAValueAcrossLines(t *testing.T) {
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	if err := os.MkdirAll(keys, 0o750); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(keys, "bad")
	if err := os.WriteFile(p, []byte("two\nlines"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := runSeed(t, dir, map[string]any{"jellyfinPasswordFile": p})
	if !errors.Is(err, ErrValue) {
		t.Fatalf("err = %v, want ErrValue", err)
	}
}

// Without the server, the account or its password the seeder refuses: a run that wrote
// the rest would leave the source's old administrator in place.
func TestSeedRefusesAMissingAccount(t *testing.T) {
	for _, key := range []string{"jellyfinServer", "jellyfinUser", "jellyfinPasswordFile"} {
		t.Run(key, func(t *testing.T) {
			dir := t.TempDir()
			conf := filepath.Join(dir, "config", "config.ini")
			if err := os.MkdirAll(filepath.Dir(conf), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(conf, []byte(existing), 0o600); err != nil {
				t.Fatal(err)
			}
			err := runSeed(t, dir, map[string]any{key: ""})
			if err == nil || !strings.Contains(err.Error(), key+" is required") {
				t.Fatalf("err = %v, want %s is required", err, key)
			}
			if got := readFile(t, conf); got != existing {
				t.Errorf("config.ini changed:\n%s", got)
			}
		})
	}
}

// A plain install may name no host: the file keeps what it had rather than an
// address with an empty name.
func TestSeedSkipsThePublicURLsWhenTheBoxHasNoName(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "config", "config.ini")
	if err := os.MkdirAll(filepath.Dir(conf), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSeed(t, dir, map[string]any{"publicUrl": "", "jellyfinPublic": ""}); err != nil {
		t.Fatalf("run: %v", err)
	}
	doc := parse([]byte(readFile(t, conf)))
	if got := doc.get("ui", "jfa_url"); got != "" {
		t.Errorf("[ui] jfa_url = %q, want the key unwritten", got)
	}
	if got := doc.get("ui", "redirect_url"); got != "" {
		t.Errorf("[ui] redirect_url = %q, want the key unwritten", got)
	}
	if got := doc.get("jellyfin", "public_server"); got != "https://media.example.com:443" {
		t.Errorf("[jellyfin] public_server = %q, want the source's value left alone", got)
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
