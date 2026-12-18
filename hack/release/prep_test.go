package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func writePrepFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":          "module github.com/swizzin/s5n\n\ngo 1.27.0\n",
		"go.sum":          "",
		"Dockerfile.prep": "FROM golang:1.27-alpine AS build\nWORKDIR /src\nRUN true\nFROM gcr.io/distroless/static:nonroot\n",
		"cmd/s5n-prep/main.go": `package main

import (
	"fmt"

	"github.com/swizzin/s5n/internal/foo"
)

func main() { fmt.Println(foo.X) }
`,
		"internal/foo/foo.go": `package foo

import _ "embed"

//go:embed data.txt
var Data string

const X = "x"
`,
		"internal/foo/data.txt":     "data\n",
		"internal/foo/foo_test.go":  "package foo\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n",
		"internal/unused/unused.go": "package unused\n\nconst X = 1\n",
		"internal/foo/unlisted.txt": "not embedded\n",
	}
	for path, data := range files {
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func writePrepModuleFixture(t *testing.T) string {
	t.Helper()
	dir := writePrepFixture(t)
	files := map[string]string{
		"go.mod": "module github.com/swizzin/s5n\n\ngo 1.27.0\n\nrequire example.com/dep v1.0.0\n\nreplace example.com/dep => ./dep\n",
		"go.sum": "example.com/dep v1.0.0 h1:usedhash\n" +
			"example.com/dep v1.0.0/go.mod h1:usedmodhash\n",
		"dep/go.mod": "module example.com/dep\n\ngo 1.27.0\n",
		"dep/dep.go": "package dep\n\nconst V = 1\n",
		"internal/foo/version.go": `package foo

import "example.com/dep"

var Version = dep.V
`,
	}
	for path, data := range files {
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPrepTagIsAStableContentHash(t *testing.T) {
	dir := writePrepFixture(t)
	tag, err := prepTag(dir)
	if err != nil {
		t.Fatalf("prepTag: %v", err)
	}
	if !regexp.MustCompile(`^c-[0-9a-f]{16}$`).MatchString(tag) {
		t.Fatalf("prep tag = %q, want c- followed by 16 hex digits", tag)
	}
	again, err := prepTag(dir)
	if err != nil || again != tag {
		t.Fatalf("prepTag is not stable: %q then %q (%v)", tag, again, err)
	}
	// The same tree at another path hashes the same: no absolute path is in the hash.
	other := writePrepFixture(t)
	moved, err := prepTag(other)
	if err != nil || moved != tag {
		t.Fatalf("prep tag at another path = %q, want %q (%v)", moved, tag, err)
	}
}

func TestPrepTagCoversExactlyTheImageInputs(t *testing.T) {
	dir := writePrepFixture(t)
	base, err := prepTag(dir)
	if err != nil {
		t.Fatalf("prepTag: %v", err)
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(path)), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name    string
		path    string
		change  func(string) string
		changes bool
	}{
		{"the command's source changes it", "cmd/s5n-prep/main.go", func(s string) string { return s + "\n// changed\n" }, true},
		{"a dependency's source changes it", "internal/foo/foo.go", func(s string) string { return s + "\n// changed\n" }, true},
		{"an embedded file changes it", "internal/foo/data.txt", func(s string) string { return s + "more\n" }, true},
		{"a test file does not change it", "internal/foo/foo_test.go", func(s string) string { return s + "\n// changed\n" }, false},
		{"a file the package does not embed does not change it", "internal/foo/unlisted.txt", func(s string) string { return s + "more\n" }, false},
		{"an unrelated package does not change it", "internal/unused/unused.go", func(s string) string { return s + "\n// changed\n" }, false},
		{"a go.mod require for a module prep does not use does not change it", "go.mod", func(s string) string {
			return s + "\nrequire golang.org/x/text v0.45.0\n"
		}, false},
		{"the go directive changes it", "go.mod", func(s string) string {
			return strings.Replace(s, "go 1.27.0", "go 1.26.0", 1)
		}, true},
		{"a go.sum line for a module prep does not use does not change it", "go.sum", func(s string) string {
			return s + "golang.org/x/text v0.45.0 h1:notused\n"
		}, false},
		{"Dockerfile.prep changes it", "Dockerfile.prep", func(s string) string { return strings.Replace(s, "golang:1.27-alpine", "golang:1.28-alpine", 1) }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			original := read(tc.path)
			write(tc.path, tc.change(original))
			defer write(tc.path, original)
			got, err := prepTag(dir)
			if err != nil {
				t.Fatalf("prepTag: %v", err)
			}
			if changed := got != base; changed != tc.changes {
				t.Fatalf("prep tag = %q from base %q: changed = %v, want %v", got, base, changed, tc.changes)
			}
		})
	}
}

func TestPrepTagCoversAnExternalModule(t *testing.T) {
	dir := writePrepModuleFixture(t)
	base, err := prepTag(dir)
	if err != nil {
		t.Fatalf("prepTag: %v", err)
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(path)), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name    string
		path    string
		change  func(string) string
		changes bool
	}{
		{"a used module's required version changes it", "go.mod", func(s string) string {
			return strings.Replace(s, "example.com/dep v1.0.0", "example.com/dep v1.1.0", 1)
		}, true},
		{"a used module's go.sum h1 line changes it", "go.sum", func(s string) string {
			return strings.Replace(s, "h1:usedhash", "h1:otherhash", 1)
		}, true},
		{"a go.sum h1 line for another version does not change it", "go.sum", func(s string) string {
			return s + "example.com/dep v1.1.0 h1:newer\n"
		}, false},
		{"a go.sum h1 line for another module does not change it", "go.sum", func(s string) string {
			return s + "example.com/other v1.0.0 h1:other\n"
		}, false},
		{"the external module's own source does not change it", "dep/dep.go", func(s string) string {
			return s + "\n// changed\n"
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			original := read(tc.path)
			write(tc.path, tc.change(original))
			defer write(tc.path, original)
			got, err := prepTag(dir)
			if err != nil {
				t.Fatalf("prepTag: %v", err)
			}
			if changed := got != base; changed != tc.changes {
				t.Fatalf("prep tag = %q from base %q: changed = %v, want %v", got, base, changed, tc.changes)
			}
		})
	}
}

func TestPrepGoModReadsOnlyItsThreeDirectives(t *testing.T) {
	base := `module github.com/swizzin/s5n

go 1.27.0
toolchain go1.27.4

require (
	example.com/a v1.0.0
	example.com/b v2.0.0 // indirect
)
`
	module, goLine, toolchain, err := prepGoMod([]byte(base))
	if err != nil {
		t.Fatal(err)
	}
	if module != "github.com/swizzin/s5n" || goLine != "1.27.0" || toolchain != "go1.27.4" {
		t.Fatalf("prepGoMod = %q, %q, %q", module, goLine, toolchain)
	}
	for name, edit := range map[string]string{
		"require ":  base + "require example.com/c v3.0.0\n",
		"go":        strings.Replace(base, "go 1.27.0", "go 1.26.0", 1),
		"toolchain": strings.Replace(base, "toolchain go1.27.4", "toolchain go1.27.3", 1),
	} {
		gotModule, gotGo, gotToolchain, err := prepGoMod([]byte(edit))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if name == "require " && (gotModule != module || gotGo != goLine || gotToolchain != toolchain) {
			t.Fatalf("a require line changed the directives: %q, %q, %q", gotModule, gotGo, gotToolchain)
		}
		if name == "go" && gotGo == goLine {
			t.Fatal("a go directive change was not read")
		}
		if name == "toolchain" && gotToolchain == toolchain {
			t.Fatal("a toolchain directive change was not read")
		}
	}
}

func TestShippedPrepTagIsCurrent(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, variantsFile))
	if err != nil {
		t.Fatal(err)
	}
	apps, err := parseVariants(raw)
	if err != nil {
		t.Fatal(err)
	}
	got, err := prepTag(root)
	if err != nil {
		t.Fatal(err)
	}
	want := apps["s5n-prep"]["default"].Tag
	if want != got {
		t.Fatalf("%s: s5n-prep.default.tag is %q; the tree's prep image is %q: run `go run ./hack/release prep-tag` and update %s", variantsFile, want, got, variantsFile)
	}
}
