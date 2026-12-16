// Package seed writes the config files an app reads before its first start, from an init
// container running as the app's user. Each app supplies only its format: the settings
// the chart decides, as one JSON object, and per file a function from the bytes on disk
// to the bytes it needs. Everything around the format is here, once: reading through the
// config root, refusing a link, sealing every file before writing any, writing only what
// changed, atomically, with the file's own mode kept, and one status line per file.
package seed

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/swizzin/s5n/internal/atomicfile"
)

// dirMode is the mode a directory the run creates gets: the app's user and its group.
const dirMode = 0o750

// File is one file an app reads at start.
type File struct {
	// Name is the file's slash path under the config directory.
	Name string
	// Mode is the mode a created file gets. A file that exists keeps its own, so a
	// person's chmod survives the next start.
	Mode fs.FileMode
	// Once leaves a file that exists and is not empty untouched: it was seeded once and
	// is the person's now (an rc file, a tuning preset).
	Once bool
	// Seal returns the bytes the file must hold given the bytes it holds (nil when it
	// does not exist) and whether they differ. Unchanged means out is existing.
	Seal func(existing []byte) (out []byte, changed bool, err error)
}

// App is one app's seeder: its name on the command line and how its settings become
// files.
type App struct {
	Name  string
	files func(settings []byte) ([]File, error)
}

// Define makes an App from the app's settings type S, decoded strictly from the chart's
// JSON (an unknown field is refused, so a chart and a binary that disagree stop here),
// and files, which validates S and names the files it writes.
func Define[S any](name string, files func(S) ([]File, error)) App {
	return App{Name: name, files: func(raw []byte) ([]File, error) {
		var s S
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&s); err != nil {
			return nil, fmt.Errorf("settings: %w", err)
		}
		if dec.More() {
			return nil, errors.New("settings: more than one JSON value")
		}
		return files(s)
	}}
}

// Files decodes settings and returns the files they make, without touching a disk.
func (a App) Files(settings []byte) ([]File, error) {
	return a.files(settings)
}

// Run seals app's files under dir from settings and writes those that changed, printing
// one line per file to w.
func (a App) Run(dir string, settings []byte, w io.Writer) error {
	files, err := a.Files(settings)
	if err != nil {
		return fmt.Errorf("%s: %w", a.Name, err)
	}
	return Run(a.Name, dir, files, w)
}

// staged is one file sealed in memory, waiting to be written.
type staged struct {
	name string
	data []byte
	mode fs.FileMode
}

// Run seals every file before writing any, so a file that cannot be read or sealed
// leaves the whole set as it was. Then it writes the changed ones in order. dir is the
// app's config mount and must exist; every path is resolved inside it, and a file that
// is a link is refused rather than followed or replaced.
func Run(app, dir string, files []File, w io.Writer) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("%s: %w", app, err)
	}
	defer root.Close()

	var writes []staged
	var unchanged []string
	for _, f := range files {
		s, changed, err := stage(root, f)
		if err != nil {
			return fmt.Errorf("%s: %s: %w; nothing written", app, f.Name, err)
		}
		if changed {
			writes = append(writes, s)
		} else {
			unchanged = append(unchanged, f.Name)
		}
	}

	var written []string
	for _, s := range writes {
		if err := write(root, s); err != nil {
			return fmt.Errorf("%s: %w; %s", app, err, wroteSoFar(written))
		}
		written = append(written, s.name)
	}
	for _, name := range written {
		fmt.Fprintf(w, "%s: wrote %s\n", app, name)
	}
	for _, name := range unchanged {
		fmt.Fprintf(w, "%s: %s unchanged\n", app, name)
	}
	return nil
}

func stage(root *os.Root, f File) (staged, bool, error) {
	if !fs.ValidPath(f.Name) || f.Name == "." {
		return staged{}, false, errors.New("not a path under the config directory")
	}
	if f.Seal == nil {
		return staged{}, false, errors.New("no seal function")
	}
	s := staged{name: f.Name, mode: f.Mode.Perm()}
	info, err := root.Lstat(f.Name)
	var existing []byte
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return s, false, err
	case info.Mode()&fs.ModeSymlink != 0:
		return s, false, errors.New("is a link; refusing to follow or replace it")
	case !info.Mode().IsRegular():
		return s, false, fmt.Errorf("is not a regular file (%s)", info.Mode().Type())
	default:
		s.mode = info.Mode().Perm()
		if existing, err = root.ReadFile(f.Name); err != nil {
			return s, false, err
		}
		if f.Once && len(existing) > 0 {
			return s, false, nil
		}
	}
	out, changed, err := f.Seal(existing)
	if err != nil {
		return s, false, err
	}
	s.data = out
	return s, changed, nil
}

func write(root *os.Root, s staged) error {
	if dir := path.Dir(s.name); dir != "." {
		if err := root.MkdirAll(dir, dirMode); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
	}
	return atomicfile.WriteIn(root, s.name, s.data, s.mode)
}

func wroteSoFar(written []string) string {
	if len(written) == 0 {
		return "nothing written"
	}
	return "already wrote " + strings.Join(written, ", ")
}

// Secret is a settings field naming a mounted file whose content is the value: the
// chart's JSON carries paths only, and the value is read here, once, for every app. It
// prints as a placeholder, so a value cannot reach a log through a format verb.
type Secret struct {
	path  string
	value string
}

// SecretValue is a Secret holding value directly, for a caller that has it in hand.
func SecretValue(value string) Secret { return Secret{value: value} }

// UnmarshalJSON reads the file the JSON string names. An empty string is no secret.
func (s *Secret) UnmarshalJSON(b []byte) error {
	var p string
	if err := json.Unmarshal(b, &p); err != nil {
		return fmt.Errorf("a secret is the path of a file: %w", err)
	}
	if p == "" {
		*s = Secret{}
		return nil
	}
	v, err := ReadSecret(p)
	if err != nil {
		return err
	}
	*s = Secret{path: p, value: v}
	return nil
}

// Value is the secret itself.
func (s Secret) Value() string { return s.value }

// Set reports whether the settings named a secret.
func (s Secret) Set() bool { return s.value != "" }

// String hides the value.
func (s Secret) String() string { return "<secret>" }

// GoString hides the value from %#v.
func (s Secret) GoString() string { return "seed.Secret{<secret>}" }

// ReadSecret reads a secret file, tolerating one trailing newline. An empty one is an
// error: a credential nobody wrote is not a credential.
func ReadSecret(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read secret %s: %w", path, err)
	}
	s := strings.TrimRight(string(b), "\r\n")
	if s == "" {
		return "", fmt.Errorf("secret %s is empty", path)
	}
	return s, nil
}
