package stconf

import (
	"errors"
	"strings"

	"github.com/swizzin/s5n/internal/seed"
)

// Input is what the chart decides for Syncthing's init container.
type Input struct {
	// GUIPort is the port the web GUI listens on.
	GUIPort int `json:"guiPort"`
	// SyncPort is where peers reach this box, on TCP and QUIC together.
	SyncPort int `json:"syncPort"`
	// Folder is the path a folder the person adds starts in.
	Folder string `json:"folder"`
}

// App seeds config.xml and makes the default folder's directory.
var App = seed.Define("syncthing", files)

func files(in Input) ([]seed.File, error) {
	s := Settings(in)
	if err := s.validate(); err != nil {
		return nil, err
	}
	const dataRoot = "/data"
	if !strings.HasPrefix(in.Folder, dataRoot+"/") {
		return nil, errors.New("folder must be under /data")
	}
	return []seed.File{
		{
			Name: "config.xml",
			Mode: 0o600,
			Seal: func(existing []byte) ([]byte, bool, error) {
				return Ensure(existing, s)
			},
		},
		{
			Root: "data",
			Name: strings.TrimPrefix(in.Folder, dataRoot+"/"),
			Dir:  true,
			Mode: 0o755,
		},
	}, nil
}
