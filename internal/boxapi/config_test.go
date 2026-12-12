package boxapi

import (
	"strings"
	"testing"
)

// goodConfig is what the chart renders for a small box: two apps, one served under a
// path and one at a host of its own, each with the Service whose endpoints decide it.
const goodConfig = `{
  "host": "box.example.com",
  "s5n": "0.9.0",
  "logout": "/auth/logout",
  "theme": "catppuccin-mocha",
  "apps": [
    {
      "id": "sonarr",
      "app": "sonarr",
      "title": "Sonarr",
      "group": "library",
      "href": "/sonarr",
      "version": "4.0.15",
      "service": "sonarr"
    },
    {
      "id": "sonarr-4k",
      "app": "sonarr",
      "title": "Sonarr 4K",
      "group": "library",
      "href": "/sonarr-4k",
      "service": "sonarr-4k"
    },
    {
      "id": "plex",
      "app": "plex",
      "title": "Plex",
      "group": "media",
      "href": "https://plex.example.com",
      "service": "plex"
    }
  ]
}`

func TestParseReadsTheChartsConfig(t *testing.T) {
	cfg, err := Parse([]byte(goodConfig), "apps.json")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cfg.Host != "box.example.com" || cfg.S5N != "0.9.0" || cfg.Logout != "/auth/logout" {
		t.Fatalf("config = %+v, want the box's name, release and sign-out", cfg)
	}
	if cfg.Theme != "catppuccin-mocha" {
		t.Fatalf("theme = %q, want the palette the values file names", cfg.Theme)
	}
	if len(cfg.Apps) != 3 {
		t.Fatalf("apps = %d, want 3", len(cfg.Apps))
	}
	// A digest-only pin carries no version, and the second instance is the same app.
	if v := cfg.Apps[1].Version; v != "" {
		t.Fatalf("sonarr-4k version = %q, want it absent", v)
	}
	if got := cfg.Apps[1].Service; got != "sonarr-4k" {
		t.Fatalf("sonarr-4k service = %q, want the Service whose endpoints it reads", got)
	}
}

// The contract is the file the chart and bento both read, so a config that would show an
// app nowhere or watch a stranger's Service is refused here rather than at a viewer.
func TestParseRefusesWhatTheContractRefuses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(string) string
		wants string
	}{
		{"no id", func(s string) string { return strings.Replace(s, `"id": "sonarr"`, `"id": ""`, 1) }, "apps[0].id"},
		{"id with capitals", func(s string) string { return strings.Replace(s, `"id": "sonarr"`, `"id": "Sonarr"`, 1) }, "is not a DNS label"},
		{"id twice", func(s string) string { return strings.Replace(s, `"id": "sonarr-4k"`, `"id": "sonarr"`, 1) }, "is listed twice"},
		{"no app", func(s string) string { return strings.Replace(s, `"app": "plex"`, `"app": ""`, 1) }, "apps[2].app"},
		{"no title", func(s string) string { return strings.Replace(s, `"title": "Plex"`, `"title": " "`, 1) }, "apps[2].title"},
		{"unknown group", func(s string) string { return strings.Replace(s, `"group": "media"`, `"group": "sounds"`, 1) }, "apps[2].group"},
		{"relative href", func(s string) string { return strings.Replace(s, `"href": "/sonarr"`, `"href": "sonarr"`, 1) }, "apps[0].href"},
		{"plain-http href", func(s string) string {
			return strings.Replace(s, `"href": "https://plex.example.com"`, `"href": "http://plex.example.com"`, 1)
		}, "apps[2].href"},
		{"no service", func(s string) string {
			return strings.Replace(s, `"service": "plex"`, `"service": ""`, 1)
		}, "apps[2].service"},
		{"a service that is no name", func(s string) string {
			return strings.Replace(s, `"service": "plex"`, `"service": "Plex"`, 1)
		}, "apps[2].service"},
		{"one service for two apps", func(s string) string {
			return strings.Replace(s, `"service": "sonarr-4k"`, `"service": "sonarr"`, 1)
		}, "apps[1].service"},
		{"a key the contract does not have", func(s string) string { return strings.Replace(s, `"title": "Plex"`, `"name": "Plex"`, 1) }, "unknown field"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.edit(goodConfig)), "apps.json")
			if err == nil {
				t.Fatal("the config was accepted")
			}
			if !strings.Contains(err.Error(), tc.wants) {
				t.Fatalf("error does not name %q: %v", tc.wants, err)
			}
		})
	}
}

// Every problem in one file is reported at once, in the file's order: the chart writes
// this file, and one run should be one fix.
func TestValidateReportsEveryProblemInOrder(t *testing.T) {
	cfg := &Config{Apps: []App{
		{ID: "Bad", App: "sonarr", Title: "Sonarr", Group: "library", Href: "/sonarr", Service: "sonarr"},
		{ID: "radarr", App: "radarr", Title: "Radarr", Group: "nope", Href: "/radarr", Service: "radarr"},
	}}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("the config was accepted")
	}
	lines := strings.Split(err.Error(), "\n")
	if len(lines) != 2 {
		t.Fatalf("problems = %d, want 2:\n%s", len(lines), err)
	}
	if !strings.HasPrefix(lines[0], "apps[0].id:") || !strings.HasPrefix(lines[1], "apps[1].group:") {
		t.Fatalf("problems are out of order:\n%s", err)
	}
}

// A file the disk no longer holds is the loader's own error, not a validation problem: the
// caller decides whether the last good config stays.
func TestLoadNamesTheFileItCannotRead(t *testing.T) {
	_, err := Load("testdata/absent.json")
	if err == nil || !strings.Contains(err.Error(), "absent.json") {
		t.Fatalf("load of a missing file: %v", err)
	}
}
