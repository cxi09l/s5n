package wiring

import (
	"context"
	"fmt"

	"github.com/swizzin/s5n/internal/apps"
)

// wirePlex waits for Plex, records its identity and reports its claim state.
func (r *Runner) wirePlex(ctx context.Context, res *Result, st *wiringState) error {
	c, timeout := r.Config, st.timeout
	plex := apps.NewPlex(c.Plex.URL)
	st.plex = plex
	r.logf("waiting for Plex at %s", c.Plex.URL)
	if err := plex.WaitReady(ctx, timeout); err != nil {
		return r.ensure(res, "plex/ready", apps.Unchanged, err)
	}
	ident, err := plex.Identity(ctx)
	if err != nil {
		return r.ensure(res, "plex/ready", apps.Unchanged, err)
	}
	st.plexIdentity = &ident
	r.okStep(res, "plex/ready", fmt.Sprintf("version=%s claimed=%v", ident.Version, ident.Claimed))
	if ident.Claimed {
		r.okStep(res, "plex/claim", "machineIdentifier="+ident.MachineIdentifier)
	} else {
		// Skipping the claim is allowed; the detail says what that costs, and a
		// rehearsal box says the claim waits for the real run.
		detail := plexClaimDetail(c.Rehearsal, len(c.Seerrs) > 0)
		res.Steps = append(res.Steps, Step{Name: "plex/claim", Result: stepPending, Detail: detail})
		r.stepLog("plex/claim", "pending (no claim token)")
	}
	return nil
}
