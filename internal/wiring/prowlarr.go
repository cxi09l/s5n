package wiring

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/swizzin/s5n/internal/apps"
)

// wireProwlarr waits for Prowlarr, registers every Arr instance as an application and
// registers every download client the release runs.
//
//nolint:gocognit // every application and client the release runs, in the order the run takes them
func (r *Runner) wireProwlarr(ctx context.Context, res *Result, st *wiringState) error {
	c, timeout := r.Config, st.timeout
	owned := st.owned
	key, err := ReadSecret(c.Prowlarr.APIKeyFile)
	if err != nil {
		return r.ensure(res, "prowlarr/credentials", apps.Unchanged, err)
	}
	p := apps.NewProwlarr(c.Prowlarr.URL, c.Prowlarr.URLBase, c.Prowlarr.SelfURL, key)
	r.logf("waiting for Prowlarr at %s%s", c.Prowlarr.URL, c.Prowlarr.URLBase)
	if err := p.WaitReady(ctx, timeout); err != nil {
		return r.ensure(res, "prowlarr/ready", apps.Unchanged, err)
	}
	r.okStep(res, "prowlarr/ready", c.Prowlarr.URL+c.Prowlarr.URLBase)
	//nolint:dupl // each indexer names the Arrs in its own vocabulary, so the rows are not shared
	for _, inst := range c.Instances {
		var impl string
		switch apps.Kind(inst.Kind) {
		case apps.Sonarr:
			impl = "Sonarr"
		case apps.Radarr:
			impl = "Radarr"
		case apps.Lidarr:
			// Prowlarr registers Lidarr as "Lidarr" and talks to it over
			// Lidarr's /api/v1 (prowlarr@v3.1.0.5799:
			// src/NzbDrone.Core/Applications/Lidarr/Lidarr.cs).
			impl = "Lidarr"
		default:
			return r.ensure(res, "prowlarr/application/"+inst.Name, apps.Unchanged,
				fmt.Errorf("instance %q: unknown Arr kind %q has no Prowlarr application implementation", inst.Name, inst.Kind))
		}
		result, err := p.EnsureApplication(ctx, apps.ApplicationSpec{
			Name:           inst.Name,
			Implementation: impl,
			BaseURL:        strings.TrimRight(inst.URL, "/") + inst.URLBase,
			APIKey:         st.arrKeys[inst.Name],
		}, owned.ProwlarrApplicationID(inst.Name), owned.ProwlarrApplicationFingerprint(inst.Name))
		if err == nil && result.ID != 0 {
			owned.SetProwlarrApplicationID(inst.Name, result.ID)
			// The Arr's key, proven by Prowlarr's own test above: recorded only
			// now, like every other fingerprint.
			owned.SetProwlarrApplicationFingerprint(inst.Name, apps.SecretFingerprint(st.arrKeys[inst.Name]))
		}
		if err := r.ensureResult(res, "prowlarr/application/"+inst.Name, result, err); err != nil {
			return err
		}
	}

	// Prowlarr's search page grabs into a download client of its own, so every
	// client the release runs is registered here too. Prowlarr names the category
	// field `category` for every client, where an Arr names it per app.
	prowlarrDownloads := filepath.Join(c.Prowlarr.SavePath, prowlarrCategory)
	if st.qbit != nil {
		result, err := p.EnsureDownloadClient(ctx, apps.DownloadClientSpec{
			Name:     qbitClientName,
			Category: prowlarrCategory,
			Host:     st.qbitHost,
			Port:     st.qbitPort,
			// Owned as empty: qBittorrent skips its login for the release's
			// addresses, so one an older install stored is overwritten here.
			Username: "",
			Password: "",
		}, owned.ProwlarrDownloadClientID(prowlarrClientQBittorrent))
		if err == nil && result.ID != 0 {
			owned.SetProwlarrDownloadClientID(prowlarrClientQBittorrent, result.ID)
		}
		if err := r.ensureResult(res, "prowlarr/downloadclient", result, err); err != nil {
			return err
		}
	}
	if st.sab != nil {
		// SAB folds every category name, so the client carries the folded one.
		result, err := p.EnsureDownloadClient(ctx, apps.DownloadClientSpec{
			Implementation: "Sabnzbd",
			Protocol:       protocolUsenet,
			Name:           sabClientName,
			Category:       strings.ToLower(prowlarrCategory),
			Host:           st.sabHost,
			Port:           st.sabPort,
			URLBase:        c.Sabnzbd.URLBase,
			APIKey:         st.sabKey,
		}, owned.ProwlarrDownloadClientID(prowlarrClientSabnzbd))
		if err == nil && result.ID != 0 {
			owned.SetProwlarrDownloadClientID(prowlarrClientSabnzbd, result.ID)
		}
		if err := r.ensureResult(res, "prowlarr/sabnzbd", result, err); err != nil {
			return err
		}
	}
	if st.nzb != nil {
		// No urlBase: the route strips /nzbget and the app answers at the pod's
		// root. The username and password are empty because the chart seals the
		// control login empty, so the API needs none.
		result, err := p.EnsureDownloadClient(ctx, apps.DownloadClientSpec{
			Implementation: "Nzbget",
			Protocol:       protocolUsenet,
			Name:           nzbClientName,
			Category:       prowlarrCategory,
			Host:           st.nzbHost,
			Port:           st.nzbPort,
		}, owned.ProwlarrDownloadClientID(prowlarrClientNzbget))
		if err == nil && result.ID != 0 {
			owned.SetProwlarrDownloadClientID(prowlarrClientNzbget, result.ID)
		}
		if err := r.ensureResult(res, "prowlarr/nzbget", result, err); err != nil {
			return err
		}
	}
	if st.tr != nil {
		// Transmission's category is a label it restricts to letters and hyphens,
		// and Prowlarr refuses one beside a directory (TransmissionSettings.cs:21-23
		// at v3.2.0.5840): the client carries the directory alone.
		result, err := p.EnsureDownloadClient(ctx, apps.DownloadClientSpec{
			Implementation: "Transmission",
			Protocol:       protocolTorrent,
			Name:           trClientName,
			Directory:      prowlarrDownloads,
			Host:           st.trHost,
			Port:           st.trPort,
			URLBase:        c.Transmission.URLBase,
			Priority:       trClientPriority,
		}, owned.ProwlarrDownloadClientID(prowlarrClientTransmission))
		if err == nil && result.ID != 0 {
			owned.SetProwlarrDownloadClientID(prowlarrClientTransmission, result.ID)
		}
		if err := r.ensureResult(res, "prowlarr/transmission", result, err); err != nil {
			return err
		}
	}
	if st.rt != nil {
		// rTorrent takes both: its category is a label set through d.custom1, and
		// its directory is Prowlarr's own downloads path
		// (RTorrentSettings.cs:55-58 at v3.2.0.5840). The urlBase is the app's
		// default "RPC2", the path the filter answers.
		result, err := p.EnsureDownloadClient(ctx, apps.DownloadClientSpec{
			Implementation: "RTorrent",
			Protocol:       protocolTorrent,
			Name:           rtClientName,
			Category:       prowlarrCategory,
			Directory:      prowlarrDownloads,
			Host:           st.rtHost,
			Port:           st.rtPort,
			URLBase:        "RPC2",
			Priority:       rtClientPriority,
		}, owned.ProwlarrDownloadClientID(prowlarrClientRtorrent))
		if err == nil && result.ID != 0 {
			owned.SetProwlarrDownloadClientID(prowlarrClientRtorrent, result.ID)
		}
		if err := r.ensureResult(res, "prowlarr/rtorrent", result, err); err != nil {
			return err
		}
	}
	if st.dl != nil {
		// Prowlarr's Deluge settings have a category but no directory
		// (DelugeSettings.cs:48-49 at v3.2.0.5840), so the client carries
		// Prowlarr's own category and Deluge saves under its configured path.
		// The label must exist before a grab sets it; see EnsureLabel.
		change, err := st.dl.EnsureLabel(ctx, prowlarrCategory)
		if err := r.ensure(res, "deluge/label/"+prowlarrCategory, change, err); err != nil {
			return err
		}
		result, err := p.EnsureDownloadClient(ctx, apps.DownloadClientSpec{
			Implementation: "Deluge",
			Protocol:       protocolTorrent,
			Name:           dlClientName,
			Category:       prowlarrCategory,
			Host:           st.dlHost,
			Port:           st.dlPort,
			URLBase:        c.Deluge.URLBase,
			Password:       st.dlPassword,
			Priority:       delClientPriority,
		}, owned.ProwlarrDownloadClientID(prowlarrClientDeluge))
		if err == nil && result.ID != 0 {
			owned.SetProwlarrDownloadClientID(prowlarrClientDeluge, result.ID)
		}
		if err := r.ensureResult(res, "prowlarr/deluge", result, err); err != nil {
			return err
		}
	}
	return nil
}
