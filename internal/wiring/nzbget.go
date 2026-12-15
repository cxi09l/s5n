//nolint:dupl // nzbget, rtorrent and transmission wait the same way, each with its own type and row
package wiring

import (
	"context"

	"github.com/swizzin/s5n/internal/apps"
)

// wireNzbget waits for NZBGet. Like SABnzbd it runs before the Arrs, because an
// Arr's client test dials it.
func (r *Runner) wireNzbget(ctx context.Context, res *Result, st *wiringState) error {
	c, timeout := r.Config, st.timeout
	nzb := apps.NewNzbget(c.Nzbget.URL)
	st.nzb = nzb
	nzbHost, nzbPort, err := hostPort(c.Nzbget.URL)
	if err != nil {
		return r.ensure(res, "nzbget/url", apps.Unchanged, err)
	}
	st.nzbHost, st.nzbPort = nzbHost, nzbPort
	r.logf("waiting for NZBGet at %s", c.Nzbget.URL)
	if err := nzb.WaitReady(ctx, timeout); err != nil {
		return r.ensure(res, "nzbget/ready", apps.Unchanged, err)
	}
	version, _ := nzb.Version(ctx)
	r.okStep(res, "nzbget/ready", version)
	return nil
}
