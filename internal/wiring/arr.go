package wiring

import (
	"context"
	"fmt"
	"strings"

	"github.com/swizzin/s5n/internal/apps"
)

// wireArrs waits for every Arr instance, writes its download clients, root folder and
// hardlink setting, and collects the Arr API keys Prowlarr and the indexers copy.
//
//nolint:gocognit // one client and one root-folder check per app, in the order the run takes them
func (r *Runner) wireArrs(ctx context.Context, res *Result, st *wiringState) error {
	c, timeout := r.Config, st.timeout
	owned := st.owned
	arrKeys := map[string]string{}
	st.arrKeys = arrKeys
	if c.Qbittorrent != nil {
		var err error
		if st.qbitHost, st.qbitPort, err = hostPort(c.Qbittorrent.URL); err != nil {
			return r.ensure(res, "qbittorrent/url", apps.Unchanged, err)
		}
	}

	for _, inst := range c.Instances {
		key, err := ReadSecret(inst.APIKeyFile)
		if err != nil {
			return r.ensure(res, inst.Name+"/credentials", apps.Unchanged, err)
		}
		arrKeys[inst.Name] = key
		arr := apps.NewArr(apps.Kind(inst.Kind), inst.Name, inst.URL, inst.URLBase, key)
		r.logf("waiting for %s at %s%s", inst.Name, inst.URL, inst.URLBase)
		if err := arr.WaitReady(ctx, timeout); err != nil {
			return r.ensure(res, inst.Name+"/ready", apps.Unchanged, err)
		}
		r.okStep(res, inst.Name+"/ready", inst.URL+inst.URLBase)

		if st.qbit != nil {
			result, err := arr.EnsureDownloadClient(ctx, apps.DownloadClientSpec{
				Name: qbitClientName,
				// The directory the instance's torrents are in, which a
				// migrated box keeps.
				Category: downloadCategory(inst),
				Host:     st.qbitHost,
				Port:     st.qbitPort,
				// Owned as empty: qBittorrent skips its login for the release's
				// addresses, so one an older install stored is overwritten here.
				Username: "",
				Password: "",
			}, owned.ArrDownloadClientID(inst.Name))
			if err == nil && result.ID != 0 {
				owned.SetArrDownloadClientID(inst.Name, result.ID)
			}
			if err := r.ensureResult(res, inst.Name+"/downloadclient", result, err); err != nil {
				return err
			}
		}
		if st.sab != nil {
			// The same rule as qBittorrent's client: the live object is the operator's,
			// and only the data-contract fields are overlaid.
			result, err := arr.EnsureDownloadClient(ctx, apps.DownloadClientSpec{
				Implementation: "Sabnzbd",
				Protocol:       protocolUsenet,
				Name:           sabClientName,
				// SABnzbd folds every category name and the Arr refuses one the app
				// does not list, so the client carries the folded name; the directory
				// keeps the Arrs' spelling (4K/Movies under 4k/movies).
				Category: strings.ToLower(downloadCategory(inst)),
				Host:     st.sabHost,
				Port:     st.sabPort,
				URLBase:  c.Sabnzbd.URLBase,
				APIKey:   st.sabKey,
			}, owned.ArrSabnzbdClientID(inst.Name))
			if err == nil && result.ID != 0 {
				owned.SetArrSabnzbdClientID(inst.Name, result.ID)
			}
			if err := r.ensureResult(res, inst.Name+"/sabnzbd", result, err); err != nil {
				return err
			}
		}
		if st.nzb != nil {
			// No urlBase: the route strips /nzbget and the app answers at the pod's
			// root. The username and password are empty because the chart seals the
			// control login empty, so the API needs none.
			result, err := arr.EnsureDownloadClient(ctx, apps.DownloadClientSpec{
				Implementation: "Nzbget",
				Protocol:       protocolUsenet,
				Name:           nzbClientName,
				// NZBGet matches a category without case, but the Arr's own test
				// compares the name exactly (Nzbget.cs:303-317 at v5.0.0.3041), so
				// this carries the spelling the chart's init creates.
				Category: downloadCategory(inst),
				Host:     st.nzbHost,
				Port:     st.nzbPort,
			}, owned.ArrNzbgetClientID(inst.Name))
			if err == nil && result.ID != 0 {
				owned.SetArrNzbgetClientID(inst.Name, result.ID)
			}
			if err := r.ensureResult(res, inst.Name+"/nzbget", result, err); err != nil {
				return err
			}
		}
		if st.tr != nil {
			// Transmission's category is a label, and each Arr restricts it to
			// letters and hyphens (TransmissionSettings.cs:18 at the pinned tags),
			// which a migrated category like 4K/Movies cannot be. The client carries
			// no category and the instance's own download directory instead, the
			// same /data/downloads/<category> qBittorrent saves under. Lidarr refuses
			// a category beside a directory outright (TransmissionSettings.cs:22-24
			// at v4.0.0.5292). The directory alone keeps each Arr to its own
			// downloads: every Arr skips a torrent outside it by whole path segment
			// (TransmissionBase.cs:69-72 at v5.0.0.3119 and v7.1.0.10948, :60-65 at
			// v4.0.0.5292; OsPath.Contains), so no label is needed.
			result, err := arr.EnsureDownloadClient(ctx, apps.DownloadClientSpec{
				Implementation: "Transmission",
				Protocol:       protocolTorrent,
				Name:           trClientName,
				Directory:      inst.SavePath,
				Host:           st.trHost,
				Port:           st.trPort,
				URLBase:        c.Transmission.URLBase,
				Priority:       trClientPriority,
			}, owned.ArrTransmissionClientID(inst.Name))
			if err == nil && result.ID != 0 {
				owned.SetArrTransmissionClientID(inst.Name, result.ID)
			}
			if err := r.ensureResult(res, inst.Name+"/transmission", result, err); err != nil {
				return err
			}
		}
		if st.rt != nil {
			// rTorrent takes both: its category is a label set through d.custom1, and
			// its directory the instance's own /data/downloads/<category>
			// (Download/Clients/rTorrent/RTorrent.cs:86,106 at v5.0.0.3041). The
			// urlBase is the Arr's default "RPC2", the path the filter answers.
			result, err := arr.EnsureDownloadClient(ctx, apps.DownloadClientSpec{
				Implementation: "RTorrent",
				Protocol:       protocolTorrent,
				Name:           rtClientName,
				Category:       downloadCategory(inst),
				Directory:      inst.SavePath,
				Host:           st.rtHost,
				Port:           st.rtPort,
				URLBase:        "RPC2",
				Priority:       rtClientPriority,
			}, owned.ArrRtorrentClientID(inst.Name))
			if err == nil && result.ID != 0 {
				owned.SetArrRtorrentClientID(inst.Name, result.ID)
			}
			if err := r.ensureResult(res, inst.Name+"/rtorrent", result, err); err != nil {
				return err
			}
		}
		if st.dl != nil {
			// Deluge's category is a label its settings restrict to letters, digits and
			// hyphens (DelugeSettings.cs:14 at the pinned tags); the client carries the fold
			// and the instance's own directory, so a download lands in /data/downloads/<category>.
			label := labelValue(downloadCategory(inst))
			// Existing torrents from before the label was set would drop out of the
			// Arr's queue, which asks the plugin for the label alone.
			count, err := st.dl.LabelTorrents(ctx, inst.SavePath, label)
			detail := "0 unlabeled"
			if count > 0 {
				detail = fmt.Sprintf("%d labeled", count)
			}
			if err != nil {
				return r.ensure(res, inst.Name+"/deluge/labels", apps.Unchanged, err)
			}
			r.okStep(res, inst.Name+"/deluge/labels", detail)
			result, err := arr.EnsureDownloadClient(ctx, apps.DownloadClientSpec{
				Implementation: "Deluge",
				Protocol:       protocolTorrent,
				Name:           dlClientName,
				Category:       label,
				Directory:      inst.SavePath,
				Host:           st.dlHost,
				Port:           st.dlPort,
				URLBase:        c.Deluge.URLBase,
				Password:       st.dlPassword,
				Priority:       delClientPriority,
			}, owned.ArrDelugeClientID(inst.Name))
			if err == nil && result.ID != 0 {
				owned.SetArrDelugeClientID(inst.Name, result.ID)
			}
			if err := r.ensureResult(res, inst.Name+"/deluge", result, err); err != nil {
				return err
			}
		}
		change, err := arr.EnsureRootFolder(ctx, inst.RootFolder)
		if err := r.ensure(res, inst.Name+"/rootfolder", change, err); err != nil {
			return err
		}
		change, err = arr.EnsureHardlinks(ctx)
		if err := r.ensure(res, inst.Name+"/hardlinks", change, err); err != nil {
			return err
		}
	}
	return nil
}
