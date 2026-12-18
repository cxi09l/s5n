package jellyconf

import "github.com/swizzin/s5n/internal/seed"

// Input is what the chart decides for Jellyfin's init container.
type Input struct {
	// KnownProxies are the address ranges whose X-Forwarded-For Jellyfin honours.
	KnownProxies []string `json:"knownProxies"`
}

// App seeds config/network.xml.
var App = seed.Define("jellyfin", files)

func files(in Input) ([]seed.File, error) {
	return []seed.File{{
		Name: "config/network.xml",
		Mode: 0o600,
		Seal: func(existing []byte) ([]byte, bool, error) {
			return Ensure(existing, in.KnownProxies)
		},
	}}, nil
}
