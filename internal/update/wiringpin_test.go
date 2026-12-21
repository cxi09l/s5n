package update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/release"
)

// A wiring pin the next release line refuses is found while planning: nothing stops,
// and the release isn't held as failed, so the update runs once the pin is gone.
func TestAWiringPinFromAnotherLineIsRefusedBeforeAnythingStops(t *testing.T) {
	h := newHarness(t)
	h.charts.publish("0.4.0", "0.4.0", "0.4.0", digestA)
	h.charts.publish("0.5.0", "0.4.0", "0.4.0", digestB)
	raw, err := os.ReadFile(h.values)
	if err != nil {
		t.Fatal(err)
	}
	h.values = filepath.Join(t.TempDir(), "values.yaml")
	pinned := strings.Replace(string(raw), "wiring:\n", "wiring:\n  image:\n    tag: 0.4.0\n", 1)
	if err := os.WriteFile(h.values, []byte(pinned), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func() error {
		_, err := h.u.Run(t.Context(), Options{Apply: release.Options{GrantPath: h.grant, ValuesPath: h.values}})
		return err
	}
	err = run()
	if err == nil || !strings.Contains(err.Error(), h.values+": wiring.image.tag: s5n 0.4.0 can't run with chart 0.5.0") {
		t.Fatalf("err = %v, want the pin and its file named", err)
	}
	if len(h.app.calls) != 0 || len(h.scales()) != 0 || len(h.snaps.takes) != 0 || len(h.state.state.Failed) != 0 {
		t.Fatalf("applies=%d scales=%v snapshots=%d failed=%v, want nothing touched",
			len(h.app.calls), h.scales(), len(h.snaps.takes), h.state.state.Failed)
	}
	if err := os.WriteFile(h.values, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil || len(h.app.calls) == 0 {
		t.Fatalf("with the pin gone: err=%v applies=%d", err, len(h.app.calls))
	}
}
