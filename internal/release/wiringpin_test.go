package release

import (
	"strings"
	"testing"
)

func TestCheckWiringPin(t *testing.T) {
	for tag, refused := range map[string]bool{
		"": false, "0.9.0": false, "0.9.7": false, "v0.9.1": false, "0.9.1-rc.1": false, "e2e-0.8.33": false, "dev": false,
		"0.8.33": true, "v0.8.33": true, "0.8.33-rc.1": true, "0.90.0": true, "1.9.0": true,
	} {
		values := map[string]any{"wiring": map[string]any{"image": map[string]any{"tag": tag}}}
		for _, chart := range []string{"0.9.0", "0.9.0-rc.1"} {
			err := CheckWiringPin(chart, values)
			if (err != nil) != refused {
				t.Errorf("tag %q on chart %s: %v, want refused %v", tag, chart, err, refused)
			}
			if err != nil && !strings.Contains(err.Error(), "s5n "+tag+" can't run with chart "+chart+". Remove the pin, or pin a 0.9.x release") {
				t.Errorf("tag %q: %v", tag, err)
			}
		}
	}
	if err := CheckWiringPin("0.9.0", map[string]any{}); err != nil {
		t.Errorf("no pin: %v", err)
	}
}
