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

// Config is the root every app has: its config mount, /config in the pod.
const Config = "config"

// Roots names the mounts an app's files live under: Config, and any other a file names.
type Roots map[string]string

// File is one file, or one directory, an app reads at start.
type File struct {
	// Root is the mount the file lives under; empty is Config.
	Root string
	// Name is the file's slash path under its root.
	Name string
	// Mode is the mode a created file or directory gets. One that exists keeps its own,
	// so a person's chmod survives the next start.
	Mode fs.FileMode
	// Dir makes Name a directory the app needs and does not create itself; Seal is unset.
	Dir bool
	// Once leaves a file that exists and is not empty untouched: it was seeded once and
	// is the person's now (an rc file, a tuning preset).
	Once bool
	// Seal returns the bytes the file must hold given the bytes it holds (nil when it
	// does not exist) and whether they differ. Unchanged means out is existing.
	Seal func(existing []byte) (out []byte, changed bool, err error)
	// Existing marks a file the app's image writes before this runs (from its own
	// defaults, in an init container of its own): one that is absent is refused, never
	// created from nothing. It needs no Mode.
	Existing bool
	// CopyFrom seeds the file, once, with another file's bytes (an image's default),
	// read through its root as carefully as any other: set it with Once and no Seal.
	CopyFrom *Source
}

// Source is a file under a root that another file is seeded from.
type Source struct {
	Root string
	Name string
}

func (f File) root() string {
	if f.Root == "" {
		return Config
	}
	return f.Root
}

// label is how a status line and an error name the file.
func (f File) label() string {
	if f.root() == Config {
		return f.Name
	}
	return f.root() + ":" + f.Name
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

// Run seals app's files under roots from settings and writes those that changed,
// printing one line per file to w.
func (a App) Run(roots Roots, settings []byte, w io.Writer) error {
	files, err := a.Files(settings)
	if err != nil {
		return fmt.Errorf("%s: %w", a.Name, err)
	}
	return Run(a.Name, roots, files, w)
}

// staged is one file sealed in memory, waiting to be written.
type staged struct {
	file File
	root *os.Root
	data []byte
	mode fs.FileMode
}

// Run seals every file before writing any, so a file that cannot be read or sealed
// leaves the whole set as it was. Then it writes the changed ones in order. Each root
// must exist; every path is resolved inside its root, and a file that is a link is
// refused rather than followed or replaced.
func Run(app string, roots Roots, files []File, w io.Writer) error {
	open := map[string]*os.Root{}
	defer func() {
		for _, r := range open {
			r.Close()
		}
	}()
	rootOf := func(name string) (*os.Root, error) {
		if name == "" {
			name = Config
		}
		if r, ok := open[name]; ok {
			return r, nil
		}
		dir, given := roots[name]
		if !given {
			return nil, fmt.Errorf("no %s root given", name)
		}
		r, err := os.OpenRoot(dir)
		if err != nil {
			return nil, err
		}
		open[name] = r
		return r, nil
	}

	var writes []staged
	var unchanged []string
	for _, f := range files {
		root, err := rootOf(f.Root)
		if err == nil && f.CopyFrom != nil {
			err = copyFrom(&f, rootOf)
		}
		if err != nil {
			return fmt.Errorf("%s: %s: %w; nothing written", app, f.label(), err)
		}
		s, changed, err := stage(root, f)
		if err != nil {
			return fmt.Errorf("%s: %s: %w; nothing written", app, f.label(), err)
		}
		if changed {
			writes = append(writes, s)
		} else {
			unchanged = append(unchanged, f.label())
		}
	}

	var written []string
	for _, s := range writes {
		if err := write(s); err != nil {
			return fmt.Errorf("%s: %s: %w; %s", app, s.file.label(), err, wroteSoFar(written))
		}
		written = append(written, s.file.label())
	}
	for _, name := range written {
		fmt.Fprintf(w, "%s: wrote %s\n", app, name)
	}
	for _, name := range unchanged {
		fmt.Fprintf(w, "%s: %s unchanged\n", app, name)
	}
	return nil
}

// copyFrom gives f the seal that copies its source. The source is read only when f is
// seeded, so an image without the default fails only a run that needs it.
func copyFrom(f *File, rootOf func(string) (*os.Root, error)) error {
	if f.Seal != nil || !f.Once || f.Dir {
		return errors.New("a copied file is seeded once and has no seal of its own")
	}
	src, err := rootOf(f.CopyFrom.Root)
	if err != nil {
		return err
	}
	name := f.CopyFrom.Name
	f.Seal = func([]byte) ([]byte, bool, error) {
		if !fs.ValidPath(name) {
			return nil, false, fmt.Errorf("source %s is not a path under its root", name)
		}
		info, err := src.Lstat(name)
		if err != nil {
			return nil, false, fmt.Errorf("source: %w", err)
		}
		if !info.Mode().IsRegular() {
			return nil, false, fmt.Errorf("source %s is not a regular file", name)
		}
		b, err := src.ReadFile(name)
		if err != nil {
			return nil, false, fmt.Errorf("source: %w", err)
		}
		return b, true, nil
	}
	return nil
}

func stage(root *os.Root, f File) (staged, bool, error) {
	s := staged{file: f, root: root, mode: f.Mode.Perm()}
	switch {
	case !fs.ValidPath(f.Name) || f.Name == ".":
		return s, false, errors.New("not a path under its root")
	case f.Dir && (f.Seal != nil || f.Once):
		return s, false, errors.New("a directory has no seal")
	case !f.Dir && f.Seal == nil:
		return s, false, errors.New("no seal function")
	case f.Mode.Perm() == 0 && !f.Existing:
		return s, false, errors.New("no mode for a created file")
	}
	info, err := root.Lstat(f.Name)
	var existing []byte
	switch {
	case errors.Is(err, fs.ErrNotExist) && f.Existing:
		return s, false, errors.New("is absent: the app's image writes it first, and nothing here creates it")
	case errors.Is(err, fs.ErrNotExist):
		if f.Dir {
			return s, true, nil
		}
		out, changed, err := f.Seal(nil)
		s.data = out
		return s, changed, err
	case err != nil:
		return s, false, err
	case info.Mode()&fs.ModeSymlink != 0:
		return s, false, errors.New("is a link; refusing to follow or replace it")
	case f.Dir && info.IsDir():
		return s, false, nil
	case f.Dir:
		return s, false, fmt.Errorf("is not a directory (%s)", info.Mode().Type())
	case !info.Mode().IsRegular():
		return s, false, fmt.Errorf("is not a regular file (%s)", info.Mode().Type())
	}
	s.mode = info.Mode().Perm()
	if existing, err = root.ReadFile(f.Name); err != nil {
		return s, false, err
	}
	if f.Once && len(existing) > 0 {
		return s, false, nil
	}
	out, changed, err := f.Seal(existing)
	if err != nil {
		return s, false, err
	}
	s.data = out
	return s, changed, nil
}

func write(s staged) error {
	if s.file.Dir {
		return s.root.MkdirAll(s.file.Name, s.mode)
	}
	if dir := path.Dir(s.file.Name); dir != "." {
		if err := s.root.MkdirAll(dir, dirMode); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
	}
	return atomicfile.WriteIn(s.root, s.file.Name, s.data, s.mode)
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
