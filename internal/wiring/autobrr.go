package wiring

import (
	"context"
	"fmt"
	"strings"

	"github.com/swizzin/s5n/internal/apps"
	"github.com/swizzin/s5n/internal/delconf"
)

// wireAutobrr waits for autobrr, opens a session with the release Secret's password
// and registers every downloader the release can point it at.
//
//nolint:gocognit // every downloader the release runs, in the order the run takes them
func (r *Runner) wireAutobrr(ctx context.Context, res *Result, st *wiringState) error {
	c, timeout := r.Config, st.timeout
	owned := st.owned
	password, err := ReadSecret(c.Autobrr.PasswordFile)
	if err != nil {
		return r.ensure(res, "autobrr/credentials", apps.Unchanged, err)
	}
	a := apps.NewAutobrr(c.Autobrr.URL, c.Autobrr.URLBase, c.Autobrr.Username, password)
	r.logf("waiting for autobrr at %s%s", c.Autobrr.URL, c.Autobrr.URLBase)
	// autobrr starts with an unreachable OIDC issuer and retries in the
	// background, so readiness is only the HTTP API's.
	if err := a.WaitReady(ctx, timeout); err != nil {
		return r.ensure(res, "autobrr/ready", apps.Unchanged, err)
	}
	r.okStep(res, "autobrr/ready", c.Autobrr.URL+c.Autobrr.URLBase)
	if err := a.Login(ctx); err != nil {
		return r.ensure(res, "autobrr/login", apps.Unchanged, loginFailed(err, "autobrr"))
	}
	r.okStep(res, "autobrr/login", c.Autobrr.Username)
	if c.Qbittorrent != nil {
		result, err := a.EnsureDownloader(ctx, apps.DownloaderSpec{
			Name: qbitClientName,
			Type: "QBITTORRENT",
			Host: strings.TrimRight(c.Qbittorrent.URL, "/"),
			// Owned as empty; autobrr holds no qBittorrent credential.
			Username: "",
			Password: "",
		}, owned.AutobrrClientID(qbitClientName), owned.AutobrrClientFingerprint(qbitClientName))
		if err == nil && result.ID != 0 {
			owned.SetAutobrrClientID(qbitClientName, result.ID)
		}
		if err := r.ensureResult(res, "autobrr/downloader/qbittorrent", result, err); err != nil {
			return err
		}
	}
	if c.Transmission != nil {
		// autobrr appends /rpc to the host it is given, so the address carries the
		// route's prefix and not the daemon's endpoint
		// (internal/domain/downloader.go at v1.91.1: transmissionBuildLegacyHost).
		result, err := a.EnsureDownloader(ctx, apps.DownloaderSpec{
			Name: trClientName,
			Type: "TRANSMISSION",
			Host: strings.TrimRight(c.Transmission.URL, "/") + c.Transmission.URLBase,
		}, owned.AutobrrClientID(trClientName), owned.AutobrrClientFingerprint(trClientName))
		if err == nil && result.ID != 0 {
			owned.SetAutobrrClientID(trClientName, result.ID)
		}
		if err := r.ensureResult(res, "autobrr/downloader/transmission", result, err); err != nil {
			return err
		}
	}
	if c.Rtorrent != nil {
		// autobrr's rTorrent host is the whole XML-RPC URL, filter listener and
		// path included: its client posts it verbatim
		// (internal/downloader/service.go:395-427 at v1.92.0, rtorrent.Config.Addr).
		result, err := a.EnsureDownloader(ctx, apps.DownloaderSpec{
			Name: rtClientName,
			Type: "RTORRENT",
			Host: strings.TrimRight(c.Rtorrent.URL, "/") + "/RPC2",
		}, owned.AutobrrClientID(rtClientName), owned.AutobrrClientFingerprint(rtClientName))
		if err == nil && result.ID != 0 {
			owned.SetAutobrrClientID(rtClientName, result.ID)
		}
		if err := r.ensureResult(res, "autobrr/downloader/rtorrent", result, err); err != nil {
			return err
		}
	}
	if c.Deluge != nil && c.Deluge.AutobrrPasswordFile != "" {
		// Deluge's client is the daemon's protocol, not the web API: host and port
		// stay apart (internal/downloader/service.go at v1.92.0), and go-deluge
		// always skips the daemon's self-signed certificate (delugeclient.go:219-224
		// at v1.4.0).
		password, err := ReadSecret(c.Deluge.AutobrrPasswordFile)
		if err != nil {
			return r.ensure(res, "autobrr/downloader/deluge", apps.Unchanged, err)
		}
		result, err := a.EnsureDownloader(ctx, apps.DownloaderSpec{
			Name:     dlClientName,
			Type:     "DELUGE_V2",
			Host:     c.Deluge.DaemonHost,
			Port:     c.Deluge.DaemonPort,
			Username: delconf.AutobrrUser,
			Password: password,
		}, owned.AutobrrClientID(dlClientName), owned.AutobrrClientFingerprint(dlClientName))
		if err == nil && result.ID != 0 {
			owned.SetAutobrrClientID(dlClientName, result.ID)
			owned.SetAutobrrClientFingerprint(dlClientName, apps.SecretFingerprint(password))
		}
		if err := r.ensureResult(res, "autobrr/downloader/deluge", result, err); err != nil {
			return err
		}
	}
	// One client per Arr instance, HD and 4K alike. The host carries the Arr's
	// base path, which autobrr uses verbatim, and the key is the Arr's own from
	// the release Secret. Filters and actions are the operator's.
	//nolint:dupl // each indexer names the Arrs in its own vocabulary, so the rows are not shared
	for _, inst := range c.Instances {
		var kind string
		switch apps.Kind(inst.Kind) {
		case apps.Sonarr:
			kind = "SONARR"
		case apps.Radarr:
			kind = "RADARR"
		case apps.Lidarr:
			// autobrr's Arr clients are one type per app, and LIDARR is its own
			// (internal/domain/downloader.go at v1.91.1: DownloaderTypeLidarr).
			kind = "LIDARR"
		default:
			return r.ensure(res, "autobrr/downloader/"+inst.Name, apps.Unchanged,
				fmt.Errorf("instance %q: unknown Arr kind %q has no autobrr download client type", inst.Name, inst.Kind))
		}
		result, err := a.EnsureDownloader(ctx, apps.DownloaderSpec{
			Name:   inst.Name,
			Type:   kind,
			Host:   strings.TrimRight(inst.URL, "/") + inst.URLBase,
			APIKey: st.arrKeys[inst.Name],
		}, owned.AutobrrClientID(inst.Name), owned.AutobrrClientFingerprint(inst.Name))
		if err == nil && result.ID != 0 {
			owned.SetAutobrrClientID(inst.Name, result.ID)
			owned.SetAutobrrClientFingerprint(inst.Name, apps.SecretFingerprint(st.arrKeys[inst.Name]))
		}
		if err := r.ensureResult(res, "autobrr/downloader/"+inst.Name, result, err); err != nil {
			return err
		}
	}
	return nil
}
