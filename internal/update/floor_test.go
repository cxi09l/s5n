package update

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/release"
)

func pub(version, minBox string) release.Published {
	return release.Published{Version: version, MinBox: minBox}
}

func TestValidateFloorHistory(t *testing.T) {
	two := []FloorRaise{
		{Floor: "0.9.0", Stone: "0.8.25"},
		{Floor: "1.0.0", Stone: "0.9.30"},
	}
	cases := []struct {
		name    string
		history []FloorRaise
		floor   string
		wantErr string
	}{
		{name: "empty today", history: nil, floor: "0.6.0"},
		{name: "two raises", history: two, floor: "1.0.0"},
		{name: "floor does not rise", history: []FloorRaise{{Floor: "0.9.0", Stone: "0.8.25"}, {Floor: "0.9.0", Stone: "0.9.30"}}, floor: "0.9.0", wantErr: "does not rise"},
		{name: "floor falls", history: []FloorRaise{{Floor: "0.9.0", Stone: "0.8.25"}, {Floor: "0.8.5", Stone: "0.9.30"}}, floor: "0.8.5", wantErr: "does not rise"},
		{name: "stone is not newer", history: []FloorRaise{{Floor: "0.9.0", Stone: "0.8.25"}, {Floor: "1.0.0", Stone: "0.8.25"}}, floor: "1.0.0", wantErr: "not newer"},
		{name: "floor is not a version", history: []FloorRaise{{Floor: "next", Stone: "0.8.25"}}, floor: "next", wantErr: "floor \"next\" is not a version"},
		{name: "stone is not a version", history: []FloorRaise{{Floor: "0.9.0", Stone: "latest"}}, floor: "0.9.0", wantErr: "stone \"latest\" is not a version"},
		{name: "last floor is not the install floor", history: two, floor: "0.9.0", wantErr: "not the last raised floor"},
		{name: "raised with no row", history: nil, floor: "0.7.0", wantErr: "no stepping stone"},
		{name: "first row does not rise", history: []FloorRaise{{Floor: "0.6.0", Stone: "0.5.9"}}, floor: "0.6.0", wantErr: "does not rise above 0.6.0"},
		{name: "install floor is not a version", floor: "soon", wantErr: "install floor \"soon\" is not a version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateFloorHistory(tc.history, tc.floor)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateFloorHistory: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateFloorHistory = %v, want an error naming %q", err, tc.wantErr)
			}
		})
	}
}

// TestTheShippedFloorTable validates the table box actually compiles in.
func TestTheShippedFloorTable(t *testing.T) {
	if err := ValidateFloorHistory(FloorHistory, InstallFloor); err != nil {
		t.Fatalf("the shipped floor table: %v", err)
	}
}

// TestInstallFloorIsTheChartsUpgradeFrom keeps the box constant and the chart
// annotation from drifting apart.
func TestInstallFloorIsTheChartsUpgradeFrom(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "charts", "s5n", "Chart.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), release.UpgradeFromAnnotation+":")
		if !ok {
			continue
		}
		got := strings.Trim(strings.TrimSpace(rest), `"`)
		if got != InstallFloor {
			t.Fatalf("box's InstallFloor is %s but the chart's %s is %s", InstallFloor, release.UpgradeFromAnnotation, got)
		}
		return
	}
	t.Fatalf("charts/s5n/Chart.yaml has no %s annotation", release.UpgradeFromAnnotation)
}

func TestCheckInstallFloor(t *testing.T) {
	for _, tc := range []struct {
		installed string
		refused   bool
	}{
		{installed: "0.5.9", refused: true},
		{installed: "0.6.0"},
		{installed: "0.8.0"},
	} {
		err := CheckInstallFloor(tc.installed)
		if tc.refused {
			if err == nil || !strings.Contains(err.Error(), "install floor "+InstallFloor) || !strings.Contains(err.Error(), "box update") {
				t.Fatalf("CheckInstallFloor(%s) = %v, want the floor refusal naming box update", tc.installed, err)
			}
		} else if err != nil {
			t.Fatalf("CheckInstallFloor(%s) = %v, want nil", tc.installed, err)
		}
	}
}

func TestPlanStones(t *testing.T) {
	twoRaises := []FloorRaise{
		{Floor: "0.9.0", Stone: "0.8.25"},
		{Floor: "1.0.0", Stone: "0.9.30"},
	}
	twoReleases := []release.Published{
		pub("0.9.0", "0.8.0"),
		pub("0.9.30", "0.8.25"),
		pub("1.0.0", "0.9.0"),
		pub("1.1.0", "1.0.0"),
	}
	cases := []struct {
		name      string
		installed string
		floor     string
		history   []FloorRaise
		releases  []release.Published
		want      []StoneStep
		wantErr   string
	}{
		{
			name:      "at the floor runs no stone",
			installed: "0.6.0",
			floor:     "0.6.0",
			want:      nil,
		},
		{
			name:      "above the floor runs no stone",
			installed: "0.8.0",
			floor:     "0.6.0",
			want:      nil,
		},
		{
			name:      "below the floor with no recorded stone refuses",
			installed: "0.5.0",
			floor:     "0.6.0",
			wantErr:   "no stepping stone takes release",
		},
		{
			name:      "one raise picks its stone and reach",
			installed: "0.6.0",
			floor:     "0.9.0",
			history:   twoRaises[:1],
			releases: []release.Published{
				pub("0.9.0", "0.8.0"),
				pub("0.9.9", "0.8.25"),
				pub("0.9.10", "0.8.26"),
			},
			want: []StoneStep{{Installed: "0.6.0", Stone: "0.8.25", Floor: "0.9.0", Reach: "0.9.9"}},
		},
		{
			name:      "two raises take two stones and re-read the reach each time",
			installed: "0.8.0",
			floor:     "1.0.0",
			history:   twoRaises,
			releases:  twoReleases,
			want: []StoneStep{
				{Installed: "0.8.0", Stone: "0.8.25", Floor: "0.9.0", Reach: "0.9.30"},
				{Installed: "0.9.30", Stone: "0.9.30", Floor: "1.0.0", Reach: "1.0.0"},
			},
		},
		{
			name:      "an install between the two floors picks the second stone only",
			installed: "0.9.1",
			floor:     "1.0.0",
			history:   twoRaises,
			releases:  twoReleases,
			want: []StoneStep{
				{Installed: "0.9.1", Stone: "0.9.30", Floor: "1.0.0", Reach: "1.0.0"},
			},
		},
		{
			name:      "a reach below the floor it must cross refuses",
			installed: "0.6.0",
			floor:     "0.9.0",
			history:   twoRaises[:1],
			releases: []release.Published{
				pub("0.8.27", "0.8.0"),
			},
			wantErr: "below the floor 0.9.0 it must step over",
		},
		{
			name:      "no release the stone meets min-box for refuses",
			installed: "0.6.0",
			floor:     "0.9.0",
			history:   twoRaises[:1],
			releases: []release.Published{
				pub("0.9.0", "0.9.0"),
			},
			wantErr: "meets box.s5n/min-box for no published chart release",
		},
		{
			name:      "a malformed min-box is an error naming the release",
			installed: "0.6.0",
			floor:     "0.9.0",
			history:   twoRaises[:1],
			releases: []release.Published{
				pub("0.9.0", "soon"),
			},
			wantErr: "release 0.9.0: annotation box.s5n/min-box",
		},
		{
			name:      "a malformed table refuses the plan",
			installed: "0.6.0",
			floor:     "1.0.0",
			history: []FloorRaise{
				{Floor: "1.0.0", Stone: "0.9.30"},
				{Floor: "0.9.0", Stone: "0.8.25"},
			},
			wantErr: "does not rise",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PlanStones(tc.installed, tc.floor, tc.history, tc.releases)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("PlanStones = %+v, %v; want an error naming %q", got, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("PlanStones: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("PlanStones = %+v, want %+v", got, tc.want)
			}
		})
	}
}
