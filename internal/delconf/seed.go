package delconf

import (
	"errors"

	"github.com/swizzin/s5n/internal/qbtconf"
	"github.com/swizzin/s5n/internal/seed"
)

// Input is what the chart decides for Deluge's init container.
type Input struct {
	// Base is the prefix the web UI is served under, e.g. /deluge.
	Base string `json:"base"`
	// Port is the port deluge-web listens on.
	Port int `json:"port"`
	// PeerPort is the port peers reach this box on, from the grant.
	PeerPort int `json:"peerPort"`
	// DownloadDir is where a torrent is left for an Arr to import.
	DownloadDir string `json:"downloadDir"`
	// TorrentFilesDir is where a .torrent copy is kept.
	TorrentFilesDir string `json:"torrentFilesDir"`
	// WebPassword is the JSON API's password.
	WebPassword seed.Secret `json:"webPasswordFile"`
	// DaemonPassword is the daemon's localclient password.
	DaemonPassword seed.Secret `json:"daemonPasswordFile"`
	// ThinUser is the box login. It is passed with the thin client off too, so the
	// account a release left behind is removed.
	ThinUser string `json:"thinUser"`
	// ThinClient exposes the daemon's account to a desktop client.
	ThinClient bool `json:"thinClient"`
	// ThinPassword is that account's password.
	ThinPassword seed.Secret `json:"thinPasswordFile"`
	// Autobrr writes autobrr's daemon account.
	Autobrr bool `json:"autobrr"`
	// AutobrrPassword is that account's password.
	AutobrrPassword seed.Secret `json:"autobrrPasswordFile"`
	// AuthBypass is qBittorrent's login skip list; empty keeps the private ranges a
	// plain install skips.
	AuthBypass []string `json:"authBypass"`
	// Preset is a tuning preset seeded once into an empty session-settings.json.
	Preset string `json:"preset"`
	// Libtorrent is the image's libtorrent line, which a preset's spelling depends on.
	Libtorrent string `json:"libtorrent"`
}

// App seals Deluge's four config files and seeds a preset once.
var App = seed.Define("deluge", files)

func files(in Input) ([]seed.File, error) {
	switch {
	case in.PeerPort <= 0:
		return nil, errors.New("peerPort is required")
	case in.Port <= 0:
		return nil, errors.New("port is required")
	case in.Base == "" || in.DownloadDir == "" || in.TorrentFilesDir == "":
		return nil, errors.New("base, downloadDir and torrentFilesDir are required")
	case !in.WebPassword.Set() || !in.DaemonPassword.Set():
		return nil, errors.New("webPasswordFile and daemonPasswordFile are required")
	case in.ThinClient && (in.ThinUser == "" || !in.ThinPassword.Set()):
		return nil, errors.New("thinUser and thinPasswordFile are required with thinClient")
	case in.Autobrr && !in.AutobrrPassword.Set():
		return nil, errors.New("autobrrPasswordFile is required with autobrr")
	}
	if in.Preset != "" {
		if err := ValidatePreset(in.Preset); err != nil {
			return nil, err
		}
	}
	if in.Libtorrent == "" {
		in.Libtorrent = Libtorrent21
	}
	// The web UI's login skip is qBittorrent's effective list.
	bypass, err := qbtconf.LoginBypass(in.AuthBypass)
	if err != nil {
		return nil, err
	}
	s := Settings{
		Base:            in.Base,
		HostID:          HostID,
		DaemonPassword:  in.DaemonPassword.Value(),
		WebPassword:     in.WebPassword.Value(),
		BypassSubnets:   bypass,
		WebPort:         in.Port,
		ThinClient:      in.ThinClient,
		ThinUser:        in.ThinUser,
		PeerPort:        in.PeerPort,
		DownloadDir:     in.DownloadDir,
		TorrentFilesDir: in.TorrentFilesDir,
		AutobrrUser:     AutobrrUser,
		Autobrr:         in.Autobrr,
	}
	if in.ThinClient {
		s.ThinPassword = in.ThinPassword.Value()
	}
	if in.Autobrr {
		s.AutobrrPassword = in.AutobrrPassword.Value()
	}
	sealer := func(seal func([]byte, Settings) ([]byte, bool, error)) func([]byte) ([]byte, bool, error) {
		return func(existing []byte) ([]byte, bool, error) { return seal(existing, s) }
	}
	out := []seed.File{
		{Name: "auth", Mode: 0o600, Seal: sealer(SealAuth)},
		{Name: "hostlist.conf", Mode: 0o600, Seal: sealer(SealHostlist)},
		{Name: "web.conf", Mode: 0o600, Seal: sealer(SealWeb)},
		{Name: "core.conf", Mode: 0o600, Seal: sealer(SealCore)},
	}
	if in.Preset != "" {
		out = append(out, seed.File{
			Name: "session-settings.json",
			Mode: 0o600,
			Seal: func(existing []byte) ([]byte, bool, error) {
				return SeedPreset(existing, in.Preset, in.Libtorrent)
			},
		})
	}
	return out, nil
}
