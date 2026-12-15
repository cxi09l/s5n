package snapshot

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRecordHelpersKeepOnePerApp(t *testing.T) {
	sonarr, radarr := holdFor("sonarr", heldAt), holdFor("radarr", heldAt)
	for _, tc := range []struct {
		name string
		got  []string
		want []string
	}{
		{"with sorts", appOrder(WithHold([]Hold{sonarr}, radarr)), []string{"radarr", "sonarr"}},
		{"with replaces", appOrder(WithHold([]Hold{sonarr, radarr}, holdFor("sonarr", heldAt.Add(time.Hour)))), []string{"radarr", "sonarr"}},
		{"without drops", appOrder(WithoutHold([]Hold{radarr, sonarr}, "sonarr")), []string{"radarr"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !slices.Equal(tc.got, tc.want) {
				t.Fatalf("apps = %v, want %v", tc.got, tc.want)
			}
		})
	}
	if _, err := checkedHolds([]Hold{sonarr, sonarr}); err == nil || !strings.Contains(err.Error(), "held twice") {
		t.Fatalf("checkedHolds duplicate error = %v, want held twice", err)
	}
}
