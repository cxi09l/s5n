package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestResolveKubeconfigPrefersFlagThenEnvThenRecord(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	flagPath := write("flag", "apiVersion: v1\nkind: Config\n")
	envPath := write("env", "apiVersion: v1\nkind: Config\n")
	recordedPath := write("recorded", "apiVersion: v1\nkind: Config\n")
	recordPath := write("record", fmt.Sprintf(`source: external
kubeconfig: %q
distribution: k3s
nodes: 1
platform:
  gateway-api: auto
  loadbalancer: auto
  gateway: auto
  cert-manager: auto
`, recordedPath))
	for _, tc := range []struct {
		name, flag, env, record, want string
	}{
		{"flag", flagPath, envPath, recordPath, flagPath},
		{"env", "", envPath, recordPath, envPath},
		{"record", "", "", recordPath, recordedPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KUBECONFIG", tc.env)
			got, err := resolveKubeconfig(tc.flag, tc.record)
			if err != nil {
				t.Fatalf("resolveKubeconfig: %v", err)
			}
			if got != tc.want {
				t.Fatalf("resolveKubeconfig = %q, want %q", got, tc.want)
			}
		})
	}
}
