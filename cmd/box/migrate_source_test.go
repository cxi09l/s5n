package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swizzin/s5n/internal/migrate/plan"
)

func TestDiscoverSourceSelectsSwizzin(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "install"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "install", ".qbittorrent.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// Auto-detect swizzin evidence under --root when no Kubernetes source is named.
	src, err := discoverSource(discoverOptions{Root: root, Source: "auto"})
	if err != nil {
		t.Fatalf("discoverSource auto: %v", err)
	}
	if src.Kind() != plan.Swizzin {
		t.Fatalf("auto source Kind() = %q, want swizzin", src.Kind())
	}
	// Explicit --source swizzin works with --root and refuses Kubernetes-only flags.
	src, err = discoverSource(discoverOptions{Root: root, Source: "swizzin"})
	if err != nil || src.Kind() != plan.Swizzin {
		t.Fatalf("discoverSource swizzin = %v, %v", src, err)
	}
	if _, err := discoverSource(discoverOptions{Root: root, Source: "swizzin", FromDir: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "--from-dir") {
		t.Fatalf("--source swizzin with --from-dir = %v, want a refusal", err)
	}
	if _, err := discoverSource(discoverOptions{Root: root, Source: "nope"}); err == nil || !strings.Contains(err.Error(), "not a source") {
		t.Fatalf("--source nope = %v, want a refusal", err)
	}
	// With no swizzin evidence and saved manifests named, the existing Kubernetes
	// path wins.
	empty := t.TempDir()
	if err := os.MkdirAll(filepath.Join(empty, "install"), 0o755); err != nil {
		t.Fatal(err)
	}
	ksrc, err := discoverSource(discoverOptions{Root: empty, FromDir: t.TempDir(), Source: "auto"})
	if err != nil {
		t.Fatalf("discoverSource from-dir: %v", err)
	}
	if ksrc.Kind() != plan.Kubernetes {
		t.Fatalf("from-dir source Kind() = %q, want kubernetes", ksrc.Kind())
	}
}

func TestCutoverRefusesSwizzinUntilTheApplyLane(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "install"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "install", ".qbittorrent.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	o := cutoverOptions{discoverOptions: discoverOptions{Box: version, Root: root, Source: "swizzin"}}
	err := migrateCutover(context.Background(), o, quiet(t))
	if err == nil || !strings.Contains(err.Error(), "swizzin cutover is not available yet") {
		t.Fatalf("cutover on swizzin = %v, want the clear not-available refusal", err)
	}
	// Auto-detected swizzin evidence refuses the same way.
	o.Source = "auto"
	if err := migrateCutover(context.Background(), o, quiet(t)); err == nil || !strings.Contains(err.Error(), "swizzin cutover is not available yet") {
		t.Fatalf("auto cutover on swizzin = %v, want the refusal", err)
	}
	// And the discover-only source selection leaves a Kubernetes host alone.
	o = cutoverOptions{discoverOptions: discoverOptions{Box: version, Root: t.TempDir(), Source: "auto"}}
	if o.samplesSwizzin() {
		t.Fatal("samplesSwizzin reported an empty root as swizzin")
	}
}
