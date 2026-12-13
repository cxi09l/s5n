package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The rehearsed bump is one a release would carry: every pinned image moves, by its last
// number (a patch, or a minor where the tag has two numbers) or by digest, and nothing is
// added, removed or renamed. A bump decide refuses would rehearse
// something Renovate never ships.
func TestBumpVariantsIsAReleasableBump(t *testing.T) {
	old, err := os.ReadFile(filepath.Join("..", "..", variantsFile))
	if err != nil {
		t.Fatal(err)
	}
	bumped, err := bumpVariants(old)
	if err != nil {
		t.Fatal(err)
	}
	oldApps, err := parseVariants(old)
	if err != nil {
		t.Fatal(err)
	}
	newApps, err := parseVariants(bumped)
	if err != nil {
		t.Fatal(err)
	}
	moved, refused := variantReason(oldApps, newApps)
	if refused != "" {
		t.Fatalf("decide refuses the rehearsed bump: %s", refused)
	}
	pinned := 0
	for app, byName := range oldApps {
		for name, v := range byName {
			if v.Digest == "" {
				continue
			}
			pinned++
			n := newApps[app][name]
			if n.Digest == v.Digest {
				t.Errorf("%s/%s: the digest did not move", app, name)
			}
			if b := classify(v.Tag, n.Tag); numericParts(v.Tag) != nil && b != bumpPatch && b != bumpMinor {
				t.Errorf("%s/%s: %s -> %s is not a patch or minor", app, name, v.Tag, n.Tag)
			}
		}
	}
	if moved != pinned || pinned == 0 {
		t.Errorf("%d of %d pinned images moved", moved, pinned)
	}
	if bytes.Count(bumped, []byte("\n")) != bytes.Count(old, []byte("\n")) ||
		bytes.Count(bumped, []byte("#")) != bytes.Count(old, []byte("#")) {
		t.Error("the bump changed the file's lines or comments, not only its pins")
	}
}

func TestBumpVariantsTags(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"4.1.4", "4.1.5"},
		{"v0.17.0", "v0.17.1"},
		{"12.4", "12.5"},
		{"1.43.6.11212", "1.43.6.11213"},
		{"5.3.1-lt1.2-10g-znver3", "5.3.2-lt1.2-10g-znver3"},
		{"2.1.0-stable", "2.1.1-stable"},
		{"alpine-slim", "alpine-slim"},
	} {
		got, err := bumpVariants([]byte("a:\n  default:\n    tag: \"" + c.in + "\"\n"))
		if err != nil {
			t.Fatal(err)
		}
		if want := "a:\n  default:\n    tag: \"" + c.want + "\"\n"; string(got) != want {
			t.Errorf("%s: got %q, want %q", c.in, got, want)
		}
	}
}
