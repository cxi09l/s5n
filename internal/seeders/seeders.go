// Package seeders is the list of apps `s5n seed` writes config files for. An app is
// added here and nowhere else in Go; the conformance test walks this list, so an app
// cannot be added without passing it.
package seeders

import (
	"github.com/swizzin/s5n/internal/bazconf"
	"github.com/swizzin/s5n/internal/delconf"
	"github.com/swizzin/s5n/internal/jackconf"
	"github.com/swizzin/s5n/internal/jellyconf"
	"github.com/swizzin/s5n/internal/jfaconf"
	"github.com/swizzin/s5n/internal/netconf"
	"github.com/swizzin/s5n/internal/nzbconf"
	"github.com/swizzin/s5n/internal/nzhconf"
	"github.com/swizzin/s5n/internal/qbtconf"
	"github.com/swizzin/s5n/internal/rtconf"
	"github.com/swizzin/s5n/internal/sabconf"
	"github.com/swizzin/s5n/internal/seed"
	"github.com/swizzin/s5n/internal/stconf"
	"github.com/swizzin/s5n/internal/trconf"
	"github.com/swizzin/s5n/internal/ttlconf"
)

// All is every seeder, in order of the app's name.
var All = []seed.App{
	bazconf.App,
	delconf.App,
	jackconf.App,
	jellyconf.App,
	jfaconf.App,
	netconf.App,
	nzbconf.App,
	nzhconf.App,
	qbtconf.App,
	rtconf.App,
	sabconf.App,
	stconf.App,
	ttlconf.App,
	trconf.App,
}

// Find returns the seeder called name.
func Find(name string) (seed.App, bool) {
	for _, a := range All {
		if a.Name == name {
			return a, true
		}
	}
	return seed.App{}, false
}

// Names lists the seeders' names in order.
func Names() []string {
	out := make([]string, len(All))
	for i, a := range All {
		out[i] = a.Name
	}
	return out
}
