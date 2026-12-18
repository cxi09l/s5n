package netconf

import (
	"errors"

	"github.com/swizzin/s5n/internal/seed"
)

// Input is what the chart decides for Netronome's init container.
type Input struct {
	// Port is the port the app listens on.
	Port int `json:"port"`
	// BaseURL is the URL prefix the app is served under, e.g. /netronome.
	BaseURL string `json:"baseUrl"`
	// Database is the SQLite file on the config claim.
	Database string `json:"database"`
}

// App seeds config.toml.
var App = seed.Define("netronome", files)

func files(in Input) ([]seed.File, error) {
	if in.Port == 0 || in.Database == "" {
		return nil, errors.New("port and database are required")
	}
	return []seed.File{{
		Name: "config.toml",
		Mode: 0o644,
		Seal: func(existing []byte) ([]byte, bool, error) {
			out, changed := Write(existing, Config(in))
			return out, changed, nil
		},
	}}, nil
}
