package bootstrap

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A fresh k0s-managed install writes and loads the runtime profile before the
// first k0s start, so the controller never starts under the special unconfined
// profile.
func TestK0sInstallConfinesTheRuntimeBeforeStart(t *testing.T) {
	k, stubs := testInstaller(t, testPayload)
	k.AppArmorRetired = func(context.Context, string, string) bool { return false }
	k.AppArmor = func(context.Context) error {
		*stubs.trace = append(*stubs.trace, "apparmor")
		return nil
	}
	plan := testPlan(testConfigPath(k))
	if err := k.Install(context.Background(), plan); err != nil {
		t.Fatalf("install: %v", err)
	}
	want := []string{
		"fetch",
		"run " + testInstallArgs(plan),
		"apparmor",
		"run start",
		"ready",
		"nodeips",
	}
	if strings.Join(*stubs.trace, "|") != strings.Join(want, "|") {
		t.Fatalf("sequence = %v, want %v", *stubs.trace, want)
	}
}

// A fresh k0s release that owns containerd's AppArmor profile does not get
// box's bridge.
func TestK0sInstallSkipsTheRuntimeBridgeOnARetirementRelease(t *testing.T) {
	k, _ := testInstaller(t, testPayload)
	called := false
	k.AppArmorRetired = func(context.Context, string, string) bool { return true }
	k.AppArmor = func(context.Context) error {
		called = true
		return errors.New("the bridge ran on a retired k0s release")
	}
	if err := k.Install(context.Background(), testPlan(testConfigPath(k))); err != nil {
		t.Fatalf("install: %v", err)
	}
	if called {
		t.Fatal("the AppArmor bridge ran on a k0s release that manages containerd itself")
	}
}

// A restricted host whose profile cannot be written or loaded fails the
// install clearly, before k0s is started unconfined.
func TestK0sInstallFailsClearlyWhenAppArmorEnsureFails(t *testing.T) {
	k, stubs := testInstaller(t, testPayload)
	k.AppArmorRetired = func(context.Context, string, string) bool { return false }
	k.AppArmor = func(context.Context) error {
		return errors.New("load AppArmor profile /etc/apparmor.d/s5n-runtime: permission denied")
	}
	err := k.Install(context.Background(), testPlan(testConfigPath(k)))
	if err == nil {
		t.Fatal("install succeeded although the runtime profile could not be loaded")
	}
	for _, want := range []string{"AppArmor runtime profile", "permission denied", "k0s stop; k0s reset"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to contain %q", err, want)
		}
	}
	for _, call := range stubs.run.calls {
		if call == "start" {
			t.Error("k0s was started after the runtime profile failed to load")
		}
	}
	if _, statErr := os.Stat(k.BinPath); statErr != nil {
		t.Errorf("binary missing after a failure the message says left it: %v", statErr)
	}
}

func TestK0sManagesAppArmor(t *testing.T) {
	for _, tc := range []struct {
		pin  string
		want bool
	}{
		{"v1.37.4+k0s.0", false},
		{"v1.38.0+k0s.0", true},
		{"v1.38.0+k0s.1", true},
		{"v1.39.0+k0s.0", true},
		{"v1.37.9+k0s.9", false},
		{"not a version", false},
		{"", false},
	} {
		if got := K0sManagesAppArmor(tc.pin); got != tc.want {
			t.Errorf("K0sManagesAppArmor(%q) = %v, want %v", tc.pin, got, tc.want)
		}
	}
}

func TestK0sAdvertisesAppArmorManagement(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	withFlag := write("with-flag", "#!/bin/sh\n"+
		"if [ \"$1 $2\" != \"controller --help\" ]; then exit 1; fi\n"+
		"echo '  --containerd-apparmor-management string'\n")
	withoutFlag := write("without-flag", "#!/bin/sh\necho '  --config string'\n")
	if !K0sAdvertisesAppArmorManagement(context.Background(), withFlag) {
		t.Error("a k0s binary advertising --containerd-apparmor-management was not detected")
	}
	if K0sAdvertisesAppArmorManagement(context.Background(), withoutFlag) {
		t.Error("a k0s binary without the flag was reported as managing AppArmor")
	}
	if K0sAdvertisesAppArmorManagement(context.Background(), filepath.Join(dir, "missing")) {
		t.Error("a missing k0s binary was reported as managing AppArmor")
	}
}
