// Package hostapparmor reads the host's AppArmor state and manages the
// s5n-owned runtime profile and k0scontroller drop-in that keep runc out of
// the special unconfined profile on AppArmor hosts that restrict unprivileged
// unconfined changes.
package hostapparmor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/swizzin/s5n/internal/atomicfile"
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

// The profile grants everything unconfined grants; only the label changes, so
// runc's change into a pod profile is not stacked with AppArmor's special
// unconfined profile.
const profileContents = "profile " + ProfileName + " flags=(unconfined) {\n}\n"

const dropInContents = "[Unit]\n" +
	"After=apparmor.service\n" +
	"\n" +
	"[Service]\n" +
	"AppArmorProfile=" + ProfileName + "\n"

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
func Ensure(ctx context.Context, opts Options) (changed bool, err error) {
	root := rootOr(opts.Root)
	state := Probe(root)
	if !state.Enabled || !state.Restricted {
		return false, nil
	}
	profilePath := filepath.Join(root, profileFile)
	wroteProfile, err := writeIfChanged(profilePath, profileContents)
	if err != nil {
		return false, fmt.Errorf("write %s: %w", profilePath, err)
	}
	if wroteProfile || !Loaded(root) {
		if err := runHost(ctx, opts, "apparmor_parser", "-Kr", profilePath); err != nil {
			return wroteProfile, fmt.Errorf("load AppArmor profile %s: %w", profilePath, err)
		}
		changed = true
	}
	if wroteProfile {
		changed = true
	}
	dropInPath := filepath.Join(root, dropInFile)
	wroteDropIn, err := writeIfChanged(dropInPath, dropInContents)
	if err != nil {
		return changed, fmt.Errorf("write %s: %w", dropInPath, err)
	}
	if wroteDropIn {
		if err := runHost(ctx, opts, "systemctl", "daemon-reload"); err != nil {
			return true, fmt.Errorf("systemctl daemon-reload: %w", err)
		}
		changed = true
	}
	return changed, nil
}

// Reload reloads the profile text when present.
func Reload(ctx context.Context, opts Options) error {
	profilePath := filepath.Join(rootOr(opts.Root), profileFile)
	if _, err := os.Stat(profilePath); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("stat %s: %w", profilePath, err)
	}
	if err := runHost(ctx, opts, "apparmor_parser", "-r", "-K", profilePath); err != nil {
		return fmt.Errorf("reload AppArmor profile %s: %w", profilePath, err)
	}
	return nil
}

// Remove deletes the drop-in and profile file, daemon-reloads and tries a
// best-effort profile unload.
func Remove(ctx context.Context, opts Options) error {
	root := rootOr(opts.Root)
	dropInPath := filepath.Join(root, dropInFile)
	removedDropIn, err := removeFile(dropInPath)
	if err != nil {
		return fmt.Errorf("remove %s: %w", dropInPath, err)
	}
	if removedDropIn {
		// Removes the drop-in directory only when it is empty.
		_ = os.Remove(filepath.Dir(dropInPath)) //nolint:forbidigo // the box-owned drop-in directory under /etc, root's
		if err := runHost(ctx, opts, "systemctl", "daemon-reload"); err != nil {
			return fmt.Errorf("systemctl daemon-reload: %w", err)
		}
	}
	profilePath := filepath.Join(root, profileFile)
	if _, err := os.Stat(profilePath); err == nil {
		// Unload before deleting: apparmor_parser reads the profile file to find
		// the name to remove, and a busy profile is best-effort.
		_ = runHost(ctx, opts, "apparmor_parser", "-R", profilePath)
		if _, err := removeFile(profilePath); err != nil {
			return fmt.Errorf("remove %s: %w", profilePath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat %s: %w", profilePath, err)
	}
	return nil
}

// writeIfChanged writes path atomically when its bytes differ, creating the
// box-owned parent directory when needed.
func writeIfChanged(path, contents string) (bool, error) {
	data := []byte(contents)
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return false, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:forbidigo // box-owned host paths under /etc, root's
		return false, err
	}
	if err := atomicfile.Write(path, data, 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// removeFile removes path and reports whether it was there; missing is fine.
func removeFile(path string) (bool, error) {
	if err := os.Remove(path); err != nil { //nolint:forbidigo // box-owned host paths under /etc, root's
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// runHost runs one command through the caller's runner or this host.
func runHost(ctx context.Context, opts Options, name string, args ...string) error {
	if opts.Run != nil {
		return opts.Run(ctx, name, args...)
	}
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		if said := strings.TrimSpace(string(out)); said != "" {
			return fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, said)
		}
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}
