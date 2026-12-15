package wiring

import (
	"context"

	"github.com/swizzin/s5n/internal/apps"
)

// wireArrs waits for every Arr instance, writes its download clients, root folder and
// hardlink setting, and collects the Arr API keys Prowlarr and the indexers copy.
func (r *Runner) wireArrs(ctx context.Context, res *Result, st *wiringState) error {
	c, timeout := r.Config, st.timeout
	arrKeys := map[string]string{}
	st.arrKeys = arrKeys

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

		if err := r.registerArrClients(ctx, res, st, inst, arr.EnsureDownloadClient); err != nil {
			return err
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
