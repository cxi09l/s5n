package nzhconf

import (
	"errors"

	"github.com/swizzin/s5n/internal/seed"
)

// Input is what the chart decides for NZBHydra2's init container.
type Input struct {
	// Port is the port the app listens on.
	Port int `json:"port"`
	// BasePath is the URL prefix the app is served under, e.g. /nzbhydra2.
	BasePath string `json:"basePath"`
}

// App seals the chart's keys into nzbhydra.yml. The file is the app's whole config,
// which the image's defaults step copies in first; this never invents one.
var App = seed.Define("nzbhydra2", files)

func files(in Input) ([]seed.File, error) {
	if in.Port == 0 {
		return nil, errors.New("port is required")
	}
	return []seed.File{{
		Name:     Config,
		Existing: true,
		Seal: func(existing []byte) ([]byte, bool, error) {
			out, changes, err := Ensure(existing, Settings{Port: in.Port, URLBase: in.BasePath})
			if err != nil || len(changes) == 0 {
				return existing, false, err
			}
			return out, true, nil
		},
	}}, nil
}
