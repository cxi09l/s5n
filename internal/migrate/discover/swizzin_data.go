package discover

// swizzin_data.go turns a swizzin source's stored paths into the plan's data
// roots and homeMoves: top-level data trees inside the single owner's home are
// renamed into the chosen data root, outside-home trees stay where they are as
// extra roots, and every stored path gets a path rule under the data contract.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/swizzin/s5n/internal/homeguard"
	"github.com/swizzin/s5n/internal/migrate/plan"
)

// swizzinTop is one top-level data tree under the owner's home.
type swizzinTop struct {
	download bool
	media    bool
}

// findSwizzinData is findData for a swizzin source: the shared chooser already
// named the data root; stored paths decide the home moves and extra roots.
//
//nolint:gocognit // gathers stored paths, classifies top trees, checks moves and settles extra roots.
func (d *discovery) findSwizzinData(ctx context.Context) ([]plan.Data, error) {
	layout := d.inv.Layout
	home := path.Clean(layout.Home)
	dataRoot := path.Clean(layout.DataRoot)
	if layout.User == "" || home == "/" || home == "." || dataRoot == "/" || dataRoot == "." {
		return nil, fmt.Errorf("the swizzin layout names user %q, home %q and data root %q, which is not a single user's home tree", layout.User, layout.Home, layout.DataRoot)
	}
	placed, err := d.rootFolderPaths(ctx)
	if err != nil {
		return nil, err
	}
	stored, err := d.storedPaths(ctx, placed)
	if err != nil {
		return nil, err
	}

	tops := map[string]*swizzinTop{}
	var outside []storedPath
	for _, sp := range stored {
		if err := swizzinCrossOwner(sp, layout); err != nil {
			return nil, err
		}
		host := path.Clean(sp.host)
		if _, ok := trimDir(host, dataRoot); ok {
			// Already under the chosen data root: no move or extra root needed.
			continue
		}
		top, ok := topUnderHome(host, home)
		if !ok {
			outside = append(outside, sp)
			continue
		}
		if strings.HasPrefix(path.Base(top), ".") {
			return nil, fmt.Errorf("%s stored %s under %s, a dotfile directory: a home move never moves dotfiles or credential directories, so move the data into a plain directory under the home and run discover again",
				sp.app, sp.host, top)
		}
		ti := tops[top]
		if ti == nil {
			ti = &swizzinTop{}
			tops[top] = ti
		}
		if isDownloadClientApp(d.catalogOf(sp.app)) {
			ti.download = true
		} else {
			ti.media = true
		}
	}

	var downloads, media []string
	for top, ti := range tops {
		switch {
		case ti.download && ti.media:
			return nil, fmt.Errorf("%s holds both download and library data, and a home move renames one directory and cannot split it: move one tree out of it and run discover again", top)
		case ti.download:
			downloads = append(downloads, top)
		case ti.media:
			media = append(media, top)
		}
	}
	sort.Strings(downloads)
	sort.Strings(media)

	var moves []plan.HomeMove
	takenLabels := map[string]bool{}
	downloadsRel, mediaRel := "", ""
	if len(downloads) > 0 {
		downloadsRel = plan.DownloadsDir
		for _, top := range downloads {
			target := path.Join(dataRoot, plan.DownloadsDir)
			if len(downloads) > 1 {
				target = path.Join(target, swizzinLabel(top, takenLabels))
			}
			moves = append(moves, plan.HomeMove{From: top, To: target})
		}
	}
	if len(media) > 0 {
		mediaRel = plan.MediaDir
		for _, top := range media {
			target := path.Join(dataRoot, plan.MediaDir)
			if len(media) > 1 {
				target = path.Join(target, swizzinLabel(top, takenLabels))
			} else if path.Base(top) == "music" && d.byApp(navidromeApp) != nil {
				target = path.Join(target, "music")
			}
			moves = append(moves, plan.HomeMove{From: top, To: target})
		}
	}
	sort.Slice(moves, func(i, j int) bool { return moves[i].From < moves[j].From })

	// Failsafes for each home move: same filesystem as the chosen data root,
	// target absent, source checked against the home guard's rule.
	for _, m := range moves {
		if err := d.checkSwizzinMove(m, dataRoot); err != nil {
			return nil, err
		}
	}

	data := &plan.Data{Root: dataRoot, Downloads: downloadsRel, Media: mediaRel}
	if mediaRel != "" {
		data.Folders = d.mediaFolders(dataRoot, mediaRel, movedPlaces(placed, moves))
	}
	entries := []plan.Data{*data}

	// Outside-home stored paths stay where they are and become extra roots.
	if len(outside) > 0 {
		extra, err := d.swizzinExtraRoots(outside, dataRoot)
		if err != nil {
			return nil, err
		}
		entries = append(entries, extra...)
	}
	if err := checkRootsApart(entries); err != nil {
		return nil, err
	}
	d.homeMoves = moves
	return entries, nil
}

// catalogOf is the catalog app behind a box instance name.
func (d *discovery) catalogOf(instance string) string {
	for _, in := range d.instances {
		if in.name == instance {
			return in.app
		}
	}
	app, _ := instanceApp(instance)
	return app
}

// isDownloadClientApp reports whether app is one of the download clients.
func isDownloadClientApp(app string) bool {
	for _, c := range downloadClients {
		if c.app == app {
			return true
		}
	}
	return false
}

// swizzinCrossOwner refuses a stored path under another login user's home.
func swizzinCrossOwner(sp storedPath, layout *SeedLayout) error {
	host := path.Clean(sp.host)
	rest, ok := strings.CutPrefix(host, "/home/")
	if !ok {
		return nil
	}
	user, _, ok := strings.Cut(rest, "/")
	if !ok || user == "" || user == layout.User || user == "s5n" {
		return nil
	}
	return fmt.Errorf("%s stored %s under %s's home, not the single swizzin owner %s's: cross-owner paths are not migrated, so move it under %s or run discover on a single-user box",
		sp.app, sp.host, user, layout.User, layout.Home)
}

// topUnderHome is the first directory of p below home, or false when p is the
// home itself or outside it.
func topUnderHome(p, home string) (string, bool) {
	p, home = path.Clean(p), path.Clean(home)
	rel, ok := strings.CutPrefix(p, home+"/")
	if !ok || rel == "" {
		return "", false
	}
	seg, _, _ := strings.Cut(rel, "/")
	if seg == "" || seg == "." || seg == ".." {
		return "", false
	}
	return path.Join(home, seg), true
}

// swizzinLabel turns a moved tree's base name into a safe target segment.
func swizzinLabel(top string, taken map[string]bool) string {
	base := strings.ToLower(path.Base(top))
	var b strings.Builder
	lastDash := false
	for _, r := range base {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_'
		if ok {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if b.Len() > 0 && !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	label := strings.Trim(b.String(), "-.")
	if label == "" || label == "." || label == ".." {
		label = "data"
	}
	candidate := label
	for n := 2; taken[candidate]; n++ {
		candidate = fmt.Sprintf("%s-%d", label, n)
	}
	taken[candidate] = true
	return candidate
}

// checkSwizzinMove refuses a home move across filesystems, onto an existing
// target, or into an unsafe target.
func (d *discovery) checkSwizzinMove(m plan.HomeMove, dataRoot string) error {
	if problem := homeguard.Problem(m.To); problem != "" {
		return fmt.Errorf("home move target %s %s", m.To, problem)
	}
	fromDev, err := d.device(m.From)
	if err != nil {
		return fmt.Errorf("read the filesystem of %s for its home move: %w", m.From, err)
	}
	rootDev, err := d.device(dataRoot)
	if err != nil {
		return fmt.Errorf("read the filesystem of the data root %s: %w", dataRoot, err)
	}
	if fromDev != rootDev {
		return fmt.Errorf("%s cannot be renamed to %s: they are on different filesystems, and copying would break hardlinks; move the tree to the data root's filesystem or serve it as an outside root by hand, then run discover again", m.From, m.To)
	}
	if _, err := d.swizzinLstat(m.To); err == nil {
		return fmt.Errorf("home move target %s already exists: a home move never overwrites, creates or merges into an existing path, so move it away (or rename it) and run discover again", m.To)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("check home move target %s: %w", m.To, err)
	}
	return nil
}

// swizzinLstat stats a logical source path under the source host root.
func (d *discovery) swizzinLstat(logical string) (fs.FileInfo, error) {
	root := d.inv.Host.Root
	if root == "" {
		root = "/"
	}
	logical = path.Clean(logical)
	if !path.IsAbs(logical) {
		return nil, fmt.Errorf("%q is not an absolute host path", logical)
	}
	full := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(logical, "/")))
	if root != "/" {
		rel, err := filepath.Rel(root, full)
		if err != nil || strings.HasPrefix(rel, "..") {
			return nil, fmt.Errorf("%s resolves outside the source root %s", logical, root)
		}
	}
	return os.Lstat(full)
}

// movedPlaces maps each library root folder through its home move, so the
// media folder logic sees the tree at its target path.
func movedPlaces(list []placed, moves []plan.HomeMove) []placed {
	out := make([]placed, 0, len(list))
	for _, p := range list {
		host := path.Clean(p.host)
		for _, m := range moves {
			if rest, ok := trimDir(host, m.From); ok {
				p.host = path.Join(m.To, rest)
				break
			}
		}
		out = append(out, p)
	}
	return out
}

// swizzinExtraRoots groups outside-home stored paths by filesystem and returns
// one extra plan.Data per common directory.
func (d *discovery) swizzinExtraRoots(outside []storedPath, dataRoot string) ([]plan.Data, error) {
	byDev := map[uint64][]storedPath{}
	for _, sp := range outside {
		host := path.Clean(sp.host)
		if _, ok := trimDir(host, dataRoot); ok {
			continue
		}
		dev, err := d.device(host)
		if err != nil {
			return nil, fmt.Errorf("read the filesystem of %s (%s stored it): %w", host, sp.app, err)
		}
		byDev[dev] = append(byDev[dev], sp)
	}
	taken := map[string]bool{}
	seenRoot := map[string]bool{}
	var entries []plan.Data
	var roots []string
	for _, list := range byDev {
		paths := make([]string, len(list))
		apps := map[string]bool{}
		for i, s := range list {
			paths[i] = path.Clean(s.host)
			apps[s.app] = true
		}
		root := commonDir(paths)
		if d.opt.RootDir != nil {
			root = d.opt.RootDir(root)
		} else {
			root = existingDirRoot(root)
		}
		if seenRoot[root] {
			continue
		}
		seenRoot[root] = true
		if problem := plan.RootProblem(root); problem != "" {
			return nil, fmt.Errorf("data root: %s", problem)
		}
		if problem := homeguard.Problem(root); problem != "" {
			return nil, fmt.Errorf("data root: %s %s", root, problem)
		}
		roots = append(roots, root)
		name := deriveMountName(root, taken)
		taken[name] = true
		entries = append(entries, plan.Data{Root: root, Mount: name})
		d.note("%s is outside the swizzin user's home, served at /data/%s (%s stored paths there)", root, name, strings.Join(sortedKeysOf(apps), ", "))
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Root < entries[j].Root })
	_ = roots
	return entries, nil
}

// swizzinRules is the per-app path table for a swizzin source: the home moves,
// category folder renames inside media, and outside-home extra roots.
//
//nolint:gocognit // one pass over moves, media folder renames and extra roots.
func (d *discovery) swizzinRules(data []plan.Data) []plan.PathRule {
	primary := (*plan.Data)(nil)
	for i := range data {
		if data[i].Mount == "" {
			primary = &data[i]
			break
		}
	}
	var out []plan.PathRule
	if primary != nil && primary.Root != "" {
		root := path.Clean(primary.Root)
		mediaTarget := ""
		if primary.Media != "" {
			mediaTarget = path.Join(root, primary.Media)
		}
		for _, m := range d.homeMoves {
			if !strings.HasPrefix(m.To, root+"/") {
				continue
			}
			out = append(out, plan.PathRule{From: m.From, To: "/data" + strings.TrimPrefix(m.To, root)})
			if mediaTarget != "" && (m.To == mediaTarget || strings.HasPrefix(m.To, mediaTarget+"/")) {
				rest := strings.TrimPrefix(m.To, mediaTarget)
				rest = strings.TrimPrefix(rest, "/")
				for _, f := range primary.Folders {
					from := path.Join(m.From, f.From)
					if rest != "" {
						from = path.Join(m.From, rest, f.From)
					}
					toBase := path.Join("/data", plan.MediaDir)
					if rest != "" {
						toBase = path.Join(toBase, rest)
					}
					out = append(out, plan.PathRule{From: from, To: path.Join(toBase, f.To)})
				}
			}
		}
	}
	for _, dta := range data {
		if dta.Mount != "" {
			out = append(out, plan.PathRule{From: dta.Root, To: "/data/" + dta.Mount})
		}
	}
	return out
}
