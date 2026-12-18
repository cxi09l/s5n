package jackconf

import (
	"errors"

	"github.com/swizzin/s5n/internal/seed"
)

// Input is what the chart decides for Jackett's init container.
type Input struct {
	// Port is the port the app listens on.
	Port int `json:"port"`
	// BasePath is the URL prefix the app is served under, e.g. /jackett.
	BasePath string `json:"basePath"`
}

// App seeds Jackett/ServerConfig.json.
var App = seed.Define("jackett", files)

func files(in Input) ([]seed.File, error) {
	if in.Port == 0 {
		return nil, errors.New("port is required")
	}
	return []seed.File{{
		Name: ServerConfig,
		Mode: 0o600,
		Seal: func(existing []byte) ([]byte, bool, error) {
			return Ensure(existing, Settings(in))
		},
	}}, nil
}
