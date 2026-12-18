package jfaconf

import (
	"errors"

	"github.com/swizzin/s5n/internal/seed"
)

// Input is what the chart decides for jfa-go's config init container.
type Input struct {
	// URLBase is ui.url_base, the prefix the route keeps.
	URLBase string `json:"urlBase"`
	// Port is ui.port, the port the chart's Service and probes use.
	Port int `json:"port"`
	// PublicURL is ui.jfa_url, which invite links are built from.
	PublicURL string `json:"publicUrl"`
	// JellyfinServer is jellyfin.server, the in-cluster Service.
	JellyfinServer string `json:"jellyfinServer"`
	// JellyfinPublic is jellyfin.public_server and ui.redirect_url.
	JellyfinPublic string `json:"jellyfinPublic"`
	// JellyfinUser is the administrator jfa-go creates users with.
	JellyfinUser string `json:"jellyfinUser"`
	// JellyfinPassword is that administrator's release-Secret password.
	JellyfinPassword seed.Secret `json:"jellyfinPasswordFile"`
}

// App seeds config.ini.
var App = seed.Define("jfa-go", files)

func files(in Input) ([]seed.File, error) {
	switch {
	case in.JellyfinServer == "":
		return nil, errors.New("jellyfinServer is required")
	case in.JellyfinUser == "":
		return nil, errors.New("jellyfinUser is required")
	case !in.JellyfinPassword.Set():
		return nil, errors.New("jellyfinPasswordFile is required")
	}
	s := Settings{
		URLBase:          in.URLBase,
		Port:             in.Port,
		PublicURL:        in.PublicURL,
		JellyfinServer:   in.JellyfinServer,
		JellyfinPublic:   in.JellyfinPublic,
		JellyfinUser:     in.JellyfinUser,
		JellyfinPassword: in.JellyfinPassword.Value(),
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return []seed.File{{
		Name: "config.ini",
		Mode: 0o600,
		Seal: func(existing []byte) ([]byte, bool, error) {
			out, changes := Seal(existing, s)
			return out, len(changes) > 0, nil
		},
	}}, nil
}
