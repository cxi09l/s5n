package wiring

import (
	"context"

	"github.com/swizzin/s5n/internal/apps"
)

// wireRtorrent waits for rTorrent behind the chart's method filter: the Arrs dial
// its arrs listener, which is also what proves the daemon answers.
//
//nolint:dupl // a torrent client's wait has its own type and receipt row; the shape is the same on purpose
func (r *Runner) wireRtorrent(ctx context.Context, res *Result, st *wiringState) error {
	c, timeout := r.Config, st.timeout
	rt := apps.NewRtorrent(c.Rtorrent.URL)
	st.rt = rt
	rtHost, rtPort, err := hostPort(c.Rtorrent.URL)
	if err != nil {
		return r.ensure(res, "rtorrent/url", apps.Unchanged, err)
	}
	st.rtHost, st.rtPort = rtHost, rtPort
	r.logf("waiting for rTorrent at %s", c.Rtorrent.URL)
	if err := rt.WaitReady(ctx, timeout); err != nil {
		return r.ensure(res, "rtorrent/ready", apps.Unchanged, err)
	}
	version, _ := rt.Version(ctx)
	r.okStep(res, "rtorrent/ready", version)
	return nil
}
