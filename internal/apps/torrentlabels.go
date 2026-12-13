package apps

import (
	"path/filepath"
	"strings"
)

// underDirectory reports whether path is dir itself or something below it. Both are
// the paths a client reports, so it compares cleaned strings rather than the filesystem.
func underDirectory(dir, path string) bool {
	if dir == "" || path == "" {
		return false
	}
	dir = filepath.Clean(dir)
	path = filepath.Clean(path)
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}
