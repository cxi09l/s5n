package ttlconf

import (
	"errors"

	"github.com/swizzin/s5n/internal/seed"
)

// Input is what the chart decides for Tautulli's init container.
type Input struct {
	// APIKey is the key the wiring Job authenticates with; it cannot read one back.
	APIKey seed.Secret `json:"apiKeyFile"`
	// HTTPRoot is the URL prefix the route keeps, e.g. /tautulli.
	HTTPRoot string `json:"httpRoot"`
}

// App seeds config.ini.
var App = seed.Define("tautulli", files)

func files(in Input) ([]seed.File, error) {
	if !in.APIKey.Set() {
		return nil, errors.New("apiKeyFile is required")
	}
	if in.HTTPRoot == "" {
		return nil, errors.New("httpRoot is required")
	}
	return []seed.File{{
		Name: "config.ini",
		Mode: 0o600,
		Seal: func(existing []byte) ([]byte, bool, error) {
			out, changed := Seal(existing, in.APIKey.Value(), in.HTTPRoot)
			return out, changed, nil
		},
	}}, nil
}
