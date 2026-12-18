package bootstrap

import (
	"context"
	"strings"

	"github.com/swizzin/s5n/internal/release"
)

// K0sAppArmorRetirement is the first k0s release that manages containerd's
// AppArmor profile itself (k0s PR #8793), retiring box's s5n-runtime bridge.
const K0sAppArmorRetirement = "v1.38.0+k0s.0"

// K0sManagesAppArmor reports whether the pinned k0s release reaches the
// retirement version, where k0s owns its runtime confinement.
func K0sManagesAppArmor(pin string) bool {
	if pin == "" {
		return false
	}
	got, err := release.ParseK0sVersion(pin)
	if err != nil {
		return false
	}
	retirement, err := release.ParseK0sVersion(K0sAppArmorRetirement)
	if err != nil {
		return false
	}
	return got.Same(retirement) || got.Newer(retirement)
}

// K0sAdvertisesAppArmorManagement reports whether the k0s binary at binPath
// offers --containerd-apparmor-management, which retires box's bridge on a
// backport that keeps the older Kubernetes version.
func K0sAdvertisesAppArmorManagement(ctx context.Context, binPath string) bool {
	if binPath == "" {
		binPath = K0sBinaryPath
	}
	out, err := (ExecRunner{}).Run(ctx, binPath, "controller", "--help")
	return err == nil && strings.Contains(string(out), "--containerd-apparmor-management")
}
