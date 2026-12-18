package qbtconf

import (
	"errors"

	"github.com/swizzin/s5n/internal/seed"
)

// Input is what the chart decides for qBittorrent's init container.
type Input struct {
	// Username is the WebUI account name.
	Username string `json:"username"`
	// Password is the WebUI password.
	Password seed.Secret `json:"passwordFile"`
	// Port is the WebUI port qBittorrent listens on.
	Port int `json:"port"`
	// DiskQueueSize is the disk write queue seeded once where the file has none; 0 seeds nothing.
	DiskQueueSize int64 `json:"diskQueueSize"`
	// Preset is the tuning preset seeded once where the file has none.
	Preset string `json:"preset"`
	// Libtorrent is the build's libtorrent line, 1.2 or 2.1, which a preset's disk queue depends on.
	Libtorrent string `json:"libtorrent"`
	// AuthBypass is the login-skip subnets; empty keeps the private ranges a plain install skips.
	AuthBypass []string `json:"authBypass"`
}

// App seals qBittorrent.conf: the WebUI credential, a preset seeded once and a variant's disk queue.
var App = seed.Define("qbittorrent", files)

func files(in Input) ([]seed.File, error) {
	switch {
	case in.Username == "":
		return nil, errors.New("username is required")
	case in.Port <= 0:
		return nil, errors.New("port is required")
	case !in.Password.Set():
		return nil, errors.New("passwordFile is required")
	}
	if in.Preset != "" {
		if err := ValidatePreset(in.Preset); err != nil {
			return nil, err
		}
	}
	if _, err := LoginBypass(in.AuthBypass); err != nil {
		return nil, err
	}
	password := in.Password.Value()
	return []seed.File{{
		Name: "qBittorrent/qBittorrent.conf",
		Mode: 0o600,
		Seal: func(existing []byte) ([]byte, bool, error) {
			out, sealed, err := Seal(existing, in.Username, password, in.Port, in.AuthBypass)
			if err != nil {
				return nil, false, err
			}
			out, presetSeeded, err := SeedPreset(out, in.Preset, in.Libtorrent)
			if err != nil {
				return nil, false, err
			}
			out, seeded := Seed(out, in.DiskQueueSize)
			return out, sealed || presetSeeded || seeded, nil
		},
	}}, nil
}
