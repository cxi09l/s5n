package wiring

import (
	"context"

	"github.com/swizzin/s5n/internal/apps"
)

// wireMaintainerr waits for Maintainerr and connects it to the Plex server.
//
// Maintainerr's Plex connection is a row in its settings and the one thing that
// must be right before any rule can run: one it cannot reach deletes nothing. It
// takes the same server token as Tautulli's link.
func (r *Runner) wireMaintainerr(ctx context.Context, res *Result, st *wiringState) error {
	c, timeout := r.Config, st.timeout
	owned, plexIdentity, plex := st.owned, st.plexIdentity, st.plex
	if plexIdentity == nil && c.Jellyfin != nil {
		// A Jellyfin box's server is set up in Maintainerr's own UI, so there is
		// no token to write and nothing to wait for.
		res.Steps = append(res.Steps, Step{Name: maintainerrPlexStep, Result: stepSkipped,
			Detail: "jellyfin installed, no plex: set the server up in Maintainerr's UI"})
		r.stepLog(maintainerrPlexStep, stepSkipped+" (jellyfin)")
		return nil
	}
	if plexIdentity == nil {
		res.Steps = append(res.Steps, Step{Name: maintainerrPlexStep, Result: stepPending, Detail: plexNotDeployed})
		return nil
	}
	plexToken, haveToken, err := ReadOptionalSecret(c.Maintainerr.PlexTokenFile)
	if err != nil {
		return r.ensure(res, maintainerrPlexStep, apps.Unchanged, err)
	}
	// Same rule as Tautulli's: prove the token against Plex first, and an
	// unclaimed server refuses every token, so that state is pending.
	pendingReason, pendingShort := "", ""
	if !haveToken {
		pendingReason = plexTokenMissing(plexIdentity, "Maintainerr", c.Rehearsal)
		pendingShort = noPlexToken
	} else if err := plex.VerifyToken(ctx, plexToken); err != nil {
		detail, ok := plexTokenPending(plexIdentity, err, c.Rehearsal)
		if !ok {
			return r.ensure(res, maintainerrPlexStep, apps.Unchanged, err)
		}
		pendingReason, pendingShort = detail, plexNotClaimed
	}
	me := apps.NewMaintainerr(c.Maintainerr.URL, c.Maintainerr.URLBase)
	r.logf("waiting for Maintainerr at %s%s", c.Maintainerr.URL, c.Maintainerr.URLBase)
	// Its readiness answers from the app's own database, which says the
	// settings written here land in a store that works.
	if err := me.WaitReady(ctx, timeout); err != nil {
		return r.ensure(res, "maintainerr/ready", apps.Unchanged, err)
	}
	r.okStep(res, "maintainerr/ready", c.Maintainerr.URL+c.Maintainerr.URLBase)
	if pendingReason != "" {
		res.Steps = append(res.Steps, Step{Name: maintainerrPlexStep, Result: stepPending, Detail: pendingReason})
		r.stepLog(maintainerrPlexStep, "pending ("+pendingShort+")")
	} else {
		plexHost, plexPort, err := hostPort(c.Plex.URL)
		if err != nil {
			return r.ensure(res, maintainerrPlexStep, apps.Unchanged, err)
		}
		// Maintainerr masks the token, so the fingerprint of the one last
		// written and proven makes a rotation visible (owned.json).
		change, err := me.EnsurePlexConnection(ctx, apps.PlexConnection{
			Host:             plexHost,
			Port:             plexPort,
			Token:            plexToken,
			KnownFingerprint: owned.MaintainerrPlexTokenFingerprint(),
		})
		if err := r.ensure(res, maintainerrPlexStep, change, err); err != nil {
			return err
		}
		// Only after the write and its proof succeeded, or a rotation would be
		// masked.
		owned.SetMaintainerrPlexTokenFingerprint(apps.PlexTokenFingerprint(plexToken))
	}
	return nil
}
