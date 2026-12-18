package trconf

import (
	"errors"

	"github.com/swizzin/s5n/internal/seed"
)

// Input is what the chart decides for Transmission's init container.
type Input struct {
	// Port is the port the RPC server and web client listen on.
	Port int `json:"port"`
	// RPCURL is the prefix the RPC server mounts under, e.g. /transmission/.
	RPCURL string `json:"rpcUrl"`
	// PeerPort is the port peers reach this box on, from the grant.
	PeerPort int `json:"peerPort"`
	// DownloadDir is where a finished torrent is left for an Arr to import.
	DownloadDir string `json:"downloadDir"`
}

// App seeds settings.json.
var App = seed.Define("transmission", files)

func files(in Input) ([]seed.File, error) {
	switch {
	case in.Port <= 0:
		return nil, errors.New("port is required")
	case in.RPCURL == "":
		return nil, errors.New("rpcUrl is required")
	case in.PeerPort <= 0:
		return nil, errors.New("peerPort is required")
	case in.DownloadDir == "":
		return nil, errors.New("downloadDir is required")
	}
	return []seed.File{{
		Name: "settings.json",
		Mode: 0o600,
		Seal: func(existing []byte) ([]byte, bool, error) {
			return Seal(existing, Settings{
				RPCURL:      in.RPCURL,
				RPCPort:     in.Port,
				PeerPort:    in.PeerPort,
				DownloadDir: in.DownloadDir,
			})
		},
	}}, nil
}
