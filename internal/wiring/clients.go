package wiring

import (
	"context"
	"path/filepath"

	"github.com/swizzin/s5n/internal/apps"
)

// downloadClient is a client the run started, as every Arr and Prowlarr are told
// about it. Each client's wire step appends one once the client answers, so the
// Arrs and Prowlarr register them in the order work() started them.
type downloadClient struct {
	// step names the receipt rows: <arr>/<step> and prowlarr/<step>.
	step string
	// key is the client's name in owned.json's Prowlarr record.
	key string
	// arrID and setArrID are its per-Arr record in owned.json.
	arrID    func(*OwnedRecord, string) int
	setArrID func(*OwnedRecord, string, int)
	// forArr and forProwlarr are the client as that app's settings spell it.
	forArr      func(inst Instance) apps.DownloadClientSpec
	forProwlarr func() apps.DownloadClientSpec
	// prepareArr and prepareProwlarr, when set, run first and record their own
	// rows: Deluge's labels, which must exist before the client names one.
	prepareArr      func(ctx context.Context, res *Result, inst Instance) error
	prepareProwlarr func(ctx context.Context, res *Result) error
}

// ensureFunc is an app's EnsureDownloadClient.
type ensureFunc func(context.Context, apps.DownloadClientSpec, int) (apps.EnsureResult, error)

// registerArrClients writes every client into one Arr.
func (r *Runner) registerArrClients(ctx context.Context, res *Result, st *wiringState, inst Instance, ensure ensureFunc) error {
	for _, dc := range st.clients {
		if dc.prepareArr != nil {
			if err := dc.prepareArr(ctx, res, inst); err != nil {
				return err
			}
		}
		result, err := ensure(ctx, dc.forArr(inst), dc.arrID(st.owned, inst.Name))
		if err == nil && result.ID != 0 {
			dc.setArrID(st.owned, inst.Name, result.ID)
		}
		if err := r.ensureResult(res, inst.Name+"/"+dc.step, result, err); err != nil {
			return err
		}
	}
	return nil
}

// registerProwlarrClients writes every client into Prowlarr, for its search page's
// grabs.
func (r *Runner) registerProwlarrClients(ctx context.Context, res *Result, st *wiringState, ensure ensureFunc) error {
	for _, dc := range st.clients {
		if dc.prepareProwlarr != nil {
			if err := dc.prepareProwlarr(ctx, res); err != nil {
				return err
			}
		}
		result, err := ensure(ctx, dc.forProwlarr(), st.owned.ProwlarrDownloadClientID(dc.key))
		if err == nil && result.ID != 0 {
			st.owned.SetProwlarrDownloadClientID(dc.key, result.ID)
		}
		if err := r.ensureResult(res, "prowlarr/"+dc.step, result, err); err != nil {
			return err
		}
	}
	return nil
}

// prowlarrDownloads is the directory Prowlarr's own grabs save under.
func (r *Runner) prowlarrDownloads() string {
	return filepath.Join(r.Config.Prowlarr.SavePath, prowlarrCategory)
}
