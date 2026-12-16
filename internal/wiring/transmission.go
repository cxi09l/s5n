package wiring

import (
	"context"

	"github.com/swizzin/s5n/internal/apps"
)

// wireTransmission waits for Transmission. Like the usenet clients it runs before
// the Arrs, because an Arr's client test dials it.
func (r *Runner) wireTransmission(ctx context.Context, res *Result, st *wiringState) error {
	c := r.Config.Transmission
	host, port, err := r.waitClient(ctx, res, st, "transmission", "Transmission", c.URL, apps.NewTransmission(c.URL, c.URLBase))
	if err != nil {
		return err
	}
	// Transmission's category is a label, and each Arr restricts it to letters and
	// hyphens (TransmissionSettings.cs:18 at the pinned tags), which a migrated
	// category like 4K/Movies cannot be. The client carries no category and the
	// instance's own download directory instead, the same /data/downloads/<category>
	// qBittorrent saves under. Lidarr refuses a category beside a directory outright
	// (TransmissionSettings.cs:22-24 at v4.0.0.5292), and so does Prowlarr
	// (TransmissionSettings.cs:21-23 at v3.2.0.5840). The directory alone keeps each
	// Arr to its own downloads: every Arr skips a torrent outside it by whole path
	// segment (TransmissionBase.cs:69-72 at v5.0.0.3119 and v7.1.0.10948, :60-65 at
	// v4.0.0.5292; OsPath.Contains), so no label is needed.
	spec := func(directory string) apps.DownloadClientSpec {
		return apps.DownloadClientSpec{
			Implementation: "Transmission",
			Protocol:       protocolTorrent,
			Name:           trClientName,
			Directory:      directory,
			Host:           host,
			Port:           port,
			URLBase:        c.URLBase,
			Priority:       trClientPriority,
		}
	}
	st.clients = append(st.clients, downloadClient{
		step: prowlarrClientTransmission, key: prowlarrClientTransmission,
		arrID: (*OwnedRecord).ArrTransmissionClientID, setArrID: (*OwnedRecord).SetArrTransmissionClientID,
		forArr:      func(inst Instance) apps.DownloadClientSpec { return spec(inst.SavePath) },
		forProwlarr: func() apps.DownloadClientSpec { return spec(r.prowlarrDownloads()) },
	})
	return nil
}
