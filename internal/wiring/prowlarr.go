package wiring

import (
	"context"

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
	// Prowlarr registers each Arr under its own name and talks to Lidarr over its
	// /api/v1 (prowlarr@v3.1.0.5799: src/NzbDrone.Core/Applications/Lidarr/Lidarr.cs).
	err = r.linkArrs(res, st, arrLink{
		step:           "prowlarr/application/",
		id:             owned.ProwlarrApplicationID,
		fingerprint:    owned.ProwlarrApplicationFingerprint,
		setID:          owned.SetProwlarrApplicationID,
		setFingerprint: owned.SetProwlarrApplicationFingerprint,
	}, func(inst Instance, id int, fingerprint string) (apps.EnsureResult, error) {
		return p.EnsureApplication(ctx, apps.ApplicationSpec{
			Name:           inst.Name,
			Implementation: inst.Kind.Title(),
			BaseURL:        arrAddress(inst),
			APIKey:         st.arrKeys[inst.Name],
		}, id, fingerprint)
	})
	if err != nil {
		return err
	}

	// Prowlarr's search page grabs into a download client of its own, so every
	// client the release runs is registered here too. Prowlarr names the category
	// field `category` for every client, where an Arr names it per app.
	return r.registerProwlarrClients(ctx, res, st, p.EnsureDownloadClient)
}
