package wiring

import (
	"context"
	"fmt"
	"strings"

	"github.com/swizzin/s5n/internal/apps"
)

// wireProwlarr waits for Prowlarr, registers every Arr instance as an application and
// registers every download client the release runs.
func (r *Runner) wireProwlarr(ctx context.Context, res *Result, st *wiringState) error {
	c, timeout := r.Config, st.timeout
	owned := st.owned
	key, err := ReadSecret(c.Prowlarr.APIKeyFile)
	if err != nil {
		return r.ensure(res, "prowlarr/credentials", apps.Unchanged, err)
	}
	p := apps.NewProwlarr(c.Prowlarr.URL, c.Prowlarr.URLBase, c.Prowlarr.SelfURL, key)
	r.logf("waiting for Prowlarr at %s%s", c.Prowlarr.URL, c.Prowlarr.URLBase)
	if err := p.WaitReady(ctx, timeout); err != nil {
		return r.ensure(res, "prowlarr/ready", apps.Unchanged, err)
	}
	r.okStep(res, "prowlarr/ready", c.Prowlarr.URL+c.Prowlarr.URLBase)
	//nolint:dupl // each indexer names the Arrs in its own vocabulary, so the rows are not shared
	for _, inst := range c.Instances {
		var impl string
		switch apps.Kind(inst.Kind) {
		case apps.Sonarr:
			impl = "Sonarr"
		case apps.Radarr:
			impl = "Radarr"
		case apps.Lidarr:
			// Prowlarr registers Lidarr as "Lidarr" and talks to it over
			// Lidarr's /api/v1 (prowlarr@v3.1.0.5799:
			// src/NzbDrone.Core/Applications/Lidarr/Lidarr.cs).
			impl = "Lidarr"
		default:
			return r.ensure(res, "prowlarr/application/"+inst.Name, apps.Unchanged,
				fmt.Errorf("instance %q: unknown Arr kind %q has no Prowlarr application implementation", inst.Name, inst.Kind))
		}
		result, err := p.EnsureApplication(ctx, apps.ApplicationSpec{
			Name:           inst.Name,
			Implementation: impl,
			BaseURL:        strings.TrimRight(inst.URL, "/") + inst.URLBase,
			APIKey:         st.arrKeys[inst.Name],
		}, owned.ProwlarrApplicationID(inst.Name), owned.ProwlarrApplicationFingerprint(inst.Name))
		if err == nil && result.ID != 0 {
			owned.SetProwlarrApplicationID(inst.Name, result.ID)
			// The Arr's key, proven by Prowlarr's own test above: recorded only
			// now, like every other fingerprint.
			owned.SetProwlarrApplicationFingerprint(inst.Name, apps.SecretFingerprint(st.arrKeys[inst.Name]))
		}
		if err := r.ensureResult(res, "prowlarr/application/"+inst.Name, result, err); err != nil {
			return err
		}
	}

	// Prowlarr's search page grabs into a download client of its own, so every
	// client the release runs is registered here too. Prowlarr names the category
	// field `category` for every client, where an Arr names it per app.
	return r.registerProwlarrClients(ctx, res, st, p.EnsureDownloadClient)
}
