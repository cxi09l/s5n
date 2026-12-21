package apply

import (
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/migrate/plan"
)

// A plan with home moves is refused before apply opens any root: home moves
// land in the apply step of PR3, and until then they must not be silently
// ignored.
func TestPreflightRefusesHomeMovesBeforeAnyWrite(t *testing.T) {
	p := &plan.Plan{
		Version: plan.Version,
		Data:    []plan.Data{{Root: "/srv/s5n/alice/data", Downloads: "downloads"}},
		HomeMoves: []plan.HomeMove{
			{From: "/home/alice/torrents/qbittorrent", To: "/srv/s5n/alice/data/downloads/qbittorrent"},
		},
	}
	err := Preflight(p, []byte("plan: homeMoves\n"), Env{})
	if err == nil {
		t.Fatal("Preflight accepted a plan with homeMoves")
	}
	if !strings.Contains(err.Error(), "homeMoves") || !strings.Contains(err.Error(), "cannot perform home moves yet") {
		t.Fatalf("Preflight error = %v, want the home-moves refusal", err)
	}
	if !StoppedBeforeWrite(err) {
		t.Fatalf("the homeMoves refusal is not a StoppedBeforeWrite error: %v", err)
	}
}
