package seeders

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// seedInclude is how the chart renders a config init container. The app is a literal, so
// the chart's seeders can be read off the templates.
var seedInclude = regexp.MustCompile(`include "s5n\.seed"\s*\(dict\s+"root"\s+\$root\s+"inst"\s+\$inst\s+"app"\s+"([a-z0-9-]+)"`)

// oldSubcommand is an init container's argument naming a per-app config command, which
// s5n seed replaced.
var oldSubcommand = regexp.MustCompile(`(?m)^\s*- [a-z0-9]+-config\s*$`)

// The chart and this list must name the same apps: a seeder the chart never runs is dead
// code, and an init container naming an app with no seeder fails at its first start.
func TestTheChartRunsEverySeederAndNoOther(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "..", "charts", "s5n", "templates", "*.yaml"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no templates: %v", err)
	}
	inChart := map[string]bool{}
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		found := seedInclude.FindAllStringSubmatch(text, -1)
		if n := strings.Count(text, `include "s5n.seed"`); n != len(found) {
			t.Errorf("%s: %d s5n.seed includes, %d in the form (dict \"root\" $root \"inst\" $inst \"app\" \"<app>\" ...)", filepath.Base(p), n, len(found))
		}
		for _, m := range found {
			inChart[m[1]] = true
		}
		for _, m := range oldSubcommand.FindAllString(text, -1) {
			t.Errorf("%s: an init container still runs %s; s5n seed replaced it", filepath.Base(p), strings.TrimSpace(m))
		}
	}
	var missing, extra []string
	for _, name := range Names() {
		if !inChart[name] {
			missing = append(missing, name)
		}
		delete(inChart, name)
	}
	for name := range inChart {
		extra = append(extra, name)
	}
	sort.Strings(extra)
	if len(missing) > 0 {
		t.Errorf("seeders the chart never runs: %v", missing)
	}
	if len(extra) > 0 {
		t.Errorf("init containers naming no seeder: %v", extra)
	}
}
