// Package hostapparmor reads the host's AppArmor state and manages the
// s5n-owned runtime profile and k0scontroller drop-in that keep runc out of
// the special unconfined profile on AppArmor hosts that restrict unprivileged
// unconfined changes.
package hostapparmor

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
)

// Host paths box owns for the AppArmor runtime bridge.
const (
	ProfileName    = "s5n-runtime"
	profileFile    = "etc/apparmor.d/s5n-runtime"
	dropInFile     = "etc/systemd/system/k0scontroller.service.d/10-s5n-apparmor.conf"
	enabledFile    = "sys/module/apparmor/parameters/enabled"
	securityFS     = "sys/kernel/security/apparmor"
	profilesFile   = "sys/kernel/security/apparmor/profiles"
	restrictedFile = "proc/sys/kernel/apparmor_restrict_unprivileged_unconfined"
)

// State is what the host's kernel says about AppArmor.
type State struct {
	Enabled    bool
	Restricted bool
}

// Options are the host root and command runner; zero values read and change
// the real host.
type Options struct {
	// Root is the filesystem root; empty is "/".
	Root string
	// Run runs a host command (apparmor_parser, systemctl); nil uses the host.
	Run func(ctx context.Context, name string, args ...string) error
}

func rootOr(root string) string {
	if root == "" {
		return "/"
	}
	return root
}

// Enabled reports whether the machine at root enforces AppArmor, by the test
// kubelet applies: the securityfs directory exists and the enabled parameter
// starts with "Y" and carries more than that byte.
func Enabled(root string) bool {
	r := rootOr(root)
	if _, err := os.Stat(filepath.Join(r, securityFS)); err != nil {
		return false
	}
	data, err := os.ReadFile(filepath.Join(r, enabledFile))
	return err == nil && len(data) > 1 && data[0] == 'Y'
}

// Restricted reports whether the kernel refuses unprivileged tasks changes out
// of the special unconfined profile.
func Restricted(root string) bool {
	data, err := os.ReadFile(filepath.Join(rootOr(root), restrictedFile))
	return err == nil && bytes.Equal(bytes.TrimSpace(data), []byte("1"))
}

// Probe reads the host's AppArmor state at root.
func Probe(root string) State {
	return State{Enabled: Enabled(root), Restricted: Restricted(root)}
}

// Loaded reports whether the s5n-runtime profile is loaded in the kernel.
func Loaded(root string) bool {
	data, err := os.ReadFile(filepath.Join(rootOr(root), profilesFile))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, ProfileName+" (") {
			return true
		}
	}
	return false
}

// DropInPresent reports whether the k0scontroller systemd drop-in is on disk.
func DropInPresent(root string) bool {
	_, err := os.Stat(filepath.Join(rootOr(root), dropInFile))
	return err == nil
}

// Ensure installs and loads the runtime profile and k0scontroller drop-in when
// the host is AppArmor enabled and restricted. It is idempotent, reports
// whether anything changed, and never restarts k0s.
func Ensure(_ context.Context, _ Options) (changed bool, err error) {
	// Implemented by the apparmor-host lane; the seam compiles for the
	// Lifecycle lane.
	return false, nil
}

// Reload reloads the profile text when present.
func Reload(_ context.Context, _ Options) error { return nil }

// Remove deletes the drop-in and profile file, daemon-reloads and tries a
// best-effort profile unload.
func Remove(_ context.Context, _ Options) error { return nil }
