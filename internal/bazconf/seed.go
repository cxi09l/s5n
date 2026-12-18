package bazconf

import (
	"errors"

	"github.com/swizzin/s5n/internal/seed"
)

// Input is what the chart decides for Bazarr's init container.
type Input struct {
	// APIKey is the key the wiring Job authenticates with; it cannot read one back.
	APIKey seed.Secret `json:"apiKeyFile"`
	// BaseURL is the URL prefix the app is served under, e.g. /bazarr.
	BaseURL string `json:"baseUrl"`
}

// App seeds config/config.yaml.
var App = seed.Define("bazarr", files)

func files(in Input) ([]seed.File, error) {
	if !in.APIKey.Set() {
		return nil, errors.New("apiKeyFile is required")
	}
	if in.BaseURL == "" {
		return nil, errors.New("baseUrl is required")
	}
	return []seed.File{{
		Name: "config/config.yaml",
		Mode: 0o600,
		Seal: func(existing []byte) ([]byte, bool, error) {
			return Seal(existing, in.APIKey.Value(), in.BaseURL)
		},
	}}, nil
}
