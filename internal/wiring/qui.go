package wiring

import (
	"context"
	"fmt"
	"strings"

	"github.com/swizzin/s5n/internal/apps"
)

// wireQui waits for qui, opens a session with the release Secret's password and
// writes its qBittorrent instance and Arr rows.
func (r *Runner) wireQui(ctx context.Context, res *Result, st *wiringState) error {
	c, timeout := r.Config, st.timeout
	owned := st.owned
	password, err := ReadSecret(c.Qui.PasswordFile)
	if err != nil {
		return r.ensure(res, "qui/credentials", apps.Unchanged, err)
	}
	q := apps.NewQui(c.Qui.URL, c.Qui.URLBase, c.Qui.Username, password)
	r.logf("waiting for qui at %s%s", c.Qui.URL, c.Qui.URLBase)
	// qui exits instead of serving when its OIDC issuer is unreachable, so a
	// timeout here is a configuration error.
	if err := q.WaitReady(ctx, timeout); err != nil {
		return r.ensure(res, "qui/ready", apps.Unchanged, err)
	}
	r.okStep(res, "qui/ready", c.Qui.URL+c.Qui.URLBase)
	if err := q.Login(ctx); err != nil {
		return r.ensure(res, "qui/login", apps.Unchanged, loginFailed(err, "qui"))
	}
	r.okStep(res, "qui/login", c.Qui.Username)
	if c.Qbittorrent == nil {
		// An instance needs a qBittorrent to point at; saying so beats a step that
		// never runs.
		if err := r.ensure(res, "qui/instance", apps.Skipped, nil); err != nil {
			return err
		}
	} else {
		result, err := q.EnsureInstance(ctx, apps.QuiInstanceSpec{
			Name: qbitClientName,
			Host: strings.TrimRight(c.Qbittorrent.URL, "/"),
			// Owned as empty: qBittorrent skips its login for the release's
			// addresses, so qui's instance holds no credential either.
			Username: "",
			Password: "",
			// /data is the same path in every app and qBittorrent saves under
			// /data/downloads/<category>, so no second path mapping is needed.
			HasLocalFilesystemAccess: true,
		}, owned.QuiInstanceID())
		if err == nil && result.ID != 0 {
			owned.SetQuiInstanceID(result.ID)
		}
		if err := r.ensureResult(res, "qui/instance", result, err); err != nil {
			return err
		}
	}
	// One Arr instance per Sonarr and Radarr: qui's integration resolves a title
	// to the ID it searches for, made from qui's pod, so a row that cannot reach
	// its Arr is qui's own test failing -- the receipt's proof that the catalog's
	// `calls` and the callee's ingress agree.
	//
	// The address carries the Arr's URL base, as autobrr's does. Lidarr has no
	// instance type in qui (internal/models/arr_instance.go at v1.36.1), so it is
	// reported skipped.
	for _, inst := range c.Instances {
		var kind string
		switch apps.Kind(inst.Kind) {
		case apps.Sonarr:
			// qui's instance types are the app names themselves
			// (internal/models/arr_instance.go at v1.36.1).
			kind = string(apps.Sonarr)
		case apps.Radarr:
			kind = string(apps.Radarr)
		default:
			name := "qui/arr/" + inst.Name
			res.Steps = append(res.Steps, Step{Name: name, Result: "skipped",
				Detail: fmt.Sprintf("qui has no %s instance type", inst.Kind)})
			r.stepLog(name, "skipped")
			continue
		}
		result, err := q.EnsureArrInstance(ctx, apps.QuiArrSpec{
			Name:    inst.Name,
			Type:    kind,
			BaseURL: strings.TrimRight(inst.URL, "/") + inst.URLBase,
			APIKey:  st.arrKeys[inst.Name],
		}, owned.QuiArrInstanceID(inst.Name), owned.QuiArrInstanceFingerprint(inst.Name))
		if err == nil && result.ID != 0 {
			owned.SetQuiArrInstanceID(inst.Name, result.ID)
			// Only after qui's own test proved the row: a fingerprint recorded for
			// a write nothing accepted would hide a rotation.
			owned.SetQuiArrInstanceFingerprint(inst.Name, apps.SecretFingerprint(st.arrKeys[inst.Name]))
		}
		if err := r.ensureResult(res, "qui/arr/"+inst.Name, result, err); err != nil {
			return err
		}
	}
	return nil
}
