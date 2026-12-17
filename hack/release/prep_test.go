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
		{"go.mod changes it", "go.mod", func(s string) string { return s + "// changed\n" }, true},
		{"go.sum changes it", "go.sum", func(s string) string { return s + "\n" }, true},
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
