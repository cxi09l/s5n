package main

import (
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/release"
	"github.com/swizzin/s5n/internal/update"
)

// TestApplyRefusesAnInstallBelowTheInstallFloor: below the floor box changes
// nothing and points at the one command that steps the install over it.
func TestApplyRefusesAnInstallBelowTheInstallFloor(t *testing.T) {
	flags := applyFlagsFor(t, "--chart-repo", testChartRepo)
	order := &applyOrder{}
	charts := &recordingCharts{}
	state := release.ReleaseState{Exists: true, ChartVersion: "0.5.0", Revision: 4, Status: "deployed"}

	_, err := runApplyPlan(t, flags.options(), order, charts, state)
	if err == nil {
		t.Fatal("apply accepted an install below the box's floor")
	}
	if !strings.Contains(err.Error(), "install floor "+update.InstallFloor) || !strings.Contains(err.Error(), "box update") {
		t.Fatalf("refusal = %q, want the install floor and box update named", err)
	}
	if got, want := order.got(), "release"; got != want {
		t.Fatalf("calls = %q, want only %q: nothing changes below the floor", got, want)
	}
	if len(charts.refs) != 0 {
		t.Fatalf("the chart source was asked for %+v below the floor", charts.refs)
	}
}

// TestKeptVersionOnAFreshHostIsNotBelowTheFloor: a host with no installed release
// has nothing for the floor to refuse, so a fresh apply and migrate apply pass.
func TestKeptVersionOnAFreshHostIsNotBelowTheFloor(t *testing.T) {
	for _, cmd := range []string{"apply", "migrate apply"} {
		got, err := keptVersion(cmd, "", release.ReleaseState{})
		if err != nil {
			t.Fatalf("%s on a host with no install: %v", cmd, err)
		}
		if got != "" {
			t.Fatalf("%s on a host with no install asked for %q, want the newest (empty)", cmd, got)
		}
	}
}

func TestApplyKeepsTheReleaseAtTheFloor(t *testing.T) {
	flags := applyFlagsFor(t, "--chart-repo", testChartRepo)
	order := &applyOrder{}
	charts := &recordingCharts{}
	state := release.ReleaseState{Exists: true, ChartVersion: update.InstallFloor, Revision: 4, Status: "deployed"}

	opts, err := runApplyPlan(t, flags.options(), order, charts, state)
	if err != nil {
		t.Fatalf("apply at the floor: %v", err)
	}
	if opts.ChartVersion != update.InstallFloor {
		t.Fatalf("apply asked for %q, want the installed floor release %q", opts.ChartVersion, update.InstallFloor)
	}
}
