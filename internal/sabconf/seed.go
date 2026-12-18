package sabconf

import (
	"errors"

	"github.com/swizzin/s5n/internal/seed"
)

// Input is what the chart decides for SABnzbd's init container.
type Input struct {
	// APIKey is the release Secret's API key, read from the mounted file.
	APIKey seed.Secret `json:"apiKeyFile"`
	// URLBase is the prefix the chart serves SABnzbd under.
	URLBase string `json:"urlBase"`
	// CompleteDir is where a finished download is left for an Arr to import.
	CompleteDir string `json:"completeDir"`
	// DownloadDir is where a download is unpacked while it runs.
	DownloadDir string `json:"downloadDir"`
	// VerifyXFF makes SABnzbd take the client address from X-Forwarded-For.
	VerifyXFF bool `json:"verifyXFF"`
}

// App seeds sabnzbd.ini.
var App = seed.Define("sabnzbd", files)

func files(in Input) ([]seed.File, error) {
	switch {
	case !in.APIKey.Set():
		return nil, errors.New("apiKeyFile is required")
	case in.URLBase == "" || in.CompleteDir == "" || in.DownloadDir == "":
		return nil, errors.New("urlBase, completeDir and downloadDir are required")
	}
	s := Settings{
		URLBase:     in.URLBase,
		CompleteDir: in.CompleteDir,
		DownloadDir: in.DownloadDir,
		APIKey:      in.APIKey.Value(),
		VerifyXFF:   in.VerifyXFF,
	}
	return []seed.File{{
		Name: "sabnzbd.ini",
		Mode: 0o600,
		Seal: func(existing []byte) ([]byte, bool, error) {
			return Seal(existing, s)
		},
	}}, nil
}
