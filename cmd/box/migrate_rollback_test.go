package main

import (
	"flag"
	"reflect"
	"testing"

	"github.com/swizzin/s5n/internal/migrate/bundle"
)

func TestMigrateApplyFlagSetHasRollback(t *testing.T) {
	fs := flag.NewFlagSet("migrate apply", flag.ContinueOnError)
	o := addMigrateApplyFlags(fs)
	if o.rollback == nil {
		t.Fatal("migrate apply has no --rollback flag")
	}
	if err := fs.Parse([]string{"--rollback", "snapshot.tar.gz"}); err != nil {
		t.Fatalf("parse --rollback: %v", err)
	}
	if !*o.rollback {
		t.Error("--rollback parsed false")
	}
	if got := fs.Arg(0); got != "snapshot.tar.gz" {
		t.Errorf("snapshot argument = %q", got)
	}
}

// TestRollbackUnitsSkipsTemplates: swizzin records template units beside the
// enabled instances; the restart suggestion names only the instances.
func TestRollbackUnitsSkipsTemplates(t *testing.T) {
	opened := &bundle.Opened{Source: map[string][]byte{
		"systemd/units": []byte("nginx.service enabled\nqbittorrent@.service present\nqbittorrent@alice.service enabled\nrtorrent@.service present\nrtorrent@alice.service enabled\nsonarr.service enabled\n"),
	}}
	got := rollbackUnits(opened)
	want := []string{"nginx.service", "qbittorrent@alice.service", "rtorrent@alice.service", "sonarr.service"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rollbackUnits = %v, want %v", got, want)
	}
}
