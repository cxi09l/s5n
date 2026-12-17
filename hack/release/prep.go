package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// prepTagPrefix names a tag computed over the s5n-prep image's inputs, not a release.
const prepTagPrefix = "c-"

// prepDockerfile is the build whose inputs the tag covers.
const prepDockerfile = "Dockerfile.prep"

// prepListFormat prints each module package's directory and embedded files from one go list.
const prepListFormat = `{{with .Module}}{{if eq .Path "github.com/swizzin/s5n"}}dir {{$.Dir}}{{"\n"}}{{range $.EmbedFiles}}file {{$.Dir}}/{{.}}{{"\n"}}{{end}}{{end}}{{end}}`

// prepFrom matches the Go builder stage's FROM line, whose image names the toolchain.
var prepFrom = regexp.MustCompile(`(?mi)^FROM[ \t]+(golang:[^\s]+)(?:[ \t]+AS[ \t]+\w+)?[ \t]*$`)

// prepTagCmd prints the content tag for the s5n-prep image: c- and the first 16 hex digits
// of the SHA-256 over a sorted manifest of its input files (module sources of cmd/s5n-prep's
// dependencies, go.mod, go.sum, Dockerfile.prep) and Dockerfile.prep's golang builder image.
func prepTagCmd() error {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: release prep-tag")
		return fmt.Errorf("prep-tag takes no arguments")
	}
	tag, err := prepTag(".")
	if err != nil {
		return err
	}
	fmt.Println(tag)
	return nil
}

func prepTag(root string) (string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	files, err := prepInputFiles(abs)
	if err != nil {
		return "", err
	}
	dockerfile, err := os.ReadFile(filepath.Join(abs, prepDockerfile))
	if err != nil {
		return "", err
	}
	toolchain, err := prepToolchain(dockerfile)
	if err != nil {
		return "", err
	}
	var manifest bytes.Buffer
	for _, rel := range files {
		data, err := os.ReadFile(filepath.Join(abs, filepath.FromSlash(rel)))
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256(data)
		fmt.Fprintf(&manifest, "%x  %s\n", sum, rel)
	}
	fmt.Fprintf(&manifest, "toolchain  %s\n", toolchain)
	total := sha256.Sum256(manifest.Bytes())
	return prepTagPrefix + hex.EncodeToString(total[:])[:16], nil
}

// prepInputFiles lists the input files relative to root, sorted and deduplicated.
func prepInputFiles(root string) ([]string, error) {
	lines, err := prepListLines(root)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, line := range lines {
		if err := prepCollectLine(root, line, seen); err != nil {
			return nil, err
		}
	}
	for _, name := range []string{"go.mod", "go.sum", prepDockerfile} {
		if err := prepAdd(root, seen, filepath.Join(root, name)); err != nil {
			return nil, err
		}
	}
	out := make([]string, 0, len(seen))
	for rel := range seen {
		out = append(out, rel)
	}
	sort.Strings(out)
	return out, nil
}

func prepListLines(root string) ([]string, error) {
	cmd := exec.Command("go", "list", "-deps", "-f", prepListFormat, "./cmd/s5n-prep")
	cmd.Dir = root
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go list ./cmd/s5n-prep: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	var lines []string
	scanner := bufio.NewScanner(&stdout)
	for scanner.Scan() {
		if line := scanner.Text(); line != "" {
			lines = append(lines, line)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return lines, nil
}

func prepCollectLine(root, line string, seen map[string]bool) error {
	kind, path, ok := strings.Cut(line, " ")
	if !ok {
		return fmt.Errorf("go list printed %q, want '<kind> <path>'", line)
	}
	switch kind {
	case "dir":
		return prepAddDir(root, path, seen)
	case "file":
		return prepAdd(root, seen, path)
	}
	return fmt.Errorf("go list printed %q, want 'dir' or 'file'", kind)
}

func prepAddDir(root, dir string, seen map[string]bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if err := prepAdd(root, seen, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func prepAdd(root string, seen map[string]bool, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s is outside %s", path, root)
	}
	seen[filepath.ToSlash(rel)] = true
	return nil
}

func prepToolchain(dockerfile []byte) (string, error) {
	m := prepFrom.FindSubmatch(dockerfile)
	if m == nil {
		return "", fmt.Errorf("%s: no FROM golang:<version> build stage", prepDockerfile)
	}
	return string(m[1]), nil
}
