package discover

// config_tree.go is the one read-only view over a ConfigTree: every per-app
// config read in discovery, apply.Settle and the snapshot materialization resolves
// through it, so the three cannot disagree about where an app's files are. A
// source is never written; links that leave an entry are refused, not followed.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/swizzin/s5n/internal/linktree"
	"github.com/swizzin/s5n/internal/safefs"
)

// Validate checks a tree's entries are absolute host paths and relative config
// paths that do not overlap or escape the app's config root.
func (t ConfigTree) Validate() error {
	if len(t.Entries) == 0 {
		return errors.New("config tree has no entries")
	}
	for i, e := range t.Entries {
		if e.From == "" || !path.IsAbs(e.From) || path.Clean(e.From) != e.From {
			return fmt.Errorf("config entry %d: host path %q is not a clean absolute path", i, e.From)
		}
		to := e.To
		if to == "" || path.IsAbs(to) || strings.Contains(to, "\\") || path.Clean(to) != to {
			return fmt.Errorf("config entry %d: %q is not a clean relative path inside the app's config root", i, e.To)
		}
		for _, part := range strings.Split(to, "/") {
			if part == ".." {
				return fmt.Errorf("config entry %d: %q climbs out of the app's config root", i, e.To)
			}
		}
		if !e.Dir && to == "." {
			return fmt.Errorf("config entry %d: a file entry cannot map to the config root", i)
		}
		for j := 0; j < i; j++ {
			if tosOverlap(t.Entries[j].To, to) {
				return fmt.Errorf("config entries %d (%q) and %d (%q) overlap in the app's config root", j, t.Entries[j].To, i, to)
			}
		}
	}
	return nil
}

// tosOverlap reports whether two relative paths name the same place or one holds
// the other: two entries there would make a read ambiguous.
func tosOverlap(a, b string) bool {
	if a == b {
		return true
	}
	if a == "." || b == "." {
		return true
	}
	return strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// IdentityDir is the host directory when the tree is one directory mapped to the
// config root, which is what a Kubernetes mount is and needs no materialization.
func (t ConfigTree) IdentityDir() (string, bool) {
	if len(t.Entries) != 1 {
		return "", false
	}
	e := t.Entries[0]
	if !e.Dir || e.To != "." {
		return "", false
	}
	return e.From, true
}

// DisplayPath is the host path a refusal or report names for this tree.
func (t ConfigTree) DisplayPath() string {
	if dir, ok := t.IdentityDir(); ok {
		return dir
	}
	if len(t.Entries) > 0 {
		return t.Entries[0].From
	}
	return t.Visible
}

// resolve maps a normalized relative config path onto the entry that backs it and
// the path inside that entry.
func (t ConfigTree) resolve(rel string) (ConfigEntry, int, string, error) {
	rel = path.Clean(rel)
	if rel == "" {
		rel = "."
	}
	if path.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, "../") {
		return ConfigEntry{}, 0, "", fmt.Errorf("config path %q is not relative to the app's config root", rel)
	}
	type match struct {
		entry  ConfigEntry
		index  int
		inside string
	}
	var found []match
	for i, e := range t.Entries {
		if !e.Dir {
			if rel == e.To {
				found = append(found, match{e, i, "."})
			}
			continue
		}
		switch {
		case e.To == ".":
			found = append(found, match{e, i, rel})
		case rel == e.To:
			found = append(found, match{e, i, "."})
		case strings.HasPrefix(rel, e.To+"/"):
			found = append(found, match{e, i, strings.TrimPrefix(rel, e.To+"/")})
		}
	}
	if len(found) > 1 {
		return ConfigEntry{}, 0, "", fmt.Errorf("config path %q matches %d entries in the app's config tree", rel, len(found))
	}
	if len(found) == 0 {
		return ConfigEntry{}, 0, "", &fs.PathError{Op: "open", Path: rel, Err: fs.ErrNotExist}
	}
	return found[0].entry, found[0].index, found[0].inside, nil
}

// Open opens the tree's normalized config root for reading through host.
func (t ConfigTree) Open(host ConfigHost) (ConfigReader, error) {
	if host == nil {
		return nil, errors.New("no host config filesystem to open a config tree through")
	}
	if err := t.Validate(); err != nil {
		return nil, err
	}
	r := &configTreeReader{tree: t, host: host, dirs: map[int]ConfigReader{}}
	for i, e := range t.Entries {
		if !e.Dir {
			continue
		}
		rd, err := host.Open(e.From)
		if err != nil {
			r.Close()
			return nil, err
		}
		r.dirs[i] = rd
	}
	return r, nil
}

// HostPath maps a source host path onto the host filesystem through host. A
// HostConfig carries the --root seam; other ConfigHost implementations read the
// path as written.
func HostPath(host ConfigHost, p string) string {
	if p == "" {
		return ""
	}
	switch h := host.(type) {
	case HostConfig:
		root := h.Root
		if root == "" {
			root = "/"
		}
		return filepath.Join(root, p)
	case *HostConfig:
		root := h.Root
		if root == "" {
			root = "/"
		}
		return filepath.Join(root, p)
	}
	return p
}

// Present reports whether the tree's entries exist on the host.
func (t ConfigTree) Present(host ConfigHost) bool {
	if host == nil {
		return false
	}
	if err := t.Validate(); err != nil {
		return false
	}
	if dir, ok := t.IdentityDir(); ok {
		rd, err := host.Open(dir)
		if err != nil {
			return false
		}
		return rd.Close() == nil
	}
	for _, e := range t.Entries {
		if e.Dir {
			rd, err := host.Open(e.From)
			if err != nil {
				return false
			}
			rd.Close()
			continue
		}
		parent, base := path.Dir(e.From), path.Base(e.From)
		rd, err := host.Open(parent)
		if err != nil {
			return false
		}
		entries, err := rd.ReadDir(".")
		rd.Close()
		if err != nil {
			return false
		}
		found := false
		for _, ent := range entries {
			if ent.Name() == base && !ent.IsDir() {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// configTreeReader is one app's config through a ConfigTree: normalized names
// resolve to entries, and every entry's handle is opened through the host seam.
type configTreeReader struct {
	tree   ConfigTree
	host   ConfigHost
	dirs   map[int]ConfigReader
	closed bool
}

// resolve is resolve plus the tree validation invariant.
func (r *configTreeReader) resolve(rel string) (ConfigEntry, int, string, error) {
	return r.tree.resolve(rel)
}

// ReadFile reads one file of the normalized config tree.
func (r *configTreeReader) ReadFile(rel string) ([]byte, error) {
	if r.closed {
		return nil, fs.ErrClosed
	}
	e, idx, inside, err := r.resolve(rel)
	if err != nil {
		return nil, err
	}
	if e.Dir {
		data, err := r.dirs[idx].ReadFile(inside)
		if err != nil {
			return nil, wrapTreeLink(err, rel, e, inside)
		}
		return data, nil
	}
	parent, base := path.Dir(e.From), path.Base(e.From)
	rd, err := r.host.Open(parent)
	if err != nil {
		return nil, err
	}
	defer rd.Close()
	data, err := rd.ReadFile(base)
	if err != nil {
		return nil, wrapTreeLink(err, rel, e, ".")
	}
	return data, nil
}

// ReadTo copies one file of the normalized config tree.
func (r *configTreeReader) ReadTo(rel string, w io.Writer) error {
	if r.closed {
		return fs.ErrClosed
	}
	e, idx, inside, err := r.resolve(rel)
	if err != nil {
		return err
	}
	if e.Dir {
		if err := r.dirs[idx].ReadTo(inside, w); err != nil {
			return wrapTreeLink(err, rel, e, inside)
		}
		return nil
	}
	parent, base := path.Dir(e.From), path.Base(e.From)
	rd, err := r.host.Open(parent)
	if err != nil {
		return err
	}
	defer rd.Close()
	if err := rd.ReadTo(base, w); err != nil {
		return wrapTreeLink(err, rel, e, ".")
	}
	return nil
}

// ReadLink reads a link in the normalized config tree.
func (r *configTreeReader) ReadLink(rel string) (string, error) {
	if r.closed {
		return "", fs.ErrClosed
	}
	e, idx, inside, err := r.resolve(rel)
	if err != nil {
		return "", err
	}
	if e.Dir {
		target, err := r.dirs[idx].ReadLink(inside)
		if err != nil {
			return "", wrapTreeLink(err, rel, e, inside)
		}
		return target, nil
	}
	parent, base := path.Dir(e.From), path.Base(e.From)
	rd, err := r.host.Open(parent)
	if err != nil {
		return "", err
	}
	defer rd.Close()
	target, err := rd.ReadLink(base)
	if err != nil {
		return "", wrapTreeLink(err, rel, e, ".")
	}
	return target, nil
}

// ReadDir lists one directory of the normalized config tree: a real directory
// from a dir entry, or the union of the entries mapped directly below it.
func (r *configTreeReader) ReadDir(rel string) ([]fs.DirEntry, error) {
	if r.closed {
		return nil, fs.ErrClosed
	}
	rel = path.Clean(rel)
	if rel == "" {
		rel = "."
	}
	if path.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, "../") {
		return nil, fmt.Errorf("config path %q is not relative to the app's config root", rel)
	}
	if idx, inside, ok := r.underlyingDir(rel); ok {
		entries, err := r.dirs[idx].ReadDir(inside)
		if err != nil {
			return nil, wrapTreeLink(err, rel, r.tree.Entries[idx], inside)
		}
		return entries, nil
	}
	return r.syntheticDir(rel)
}

// wrapTreeLink turns an entry-relative linkOutside into the app's normalized
// name, while keeping the source host path for report rows.
func wrapTreeLink(err error, rel string, e ConfigEntry, inside string) error {
	var out *linkOutside
	if !errors.As(err, &out) {
		return err
	}
	root, source := path.Dir(e.From), e.From
	if e.Dir {
		root = e.From
		if inside != "" && inside != "." {
			source = path.Join(e.From, inside)
		}
	}
	return &linkOutside{file: path.Clean(rel), source: source, root: root}
}

// underlyingDir finds the dir entry that backs rel, if one does.
func (r *configTreeReader) underlyingDir(rel string) (int, string, bool) {
	for i, e := range r.tree.Entries {
		if !e.Dir {
			continue
		}
		switch {
		case e.To == ".":
			return i, rel, true
		case rel == e.To:
			return i, ".", true
		case strings.HasPrefix(rel, e.To+"/"):
			return i, strings.TrimPrefix(rel, e.To+"/"), true
		}
	}
	return 0, "", false
}

// syntheticDir lists the entries mapped directly below a directory no single dir
// entry backs.
func (r *configTreeReader) syntheticDir(rel string) ([]fs.DirEntry, error) {
	children := map[string]bool{}
	for _, e := range r.tree.Entries {
		var rest string
		switch {
		case rel == ".":
			rest = e.To
		case strings.HasPrefix(e.To, rel+"/"):
			rest = strings.TrimPrefix(e.To, rel+"/")
		default:
			continue
		}
		if rest == "" || rest == "." {
			continue
		}
		top, _, more := strings.Cut(rest, "/")
		isDir := more || e.Dir
		if seen, ok := children[top]; ok && seen != isDir {
			return nil, fmt.Errorf("config path %q is both a file and a directory in the app's config tree", path.Join(rel, top))
		}
		children[top] = isDir
	}
	if len(children) == 0 {
		return nil, &fs.PathError{Op: "open", Path: rel, Err: fs.ErrNotExist}
	}
	names := make([]string, 0, len(children))
	for name := range children {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]fs.DirEntry, 0, len(names))
	for _, name := range names {
		out = append(out, configDirEntry{name: name, dir: children[name]})
	}
	return out, nil
}

// Close releases every directory handle the view opened.
func (r *configTreeReader) Close() error {
	r.closed = true
	var first error
	for _, rd := range r.dirs {
		if err := rd.Close(); err != nil && first == nil {
			first = err
		}
	}
	r.dirs = map[int]ConfigReader{}
	return first
}

// configDirEntry is one synthetic child of a config tree directory.
type configDirEntry struct {
	name string
	dir  bool
}

func (e configDirEntry) Name() string { return e.name }
func (e configDirEntry) IsDir() bool  { return e.dir }
func (e configDirEntry) Type() fs.FileMode {
	if e.dir {
		return fs.ModeDir
	}
	return 0
}
func (e configDirEntry) Info() (fs.FileInfo, error) {
	mode := fs.FileMode(0o600)
	if e.dir {
		mode = fs.ModeDir | 0o755
	}
	return configFileInfo{name: e.name, mode: mode}, nil
}

type configFileInfo struct {
	name string
	mode fs.FileMode
}

func (i configFileInfo) Name() string       { return i.name }
func (i configFileInfo) Size() int64        { return 0 }
func (i configFileInfo) Mode() fs.FileMode  { return i.mode }
func (i configFileInfo) ModTime() time.Time { return time.Time{} }
func (i configFileInfo) IsDir() bool        { return i.mode.IsDir() }
func (i configFileInfo) Sys() any           { return nil }

// Materialize writes the normalized config tree into dst, a new directory inside
// at, without writing the source. It is what snapshot copying and apply's check
// copy use when a tree is more than one host directory mapped to ".".
func (t ConfigTree) Materialize(host ConfigHost, at *safefs.Anchor, dst string) error {
	if at == nil {
		return errors.New("materialize config tree: no anchor to write inside")
	}
	view, err := t.Open(host)
	if err != nil {
		return err
	}
	defer view.Close()
	root, err := safefs.Make(at, dst, 0o700)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Root().Chmod(".", 0o755); err != nil {
		return err
	}
	rd := root.Root()
	for _, e := range t.Entries {
		if err := materializeRootEntry(view, host, e, rd); err != nil {
			return err
		}
	}
	return nil
}

// materializeRootEntry writes one top-level entry of the tree: a directory entry
// becomes its mapped directory with its source mode, and a file entry is copied
// with its source mode.
func materializeRootEntry(view ConfigReader, host ConfigHost, e ConfigEntry, rd *os.Root) error {
	if e.Dir {
		if err := mkdirAllRoot(rd, e.To, 0o755); err != nil {
			return err
		}
		if err := materializeDir(view, e, ".", e.To, rd, e.To); err != nil {
			return err
		}
		if mode, ok := hostEntryMode(host, e.From); ok {
			return rd.Chmod(e.To, mode)
		}
		return nil
	}
	if err := mkdirAllRoot(rd, path.Dir(e.To), 0o755); err != nil {
		return err
	}
	mode := modeInTree(view, e.To)
	if m, ok := hostEntryMode(host, e.From); ok {
		mode = m
	}
	out, err := rd.OpenFile(e.To, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := view.ReadTo(e.To, out); err != nil {
		out.Close()
		return err
	}
	if err := out.Chmod(mode); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// materializeDir copies one directory entry's contents into the normalized tree.
func materializeDir(view ConfigReader, e ConfigEntry, srcRel, normRel string, rd *os.Root, dstRel string) error {
	entries, err := view.ReadDir(normRel)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if err := materializeEntry(view, e, ent, srcRel, normRel, rd, dstRel); err != nil {
			return err
		}
	}
	return nil
}

// materializeEntry copies one entry of a directory entry's tree.
func materializeEntry(view ConfigReader, e ConfigEntry, ent fs.DirEntry, srcRel, normRel string, rd *os.Root, dstRel string) error {
	name := ent.Name()
	srcChild := path.Join(srcRel, name)
	normChild := path.Join(normRel, name)
	dstChild := path.Join(dstRel, name)
	info, ierr := ent.Info()
	switch {
	case ent.IsDir():
		return materializeSubdir(view, e, srcChild, normChild, rd, dstChild, info, ierr)
	case ent.Type()&fs.ModeSymlink != 0:
		return materializeLink(view, e, srcChild, normChild, rd, dstChild)
	case ent.Type().IsRegular():
		return materializeFile(view, normChild, rd, dstChild, info, ierr)
	case ent.Type()&(fs.ModeSocket|fs.ModeNamedPipe) != 0:
		// A running app's socket or fifo is not config; the snapshot and
		// apply's copy both leave it out.
		return nil
	}
	return fmt.Errorf("%s is a special file: a config copy carries files, directories and links inside the tree", path.Join(e.From, filepath.FromSlash(srcChild)))
}

// materializeSubdir copies a directory of a dir entry and its contents.
func materializeSubdir(view ConfigReader, e ConfigEntry, srcChild, normChild string, rd *os.Root, dstChild string, info fs.FileInfo, ierr error) error {
	if err := rd.Mkdir(dstChild, 0o700); err != nil {
		return err
	}
	if err := materializeDir(view, e, srcChild, normChild, rd, dstChild); err != nil {
		return err
	}
	mode := fs.FileMode(0o755)
	if ierr == nil {
		mode = info.Mode().Perm()
	}
	return rd.Chmod(dstChild, mode)
}

// materializeLink carries an inside link and leaves a kernel link out.
func materializeLink(view ConfigReader, e ConfigEntry, srcChild, normChild string, rd *os.Root, dstChild string) error {
	target, err := view.ReadLink(normChild)
	if err != nil {
		return err
	}
	res, err := linktree.Resolve(e.From, filepath.FromSlash(srcChild), target)
	if err != nil {
		return err
	}
	if res.Skip {
		return nil
	}
	return rd.Symlink(res.Target, dstChild)
}

// materializeFile copies one regular file with its mode.
func materializeFile(view ConfigReader, normChild string, rd *os.Root, dstChild string, info fs.FileInfo, ierr error) error {
	out, err := rd.OpenFile(dstChild, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := view.ReadTo(normChild, out); err != nil {
		out.Close()
		return err
	}
	mode := fs.FileMode(0o600)
	if ierr == nil {
		mode = info.Mode().Perm()
	}
	if err := out.Chmod(mode); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// hostEntryMode reads one host entry's permission bits from its parent listing,
// which is where a ConfigTree entry's own mode lives.
func hostEntryMode(host ConfigHost, hostPath string) (fs.FileMode, bool) {
	parent, base := path.Dir(hostPath), path.Base(hostPath)
	rd, err := host.Open(parent)
	if err != nil {
		return 0, false
	}
	defer rd.Close()
	entries, err := rd.ReadDir(".")
	if err != nil {
		return 0, false
	}
	for _, ent := range entries {
		if ent.Name() != base {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			return 0, false
		}
		return info.Mode().Perm(), true
	}
	return 0, false
}

// modeInTree reads a normalized path's permission bits from its parent listing,
// falling back to 0600 for a synthetic entry.
func modeInTree(view ConfigReader, rel string) fs.FileMode {
	parent, base := path.Dir(rel), path.Base(rel)
	entries, err := view.ReadDir(parent)
	if err != nil {
		return 0o600
	}
	for _, ent := range entries {
		if ent.Name() != base {
			continue
		}
		if info, err := ent.Info(); err == nil {
			return info.Mode().Perm()
		}
	}
	return 0o600
}

// mkdirAllRoot creates rel and its parents inside root, accepting directories
// that already exist.
func mkdirAllRoot(root *os.Root, rel string, mode fs.FileMode) error {
	rel = path.Clean(rel)
	if rel == "." || rel == "" {
		return nil
	}
	cur := ""
	for _, part := range strings.Split(rel, "/") {
		if cur == "" {
			cur = part
		} else {
			cur += "/" + part
		}
		if err := root.Mkdir(cur, mode); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}
