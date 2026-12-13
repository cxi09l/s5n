package wiring

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// DirResult is one directory the data contract needs, with the receipt line it
// is reported under and whether this run had to make it.
type DirResult struct {
	Name    string // data/dirs/<tree>/<category>
	Path    string
	Created bool
}

// EnsureDataDirs creates every instance's download and library directory, before any
// application is asked anything.
//
// The order is the contract: Sonarr and Radarr refuse a root folder whose directory
// does not exist, so an empty data path needs /data/media/<category> first and
// nothing else makes it. Both trees are provisioned together under the one /data
// mount, which is what keeps an import a hardlink.
//
// It is idempotent: an existing directory is reported, never rewritten or re-owned.
// A path that is a file, or cannot be created, stops the run; the directories made
// before it stay, because the next run is the same idempotent call.
func EnsureDataDirs(instances []Instance) ([]DirResult, error) {
	var out []DirResult
	seen := map[string]bool{}
	for _, inst := range instances {
		// The library's category and the download category, which a migrated box
		// keeps from its source.
		for _, d := range []struct{ tree, name, path string }{
			{"downloads", downloadCategory(inst), inst.SavePath},
			{"media", inst.Category, inst.RootFolder},
		} {
			if seen[d.path] {
				continue
			}
			seen[d.path] = true
			res, err := ensureDir(DirResult{Name: "data/dirs/" + d.tree + "/" + d.name, Path: d.path})
			if err != nil {
				return out, err
			}
			out = append(out, res)
		}
	}
	return out, nil
}

// EnsureDownloadCategoryDir creates one category directory under a downloads root:
// Prowlarr's own category has no Arr instance to bring it into being, so the Job makes
// it beside theirs, as the same user.
func EnsureDownloadCategoryDir(root, category string) (DirResult, error) {
	return ensureDir(DirResult{
		Name: "data/dirs/downloads/" + category,
		Path: filepath.Join(root, category),
	})
}

// ensureDir creates one directory of the data contract, or reports it already there.
func ensureDir(res DirResult) (DirResult, error) {
	info, err := os.Stat(res.Path)
	switch {
	case err == nil && !info.IsDir():
		return res, fmt.Errorf("create %s: it exists and is not a directory", res.Path)
	case err == nil:
		return res, nil
	case !errors.Is(err, fs.ErrNotExist):
		return res, fmt.Errorf("stat %s: %w", res.Path, err)
	}
	if err := os.MkdirAll(res.Path, 0o775); err != nil { //nolint:forbidigo // the wiring Job runs in the pod as puid: /data is that user's own tree
		return res, fmt.Errorf("create %s: %w", res.Path, err)
	}
	res.Created = true
	return res, nil
}
