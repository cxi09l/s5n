package setup

import (
	"os"
	"path/filepath"
)

// appArmorEnabled is the sysfs file a kernel with AppArmor exports; it reads "Y\n"
// when AppArmor is on.
const appArmorEnabled = "sys/module/apparmor/parameters/enabled"

// appArmorSecurityFS is the directory securityfs mounts AppArmor's interface on. A
// host with no AppArmor module has no such directory.
const appArmorSecurityFS = "sys/kernel/security/apparmor"

// AppArmorEnabled reports whether the machine at root enforces AppArmor, by the rule
// kubelet itself applies: the securityfs directory exists and the enabled parameter
// starts with Y (pkg/security/apparmor/validate.go:78 at v1.37.0). A host without it
// has kubelet refuse any pod naming a profile; on one with it, an unconfined pod is
// taken by a path-attached profile and denied its config path.
func AppArmorEnabled(root string) bool {
	if _, err := os.Stat(filepath.Join(root, appArmorSecurityFS)); err != nil {
		return false
	}
	// Kubelet needs more than the first byte: the parameter is read whole and must
	// hold the newline after "Y", so a bare "Y" is not enabled for it either.
	data, err := os.ReadFile(filepath.Join(root, appArmorEnabled))
	return err == nil && len(data) > 1 && data[0] == 'Y'
}
