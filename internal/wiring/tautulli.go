package wiring

import (
	"context"

	"github.com/swizzin/s5n/internal/apps"
)

// wireTautulli waits for Tautulli and links it to Plex with the release Secret's
// plex-token, once the server is claimed and the token proven.
func (r *Runner) wireTautulli(ctx context.Context, res *Result, st *wiringState) error {
	c, timeout := r.Config, st.timeout
	owned, plexIdentity, plex := st.owned, st.plexIdentity, st.plex
	if plexIdentity == nil {
		res.Steps = append(res.Steps, Step{Name: "tautulli/plex", Result: stepPending, Detail: plexNotDeployed})
		return nil
	}
	key, err := ReadSecret(c.Tautulli.APIKeyFile)
	if err != nil {
		return r.ensure(res, "tautulli/credentials", apps.Unchanged, err)
	}
	// The PMS link is token-based: trusting a network range would expose the
	// server unauthenticated through the Gateway, whose Envoy comes from a pod
	// IP. No token therefore means pending, not a tokenless write.
	plexToken, haveToken, err := ReadOptionalSecret(c.Tautulli.PlexTokenFile)
	if err != nil {
		return r.ensure(res, "tautulli/plex", apps.Unchanged, err)
	}
	// Why the link will not be written, "" when it will. The token is proven
	// against Plex before touching Tautulli: its identity check reads Plex's
	// unauthenticated /identity, and /library/sections answers 401 to a token
	// Plex does not accept.
	pendingReason, pendingShort := "", ""
	if !haveToken {
		// box fills the token in from Plex's own settings on every apply, so
		// claiming the server is the person's part here.
		pendingReason = plexTokenMissing(plexIdentity, "Tautulli", c.Rehearsal)
		pendingShort = noPlexToken
	} else if err := plex.VerifyToken(ctx, plexToken); err != nil {
		detail, ok := plexTokenPending(plexIdentity, err, c.Rehearsal)
		if !ok {
			return r.ensure(res, "tautulli/plex", apps.Unchanged, err)
		}
		pendingReason, pendingShort = detail, plexNotClaimed
	}
	tt := apps.NewTautulli(c.Tautulli.URL, key)
	r.logf("waiting for Tautulli at %s", c.Tautulli.URL)
	if err := tt.WaitReady(ctx, timeout); err != nil {
		return r.ensure(res, "tautulli/ready", apps.Unchanged, err)
	}
	r.okStep(res, "tautulli/ready", c.Tautulli.URL)
	if pendingReason != "" {
		res.Steps = append(res.Steps, Step{Name: "tautulli/plex", Result: stepPending, Detail: pendingReason})
		r.stepLog("tautulli/plex", "pending ("+pendingShort+")")
	} else {
		plexHost, plexPort, err := hostPort(c.Plex.URL)
		if err != nil {
			return r.ensure(res, "tautulli/plex", apps.Unchanged, err)
		}
		// Tautulli withholds pms_token, so the fingerprint of the token last
		// written and proven makes a Secret rotation visible (owned.json).
		change, err := tt.EnsurePlexConnection(ctx, plexHost, plexPort,
			plexIdentity.MachineIdentifier, plexToken, owned.TautulliPlexTokenFingerprint())
		if err := r.ensure(res, "tautulli/plex", change, err); err != nil {
			return err
		}
		// Only after the write and its proof succeeded: a fingerprint recorded
		// for an unaccepted write would mask a rotation.
		owned.SetTautulliPlexTokenFingerprint(apps.PlexTokenFingerprint(plexToken))
	}
	return nil
}
