package wiring

import (
	"context"

	"github.com/swizzin/s5n/internal/apps"
)

// wireRtorrent waits for rTorrent behind the chart's method filter: the Arrs dial
// its arrs listener, which is also what proves the daemon answers.
func (r *Runner) wireRtorrent(ctx context.Context, res *Result, st *wiringState) (err error) {
	st.rt = apps.NewRtorrent(r.Config.Rtorrent.URL)
	st.rtHost, st.rtPort, err = r.waitClient(ctx, res, st, "rtorrent", "rTorrent", r.Config.Rtorrent.URL, st.rt)
	return err
}
