package wiring

import (
	"context"

	"github.com/swizzin/s5n/internal/apps"
)

// wireNzbget waits for NZBGet. Like SABnzbd it runs before the Arrs, because an
// Arr's client test dials it.
func (r *Runner) wireNzbget(ctx context.Context, res *Result, st *wiringState) (err error) {
	st.nzb = apps.NewNzbget(r.Config.Nzbget.URL)
	st.nzbHost, st.nzbPort, err = r.waitClient(ctx, res, st, "nzbget", "NZBGet", r.Config.Nzbget.URL, st.nzb)
	return err
}
