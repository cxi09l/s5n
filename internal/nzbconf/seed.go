package nzbconf

import (
	"errors"

	"github.com/swizzin/s5n/internal/seed"
)

// Input is what the chart decides for NZBGet's init container.
type Input struct {
	// AuthorizedIP is the addresses or masks NZBGet lets in without a password.
	AuthorizedIP []string `json:"authorizedIp"`
	// MainDir is where NZBGet keeps its queue, incoming nzbs, scripts and log.
	MainDir string `json:"mainDir"`
	// DestDir is where a finished download waits for an Arr to import.
	DestDir string `json:"destDir"`
	// InterDir is where a download is unpacked while it runs.
	InterDir string `json:"interDir"`
	// Categories are the Arrs' categories, each in a directory of that name under DestDir.
	Categories []string `json:"categories"`
}

// App seals the chart's keys into nzbget.conf. The pod's defaults step copies the
// image's template first; a file invented here would serve no web UI.
var App = seed.Define("nzbget", files)

func files(in Input) ([]seed.File, error) {
	if in.MainDir == "" || in.DestDir == "" || in.InterDir == "" {
		return nil, errors.New("mainDir, destDir and interDir are required")
	}
	return []seed.File{{
		Name:     "nzbget.conf",
		Existing: true,
		Seal: func(existing []byte) ([]byte, bool, error) {
			return Seal(existing, Settings(in))
		},
	}}, nil
}
