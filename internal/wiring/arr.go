package wiring

import (
	"context"
	"strings"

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
		arr := apps.NewArr(inst.Kind, inst.Name, inst.URL, inst.URLBase, key)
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

// arrLink is how one app that links to the Arrs records its row for each instance
// (Prowlarr's application, autobrr's download client, qui's Arr instance): the step
// prefix the receipt names it by, and its id and key fingerprint in owned.json.
type arrLink struct {
	step           string
	id             func(instance string) int
	fingerprint    func(instance string) string
	setID          func(instance string, id int)
	setFingerprint func(instance, fingerprint string)
	// skip, when set, names why an instance gets no row; "" links it.
	skip func(Instance) string
}

// linkArrs writes one row per Arr instance with write, which gets the recorded id and
// fingerprint. The address carries the Arr's URL base and the key is the Arr's own
// from the release Secret. The id is recorded whenever the app returns one, the key's
// fingerprint only with it: a fingerprint for a write nothing accepted would hide a
// rotation.
func (r *Runner) linkArrs(res *Result, st *wiringState, l arrLink,
	write func(inst Instance, ownedID int, fingerprint string) (apps.EnsureResult, error),
) error {
	for _, inst := range r.Config.Instances {
		name := l.step + inst.Name
		if l.skip != nil {
			if why := l.skip(inst); why != "" {
				res.Steps = append(res.Steps, Step{Name: name, Result: stepSkipped, Detail: why})
				r.stepLog(name, stepSkipped)
				continue
			}
		}
		result, err := write(inst, l.id(inst.Name), l.fingerprint(inst.Name))
		if err == nil && result.ID != 0 {
			l.setID(inst.Name, result.ID)
			l.setFingerprint(inst.Name, apps.SecretFingerprint(st.arrKeys[inst.Name]))
		}
		if err := r.ensureResult(res, name, result, err); err != nil {
			return err
		}
	}
	return nil
}

// arrAddress is an Arr's address as a linking app stores it: its URL and URL base.
func arrAddress(inst Instance) string { return strings.TrimRight(inst.URL, "/") + inst.URLBase }
