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
	"strconv"
	"strings"
)

// prepTagPrefix names a tag computed over the s5n-prep image's inputs, not a release.
const prepTagPrefix = "c-"

// prepDockerfile is the build whose inputs the tag covers.
const prepDockerfile = "Dockerfile.prep"

// prepListFormat prints each module package's directory and embedded files from one go list.
const prepListFormat = `{{with .Module}}{{if eq .Path "github.com/swizzin/s5n"}}dir {{$.Dir}}{{"\n"}}{{range $.EmbedFiles}}file {{$.Dir}}/{{.}}{{"\n"}}{{end}}{{end}}{{end}}`

// prepModulesFormat prints every module package's path and version from one go list.
const prepModulesFormat = `{{with .Module}}{{.Path}} {{.Version}}{{"\n"}}{{end}}`

// prepFrom matches the Go builder stage's FROM line, whose image names the toolchain.
var prepFrom = regexp.MustCompile(`(?mi)^FROM[ \t]+(golang:[^\s]+)(?:[ \t]+AS[ \t]+\w+)?[ \t]*$`)

// prepModule is one module outside this one that cmd/s5n-prep depends on.
type prepModule struct {
	path    string
	version string
}

// prepTagCmd prints the content tag for the s5n-prep image: c- and the first 16 hex digits
// of the SHA-256 over the manifest of its inputs.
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
	gomod, err := os.ReadFile(filepath.Join(abs, "go.mod"))
	if err != nil {
		return "", err
	}
	modulePath, goDirective, toolchainDirective, err := prepGoMod(gomod)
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
	modules, err := prepDeps(abs, modulePath)
	if err != nil {
		return "", err
	}
	gosum, err := os.ReadFile(filepath.Join(abs, "go.sum"))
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
		fmt.Fprintf(&manifest, "file %x %s\n", sum, rel)
	}
	fmt.Fprintf(&manifest, "gomod module %s\n", modulePath)
	if goDirective != "" {
		fmt.Fprintf(&manifest, "gomod go %s\n", goDirective)
	}
	if toolchainDirective != "" {
		fmt.Fprintf(&manifest, "gomod toolchain %s\n", toolchainDirective)
	}
	for _, mod := range modules {
		fmt.Fprintf(&manifest, "module %s@%s\n", mod.path, mod.version)
		for _, line := range prepGoSumLines(gosum, mod) {
			fmt.Fprintf(&manifest, "gosum %s\n", line)
		}
	}
	fmt.Fprintf(&manifest, "toolchain %s\n", toolchain)
	total := sha256.Sum256(manifest.Bytes())
	return prepTagPrefix + hex.EncodeToString(total[:])[:16], nil
}

// prepInputFiles lists the input files relative to root, sorted and deduplicated. go.mod
// and go.sum are hashed through their directives and only the used modules' sums.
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
	if err := prepAdd(root, seen, filepath.Join(root, prepDockerfile)); err != nil {
		return nil, err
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

func prepGoMod(data []byte) (modulePath, goDirective, toolchain string, err error) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := scanner.Text()
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "module":
			if modulePath == "" {
				modulePath = prepUnquote(fields[1])
			}
		case "go":
			if goDirective == "" {
				goDirective = fields[1]
			}
		case "toolchain":
			if toolchain == "" {
				toolchain = fields[1]
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", "", "", err
	}
	if modulePath == "" {
		return "", "", "", fmt.Errorf("go.mod: no module directive")
	}
	return modulePath, goDirective, toolchain, nil
}

func prepUnquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '`') {
		if unquoted, err := strconv.Unquote(s); err == nil {
			return unquoted
		}
	}
	return s
}

func prepDeps(root, ownModule string) ([]prepModule, error) {
	cmd := exec.Command("go", "list", "-deps", "-f", prepModulesFormat, "./cmd/s5n-prep")
	cmd.Dir = root
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go list ./cmd/s5n-prep: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	byPath := map[string]string{}
	scanner := bufio.NewScanner(&stdout)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		path := fields[0]
		if path == ownModule {
			continue
		}
		if len(fields) < 2 {
			return nil, fmt.Errorf("go list: module %s has no version", path)
		}
		version := fields[1]
		if prev, ok := byPath[path]; ok && prev != version {
			return nil, fmt.Errorf("go list: module %s has two versions: %s and %s", path, prev, version)
		}
		byPath[path] = version
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	out := make([]prepModule, 0, len(byPath))
	for path, version := range byPath {
		out = append(out, prepModule{path: path, version: version})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out, nil
}

func prepGoSumLines(gosum []byte, mod prepModule) []string {
	seen := map[string]bool{}
	var out []string
	scanner := bufio.NewScanner(bytes.NewReader(gosum))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[0] != mod.path {
			continue
		}
		if fields[1] != mod.version && fields[1] != mod.version+"/go.mod" {
			continue
		}
		if !strings.HasPrefix(fields[2], "h1:") {
			continue
		}
		if !seen[line] {
			seen[line] = true
			out = append(out, line)
		}
	}
	sort.Strings(out)
	return out
}

func prepToolchain(dockerfile []byte) (string, error) {
	m := prepFrom.FindSubmatch(dockerfile)
	if m == nil {
		return "", fmt.Errorf("%s: no FROM golang:<version> build stage", prepDockerfile)
	}
	return string(m[1]), nil
}
