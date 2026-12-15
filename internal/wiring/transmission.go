package wiring

import (
	"context"

	"github.com/swizzin/s5n/internal/apps"
)

// wireTransmission waits for Transmission. Like the usenet clients it runs before
// the Arrs, because an Arr's client test dials it.
func (r *Runner) wireTransmission(ctx context.Context, res *Result, st *wiringState) (err error) {
	c := r.Config.Transmission
	st.tr = apps.NewTransmission(c.URL, c.URLBase)
	st.trHost, st.trPort, err = r.waitClient(ctx, res, st, "transmission", "Transmission", c.URL, st.tr)
	return err
}
