package archive

// dir.go packs an unpacked snapshot directory back into the archive file, so
// verifying and extracting it is the one existing file path. The manifest is the
// directory's own, written with the archive by Open or unpacked with tar.

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/swizzin/s5n/internal/atomicfile"
	"github.com/swizzin/s5n/internal/linktree"
	"github.com/swizzin/s5n/internal/safefs"
)

// Pack writes an unpacked snapshot directory back into a gzip tar at out, which
// must not exist: one header per manifest entry, in manifest order, taking type,
// mode, size, mtime and link target from the directory, then the manifest last.
// Hashes are not checked here; Verify on the file is the one verifier. An entry
// edited accepts (plan.yaml) has its size and sha256 recomputed, keeping the
// manifest's mode.
func Pack(dir, out string, edited func(name string) bool) error {
	tree, err := safefs.OpenAt(dir)
	if err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	defer tree.Close()
	m, err := readDirManifest(tree)
	if err != nil {
		return err
	}
	if err := fs.WalkDir(tree.Root().FS(), ".", func(name string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return fmt.Errorf("read %s: %w", dir, werr)
		}
		if name == "." || name == ManifestName {
			return nil
		}
		if !safeName(name) {
			return fmt.Errorf("%s holds %q, which is not a path inside an archive", dir, name)
		}
		if m.lookup(name) == nil {
			if d.IsDir() && manifestUnder(m, name) {
				return nil
			}
			return fmt.Errorf("%s: %s is not in the snapshot. Remove it", dir, name)
		}
		return nil
	}); err != nil {
		return err
	}
	f, err := atomicfile.Create(out, 0o600)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	done := false
	defer func() {
		if !done {
			_ = tw.Close()
			_ = gz.Close()
			f.Discard()
		}
	}()
	for _, name := range m.names() {
		if err := packEntry(tw, tree, dir, name, m, name == PlanName && edited != nil && edited(name)); err != nil {
			return err
		}
	}
	raw, err := encodeManifest(m)
	if err != nil {
		return fmt.Errorf("write %s: %w", ManifestName, err)
	}
	if int64(len(raw)) > maxManifest {
		return fmt.Errorf("%s would be %d bytes, past the %d a box reads", ManifestName, len(raw), maxManifest)
	}
	hdr := &tar.Header{Name: ManifestName, Mode: 0o600, Size: int64(len(raw)), Typeflag: tar.TypeReg, ModTime: time.Now().UTC(), Format: tar.FormatPAX}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("write %s: %w", ManifestName, err)
	}
	if _, err := tw.Write(raw); err != nil {
		return fmt.Errorf("write %s: %w", ManifestName, err)
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("write %s: %w", out, err)
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("write %s: %w", out, err)
	}
	if err := f.Commit(); err != nil {
		return err
	}
	done = true
	return nil
}

// packEntry writes one manifest entry with its header from the directory's Lstat
// and never follows a link.
func packEntry(tw *tar.Writer, tree *safefs.Tree, dir, name string, m *Manifest, isEdited bool) error {
	info, err := tree.Root().Lstat(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s: %s is missing. Unpack the whole snapshot again", dir, name)
		}
		return fmt.Errorf("%s: %s: %w", dir, name, tree.Err(name, err))
	}
	if name == PlanName && !info.Mode().IsRegular() {
		return fmt.Errorf("%s: %s is not a regular file: the plan is the file apply reads", dir, name)
	}
	switch {
	case info.IsDir():
		hdr := &tar.Header{Name: name + "/", Mode: int64(info.Mode().Perm()), Typeflag: tar.TypeDir, ModTime: info.ModTime(), Format: tar.FormatPAX}
		if err := tw.WriteHeader(hdr); err != nil {
			return fmt.Errorf("pack %s: %w", tree.Path(name), err)
		}
		return nil
	case info.Mode().IsRegular():
		return packFile(tw, tree, dir, name, info, m, isEdited)
	case info.Mode()&fs.ModeSymlink != 0:
		return packLink(tw, tree, dir, name, info)
	}
	return fmt.Errorf("%s: %s is a %s. A snapshot holds only files, directories and links", dir, name, modeName(info.Mode()))
}

func packFile(tw *tar.Writer, tree *safefs.Tree, dir, name string, info fs.FileInfo, m *Manifest, isEdited bool) error {
	mode, e := info.Mode().Perm(), m.lookup(name)
	if isEdited {
		want, err := strconv.ParseUint(e.Mode, 8, 32)
		if err != nil {
			return fmt.Errorf("%s: %s: mode %q is not octal", dir, name, e.Mode)
		}
		mode = fs.FileMode(want)
	}
	f, err := openSource(tree, name, info)
	if err != nil {
		return fmt.Errorf("%s: %s: %w", dir, name, err)
	}
	defer f.Close()
	hdr := &tar.Header{Name: name, Mode: int64(mode), Size: info.Size(), Typeflag: tar.TypeReg, ModTime: info.ModTime(), Format: tar.FormatPAX}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("pack %s: %w", tree.Path(name), err)
	}
	var dst io.Writer = tw
	var h = sha256.New()
	if isEdited {
		dst = io.MultiWriter(tw, h)
	}
	n, err := io.Copy(dst, f)
	if err != nil {
		return fmt.Errorf("pack %s: %w", tree.Path(name), err)
	}
	if n != info.Size() {
		return fmt.Errorf("%s changed while it was packed: it was %d bytes and is now %d", tree.Path(name), info.Size(), n)
	}
	if isEdited {
		m.Entries[name] = Entry{Size: n, SHA256: hex.EncodeToString(h.Sum(nil)), Mode: e.Mode}
	}
	return nil
}

func packLink(tw *tar.Writer, tree *safefs.Tree, dir, name string, info fs.FileInfo) error {
	target, err := tree.Root().Readlink(name)
	if err != nil {
		return fmt.Errorf("%s: %s: %w", dir, name, tree.Err(name, err))
	}
	root, rel := linkLocation(dir, name)
	res, err := linktree.Resolve(root, rel, target)
	if err != nil {
		return fmt.Errorf("%s: %s: %w", dir, name, err)
	}
	if res.Skip {
		return fmt.Errorf("%s: %s is a link to %s, which names the kernel's own filesystems: box leaves such a link out, so this is not a snapshot box wrote", dir, name, target)
	}
	hdr := &tar.Header{Name: name, Linkname: filepath.ToSlash(res.Target), Mode: int64(info.Mode().Perm()), Typeflag: tar.TypeSymlink, ModTime: info.ModTime(), Format: tar.FormatPAX}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("pack %s: %w", tree.Path(name), err)
	}
	return nil
}

// linkLocation is the tree a link at name inside an unpacked snapshot belongs to:
// a config link is owned by its instance's config directory.
func linkLocation(dir, name string) (root, rel string) {
	rest, ok := strings.CutPrefix(name, ConfigPrefix+"/")
	if ok {
		instance, inner, found := strings.Cut(rest, "/")
		if found && instance != "" {
			return filepath.Join(dir, ConfigPrefix, instance), filepath.FromSlash(inner)
		}
	}
	return dir, filepath.FromSlash(name)
}

// manifestUnder reports whether the manifest names anything inside one
// directory the extraction creates as an implicit parent.
func manifestUnder(m *Manifest, name string) bool {
	prefix := name + "/"
	for key := range m.Entries {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}
