package wiring

import (
	"context"

	"github.com/swizzin/s5n/internal/apps"
)

// wireDeluge waits for Deluge, proves its web password by reading the daemon's
// libtorrent version, and creates every Arr category label. Its web UI's password is
// the Secret's, and the version read is the proof that the credential the Arrs are
// about to get works.
func (r *Runner) wireDeluge(ctx context.Context, res *Result, st *wiringState) error {
	c, timeout := r.Config, st.timeout
	dlPassword, err := ReadSecret(c.Deluge.PasswordFile)
	if err != nil {
		return r.ensure(res, "deluge/credentials", apps.Unchanged, err)
	}
	dl := apps.NewDeluge(c.Deluge.URL, c.Deluge.URLBase, dlPassword)
	st.dl = dl
	dlHost, dlPort, err := hostPort(c.Deluge.URL)
	if err != nil {
		return r.ensure(res, "deluge/url", apps.Unchanged, err)
	}
	st.dlHost, st.dlPort, st.dlPassword = dlHost, dlPort, dlPassword
	r.logf("waiting for Deluge at %s", c.Deluge.URL)
	if err := dl.WaitReady(ctx, timeout); err != nil {
		return r.ensure(res, "deluge/ready", apps.Unchanged, err)
	}
	version, err := dl.LibtorrentVersion(ctx)
	if err != nil {
		return r.ensure(res, "deluge/ready", apps.Unchanged, err)
	}
	r.okStep(res, "deluge/ready", "libtorrent "+version)

	// Every Arr's Deluge category is a label the plugin must hold before a grab
	// sets it (deluge_label/core.py:315-318 at 2.2.0); the Arr's own client test
	// creates one only while it tests, so each is made here once.
	seen := map[string]bool{}
	for _, inst := range c.Instances {
		label := labelValue(downloadCategory(inst))
		if seen[label] {
			continue
		}
		seen[label] = true
		change, err := dl.EnsureLabel(ctx, label)
		if err := r.ensure(res, "deluge/label/"+label, change, err); err != nil {
			return err
		}
	}
	return nil
}
