package main

import (
	"os"

	"github.com/swizzin/s5n/internal/bootstrap"
	"github.com/swizzin/s5n/internal/release"
)

// resolveKubeconfig picks the cluster a command writes to: --kubeconfig, then
// KUBECONFIG, then the kubeconfig bootstrap recorded.
func resolveKubeconfig(flag, record string) (string, error) {
	return release.ResolveKubeconfig(flag, os.Getenv("KUBECONFIG"), bootstrap.FilesystemRecords{Path: record})
}
