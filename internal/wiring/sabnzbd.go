package wiring

import (
	"context"
	"fmt"

	"github.com/swizzin/s5n/internal/apps"
)

// wireSabnzbd waits for SABnzbd, proves its data contract and writes every category
// with its directory under complete_dir. It runs before the Arrs, because an Arr's
// client test dials SAB and its category has to exist by then.
func (r *Runner) wireSabnzbd(ctx context.Context, res *Result, st *wiringState) error {
	c, timeout := r.Config, st.timeout
	sabKey, err := ReadSecret(c.Sabnzbd.APIKeyFile)
	if err != nil {
		return r.ensure(res, "sabnzbd/credentials", apps.Unchanged, err)
	}
	sab := apps.NewSabnzbd(c.Sabnzbd.URL, c.Sabnzbd.URLBase, sabKey)
	st.sab = sab
	sabHost, sabPort, err := hostPort(c.Sabnzbd.URL)
	if err != nil {
		return r.ensure(res, "sabnzbd/url", apps.Unchanged, err)
	}
	st.sabHost, st.sabPort, st.sabKey = sabHost, sabPort, sabKey
	r.logf("waiting for SABnzbd at %s%s", c.Sabnzbd.URL, c.Sabnzbd.URLBase)
	if err := sab.WaitReady(ctx, timeout); err != nil {
		return r.ensure(res, "sabnzbd/ready", apps.Unchanged, err)
	}
	version, _ := sab.Version(ctx)
	r.okStep(res, "sabnzbd/ready", version)

	// A SABnzbd with no news server opens its first-run wizard instead of the UI,
	// and nothing in its API can add one for the person: the row says where.
	servers, err := sab.Servers(ctx)
	if err != nil {
		return r.ensure(res, "sabnzbd/servers", apps.Unchanged, err)
	}
	if len(servers) == 0 {
		// An unpublished SABnzbd has no public address: the row names the page's
		// path, never a URL that answers 404.
		domain := c.Domain
		if !c.published(appSabnzbd) {
			domain = ""
		}
		res.Steps = append(res.Steps, Step{Name: "sabnzbd/servers", Result: stepPending,
			Detail: fmt.Sprintf("add your news server at %s", sabServerPage(domain))})
		r.stepLog("sabnzbd/servers", stepPending+" (no news server)")
	}

	// The image's defaults are on /config, where no import can be a hardlink; the
	// chart seals them and this proves the running app agrees.
	change, err := sab.EnsureDataContract(ctx, apps.Config{
		CompleteDir: c.Sabnzbd.SavePath,
		DownloadDir: c.Sabnzbd.DownloadDir,
	})
	if err := r.ensure(res, "sabnzbd/data-contract", change, err); err != nil {
		return err
	}

	// One category per download directory, with its directory under
	// complete_dir. An unknown name falls back to "*" with no directory, so the
	// category is created before any Arr can grab into it.
	seen := map[string]bool{}
	for _, inst := range c.Instances {
		category := downloadCategory(inst)
		if seen[category] {
			continue
		}
		seen[category] = true
		change, err := sab.EnsureCategory(ctx, category, category)
		if err := r.ensure(res, "sabnzbd/category/"+category, change, err); err != nil {
			return err
		}
	}
	// Prowlarr's own grabs, folded the way SAB fills a category in. The name is
	// already lowercase, so the client it is given and this row agree.
	if c.Prowlarr != nil {
		change, err := sab.EnsureCategory(ctx, prowlarrCategory, prowlarrCategory)
		if err := r.ensure(res, "sabnzbd/category/"+prowlarrCategory, change, err); err != nil {
			return err
		}
	}
	return nil
}
