package wiring

import (
	"context"

	"github.com/swizzin/s5n/internal/apps"
)

// wireTransmission waits for Transmission. Like the usenet clients it runs before
// the Arrs, because an Arr's client test dials it.
func (r *Runner) wireTransmission(ctx context.Context, res *Result, st *wiringState) error {
	c, timeout := r.Config, st.timeout
	tr := apps.NewTransmission(c.Transmission.URL, c.Transmission.URLBase)
	st.tr = tr
	trHost, trPort, err := hostPort(c.Transmission.URL)
	if err != nil {
		return r.ensure(res, "transmission/url", apps.Unchanged, err)
	}
	st.trHost, st.trPort = trHost, trPort
	r.logf("waiting for Transmission at %s", c.Transmission.URL)
	if err := tr.WaitReady(ctx, timeout); err != nil {
		return r.ensure(res, "transmission/ready", apps.Unchanged, err)
	}
	version, _ := tr.Version(ctx)
	r.okStep(res, "transmission/ready", version)
	return nil
}
