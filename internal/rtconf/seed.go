package rtconf

import (
	"fmt"
	"strings"

	"github.com/swizzin/s5n/internal/seed"
)

// Input is what the chart decides for rTorrent's init container.
type Input struct {
	// Login is the person's account name, one path segment; empty seeds no user's plugins.ini.
	Login string `json:"login"`
	// Preset is the tuning preset seeded once into rtorrent.preset.rc; empty seeds none.
	Preset string `json:"preset"`
}

// App seeds rTorrent's dirs and rc files, ruTorrent's config.local.php and a user's first plugins.ini.
var App = seed.Define("rtorrent", files)

func files(in Input) ([]seed.File, error) {
	if in.Login != "" && (strings.Contains(in.Login, "/") || in.Login == "." || in.Login == "..") {
		return nil, fmt.Errorf("login %q is not one path segment", in.Login)
	}
	if in.Preset != "" {
		if err := ValidatePreset(in.Preset); err != nil {
			return nil, err
		}
	}
	out := []seed.File{
		{Name: "sessions", Dir: true, Mode: 0o750},
		{Name: "rutorrent/share", Dir: true, Mode: 0o750},
		{Name: "rutorrent/tmp", Dir: true, Mode: 0o750},
		{Name: "rutorrent/users", Dir: true, Mode: 0o750},
		{
			Name: "rtorrent.rc",
			Mode: 0o600,
			Once: true,
			Seal: func(existing []byte) ([]byte, bool, error) {
				out, changed := SeedRC(existing)
				return out, changed, nil
			},
		},
	}
	if in.Preset != "" {
		out = append(out, seed.File{
			Name: "rtorrent.preset.rc",
			Mode: 0o600,
			Once: true,
			Seal: func([]byte) ([]byte, bool, error) {
				data, err := PresetRC(in.Preset)
				if err != nil {
					return nil, false, err
				}
				return data, true, nil
			},
		})
	}
	out = append(out, seed.File{
		Root: "srv",
		Name: "conf/config.local.php",
		Mode: 0o640,
		Seal: func(existing []byte) ([]byte, bool, error) {
			if string(existing) == LocalPHP {
				return existing, false, nil
			}
			return []byte(LocalPHP), true, nil
		},
	})
	if in.Login != "" {
		out = append(out, seed.File{
			Name:     "rutorrent/users/" + in.Login + "/plugins.ini",
			Mode:     0o640,
			Once:     true,
			CopyFrom: &seed.Source{Root: "srv", Name: "conf/plugins.ini"},
		})
	}
	return out, nil
}
