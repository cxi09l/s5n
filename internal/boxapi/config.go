// Package boxapi is the read-only API the box's dashboard reads: the app list, the person
// the edge signed in, each app's status as Server-Sent Events, and the page itself. The
// contract it serves is contract/box-api-v1.schema.json, which bento generates its types
// from.
//
// The API's answers are memory: the config is read once and re-read by a watcher, both
// answers are bytes a request writes, and one watcher follows every app's endpoints
// however many viewers subscribe. The page is the files one release bakes into the image,
// read from the disk and never listed.
package boxapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Config is the file the chart renders into the dashboard's ConfigMap and mounts at
// --config: the box's name and release, where sign-out goes, the theme the page starts in,
// and every app the dashboard lists with the Service its status comes from.
type Config struct {
	Host   string `json:"host"`
	S5N    string `json:"s5n"`
	Logout string `json:"logout"`
	Theme  string `json:"theme,omitempty"`
	Apps   []App  `json:"apps"`
}

// App is one instance the dashboard lists. Service is the API's alone and never reaches a
// viewer; every other key is the contract's.
type App struct {
	ID      string `json:"id"`
	App     string `json:"app"`
	Title   string `json:"title"`
	Group   string `json:"group"`
	Href    string `json:"href"`
	Version string `json:"version,omitempty"`
	Service string `json:"service"`
}

// groups are the catalog groups the contract allows, and the order the dashboard shows
// them in.
var groups = []string{"torrent", "usenet", "indexers", "library", "media", "tools"}

// dnsLabel is the contract's pattern for an app and an instance: a name a Service can
// carry.
var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// Load reads and validates one config file.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data, path)
}

// Parse decodes and validates one config. It is strict: a key the contract does not have
// is a typo, and a Service the API cannot select would be an app that never answers.
func Parse(data []byte, path string) (*Config, error) {
	var c Config
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%s:\n%w", path, err)
	}
	return &c, nil
}

// Validate checks a config against the contract, and names every problem in the file's
// order: the chart is the only writer, so one run should be one fix.
func (c *Config) Validate() error {
	var problems []string
	seen := make(map[string]bool, len(c.Apps))
	seenService := make(map[string]bool, len(c.Apps))
	for i, a := range c.Apps {
		at := fmt.Sprintf("apps[%d]", i)
		switch {
		case !dnsLabel.MatchString(a.ID):
			problems = append(problems, at+".id: "+strconv.Quote(a.ID)+" is not a DNS label")
		case seen[a.ID]:
			problems = append(problems, at+".id: "+strconv.Quote(a.ID)+" is listed twice")
		}
		seen[a.ID] = true
		if !dnsLabel.MatchString(a.App) {
			problems = append(problems, at+".app: "+strconv.Quote(a.App)+" is not a catalog app name")
		}
		if strings.TrimSpace(a.Title) == "" {
			problems = append(problems, at+".title: is empty; the dashboard shows it")
		}
		if !contains(groups, a.Group) {
			problems = append(problems, at+".group: "+strconv.Quote(a.Group)+" is not one of "+strings.Join(groups, ", "))
		}
		if !strings.HasPrefix(a.Href, "/") && !strings.HasPrefix(a.Href, "https://") {
			problems = append(problems, at+".href: "+strconv.Quote(a.Href)+" is neither a path on this host nor an https address")
		}
		switch {
		case !dnsLabel.MatchString(a.Service):
			problems = append(problems, at+".service: "+strconv.Quote(a.Service)+" is not a Service name")
		case seenService[a.Service]:
			problems = append(problems, at+".service: "+strconv.Quote(a.Service)+" is named twice")
		}
		seenService[a.Service] = true
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "\n"))
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
